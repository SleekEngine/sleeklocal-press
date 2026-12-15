//go:build windows

package sites

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"

	"github.com/SleekEngine/sleeklocal-press/internal/config"
	"github.com/SleekEngine/sleeklocal-press/internal/supervisor"
)

// SiteDBSecrets stores per-site RW and RO MariaDB credentials encrypted via Windows DPAPI in <site>\.secrets.dpapi.
type SiteDBSecrets struct {
	DBName       string `json:"db_name"`
	DBUser       string `json:"db_user"`
	DBPassword   string `json:"db_password"`
	DBROUser     string `json:"db_ro_user"`
	DBROPassword string `json:"db_ro_password"`
}

// SaveSiteDBSecrets encrypts and saves per-site DB credentials via Windows DPAPI.
func SaveSiteDBSecrets(path string, sec SiteDBSecrets) error {
	plain, err := json.Marshal(sec)
	if err != nil {
		return err
	}
	cipher, err := supervisor.ProtectBytes(plain)
	if err != nil {
		return fmt.Errorf("DPAPI protect site secrets: %w", err)
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, cipher, 0o600); err != nil {
		return err
	}
	if err := os.Rename(tmp, path); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	return nil
}

// LoadSiteDBSecrets decrypts per-site DB credentials from <site>\.secrets.dpapi.
func LoadSiteDBSecrets(path string) (SiteDBSecrets, error) {
	cipher, err := os.ReadFile(path)
	if err != nil {
		return SiteDBSecrets{}, err
	}
	plain, err := supervisor.UnprotectBytes(cipher)
	if err != nil {
		return SiteDBSecrets{}, fmt.Errorf("DPAPI decrypt site secrets: %w", err)
	}
	var sec SiteDBSecrets
	if err := json.Unmarshal(plain, &sec); err != nil {
		return SiteDBSecrets{}, err
	}
	return sec, nil
}

// ProvisionMariaDBSite creates database `sleek_<slug>`, isolated RW user `'sleek_<slug>'@'127.0.0.1'`,
// and true SELECT-only RO user `'sleek_<slug>_ro'@'127.0.0.1'` (no FILE, WITH MAX_STATEMENT_TIME 5).
func ProvisionMariaDBSite(ctx context.Context, paths config.Paths, branch string, port int, rootPW, slug string) (SiteDBSecrets, error) {
	if err := config.ValidateSlug(slug); err != nil {
		return SiteDBSecrets{}, err
	}

	rwPW, err := randomHex(20)
	if err != nil {
		return SiteDBSecrets{}, err
	}
	roPW, err := randomHex(20)
	if err != nil {
		return SiteDBSecrets{}, err
	}

	dbName := "sleek_" + slug
	rwUser := "sleek_" + slug
	roUser := "sleek_" + slug + "_ro"

	sqlScript := fmt.Sprintf(`CREATE DATABASE IF NOT EXISTS %s CHARACTER SET utf8mb4 COLLATE utf8mb4_unicode_ci;
CREATE USER IF NOT EXISTS '%s'@'127.0.0.1' IDENTIFIED BY '%s';
ALTER USER '%s'@'127.0.0.1' IDENTIFIED BY '%s';
GRANT ALL PRIVILEGES ON %s.* TO '%s'@'127.0.0.1';
CREATE USER IF NOT EXISTS '%s'@'127.0.0.1' IDENTIFIED BY '%s' WITH MAX_STATEMENT_TIME 5;
ALTER USER '%s'@'127.0.0.1' IDENTIFIED BY '%s' WITH MAX_STATEMENT_TIME 5;
REVOKE ALL PRIVILEGES, GRANT OPTION FROM '%s'@'127.0.0.1';
GRANT SELECT ON %s.* TO '%s'@'127.0.0.1';
FLUSH PRIVILEGES;
`,
		quoteSQLIdent(dbName),
		escapeSQLString(rwUser), escapeSQLString(rwPW),
		escapeSQLString(rwUser), escapeSQLString(rwPW),
		quoteSQLIdent(dbName), escapeSQLString(rwUser),
		escapeSQLString(roUser), escapeSQLString(roPW),
		escapeSQLString(roUser), escapeSQLString(roPW),
		escapeSQLString(roUser),
		quoteSQLIdent(dbName), escapeSQLString(roUser),
	)

	if _, err := execMariaDBSQL(ctx, paths, branch, port, "root", rootPW, "", sqlScript); err != nil {
		return SiteDBSecrets{}, fmt.Errorf("provision MariaDB database/users for %s: %w", slug, err)
	}

	return SiteDBSecrets{
		DBName:       dbName,
		DBUser:       rwUser,
		DBPassword:   rwPW,
		DBROUser:     roUser,
		DBROPassword: roPW,
	}, nil
}

// DropMariaDBSite drops `sleek_<slug>` and both its RW and RO users cleanly.
func DropMariaDBSite(ctx context.Context, paths config.Paths, branch string, port int, rootPW, slug string) error {
	if err := config.ValidateSlug(slug); err != nil {
		return err
	}
	dbName := "sleek_" + slug
	rwUser := "sleek_" + slug
	roUser := "sleek_" + slug + "_ro"

	sqlScript := fmt.Sprintf(`DROP DATABASE IF EXISTS %s;
DROP USER IF EXISTS '%s'@'127.0.0.1';
DROP USER IF EXISTS '%s'@'127.0.0.1';
FLUSH PRIVILEGES;
`,
		quoteSQLIdent(dbName),
		escapeSQLString(rwUser),
		escapeSQLString(roUser),
	)
	if _, err := execMariaDBSQL(ctx, paths, branch, port, "root", rootPW, "", sqlScript); err != nil {
		return fmt.Errorf("drop MariaDB database/users for %s: %w", slug, err)
	}
	return nil
}

func execMariaDBSQL(ctx context.Context, paths config.Paths, branch string, port int, user, password, dbName, sqlScript string) (string, error) {
	if branch == "" {
		branch = "11.4"
	}
	mariadbExe := filepath.Join(paths.MariaDBDir, branch, "bin", "mariadb.exe")
	args := []string{
		"--protocol=TCP",
		"--host=127.0.0.1",
		fmt.Sprintf("--port=%d", port),
		"--user=" + user,
		"--batch",
		"--raw",
	}
	if dbName != "" {
		args = append(args, dbName)
	}

	cmd := exec.CommandContext(ctx, mariadbExe, args...)
	cmd.Stdin = strings.NewReader(sqlScript)
	// Pass password via MYSQL_PWD env var so it never appears in Windows process command lines.
	cmd.Env = supervisor.MergeEnv(os.Environ(), map[string]string{
		"MYSQL_PWD": password,
		"TEMP":      paths.TmpMariaDB,
		"TMP":       paths.TmpMariaDB,
	})
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
	var out bytes.Buffer
	cmd.Stdout = &out
	cmd.Stderr = &out
	if err := cmd.Run(); err != nil {
		return out.String(), fmt.Errorf("%v: %s", err, strings.TrimSpace(out.String()))
	}
	return out.String(), nil
}

func quoteSQLIdent(ident string) string {
	return "`" + strings.ReplaceAll(ident, "`", "``") + "`"
}

func escapeSQLString(s string) string {
	s = strings.ReplaceAll(s, `\`, `\\`)
	s = strings.ReplaceAll(s, `'`, `''`)
	return s
}

func randomHex(numBytes int) (string, error) {
	b := make([]byte, numBytes)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return hex.EncodeToString(b), nil
}
