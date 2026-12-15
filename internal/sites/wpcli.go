//go:build windows

package sites

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"syscall"
	"time"

	"github.com/SleekEngine/sleeklocal-press/internal/config"
	"github.com/SleekEngine/sleeklocal-press/internal/ipc"
	"github.com/SleekEngine/sleeklocal-press/internal/supervisor"
	"golang.org/x/sys/windows"
)

const DefaultWPCLIOutputLimit = 32 * 1024

// WPCLIResult holds structured output from a direct php.exe wp-cli.phar invocation.
type WPCLIResult struct {
	Slug       string `json:"slug"`
	Args       []string `json:"args"`
	ExitCode   int    `json:"exit_code"`
	Stdout     string `json:"stdout"`
	Stderr     string `json:"stderr"`
	Truncated  bool   `json:"truncated"`
	DurationMs int64  `json:"duration_ms"`
}

// RunWPCLI invokes the site's exact php.exe + wp-cli.phar directly via exec.CommandContext
// (never cmd /c or PowerShell), with all WP_CLI_* cache/packages/config env vars redirected off C:.
func RunWPCLI(
	ctx context.Context,
	paths config.Paths,
	manifest config.SiteManifest,
	sp config.SitePaths,
	wpArgs []string,
	maxOutputBytes int,
) (WPCLIResult, error) {
	return RunWPCLIWithEnv(ctx, paths, manifest, sp, wpArgs, maxOutputBytes, nil)
}

// RunWPCLIWithEnv invokes WP-CLI with optional extra environment variables (e.g. SLEEK_SMTP_ACTIVE/PORT).
func RunWPCLIWithEnv(
	ctx context.Context,
	paths config.Paths,
	manifest config.SiteManifest,
	sp config.SitePaths,
	wpArgs []string,
	maxOutputBytes int,
	extraEnv map[string]string,
) (WPCLIResult, error) {
	if maxOutputBytes <= 0 {
		maxOutputBytes = DefaultWPCLIOutputLimit
	}

	phpExe := filepath.Join(paths.PHPDir, manifest.PHPVersion, "php.exe")
	if _, err := os.Stat(phpExe); err != nil {
		return WPCLIResult{}, ipc.NewError(
			ipc.CodeRuntimeMissing,
			fmt.Sprintf("PHP %s binary not found at %s.", manifest.PHPVersion, phpExe),
			"Run `slpress init` or install the required PHP version.",
			false,
		)
	}
	wpCLIPhar := filepath.Join(paths.WPCLIDir, "wp-cli.phar")
	if _, err := os.Stat(wpCLIPhar); err != nil {
		return WPCLIResult{}, ipc.NewError(
			ipc.CodeRuntimeMissing,
			fmt.Sprintf("wp-cli.phar not found at %s.", wpCLIPhar),
			"Run `slpress init` to install default runtimes.",
			false,
		)
	}

	// Ensure site php.ini exists (even if site is currently stopped) so CLI uses the exact site extensions & temp redirects.
	iniPath := sp.PHPIniFile
	if _, err := os.Stat(iniPath); err != nil {
		var genErr error
		iniPath, genErr = supervisor.GeneratePHPIni(paths, manifest, sp)
		if genErr != nil {
			return WPCLIResult{}, genErr
		}
	}

	if err := os.MkdirAll(paths.WPCLICacheDir, 0o700); err != nil {
		return WPCLIResult{}, err
	}
	if err := os.MkdirAll(paths.WPCLIPkgDir, 0o700); err != nil {
		return WPCLIResult{}, err
	}
	if err := os.MkdirAll(paths.TmpWPCLI, 0o700); err != nil {
		return WPCLIResult{}, err
	}

	args := make([]string, 0, len(wpArgs)+4)
	args = append(args, "-c", iniPath, wpCLIPhar, "--path="+sp.PublicDir)
	args = append(args, wpArgs...)

	envOverrides := paths.WPCLIEnv()
	envOverrides["PHPRC"] = filepath.Dir(iniPath)
	envOverrides["SLEEK_LOCAL_ONLY"] = "1"
	envOverrides["SLEEK_SITE_SLUG"] = manifest.Slug
	if strings.EqualFold(manifest.DBMode, "mariadb") {
		if gcfg, cfgErr := config.LoadOrCreateGlobalConfig(paths.ConfigFile); cfgErr == nil && gcfg.MariaDBPort > 0 {
			envOverrides["SLEEK_DB_HOST"] = fmt.Sprintf("127.0.0.1:%d", gcfg.MariaDBPort)
		}
	}

	// Prepend the site's exact Imagick DLL dir (if enabled), PHP dir, and MariaDB bin dir to PATH so WP-CLI
	// loads Imagick cleanly and `wp db export|import|query` always resolves portable mariadb binaries without global PATH.
	pathParts := make([]string, 0, 4)
	if manifest.ImagickEnabled {
		imagickDir := filepath.Join(paths.ImagickDir, manifest.PHPVersion)
		if fi, err := os.Stat(filepath.Join(imagickDir, "php_imagick.dll")); err == nil && !fi.IsDir() {
			pathParts = append(pathParts, imagickDir)
			envOverrides["MAGICK_CODER_MODULE_PATH"] = imagickDir
			envOverrides["MAGICK_CODER_FILTER_PATH"] = imagickDir
			cfgDir := filepath.Join(imagickDir, "config")
			if cfi, cerr := os.Stat(cfgDir); cerr == nil && cfi.IsDir() {
				envOverrides["MAGICK_CONFIGURE_PATH"] = cfgDir
			}
		}
	}
	pathParts = append(pathParts, filepath.Dir(phpExe))
	dbBranch := manifest.DBVersion
	if dbBranch == "" || dbBranch == "sqlite" {
		dbBranch = "11.4"
	}
	mariaBin := filepath.Join(paths.MariaDBDir, dbBranch, "bin")
	if fi, err := os.Stat(mariaBin); err == nil && fi.IsDir() {
		// WP-CLI's `wp db` commands shell out to mariadb/mariadb-dump/mariadb-check without
		// quoting paths containing spaces. Provide a space-free LONG path (ephemeral 0-byte NTFS
		// junction cleaned up right after WP-CLI exits) so `where mariadb` never returns a spaced path.
		safeBin, cleanupShim := spaceSafeDirForWPCLI(mariaBin)
		if cleanupShim != nil {
			defer cleanupShim()
		}
		pathParts = append(pathParts, safeBin)
	}
	if curPath := os.Getenv("PATH"); curPath != "" {
		pathParts = append(pathParts, curPath)
	}
	envOverrides["PATH"] = strings.Join(pathParts, string(os.PathListSeparator))

	for k, v := range extraEnv {
		envOverrides[k] = v
	}

	cmd := exec.CommandContext(ctx, phpExe, args...)
	cmd.Dir = sp.PublicDir
	cmd.Env = supervisor.MergeEnv(os.Environ(), envOverrides)
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}

	var stdoutBuf, stderrBuf bytes.Buffer
	cmd.Stdout = &stdoutBuf
	cmd.Stderr = &stderrBuf

	startT := time.Now()
	runErr := cmd.Run()
	durMs := time.Since(startT).Milliseconds()

	exitCode := 0
	if runErr != nil {
		var exitErr *exec.ExitError
		if errors.As(runErr, &exitErr) {
			exitCode = exitErr.ExitCode()
		} else if errors.Is(ctx.Err(), context.DeadlineExceeded) {
			return WPCLIResult{}, ipc.NewError(
				ipc.CodeTimeout,
				fmt.Sprintf("WP-CLI timed out on site %q after %dms.", manifest.Slug, durMs),
				"Retry or inspect long-running WP-CLI command.",
				true,
			)
		} else {
			return WPCLIResult{}, fmt.Errorf("exec php.exe wp-cli.phar: %w", runErr)
		}
	}

	stdoutStr, trunc1 := truncateString(stdoutBuf.String(), maxOutputBytes)
	stderrStr, trunc2 := truncateString(stderrBuf.String(), maxOutputBytes)

	return WPCLIResult{
		Slug:       manifest.Slug,
		Args:       wpArgs,
		ExitCode:   exitCode,
		Stdout:     stdoutStr,
		Stderr:     stderrStr,
		Truncated:  trunc1 || trunc2,
		DurationMs: durMs,
	}, nil
}

// DetectSiteFromCWD resolves a unique site slug from the caller's working directory by checking
// all mounted plugin/theme source directories and site public directories.
// Fails closed if 0 or > 1 sites match (never guesses silently).
func DetectSiteFromCWD(cwd string, manifests []config.SiteManifest, paths config.Paths) (string, error) {
	if strings.TrimSpace(cwd) == "" {
		return "", ipc.NewError(
			ipc.CodeInvalidArgument,
			"Could not determine current working directory to auto-detect site.",
			"Pass an explicit site slug: `slpress wp <slug> -- <args...>`.",
			false,
		)
	}
	absCWD, err := filepath.Abs(cwd)
	if err != nil {
		return "", ipc.NewError(
			ipc.CodeInvalidArgument,
			fmt.Sprintf("Invalid working directory %q: %v", cwd, err),
			"Pass an explicit site slug: `slpress wp <slug> -- <args...>`.",
			false,
		)
	}
	normCWD := normalizeWinPath(absCWD)

	matchSet := make(map[string]struct{})
	for _, m := range manifests {
		// 1. Check mounted source directories.
		for _, mnt := range m.Mounts {
			if pathIsSameOrChild(normCWD, normalizeWinPath(mnt.SourceDir)) {
				matchSet[m.Slug] = struct{}{}
			}
			if pathIsSameOrChild(normCWD, normalizeWinPath(mnt.TargetPath)) {
				matchSet[m.Slug] = struct{}{}
			}
		}
		// 2. Check site root / public directory.
		sp := paths.SitePathsFor(m.Slug)
		if pathIsSameOrChild(normCWD, normalizeWinPath(sp.Root)) {
			matchSet[m.Slug] = struct{}{}
		}
	}

	matches := make([]string, 0, len(matchSet))
	for slug := range matchSet {
		matches = append(matches, slug)
	}
	sort.Strings(matches)

	switch len(matches) {
	case 0:
		return "", ipc.NewError(
			ipc.CodeSiteNotFound,
			fmt.Sprintf("No SleekLocal site mounts or owns directory %s.", absCWD),
			"Specify an explicit site slug: `slpress wp <slug> -- <args...>` (or mount this folder via `slpress mount`).",
			false,
		)
	case 1:
		return matches[0], nil
	default:
		return "", ipc.NewError(
			ipc.CodeInvalidArgument,
			fmt.Sprintf("Ambiguous directory %s: mounted by multiple sites (%s).", absCWD, strings.Join(matches, ", ")),
			fmt.Sprintf("Specify an explicit site slug, e.g. `slpress wp %s -- <args...>`.", matches[0]),
			false,
		)
	}
}

func normalizeWinPath(p string) string {
	if p == "" {
		return ""
	}
	if abs, err := filepath.Abs(p); err == nil {
		p = abs
	}
	return strings.ToLower(filepath.Clean(p))
}

func pathIsSameOrChild(candidate, parent string) bool {
	if candidate == "" || parent == "" {
		return false
	}
	if candidate == parent {
		return true
	}
	prefix := parent
	if !strings.HasSuffix(prefix, string(os.PathSeparator)) {
		prefix += string(os.PathSeparator)
	}
	return strings.HasPrefix(candidate, prefix)
}

func truncateString(s string, maxBytes int) (string, bool) {
	if len(s) <= maxBytes {
		return s, false
	}
	return s[:maxBytes] + "\n... [output truncated]", true
}

// winShortPath returns the Windows 8.3 short path for p via GetShortPathNameW if available.
func winShortPath(p string) (string, bool) {
	ptr, err := windows.UTF16PtrFromString(p)
	if err != nil {
		return p, false
	}
	buf := make([]uint16, 260)
	n, err := windows.GetShortPathName(ptr, &buf[0], uint32(len(buf)))
	if err != nil || n == 0 {
		return p, false
	}
	if int(n) >= len(buf) {
		buf = make([]uint16, n+1)
		n, err = windows.GetShortPathName(ptr, &buf[0], uint32(len(buf)))
		if err != nil || n == 0 {
			return p, false
		}
	}
	return windows.UTF16ToString(buf[:n]), true
}

// spaceSafeDirForWPCLI returns a space-free LONG path to dir (plus an optional cleanup func)
// so WP-CLI `db` commands never break when SLPRESS_HOME contains spaces (e.g. "C:\Users\First Last\..."
// or "D:\h 1"). Windows `where.exe` expands 8.3 short paths back to long paths with spaces, so when
// dir contains spaces we create an ephemeral 0-byte NTFS junction under a space-free long path
// (`%PUBLIC%\SleekLocal-Shims` or `%ProgramData%\SleekLocal-Shims`) and unlink it immediately in defer.
func spaceSafeDirForWPCLI(dir string) (string, func()) {
	if !strings.Contains(dir, " ") {
		return dir, nil
	}
	candidates := []string{
		os.Getenv("PUBLIC"),
		os.Getenv("ProgramData"),
	}
	for _, base := range candidates {
		base = strings.TrimSpace(base)
		if base == "" || strings.Contains(base, " ") {
			continue
		}
		shimParent := filepath.Join(base, "SleekLocal-Shims")
		if err := os.MkdirAll(shimParent, 0o700); err != nil {
			continue
		}
		sum := sha256.Sum256([]byte(fmt.Sprintf("%s|%d|%d", strings.ToLower(filepath.Clean(dir)), os.Getpid(), time.Now().UnixNano())))
		shimDir := filepath.Join(shimParent, "mdb-"+hex.EncodeToString(sum[:6]))
		if err := CreateJunction(shimDir, dir); err == nil {
			cleanup := func() {
				_ = RemoveJunctionOnly(shimDir)
				_ = os.Remove(shimParent) // removes parent dir only if empty
			}
			return shimDir, cleanup
		}
	}
	if short, ok := winShortPath(dir); ok && !strings.Contains(short, " ") {
		return short, nil
	}
	return dir, nil
}
