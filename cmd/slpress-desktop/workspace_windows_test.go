//go:build windows

package main

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/SleekEngine/sleeklocal-press/internal/config"
	"golang.org/x/sys/windows"
)

func TestSiteShellBootstrapPowerShell51Execution(t *testing.T) {
	home := t.TempDir()
	paths := config.NewPaths(home)
	if err := paths.EnsureDirs(); err != nil {
		t.Fatalf("EnsureDirs: %v", err)
	}
	pubDir := filepath.Join(paths.SitesDir, "alpha", "public")
	phpDir := filepath.Join(paths.PHPDir, "8.4")
	if err := os.MkdirAll(pubDir, 0o755); err != nil {
		t.Fatalf("mkdir pubDir: %v", err)
	}
	if err := os.MkdirAll(phpDir, 0o755); err != nil {
		t.Fatalf("mkdir phpDir: %v", err)
	}
	phpIni := filepath.Join(paths.SitesDir, "alpha", "php.ini")
	if err := os.WriteFile(phpIni, []byte("; test\n"), 0o600); err != nil {
		t.Fatalf("write php.ini: %v", err)
	}

	cfg := SiteShellConfig{
		Slug:          "alpha",
		URL:           "https://alpha.test",
		PHPVersion:    "8.4",
		DBLabel:       "MariaDB 11.4",
		PublicDir:     pubDir,
		PHPDir:        phpDir,
		PHPIni:        phpIni,
		WPCLIPar:      filepath.Join(paths.WPCLIDir, "wp-cli.phar"),
		WPCLICacheDir: paths.WPCLICacheDir,
		WPCLIPkgDir:   paths.WPCLIPkgDir,
		WPCLIConfig:   paths.WPCLIConfig,
		TmpDir:        paths.TmpWPCLI,
	}

	exe, args, ps1Path, err := BuildSiteShellBootstrap(paths, cfg, "")
	if err != nil {
		t.Fatalf("BuildSiteShellBootstrap: %v", err)
	}
	if !strings.EqualFold(exe, "powershell.exe") || len(args) == 0 {
		t.Fatalf("unexpected launch command: exe=%q args=%v", exe, args)
	}

	raw, err := os.ReadFile(ps1Path)
	if err != nil {
		t.Fatalf("read ps1: %v", err)
	}
	if !bytes.HasPrefix(raw, []byte{0xEF, 0xBB, 0xBF}) {
		t.Fatalf("expected UTF-8 BOM prefix on %s", ps1Path)
	}
	body := raw[3:]
	for i, b := range body {
		if b > 0x7F {
			t.Fatalf("non-ASCII byte 0x%02X at offset %d in staticSiteShellPS1", b, i)
		}
	}

	psExe, err := exec.LookPath("powershell.exe")
	if err != nil {
		t.Skip("powershell.exe not found in PATH")
	}
	cmd := exec.Command(psExe, "-NoLogo", "-NoProfile", "-NonInteractive", "-ExecutionPolicy", "Bypass", "-File", ps1Path)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("powershell.exe failed on generated Site Shell script: %v\nOutput:\n%s", err, string(out))
	}
	outStr := string(out)
	if !strings.Contains(outStr, "SleekLocal Press Site Shell | alpha (PHP 8.4 | MariaDB 11.4 | https://alpha.test)") {
		t.Fatalf("unexpected Site Shell banner output:\n%s", outStr)
	}
}

func TestSpawnInteractiveConsoleStaysOpenOnNoExit(t *testing.T) {
	psExe, err := exec.LookPath("powershell.exe")
	if err != nil {
		t.Skip("powershell.exe not found in PATH")
	}
	pid, err := spawnInteractiveConsole(psExe, []string{"-NoExit", "-NoLogo", "-NoProfile", "-Command", "$null = 1"}, t.TempDir())
	if err != nil {
		t.Fatalf("spawnInteractiveConsole: %v", err)
	}
	if pid == 0 {
		t.Fatalf("expected non-zero PID")
	}
	h, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION|windows.PROCESS_TERMINATE|windows.SYNCHRONIZE, false, pid)
	if err != nil {
		t.Fatalf("OpenProcess(%d): %v", pid, err)
	}
	defer windows.CloseHandle(h)
	defer func() { _ = windows.TerminateProcess(h, 0) }()

	// Wait 1.2s and confirm powershell.exe -NoExit did NOT immediately exit on NUL stdin EOF.
	waitRes, err := windows.WaitForSingleObject(h, uint32((1200 * time.Millisecond).Milliseconds()))
	if err != nil {
		t.Fatalf("WaitForSingleObject: %v", err)
	}
	if waitRes != uint32(windows.WAIT_TIMEOUT) {
		var code uint32
		_ = windows.GetExitCodeProcess(h, &code)
		t.Fatalf("interactive PowerShell console exited prematurely (wait=%d, exitCode=%d); stdin must not be redirected to NUL", waitRes, code)
	}
}
