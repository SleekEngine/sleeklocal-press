//go:build windows

package sites

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"syscall"
	"time"

	sleeklocal "github.com/SleekEngine/sleeklocal-press"
	"github.com/SleekEngine/sleeklocal-press/internal/config"
	"github.com/SleekEngine/sleeklocal-press/internal/ipc"
	"github.com/SleekEngine/sleeklocal-press/internal/runtimes"
	"github.com/SleekEngine/sleeklocal-press/internal/supervisor"
)

var reBlueprintName = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9._-]{0,60}$`)

// ExportMountMeta records a skipped NTFS junction mount inside sleek-export.json.
type ExportMountMeta struct {
	Name      string `json:"name"`
	Type      string `json:"type"`
	SourceDir string `json:"source_dir"`
	RelTarget string `json:"rel_target"`
}

// SanitizeSummary reports what sensitive data was stripped during `--sanitize`.
type SanitizeSummary struct {
	RemovedNonAdminUsers int  `json:"removed_non_admin_users"`
	StrippedWCOrders     int  `json:"stripped_wc_orders"`
	StrippedWCSessions   bool `json:"stripped_wc_sessions"`
	AnonymizedEmails     bool `json:"anonymized_emails"`
	AdminPasswordReset   bool `json:"admin_password_reset"`
}

// ExportMetadata is stored as `sleek-export.json` at the root of portable site exports and blueprints.
type ExportMetadata struct {
	Schema      int               `json:"schema"`
	Kind        string            `json:"kind"` // "site_export" or "blueprint"
	Name        string            `json:"name,omitempty"`
	SourceSlug  string            `json:"source_slug"`
	SourceURL   string            `json:"source_url"`
	PHPVersion  string            `json:"php_version"`
	DBMode      string            `json:"db_mode"`
	DBVersion   string            `json:"db_version"`
	WPVersion   string            `json:"wp_version"`
	TablePrefix string            `json:"table_prefix"`
	AdminUser   string            `json:"admin_user"`
	Sanitized   bool              `json:"sanitized"`
	DBFile      string            `json:"db_file"` // "database.sql" or "database.sqlite"
	Mounts      []ExportMountMeta `json:"mounts,omitempty"`
	Excluded    []string          `json:"excluded"`
	CreatedAt   string            `json:"created_at"`
}

// ExportOptions controls site export or blueprint creation.
type ExportOptions struct {
	OutPath       string
	Kind          string // "site_export" or "blueprint"
	BlueprintName string
	Sanitize      bool
	ProgressFn    func(stage string, progress int)
}

// ExportResult summarizes a completed export or blueprint save.
type ExportResult struct {
	Kind                  string           `json:"kind"`
	BlueprintName         string           `json:"blueprint_name,omitempty"`
	SourceSlug            string           `json:"source_slug"`
	ZipPath               string           `json:"zip_path"`
	SizeBytes             int64            `json:"size_bytes"`
	FilesCount            int              `json:"files_count"`
	SkippedJunctions      int              `json:"skipped_junctions"`
	SkippedSleekMUPlugins int              `json:"skipped_sleek_mu_plugins"`
	Sanitized             bool             `json:"sanitized"`
	SanitizeSummary       *SanitizeSummary `json:"sanitize_summary,omitempty"`
	DevAdminPassword      string           `json:"dev_admin_password,omitempty"`
	Metadata              ExportMetadata   `json:"metadata"`
}

// BlueprintInfo describes one saved blueprint zip in <SLPRESS_HOME>\blueprints\.
type BlueprintInfo struct {
	Name       string          `json:"name"`
	ZipPath    string          `json:"zip_path"`
	SizeBytes  int64           `json:"size_bytes"`
	CreatedAt  string          `json:"created_at"`
	SourceSlug string          `json:"source_slug,omitempty"`
	PHPVersion string          `json:"php_version,omitempty"`
	DBMode     string          `json:"db_mode,omitempty"`
	WPVersion  string          `json:"wp_version,omitempty"`
	Sanitized  bool            `json:"sanitized"`
	Metadata   *ExportMetadata `json:"metadata,omitempty"`
}

// ImportArchiveOptions configures importing a portable export zip or creating a site from a blueprint.
type ImportArchiveOptions struct {
	ZipPath       string
	Slug          string
	PHPVersion    string
	DBMode        string
	BlueprintName string
	FixedPort     int
	UsedPorts     map[int]bool
	ProgressFn    func(stage string, progress int)
}

// ImportArchiveResult summarizes a completed archive or blueprint import.
type ImportArchiveResult struct {
	Manifest      config.SiteManifest
	SitePaths     config.SitePaths
	SourceKind    string
	BlueprintName string
	OldURL        string
	NewURL        string
	URLReplace    URLReplaceResult
	SkippedMounts []ExportMountMeta
}

// ValidateBlueprintName enforces safe filename characters for blueprint names.
func ValidateBlueprintName(name string) error {
	name = strings.TrimSpace(name)
	if !reBlueprintName.MatchString(name) || strings.Contains(name, "..") {
		return ipc.NewError(
			ipc.CodeInvalidArgument,
			fmt.Sprintf("Invalid blueprint name %q.", name),
			"Use 1-61 characters: letters, digits, dots, hyphens, or underscores (no path separators).",
			false,
		)
	}
	return nil
}

// BlueprintZipPath returns the canonical zip path for a blueprint inside <SLPRESS_HOME>\blueprints\.
func BlueprintZipPath(paths config.Paths, name string) (string, error) {
	if err := ValidateBlueprintName(name); err != nil {
		return "", err
	}
	return filepath.Join(paths.BlueprintsDir, name+".zip"), nil
}

// ExportSite packages a site into a portable `.zip` archive (or reusable blueprint) excluding
// `wp-content/mu-plugins/sleek-*.php`, `wp-content/cache/`, `.git/`, and mounted NTFS junctions.
// When `opts.Sanitize` is true, sanitization runs on an isolated scratch database copy and NEVER
// mutates the source site.
func ExportSite(
	ctx context.Context,
	paths config.Paths,
	mariadbMgr *supervisor.MariaDBManager,
	manifest config.SiteManifest,
	sp config.SitePaths,
	opts ExportOptions,
) (ExportResult, error) {
	progress := func(stage string, pct int) {
		if opts.ProgressFn != nil {
			opts.ProgressFn(stage, pct)
		}
	}

	kind := strings.TrimSpace(opts.Kind)
	if kind == "" {
		kind = "site_export"
	}

	outPath := strings.TrimSpace(opts.OutPath)
	if kind == "blueprint" {
		bpPath, err := BlueprintZipPath(paths, opts.BlueprintName)
		if err != nil {
			return ExportResult{}, err
		}
		outPath = bpPath
	} else if outPath == "" {
		ts := time.Now().UTC().Format("20060102-150405")
		exportDir := filepath.Join(paths.Home, "exports")
		if gcfg, cfgErr := config.LoadOrCreateGlobalConfig(paths.ConfigFile); cfgErr == nil && strings.TrimSpace(gcfg.BackupExportDir) != "" {
			if validDir, vErr := config.ValidateBackupExportDir(gcfg.BackupExportDir); vErr == nil && validDir != "" {
				exportDir = validDir
			}
		}
		outPath = filepath.Join(exportDir, fmt.Sprintf("%s-%s.zip", manifest.Slug, ts))
	} else if outPath != "" {
		validOut, vErr := config.ValidateExportOutputPath(outPath, manifest.Slug)
		if vErr != nil {
			return ExportResult{}, vErr
		}
		outPath = validOut
	}
	absOut, err := filepath.Abs(outPath)
	if err != nil {
		return ExportResult{}, fmt.Errorf("resolve export output path: %w", err)
	}
	if err := os.MkdirAll(filepath.Dir(absOut), 0o700); err != nil {
		return ExportResult{}, fmt.Errorf("create export directory: %w", err)
	}

	srcCfg := parseSourceWPConfig(filepath.Join(sp.PublicDir, "wp-config.php"))
	tablePrefix := srcCfg.TablePrefix
	if tablePrefix == "" {
		tablePrefix = "wp_"
	}

	progress("exporting_database", 15)

	var (
		dbArtifactPath string
		dbEntryName    string
		sanSummary     *SanitizeSummary
		devAdminPass   string
	)

	if strings.EqualFold(manifest.DBMode, "mariadb") {
		mPort, _, _, err := mariadbMgr.EnsureRunning(ctx, manifest.DBVersion)
		if err != nil {
			return ExportResult{}, err
		}
		srcSec, err := LoadSiteDBSecrets(sp.SecretsFile)
		if err != nil {
			return ExportResult{}, fmt.Errorf("load site DB credentials: %w", err)
		}
		rawDump := filepath.Join(paths.TmpMariaDB, fmt.Sprintf("export-%s-%d.sql", manifest.Slug, time.Now().UnixNano()))
		defer os.Remove(rawDump)
		if err := exportMariaDBForClone(ctx, paths, manifest.DBVersion, mPort, srcSec.DBUser, srcSec.DBPassword, srcSec.DBName, rawDump); err != nil {
			return ExportResult{}, err
		}

		dbEntryName = "database.sql"
		dbArtifactPath = rawDump

		if opts.Sanitize {
			progress("sanitizing_database", 40)
			rootPW, err := mariadbMgr.RootPassword()
			if err != nil {
				return ExportResult{}, err
			}
			sanDump := filepath.Join(paths.TmpMariaDB, fmt.Sprintf("export-san-%s-%d.sql", manifest.Slug, time.Now().UnixNano()))
			defer os.Remove(sanDump)

			sum, newPW, sErr := sanitizeMariaDBDump(ctx, paths, manifest, mPort, rootPW, tablePrefix, rawDump, sanDump)
			if sErr != nil {
				return ExportResult{}, sErr
			}
			sanSummary = &sum
			devAdminPass = newPW
			dbArtifactPath = sanDump
		}
	} else {
		srcSQLite := ResolveSQLiteDBPath(sp.PublicDir)
		if _, err := os.Stat(srcSQLite); err != nil {
			return ExportResult{}, ipc.NewError(
				ipc.CodeInternalError,
				fmt.Sprintf("SQLite site database not found at %s.", srcSQLite),
				"Verify the SQLite site is initialized before exporting.",
				false,
			)
		}
		tmpSQLite := filepath.Join(paths.TmpDir, fmt.Sprintf("export-%s-%d.sqlite", manifest.Slug, time.Now().UnixNano()))
		defer os.Remove(tmpSQLite)
		if err := copyFileSimple(srcSQLite, tmpSQLite); err != nil {
			return ExportResult{}, fmt.Errorf("copy sqlite db for export: %w", err)
		}

		if opts.Sanitize {
			progress("sanitizing_database", 40)
			sum, newPW, sErr := sanitizeSQLiteFile(ctx, paths, manifest, tablePrefix, tmpSQLite)
			if sErr != nil {
				return ExportResult{}, sErr
			}
			sanSummary = &sum
			devAdminPass = newPW
		}
		dbEntryName = "database.sqlite"
		dbArtifactPath = tmpSQLite
	}

	// Build mount metadata for skipped NTFS junctions.
	mountsMeta := make([]ExportMountMeta, 0, len(manifest.Mounts))
	for _, m := range manifest.Mounts {
		relTarget, rErr := filepath.Rel(sp.PublicDir, m.TargetPath)
		if rErr != nil {
			relTarget = filepath.Join("wp-content", m.Type+"s", m.Name)
		}
		mountsMeta = append(mountsMeta, ExportMountMeta{
			Name:      m.Name,
			Type:      m.Type,
			SourceDir: m.SourceDir,
			RelTarget: filepath.ToSlash(relTarget),
		})
	}

	meta := ExportMetadata{
		Schema:      1,
		Kind:        kind,
		Name:        opts.BlueprintName,
		SourceSlug:  manifest.Slug,
		SourceURL:   manifest.URL(),
		PHPVersion:  manifest.PHPVersion,
		DBMode:      manifest.DBMode,
		DBVersion:   manifest.DBVersion,
		WPVersion:   manifest.WPVersion,
		TablePrefix: tablePrefix,
		AdminUser:   manifest.AdminUser,
		Sanitized:   opts.Sanitize,
		DBFile:      dbEntryName,
		Mounts:      mountsMeta,
		Excluded: []string{
			"wp-content/mu-plugins/sleek-*.php",
			"wp-content/cache/",
			"wp-content/et-cache/",
			".git/",
			"mounted_ntfs_junctions",
		},
		CreatedAt: time.Now().UTC().Format(time.RFC3339),
	}

	progress("packaging_archive", 65)
	if dbEntryName == "database.sql" {
		if err := stripMariaDBSandboxFile(dbArtifactPath); err != nil {
			return ExportResult{}, fmt.Errorf("strip MariaDB sandbox directive: %w", err)
		}
	}
	tmpZip := filepath.Join(paths.TmpDir, fmt.Sprintf("export-%s-%d.zip", manifest.Slug, time.Now().UnixNano()))
	defer os.Remove(tmpZip)

	filesCount, skippedJunctions, skippedMU, err := writeExportZip(tmpZip, sp.PublicDir, dbEntryName, dbArtifactPath, meta)
	if err != nil {
		return ExportResult{}, err
	}

	// Atomically move zip into destination path (copy+remove fallback across volumes).
	if err := moveFileCrossVolume(tmpZip, absOut); err != nil {
		return ExportResult{}, fmt.Errorf("finalize export zip %s: %w", absOut, err)
	}

	var sizeBytes int64
	if fi, err := os.Stat(absOut); err == nil {
		sizeBytes = fi.Size()
	}

	progress("completed", 100)
	return ExportResult{
		Kind:                  kind,
		BlueprintName:         opts.BlueprintName,
		SourceSlug:            manifest.Slug,
		ZipPath:               absOut,
		SizeBytes:             sizeBytes,
		FilesCount:            filesCount,
		SkippedJunctions:      skippedJunctions,
		SkippedSleekMUPlugins: skippedMU,
		Sanitized:             opts.Sanitize,
		SanitizeSummary:       sanSummary,
		DevAdminPassword:      devAdminPass,
		Metadata:              meta,
	}, nil
}

// ImportSiteArchive creates a new site from a portable export `.zip` or saved blueprint `.zip`.
// Automatically regenerates 8 fresh WP salts, installs host-gated MU-plugins, runs 3-pass ReplaceSiteURL
// + builder CSS cache flush, and rolls back cleanly on any failure.
func ImportSiteArchive(
	ctx context.Context,
	paths config.Paths,
	globalCfg config.GlobalConfig,
	mariadbMgr *supervisor.MariaDBManager,
	opts ImportArchiveOptions,
) (ImportArchiveResult, error) {
	progress := func(stage string, pct int) {
		if opts.ProgressFn != nil {
			opts.ProgressFn(stage, pct)
		}
	}

	if err := config.ValidateSlug(opts.Slug); err != nil {
		return ImportArchiveResult{}, err
	}

	zipPath := strings.TrimSpace(opts.ZipPath)
	if opts.BlueprintName != "" && zipPath == "" {
		bp, err := BlueprintZipPath(paths, opts.BlueprintName)
		if err != nil {
			return ImportArchiveResult{}, err
		}
		zipPath = bp
	}
	absZip, err := filepath.Abs(zipPath)
	if err != nil || absZip == "" {
		return ImportArchiveResult{}, ipc.NewError(ipc.CodeInvalidArgument, "Invalid archive path.", "Provide a valid .zip export or blueprint name.", false)
	}
	if _, err := os.Stat(absZip); err != nil {
		if opts.BlueprintName != "" {
			return ImportArchiveResult{}, ipc.NewError(
				ipc.CodeInvalidArgument,
				fmt.Sprintf("Blueprint %q not found at %s.", opts.BlueprintName, absZip),
				"Run `slpress blueprint list` to see available blueprints.",
				false,
			)
		}
		return ImportArchiveResult{}, ipc.NewError(
			ipc.CodeInvalidArgument,
			fmt.Sprintf("Export archive %s not found.", absZip),
			"Verify the .zip file path and retry.",
			false,
		)
	}

	dstSP := paths.SitePathsFor(opts.Slug)
	if _, err := os.Stat(dstSP.Root); err == nil {
		return ImportArchiveResult{}, ipc.NewError(
			ipc.CodeInvalidArgument,
			fmt.Sprintf("Site directory %s already exists.", dstSP.Root),
			fmt.Sprintf("Choose another slug or delete %q first.", opts.Slug),
			false,
		)
	}

	progress("reading_archive_metadata", 10)
	meta, err := ReadExportMetadataFromZip(absZip)
	if err != nil {
		return ImportArchiveResult{}, ipc.NewError(
			ipc.CodeInvalidArgument,
			fmt.Sprintf("Invalid SleekLocal export/blueprint archive %s: %v", filepath.Base(absZip), err),
			"Ensure the file was created by `slpress export` or `slpress blueprint save`.",
			false,
		)
	}

	phpBranch := strings.TrimSpace(opts.PHPVersion)
	if phpBranch == "" {
		phpBranch = strings.TrimSpace(meta.PHPVersion)
	}
	if phpBranch == "" {
		phpBranch = globalCfg.DefaultPHP
		if phpBranch == "" {
			phpBranch = "8.4"
		}
	}

	dbMode := strings.ToLower(strings.TrimSpace(opts.DBMode))
	if dbMode == "" {
		dbMode = strings.ToLower(strings.TrimSpace(meta.DBMode))
	}
	if dbMode != "sqlite" {
		dbMode = "mariadb"
	}
	if meta.DBFile == "database.sqlite" {
		dbMode = "sqlite"
	}

	dbBranch := strings.TrimSpace(meta.DBVersion)
	if dbMode == "sqlite" {
		dbBranch = "sqlite"
	} else if dbBranch == "" || dbBranch == "sqlite" {
		dbBranch = globalCfg.DefaultMariaDB
		if dbBranch == "" {
			dbBranch = "11.4"
		}
	}

	tablePrefix := strings.TrimSpace(meta.TablePrefix)
	if tablePrefix == "" {
		tablePrefix = "wp_"
	}
	for _, s := range []string{phpBranch, dbMode, dbBranch, tablePrefix, meta.AdminUser} {
		for _, r := range s {
			if r < 0x20 || r == 0x7f {
				return ImportArchiveResult{}, ipc.NewError(
					ipc.CodeInvalidArgument,
					"Archive sleek-export.json contains invalid control characters.",
					"Export a clean archive from SleekLocal and retry.",
					false,
				)
			}
		}
	}

	// Ensure requested PHP runtime (and SQLite drop-in if needed) is installed.
	rtManifest, _, _, _, err := runtimes.LoadEffectiveManifest(paths, sleeklocal.EmbeddedRuntimesJSON, sleeklocal.EmbeddedRuntimesSig, runtimes.TrustedPublicKeys)
	if err != nil {
		return ImportArchiveResult{}, err
	}
	rtMgr := runtimes.NewManager(paths, rtManifest, nil)
	if phpEntry, ok := rtManifest.FindByID("php-" + phpBranch); ok {
		if _, err := rtMgr.EnsureInstalled(ctx, phpEntry); err != nil {
			return ImportArchiveResult{}, err
		}
	}

	port := opts.FixedPort
	if port <= 0 {
		var pErr error
		port, pErr = AllocateSitePort(opts.UsedPorts)
		if pErr != nil {
			return ImportArchiveResult{}, pErr
		}
	}

	var (
		createdDir    bool
		createdDB     bool
		mariaDBPort   int
		mariaDBRootPW string
	)
	rollback := func() {
		if createdDB && mariaDBPort > 0 && mariaDBRootPW != "" {
			_ = DropMariaDBSite(context.Background(), paths, dbBranch, mariaDBPort, mariaDBRootPW, opts.Slug)
		}
		_ = os.Remove(dstSP.HostKeyFile)
		_ = os.Remove(dstSP.LoginTokFile)
		if createdDir {
			_ = SafeRemoveSiteDir(dstSP.Root)
		}
	}

	if err := dstSP.EnsureDirs(); err != nil {
		return ImportArchiveResult{}, err
	}
	createdDir = true

	progress("extracting_archive", 30)
	extractedDBPath := filepath.Join(paths.TmpDir, fmt.Sprintf("import-%s-%d-%s", opts.Slug, time.Now().UnixNano(), filepath.Base(meta.DBFile)))
	defer os.Remove(extractedDBPath)

	if err := extractExportZipSafe(absZip, dstSP.PublicDir, meta.DBFile, extractedDBPath); err != nil {
		rollback()
		return ImportArchiveResult{}, ipc.NewError(
			ipc.CodeInternalError,
			fmt.Sprintf("Failed to extract archive %s: %v", filepath.Base(absZip), err),
			"Verify the archive is intact and free disk space is available; partial files were rolled back.",
			false,
		)
	}
	removeSleekMUPlugins(dstSP.PublicDir)

	progress("provisioning_database", 55)
	var dstDBSec SiteDBSecrets
	var wpCfgOpts WPConfigOptions

	if dbMode == "mariadb" {
		mPort, _, _, err := mariadbMgr.EnsureRunning(ctx, dbBranch)
		if err != nil {
			rollback()
			return ImportArchiveResult{}, err
		}
		mariaDBPort = mPort
		rootPW, err := mariadbMgr.RootPassword()
		if err != nil {
			rollback()
			return ImportArchiveResult{}, err
		}
		mariaDBRootPW = rootPW

		sec, err := ProvisionMariaDBSite(ctx, paths, dbBranch, mariaDBPort, mariaDBRootPW, opts.Slug)
		if err != nil {
			rollback()
			return ImportArchiveResult{}, err
		}
		createdDB = true
		dstDBSec = sec
		if err := SaveSiteDBSecrets(dstSP.SecretsFile, sec); err != nil {
			rollback()
			return ImportArchiveResult{}, err
		}
		if err := importMariaDBForClone(ctx, paths, dbBranch, mariaDBPort, sec.DBUser, sec.DBPassword, sec.DBName, extractedDBPath); err != nil {
			rollback()
			return ImportArchiveResult{}, ipc.NewError(
				ipc.CodeInternalError,
				fmt.Sprintf("Failed to import archive SQL database: %v", err),
				"Verify the archive's database.sql is valid; partial site state was rolled back.",
				false,
			)
		}
		wpCfgOpts = WPConfigOptions{
			DBMode:      "mariadb",
			DBName:      sec.DBName,
			DBUser:      sec.DBUser,
			DBPassword:  sec.DBPassword,
			DBHost:      fmt.Sprintf("127.0.0.1:%d", mariaDBPort),
			TablePrefix: tablePrefix,
		}
	} else {
		sqEntry, ok := rtManifest.FindByID("wp-sqlite-integration")
		if !ok {
			rollback()
			return ImportArchiveResult{}, ipc.NewError(ipc.CodeRuntimeMissing, "wp-sqlite-integration missing from runtimes.json.", "Run `slpress runtimes update`.", false)
		}
		sqRes, err := rtMgr.EnsureInstalled(ctx, sqEntry)
		if err != nil {
			rollback()
			return ImportArchiveResult{}, err
		}
		if err := InstallSQLiteDropIn(dstSP.PublicDir, sqRes.PrimaryBinary); err != nil {
			rollback()
			return ImportArchiveResult{}, err
		}
		dstSQLite := filepath.Join(dstSP.PublicDir, "wp-content", "database", ".ht.sqlite")
		if err := copyFileSimple(extractedDBPath, dstSQLite); err != nil {
			rollback()
			return ImportArchiveResult{}, err
		}
		wpCfgOpts = WPConfigOptions{
			DBMode:      "sqlite",
			TablePrefix: tablePrefix,
		}
	}

	// Regenerate wp-config.php with 8 brand-new cryptographic salts!
	progress("regenerating_salts", 75)
	if err := WriteWPConfig(dstSP.PublicDir, wpCfgOpts); err != nil {
		rollback()
		return ImportArchiveResult{}, err
	}
	if err := InstallMUPlugins(dstSP); err != nil {
		rollback()
		return ImportArchiveResult{}, err
	}

	workers := globalCfg.PHPWorkersPerSite
	if workers <= 0 {
		workers = 2
	}
	adminUser := strings.TrimSpace(meta.AdminUser)
	if adminUser == "" {
		adminUser = "admin"
	}
	wpVer := strings.TrimSpace(meta.WPVersion)
	if wpVer == "" {
		wpVer = "unknown"
	}
	now := time.Now().UTC().Format(time.RFC3339)
	manifest := config.SiteManifest{
		Slug:              opts.Slug,
		Port:              port,
		PHPVersion:        phpBranch,
		DBMode:            dbMode,
		DBVersion:         dbBranch,
		DBName:            dstDBSec.DBName,
		DBUser:            dstDBSec.DBUser,
		DBROUser:          dstDBSec.DBROUser,
		WPVersion:         wpVer,
		AdminUser:         adminUser,
		Protected:         false,
		MemoryLimit:       "256M",
		MaxExecutionTime:  120,
		UploadMaxFilesize: "128M",
		Workers:           workers,
		CreatedAt:         now,
		UpdatedAt:         now,
	}

	if _, err := supervisor.GeneratePHPIni(paths, manifest, dstSP); err != nil {
		rollback()
		return ImportArchiveResult{}, err
	}

	oldURL := strings.TrimRight(strings.TrimSpace(meta.SourceURL), "/")
	if oldURL == "" {
		oldURL = detectImportedSiteURL(ctx, paths, manifest, dstSP, "", parsedSourceWPConfig{})
	}
	newURL := manifest.URL()

	var replaceRes URLReplaceResult
	if oldURL != "" && !strings.EqualFold(oldURL, newURL) {
		progress("replacing_urls", 88)
		replaceRes, err = ReplaceSiteURL(ctx, paths, manifest, dstSP, oldURL, newURL)
		if err != nil {
			rollback()
			return ImportArchiveResult{}, err
		}
	} else {
		_, _ = RunWPCLI(ctx, paths, manifest, dstSP, []string{"option", "update", "home", newURL}, DefaultWPCLIOutputLimit)
		_, _ = RunWPCLI(ctx, paths, manifest, dstSP, []string{"option", "update", "siteurl", newURL}, DefaultWPCLIOutputLimit)
	}

	if vRes, vErr := RunWPCLI(ctx, paths, manifest, dstSP, []string{"core", "version"}, DefaultWPCLIOutputLimit); vErr == nil && vRes.ExitCode == 0 {
		if v := strings.TrimSpace(vRes.Stdout); v != "" {
			manifest.WPVersion = v
		}
	}

	if err := config.SaveSiteManifest(dstSP.ManifestFile, manifest); err != nil {
		rollback()
		return ImportArchiveResult{}, err
	}

	progress("completed", 100)
	return ImportArchiveResult{
		Manifest:      manifest,
		SitePaths:     dstSP,
		SourceKind:    meta.Kind,
		BlueprintName: opts.BlueprintName,
		OldURL:        oldURL,
		NewURL:        newURL,
		URLReplace:    replaceRes,
		SkippedMounts: meta.Mounts,
	}, nil
}

// ListBlueprints lists all reusable blueprint archives stored under <SLPRESS_HOME>\blueprints\.
func ListBlueprints(paths config.Paths) ([]BlueprintInfo, error) {
	entries, err := os.ReadDir(paths.BlueprintsDir)
	if err != nil {
		if os.IsNotExist(err) {
			return []BlueprintInfo{}, nil
		}
		return nil, err
	}
	out := make([]BlueprintInfo, 0, len(entries))
	for _, ent := range entries {
		if ent.IsDir() || !strings.HasSuffix(strings.ToLower(ent.Name()), ".zip") {
			continue
		}
		full := filepath.Join(paths.BlueprintsDir, ent.Name())
		name := strings.TrimSuffix(ent.Name(), filepath.Ext(ent.Name()))
		info, iErr := ent.Info()
		var sizeBytes int64
		var modTime string
		if iErr == nil {
			sizeBytes = info.Size()
			modTime = info.ModTime().UTC().Format(time.RFC3339)
		}
		bp := BlueprintInfo{
			Name:      name,
			ZipPath:   full,
			SizeBytes: sizeBytes,
			CreatedAt: modTime,
		}
		if meta, mErr := ReadExportMetadataFromZip(full); mErr == nil {
			metaCopy := meta
			bp.Metadata = &metaCopy
			bp.SourceSlug = meta.SourceSlug
			bp.PHPVersion = meta.PHPVersion
			bp.DBMode = meta.DBMode
			bp.WPVersion = meta.WPVersion
			bp.Sanitized = meta.Sanitized
			if meta.CreatedAt != "" {
				bp.CreatedAt = meta.CreatedAt
			}
		}
		out = append(out, bp)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out, nil
}

// DeleteBlueprint removes a saved blueprint archive from <SLPRESS_HOME>\blueprints\.
func DeleteBlueprint(paths config.Paths, name string) (string, int64, error) {
	bpPath, err := BlueprintZipPath(paths, name)
	if err != nil {
		return "", 0, err
	}
	fi, err := os.Stat(bpPath)
	if err != nil {
		if os.IsNotExist(err) {
			return "", 0, ipc.NewError(
				ipc.CodeInvalidArgument,
				fmt.Sprintf("Blueprint %q does not exist.", name),
				"Run `slpress blueprint list` to see available blueprints.",
				false,
			)
		}
		return "", 0, err
	}
	size := fi.Size()
	if err := os.Remove(bpPath); err != nil {
		return "", 0, fmt.Errorf("delete blueprint %q: %w", name, err)
	}
	return bpPath, size, nil
}

// ReadExportMetadataFromZip parses `sleek-export.json` inside a site export or blueprint zip.
func ReadExportMetadataFromZip(zipPath string) (ExportMetadata, error) {
	r, err := zip.OpenReader(zipPath)
	if err != nil {
		return ExportMetadata{}, err
	}
	defer r.Close()
	for _, f := range r.File {
		if filepath.ToSlash(strings.TrimPrefix(f.Name, "./")) == "sleek-export.json" {
			rc, err := f.Open()
			if err != nil {
				return ExportMetadata{}, err
			}
			defer rc.Close()
			raw, err := io.ReadAll(io.LimitReader(rc, 2<<20))
			if err != nil {
				return ExportMetadata{}, err
			}
			var meta ExportMetadata
			if err := json.Unmarshal(raw, &meta); err != nil {
				return ExportMetadata{}, err
			}
			if meta.DBFile == "" {
				meta.DBFile = "database.sql"
			}
			return meta, nil
		}
	}
	return ExportMetadata{}, fmt.Errorf("missing sleek-export.json")
}

func writeExportZip(zipPath, publicDir, dbEntryName, dbArtifactPath string, meta ExportMetadata) (filesCount, skippedJunctions, skippedMU int, err error) {
	zf, err := os.OpenFile(zipPath, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		return 0, 0, 0, err
	}
	zw := zip.NewWriter(zf)
	defer func() {
		if err != nil {
			_ = zw.Close()
			_ = zf.Close()
		}
	}()

	// 1. Write sleek-export.json.
	metaBytes, err := json.MarshalIndent(meta, "", "  ")
	if err != nil {
		return 0, 0, 0, err
	}
	mw, err := zw.Create("sleek-export.json")
	if err != nil {
		return 0, 0, 0, err
	}
	if _, err := mw.Write(metaBytes); err != nil {
		return 0, 0, 0, err
	}

	// 2. Write database artifact (database.sql or database.sqlite).
	if err := addFileToZip(zw, dbArtifactPath, dbEntryName); err != nil {
		return 0, 0, 0, fmt.Errorf("add %s to zip: %w", dbEntryName, err)
	}

	// 3. Walk public/ excluding sleek-*.php, wp-content/cache/, .git/, and NTFS junctions.
	walkErr := filepath.WalkDir(publicDir, func(p string, d os.DirEntry, wErr error) error {
		if wErr != nil {
			return wErr
		}
		if p == publicDir {
			return nil
		}
		rel, rErr := filepath.Rel(publicDir, p)
		if rErr != nil {
			return rErr
		}
		slashRel := filepath.ToSlash(rel)
		lowerRel := strings.ToLower(slashRel)
		baseLower := strings.ToLower(d.Name())

		// CRITICAL: Skip NTFS junctions/reparse points cleanly (recorded in sleek-export.json).
		if isRP, _ := IsReparsePoint(p); isRP {
			skippedJunctions++
			if d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}

		if d.IsDir() {
			if baseLower == ".git" || lowerRel == "wp-content/cache" || lowerRel == "wp-content/et-cache" || lowerRel == "logs" {
				return filepath.SkipDir
			}
			if meta.DBFile == "database.sqlite" && lowerRel == "wp-content/database" {
				return filepath.SkipDir
			}
			return nil
		}

		// Exclude host-gated SleekLocal MU-plugins strictly.
		if strings.HasPrefix(lowerRel, "wp-content/mu-plugins/sleek-") && strings.HasSuffix(lowerRel, ".php") {
			skippedMU++
			return nil
		}
		if strings.HasPrefix(lowerRel, "wp-content/debug.log") {
			return nil
		}

		if err := addFileToZip(zw, p, "public/"+slashRel); err != nil {
			return err
		}
		filesCount++
		return nil
	})
	if walkErr != nil {
		return filesCount, skippedJunctions, skippedMU, walkErr
	}

	if err := zw.Close(); err != nil {
		_ = zf.Close()
		return filesCount, skippedJunctions, skippedMU, err
	}
	if err := zf.Close(); err != nil {
		return filesCount, skippedJunctions, skippedMU, err
	}
	return filesCount, skippedJunctions, skippedMU, nil
}

func addFileToZip(zw *zip.Writer, srcPath, zipName string) error {
	fi, err := os.Stat(srcPath)
	if err != nil {
		return err
	}
	hdr, err := zip.FileInfoHeader(fi)
	if err != nil {
		return err
	}
	hdr.Name = zipName
	hdr.Method = zip.Deflate
	w, err := zw.CreateHeader(hdr)
	if err != nil {
		return err
	}
	in, err := os.Open(srcPath)
	if err != nil {
		return err
	}
	defer in.Close()
	_, err = io.Copy(w, in)
	return err
}

func extractExportZipSafe(zipPath, dstPublicDir, dbEntryName, dstDBPath string) error {
	r, err := zip.OpenReader(zipPath)
	if err != nil {
		return err
	}
	defer r.Close()

	absPublic, err := filepath.Abs(dstPublicDir)
	if err != nil {
		return err
	}
	publicPrefix := absPublic + string(os.PathSeparator)
	foundDB := false

	for _, f := range r.File {
		name := filepath.ToSlash(strings.TrimPrefix(f.Name, "./"))
		if name == "" || name == "sleek-export.json" {
			continue
		}
		if name == dbEntryName {
			if err := extractSingleZipFile(f, dstDBPath); err != nil {
				return err
			}
			foundDB = true
			continue
		}
		if !strings.HasPrefix(name, "public/") {
			continue
		}
		rel := strings.TrimPrefix(name, "public/")
		if rel == "" {
			continue
		}
		// Reject Zip-Slip traversal strictly.
		if strings.Contains(rel, "..") {
			return fmt.Errorf("zip-slip path rejected: %s", f.Name)
		}
		target := filepath.Join(absPublic, filepath.FromSlash(rel))
		absTarget, err := filepath.Abs(target)
		if err != nil {
			return err
		}
		if !strings.HasPrefix(strings.ToLower(absTarget), strings.ToLower(publicPrefix)) {
			return fmt.Errorf("zip-slip target rejected: %s", f.Name)
		}
		if f.FileInfo().IsDir() {
			if err := os.MkdirAll(absTarget, 0o755); err != nil {
				return err
			}
			continue
		}
		if err := os.MkdirAll(filepath.Dir(absTarget), 0o755); err != nil {
			return err
		}
		if err := extractSingleZipFile(f, absTarget); err != nil {
			return err
		}
	}

	if !foundDB {
		return fmt.Errorf("archive missing expected database entry %q", dbEntryName)
	}
	return nil
}

func extractSingleZipFile(f *zip.File, dstPath string) error {
	rc, err := f.Open()
	if err != nil {
		return err
	}
	defer rc.Close()
	out, err := os.OpenFile(dstPath, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o644)
	if err != nil {
		return err
	}
	_, copyErr := io.Copy(out, rc)
	closeErr := out.Close()
	if copyErr != nil {
		return copyErr
	}
	return closeErr
}

// sanitizeMariaDBDump loads rawDump into a temporary isolated scratch DB on shared MariaDB,
// strips non-admin users, customer emails, WooCommerce orders/sessions, resets the admin password,
// exports the sanitized SQL to outDump, and drops the scratch DB. Source DB is NEVER modified.
func sanitizeMariaDBDump(
	ctx context.Context,
	paths config.Paths,
	manifest config.SiteManifest,
	mariaDBPort int,
	rootPW string,
	tablePrefix string,
	rawDump string,
	outDump string,
) (SanitizeSummary, string, error) {
	branch := manifest.DBVersion
	if branch == "" {
		branch = "11.4"
	}
	var rb [4]byte
	_, _ = rand.Read(rb[:])
	scratchDB := "sleek_san_" + hex.EncodeToString(rb[:])

	newDevPass, err := randomHex(10)
	if err != nil {
		return SanitizeSummary{}, "", err
	}
	pwHash, err := hashWordPressPassword(ctx, paths, manifest.PHPVersion, newDevPass)
	if err != nil {
		return SanitizeSummary{}, "", err
	}

	// Create temporary scratch database and guarantee cleanup.
	createSQL := fmt.Sprintf("CREATE DATABASE `%s` CHARACTER SET utf8mb4 COLLATE utf8mb4_unicode_ci;", scratchDB)
	if _, err := runMariaDBRootSQL(ctx, paths, branch, mariaDBPort, rootPW, "", createSQL); err != nil {
		return SanitizeSummary{}, "", fmt.Errorf("create scratch sanitize DB: %w", err)
	}
	defer func() {
		_, _ = runMariaDBRootSQL(context.Background(), paths, branch, mariaDBPort, rootPW, "", fmt.Sprintf("DROP DATABASE IF EXISTS `%s`;", scratchDB))
	}()

	if err := importMariaDBForClone(ctx, paths, branch, mariaDBPort, "root", rootPW, scratchDB, rawDump); err != nil {
		return SanitizeSummary{}, "", fmt.Errorf("import into scratch sanitize DB: %w", err)
	}

	// Compute counts before sanitization and perform deterministic cleanup.
	p := sanitizeTablePrefix(tablePrefix)
	sanSummary := SanitizeSummary{
		AnonymizedEmails:   true,
		AdminPasswordReset: true,
	}

	// Count non-admin users to be removed.
	countUsersSQL := fmt.Sprintf(
		"SELECT COUNT(*) FROM `%susers` WHERE ID NOT IN (SELECT user_id FROM `%susermeta` WHERE meta_key = '%scapabilities' AND meta_value LIKE '%%administrator%%');",
		p, p, p,
	)
	if out, err := runMariaDBRootSQL(ctx, paths, branch, mariaDBPort, rootPW, scratchDB, countUsersSQL); err == nil {
		_, _ = fmt.Sscanf(strings.TrimSpace(out), "%d", &sanSummary.RemovedNonAdminUsers)
	}

	// Count legacy + HPOS WooCommerce orders if tables exist.
	if out, err := runMariaDBRootSQL(ctx, paths, branch, mariaDBPort, rootPW, scratchDB, fmt.Sprintf(
		"SELECT COUNT(*) FROM `%sposts` WHERE post_type IN ('shop_order','shop_order_refund','shop_order_placehold','shop_subscription');", p,
	)); err == nil {
		var c int
		_, _ = fmt.Sscanf(strings.TrimSpace(out), "%d", &c)
		sanSummary.StrippedWCOrders += c
	}
	if out, err := runMariaDBRootSQL(ctx, paths, branch, mariaDBPort, rootPW, scratchDB, fmt.Sprintf(
		"SELECT COUNT(*) FROM `%swc_orders`;", p,
	)); err == nil {
		var c int
		_, _ = fmt.Sscanf(strings.TrimSpace(out), "%d", &c)
		sanSummary.StrippedWCOrders += c
	}

	// Core WordPress sanitization SQL.
	coreSQL := fmt.Sprintf(`
CREATE TEMPORARY TABLE _sleek_keep_admins AS
  SELECT DISTINCT user_id AS ID FROM %susermeta WHERE meta_key = '%scapabilities' AND meta_value LIKE '%%administrator%%';
INSERT IGNORE INTO _sleek_keep_admins SELECT MIN(ID) FROM %susers WHERE NOT EXISTS (SELECT 1 FROM _sleek_keep_admins);
DELETE FROM %susermeta WHERE user_id NOT IN (SELECT ID FROM _sleek_keep_admins);
DELETE FROM %susers WHERE ID NOT IN (SELECT ID FROM _sleek_keep_admins);
DELETE FROM %susermeta WHERE meta_key IN ('session_tokens', 'billing_email', 'billing_phone', 'billing_address_1', 'billing_address_2', 'shipping_address_1', 'shipping_address_2');
UPDATE %susers SET user_pass = '%s', user_email = CONCAT('admin-', ID, '@blueprint.test'), user_activation_key = '';
UPDATE %soptions SET option_value = 'admin@blueprint.test' WHERE option_name IN ('admin_email', 'new_admin_email');
UPDATE %scomments SET comment_author_email = 'anon@blueprint.test', comment_author_IP = '127.0.0.1';
DELETE FROM %spostmeta WHERE post_id IN (SELECT ID FROM %sposts WHERE post_type IN ('shop_order','shop_order_refund','shop_order_placehold','shop_subscription'));
DELETE FROM %sposts WHERE post_type IN ('shop_order','shop_order_refund','shop_order_placehold','shop_subscription');
`,
		quoteIdent(p), p, quoteIdent(p),
		quoteIdent(p), quoteIdent(p), quoteIdent(p),
		quoteIdent(p), escapeSQLString(pwHash),
		quoteIdent(p), quoteIdent(p),
		quoteIdent(p), quoteIdent(p), quoteIdent(p),
	)
	if _, err := runMariaDBRootSQL(ctx, paths, branch, mariaDBPort, rootPW, scratchDB, coreSQL); err != nil {
		return SanitizeSummary{}, "", fmt.Errorf("sanitize core tables: %w", err)
	}

	// Truncate optional WooCommerce order/session/customer tables if present in this DB.
	wcTables := []string{
		"woocommerce_sessions",
		"woocommerce_order_items",
		"woocommerce_order_itemmeta",
		"woocommerce_payment_tokens",
		"woocommerce_payment_tokenmeta",
		"wc_orders",
		"wc_orders_meta",
		"wc_order_addresses",
		"wc_order_operational_data",
		"wc_order_stats",
		"wc_order_product_lookup",
		"wc_order_coupon_lookup",
		"wc_order_tax_lookup",
		"wc_customer_lookup",
	}
	for _, tbl := range wcTables {
		fullTbl := p + tbl
		checkSQL := fmt.Sprintf("SELECT TABLE_NAME FROM information_schema.TABLES WHERE TABLE_SCHEMA='%s' AND TABLE_NAME='%s';", scratchDB, fullTbl)
		out, err := runMariaDBRootSQL(ctx, paths, branch, mariaDBPort, rootPW, scratchDB, checkSQL)
		if err == nil && strings.TrimSpace(out) != "" {
			if _, tErr := runMariaDBRootSQL(ctx, paths, branch, mariaDBPort, rootPW, scratchDB, fmt.Sprintf("DELETE FROM `%s`;", fullTbl)); tErr == nil {
				if tbl == "woocommerce_sessions" {
					sanSummary.StrippedWCSessions = true
				}
			}
		}
	}

	if err := exportMariaDBForClone(ctx, paths, branch, mariaDBPort, "root", rootPW, scratchDB, outDump); err != nil {
		return SanitizeSummary{}, "", fmt.Errorf("export sanitized SQL: %w", err)
	}
	return sanSummary, newDevPass, nil
}

// sanitizeSQLiteFile runs sanitization directly on a copied temporary SQLite file via the site's php.exe
// (so internal/sites stays free of modernc.org/sqlite).
func sanitizeSQLiteFile(
	ctx context.Context,
	paths config.Paths,
	manifest config.SiteManifest,
	tablePrefix string,
	sqliteFile string,
) (SanitizeSummary, string, error) {
	newDevPass, err := randomHex(10)
	if err != nil {
		return SanitizeSummary{}, "", err
	}
	pwHash, err := hashWordPressPassword(ctx, paths, manifest.PHPVersion, newDevPass)
	if err != nil {
		return SanitizeSummary{}, "", err
	}
	phpExe := filepath.Join(paths.PHPDir, manifest.PHPVersion, "php.exe")
	if manifest.PHPVersion == "" {
		phpExe = filepath.Join(paths.PHPDir, "8.4", "php.exe")
	}
	p := sanitizeTablePrefix(tablePrefix)

	phpScript := `
$dbPath = $argv[1];
$p = $argv[2];
$hash = $argv[3];
$pdo = new PDO('sqlite:' . $dbPath);
$pdo->setAttribute(PDO::ATTR_ERRMODE, PDO::ERRMODE_EXCEPTION);
$admins = $pdo->query("SELECT DISTINCT user_id FROM \"{$p}usermeta\" WHERE meta_key = '{$p}capabilities' AND meta_value LIKE '%administrator%'")->fetchAll(PDO::FETCH_COLUMN);
if (empty($admins)) {
  $first = $pdo->query("SELECT MIN(ID) FROM \"{$p}users\"")->fetchColumn();
  if ($first) { $admins = [$first]; }
}
$keepList = implode(',', array_map('intval', $admins));
$removedUsers = 0;
if ($keepList !== '') {
  $removedUsers = (int) $pdo->exec("DELETE FROM \"{$p}users\" WHERE ID NOT IN ({$keepList})");
  $pdo->exec("DELETE FROM \"{$p}usermeta\" WHERE user_id NOT IN ({$keepList})");
}
$pdo->exec("DELETE FROM \"{$p}usermeta\" WHERE meta_key IN ('session_tokens','billing_email','billing_phone')");
$stmt = $pdo->prepare("UPDATE \"{$p}users\" SET user_pass = ?, user_email = 'admin-' || ID || '@blueprint.test', user_activation_key = ''");
$stmt->execute([$hash]);
$pdo->exec("UPDATE \"{$p}options\" SET option_value = 'admin@blueprint.test' WHERE option_name IN ('admin_email','new_admin_email')");
$pdo->exec("UPDATE \"{$p}comments\" SET comment_author_email = 'anon@blueprint.test', comment_author_IP = '127.0.0.1'");
$strippedOrders = (int) $pdo->exec("DELETE FROM \"{$p}posts\" WHERE post_type IN ('shop_order','shop_order_refund','shop_order_placehold','shop_subscription')");
$tables = $pdo->query("SELECT name FROM sqlite_master WHERE type='table'")->fetchAll(PDO::FETCH_COLUMN);
$sessions = false;
foreach (['woocommerce_sessions','woocommerce_order_items','woocommerce_order_itemmeta','wc_orders','wc_orders_meta','wc_order_addresses','wc_customer_lookup'] as $t) {
  $ft = $p . $t;
  if (in_array($ft, $tables, true)) {
    if ($t === 'wc_orders') { $strippedOrders += (int) $pdo->query("SELECT COUNT(*) FROM \"{$ft}\"")->fetchColumn(); }
    $pdo->exec("DELETE FROM \"{$ft}\"");
    if ($t === 'woocommerce_sessions') { $sessions = true; }
  }
}
echo json_encode(['removed_non_admin_users'=>$removedUsers,'stripped_wc_orders'=>$strippedOrders,'stripped_wc_sessions'=>$sessions,'anonymized_emails'=>true,'admin_password_reset'=>true]);
`
	var stdout, stderr bytes.Buffer
	cmd := exec.CommandContext(ctx, phpExe, "-r", phpScript, "--", sqliteFile, p, pwHash)
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
	if err := cmd.Run(); err != nil {
		return SanitizeSummary{}, "", fmt.Errorf("sanitize sqlite database: %v (%s)", err, strings.TrimSpace(stderr.String()))
	}
	var sum SanitizeSummary
	if err := json.Unmarshal(bytes.TrimSpace(stdout.Bytes()), &sum); err != nil {
		sum = SanitizeSummary{AnonymizedEmails: true, AdminPasswordReset: true}
	}
	return sum, newDevPass, nil
}

func hashWordPressPassword(ctx context.Context, paths config.Paths, phpBranch, plainPassword string) (string, error) {
	if phpBranch == "" {
		phpBranch = "8.4"
	}
	phpExe := filepath.Join(paths.PHPDir, phpBranch, "php.exe")
	var stdout, stderr bytes.Buffer
	// WordPress 6.8+ and 7.x natively verify standard PHP bcrypt ($2y$) hashes in wp_check_password().
	cmd := exec.CommandContext(ctx, phpExe, "-r", "echo password_hash($argv[1], PASSWORD_BCRYPT);", "--", plainPassword)
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
	if err := cmd.Run(); err != nil {
		return "", fmt.Errorf("hash dev password via php: %v (%s)", err, strings.TrimSpace(stderr.String()))
	}
	h := strings.TrimSpace(stdout.String())
	if h == "" {
		return "", fmt.Errorf("php returned empty password hash")
	}
	return h, nil
}

func runMariaDBRootSQL(ctx context.Context, paths config.Paths, branch string, port int, rootPW, dbName, sqlText string) (string, error) {
	cliExe := filepath.Join(paths.MariaDBDir, branch, "bin", "mariadb.exe")
	args := []string{
		"--protocol=TCP", "--host=127.0.0.1", fmt.Sprintf("--port=%d", port),
		"--user=root", "--batch", "--skip-column-names", "--default-character-set=utf8mb4",
	}
	if dbName != "" {
		args = append(args, dbName)
	}
	var stdout, stderr bytes.Buffer
	cmd := exec.CommandContext(ctx, cliExe, args...)
	cmd.Stdin = strings.NewReader(sqlText)
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	cmd.Env = supervisor.MergeEnv(os.Environ(), map[string]string{
		"MYSQL_PWD": rootPW,
		"TEMP":      paths.TmpMariaDB,
		"TMP":       paths.TmpMariaDB,
	})
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
	if err := cmd.Run(); err != nil {
		return "", fmt.Errorf("%v (%s)", err, strings.TrimSpace(stderr.String()))
	}
	return stdout.String(), nil
}

func sanitizeTablePrefix(prefix string) string {
	var b strings.Builder
	for _, r := range prefix {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '_' {
			b.WriteRune(r)
		}
	}
	if b.Len() == 0 {
		return "wp_"
	}
	return b.String()
}

func quoteIdent(prefix string) string {
	return prefix
}

func copyFileSimple(src, dst string) error {
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		return err
	}
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.OpenFile(dst, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}
	_, copyErr := io.Copy(out, in)
	closeErr := out.Close()
	if copyErr != nil {
		return copyErr
	}
	return closeErr
}

func moveFileCrossVolume(src, dst string) error {
	if err := os.Rename(src, dst); err == nil {
		return nil
	}
	if err := copyFileSimple(src, dst); err != nil {
		return err
	}
	_ = os.Remove(src)
	return nil
}
