//go:build windows

package sites

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"syscall"
	"time"

	"github.com/SleekEngine/sleeklocal-press/internal/config"
	"github.com/SleekEngine/sleeklocal-press/internal/ipc"
	"github.com/SleekEngine/sleeklocal-press/internal/supervisor"
)

// ImportLocalWPOptions configures a non-destructive LocalWP site import.
type ImportLocalWPOptions struct {
	Folder     string
	Slug       string
	PHPVersion string
	FixedPort  int
	UsedPorts  map[int]bool
	ProgressFn func(stage string, progress int)
}

// ImportLocalWPResult summarizes a completed LocalWP import.
type ImportLocalWPResult struct {
	Manifest        config.SiteManifest
	SitePaths       config.SitePaths
	SourceFolder    string
	SQLSource       string // "live_mysql" or "app_sql_files"
	SQLFiles        []string
	OldURL          string
	NewURL          string
	StaleSQLWarning string
	Warnings        []string
	URLReplace      URLReplaceResult
}

var (
	reWPDefineSingle = regexp.MustCompile(`(?i)define\s*\(\s*['"]([A-Z0-9_]+)['"]\s*,\s*'((?:\\'|[^'])*)'\s*\)`)
	reWPDefineDouble = regexp.MustCompile(`(?i)define\s*\(\s*['"]([A-Z0-9_]+)['"]\s*,\s*"((?:\\"|[^"])*)"\s*\)`)
	reTablePrefix    = regexp.MustCompile(`\$table_prefix\s*=\s*['"]([A-Za-z0-9_]+)['"]\s*;`)
)

// DeriveSlugFromFolder converts a LocalWP folder name into a valid SleekLocal slug.
func DeriveSlugFromFolder(folder string) string {
	base := strings.ToLower(strings.TrimSpace(filepath.Base(filepath.Clean(folder))))
	var b strings.Builder
	prevDash := false
	for _, r := range base {
		switch {
		case r >= 'a' && r <= 'z', r >= '0' && r <= '9':
			b.WriteRune(r)
			prevDash = false
		default:
			if !prevDash && b.Len() > 0 {
				b.WriteByte('-')
				prevDash = true
			}
		}
	}
	s := strings.Trim(b.String(), "-")
	if s == "" || s[0] < 'a' || s[0] > 'z' {
		s = "site-" + s
		s = strings.TrimRight(s, "-")
	}
	if len(s) < 2 {
		s = s + "-wp"
	}
	if len(s) > 31 {
		s = strings.TrimRight(s[:31], "-")
	}
	return s
}

// ImportLocalWP non-destructively imports an existing LocalWP site folder into SleekLocal.
// Source files are strictly read-only. On any error, half-created site directories, host keys,
// and MariaDB databases/users are automatically rolled back.
func ImportLocalWP(
	ctx context.Context,
	paths config.Paths,
	globalCfg config.GlobalConfig,
	mariadbMgr *supervisor.MariaDBManager,
	opts ImportLocalWPOptions,
) (ImportLocalWPResult, error) {
	progress := func(stage string, pct int) {
		if opts.ProgressFn != nil {
			opts.ProgressFn(stage, pct)
		}
	}

	srcFolder, err := filepath.Abs(strings.TrimSpace(opts.Folder))
	if err != nil || srcFolder == "" {
		return ImportLocalWPResult{}, ipc.NewError(
			ipc.CodeInvalidArgument,
			"Invalid LocalWP folder path.",
			"Provide the path to a LocalWP site folder containing app/public.",
			false,
		)
	}

	fi, err := os.Stat(srcFolder)
	if err != nil || !fi.IsDir() {
		return ImportLocalWPResult{}, ipc.NewError(
			ipc.CodeInvalidArgument,
			fmt.Sprintf("LocalWP folder %q does not exist or is not a directory.", srcFolder),
			"Check the folder path (e.g., C:\\Users\\<you>\\Local Sites\\<site> or a backup folder).",
			false,
		)
	}

	srcPublic := filepath.Join(srcFolder, "app", "public")
	if pfi, pErr := os.Stat(srcPublic); pErr != nil || !pfi.IsDir() {
		return ImportLocalWPResult{}, ipc.NewError(
			ipc.CodeInvalidArgument,
			fmt.Sprintf("Not a valid LocalWP site folder: missing %s.", srcPublic),
			"Point `slpress import-localwp` at the root LocalWP site folder containing `app\\public` and `app\\sql`.",
			false,
		)
	}

	slug := strings.TrimSpace(opts.Slug)
	if slug == "" {
		slug = DeriveSlugFromFolder(srcFolder)
	}
	if err := config.ValidateSlug(slug); err != nil {
		return ImportLocalWPResult{}, err
	}

	dstSP := paths.SitePathsFor(slug)
	if _, err := os.Stat(dstSP.Root); err == nil {
		return ImportLocalWPResult{}, ipc.NewError(
			ipc.CodeInvalidArgument,
			fmt.Sprintf("Site directory %s already exists.", dstSP.Root),
			fmt.Sprintf("Pass `--slug <new-slug>` or delete %q first.", slug),
			false,
		)
	}

	phpBranch := strings.TrimSpace(opts.PHPVersion)
	if phpBranch == "" {
		phpBranch = globalCfg.DefaultPHP
		if phpBranch == "" {
			phpBranch = "8.4"
		}
	}
	dbBranch := globalCfg.DefaultMariaDB
	if dbBranch == "" {
		dbBranch = "11.4"
	}

	port := opts.FixedPort
	if port <= 0 {
		var pErr error
		port, pErr = AllocateSitePort(opts.UsedPorts)
		if pErr != nil {
			return ImportLocalWPResult{}, pErr
		}
	}

	progress("inspecting_localwp", 10)

	// Parse source wp-config.php (read-only) to inspect table prefix and live LocalWP MySQL info.
	srcCfg := parseSourceWPConfig(filepath.Join(srcPublic, "wp-config.php"))
	tablePrefix := srcCfg.TablePrefix
	if tablePrefix == "" {
		tablePrefix = "wp_"
	}

	// Ensure shared MariaDB is running so we have mariadb-dump / mariadb CLI and target DB ready.
	var (
		createdDir    bool
		createdDB     bool
		mariaDBPort   int
		mariaDBRootPW string
	)
	rollback := func() {
		if createdDB && mariaDBPort > 0 && mariaDBRootPW != "" {
			_ = DropMariaDBSite(context.Background(), paths, dbBranch, mariaDBPort, mariaDBRootPW, slug)
		}
		_ = os.Remove(dstSP.HostKeyFile)
		_ = os.Remove(dstSP.LoginTokFile)
		if createdDir {
			_ = SafeRemoveSiteDir(dstSP.Root)
		}
	}

	progress("preparing_database", 20)
	mPort, _, _, err := mariadbMgr.EnsureRunning(ctx, dbBranch)
	if err != nil {
		return ImportLocalWPResult{}, err
	}
	mariaDBPort = mPort
	rootPW, err := mariadbMgr.RootPassword()
	if err != nil {
		return ImportLocalWPResult{}, err
	}
	mariaDBRootPW = rootPW

	// Resolve SQL source: prefer live LocalWP MySQL dump if reachable; otherwise use app/sql/*.sql.
	sqlSource := ""
	var sqlFiles []string
	var warnings []string
	staleWarning := ""
	var tempLiveDump string

	if liveHost, livePort, ok := detectLiveLocalWPMySQL(srcFolder, srcCfg); ok && livePort != mariaDBPort {
		progress("dumping_live_localwp_mysql", 30)
		liveUser := srcCfg.DBUser
		if liveUser == "" {
			liveUser = "root"
		}
		livePass := srcCfg.DBPassword
		if livePass == "" {
			livePass = "root"
		}
		liveDB := srcCfg.DBName
		if liveDB == "" {
			liveDB = "local"
		}
		tempLiveDump = filepath.Join(paths.TmpMariaDB, fmt.Sprintf("localwp-live-%s-%d.sql", slug, time.Now().UnixNano()))
		if dumpErr := dumpExternalMySQL(ctx, paths, dbBranch, liveHost, livePort, liveUser, livePass, liveDB, tempLiveDump); dumpErr == nil {
			defer os.Remove(tempLiveDump)
			sqlSource = "live_mysql"
			sqlFiles = []string{tempLiveDump}
		} else {
			_ = os.Remove(tempLiveDump)
			warnings = append(warnings, fmt.Sprintf("Live LocalWP MySQL at %s:%d was reachable but dump failed (%v); falling back to app/sql/*.sql.", liveHost, livePort, dumpErr))
		}
	}

	if sqlSource == "" {
		appSQLDir := filepath.Join(srcFolder, "app", "sql")
		foundSQL, newestSQLMod, findErr := collectLocalWPSQLFiles(appSQLDir)
		if findErr != nil || len(foundSQL) == 0 {
			return ImportLocalWPResult{}, ipc.NewError(
				ipc.CodeInvalidArgument,
				fmt.Sprintf("No SQL dump files found in %s and no live LocalWP MySQL instance was reachable.", appSQLDir),
				"Start the site in LocalWP (or export its database into app/sql/local.sql) and retry.",
				false,
			)
		}
		if vErr := validateLocalWPSQLFiles(foundSQL); vErr != nil {
			return ImportLocalWPResult{}, vErr
		}
		sqlSource = "app_sql_files"
		sqlFiles = foundSQL

		// Check if wp-content has files modified after the newest SQL file -> plain-English stale-SQL warning.
		newestContentMod, newestContentRel := newestWPContentModTime(filepath.Join(srcPublic, "wp-content"))
		if !newestSQLMod.IsZero() && newestContentMod.After(newestSQLMod.Add(2*time.Second)) {
			staleWarning = fmt.Sprintf(
				"LocalWP SQL dump (%s, modified %s) is older than recent edits in wp-content/%s (modified %s). Some recent database changes may not be in app/sql/*.sql; start the site in LocalWP and re-import for a live dump if needed.",
				filepath.Base(foundSQL[0]),
				newestSQLMod.UTC().Format(time.RFC3339),
				filepath.ToSlash(newestContentRel),
				newestContentMod.UTC().Format(time.RFC3339),
			)
			warnings = append(warnings, staleWarning)
		}
	}

	// Create destination site directory and provision isolated MariaDB DB/users.
	if err := dstSP.EnsureDirs(); err != nil {
		return ImportLocalWPResult{}, err
	}
	createdDir = true

	progress("copying_site_files", 45)
	if err := copyPublicDirSkipJunctions(srcPublic, dstSP.PublicDir); err != nil {
		rollback()
		return ImportLocalWPResult{}, ipc.NewError(
			ipc.CodeInternalError,
			fmt.Sprintf("Failed to copy LocalWP public files: %v", err),
			"Check source permissions and free disk space; any partial files were rolled back automatically.",
			true,
		)
	}
	// Strip any pre-existing sleek-*.php MU-plugins so we install clean local copies.
	removeSleekMUPlugins(dstSP.PublicDir)

	progress("importing_database", 65)
	dstSec, err := ProvisionMariaDBSite(ctx, paths, dbBranch, mariaDBPort, mariaDBRootPW, slug)
	if err != nil {
		rollback()
		return ImportLocalWPResult{}, err
	}
	createdDB = true
	if err := SaveSiteDBSecrets(dstSP.SecretsFile, dstSec); err != nil {
		rollback()
		return ImportLocalWPResult{}, err
	}

	for _, sqlPath := range sqlFiles {
		if err := importMariaDBForClone(ctx, paths, dbBranch, mariaDBPort, dstSec.DBUser, dstSec.DBPassword, dstSec.DBName, sqlPath); err != nil {
			rollback()
			return ImportLocalWPResult{}, ipc.NewError(
				ipc.CodeInternalError,
				fmt.Sprintf("Failed to import LocalWP SQL file %s: %v", filepath.Base(sqlPath), err),
				"Verify the SQL dump is valid; the half-created site and database were automatically rolled back.",
				false,
			)
		}
	}

	// Generate fresh wp-config.php with 8 brand-new 64-char salts and preserved table prefix.
	progress("writing_wp_config", 78)
	if err := WriteWPConfig(dstSP.PublicDir, WPConfigOptions{
		DBMode:      "mariadb",
		DBName:      dstSec.DBName,
		DBUser:      dstSec.DBUser,
		DBPassword:  dstSec.DBPassword,
		DBHost:      fmt.Sprintf("127.0.0.1:%d", mariaDBPort),
		TablePrefix: tablePrefix,
	}); err != nil {
		rollback()
		return ImportLocalWPResult{}, err
	}

	if err := InstallMUPlugins(dstSP); err != nil {
		rollback()
		return ImportLocalWPResult{}, err
	}

	workers := globalCfg.PHPWorkersPerSite
	if workers <= 0 {
		workers = 2
	}
	now := time.Now().UTC().Format(time.RFC3339)
	manifest := config.SiteManifest{
		Slug:              slug,
		Port:              port,
		PHPVersion:        phpBranch,
		DBMode:            "mariadb",
		DBVersion:         dbBranch,
		DBName:            dstSec.DBName,
		DBUser:            dstSec.DBUser,
		DBROUser:          dstSec.DBROUser,
		WPVersion:         "unknown",
		AdminUser:         "admin",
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
		return ImportLocalWPResult{}, err
	}

	// Detect old URL from imported DB first, falling back to local-site.json or wp-config.php.
	oldURL := detectImportedSiteURL(ctx, paths, manifest, dstSP, srcFolder, srcCfg)
	newURL := manifest.URL()

	var replaceRes URLReplaceResult
	if oldURL != "" && !strings.EqualFold(strings.TrimRight(oldURL, "/"), strings.TrimRight(newURL, "/")) {
		progress("replacing_urls", 86)
		replaceRes, err = ReplaceSiteURL(ctx, paths, manifest, dstSP, oldURL, newURL)
		if err != nil {
			rollback()
			return ImportLocalWPResult{}, err
		}
	} else {
		_, _ = RunWPCLI(ctx, paths, manifest, dstSP, []string{"option", "update", "home", newURL}, DefaultWPCLIOutputLimit)
		_, _ = RunWPCLI(ctx, paths, manifest, dstSP, []string{"option", "update", "siteurl", newURL}, DefaultWPCLIOutputLimit)
	}

	// Detect WordPress version and primary administrator login (best-effort).
	if vRes, vErr := RunWPCLI(ctx, paths, manifest, dstSP, []string{"core", "version"}, DefaultWPCLIOutputLimit); vErr == nil && vRes.ExitCode == 0 {
		if v := strings.TrimSpace(vRes.Stdout); v != "" {
			manifest.WPVersion = v
		}
	}
	if uRes, uErr := RunWPCLI(ctx, paths, manifest, dstSP, []string{"user", "list", "--role=administrator", "--field=user_login"}, DefaultWPCLIOutputLimit); uErr == nil && uRes.ExitCode == 0 {
		lines := strings.Split(strings.ReplaceAll(strings.TrimSpace(uRes.Stdout), "\r\n", "\n"), "\n")
		if len(lines) > 0 && strings.TrimSpace(lines[0]) != "" {
			manifest.AdminUser = strings.TrimSpace(lines[0])
		}
	}

	if err := config.SaveSiteManifest(dstSP.ManifestFile, manifest); err != nil {
		rollback()
		return ImportLocalWPResult{}, err
	}

	progress("completed", 100)

	relSQLs := make([]string, 0, len(sqlFiles))
	for _, f := range sqlFiles {
		relSQLs = append(relSQLs, filepath.Base(f))
	}

	return ImportLocalWPResult{
		Manifest:        manifest,
		SitePaths:       dstSP,
		SourceFolder:    srcFolder,
		SQLSource:       sqlSource,
		SQLFiles:        relSQLs,
		OldURL:          oldURL,
		NewURL:          newURL,
		StaleSQLWarning: staleWarning,
		Warnings:        warnings,
		URLReplace:      replaceRes,
	}, nil
}

type parsedSourceWPConfig struct {
	DBName      string
	DBUser      string
	DBPassword  string
	DBHost      string
	WPHome      string
	WPSiteURL   string
	TablePrefix string
}

func parseSourceWPConfig(path string) parsedSourceWPConfig {
	raw, err := os.ReadFile(path)
	if err != nil {
		return parsedSourceWPConfig{}
	}
	text := string(raw)
	vals := make(map[string]string)
	for _, m := range reWPDefineSingle.FindAllStringSubmatch(text, -1) {
		if len(m) == 3 {
			vals[strings.ToUpper(m[1])] = strings.ReplaceAll(m[2], `\'`, `'`)
		}
	}
	for _, m := range reWPDefineDouble.FindAllStringSubmatch(text, -1) {
		if len(m) == 3 {
			key := strings.ToUpper(m[1])
			if _, exists := vals[key]; !exists {
				vals[key] = strings.ReplaceAll(m[2], `\"`, `"`)
			}
		}
	}
	prefix := ""
	if m := reTablePrefix.FindStringSubmatch(text); len(m) == 2 {
		prefix = m[1]
	}
	return parsedSourceWPConfig{
		DBName:      vals["DB_NAME"],
		DBUser:      vals["DB_USER"],
		DBPassword:  vals["DB_PASSWORD"],
		DBHost:      vals["DB_HOST"],
		WPHome:      vals["WP_HOME"],
		WPSiteURL:   vals["WP_SITEURL"],
		TablePrefix: prefix,
	}
}

func detectLiveLocalWPMySQL(srcFolder string, cfg parsedSourceWPConfig) (string, int, bool) {
	// Check DB_HOST from wp-config.php first (LocalWP commonly writes localhost:<port> or 127.0.0.1:<port>).
	hostPort := strings.TrimSpace(cfg.DBHost)
	if hostPort != "" && strings.Contains(hostPort, ":") {
		h, pStr, err := net.SplitHostPort(hostPort)
		if err == nil {
			hLower := strings.ToLower(strings.TrimSpace(h))
			if hLower == "localhost" || hLower == "127.0.0.1" {
				var port int
				if _, scanErr := fmt.Sscanf(pStr, "%d", &port); scanErr == nil && port > 0 && port <= 65535 {
					conn, dialErr := net.DialTimeout("tcp", fmt.Sprintf("127.0.0.1:%d", port), 700*time.Millisecond)
					if dialErr == nil {
						_ = conn.Close()
						return "127.0.0.1", port, true
					}
				}
			}
		}
	}
	// Check optional local-site.json for a mysqlPort field.
	raw, err := os.ReadFile(filepath.Join(srcFolder, "local-site.json"))
	if err == nil {
		var meta struct {
			MySQLPort int `json:"mysqlPort"`
		}
		if json.Unmarshal(raw, &meta) == nil && meta.MySQLPort > 0 && meta.MySQLPort <= 65535 {
			conn, dialErr := net.DialTimeout("tcp", fmt.Sprintf("127.0.0.1:%d", meta.MySQLPort), 700*time.Millisecond)
			if dialErr == nil {
				_ = conn.Close()
				return "127.0.0.1", meta.MySQLPort, true
			}
		}
	}
	return "", 0, false
}

func dumpExternalMySQL(ctx context.Context, paths config.Paths, branch, host string, port int, user, password, dbName, outPath string) error {
	dumpExe := filepath.Join(paths.MariaDBDir, branch, "bin", "mariadb-dump.exe")
	outFile, err := os.OpenFile(outPath, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}
	defer outFile.Close()

	var stderr bytes.Buffer
	cmd := exec.CommandContext(ctx, dumpExe,
		"--protocol=TCP", "--host="+host, fmt.Sprintf("--port=%d", port),
		"--user="+user, "--single-transaction", "--add-drop-table", "--routines", "--triggers",
		"--default-character-set=utf8mb4", dbName,
	)
	cmd.Stdout = outFile
	cmd.Stderr = &stderr
	cmd.Env = supervisor.MergeEnv(os.Environ(), map[string]string{
		"MYSQL_PWD": password,
		"TEMP":      paths.TmpMariaDB,
		"TMP":       paths.TmpMariaDB,
	})
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("live dump failed: %v (%s)", err, strings.TrimSpace(stderr.String()))
	}
	return nil
}

func collectLocalWPSQLFiles(sqlDir string) ([]string, time.Time, error) {
	entries, err := os.ReadDir(sqlDir)
	if err != nil {
		return nil, time.Time{}, err
	}
	var files []string
	var newest time.Time
	for _, ent := range entries {
		if ent.IsDir() {
			continue
		}
		if strings.HasSuffix(strings.ToLower(ent.Name()), ".sql") {
			full := filepath.Join(sqlDir, ent.Name())
			files = append(files, full)
			if info, err := ent.Info(); err == nil && info.ModTime().After(newest) {
				newest = info.ModTime()
			}
		}
	}
	sort.Slice(files, func(i, j int) bool {
		bi := strings.ToLower(filepath.Base(files[i]))
		bj := strings.ToLower(filepath.Base(files[j]))
		if bi == "local.sql" && bj != "local.sql" {
			return true
		}
		if bj == "local.sql" && bi != "local.sql" {
			return false
		}
		return bi < bj
	})
	return files, newest, nil
}

// validateLocalWPSQLFiles rejects 0-byte, empty, or comment-only SQL dumps lacking any CREATE TABLE
// statement before copying site files or registering a site.
func validateLocalWPSQLFiles(sqlFiles []string) error {
	if len(sqlFiles) == 0 {
		return ipc.NewError(
			ipc.CodeInvalidArgument,
			"LocalWP SQL dump list is empty.",
			"Export a valid non-empty database dump into app/sql/local.sql and retry.",
			false,
		)
	}
	var totalBytes int64
	hasCreateTable := false
	reCreateTable := regexp.MustCompile(`(?i)\bCREATE\s+TABLE\b`)

	for _, f := range sqlFiles {
		fi, err := os.Stat(f)
		if err != nil {
			return ipc.NewError(
				ipc.CodeInvalidArgument,
				fmt.Sprintf("Could not read LocalWP SQL dump %s: %v", filepath.Base(f), err),
				"Verify the SQL dump file exists and is readable.",
				false,
			)
		}
		totalBytes += fi.Size()
		if fi.Size() == 0 {
			continue
		}
		// Inspect up to the first 4 MiB of each SQL file for CREATE TABLE (all mysqldump/LocalWP dumps declare tables early).
		fh, err := os.Open(f)
		if err != nil {
			continue
		}
		buf := make([]byte, 4*1024*1024)
		n, _ := fh.Read(buf)
		_ = fh.Close()
		if reCreateTable.Match(buf[:n]) {
			hasCreateTable = true
		}
	}

	if totalBytes == 0 {
		return ipc.NewError(
			ipc.CodeInvalidArgument,
			fmt.Sprintf("LocalWP SQL dump %q is empty (0 bytes).", filepath.Base(sqlFiles[0])),
			"Export a non-empty database dump from LocalWP into app/sql/local.sql (or start the site in LocalWP) and retry.",
			false,
		)
	}
	if !hasCreateTable {
		return ipc.NewError(
			ipc.CodeInvalidArgument,
			fmt.Sprintf("LocalWP SQL dump %q contains no CREATE TABLE statements and cannot restore a WordPress database.", filepath.Base(sqlFiles[0])),
			"Provide a complete SQL dump containing WordPress table definitions (CREATE TABLE) and retry.",
			false,
		)
	}
	return nil
}

func newestWPContentModTime(wpContentDir string) (time.Time, string) {
	var newest time.Time
	var newestRel string
	_ = filepath.WalkDir(wpContentDir, func(p string, d os.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if p == wpContentDir {
			return nil
		}
		rel, rErr := filepath.Rel(wpContentDir, p)
		if rErr != nil {
			return nil
		}
		lower := strings.ToLower(filepath.ToSlash(rel))
		if d.IsDir() {
			if lower == "cache" || lower == "et-cache" {
				return filepath.SkipDir
			}
			return nil
		}
		if strings.HasPrefix(lower, "debug.log") {
			return nil
		}
		if info, iErr := d.Info(); iErr == nil && info.ModTime().After(newest) {
			newest = info.ModTime()
			newestRel = rel
		}
		return nil
	})
	return newest, newestRel
}

func detectImportedSiteURL(
	ctx context.Context,
	paths config.Paths,
	manifest config.SiteManifest,
	sp config.SitePaths,
	srcFolder string,
	cfg parsedSourceWPConfig,
) string {
	for _, opt := range []string{"siteurl", "home"} {
		if res, err := RunWPCLI(ctx, paths, manifest, sp, []string{"option", "get", opt}, DefaultWPCLIOutputLimit); err == nil && res.ExitCode == 0 {
			u := strings.TrimSpace(res.Stdout)
			if strings.HasPrefix(strings.ToLower(u), "http://") || strings.HasPrefix(strings.ToLower(u), "https://") {
				return strings.TrimRight(u, "/")
			}
		}
	}
	if cfg.WPSiteURL != "" {
		return strings.TrimRight(cfg.WPSiteURL, "/")
	}
	if cfg.WPHome != "" {
		return strings.TrimRight(cfg.WPHome, "/")
	}
	if raw, err := os.ReadFile(filepath.Join(srcFolder, "local-site.json")); err == nil {
		var meta struct {
			Domain string `json:"domain"`
		}
		if json.Unmarshal(raw, &meta) == nil && strings.TrimSpace(meta.Domain) != "" {
			return "http://" + strings.TrimSpace(meta.Domain)
		}
	}
	return ""
}

func removeSleekMUPlugins(publicDir string) {
	muDir := filepath.Join(publicDir, "wp-content", "mu-plugins")
	entries, err := os.ReadDir(muDir)
	if err != nil {
		return
	}
	for _, ent := range entries {
		if !ent.IsDir() && strings.HasPrefix(strings.ToLower(ent.Name()), "sleek-") && strings.HasSuffix(strings.ToLower(ent.Name()), ".php") {
			_ = os.Remove(filepath.Join(muDir, ent.Name()))
		}
	}
}
