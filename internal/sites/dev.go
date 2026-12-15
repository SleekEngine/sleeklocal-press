//go:build windows

package sites

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"syscall"
	"time"

	sleeklocal "github.com/SleekEngine/sleeklocal-press"
	"github.com/SleekEngine/sleeklocal-press/internal/config"
	"github.com/SleekEngine/sleeklocal-press/internal/ipc"
	"github.com/SleekEngine/sleeklocal-press/internal/runtimes"
	"github.com/SleekEngine/sleeklocal-press/internal/supervisor"
)

// SiteConfigUpdate describes requested per-site WordPress/PHP dev toggle changes.
type SiteConfigUpdate struct {
	WPDebug           *bool   `json:"wp_debug,omitempty"`
	WPDebugLog        *bool   `json:"wp_debug_log,omitempty"`
	WPDebugDisplay    *bool   `json:"wp_debug_display,omitempty"`
	ScriptDebug       *bool   `json:"script_debug,omitempty"`
	WPEnvironmentType *string `json:"wp_environment_type,omitempty"`
	MemoryLimit       *string `json:"memory_limit,omitempty"`
	MaxExecutionTime  *int    `json:"max_execution_time,omitempty"`
	UploadMaxFilesize *string `json:"upload_max_filesize,omitempty"`
	PostMaxSize       *string `json:"post_max_size,omitempty"`
	MaxInputVars      *int    `json:"max_input_vars,omitempty"`
}

// SiteConfigState represents the effective per-site WP & PHP dev settings.
type SiteConfigState struct {
	Slug              string `json:"slug"`
	WPDebug           string `json:"wp_debug"`
	WPDebugLog        string `json:"wp_debug_log"`
	WPDebugDisplay    string `json:"wp_debug_display"`
	ScriptDebug       string `json:"script_debug"`
	WPEnvironmentType string `json:"wp_environment_type"`
	MemoryLimit       string `json:"memory_limit"`
	MaxExecutionTime  int    `json:"max_execution_time"`
	UploadMaxFilesize string `json:"upload_max_filesize"`
	PostMaxSize       string `json:"post_max_size"`
	MaxInputVars      int    `json:"max_input_vars"`
	PHPIniPath        string `json:"php_ini_path,omitempty"`
	XdebugEnabled     bool   `json:"xdebug_enabled"`
	ImagickEnabled    bool   `json:"imagick_enabled"`
	PHPRestarted      bool   `json:"php_restarted,omitempty"`
}

// ApplySiteConfig applies WP constants via `wp config set` (never corrupting user wp-config.php code)
// and PHP limits via manifest + regenerated php.ini. Returns (state, phpNeedsRestart, error).
func ApplySiteConfig(
	ctx context.Context,
	paths config.Paths,
	manifest *config.SiteManifest,
	sp config.SitePaths,
	upd SiteConfigUpdate,
) (SiteConfigState, bool, error) {
	phpChanged := false

	// Validate PHP inputs first before mutating anything.
	if upd.MemoryLimit != nil {
		v, err := config.ValidatePHPMemoryLimit(*upd.MemoryLimit)
		if err != nil {
			return SiteConfigState{}, false, err
		}
		manifest.MemoryLimit = v
		phpChanged = true
	}
	if upd.UploadMaxFilesize != nil {
		v, err := config.ValidatePHPUploadSize(*upd.UploadMaxFilesize, "upload_max_filesize")
		if err != nil {
			return SiteConfigState{}, false, err
		}
		manifest.UploadMaxFilesize = v
		phpChanged = true
	}
	if upd.PostMaxSize != nil {
		v, err := config.ValidatePHPUploadSize(*upd.PostMaxSize, "post_max_size")
		if err != nil {
			return SiteConfigState{}, false, err
		}
		manifest.PostMaxSize = v
		phpChanged = true
	}
	if upd.MaxInputVars != nil {
		if err := config.ValidatePHPMaxInputVars(*upd.MaxInputVars); err != nil {
			return SiteConfigState{}, false, err
		}
		manifest.MaxInputVars = *upd.MaxInputVars
		phpChanged = true
	}
	if upd.MaxExecutionTime != nil {
		if err := config.ValidatePHPMaxExecutionTime(*upd.MaxExecutionTime); err != nil {
			return SiteConfigState{}, false, err
		}
		manifest.MaxExecutionTime = *upd.MaxExecutionTime
		phpChanged = true
	}
	if upd.WPEnvironmentType != nil {
		env := strings.ToLower(strings.TrimSpace(*upd.WPEnvironmentType))
		switch env {
		case "local", "development", "staging", "production":
		default:
			return SiteConfigState{}, false, ipc.NewError(ipc.CodeInvalidArgument, fmt.Sprintf("Invalid WP_ENVIRONMENT_TYPE %q.", env), "Allowed values: local, development, staging, production.", false)
		}
		if err := wpConfigSet(ctx, paths, *manifest, sp, "WP_ENVIRONMENT_TYPE", env, false); err != nil {
			return SiteConfigState{}, false, err
		}
	}

	if upd.WPDebug != nil {
		if err := wpConfigSet(ctx, paths, *manifest, sp, "WP_DEBUG", strconv.FormatBool(*upd.WPDebug), true); err != nil {
			return SiteConfigState{}, false, err
		}
	}
	if upd.WPDebugLog != nil {
		if err := wpConfigSet(ctx, paths, *manifest, sp, "WP_DEBUG_LOG", strconv.FormatBool(*upd.WPDebugLog), true); err != nil {
			return SiteConfigState{}, false, err
		}
	}
	if upd.WPDebugDisplay != nil {
		if err := wpConfigSet(ctx, paths, *manifest, sp, "WP_DEBUG_DISPLAY", strconv.FormatBool(*upd.WPDebugDisplay), true); err != nil {
			return SiteConfigState{}, false, err
		}
	}
	if upd.ScriptDebug != nil {
		if err := wpConfigSet(ctx, paths, *manifest, sp, "SCRIPT_DEBUG", strconv.FormatBool(*upd.ScriptDebug), true); err != nil {
			return SiteConfigState{}, false, err
		}
	}

	if phpChanged {
		manifest.UpdatedAt = time.Now().UTC().Format(time.RFC3339)
		if _, err := supervisor.GeneratePHPIni(paths, *manifest, sp); err != nil {
			return SiteConfigState{}, false, err
		}
		if err := config.SaveSiteManifest(sp.ManifestFile, *manifest); err != nil {
			return SiteConfigState{}, false, err
		}
	}

	st := ReadSiteConfigState(ctx, paths, *manifest, sp)
	return st, phpChanged, nil
}

// ReadSiteConfigState inspects current WP_DEBUG/SCRIPT_DEBUG/WP_ENVIRONMENT_TYPE constants and PHP settings.
func ReadSiteConfigState(ctx context.Context, paths config.Paths, manifest config.SiteManifest, sp config.SitePaths) SiteConfigState {
	postMax := manifest.PostMaxSize
	if postMax == "" {
		postMax = manifest.UploadMaxFilesize
		if postMax == "" {
			postMax = "128M"
		}
	}
	maxInputVars := manifest.MaxInputVars
	if maxInputVars <= 0 {
		maxInputVars = 3000
	}
	st := SiteConfigState{
		Slug:              manifest.Slug,
		MemoryLimit:       manifest.MemoryLimit,
		MaxExecutionTime:  manifest.MaxExecutionTime,
		UploadMaxFilesize: manifest.UploadMaxFilesize,
		PostMaxSize:       postMax,
		MaxInputVars:      maxInputVars,
		PHPIniPath:        sp.PHPIniFile,
		XdebugEnabled:     manifest.XdebugEnabled,
		ImagickEnabled:    manifest.ImagickEnabled,
	}
	// Fast path: parse define(...) constants directly from wp-config.php in < 2ms (avoids 5 sequential PHP spawns on HDD).
	if raw, err := os.ReadFile(filepath.Join(sp.PublicDir, "wp-config.php")); err == nil {
		text := string(raw)
		st.WPDebug = parseWPConfigConstant(text, "WP_DEBUG")
		st.WPDebugLog = parseWPConfigConstant(text, "WP_DEBUG_LOG")
		st.WPDebugDisplay = parseWPConfigConstant(text, "WP_DEBUG_DISPLAY")
		st.ScriptDebug = parseWPConfigConstant(text, "SCRIPT_DEBUG")
		st.WPEnvironmentType = parseWPConfigConstant(text, "WP_ENVIRONMENT_TYPE")
		return st
	}
	getConst := func(name string) string {
		res, err := RunWPCLI(ctx, paths, manifest, sp, []string{"config", "get", name}, DefaultWPCLIOutputLimit)
		if err != nil || res.ExitCode != 0 {
			return ""
		}
		return strings.TrimSpace(res.Stdout)
	}
	st.WPDebug = getConst("WP_DEBUG")
	st.WPDebugLog = getConst("WP_DEBUG_LOG")
	st.WPDebugDisplay = getConst("WP_DEBUG_DISPLAY")
	st.ScriptDebug = getConst("SCRIPT_DEBUG")
	st.WPEnvironmentType = getConst("WP_ENVIRONMENT_TYPE")
	return st
}

func parseWPConfigConstant(src, name string) string {
	re := regexp.MustCompile(`(?m)^\s*define\s*\(\s*['"]` + regexp.QuoteMeta(name) + `['"]\s*,\s*(true|false|['"]([^'"]*)['"])\s*\)\s*;`)
	matches := re.FindAllStringSubmatch(src, -1)
	if len(matches) == 0 {
		return ""
	}
	last := matches[len(matches)-1]
	if last[2] != "" {
		return strings.TrimSpace(last[2])
	}
	return strings.ToLower(strings.TrimSpace(last[1]))
}

func wpConfigSet(ctx context.Context, paths config.Paths, manifest config.SiteManifest, sp config.SitePaths, name, value string, raw bool) error {
	args := []string{"config", "set", name, value}
	if raw {
		args = append(args, "--raw")
	}
	res, err := RunWPCLI(ctx, paths, manifest, sp, args, DefaultWPCLIOutputLimit)
	if err != nil {
		return err
	}
	if res.ExitCode != 0 {
		combined := strings.TrimSpace(res.Stdout + " " + res.Stderr)
		lower := strings.ToLower(combined)
		if strings.Contains(lower, "not writable") || strings.Contains(lower, "permission denied") || strings.Contains(lower, "access is denied") || strings.Contains(lower, "failed to open stream") {
			wpCfgPath := filepath.Join(sp.PublicDir, "wp-config.php")
			return ipc.NewError(
				ipc.CodeInvalidArgument,
				fmt.Sprintf("wp-config.php (%s) is read-only or not writable.", wpCfgPath),
				fmt.Sprintf("Remove the read-only attribute (e.g. `attrib -R \"%s\"`) or grant write permissions and retry.", wpCfgPath),
				false,
			)
		}
		return ipc.NewError(
			ipc.CodeInternalError,
			fmt.Sprintf("wp config set %s failed (exit %d): %s", name, res.ExitCode, combined),
			"Inspect wp-config.php syntax and retry.",
			false,
		)
	}
	return nil
}

// EnsureXdebugRuntime downloads and verifies the on-demand Windows NTS x64 php_xdebug.dll for phpBranch.
func EnsureXdebugRuntime(ctx context.Context, paths config.Paths, phpBranch string) (runtimes.InstallResult, error) {
	rtManifest, _, _, err := runtimes.ParseAndVerifyManifest(
		sleeklocal.EmbeddedRuntimesJSON,
		sleeklocal.EmbeddedRuntimesSig,
		runtimes.TrustedPublicKeys,
	)
	if err != nil {
		return runtimes.InstallResult{}, err
	}
	entry, ok := rtManifest.FindByID("xdebug-" + phpBranch)
	if !ok {
		return runtimes.InstallResult{}, ipc.NewError(
			ipc.CodeRuntimeMissing,
			fmt.Sprintf("No official Windows x64 NTS Xdebug DLL is published yet for PHP %s.", phpBranch),
			"Switch the site to PHP 8.4, 8.5, or 8.3 (`slpress php <slug> 8.4`) to use Xdebug.",
			false,
		)
	}
	rtMgr := runtimes.NewManager(paths, rtManifest, nil)
	return rtMgr.EnsureInstalled(ctx, entry)
}

// SetXdebug toggles per-site Xdebug (OFF by default), downloading the matching NTS DLL on demand when enabled.
func SetXdebug(ctx context.Context, paths config.Paths, manifest *config.SiteManifest, sp config.SitePaths, enabled bool) (dllPath string, downloadStatus string, err error) {
	if enabled {
		res, err := EnsureXdebugRuntime(ctx, paths, manifest.PHPVersion)
		if err != nil {
			return "", "", err
		}
		dllPath = res.PrimaryBinary
		downloadStatus = res.Status
		xdebugIni := fmt.Sprintf(`; SleekLocal per-site Xdebug configuration (PHP %s)
[xdebug]
zend_extension = "%s"
xdebug.mode = debug
xdebug.start_with_request = yes
xdebug.client_host = 127.0.0.1
xdebug.client_port = 9003
xdebug.log_level = 0
`, manifest.PHPVersion, filepath.ToSlash(dllPath))
		if err := os.WriteFile(sp.XdebugIniFile, []byte(xdebugIni), 0o600); err != nil {
			return "", "", err
		}
	} else {
		_ = os.Remove(sp.XdebugIniFile)
	}

	manifest.XdebugEnabled = enabled
	manifest.UpdatedAt = time.Now().UTC().Format(time.RFC3339)
	if _, err := supervisor.GeneratePHPIni(paths, *manifest, sp); err != nil {
		return "", "", err
	}
	if err := config.SaveSiteManifest(sp.ManifestFile, *manifest); err != nil {
		return "", "", err
	}
	return dllPath, downloadStatus, nil
}

// supportedImagickBranchesHint dynamically builds the supported PHP branch list from the runtime manifest.
func supportedImagickBranchesHint(rtManifest *runtimes.Manifest) string {
	var branches []string
	if rtManifest != nil {
		for _, r := range rtManifest.Entries {
			if strings.HasPrefix(r.ID, "imagick-") {
				b := strings.TrimPrefix(r.ID, "imagick-")
				if b != "" {
					branches = append(branches, b)
				}
			}
		}
	}
	sort.Slice(branches, func(i, j int) bool { return branches[i] > branches[j] })
	if len(branches) == 0 {
		return "Switch the site to a supported PHP branch (`slpress php <slug> 8.4`) to use ImageMagick (Imagick)."
	}
	if len(branches) == 1 {
		return fmt.Sprintf("Switch the site to PHP %s (`slpress php <slug> %s`) to use ImageMagick (Imagick).", branches[0], branches[0])
	}
	listStr := strings.Join(branches[:len(branches)-1], ", ") + ", or " + branches[len(branches)-1]
	return fmt.Sprintf("Switch the site to PHP %s (`slpress php <slug> %s`) to use ImageMagick (Imagick).", listStr, branches[0])
}

const imagickDLLHashesFile = ".dll-hashes.json"

func checkImagickDLLIntegrity(installDir string) bool {
	coreDLL := filepath.Join(installDir, "CORE_RL_MagickCore_.dll")
	if !isValidPEDLL(coreDLL) {
		return false
	}
	if !isValidPEDLL(filepath.Join(installDir, "php_imagick.dll")) {
		return false
	}
	// Check every .dll currently in installDir has a valid MZ PE header (catches overwritten junk DLLs like CORE_RL_bzlib_.dll).
	entries, err := os.ReadDir(installDir)
	if err != nil {
		return false
	}
	dllCount := 0
	for _, ent := range entries {
		if ent.IsDir() || !strings.HasSuffix(strings.ToLower(ent.Name()), ".dll") {
			continue
		}
		dllCount++
		if !isValidPEDLL(filepath.Join(installDir, ent.Name())) {
			return false
		}
	}
	if dllCount < 2 {
		return false
	}
	// If per-file SHA-256 hash manifest exists, verify every expected DLL exists and matches (catches deleted sibling DLLs like CORE_RL_brotli_.dll).
	hashPath := filepath.Join(installDir, imagickDLLHashesFile)
	if raw, err := os.ReadFile(hashPath); err == nil {
		var hashes map[string]string
		if json.Unmarshal(raw, &hashes) == nil && len(hashes) > 0 {
			for name, wantHex := range hashes {
				gotHex, hErr := sha256FileHex(filepath.Join(installDir, name))
				if hErr != nil || !strings.EqualFold(gotHex, wantHex) {
					return false
				}
			}
		}
	}
	return true
}

func writeImagickDLLHashes(installDir string) {
	entries, err := os.ReadDir(installDir)
	if err != nil {
		return
	}
	hashes := make(map[string]string)
	for _, ent := range entries {
		if ent.IsDir() || !strings.HasSuffix(strings.ToLower(ent.Name()), ".dll") {
			continue
		}
		if h, err := sha256FileHex(filepath.Join(installDir, ent.Name())); err == nil {
			hashes[ent.Name()] = h
		}
	}
	if len(hashes) == 0 {
		return
	}
	if raw, err := json.MarshalIndent(hashes, "", "  "); err == nil {
		_ = os.WriteFile(filepath.Join(installDir, imagickDLLHashesFile), raw, 0o600)
	}
}

func isValidPEDLL(path string) bool {
	f, err := os.Open(path)
	if err != nil {
		return false
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil || fi.IsDir() || fi.Size() < 1024 {
		return false
	}
	var hdr [2]byte
	if _, err := f.Read(hdr[:]); err != nil {
		return false
	}
	return hdr[0] == 'M' && hdr[1] == 'Z'
}

func sha256FileHex(path string) (string, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:]), nil
}

// VerifyImagickLoaded invokes php.exe with the site's generated php.ini and Imagick PATH
// to confirm extension_loaded('imagick') actually succeeds.
func VerifyImagickLoaded(ctx context.Context, paths config.Paths, manifest config.SiteManifest, sp config.SitePaths) (bool, string) {
	phpDir := filepath.Join(paths.PHPDir, manifest.PHPVersion)
	phpExe := filepath.Join(phpDir, "php.exe")
	imagickDir := filepath.Join(paths.ImagickDir, manifest.PHPVersion)
	if _, err := os.Stat(phpExe); err != nil {
		return false, "php.exe not found"
	}
	pCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	cmd := exec.CommandContext(pCtx, phpExe, "-c", sp.PHPIniFile, "-r", "echo extension_loaded('imagick') ? 'IMAGICK_OK' : 'IMAGICK_MISSING';")
	cmd.Dir = phpDir
	overrides := map[string]string{
		"PHPRC":                    filepath.Dir(sp.PHPIniFile),
		"MAGICK_CODER_MODULE_PATH": imagickDir,
		"MAGICK_CODER_FILTER_PATH": imagickDir,
		"TEMP":                     paths.TmpPHP,
		"TMP":                      paths.TmpPHP,
	}
	if cfgDir := filepath.Join(imagickDir, "config"); func() bool { fi, e := os.Stat(cfgDir); return e == nil && fi.IsDir() }() {
		overrides["MAGICK_CONFIGURE_PATH"] = cfgDir
	}
	curPath := os.Getenv("PATH")
	if curPath != "" {
		overrides["PATH"] = imagickDir + string(os.PathListSeparator) + phpDir + string(os.PathListSeparator) + curPath
	} else {
		overrides["PATH"] = imagickDir + string(os.PathListSeparator) + phpDir
	}
	cmd.Env = supervisor.MergeEnv(os.Environ(), overrides)
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	err := cmd.Run()
	if err == nil && strings.Contains(stdout.String(), "IMAGICK_OK") {
		return true, ""
	}
	detail := strings.TrimSpace(stderr.String())
	if detail == "" {
		detail = strings.TrimSpace(stdout.String())
	}
	if detail == "" && err != nil {
		detail = err.Error()
	}
	return false, detail
}

// EnsureImagickRuntime downloads and verifies the on-demand Windows NTS x64 php_imagick.dll
// and ImageMagick CORE_RL_*/IM_MOD_RL_* DLLs for phpBranch.
func EnsureImagickRuntime(ctx context.Context, paths config.Paths, phpBranch string) (runtimes.InstallResult, error) {
	return ensureImagickRuntimeForce(ctx, paths, phpBranch, false)
}

func ensureImagickRuntimeForce(ctx context.Context, paths config.Paths, phpBranch string, forceRepair bool) (runtimes.InstallResult, error) {
	rtManifest, _, _, _, err := runtimes.LoadEffectiveManifest(
		paths,
		sleeklocal.EmbeddedRuntimesJSON,
		sleeklocal.EmbeddedRuntimesSig,
		runtimes.TrustedPublicKeys,
	)
	if err != nil {
		return runtimes.InstallResult{}, err
	}
	entry, ok := rtManifest.FindByID("imagick-" + phpBranch)
	if !ok {
		return runtimes.InstallResult{}, ipc.NewError(
			ipc.CodeRuntimeMissing,
			fmt.Sprintf("No official Windows x64 NTS Imagick build is available yet for PHP %s.", phpBranch),
			supportedImagickBranchesHint(rtManifest),
			false,
		)
	}
	rtMgr := runtimes.NewManager(paths, rtManifest, nil)
	installDir, _, markerPath := rtMgr.InstallTarget(entry)
	// Self-heal if forced OR if any ImageMagick DLL is missing, corrupted, or fails SHA-256 verification.
	repaired := false
	if forceRepair || !checkImagickDLLIntegrity(installDir) {
		if _, stErr := os.Stat(markerPath); stErr == nil {
			repaired = true
		}
		_ = os.RemoveAll(installDir)
		_ = os.Remove(markerPath)
	}
	res, err := rtMgr.EnsureInstalled(ctx, entry)
	if err != nil {
		return res, err
	}
	// Persist per-DLL SHA-256 hashes immediately after clean install/repair so future deletions/corruptions are detected.
	if _, hErr := os.Stat(filepath.Join(installDir, imagickDLLHashesFile)); hErr != nil || repaired || res.Status == "downloaded" {
		writeImagickDLLHashes(installDir)
	}
	if repaired {
		res.Status = "repaired"
	}
	return res, nil
}

// SetImagick toggles per-site ImageMagick (Imagick) support (OFF by default), downloading the matching
// PECL Windows NTS x64 build on demand when enabled and verifying extension_loaded('imagick').
func SetImagick(ctx context.Context, paths config.Paths, manifest *config.SiteManifest, sp config.SitePaths, enabled bool) (dllPath string, downloadStatus string, err error) {
	prevEnabled := manifest.ImagickEnabled
	if enabled {
		res, iErr := EnsureImagickRuntime(ctx, paths, manifest.PHPVersion)
		if iErr != nil {
			return "", "", iErr
		}
		dllPath = res.PrimaryBinary
		downloadStatus = res.Status
	}

	manifest.ImagickEnabled = enabled
	manifest.UpdatedAt = time.Now().UTC().Format(time.RFC3339)
	if _, err := supervisor.GeneratePHPIni(paths, *manifest, sp); err != nil {
		manifest.ImagickEnabled = prevEnabled
		return "", "", err
	}

	if enabled {
		if loaded, detail := VerifyImagickLoaded(ctx, paths, *manifest, sp); !loaded {
			// Self-heal once by forcing a clean re-download/re-extract of imagick-<branch>.
			if repRes, repErr := ensureImagickRuntimeForce(ctx, paths, manifest.PHPVersion, true); repErr == nil {
				dllPath = repRes.PrimaryBinary
				downloadStatus = "repaired"
				_, _ = supervisor.GeneratePHPIni(paths, *manifest, sp)
				loaded, detail = VerifyImagickLoaded(ctx, paths, *manifest, sp)
			}
			if !loaded {
				manifest.ImagickEnabled = prevEnabled
				_, _ = supervisor.GeneratePHPIni(paths, *manifest, sp)
				return "", "", ipc.NewError(
					ipc.CodeRuntimeMissing,
					fmt.Sprintf("ImageMagick (Imagick) DLLs for PHP %s failed to load in PHP (%s).", manifest.PHPVersion, detail),
					fmt.Sprintf("Repair Imagick by running `slpress runtimes remove imagick-%s` and then `slpress imagick %s on`, or inspect php-error.log.", manifest.PHPVersion, manifest.Slug),
					true,
				)
			}
		}
	}

	if err := config.SaveSiteManifest(sp.ManifestFile, *manifest); err != nil {
		return "", "", err
	}
	return dllPath, downloadStatus, nil
}

// FlushCachesResult reports what caches were flushed for a site.
type FlushCachesResult struct {
	ObjectCacheFlushed bool     `json:"object_cache_flushed"`
	RewriteFlushed     bool     `json:"rewrite_flushed"`
	BuilderCaches      []string `json:"builder_caches,omitempty"`
	DurationMs         int64    `json:"duration_ms"`
}

// FlushSiteCaches runs `wp cache flush`, `wp rewrite flush`, and clears common WordPress page-builder CSS caches.
func FlushSiteCaches(ctx context.Context, paths config.Paths, manifest config.SiteManifest, sp config.SitePaths) (FlushCachesResult, error) {
	startT := time.Now()
	var res FlushCachesResult

	if cfRes, err := RunWPCLI(ctx, paths, manifest, sp, []string{"cache", "flush"}, DefaultWPCLIOutputLimit); err == nil && cfRes.ExitCode == 0 {
		res.ObjectCacheFlushed = true
	}
	if rwRes, err := RunWPCLI(ctx, paths, manifest, sp, []string{"rewrite", "flush"}, DefaultWPCLIOutputLimit); err == nil && rwRes.ExitCode == 0 {
		res.RewriteFlushed = true
	}

	// Clear common page-builder static CSS caches safely (never following NTFS junctions).
	builderDirs := []struct {
		name string
		dir  string
	}{
		{"divi", filepath.Join(sp.PublicDir, "wp-content", "et-cache")},
		{"elementor-css", filepath.Join(sp.PublicDir, "wp-content", "uploads", "elementor", "css")},
		{"beaver-builder", filepath.Join(sp.PublicDir, "wp-content", "uploads", "bb-plugin", "cache")},
		{"wp-cache", filepath.Join(sp.PublicDir, "wp-content", "cache")},
	}
	for _, b := range builderDirs {
		if fi, err := os.Stat(b.dir); err == nil && fi.IsDir() {
			if err := clearDirContentsSafe(b.dir); err == nil {
				res.BuilderCaches = append(res.BuilderCaches, b.name)
			}
		}
	}
	elementorPlugin := filepath.Join(sp.PublicDir, "wp-content", "plugins", "elementor")
	if fi, err := os.Stat(elementorPlugin); err == nil && fi.IsDir() {
		if elRes, err := RunWPCLI(ctx, paths, manifest, sp, []string{"elementor", "flush-css"}, DefaultWPCLIOutputLimit); err == nil && elRes.ExitCode == 0 {
			res.BuilderCaches = append(res.BuilderCaches, "elementor-cli")
		}
	}

	res.DurationMs = time.Since(startT).Milliseconds()
	return res, nil
}

// GenerateVSCodeLaunchJSON writes <site>\.vscode\launch.json (and returns the JSON string + path)
// with exact pathMappings for both public/ and any mounted plugin/theme directories.
func GenerateVSCodeLaunchJSON(manifest config.SiteManifest, sp config.SitePaths) (filePath string, content string, err error) {
	mappings := map[string]string{
		filepath.ToSlash(sp.PublicDir): "${workspaceFolder}",
	}
	for _, mnt := range manifest.Mounts {
		mappings[filepath.ToSlash(mnt.TargetPath)] = filepath.ToSlash(mnt.SourceDir)
	}

	cfg := map[string]any{
		"version": "0.2.0",
		"configurations": []any{
			map[string]any{
				"name":         fmt.Sprintf("Listen for Xdebug (%s)", manifest.Slug),
				"type":         "php",
				"request":      "launch",
				"port":         9003,
				"hostname":     "127.0.0.1",
				"pathMappings": mappings,
			},
		},
	}

	raw, err := json.MarshalIndent(cfg, "", "  ")
	if err != nil {
		return "", "", err
	}
	vscodeDir := filepath.Join(sp.PublicDir, ".vscode")
	if err := os.MkdirAll(vscodeDir, 0o755); err != nil {
		return "", "", err
	}
	filePath = filepath.Join(vscodeDir, "launch.json")
	if err := os.WriteFile(filePath, append(raw, '\n'), 0o644); err != nil {
		return "", "", err
	}
	return filePath, string(raw), nil
}
