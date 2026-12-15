//go:build windows

package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/SleekEngine/sleeklocal-press/internal/config"
)

func TestHasValidWebView2Version(t *testing.T) {
	cases := []struct {
		in   string
		want bool
	}{
		{"", false},
		{"   ", false},
		{"0.0.0.0", false},
		{"126.0.2592.68", true},
		{"158.0.4370.61", true},
	}
	for _, tc := range cases {
		if got := HasValidWebView2Version(tc.in); got != tc.want {
			t.Errorf("HasValidWebView2Version(%q) = %v, want %v", tc.in, got, tc.want)
		}
	}
}

func TestBuildSiteShellBootstrapHandlesSpecialPathCharacters(t *testing.T) {
	base := filepath.Join(t.TempDir(), "Test's $Site; 1")
	paths := config.NewPaths(base)
	cfg := SiteShellConfig{
		Slug:       "demo-shop",
		URL:        "https://demo-shop.test",
		PHPVersion: "8.4",
		DBLabel:    "MariaDB 11.4",
		PublicDir:  filepath.Join(base, "sites", "demo-shop", "public"),
		PHPDir:     filepath.Join(base, "runtimes", "php", "8.4"),
		PHPIni:     filepath.Join(base, "sites", "demo-shop", "php.ini"),
		ImagickDir: filepath.Join(base, "runtimes", "imagick", "8.4"),
	}
	// Because PublicDir contains ';', Windows Terminal must be skipped in favor of powershell.exe.
	exe, args, ps1Path, err := BuildSiteShellBootstrap(paths, cfg, `C:\Windows\System32\wt.exe`)
	if err != nil {
		t.Fatalf("BuildSiteShellBootstrap: %v", err)
	}
	if exe != "powershell.exe" {
		t.Fatalf("expected powershell.exe fallback for ';' path, got %q", exe)
	}
	if len(args) < 2 || args[len(args)-1] != ps1Path {
		t.Fatalf("unexpected args: %v", args)
	}
	ps1Bytes, err := os.ReadFile(ps1Path)
	if err != nil {
		t.Fatalf("read ps1: %v", err)
	}
	if strings.Contains(string(ps1Bytes), "Test's $Site") {
		t.Fatalf("ps1 script must NEVER interpolate user paths directly")
	}
	jsonBytes, err := os.ReadFile(strings.TrimSuffix(ps1Path, ".ps1") + ".json")
	if err != nil {
		t.Fatalf("read json: %v", err)
	}
	var parsed SiteShellConfig
	if err := json.Unmarshal(jsonBytes, &parsed); err != nil {
		t.Fatalf("unmarshal site shell json: %v", err)
	}
	if parsed.PublicDir != cfg.PublicDir || parsed.ImagickDir != cfg.ImagickDir {
		t.Fatalf("round-tripped config mismatch: %+v", parsed)
	}

	// Clean path without ';' prefers wt.exe when available.
	cleanBase := filepath.Join(t.TempDir(), "CleanHome")
	cleanPaths := config.NewPaths(cleanBase)
	cfg.PublicDir = filepath.Join(cleanBase, "sites", "demo-shop", "public")
	exe2, _, _, err := BuildSiteShellBootstrap(cleanPaths, cfg, `C:\Windows\System32\wt.exe`)
	if err != nil {
		t.Fatalf("BuildSiteShellBootstrap clean: %v", err)
	}
	if exe2 != `C:\Windows\System32\wt.exe` {
		t.Fatalf("expected wt.exe for clean path, got %q", exe2)
	}
}

func TestResolveActiveEditor(t *testing.T) {
	detected := []DetectedEditor{
		{ID: "vscode", Name: "VS Code", ExePath: `C:\VSCode\Code.exe`, Installed: true},
		{ID: "cursor", Name: "Cursor", ExePath: `C:\Cursor\Cursor.exe`, Installed: true},
	}
	ed, ok := ResolveActiveEditor("auto", "", detected)
	if !ok || ed.ID != "vscode" {
		t.Fatalf("auto pick = (%+v, %v), want vscode", ed, ok)
	}
	ed, ok = ResolveActiveEditor("cursor", "", detected)
	if !ok || ed.ID != "cursor" {
		t.Fatalf("preferred cursor = (%+v, %v)", ed, ok)
	}
	fakeCustom := filepath.Join(t.TempDir(), "MyEditor.exe")
	_ = os.WriteFile(fakeCustom, []byte("stub"), 0o600)
	ed, ok = ResolveActiveEditor("custom", fakeCustom, detected)
	if !ok || ed.ID != "custom" || ed.ExePath != fakeCustom {
		t.Fatalf("custom editor = (%+v, %v)", ed, ok)
	}
}
