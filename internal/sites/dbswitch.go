//go:build windows

package sites

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	sleeklocal "github.com/SleekEngine/sleeklocal-press"
	"github.com/SleekEngine/sleeklocal-press/internal/config"
	"github.com/SleekEngine/sleeklocal-press/internal/ipc"
	"github.com/SleekEngine/sleeklocal-press/internal/runtimes"
	"github.com/SleekEngine/sleeklocal-press/internal/supervisor"
)

// EnsureMariaDBRuntime downloads and installs the requested MariaDB branch on demand
// from minisign-verified runtimes.json.
func EnsureMariaDBRuntime(ctx context.Context, paths config.Paths, targetBranch string) (runtimes.InstallResult, error) {
	targetBranch = strings.TrimSpace(targetBranch)
	rtManifest, _, _, err := runtimes.ParseAndVerifyManifest(
		sleeklocal.EmbeddedRuntimesJSON,
		sleeklocal.EmbeddedRuntimesSig,
		runtimes.TrustedPublicKeys,
	)
	if err != nil {
		return runtimes.InstallResult{}, err
	}
	entry, ok := rtManifest.FindByID("mariadb-" + targetBranch)
	if !ok {
		return runtimes.InstallResult{}, ipc.NewError(
			ipc.CodeInvalidArgument,
			fmt.Sprintf("Unsupported MariaDB version %q.", targetBranch),
			"Supported MariaDB versions: 11.4, 11.8, 12.3, 10.11 (or 'sqlite' for Quick Sandbox mode).",
			false,
		)
	}
	rtMgr := runtimes.NewManager(paths, rtManifest, nil)
	return rtMgr.EnsureInstalled(ctx, entry)
}

// ParseTargetDBSpec parses user-provided db_version (e.g. "11.4", "mariadb-11.8", "sqlite")
// into (dbMode, dbVersion).
func ParseTargetDBSpec(spec string) (string, string, error) {
	s := strings.ToLower(strings.TrimSpace(spec))
	if s == "" {
		return "", "", ipc.NewError(ipc.CodeInvalidArgument, "Empty db_version.", "Specify a MariaDB version (11.4, 11.8, 12.3, 10.11) or 'sqlite'.", false)
	}
	if s == "sqlite" || s == "sqlite3" {
		return "sqlite", "sqlite", nil
	}
	s = strings.TrimPrefix(s, "mariadb-")
	s = strings.TrimPrefix(s, "mariadb:")
	switch s {
	case "11.4", "11.8", "12.3", "10.11":
		return "mariadb", s, nil
	default:
		return "", "", ipc.NewError(
			ipc.CodeInvalidArgument,
			fmt.Sprintf("Unsupported db_version %q.", spec),
			"Specify one of: 11.4, 11.8, 12.3, 10.11, or sqlite.",
			false,
		)
	}
}

// SwitchSiteDatabase performs logical SQL migration across MariaDB branches or between MariaDB and SQLite.
// Caller must hold the site lock, take an automatic pre-switch snapshot, and stop/restart the site's PHP pool.
func SwitchSiteDatabase(
	ctx context.Context,
	paths config.Paths,
	mariadbMgr *supervisor.MariaDBManager,
	manifest *config.SiteManifest,
	sp config.SitePaths,
	targetDBSpec string,
	onStage func(stage string, progress int),
) (notes []string, err error) {
	if onStage == nil {
		onStage = func(string, int) {}
	}
	targetMode, targetVer, err := ParseTargetDBSpec(targetDBSpec)
	if err != nil {
		return nil, err
	}
	oldMode := strings.ToLower(strings.TrimSpace(manifest.DBMode))
	oldVer := strings.TrimSpace(manifest.DBVersion)
	if oldMode == targetMode && oldVer == targetVer {
		return []string{fmt.Sprintf("Site %q is already using %s/%s.", manifest.Slug, targetMode, targetVer)}, nil
	}

	tmpSQL := filepath.Join(paths.TmpDir, fmt.Sprintf("dbswitch-%s-%d.sql", manifest.Slug, time.Now().UnixNano()))
	defer os.Remove(tmpSQL)

	switch {
	case oldMode == "mariadb" && targetMode == "mariadb":
		onStage("downloading_mariadb_"+strings.ReplaceAll(targetVer, ".", "_"), 25)
		dlRes, err := EnsureMariaDBRuntime(ctx, paths, targetVer)
		if err != nil {
			return nil, err
		}
		if dlRes.Status == "installed" {
			notes = append(notes, fmt.Sprintf("Installed MariaDB %s on demand.", targetVer))
		}

		onStage("exporting_source_mariadb", 45)
		srcPort, _, _, err := mariadbMgr.EnsureRunning(ctx, oldVer)
		if err != nil {
			return nil, err
		}
		srcSec, err := LoadSiteDBSecrets(sp.SecretsFile)
		if err != nil {
			return nil, err
		}
		if err := dumpMariaDBSQL(ctx, paths, oldVer, srcPort, srcSec.DBUser, srcSec.DBPassword, srcSec.DBName, tmpSQL); err != nil {
			return nil, err
		}

		onStage("starting_target_mariadb", 65)
		dstPort, _, _, err := mariadbMgr.EnsureRunning(ctx, targetVer)
		if err != nil {
			return nil, err
		}
		rootPW, err := mariadbMgr.RootPassword()
		if err != nil {
			return nil, err
		}
		dstSec, err := ProvisionMariaDBSite(ctx, paths, targetVer, dstPort, rootPW, manifest.Slug)
		if err != nil {
			return nil, err
		}
		if err := SaveSiteDBSecrets(sp.SecretsFile, dstSec); err != nil {
			return nil, err
		}

		onStage("importing_target_mariadb", 80)
		if err := importMariaDBSQL(ctx, paths, targetVer, dstPort, dstSec.DBUser, dstSec.DBPassword, dstSec.DBName, tmpSQL); err != nil {
			return nil, err
		}
		if err := updateWPConfigDB(ctx, paths, *manifest, sp, dstSec.DBName, dstSec.DBUser, dstSec.DBPassword, fmt.Sprintf("127.0.0.1:%d", dstPort)); err != nil {
			return nil, err
		}
		manifest.DBMode = "mariadb"
		manifest.DBVersion = targetVer
		manifest.DBName = dstSec.DBName
		manifest.DBUser = dstSec.DBUser
		manifest.DBROUser = dstSec.DBROUser
		manifest.UpdatedAt = time.Now().UTC().Format(time.RFC3339)
		if err := config.SaveSiteManifest(sp.ManifestFile, *manifest); err != nil {
			return nil, err
		}
		return notes, nil

	case oldMode == "mariadb" && targetMode == "sqlite":
		onStage("installing_sqlite_dropin", 25)
		srcPort, _, _, err := mariadbMgr.EnsureRunning(ctx, oldVer)
		if err != nil {
			return nil, err
		}
		srcSec, err := LoadSiteDBSecrets(sp.SecretsFile)
		if err != nil {
			return nil, err
		}

		onStage("migrating_mariadb_to_sqlite", 55)
		if err := installSQLiteIntegration(ctx, paths, sp.PublicDir); err != nil {
			return nil, err
		}
		// Ensure wp-config.php defines SQLite constants so db.php uses wp-content/database/.ht.sqlite.
		sqliteDir := filepath.ToSlash(filepath.Join(sp.PublicDir, "wp-content", "database")) + "/"
		const cfgAnchor = "--anchor=if ( ! defined( 'ABSPATH' ) )"
		_, _ = RunWPCLI(ctx, paths, *manifest, sp, []string{"config", "set", "DB_ENGINE", "sqlite", "--type=constant", cfgAnchor}, DefaultWPCLIOutputLimit)
		_, _ = RunWPCLI(ctx, paths, *manifest, sp, []string{"config", "set", "DB_DIR", sqliteDir, "--type=constant", cfgAnchor}, DefaultWPCLIOutputLimit)
		_, _ = RunWPCLI(ctx, paths, *manifest, sp, []string{"config", "set", "DB_FILE", ".ht.sqlite", "--type=constant", cfgAnchor}, DefaultWPCLIOutputLimit)

		if err := migrateMariaDBToSQLiteViaPHP(ctx, paths, *manifest, sp, srcPort, srcSec); err != nil {
			_ = os.Remove(filepath.Join(sp.PublicDir, "wp-content", "db.php"))
			return nil, err
		}

		manifest.DBMode = "sqlite"
		manifest.DBVersion = "sqlite"
		manifest.UpdatedAt = time.Now().UTC().Format(time.RFC3339)
		if err := config.SaveSiteManifest(sp.ManifestFile, *manifest); err != nil {
			return nil, err
		}
		notes = append(notes, "Migrated logically to SQLite Quick Sandbox Mode (0 MB background DB RAM).")
		return notes, nil

	case oldMode == "sqlite" && targetMode == "mariadb":
		onStage("downloading_mariadb_"+strings.ReplaceAll(targetVer, ".", "_"), 25)
		dlRes, err := EnsureMariaDBRuntime(ctx, paths, targetVer)
		if err != nil {
			return nil, err
		}
		if dlRes.Status == "installed" {
			notes = append(notes, fmt.Sprintf("Installed MariaDB %s on demand.", targetVer))
		}

		onStage("provisioning_target_mariadb", 45)
		dstPort, _, _, err := mariadbMgr.EnsureRunning(ctx, targetVer)
		if err != nil {
			return nil, err
		}
		rootPW, err := mariadbMgr.RootPassword()
		if err != nil {
			return nil, err
		}
		dstSec, err := ProvisionMariaDBSite(ctx, paths, targetVer, dstPort, rootPW, manifest.Slug)
		if err != nil {
			return nil, err
		}
		if err := SaveSiteDBSecrets(sp.SecretsFile, dstSec); err != nil {
			return nil, err
		}

		onStage("migrating_sqlite_to_mariadb", 70)
		if err := migrateSQLiteToMariaDBViaPHP(ctx, paths, *manifest, sp, dstPort, dstSec); err != nil {
			return nil, err
		}
		_ = os.Remove(filepath.Join(sp.PublicDir, "wp-content", "db.php"))
		_, _ = RunWPCLI(ctx, paths, *manifest, sp, []string{"config", "delete", "DB_ENGINE"}, DefaultWPCLIOutputLimit)
		_, _ = RunWPCLI(ctx, paths, *manifest, sp, []string{"config", "delete", "DB_DIR"}, DefaultWPCLIOutputLimit)
		_, _ = RunWPCLI(ctx, paths, *manifest, sp, []string{"config", "delete", "DB_FILE"}, DefaultWPCLIOutputLimit)
		if err := updateWPConfigDB(ctx, paths, *manifest, sp, dstSec.DBName, dstSec.DBUser, dstSec.DBPassword, fmt.Sprintf("127.0.0.1:%d", dstPort)); err != nil {
			return nil, err
		}
		manifest.DBMode = "mariadb"
		manifest.DBVersion = targetVer
		manifest.DBName = dstSec.DBName
		manifest.DBUser = dstSec.DBUser
		manifest.DBROUser = dstSec.DBROUser
		manifest.UpdatedAt = time.Now().UTC().Format(time.RFC3339)
		if err := config.SaveSiteManifest(sp.ManifestFile, *manifest); err != nil {
			return nil, err
		}
		notes = append(notes, fmt.Sprintf("Migrated logically from SQLite to MariaDB %s.", targetVer))
		return notes, nil

	default:
		return nil, ipc.NewError(ipc.CodeInvalidArgument, fmt.Sprintf("Unsupported DB switch %s -> %s.", oldMode, targetMode), "Specify MariaDB (11.4, 11.8, 12.3, 10.11) or sqlite.", false)
	}
}

func dumpMariaDBSQL(ctx context.Context, paths config.Paths, branch string, port int, user, password, dbName, outPath string) error {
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
		"MYSQL_PWD": password, "TEMP": paths.TmpMariaDB, "TMP": paths.TmpMariaDB,
	})
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("mariadb-dump failed: %v (%s)", err, strings.TrimSpace(stderr.String()))
	}
	return nil
}

func importMariaDBSQL(ctx context.Context, paths config.Paths, branch string, port int, user, password, dbName, sqlPath string) error {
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
		"MYSQL_PWD": password, "TEMP": paths.TmpMariaDB, "TMP": paths.TmpMariaDB,
	})
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("mariadb import failed: %v (%s)", err, strings.TrimSpace(stderr.String()))
	}
	return nil
}

func updateWPConfigDB(ctx context.Context, paths config.Paths, manifest config.SiteManifest, sp config.SitePaths, dbName, dbUser, dbPass, dbHost string) error {
	pairs := [][2]string{
		{"DB_NAME", dbName},
		{"DB_USER", dbUser},
		{"DB_PASSWORD", dbPass},
	}
	for _, kv := range pairs {
		res, err := RunWPCLI(ctx, paths, manifest, sp, []string{"config", "set", kv[0], kv[1], "--type=constant"}, DefaultWPCLIOutputLimit)
		if err != nil {
			return err
		}
		if res.ExitCode != 0 {
			return fmt.Errorf("wp config set %s failed: %s", kv[0], strings.TrimSpace(res.Stdout+res.Stderr))
		}
	}
	rawDBHostExpr := fmt.Sprintf("getenv( 'SLEEK_DB_HOST' ) ?: '%s'", phpSingleQuote(dbHost))
	res, err := RunWPCLI(ctx, paths, manifest, sp, []string{"config", "set", "DB_HOST", rawDBHostExpr, "--raw", "--type=constant"}, DefaultWPCLIOutputLimit)
	if err != nil {
		return err
	}
	if res.ExitCode != 0 {
		return fmt.Errorf("wp config set DB_HOST failed: %s", strings.TrimSpace(res.Stdout+res.Stderr))
	}
	return nil
}

func migrateMariaDBToSQLiteViaPHP(ctx context.Context, paths config.Paths, manifest config.SiteManifest, sp config.SitePaths, mPort int, sec SiteDBSecrets) error {
	scriptPath := filepath.Join(paths.TmpDir, fmt.Sprintf("m2s-%s-%d.php", manifest.Slug, time.Now().UnixNano()))
	defer os.Remove(scriptPath)

	// Remove any stale SQLite files or db-path.php so migration starts clean.
	sqliteDir := filepath.Join(sp.PublicDir, "wp-content", "database")
	_ = os.RemoveAll(sqliteDir)
	_ = os.MkdirAll(sqliteDir, 0o700)

	phpScript := `<?php
mysqli_report(MYSQLI_REPORT_ERROR | MYSQLI_REPORT_STRICT);
$public = getenv('SLEEK_MIGRATE_PUBLIC');
$host = '127.0.0.1';
$port = (int) getenv('SLEEK_MIGRATE_PORT');
$user = getenv('SLEEK_MIGRATE_USER');
$pass = getenv('SLEEK_MIGRATE_PASS');
$db   = getenv('SLEEK_MIGRATE_DB');

define('SHORTINIT', true);
define('WP_CONTENT_DIR', $public . DIRECTORY_SEPARATOR . 'wp-content');
require_once $public . DIRECTORY_SEPARATOR . 'wp-load.php';
global $wpdb;

$my = new mysqli($host, $user, $pass, $db, $port);
$my->set_charset('utf8mb4');

$tablesRes = $my->query('SHOW FULL TABLES WHERE Table_type = "BASE TABLE"');
$tables = [];
while ($row = $tablesRes->fetch_row()) {
    $tables[] = $row[0];
}
foreach ($tables as $t) {
    $createRes = $my->query("SHOW CREATE TABLE ` + "`{$t}`" + `");
    $createRow = $createRes->fetch_row();
    $ddl = $createRow[1];
    $wpdb->query("DROP TABLE IF EXISTS ` + "`{$t}`" + `");
    if ($wpdb->query($ddl) === false) {
        fwrite(STDERR, "CREATE TABLE failed for {$t}: " . $wpdb->last_error . "\n");
        exit(1);
    }
    $dataRes = $my->query("SELECT * FROM ` + "`{$t}`" + `");
    $cols = [];
    foreach ($dataRes->fetch_fields() as $f) {
        $cols[] = $f->name;
    }
    $colList = implode(',', array_map(fn($c) => "` + "`{$c}`" + `", $cols));
    while ($r = $dataRes->fetch_row()) {
        $vals = [];
        foreach ($r as $v) {
            if ($v === null) {
                $vals[] = 'NULL';
            } else {
                $vals[] = "'" . $wpdb->_real_escape($v) . "'";
            }
        }
        $sql = "INSERT INTO ` + "`{$t}`" + ` ({$colList}) VALUES (" . implode(',', $vals) . ")";
        if ($wpdb->query($sql) === false) {
            fwrite(STDERR, "INSERT failed for {$t}: " . $wpdb->last_error . "\n");
            exit(1);
        }
    }
}
echo "OK\n";
`
	if err := os.WriteFile(scriptPath, []byte(phpScript), 0o600); err != nil {
		return err
	}
	return runMigrationPHP(ctx, paths, manifest, sp, scriptPath, mPort, sec)
}

func migrateSQLiteToMariaDBViaPHP(ctx context.Context, paths config.Paths, manifest config.SiteManifest, sp config.SitePaths, mPort int, sec SiteDBSecrets) error {
	scriptPath := filepath.Join(paths.TmpDir, fmt.Sprintf("s2m-%s-%d.php", manifest.Slug, time.Now().UnixNano()))
	defer os.Remove(scriptPath)

	phpScript := `<?php
mysqli_report(MYSQLI_REPORT_ERROR | MYSQLI_REPORT_STRICT);
$public = getenv('SLEEK_MIGRATE_PUBLIC');
$host = '127.0.0.1';
$port = (int) getenv('SLEEK_MIGRATE_PORT');
$user = getenv('SLEEK_MIGRATE_USER');
$pass = getenv('SLEEK_MIGRATE_PASS');
$db   = getenv('SLEEK_MIGRATE_DB');

define('SHORTINIT', true);
define('WP_CONTENT_DIR', $public . DIRECTORY_SEPARATOR . 'wp-content');
require_once $public . DIRECTORY_SEPARATOR . 'wp-load.php';
global $wpdb;

$my = new mysqli($host, $user, $pass, $db, $port);
$my->set_charset('utf8mb4');
$my->query('SET FOREIGN_KEY_CHECKS=0');

$tables = $wpdb->get_col('SHOW TABLES');
foreach ($tables as $t) {
    if (str_starts_with($t, '_mysql_') || str_starts_with($t, 'sqlite_')) {
        continue;
    }
    $createRow = $wpdb->get_row("SHOW CREATE TABLE ` + "`{$t}`" + `", ARRAY_N);
    if (!$createRow || empty($createRow[1])) {
        continue;
    }
    $ddl = $createRow[1];
    $my->query("DROP TABLE IF EXISTS ` + "`{$t}`" + `");
    $my->query($ddl);

    $rows = $wpdb->get_results("SELECT * FROM ` + "`{$t}`" + `", ARRAY_A);
    if (!$rows) {
        continue;
    }
    $cols = array_keys($rows[0]);
    $colList = implode(',', array_map(fn($c) => "` + "`{$c}`" + `", $cols));
    foreach ($rows as $r) {
        $vals = [];
        foreach ($cols as $c) {
            $v = $r[$c];
            if ($v === null) {
                $vals[] = 'NULL';
            } else {
                $vals[] = "'" . $my->real_escape_string((string)$v) . "'";
            }
        }
        $my->query("INSERT INTO ` + "`{$t}`" + ` ({$colList}) VALUES (" . implode(',', $vals) . ")");
    }
}
$my->query('SET FOREIGN_KEY_CHECKS=1');
echo "OK\n";
`
	if err := os.WriteFile(scriptPath, []byte(phpScript), 0o600); err != nil {
		return err
	}
	return runMigrationPHP(ctx, paths, manifest, sp, scriptPath, mPort, sec)
}

func runMigrationPHP(ctx context.Context, paths config.Paths, manifest config.SiteManifest, sp config.SitePaths, scriptPath string, mPort int, sec SiteDBSecrets) error {
	phpExe := filepath.Join(paths.PHPDir, manifest.PHPVersion, "php.exe")
	iniPath := sp.PHPIniFile
	if _, err := os.Stat(iniPath); err != nil {
		var genErr error
		iniPath, genErr = supervisor.GeneratePHPIni(paths, manifest, sp)
		if genErr != nil {
			return genErr
		}
	}
	cmd := exec.CommandContext(ctx, phpExe, "-c", iniPath, scriptPath)
	cmd.Dir = sp.PublicDir
	cmd.Env = supervisor.MergeEnv(os.Environ(), map[string]string{
		"SLEEK_MIGRATE_PUBLIC": sp.PublicDir,
		"SLEEK_MIGRATE_PORT":   fmt.Sprintf("%d", mPort),
		"SLEEK_MIGRATE_USER":   sec.DBUser,
		"SLEEK_MIGRATE_PASS":   sec.DBPassword,
		"SLEEK_MIGRATE_DB":     sec.DBName,
		"TEMP":                 paths.TmpPHP,
		"TMP":                  paths.TmpPHP,
	})
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
	out, err := cmd.CombinedOutput()
	if err != nil {
		return fmt.Errorf("logical DB migration failed: %v (%s)", err, strings.TrimSpace(string(out)))
	}
	return nil
}

func installSQLiteIntegration(ctx context.Context, paths config.Paths, publicDir string) error {
	rtManifest, _, _, err := runtimes.ParseAndVerifyManifest(
		sleeklocal.EmbeddedRuntimesJSON,
		sleeklocal.EmbeddedRuntimesSig,
		runtimes.TrustedPublicKeys,
	)
	if err != nil {
		return err
	}
	entry, ok := rtManifest.FindByID("wp-sqlite-integration")
	if !ok {
		return ipc.NewError(ipc.CodeRuntimeMissing, "wp-sqlite-integration entry missing from runtimes.json.", "Update SleekLocal manifest.", false)
	}
	rtMgr := runtimes.NewManager(paths, rtManifest, nil)
	res, err := rtMgr.EnsureInstalled(ctx, entry)
	if err != nil {
		return err
	}
	return InstallSQLiteDropIn(publicDir, res.PrimaryBinary)
}

