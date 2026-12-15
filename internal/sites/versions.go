//go:build windows

package sites

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	sleeklocal "github.com/SleekEngine/sleeklocal-press"
	"github.com/SleekEngine/sleeklocal-press/internal/config"
	"github.com/SleekEngine/sleeklocal-press/internal/ipc"
	"github.com/SleekEngine/sleeklocal-press/internal/runtimes"
	"github.com/SleekEngine/sleeklocal-press/internal/supervisor"
)

const wpVersionCacheTTL = 24 * time.Hour

// WPVersionCache stores the 24h-cached result of api.wordpress.org/core/version-check/1.7/.
type WPVersionCache struct {
	LatestVersion string `json:"latest_version"`
	DownloadURL   string `json:"download_url,omitempty"`
	CheckedAt     string `json:"checked_at"`
	Offline       bool   `json:"offline,omitempty"`
}

// GetLatestWPVersion checks the 24h cache first, otherwise queries api.wordpress.org/core/version-check/1.7/
// with a short timeout and graceful offline fallback (never errors out list/status when offline).
func GetLatestWPVersion(ctx context.Context, paths config.Paths, forceRefresh bool) WPVersionCache {
	var cached WPVersionCache
	if raw, err := os.ReadFile(paths.WPVersionCacheFile); err == nil {
		_ = json.Unmarshal(raw, &cached)
	}

	if !forceRefresh && cached.LatestVersion != "" && cached.CheckedAt != "" {
		if t, err := time.Parse(time.RFC3339, cached.CheckedAt); err == nil && time.Since(t) < wpVersionCacheTTL {
			return cached
		}
	}

	reqCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()

	req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, "https://api.wordpress.org/core/version-check/1.7/", nil)
	if err != nil {
		cached.Offline = true
		return cached
	}
	req.Header.Set("User-Agent", "SleekLocal-Press/0.1 (+https://github.com/SleekEngine/sleeklocal-press)")

	client := &http.Client{Timeout: 5 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		cached.Offline = true
		return cached
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		cached.Offline = true
		return cached
	}

	var apiResp struct {
		Offers []struct {
			Response string `json:"response"`
			Current  string `json:"current"`
			Version  string `json:"version"`
			Download string `json:"download"`
		} `json:"offers"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&apiResp); err != nil || len(apiResp.Offers) == 0 {
		cached.Offline = true
		return cached
	}

	latest := strings.TrimSpace(apiResp.Offers[0].Version)
	if latest == "" {
		latest = strings.TrimSpace(apiResp.Offers[0].Current)
	}
	if latest == "" {
		cached.Offline = true
		return cached
	}

	fresh := WPVersionCache{
		LatestVersion: latest,
		DownloadURL:   apiResp.Offers[0].Download,
		CheckedAt:     time.Now().UTC().Format(time.RFC3339),
		Offline:       false,
	}
	if raw, err := json.MarshalIndent(fresh, "", "  "); err == nil {
		_ = os.MkdirAll(filepath.Dir(paths.WPVersionCacheFile), 0o700)
		_ = os.WriteFile(paths.WPVersionCacheFile, raw, 0o600)
	}
	return fresh
}

// IsVersionOutdated returns true when current < latest using dot-separated numeric version comparison.
func IsVersionOutdated(current, latest string) bool {
	c := strings.TrimSpace(current)
	l := strings.TrimSpace(latest)
	if c == "" || l == "" || c == l {
		return false
	}
	return compareDottedVersions(c, l) < 0
}

func compareDottedVersions(a, b string) int {
	pa := strings.Split(strings.Split(a, "-")[0], ".")
	pb := strings.Split(strings.Split(b, "-")[0], ".")
	maxLen := len(pa)
	if len(pb) > maxLen {
		maxLen = len(pb)
	}
	for i := 0; i < maxLen; i++ {
		var va, vb int
		if i < len(pa) {
			va, _ = strconv.Atoi(pa[i])
		}
		if i < len(pb) {
			vb, _ = strconv.Atoi(pb[i])
		}
		if va < vb {
			return -1
		}
		if va > vb {
			return 1
		}
	}
	return 0
}

// EnsurePHPRuntime installs targetBranch PHP runtime on demand from minisign-verified runtimes.json.
func EnsurePHPRuntime(ctx context.Context, paths config.Paths, targetBranch string) (runtimes.InstallResult, error) {
	targetBranch = strings.TrimSpace(targetBranch)
	rtManifest, _, _, err := runtimes.ParseAndVerifyManifest(
		sleeklocal.EmbeddedRuntimesJSON,
		sleeklocal.EmbeddedRuntimesSig,
		runtimes.TrustedPublicKeys,
	)
	if err != nil {
		return runtimes.InstallResult{}, err
	}
	entry, ok := rtManifest.FindByID("php-" + targetBranch)
	if !ok {
		return runtimes.InstallResult{}, ipc.NewError(
			ipc.CodeInvalidArgument,
			fmt.Sprintf("Unsupported PHP version %q.", targetBranch),
			"Run `slpress runtimes list` to view supported PHP branches (e.g. 8.4, 8.5, 8.3, 8.2, 8.1).",
			false,
		)
	}
	rtMgr := runtimes.NewManager(paths, rtManifest, nil)
	return rtMgr.EnsureInstalled(ctx, entry)
}

// SwitchPHPManifest updates a site's PHP version, downloads on demand if missing, handles Xdebug compatibility,
// and regenerates php.ini. Caller restarts the PHP-CGI pool if the site is running.
func SwitchPHPManifest(ctx context.Context, paths config.Paths, manifest *config.SiteManifest, sp config.SitePaths, targetBranch string) (installedStatus string, xdebugNote string, err error) {
	res, err := EnsurePHPRuntime(ctx, paths, targetBranch)
	if err != nil {
		return "", "", err
	}

	manifest.PHPVersion = targetBranch
	manifest.UpdatedAt = time.Now().UTC().Format(time.RFC3339)

	// If Xdebug was enabled, ensure matching Xdebug DLL exists for the new PHP branch or disable cleanly with a note.
	var notes []string
	if manifest.XdebugEnabled {
		if _, xdErr := EnsureXdebugRuntime(ctx, paths, targetBranch); xdErr != nil {
			manifest.XdebugEnabled = false
			_ = os.Remove(sp.XdebugIniFile)
			notes = append(notes, fmt.Sprintf("Disabled Xdebug because no Windows NTS DLL is available for PHP %s (%s).", targetBranch, ipc.AsAPIError(xdErr).Message))
		}
	}
	// If Imagick was enabled, ensure matching Imagick build exists for the new PHP branch or disable cleanly with a note.
	if manifest.ImagickEnabled {
		if _, imErr := EnsureImagickRuntime(ctx, paths, targetBranch); imErr != nil {
			manifest.ImagickEnabled = false
			notes = append(notes, fmt.Sprintf("Disabled Imagick because no Windows NTS build is available for PHP %s (%s).", targetBranch, ipc.AsAPIError(imErr).Message))
		}
	}
	xdebugNote = strings.Join(notes, " ")

	if _, err := supervisor.GeneratePHPIni(paths, *manifest, sp); err != nil {
		return "", "", err
	}
	if err := config.SaveSiteManifest(sp.ManifestFile, *manifest); err != nil {
		return "", "", err
	}
	return res.Status, xdebugNote, nil
}

// UpdateWPCore switches or updates WordPress core via WP-CLI (`wp core update [--version=<ver> --force]`).
func UpdateWPCore(ctx context.Context, paths config.Paths, manifest *config.SiteManifest, sp config.SitePaths, targetVersion string) (oldVersion, newVersion, output string, err error) {
	oldVersion = manifest.WPVersion
	if vRes, err := RunWPCLI(ctx, paths, *manifest, sp, []string{"core", "version"}, DefaultWPCLIOutputLimit); err == nil && vRes.ExitCode == 0 {
		if v := strings.TrimSpace(vRes.Stdout); v != "" {
			oldVersion = v
		}
	}

	args := []string{"core", "update"}
	targetVersion = strings.TrimSpace(targetVersion)
	if targetVersion != "" && !strings.EqualFold(targetVersion, "latest") {
		args = append(args, "--version="+targetVersion, "--force")
	}

	wpRes, err := RunWPCLI(ctx, paths, *manifest, sp, args, DefaultWPCLIOutputLimit)
	if err != nil {
		return oldVersion, oldVersion, "", err
	}
	out := strings.TrimSpace(wpRes.Stdout + "\n" + wpRes.Stderr)
	if wpRes.ExitCode != 0 {
		if strings.Contains(strings.ToLower(out), "could not resolve") || strings.Contains(strings.ToLower(out), "failed to connect") || strings.Contains(strings.ToLower(out), "timed out") {
			return oldVersion, oldVersion, out, ipc.NewError(
				ipc.CodeOffline,
				fmt.Sprintf("Could not download WordPress core %q (network unreachable): %s", targetVersion, out),
				"Check internet connectivity and retry.",
				true,
			)
		}
		return oldVersion, oldVersion, out, ipc.NewError(
			ipc.CodeInternalError,
			fmt.Sprintf("WordPress core update failed (exit %d): %s", wpRes.ExitCode, out),
			"Restore from the automatic pre-update snapshot if needed (`slpress snapshot list`).",
			false,
		)
	}

	// Update DB schema if needed after version change.
	_, _ = RunWPCLI(ctx, paths, *manifest, sp, []string{"core", "update-db"}, DefaultWPCLIOutputLimit)

	newVersion = targetVersion
	if vRes, err := RunWPCLI(ctx, paths, *manifest, sp, []string{"core", "version"}, DefaultWPCLIOutputLimit); err == nil && vRes.ExitCode == 0 {
		if v := strings.TrimSpace(vRes.Stdout); v != "" {
			newVersion = v
		}
	}
	if newVersion == "" {
		newVersion = oldVersion
	}

	manifest.WPVersion = newVersion
	manifest.UpdatedAt = time.Now().UTC().Format(time.RFC3339)
	_ = config.SaveSiteManifest(sp.ManifestFile, *manifest)

	return oldVersion, newVersion, out, nil
}
