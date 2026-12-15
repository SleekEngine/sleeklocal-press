//go:build windows

package sites

import (
	"os"
	"path/filepath"
	"testing"
)

func TestValidateMountSourceDirH3(t *testing.T) {
	tmp := t.TempDir()

	// Valid plugin directory (contains PHP file with Plugin Name: header).
	goodPlugin := filepath.Join(tmp, "my-awesome-plugin")
	_ = os.MkdirAll(goodPlugin, 0o700)
	_ = os.WriteFile(filepath.Join(goodPlugin, "my-awesome-plugin.php"), []byte("<?php\n/*\n * Plugin Name: My Awesome Plugin\n */\n"), 0o600)
	if err := ValidateMountSourceDir(goodPlugin, "plugin"); err != nil {
		t.Fatalf("expected valid plugin dir accepted, got: %v", err)
	}

	// Invalid plugin directory (no Plugin Name header).
	badPlugin := filepath.Join(tmp, "random-folder")
	_ = os.MkdirAll(badPlugin, 0o700)
	_ = os.WriteFile(filepath.Join(badPlugin, "notes.txt"), []byte("hello"), 0o600)
	if err := ValidateMountSourceDir(badPlugin, "plugin"); err == nil {
		t.Fatalf("expected folder without WordPress plugin header to be refused")
	}

	// Valid theme directory (contains style.css).
	goodTheme := filepath.Join(tmp, "my-theme")
	_ = os.MkdirAll(goodTheme, 0o700)
	_ = os.WriteFile(filepath.Join(goodTheme, "style.css"), []byte("/* Theme Name: My Theme */\n"), 0o600)
	if err := ValidateMountSourceDir(goodTheme, "theme"); err != nil {
		t.Fatalf("expected valid theme dir accepted, got: %v", err)
	}

	// Invalid theme directory (missing style.css).
	if err := ValidateMountSourceDir(badPlugin, "theme"); err == nil {
		t.Fatalf("expected folder without style.css to be refused for theme mount")
	}

	// Dot-folder (.ssh, .aws) MUST be refused even if it contains a plugin header!
	dotSSH := filepath.Join(tmp, ".ssh")
	_ = os.MkdirAll(dotSSH, 0o700)
	_ = os.WriteFile(filepath.Join(dotSSH, "id.php"), []byte("<?php\n// Plugin Name: Sneaky\n"), 0o600)
	if err := ValidateMountSourceDir(dotSSH, "plugin"); err == nil {
		t.Fatalf("expected .ssh dot-folder to be refused")
	}

	nestedDot := filepath.Join(tmp, ".aws", "plugin")
	_ = os.MkdirAll(nestedDot, 0o700)
	_ = os.WriteFile(filepath.Join(nestedDot, "p.php"), []byte("<?php\n// Plugin Name: Sneaky\n"), 0o600)
	if err := ValidateMountSourceDir(nestedDot, "plugin"); err == nil {
		t.Fatalf("expected nested .aws dot-folder to be refused")
	}

	// %USERPROFILE% root and Windows system root MUST be refused.
	if up := os.Getenv("USERPROFILE"); up != "" {
		if err := ValidateMountSourceDir(up, "plugin"); err == nil {
			t.Fatalf("expected USERPROFILE root to be refused")
		}
	}
	if sysRoot := os.Getenv("SystemRoot"); sysRoot != "" {
		if err := ValidateMountSourceDir(sysRoot, "plugin"); err == nil {
			t.Fatalf("expected SystemRoot to be refused")
		}
	}
	if err := ValidateMountSourceDir(`C:\`, "plugin"); err == nil {
		t.Fatalf("expected drive root C:\\ to be refused")
	}
}
