//go:build windows

package main

import (
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"unsafe"

	"github.com/SleekEngine/sleeklocal-press/internal/config"
	"github.com/SleekEngine/sleeklocal-press/internal/ipc"
	"golang.org/x/sys/windows"
)

// DetectedEditor describes a locally installed code editor discovered on Windows.
type DetectedEditor struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	ExePath   string `json:"exe_path,omitempty"`
	Installed bool   `json:"installed"`
}

// DetectInstalledEditors checks standard Windows install locations and PATH for popular code editors.
func DetectInstalledEditors() []DetectedEditor {
	localApp := os.Getenv("LOCALAPPDATA")
	progFiles := os.Getenv("ProgramFiles")
	progFilesX86 := os.Getenv("ProgramFiles(x86)")

	findFirst := func(candidates []string, pathBins []string) string {
		for _, c := range candidates {
			if strings.TrimSpace(c) == "" {
				continue
			}
			if fi, err := os.Stat(c); err == nil && !fi.IsDir() {
				return c
			}
		}
		for _, bin := range pathBins {
			if p, err := exec.LookPath(bin); err == nil {
				if abs, aErr := filepath.Abs(p); aErr == nil {
					return abs
				}
				return p
			}
		}
		return ""
	}

	findPhpStorm := func() string {
		// Check JetBrains Toolbox & Program Files\JetBrains\PhpStorm*\bin\phpstorm64.exe
		var globs []string
		if localApp != "" {
			globs = append(globs,
				filepath.Join(localApp, "Programs", "PhpStorm", "bin", "phpstorm64.exe"),
				filepath.Join(localApp, "JetBrains", "Toolbox", "apps", "PhpStorm", "ch-*", "*", "bin", "phpstorm64.exe"),
			)
		}
		if progFiles != "" {
			globs = append(globs, filepath.Join(progFiles, "JetBrains", "PhpStorm*", "bin", "phpstorm64.exe"))
		}
		for _, g := range globs {
			if matches, err := filepath.Glob(g); err == nil && len(matches) > 0 {
				return matches[len(matches)-1]
			}
		}
		if p, err := exec.LookPath("phpstorm64.exe"); err == nil {
			return p
		}
		return ""
	}

	specs := []struct {
		id    string
		name  string
		paths []string
		bins  []string
		fn    func() string
	}{
		{
			id:   "vscode",
			name: "VS Code",
			paths: []string{
				filepath.Join(localApp, "Programs", "Microsoft VS Code", "Code.exe"),
				filepath.Join(progFiles, "Microsoft VS Code", "Code.exe"),
				filepath.Join(progFilesX86, "Microsoft VS Code", "Code.exe"),
			},
			bins: []string{"Code.exe"},
		},
		{
			id:   "cursor",
			name: "Cursor",
			paths: []string{
				filepath.Join(localApp, "Programs", "cursor", "Cursor.exe"),
				filepath.Join(localApp, "Programs", "Cursor", "Cursor.exe"),
				filepath.Join(progFiles, "Cursor", "Cursor.exe"),
			},
			bins: []string{"Cursor.exe"},
		},
		{
			id:   "windsurf",
			name: "Windsurf",
			paths: []string{
				filepath.Join(localApp, "Programs", "Windsurf", "Windsurf.exe"),
				filepath.Join(progFiles, "Windsurf", "Windsurf.exe"),
			},
			bins: []string{"Windsurf.exe"},
		},
		{
			id:   "antigravity",
			name: "Antigravity",
			paths: []string{
				filepath.Join(localApp, "Programs", "Antigravity", "Antigravity.exe"),
				filepath.Join(progFiles, "Antigravity", "Antigravity.exe"),
			},
			bins: []string{"Antigravity.exe"},
		},
		{
			id:   "kiro",
			name: "Kiro",
			paths: []string{
				filepath.Join(localApp, "Programs", "Kiro", "Kiro.exe"),
				filepath.Join(progFiles, "Kiro", "Kiro.exe"),
			},
			bins: []string{"Kiro.exe"},
		},
		{
			id:   "phpstorm",
			name: "PhpStorm",
			fn:   findPhpStorm,
		},
	}

	out := make([]DetectedEditor, 0, len(specs))
	for _, sp := range specs {
		exe := ""
		if sp.fn != nil {
			exe = sp.fn()
		} else {
			exe = findFirst(sp.paths, sp.bins)
		}
		out = append(out, DetectedEditor{
			ID:        sp.id,
			Name:      sp.name,
			ExePath:   exe,
			Installed: exe != "",
		})
	}
	return out
}

// ResolveActiveEditor chooses the best available code editor honoring preferred + customPath.
func ResolveActiveEditor(preferred, customPath string, detected []DetectedEditor) (DetectedEditor, bool) {
	pref := strings.ToLower(strings.TrimSpace(preferred))
	if pref == "custom" && strings.TrimSpace(customPath) != "" {
		if fi, err := os.Stat(customPath); err == nil && !fi.IsDir() {
			base := strings.TrimSuffix(filepath.Base(customPath), filepath.Ext(customPath))
			return DetectedEditor{
				ID:        "custom",
				Name:      base,
				ExePath:   customPath,
				Installed: true,
			}, true
		}
	}
	if pref != "" && pref != "auto" {
		for _, ed := range detected {
			if ed.ID == pref && ed.Installed {
				return ed, true
			}
		}
	}
	for _, ed := range detected {
		if ed.Installed {
			return ed, true
		}
	}
	return DetectedEditor{}, false
}

// LaunchEditorSafe opens targetDir directly in editorExe via CreateProcess (never shell interpolation).
func LaunchEditorSafe(editorExe, targetDir string) error {
	if strings.TrimSpace(editorExe) == "" {
		return ipc.NewError(ipc.CodeRuntimeMissing, "No installed code editor detected.", "Install VS Code, Cursor, Windsurf, Antigravity, Kiro, or PhpStorm, or configure a custom editor path in Tools & Maintenance.", false)
	}
	if fi, err := os.Stat(editorExe); err != nil || fi.IsDir() {
		return ipc.NewError(ipc.CodeRuntimeMissing, fmt.Sprintf("Editor executable not found at %s.", editorExe), "Update your Preferred Editor in Tools & Maintenance.", false)
	}
	cmd := exec.Command(editorExe, targetDir)
	cmd.Dir = targetDir
	cmd.SysProcAttr = &syscall.SysProcAttr{
		CreationFlags: windows.DETACHED_PROCESS | windows.CREATE_NEW_PROCESS_GROUP,
	}
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("launch editor %s: %w", editorExe, err)
	}
	_ = cmd.Process.Release()
	return nil
}

// SiteShellConfig is serialized as JSON to <SLPRESS_HOME>\tmp\site-shell-<slug>.json so the
// static PowerShell bootstrap script never interpolates untrusted paths or special characters.
type SiteShellConfig struct {
	Slug          string `json:"slug"`
	URL           string `json:"url"`
	PHPVersion    string `json:"php_version"`
	DBLabel       string `json:"db_label"`
	PublicDir     string `json:"public_dir"`
	BinDir        string `json:"bin_dir"`
	PHPDir        string `json:"php_dir"`
	PHPIni        string `json:"php_ini"`
	ImagickDir    string `json:"imagick_dir,omitempty"`
	MariaDBBin    string `json:"mariadb_bin,omitempty"`
	WPCLIPar      string `json:"wp_cli_phar"`
	WPCLICacheDir string `json:"wp_cli_cache_dir"`
	WPCLIPkgDir   string `json:"wp_cli_packages_dir"`
	WPCLIConfig   string `json:"wp_cli_config_path"`
	TmpDir        string `json:"tmp_dir"`
}

const staticSiteShellPS1 = `$ErrorActionPreference = 'SilentlyContinue'
$cfgPath = Join-Path $PSScriptRoot ($MyInvocation.MyCommand.Name -replace '\.ps1$', '.json')
if (-not (Test-Path -LiteralPath $cfgPath)) {
    Write-Host "SleekLocal Press Site Shell config missing: $cfgPath" -ForegroundColor Red
    exit 1
}
$cfg = Get-Content -LiteralPath $cfgPath -Raw -Encoding UTF8 | ConvertFrom-Json

$prepend = New-Object System.Collections.Generic.List[string]
if ($cfg.bin_dir -and (Test-Path -LiteralPath $cfg.bin_dir)) { $prepend.Add($cfg.bin_dir) }
if ($cfg.php_dir -and (Test-Path -LiteralPath $cfg.php_dir)) { $prepend.Add($cfg.php_dir) }
if ($cfg.imagick_dir -and (Test-Path -LiteralPath $cfg.imagick_dir)) {
    $prepend.Add($cfg.imagick_dir)
    $env:MAGICK_CODER_MODULE_PATH = $cfg.imagick_dir
    $env:MAGICK_CODER_FILTER_PATH = $cfg.imagick_dir
    $magickCfg = Join-Path $cfg.imagick_dir 'config'
    if (Test-Path -LiteralPath $magickCfg) {
        $env:MAGICK_CONFIGURE_PATH = $magickCfg
    }
}
if ($cfg.mariadb_bin -and (Test-Path -LiteralPath $cfg.mariadb_bin)) { $prepend.Add($cfg.mariadb_bin) }
if ($prepend.Count -gt 0) {
    $env:PATH = ($prepend -join ';') + ';' + $env:PATH
}

if ($cfg.php_ini) {
    $env:PHPRC = Split-Path -Parent $cfg.php_ini
}
if ($cfg.wp_cli_cache_dir) { $env:WP_CLI_CACHE_DIR = $cfg.wp_cli_cache_dir }
if ($cfg.wp_cli_packages_dir) { $env:WP_CLI_PACKAGES_DIR = $cfg.wp_cli_packages_dir }
if ($cfg.wp_cli_config_path) { $env:WP_CLI_CONFIG_PATH = $cfg.wp_cli_config_path }
if ($cfg.tmp_dir) {
    $env:TEMP = $cfg.tmp_dir
    $env:TMP = $cfg.tmp_dir
}

$script:SleekPHPExe = Join-Path $cfg.php_dir 'php.exe'
$script:SleekPHPIni = $cfg.php_ini
$script:SleekWPPhar = $cfg.wp_cli_phar

function global:wp {
    & $script:SleekPHPExe -c $script:SleekPHPIni $script:SleekWPPhar @args
}

if ($cfg.public_dir -and (Test-Path -LiteralPath $cfg.public_dir)) {
    Set-Location -LiteralPath $cfg.public_dir
}

$Host.UI.RawUI.WindowTitle = "SleekLocal Press Shell - $($cfg.slug)"
Write-Host ("SleekLocal Press Site Shell | {0} (PHP {1} | {2} | {3})" -f $cfg.slug, $cfg.php_version, $cfg.db_label, $cfg.url) -ForegroundColor Cyan
Write-Host "Session tools ready: wp, php, mariadb, slpress (zero global PATH changes)" -ForegroundColor DarkGray
`

// BuildSiteShellBootstrap writes the JSON config and static PowerShell bootstrap script into paths.TmpDir
// and returns the launch executable and arguments (preferring Windows Terminal wt.exe when safe).
func BuildSiteShellBootstrap(paths config.Paths, cfg SiteShellConfig, wtPath string) (exe string, args []string, ps1Path string, err error) {
	if err := config.ValidateSlug(cfg.Slug); err != nil {
		return "", nil, "", err
	}
	if err := os.MkdirAll(paths.TmpDir, 0o700); err != nil {
		return "", nil, "", fmt.Errorf("create tmp dir for site shell: %w", err)
	}
	baseName := "site-shell-" + cfg.Slug
	jsonPath := filepath.Join(paths.TmpDir, baseName+".json")
	ps1Path = filepath.Join(paths.TmpDir, baseName+".ps1")

	rawJSON, err := json.MarshalIndent(cfg, "", "  ")
	if err != nil {
		return "", nil, "", err
	}
	if err := os.WriteFile(jsonPath, rawJSON, 0o600); err != nil {
		return "", nil, "", fmt.Errorf("write site shell config: %w", err)
	}
	// Prepend UTF-8 BOM so Windows PowerShell 5.1 always decodes as UTF-8 instead of Windows-1252.
	ps1Bytes := append([]byte{0xEF, 0xBB, 0xBF}, []byte(staticSiteShellPS1)...)
	if err := os.WriteFile(ps1Path, ps1Bytes, 0o600); err != nil {
		return "", nil, "", fmt.Errorf("write site shell script: %w", err)
	}

	psArgs := []string{"-NoExit", "-NoLogo", "-ExecutionPolicy", "Bypass", "-File", ps1Path}
	// Windows Terminal treats `;` in command-line arguments as a WT subcommand separator;
	// fall back cleanly to powershell.exe whenever a path contains `;`.
	canUseWT := wtPath != "" && !strings.Contains(cfg.PublicDir, ";") && !strings.Contains(ps1Path, ";")
	if canUseWT {
		wtArgs := append([]string{"-d", cfg.PublicDir, "--", "powershell.exe"}, psArgs...)
		return wtPath, wtArgs, ps1Path, nil
	}
	return "powershell.exe", psArgs, ps1Path, nil
}

// spawnInteractiveConsole launches an interactive console process via CreateProcessW with
// bInheritHandles=false and StartupInfo.Flags=0 so Windows binds the new console's real
// CONIN$/CONOUT$/CONERR$ handles (unlike os/exec, which maps nil Stdin to NUL and causes
// `powershell.exe -NoExit` to hit immediate EOF and close its window).
func spawnInteractiveConsole(exe string, args []string, workDir string) (uint32, error) {
	resolvedExe := exe
	if !filepath.IsAbs(resolvedExe) {
		found, err := exec.LookPath(resolvedExe)
		if err != nil {
			return 0, fmt.Errorf("resolve console executable %s: %w", exe, err)
		}
		resolvedExe = found
	}
	appPtr, err := windows.UTF16PtrFromString(resolvedExe)
	if err != nil {
		return 0, fmt.Errorf("encode executable path: %w", err)
	}
	cmdLine := windows.ComposeCommandLine(append([]string{resolvedExe}, args...))
	cmdLinePtr, err := windows.UTF16PtrFromString(cmdLine)
	if err != nil {
		return 0, fmt.Errorf("encode command line: %w", err)
	}
	var dirPtr *uint16
	if strings.TrimSpace(workDir) != "" {
		dirPtr, err = windows.UTF16PtrFromString(workDir)
		if err != nil {
			return 0, fmt.Errorf("encode working directory: %w", err)
		}
	}
	var si windows.StartupInfo
	si.Cb = uint32(unsafe.Sizeof(si))
	var pi windows.ProcessInformation
	flags := uint32(windows.CREATE_NEW_CONSOLE | windows.CREATE_NEW_PROCESS_GROUP)
	if err := windows.CreateProcess(appPtr, cmdLinePtr, nil, nil, false, flags, nil, dirPtr, &si, &pi); err != nil {
		return 0, err
	}
	_ = windows.CloseHandle(pi.Thread)
	_ = windows.CloseHandle(pi.Process)
	return pi.ProcessId, nil
}

// LaunchSiteShell opens a session-only PowerShell / Windows Terminal shell pre-configured for the given site.
func LaunchSiteShell(paths config.Paths, detail ipc.SiteDetail) (string, error) {
	binDir := ""
	if self, err := os.Executable(); err == nil {
		binDir = filepath.Dir(self)
	}
	phpDir := filepath.Join(paths.PHPDir, detail.PHPVersion)
	imagickDir := ""
	if detail.ImagickEnabled {
		cand := filepath.Join(paths.ImagickDir, detail.PHPVersion)
		if fi, err := os.Stat(filepath.Join(cand, "php_imagick.dll")); err == nil && !fi.IsDir() {
			imagickDir = cand
		}
	}
	dbBranch := detail.DBVersion
	if dbBranch == "" || strings.EqualFold(detail.DBMode, "sqlite") {
		dbBranch = "11.4"
	}
	mariaBin := filepath.Join(paths.MariaDBDir, dbBranch, "bin")
	if fi, err := os.Stat(mariaBin); err != nil || !fi.IsDir() {
		mariaBin = ""
	}
	dbLabel := "SQLite"
	if !strings.EqualFold(detail.DBMode, "sqlite") {
		dbLabel = "MariaDB " + detail.DBVersion
	}

	cfg := SiteShellConfig{
		Slug:          detail.Slug,
		URL:           detail.URL,
		PHPVersion:    detail.PHPVersion,
		DBLabel:       dbLabel,
		PublicDir:     detail.PublicDir,
		BinDir:        binDir,
		PHPDir:        phpDir,
		PHPIni:        detail.PHPIniPath,
		ImagickDir:    imagickDir,
		MariaDBBin:    mariaBin,
		WPCLIPar:      filepath.Join(paths.WPCLIDir, "wp-cli.phar"),
		WPCLICacheDir: paths.WPCLICacheDir,
		WPCLIPkgDir:   paths.WPCLIPkgDir,
		WPCLIConfig:   paths.WPCLIConfig,
		TmpDir:        paths.TmpWPCLI,
	}

	wtPath, _ := exec.LookPath("wt.exe")
	exe, args, _, err := BuildSiteShellBootstrap(paths, cfg, wtPath)
	if err != nil {
		return "", err
	}

	if _, err := spawnInteractiveConsole(exe, args, detail.PublicDir); err != nil {
		// Retry with powershell.exe directly if wt.exe failed to launch.
		if !strings.EqualFold(filepath.Base(exe), "powershell.exe") {
			psExe, psArgs, _, bErr := BuildSiteShellBootstrap(paths, cfg, "")
			if bErr != nil {
				return "", bErr
			}
			if _, err2 := spawnInteractiveConsole(psExe, psArgs, detail.PublicDir); err2 != nil {
				return "", fmt.Errorf("launch site shell: %w", err2)
			}
			return "powershell", nil
		}
		return "", fmt.Errorf("launch site shell: %w", err)
	}
	if strings.EqualFold(filepath.Base(exe), "wt.exe") {
		return "windows_terminal", nil
	}
	return "powershell", nil
}
