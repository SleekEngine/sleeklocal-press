package config

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/SleekEngine/sleeklocal-press/internal/ipc"
)

func TestValidateSlug(t *testing.T) {
	valid := []string{"my-site", "a1", "shop-dev-2026", "woocommerce-staging"}
	for _, s := range valid {
		if err := ValidateSlug(s); err != nil {
			t.Errorf("expected slug %q valid, got %v", s, err)
		}
	}

	invalid := []string{
		"", "a", "1site", "MySite", "my_site", "my-site-", "my site", "../etc",
		"con", "nul", "aux", "prn", "com0", "com1", "com9", "lpt0", "lpt1", "lpt9",
		"mysql", "root", "localhost", "sleek",
		"a1234567890123456789012345678901", // 32 chars (> 31 max)
	}
	for _, s := range invalid {
		err := ValidateSlug(s)
		if err == nil {
			t.Errorf("expected slug %q invalid, got nil", s)
			continue
		}
		apiErr := ipc.AsAPIError(err)
		if apiErr.Code != ipc.CodeInvalidSlug {
			t.Errorf("slug %q error code = %s, want %s", s, apiErr.Code, ipc.CodeInvalidSlug)
		}
	}
}

func TestHomePointerAndEnvOverride(t *testing.T) {
	tmp := t.TempDir()
	origOverride := PointerFilePathOverride
	defer func() { PointerFilePathOverride = origOverride }()
	PointerFilePathOverride = filepath.Join(tmp, "LocalAppData", "SleekLocal", "home.toml")

	t.Setenv(EnvHomeOverride, "")

	// Uninitialized returns INIT_REQUIRED.
	if _, err := ResolveHome(); err == nil {
		t.Fatalf("expected error before home.toml exists")
	}

	// Supports spaces in path cleanly.
	homeWithSpaces := filepath.Join(tmp, "SleekLocal Data With Spaces")
	if _, err := WriteHomePointer(homeWithSpaces); err != nil {
		t.Fatalf("WriteHomePointer failed: %v", err)
	}

	res, err := ResolveHome()
	if err != nil {
		t.Fatalf("ResolveHome failed: %v", err)
	}
	if res.Source != "home.toml" || res.Home != homeWithSpaces {
		t.Fatalf("unexpected resolution: %+v", res)
	}

	// Verify C:-redirect helpers all stay strictly under homeWithSpaces.
	paths := NewPaths(res.Home)
	if err := paths.EnsureDirs(); err != nil {
		t.Fatalf("EnsureDirs failed: %v", err)
	}
	for k, v := range paths.WPCLIEnv() {
		if !strings.HasPrefix(v, res.Home) {
			t.Errorf("WPCLIEnv %s=%q escapes SLPRESS_HOME %q", k, v, res.Home)
		}
	}
	for k, v := range paths.PHPIniRedirects() {
		if !strings.HasPrefix(v, res.Home) {
			t.Errorf("PHPIniRedirects %s=%q escapes SLPRESS_HOME %q", k, v, res.Home)
		}
	}
	for k, v := range paths.CaddyEnv() {
		if !strings.HasPrefix(v, res.Home) {
			t.Errorf("CaddyEnv %s=%q escapes SLPRESS_HOME %q", k, v, res.Home)
		}
	}

	// Optional SLPRESS_HOME env override works temporarily while keeping pointer intact.
	overrideDir := filepath.Join(tmp, "OverrideHome")
	t.Setenv(EnvHomeOverride, overrideDir)
	res2, err := ResolveHome()
	if err != nil {
		t.Fatalf("ResolveHome with env override failed: %v", err)
	}
	if res2.Source != "env_override" || res2.Home != overrideDir || res2.PointerHome != homeWithSpaces {
		t.Fatalf("unexpected env override resolution: %+v", res2)
	}
}

func TestThemeConfigPersistence(t *testing.T) {
	cfgPath := filepath.Join(t.TempDir(), "config.toml")
	cfg, err := LoadOrCreateGlobalConfig(cfgPath)
	if err != nil {
		t.Fatalf("LoadOrCreateGlobalConfig failed: %v", err)
	}
	if cfg.Theme != "system" {
		t.Fatalf("default theme = %q, want system", cfg.Theme)
	}
	for _, want := range []string{"light", "dark", "system"} {
		norm, ok := NormalizeTheme(want)
		if !ok || norm != want {
			t.Fatalf("NormalizeTheme(%q) = (%q, %v)", want, norm, ok)
		}
		cfg.Theme = norm
		if err := WriteGlobalConfig(cfgPath, cfg); err != nil {
			t.Fatalf("WriteGlobalConfig(%q): %v", want, err)
		}
		reloaded, err := LoadOrCreateGlobalConfig(cfgPath)
		if err != nil {
			t.Fatalf("reload config(%q): %v", want, err)
		}
		if reloaded.Theme != want {
			t.Fatalf("reloaded theme = %q, want %q", reloaded.Theme, want)
		}
	}
	if _, ok := NormalizeTheme("neon"); ok {
		t.Fatalf("expected invalid theme 'neon' to be rejected")
	}
}

func TestSiteGroupTagsAndBackupExportDirValidation(t *testing.T) {
	g, err := NormalizeSiteGroup("  Client Sites  ")
	if err != nil || g != "Client Sites" {
		t.Fatalf("NormalizeSiteGroup = (%q, %v), want (%q, nil)", g, err, "Client Sites")
	}
	tags, err := NormalizeSiteTags([]SiteTag{
		{Name: "Woo", Color: "purple"},
		{Name: "woo", Color: "green"}, // duplicate (case-insensitive) dropped
		{Name: "Staging", Color: ""},  // empty color defaults to mint
		{Name: "  ", Color: "blue"},
	})
	if err != nil {
		t.Fatalf("NormalizeSiteTags error: %v", err)
	}
	if len(tags) != 2 {
		t.Fatalf("expected 2 normalized tags, got %+v", tags)
	}
	if tags[0].Name != "Woo" || tags[0].Color != "purple" {
		t.Fatalf("unexpected tag[0]: %+v", tags[0])
	}
	if tags[1].Name != "Staging" || tags[1].Color != "mint" {
		t.Fatalf("expected empty color fallback to mint, got %+v", tags[1])
	}
	// Unknown tag color MUST be rejected with the valid palette list.
	if _, err := NormalizeSiteTags([]SiteTag{{Name: "Staging", Color: "notacolor"}}); err == nil {
		t.Fatalf("expected unknown tag color to be rejected")
	} else if !strings.Contains(ipc.AsAPIError(err).Hint, "mint, blue, purple, amber, rose, emerald") {
		t.Fatalf("expected valid palette list in hint, got %q", ipc.AsAPIError(err).Hint)
	}

	// ValidateHomePath rejects semicolons and control chars cleanly.
	if err := ValidateHomePath(`D:\Test's $Site; (1)`); err == nil {
		t.Fatalf("expected home path with ';' to be rejected")
	}
	if err := ValidateHomePath("D:\\bad\npath"); err == nil {
		t.Fatalf("expected home path with newline to be rejected")
	}
	if err := ValidateHomePath(`D:\SleekLocal Data\h 1`); err != nil {
		t.Fatalf("expected normal spaced home path to pass, got %v", err)
	}

	// PHP byte size bounds & manifest control-char validation.
	for _, okMem := range []string{"32M", "256M", "512M", "1G", "2G", "4G", "8G"} {
		if _, err := ValidatePHPMemoryLimit(okMem); err != nil {
			t.Fatalf("expected memory_limit %q valid, got %v", okMem, err)
		}
	}
	for _, badMem := range []string{"16M", "9G", "99999G", "0M", "-1", "abc", "256M\nauto_prepend_file=evil.php"} {
		if _, err := ValidatePHPMemoryLimit(badMem); err == nil {
			t.Fatalf("expected memory_limit %q invalid, got nil", badMem)
		}
	}
	for _, okUp := range []string{"1M", "128M", "1G", "4G"} {
		if _, err := ValidatePHPUploadSize(okUp, "upload_max_filesize"); err != nil {
			t.Fatalf("expected upload size %q valid, got %v", okUp, err)
		}
	}
	for _, badUp := range []string{"0M", "5G", "99999G", "1T"} {
		if _, err := ValidatePHPUploadSize(badUp, "upload_max_filesize"); err == nil {
			t.Fatalf("expected upload size %q invalid, got nil", badUp)
		}
	}
	badManifest := SiteManifest{
		Slug:              "beta",
		MemoryLimit:       "512M\nauto_prepend_file = \"pwn.php\"",
		UploadMaxFilesize: "128M",
		PostMaxSize:       "128M",
		MaxExecutionTime:  120,
		MaxInputVars:      3000,
	}
	if err := ValidateSiteManifest(&badManifest); err == nil {
		t.Fatalf("expected newline injection in manifest to be rejected")
	}

	// BackupExportDir validation blocks drive roots, system directories, and \\?\ / \\.\ / UNC prefixes.
	for _, bad := range []string{
		`C:\`, `D:\`, `C:\Windows`, `C:\Windows\System32`, `C:\Program Files\Sleek`,
		`\\?\C:\Windows`, `\\.\C:\Windows`, `\\?\D:\Backups`, `\\server\share\backups`, `//server/share`,
	} {
		if _, err := ValidateBackupExportDir(bad); err == nil {
			t.Fatalf("expected ValidateBackupExportDir(%q) to be rejected", bad)
		}
	}
	goodDir := filepath.Join(t.TempDir(), "Backups")
	if got, err := ValidateBackupExportDir(goodDir); err != nil || got != goodDir {
		t.Fatalf("expected normal backup dir to pass, got (%q, %v)", got, err)
	}
	if got, err := ValidateBackupExportDir(""); err != nil || got != "" {
		t.Fatalf("expected empty backup dir (default) to pass, got (%q, %v)", got, err)
	}

	// ValidateExportOutputPath blocks drive roots, system directories, and device prefixes.
	for _, badOut := range []string{
		`D:\kq-root-test.zip`, `C:\kq-evil.zip`, `C:\Windows\evil.zip`,
		`C:\Windows\System32\drivers\etc\kq.zip`, `D:\`, `C:\Windows\System32`,
		`\\?\C:\Windows\evil.zip`, `\\.\C:\Windows\evil.zip`, `\\server\share\out.zip`,
	} {
		if _, err := ValidateExportOutputPath(badOut, "beta"); err == nil {
			t.Fatalf("expected ValidateExportOutputPath(%q) to be rejected", badOut)
		}
	}
	// Valid existing directory appends <slug>.zip.
	dirOut := t.TempDir()
	gotOut, err := ValidateExportOutputPath(dirOut, "beta")
	if err != nil || gotOut != filepath.Join(dirOut, "beta.zip") {
		t.Fatalf("ValidateExportOutputPath(dir) = (%q, %v), want %q", gotOut, err, filepath.Join(dirOut, "beta.zip"))
	}
	// Valid file inside subfolder passes.
	fileOut := filepath.Join(dirOut, "custom.zip")
	if got, err := ValidateExportOutputPath(fileOut, "beta"); err != nil || got != fileOut {
		t.Fatalf("ValidateExportOutputPath(file) = (%q, %v), want %q", got, err, fileOut)
	}
}
