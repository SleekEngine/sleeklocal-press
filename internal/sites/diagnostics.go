//go:build windows

package sites

import (
	"archive/zip"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/SleekEngine/sleeklocal-press/internal/config"
	"github.com/SleekEngine/sleeklocal-press/internal/supervisor"
)

// DiagnosticsBundleResult summarizes a redacted diagnostic logs .zip export.
type DiagnosticsBundleResult struct {
	ZipPath       string `json:"zip_path"`
	SizeBytes     int64  `json:"size_bytes"`
	FilesIncluded int    `json:"files_included"`
	RedactedFiles int    `json:"redacted_files"`
}

// ExportDiagnosticsBundle collects doctor JSON, daemon/Caddy/audit logs, and per-site PHP/WP error logs
// into a single .zip with all secrets, passwords, salts, and API tokens redacted.
func ExportDiagnosticsBundle(paths config.Paths, doctorReport any, outPath string) (DiagnosticsBundleResult, error) {
	outPath = strings.TrimSpace(outPath)
	if outPath == "" {
		ts := time.Now().UTC().Format("20060102-150405")
		outPath = filepath.Join(paths.LogsDir, fmt.Sprintf("slpress-diagnostics-%s.zip", ts))
	}
	absOut, err := filepath.Abs(outPath)
	if err != nil {
		return DiagnosticsBundleResult{}, fmt.Errorf("resolve diagnostics zip path: %w", err)
	}
	if err := os.MkdirAll(filepath.Dir(absOut), 0o700); err != nil {
		return DiagnosticsBundleResult{}, fmt.Errorf("create diagnostics output directory: %w", err)
	}

	// Collect known local secret values (MariaDB root password + per-site DB passwords + WP salts)
	// so even bare unlabelled password echoes in logs are 100% stripped.
	knownSecrets := collectKnownSecretsForRedaction(paths)

	tmpZip := absOut + ".tmp"
	f, err := os.OpenFile(tmpZip, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		return DiagnosticsBundleResult{}, fmt.Errorf("create diagnostics zip %s: %w", absOut, err)
	}
	zw := zip.NewWriter(f)

	filesIncluded := 0
	redactedFiles := 0

	addRedactedText := func(entryName, raw string) error {
		cleaned, changed := redactDiagnosticText(raw, knownSecrets)
		if changed {
			redactedFiles++
		}
		w, wErr := zw.Create(entryName)
		if wErr != nil {
			return wErr
		}
		if _, wErr := w.Write([]byte(cleaned)); wErr != nil {
			return wErr
		}
		filesIncluded++
		return nil
	}

	addRedactedFileTail := func(entryName, filePath string, maxBytes int) error {
		raw, rErr := readTailBytes(filePath, maxBytes)
		if rErr != nil {
			if os.IsNotExist(rErr) {
				return nil
			}
			return nil // best-effort on locked files
		}
		return addRedactedText(entryName, string(raw))
	}

	// 1. doctor.json
	if doctorReport != nil {
		if raw, mErr := json.MarshalIndent(doctorReport, "", "  "); mErr == nil {
			_ = addRedactedText("doctor.json", string(raw)+"\n")
		}
	}

	// 2. Global logs & config
	_ = addRedactedFileTail("config.toml", paths.ConfigFile, 64*1024)
	_ = addRedactedFileTail("logs/slpressd.log", filepath.Join(paths.LogsDir, "slpressd.log"), 512*1024)
	_ = addRedactedFileTail("logs/caddy-error.log", filepath.Join(paths.LogsDir, "caddy-error.log"), 256*1024)
	_ = addRedactedFileTail("logs/audit.log", paths.AuditLogFile, 256*1024)

	// 3. Per-site manifests, php.ini, php-error.log, and wp-content/debug.log
	if entries, err := os.ReadDir(paths.SitesDir); err == nil {
		slugs := make([]string, 0, len(entries))
		for _, ent := range entries {
			if ent.IsDir() && config.ValidateSlug(ent.Name()) == nil {
				slugs = append(slugs, ent.Name())
			}
		}
		sort.Strings(slugs)
		for _, slug := range slugs {
			sp := paths.SitePathsFor(slug)
			_ = addRedactedFileTail("sites/"+slug+"/sleek.site.toml", sp.ManifestFile, 64*1024)
			_ = addRedactedFileTail("sites/"+slug+"/php.ini", sp.PHPIniFile, 64*1024)
			_ = addRedactedFileTail("sites/"+slug+"/php-error.log", sp.PHPErrorLog, 256*1024)
			_ = addRedactedFileTail("sites/"+slug+"/debug.log", filepath.Join(sp.PublicDir, "wp-content", "debug.log"), 256*1024)
		}
	}

	if err := zw.Close(); err != nil {
		_ = f.Close()
		_ = os.Remove(tmpZip)
		return DiagnosticsBundleResult{}, fmt.Errorf("finalize diagnostics zip: %w", err)
	}
	if err := f.Close(); err != nil {
		_ = os.Remove(tmpZip)
		return DiagnosticsBundleResult{}, err
	}
	if err := os.Rename(tmpZip, absOut); err != nil {
		_ = os.Remove(tmpZip)
		return DiagnosticsBundleResult{}, fmt.Errorf("commit diagnostics zip: %w", err)
	}

	var sizeBytes int64
	if fi, err := os.Stat(absOut); err == nil {
		sizeBytes = fi.Size()
	}

	return DiagnosticsBundleResult{
		ZipPath:       absOut,
		SizeBytes:     sizeBytes,
		FilesIncluded: filesIncluded,
		RedactedFiles: redactedFiles,
	}, nil
}

// CollectSiteKnownSecrets collects exact known local secrets for one site
// (MariaDB root password, site DB RW/RO passwords, and wp-config.php DB_PASSWORD + WP salts).
func CollectSiteKnownSecrets(paths config.Paths, slug string) []string {
	seen := make(map[string]struct{})
	add := func(s string) {
		s = strings.TrimSpace(s)
		if len(s) < 6 {
			return
		}
		seen[s] = struct{}{}
	}
	if globalSec, err := supervisor.LoadOrCreateSecrets(paths.SecretsFile); err == nil {
		add(globalSec.MariaDBRootPassword)
	}
	if config.ValidateSlug(slug) == nil {
		collectSiteSecretsInto(paths.SitePathsFor(slug), add)
	}
	return sortSecretsLongestFirst(seen)
}

func collectSiteSecretsInto(sp config.SitePaths, add func(string)) {
	if sec, err := LoadSiteDBSecrets(sp.SecretsFile); err == nil {
		add(sec.DBPassword)
		add(sec.DBROPassword)
	}
	// Also extract DB_PASSWORD and WP salts from wp-config.php if present.
	if raw, err := os.ReadFile(filepath.Join(sp.PublicDir, "wp-config.php")); err == nil {
		text := string(raw)
		for _, k := range []string{
			"DB_PASSWORD", "AUTH_KEY", "SECURE_AUTH_KEY", "LOGGED_IN_KEY", "NONCE_KEY",
			"AUTH_SALT", "SECURE_AUTH_SALT", "LOGGED_IN_SALT", "NONCE_SALT",
		} {
			if v := parseWPConfigConstant(text, k); v != "" {
				add(v)
			}
		}
	}
}

func sortSecretsLongestFirst(seen map[string]struct{}) []string {
	out := make([]string, 0, len(seen))
	for s := range seen {
		out = append(out, s)
	}
	// Replace longest secrets first to avoid partial substring collisions.
	sort.Slice(out, func(i, j int) bool { return len(out[i]) > len(out[j]) })
	return out
}

func collectKnownSecretsForRedaction(paths config.Paths) []string {
	seen := make(map[string]struct{})
	add := func(s string) {
		s = strings.TrimSpace(s)
		if len(s) < 6 {
			return
		}
		seen[s] = struct{}{}
	}
	if globalSec, err := supervisor.LoadOrCreateSecrets(paths.SecretsFile); err == nil {
		add(globalSec.MariaDBRootPassword)
	}
	if entries, err := os.ReadDir(paths.SitesDir); err == nil {
		for _, ent := range entries {
			if !ent.IsDir() || config.ValidateSlug(ent.Name()) != nil {
				continue
			}
			collectSiteSecretsInto(paths.SitePathsFor(ent.Name()), add)
		}
	}
	return sortSecretsLongestFirst(seen)
}

func redactDiagnosticText(raw string, knownSecrets []string) (string, bool) {
	return RedactLogWithKnownSecrets(raw, knownSecrets)
}
