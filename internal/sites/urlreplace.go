//go:build windows

package sites

import (
	"context"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strings"

	"github.com/SleekEngine/sleeklocal-press/internal/config"
	"github.com/SleekEngine/sleeklocal-press/internal/ipc"
)

// URLReplacePassResult records one pass of the 3-pass ReplaceSiteURL operation.
type URLReplacePassResult struct {
	Pass       string `json:"pass"`
	From       string `json:"from"`
	To         string `json:"to"`
	ExitCode   int    `json:"exit_code"`
	Output     string `json:"output,omitempty"`
	DurationMs int64  `json:"duration_ms"`
}

// URLReplaceResult summarizes all 3 passes + builder cache flushes performed by ReplaceSiteURL.
type URLReplaceResult struct {
	OldURL            string                 `json:"old_url"`
	NewURL            string                 `json:"new_url"`
	Passes            []URLReplacePassResult `json:"passes"`
	DiviCacheCleared  bool                   `json:"divi_cache_cleared"`
	ElementorFlushed  bool                   `json:"elementor_flushed"`
	WPCacheFlushed    bool                   `json:"wp_cache_flushed"`
}

// EscapeJSONURL produces the JSON-escaped URL form used by Divi, Elementor, and Gutenberg block JSON (`http:\/\/...`).
func EscapeJSONURL(raw string) string {
	return strings.ReplaceAll(strings.TrimRight(raw, "/"), "/", `\/`)
}

// EscapeURLEncoded produces the URL-encoded URL form (`http%3A%2F%2F...`).
func EscapeURLEncoded(raw string) string {
	return url.QueryEscape(strings.TrimRight(raw, "/"))
}

// ReplaceSiteURL runs the mandatory 3-pass page-builder-safe URL replacement:
//  1. Plain URL: http://old -> https://new
//  2. JSON-escaped URL (Divi/Elementor/Gutenberg): http:\/\/old -> https:\/\/new
//  3. URL-encoded URL: http%3A%2F%2Fold -> https%3A%2F%2Fnew
//  4. Builder CSS cache flushes: remove Divi static CSS cache (`wp-content/et-cache`) and run `wp elementor flush-css` if present.
func ReplaceSiteURL(
	ctx context.Context,
	paths config.Paths,
	manifest config.SiteManifest,
	sp config.SitePaths,
	oldURL, newURL string,
) (URLReplaceResult, error) {
	oldClean := strings.TrimRight(strings.TrimSpace(oldURL), "/")
	newClean := strings.TrimRight(strings.TrimSpace(newURL), "/")
	if oldClean == "" || newClean == "" {
		return URLReplaceResult{}, ipc.NewError(
			ipc.CodeInvalidArgument,
			"Both old URL and new URL are required for ReplaceSiteURL.",
			"Verify site URLs before switching port or domain.",
			false,
		)
	}

	res := URLReplaceResult{
		OldURL: oldClean,
		NewURL: newClean,
	}
	if strings.EqualFold(oldClean, newClean) {
		return res, nil
	}

	passes := []struct {
		name string
		from string
		to   string
	}{
		{name: "plain", from: oldClean, to: newClean},
		{name: "json_escaped", from: EscapeJSONURL(oldClean), to: EscapeJSONURL(newClean)},
		{name: "url_encoded", from: EscapeURLEncoded(oldClean), to: EscapeURLEncoded(newClean)},
	}

	for _, p := range passes {
		args := []string{
			"search-replace",
			p.from,
			p.to,
			"--all-tables",
			"--precise",
			"--skip-columns=guid",
			"--report-changed-only",
		}
		wpRes, err := RunWPCLI(ctx, paths, manifest, sp, args, DefaultWPCLIOutputLimit)
		if err != nil {
			return res, fmt.Errorf("ReplaceSiteURL pass %s failed: %w", p.name, err)
		}
		out := strings.TrimSpace(wpRes.Stdout)
		if out == "" {
			out = strings.TrimSpace(wpRes.Stderr)
		}
		res.Passes = append(res.Passes, URLReplacePassResult{
			Pass:       p.name,
			From:       p.from,
			To:         p.to,
			ExitCode:   wpRes.ExitCode,
			Output:     out,
			DurationMs: wpRes.DurationMs,
		})
		if wpRes.ExitCode != 0 {
			return res, ipc.NewError(
				ipc.CodeInternalError,
				fmt.Sprintf("WP-CLI search-replace pass %q failed (exit %d): %s", p.name, wpRes.ExitCode, out),
				"Restore from the automatic pre-edit snapshot if needed (`slpress snapshot list`).",
				false,
			)
		}
	}

	// Ensure home and siteurl options are explicitly exact even if previously customized.
	_, _ = RunWPCLI(ctx, paths, manifest, sp, []string{"option", "update", "home", newClean}, DefaultWPCLIOutputLimit)
	_, _ = RunWPCLI(ctx, paths, manifest, sp, []string{"option", "update", "siteurl", newClean}, DefaultWPCLIOutputLimit)

	// Pass 4: Flush page-builder static CSS caches.
	// 4a. Divi static CSS cache (`wp-content/et-cache`).
	etCacheDir := filepath.Join(sp.PublicDir, "wp-content", "et-cache")
	if fi, err := os.Stat(etCacheDir); err == nil && fi.IsDir() {
		if err := clearDirContentsSafe(etCacheDir); err == nil {
			res.DiviCacheCleared = true
		}
	}

	// 4b. Elementor CSS flush if Elementor plugin directory exists.
	elementorDir := filepath.Join(sp.PublicDir, "wp-content", "plugins", "elementor")
	if fi, err := os.Stat(elementorDir); err == nil && fi.IsDir() {
		if elRes, err := RunWPCLI(ctx, paths, manifest, sp, []string{"elementor", "flush-css"}, DefaultWPCLIOutputLimit); err == nil && elRes.ExitCode == 0 {
			res.ElementorFlushed = true
		}
	}

	// 4c. WordPress object/rewrite cache flush (best-effort).
	if cfRes, err := RunWPCLI(ctx, paths, manifest, sp, []string{"cache", "flush"}, DefaultWPCLIOutputLimit); err == nil && cfRes.ExitCode == 0 {
		res.WPCacheFlushed = true
	}

	return res, nil
}

func clearDirContentsSafe(dir string) error {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return err
	}
	for _, ent := range entries {
		p := filepath.Join(dir, ent.Name())
		if err := SafeRemoveSiteDir(p); err != nil {
			return err
		}
	}
	return nil
}
