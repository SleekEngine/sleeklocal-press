//go:build windows

package sites

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	sleeklocal "github.com/SleekEngine/sleeklocal-press"
	"github.com/SleekEngine/sleeklocal-press/internal/config"
	"github.com/SleekEngine/sleeklocal-press/internal/runtimes"
	"github.com/SleekEngine/sleeklocal-press/internal/supervisor"
)

func TestValidateAdminCredentialsFastFail(t *testing.T) {
	for _, bad := range []string{"not-an-email", "admin@localhost", "a@b", "bad email@test.com", "a@b.c"} {
		if err := ValidateAdminCredentials("admin", bad); err == nil {
			t.Fatalf("expected invalid admin email %q to be rejected", bad)
		}
	}
	if err := ValidateAdminCredentials("bad\nuser", "admin@alpha.test"); err == nil {
		t.Fatalf("expected control char in admin user to be rejected")
	}
	if err := ValidateAdminCredentials(strings.Repeat("a", 61), "admin@alpha.test"); err == nil {
		t.Fatalf("expected >60 char admin user to be rejected")
	}
	for _, okEmail := range []string{"", "admin@alpha.test", "dev+test@example.com"} {
		if err := ValidateAdminCredentials("admin", okEmail); err != nil {
			t.Fatalf("expected admin email %q valid, got %v", okEmail, err)
		}
	}
}

func TestValidateLocalWPSQLFilesRejectsEmptyAndMissingCreateTable(t *testing.T) {
	dir := t.TempDir()
	emptySQL := filepath.Join(dir, "empty.sql")
	_ = os.WriteFile(emptySQL, nil, 0o600)
	if err := validateLocalWPSQLFiles([]string{emptySQL}); err == nil {
		t.Fatalf("expected 0-byte SQL dump to be rejected")
	}

	commentOnlySQL := filepath.Join(dir, "comments.sql")
	_ = os.WriteFile(commentOnlySQL, []byte("-- MariaDB dump\n/* empty */\nSET NAMES utf8mb4;\n"), 0o600)
	if err := validateLocalWPSQLFiles([]string{commentOnlySQL}); err == nil {
		t.Fatalf("expected SQL dump without CREATE TABLE to be rejected")
	}

	validSQL := filepath.Join(dir, "local.sql")
	_ = os.WriteFile(validSQL, []byte("CREATE TABLE `wp_options` (`option_id` bigint(20) NOT NULL);\n"), 0o600)
	if err := validateLocalWPSQLFiles([]string{validSQL}); err != nil {
		t.Fatalf("expected valid SQL dump to pass, got %v", err)
	}
}

func TestSpaceSafeDirForWPCLIAndMariaDBCheckTrim(t *testing.T) {
	spacedDir := filepath.Join(t.TempDir(), "home with spaces", "bin")
	if err := os.MkdirAll(spacedDir, 0o755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	safe, cleanup := spaceSafeDirForWPCLI(spacedDir)
	if cleanup != nil {
		defer cleanup()
	}
	if strings.Contains(safe, " ") {
		t.Fatalf("expected space-free dir for WP-CLI, got %q", safe)
	}

	if keep, _ := runtimes.ShouldExtractEntry("mariadb", "mariadb-11.4.14-winx64/bin/mariadb-check.exe"); !keep {
		t.Fatalf("expected mariadb-check.exe to be kept in trim profile")
	}
}

func TestImagickHintIncludesPHP86(t *testing.T) {
	rtManifest, _, _, err := runtimes.ParseAndVerifyManifest(
		sleeklocal.EmbeddedRuntimesJSON,
		sleeklocal.EmbeddedRuntimesSig,
		runtimes.TrustedPublicKeys,
	)
	if err != nil {
		t.Fatalf("ParseAndVerifyManifest: %v", err)
	}
	hint := supportedImagickBranchesHint(rtManifest)
	if !strings.Contains(hint, "8.6") || !strings.Contains(hint, "8.4") {
		t.Fatalf("expected Imagick supported branches hint to include 8.6 and 8.4, got %q", hint)
	}
}

func TestGeneratePHPIniDisablesOpcacheFileCacheAndBlocksInjection(t *testing.T) {
	home := t.TempDir()
	paths := config.NewPaths(home)
	if err := paths.EnsureDirs(); err != nil {
		t.Fatalf("EnsureDirs: %v", err)
	}
	phpDir := filepath.Join(paths.PHPDir, "8.4")
	_ = os.MkdirAll(phpDir, 0o755)
	_ = os.WriteFile(filepath.Join(phpDir, "php-cgi.exe"), []byte("MZ"), 0o600)

	sp := paths.SitePathsFor("alpha")
	_ = sp.EnsureDirs()

	// Malicious newline injection in MemoryLimit must be rejected.
	bad := config.SiteManifest{
		Slug:              "alpha",
		PHPVersion:        "8.4",
		MemoryLimit:       "512M\nauto_prepend_file = \"evil.php\"",
		UploadMaxFilesize: "128M",
		PostMaxSize:       "128M",
		MaxExecutionTime:  120,
		MaxInputVars:      3000,
	}
	if _, err := supervisor.GeneratePHPIni(paths, bad, sp); err == nil {
		t.Fatalf("expected GeneratePHPIni to reject newline injection")
	}

	// Valid manifest generates php.ini with opcache SHM enabled and NO active opcache.file_cache.
	good := config.SiteManifest{
		Slug:              "alpha",
		PHPVersion:        "8.4",
		MemoryLimit:       "1G",
		UploadMaxFilesize: "2G",
		PostMaxSize:       "2G",
		MaxExecutionTime:  120,
		MaxInputVars:      3000,
	}
	iniPath, err := supervisor.GeneratePHPIni(paths, good, sp)
	if err != nil {
		t.Fatalf("GeneratePHPIni(good): %v", err)
	}
	raw, _ := os.ReadFile(iniPath)
	ini := string(raw)
	if !strings.Contains(ini, "opcache.enable = 1") {
		t.Fatalf("expected in-memory opcache.enable = 1")
	}
	for _, line := range strings.Split(ini, "\n") {
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, "opcache.file_cache") {
			t.Fatalf("expected opcache.file_cache to be disabled on Windows, found %q", trimmed)
		}
	}
}
