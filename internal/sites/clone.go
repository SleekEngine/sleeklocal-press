//go:build windows

package sites

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/SleekEngine/sleeklocal-press/internal/config"
	"github.com/SleekEngine/sleeklocal-press/internal/ipc"
	"github.com/SleekEngine/sleeklocal-press/internal/supervisor"
)

// CloneResult summarizes a completed site clone.
type CloneResult struct {
	Manifest           config.SiteManifest
	SitePaths          config.SitePaths
	RecreatedJunctions int
	URLReplace         URLReplaceResult
}

// CloneSite duplicates srcManifest into dstSlug:
// - Copies public/ excluding wp-content/cache/*, wp-content/et-cache/*, debug.log*, and never recursing into NTFS junctions
// - Recreates all mounted NTFS junctions in dst
// - Provisions fresh MariaDB DB & RW/RO users (or copies SQLite DB), allocates fresh port, generates fresh WP salts
// - Imports source DB and runs 3-pass ReplaceSiteURL + builder CSS cache flush
// - Always sets protected = false on the clone; rolls back cleanly on any failure.
func CloneSite(
	ctx context.Context,
	paths config.Paths,
	globalCfg config.GlobalConfig,
	mariadbMgr *supervisor.MariaDBManager,
	srcManifest config.SiteManifest,
	srcSP config.SitePaths,
	dstSlug string,
	usedPorts map[int]bool,
) (CloneResult, error) {
	return CloneSiteWithPort(ctx, paths, globalCfg, mariadbMgr, srcManifest, srcSP, dstSlug, usedPorts, 0)
}

// CloneSiteWithPort duplicates srcManifest into dstSlug using fixedPort when > 0.
func CloneSiteWithPort(
	ctx context.Context,
	paths config.Paths,
	globalCfg config.GlobalConfig,
	mariadbMgr *supervisor.MariaDBManager,
	srcManifest config.SiteManifest,
	srcSP config.SitePaths,
	dstSlug string,
	usedPorts map[int]bool,
	fixedPort int,
) (CloneResult, error) {
	if err := config.ValidateSlug(dstSlug); err != nil {
		return CloneResult{}, err
	}
	if strings.EqualFold(srcManifest.Slug, dstSlug) {
		return CloneResult{}, ipc.NewError(ipc.CodeInvalidArgument, "Destination slug must differ from source slug.", "Usage: slpress clone <src> <dst>", false)
	}

	dstSP := paths.SitePathsFor(dstSlug)
	if _, err := os.Stat(dstSP.Root); err == nil {
		return CloneResult{}, ipc.NewError(
			ipc.CodeInvalidArgument,
			fmt.Sprintf("Site directory %s already exists.", dstSP.Root),
			fmt.Sprintf("Choose another destination slug or delete %q first.", dstSlug),
			false,
		)
	}

	port := fixedPort
	if port <= 0 {
		var err error
		port, err = AllocateSitePort(usedPorts)
		if err != nil {
			return CloneResult{}, err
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
			_ = DropMariaDBSite(context.Background(), paths, srcManifest.DBVersion, mariaDBPort, mariaDBRootPW, dstSlug)
		}
		_ = os.Remove(dstSP.HostKeyFile)
		_ = os.Remove(dstSP.LoginTokFile)
		if createdDir {
			_ = SafeRemoveSiteDir(dstSP.Root)
		}
	}

	if err := dstSP.EnsureDirs(); err != nil {
		return CloneResult{}, err
	}
	createdDir = true

	// 1. Export source DB first (before copying files) so we fail fast if source DB is unhealthy.
	var dumpPath string
	if strings.EqualFold(srcManifest.DBMode, "mariadb") {
		mPort, _, _, err := mariadbMgr.EnsureRunning(ctx, srcManifest.DBVersion)
		if err != nil {
			rollback()
			return CloneResult{}, err
		}
		mariaDBPort = mPort
		rootPW, err := mariadbMgr.RootPassword()
		if err != nil {
			rollback()
			return CloneResult{}, err
		}
		mariaDBRootPW = rootPW

		srcSec, err := LoadSiteDBSecrets(srcSP.SecretsFile)
		if err != nil {
			rollback()
			return CloneResult{}, fmt.Errorf("load source DB credentials: %w", err)
		}
		dumpPath = filepath.Join(paths.TmpMariaDB, fmt.Sprintf("clone-%s-to-%s-%d.sql", srcManifest.Slug, dstSlug, time.Now().UnixNano()))
		defer os.Remove(dumpPath)
		if err := exportMariaDBForClone(ctx, paths, srcManifest.DBVersion, mariaDBPort, srcSec.DBUser, srcSec.DBPassword, srcSec.DBName, dumpPath); err != nil {
			rollback()
			return CloneResult{}, err
		}
	}

	// 2. Copy public/ excluding caches, logs, and NEVER recursing into NTFS junctions.
	if err := copyPublicDirSkipJunctions(srcSP.PublicDir, dstSP.PublicDir); err != nil {
		rollback()
		return CloneResult{}, fmt.Errorf("copy site files: %w", err)
	}

	// 3. Recreate mounted NTFS junctions in dst so external plugin/theme repos stay linked cleanly.
	var dstMounts []config.MountRecord
	recreated := 0
	for _, mnt := range srcManifest.Mounts {
		relTarget, err := filepath.Rel(srcSP.PublicDir, mnt.TargetPath)
		if err != nil {
			continue
		}
		newTarget := filepath.Join(dstSP.PublicDir, relTarget)
		if err := os.MkdirAll(filepath.Dir(newTarget), 0o755); err != nil {
			rollback()
			return CloneResult{}, err
		}
		if fi, statErr := os.Stat(mnt.SourceDir); statErr == nil && fi.IsDir() {
			if err := CreateJunction(newTarget, mnt.SourceDir); err != nil {
				rollback()
				return CloneResult{}, fmt.Errorf("recreate junction %s -> %s: %w", newTarget, mnt.SourceDir, err)
			}
			recreated++
			dstMounts = append(dstMounts, config.MountRecord{
				Name:       mnt.Name,
				Type:       mnt.Type,
				SourceDir:  mnt.SourceDir,
				TargetPath: newTarget,
				CreatedAt:  time.Now().UTC().Format(time.RFC3339),
			})
		}
	}

	// 4. Provision fresh DB & wp-config.php (fresh 64-char salts!).
	var dstDBSec SiteDBSecrets
	var wpCfgOpts WPConfigOptions
	if strings.EqualFold(srcManifest.DBMode, "mariadb") {
		sec, err := ProvisionMariaDBSite(ctx, paths, srcManifest.DBVersion, mariaDBPort, mariaDBRootPW, dstSlug)
		if err != nil {
			rollback()
			return CloneResult{}, err
		}
		createdDB = true
		dstDBSec = sec
		if err := SaveSiteDBSecrets(dstSP.SecretsFile, sec); err != nil {
			rollback()
			return CloneResult{}, err
		}
		if err := importMariaDBForClone(ctx, paths, srcManifest.DBVersion, mariaDBPort, sec.DBUser, sec.DBPassword, sec.DBName, dumpPath); err != nil {
			rollback()
			return CloneResult{}, err
		}
		wpCfgOpts = WPConfigOptions{
			DBMode:     "mariadb",
			DBName:     sec.DBName,
			DBUser:     sec.DBUser,
			DBPassword: sec.DBPassword,
			DBHost:     fmt.Sprintf("127.0.0.1:%d", mariaDBPort),
		}
	} else {
		// Ensure sqlite drop-in path in wp-content/db.php points to dst's public dir!
		dbPHPPath := filepath.Join(dstSP.PublicDir, "wp-content", "db.php")
		if raw, err := os.ReadFile(dbPHPPath); err == nil {
			updated := strings.ReplaceAll(string(raw), filepath.ToSlash(srcSP.PublicDir), filepath.ToSlash(dstSP.PublicDir))
			_ = os.WriteFile(dbPHPPath, []byte(updated), 0o644)
		}
		wpCfgOpts = WPConfigOptions{DBMode: "sqlite"}
	}

	if err := WriteWPConfig(dstSP.PublicDir, wpCfgOpts); err != nil {
		rollback()
		return CloneResult{}, err
	}

	// 5. Ensure fresh host-only key & host-gated MU-plugins for destination site.
	if err := InstallMUPlugins(dstSP); err != nil {
		rollback()
		return CloneResult{}, err
	}

	// 6. Build destination manifest (always protected = false) and php.ini.
	now := time.Now().UTC().Format(time.RFC3339)
	workers := srcManifest.Workers
	if workers <= 0 {
		workers = globalCfg.PHPWorkersPerSite
		if workers <= 0 {
			workers = 2
		}
	}
	dstManifest := config.SiteManifest{
		Slug:              dstSlug,
		Port:              port,
		Domain:            "",
		HTTPSEnabled:      false,
		HTTPSPort:         0,
		PHPVersion:        srcManifest.PHPVersion,
		DBMode:            srcManifest.DBMode,
		DBVersion:         srcManifest.DBVersion,
		DBName:            dstDBSec.DBName,
		DBUser:            dstDBSec.DBUser,
		DBROUser:          dstDBSec.DBROUser,
		WPVersion:         srcManifest.WPVersion,
		AdminUser:         srcManifest.AdminUser,
		Protected:         false,
		XdebugEnabled:     false,
		MemoryLimit:       srcManifest.MemoryLimit,
		MaxExecutionTime:  srcManifest.MaxExecutionTime,
		UploadMaxFilesize: srcManifest.UploadMaxFilesize,
		Workers:           workers,
		Mounts:            dstMounts,
		CreatedAt:         now,
		UpdatedAt:         now,
	}

	if _, err := supervisor.GeneratePHPIni(paths, dstManifest, dstSP); err != nil {
		rollback()
		return CloneResult{}, err
	}

	// 7. Run shared 3-pass ReplaceSiteURL + builder CSS cache flush.
	replaceRes, err := ReplaceSiteURL(ctx, paths, dstManifest, dstSP, srcManifest.URL(), dstManifest.URL())
	if err != nil {
		rollback()
		return CloneResult{}, err
	}

	if err := config.SaveSiteManifest(dstSP.ManifestFile, dstManifest); err != nil {
		rollback()
		return CloneResult{}, err
	}

	return CloneResult{
		Manifest:           dstManifest,
		SitePaths:          dstSP,
		RecreatedJunctions: recreated,
		URLReplace:         replaceRes,
	}, nil
}

func copyPublicDirSkipJunctions(srcRoot, dstRoot string) error {
	return filepath.WalkDir(srcRoot, func(p string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if p == srcRoot {
			return os.MkdirAll(dstRoot, 0o755)
		}
		rel, err := filepath.Rel(srcRoot, p)
		if err != nil {
			return err
		}
		lower := strings.ToLower(filepath.ToSlash(rel))

		// CRITICAL: Never copy inside NTFS junctions; CloneSite recreates junctions cleanly.
		if isRP, _ := IsReparsePoint(p); isRP {
			if d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}

		if d.IsDir() {
			if lower == "wp-content/cache" || lower == "wp-content/et-cache" || lower == "logs" {
				return filepath.SkipDir
			}
			return os.MkdirAll(filepath.Join(dstRoot, rel), 0o755)
		}
		if strings.HasPrefix(lower, "wp-content/debug.log") {
			return nil
		}

		dstPath := filepath.Join(dstRoot, rel)
		if err := os.MkdirAll(filepath.Dir(dstPath), 0o755); err != nil {
			return err
		}
		in, err := os.Open(p)
		if err != nil {
			return err
		}
		out, err := os.OpenFile(dstPath, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o644)
		if err != nil {
			_ = in.Close()
			return err
		}
		_, copyErr := io.Copy(out, in)
		_ = in.Close()
		closeErr := out.Close()
		if copyErr != nil {
			return copyErr
		}
		return closeErr
	})
}

func exportMariaDBForClone(ctx context.Context, paths config.Paths, branch string, port int, user, password, dbName, outPath string) error {
	if branch == "" {
		branch = "11.4"
	}
	dumpExe := filepath.Join(paths.MariaDBDir, branch, "bin", "mariadb-dump.exe")
	outFile, err := os.OpenFile(outPath, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}
	defer outFile.Close()

	var stderr bytes.Buffer
	cmd := exec.CommandContext(ctx, dumpExe,
		"--protocol=TCP", "--host=127.0.0.1", fmt.Sprintf("--port=%d", port),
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
		return fmt.Errorf("clone mariadb-dump failed: %v (%s)", err, strings.TrimSpace(stderr.String()))
	}
	return nil
}

func importMariaDBForClone(ctx context.Context, paths config.Paths, branch string, port int, user, password, dbName, sqlPath string) error {
	if branch == "" {
		branch = "11.4"
	}
	cliExe := filepath.Join(paths.MariaDBDir, branch, "bin", "mariadb.exe")
	inFile, err := os.Open(sqlPath)
	if err != nil {
		return err
	}
	defer inFile.Close()

	var stderr bytes.Buffer
	cmd := exec.CommandContext(ctx, cliExe,
		"--protocol=TCP", "--host=127.0.0.1", fmt.Sprintf("--port=%d", port),
		"--user="+user, "--default-character-set=utf8mb4", dbName,
	)
	cmd.Stdin = inFile
	cmd.Stderr = &stderr
	cmd.Env = supervisor.MergeEnv(os.Environ(), map[string]string{
		"MYSQL_PWD": password,
		"TEMP":      paths.TmpMariaDB,
		"TMP":       paths.TmpMariaDB,
	})
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("clone mariadb import failed: %v (%s)", err, strings.TrimSpace(stderr.String()))
	}
	return nil
}
