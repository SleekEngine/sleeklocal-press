//go:build windows

package daemon

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/SleekEngine/sleeklocal-press/internal/config"
	"github.com/SleekEngine/sleeklocal-press/internal/domains"
	"github.com/SleekEngine/sleeklocal-press/internal/ipc"
	"github.com/SleekEngine/sleeklocal-press/internal/sites"
)

// Uninstall exit codes returned by `slpress uninstall`.
const (
	// UninstallExitOK indicates uninstall completed cleanly (or CA was already absent / removed cleanly).
	UninstallExitOK = 0
	// UninstallExitError indicates uninstall failed with a general error.
	UninstallExitError = 1
	// UninstallExitProtectedSite indicates non-interactive full uninstall was blocked by a Protected site.
	UninstallExitProtectedSite = 2
	// UninstallExitCAStillTrusted indicates uninstall completed, but the local Root CA could not be removed
	// and a recovery copy + CLEANUP.txt were saved outside Caddy's directory.
	UninstallExitCAStillTrusted = 3
)

// UninstallOptions configures `slpress uninstall [--keep-sites]`.
// Path overrides allow safe unit and isolated-home verification without touching production data.
type UninstallOptions struct {
	HomeDir           string
	PointerFile       string
	HostsPath         string
	CARecoveryDir     string // Optional override for full-uninstall CA recovery directory (used in unit tests).
	KeepSites         bool
	NonInteractive    bool
	SkipDaemonStop    bool
	SkipScheduledTask bool
	SkipCA            bool
	AllowElevate      bool
}

// FindProtectedSites scans <homeDir>\sites\*\sleek.site.toml without opening state.db
// (preserving cmd/slpress's zero-SQLite invariant) and returns sorted protected site slugs.
func FindProtectedSites(homeDir string) ([]string, error) {
	sitesDir := config.NewPaths(homeDir).SitesDir
	entries, err := os.ReadDir(sitesDir)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, nil
		}
		return nil, err
	}
	var protected []string
	for _, ent := range entries {
		if !ent.IsDir() {
			continue
		}
		manifestPath := filepath.Join(sitesDir, ent.Name(), "sleek.site.toml")
		m, err := config.LoadSiteManifest(manifestPath)
		if err != nil {
			if errors.Is(err, os.ErrNotExist) {
				continue
			}
			// Fail closed if a site manifest exists but cannot be parsed during non-interactive uninstall.
			return nil, fmt.Errorf("read site manifest %s: %w", manifestPath, err)
		}
		if m.Protected {
			slug := strings.TrimSpace(m.Slug)
			if slug == "" {
				slug = ent.Name()
			}
			protected = append(protected, slug)
		}
	}
	sort.Strings(protected)
	return protected, nil
}

// UninstallResult summarizes every cleanup step performed by `slpress uninstall`.
type UninstallResult struct {
	HomeDir               string   `json:"home_dir"`
	KeepSites             bool     `json:"keep_sites"`
	DaemonStopped         bool     `json:"daemon_stopped"`
	TaskRemoved           bool     `json:"task_removed"`
	HostsCleaned          bool     `json:"hosts_cleaned"`
	CARemoved             bool     `json:"ca_removed"`
	CAStillTrusted        bool     `json:"ca_still_trusted,omitempty"`
	CAPreservedCertPath   string   `json:"ca_preserved_cert_path,omitempty"`
	CARecoveryCleanupPath string   `json:"ca_recovery_cleanup_path,omitempty"`
	PointerRemoved        bool     `json:"pointer_removed"`
	HomeRemoved           bool     `json:"home_removed"`
	PreservedSitesDir     string   `json:"preserved_sites_dir,omitempty"`
	PreservedPaths        []string `json:"preserved_paths,omitempty"`
	Warnings              []string `json:"warnings,omitempty"`
}

// uninstallLocalCAFn is injectable in unit tests so CA cleanup failures can be verified
// deterministically without touching the real Windows trust store.
var uninstallLocalCAFn = domains.UninstallLocalCA

// resolveCARecoveryDir selects the recovery directory strictly OUTSIDE Caddy's storage tree (H1):
//   - If opts.CARecoveryDir is set (tests), use it directly.
//   - If KeepSites is true, use `<SLPRESS_HOME>\ca-recovery`.
//   - On full uninstall, use `%LOCALAPPDATA%\SleekLocal\Press\ca-recovery`.
func resolveCARecoveryDir(opts UninstallOptions, paths config.Paths) string {
	if strings.TrimSpace(opts.CARecoveryDir) != "" {
		return filepath.Clean(opts.CARecoveryDir)
	}
	if opts.KeepSites {
		return filepath.Join(paths.Home, "ca-recovery")
	}
	if localAppData := strings.TrimSpace(os.Getenv("LOCALAPPDATA")); localAppData != "" {
		return filepath.Join(localAppData, "SleekLocal", "Press", "ca-recovery")
	}
	if strings.TrimSpace(opts.PointerFile) != "" {
		return filepath.Join(filepath.Dir(opts.PointerFile), "ca-recovery")
	}
	if ptr, err := config.DefaultPointerFilePath(); err == nil && ptr != "" {
		return filepath.Join(filepath.Dir(ptr), "ca-recovery")
	}
	return filepath.Join(os.TempDir(), "SleekLocal-Press", "ca-recovery")
}

// writeCARecoveryBundle copies the validated root.crt PEM and a CLEANUP.txt guide into recoveryDir
// outside Caddy's storage tree so reinstalling SleekLocal never encounters root.crt without root.key (H1).
func writeCARecoveryBundle(recoveryDir string, validated domains.ValidatedCACert) (certPath, cleanupPath string, err error) {
	if err := os.MkdirAll(recoveryDir, 0o700); err != nil {
		return "", "", fmt.Errorf("create CA recovery directory %s: %w", recoveryDir, err)
	}
	certPath = filepath.Join(recoveryDir, fmt.Sprintf("root-%s.crt", validated.Thumbprint))
	if err := os.WriteFile(certPath, validated.RawPEM, 0o600); err != nil {
		return "", "", fmt.Errorf("write CA recovery certificate %s: %w", certPath, err)
	}
	cleanupPath = filepath.Join(recoveryDir, "CLEANUP.txt")
	cleanupText := fmt.Sprintf(
		"SleekLocal Press Local Root CA Recovery Cleanup\r\n"+
			"=========================================\r\n"+
			"Thumbprint (SHA-1): %s\r\n"+
			"Certificate copy:   %s\r\n\r\n"+
			"SleekLocal could not remove this local Root CA from the Windows trust store during uninstall.\r\n"+
			"To remove it manually, open an Administrator terminal (Command Prompt or PowerShell) and run:\r\n\r\n"+
			"  certutil.exe -delstore Root %s\r\n\r\n"+
			"If this certificate was previously trusted in CurrentUser\\Root (if previously trusted per-user), also run:\r\n\r\n"+
			"  certutil.exe -user -delstore Root %s\r\n\r\n"+
			"After confirming removal, you may safely delete this ca-recovery folder.\r\n",
		validated.Thumbprint,
		certPath,
		validated.Thumbprint,
		validated.Thumbprint,
	)
	if err := os.WriteFile(cleanupPath, []byte(cleanupText), 0o600); err != nil {
		return certPath, "", fmt.Errorf("write CA cleanup instructions %s: %w", cleanupPath, err)
	}
	return certPath, cleanupPath, nil
}

// shouldPreserveHomeEntry returns true for top-level <SLPRESS_HOME> entries that must
// survive `slpress uninstall --keep-sites` so sites and MariaDB databases remain usable after reinstall.
func shouldPreserveHomeEntry(name string) bool {
	switch strings.ToLower(name) {
	case "sites", "blueprints", "config.toml", "secrets.dpapi":
		return true
	default:
		return false
	}
}

// isMariaDBDataDir returns true for `<SLPRESS_HOME>\services\mariadb-<branch>-data` directories.
func isMariaDBDataDir(name string) bool {
	lower := strings.ToLower(name)
	return strings.HasPrefix(lower, "mariadb-") && strings.HasSuffix(lower, "-data")
}

// Uninstall cleanly reverses SleekLocal installation:
// 1. Stops slpressd gracefully and waits for OS process exit
// 2. Deletes the per-user SleekLocal-Press-Daemon Scheduled Task
// 3. Removes `# BEGIN SleekLocal Press` / `# END SleekLocal Press` block from Windows hosts file
// 4. Untrusts Caddy local Root CA (`caddy untrust`)
// 5. Removes `<SLPRESS_HOME>` using junction-safe removal (preserving `<SLPRESS_HOME>\sites` if KeepSites is true)
// 6. Removes `%LOCALAPPDATA%\SleekLocal\Press\home.toml` pointer file
func Uninstall(ctx context.Context, opts UninstallOptions) (UninstallResult, error) {
	if strings.TrimSpace(opts.HomeDir) == "" {
		return UninstallResult{}, ipc.NewError(ipc.CodeInvalidArgument, "Missing SleekLocal home directory for uninstall.", "Run `slpress doctor` to inspect home.toml.", false)
	}

	paths := config.NewPaths(opts.HomeDir)
	res := UninstallResult{
		HomeDir:   paths.Home,
		KeepSites: opts.KeepSites,
	}

	// Fail closed for non-interactive uninstall (`--yes`) if any site is protected=true
	// unless `--keep-sites` is explicitly set (prevents AI agents bypassing site protection).
	if opts.NonInteractive && !opts.KeepSites {
		protected, pErr := FindProtectedSites(paths.Home)
		if pErr != nil {
			return UninstallResult{}, ipc.NewError(
				ipc.CodeProtectedSiteBlocked,
				fmt.Sprintf("Refusing non-interactive uninstall: could not verify protected-site state (%v).", pErr),
				"Pass `--keep-sites` to preserve sites or run interactive `slpress uninstall`.",
				false,
			)
		}
		if len(protected) > 0 {
			return UninstallResult{}, ipc.NewError(
				ipc.CodeProtectedSiteBlocked,
				fmt.Sprintf("Refusing `slpress uninstall --yes` while protected site(s) exist: %s.", strings.Join(protected, ", ")),
				"Pass `--keep-sites` to preserve your sites, or unlock each protected site interactively via `slpress protect <slug> off`.",
				false,
			)
		}
	}

	// 1. Stop slpressd gracefully if running (dedicated per-step context, M2).
	if !opts.SkipDaemonStop {
		expected, _ := FindDaemonBinary()
		clientOpts := ipc.ClientOptions{
			PipeName:           ipc.DefaultPipeName,
			ExpectedServerPath: expected,
			DialTimeout:        1500 * time.Millisecond,
		}
		stopCtx, stopCancel := context.WithTimeout(ctx, 15*time.Second)
		var stopResp map[string]any
		if ident, err := ipc.CallPipe(stopCtx, clientOpts, ipc.OpDaemonStop, ipc.DaemonStopParams{Reason: "slpress uninstall"}, &stopResp); err == nil {
			_ = WaitForProcessExit(ident.PID, 20*time.Second)
			res.DaemonStopped = true
		}
		stopCancel()
	}

	// 2. Remove Scheduled Task SleekLocal-Press-Daemon.
	if !opts.SkipScheduledTask {
		if err := DeleteScheduledTask(); err != nil {
			res.Warnings = append(res.Warnings, fmt.Sprintf("Scheduled Task removal warning: %v", err))
		} else {
			res.TaskRemoved = true
		}
	}

	// 3. Remove `# BEGIN SleekLocal Press` / `# END SleekLocal Press` hosts entries.
	hostsPath := opts.HostsPath
	if hostsPath == "" {
		hostsPath = domains.DefaultWindowsHostsPath
	}
	cleaned, hErr := domains.RemoveAllManagedHosts(hostsPath, paths.TmpDir, opts.AllowElevate)
	if hErr != nil {
		res.Warnings = append(res.Warnings, fmt.Sprintf("Hosts cleanup warning: %v", hErr))
	} else {
		res.HostsCleaned = cleaned
	}

	// 4. Remove Caddy local Root CA before deleting Caddy binaries & CA data (dedicated per-step context, M2).
	// CRITICAL (H1): NEVER keep root.crt inside `<SLPRESS_HOME>\services\caddy\data\pki\authorities\local\root.crt`
	// without root.key (Caddy's loadOrGenRoot() fails to start on reinstall). Instead, copy the validated
	// certificate + CLEANUP.txt to a separate ca-recovery folder outside Caddy's storage tree, then delete
	// services\caddy completely.
	var keepHomeRecoveryDir string
	if !opts.SkipCA {
		caCtx, caCancel := context.WithTimeout(ctx, 90*time.Second)
		removedCA, _, caErr := uninstallLocalCAFn(caCtx, paths, opts.AllowElevate)
		caCancel()
		if caErr != nil {
			res.CAStillTrusted = true
			apiErr := ipc.AsAPIError(caErr)

			rootCert := domains.LocalCARootCertPath(paths)
			validated, vErr := domains.ValidateLocalCACertForRemoval(paths, rootCert)
			if vErr == nil {
				recoveryDir := resolveCARecoveryDir(opts, paths)
				certCopy, cleanupTxt, copyErr := writeCARecoveryBundle(recoveryDir, validated)
				if copyErr != nil {
					res.Warnings = append(res.Warnings, fmt.Sprintf("Local CA recovery copy warning: %v", copyErr))
				} else {
					res.CAPreservedCertPath = certCopy
					res.CARecoveryCleanupPath = cleanupTxt
					if opts.KeepSites && strings.EqualFold(filepath.Dir(filepath.Clean(recoveryDir)), filepath.Clean(paths.Home)) {
						keepHomeRecoveryDir = filepath.Clean(recoveryDir)
					}
				}
				// Point directly to certutil.exe and the separate recovery bundle (never `slpress uninstall-ca`,
				// since uninstall removes slpress.exe; M3).
				warnMsg := fmt.Sprintf("Local CA removal warning: %s", apiErr.Message)
				manualCmd := fmt.Sprintf("Run `certutil.exe -delstore Root %s` from an Administrator terminal.", validated.Thumbprint)
				if apiErr.Hint != "" && !strings.Contains(apiErr.Hint, "slpress uninstall-ca") {
					manualCmd = apiErr.Hint
				}
				warnMsg += " " + manualCmd
				if res.CAPreservedCertPath != "" {
					warnMsg += fmt.Sprintf(" Recovery copy saved to %s (instructions: %s).", res.CAPreservedCertPath, res.CARecoveryCleanupPath)
				}
				res.Warnings = append(res.Warnings, warnMsg)
			} else {
				warnMsg := fmt.Sprintf("Local CA removal warning: %s", apiErr.Message)
				if apiErr.Hint != "" && !strings.Contains(apiErr.Hint, "slpress uninstall-ca") {
					warnMsg += " " + apiErr.Hint
				}
				res.Warnings = append(res.Warnings, warnMsg)
			}
		} else {
			res.CARemoved = removedCA
		}
	}

	// 5. Remove <SLPRESS_HOME> (preserving sites\, MariaDB data dirs, secrets.dpapi, blueprints\,
	// config.toml, and <SLPRESS_HOME>\ca-recovery if --keep-sites), ALWAYS junction-safe and ALWAYS
	// deleting services\caddy completely (H1).
	if opts.KeepSites {
		entries, err := os.ReadDir(paths.Home)
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			return res, fmt.Errorf("read home dir %s: %w", paths.Home, err)
		}
		var preserved []string
		for _, ent := range entries {
			name := ent.Name()
			p := filepath.Join(paths.Home, name)
			if shouldPreserveHomeEntry(name) {
				preserved = append(preserved, p)
				continue
			}
			if keepHomeRecoveryDir != "" && strings.EqualFold(filepath.Clean(p), keepHomeRecoveryDir) {
				preserved = append(preserved, p)
				continue
			}
			if strings.EqualFold(name, "services") && ent.IsDir() {
				svcEntries, sErr := os.ReadDir(p)
				if sErr != nil {
					res.Warnings = append(res.Warnings, fmt.Sprintf("Could not read %s: %v", p, sErr))
					continue
				}
				keptServiceDir := false
				for _, se := range svcEntries {
					spPath := filepath.Join(p, se.Name())
					if se.IsDir() && isMariaDBDataDir(se.Name()) {
						preserved = append(preserved, spPath)
						keptServiceDir = true
						continue
					}
					if err := sites.SafeRemoveSiteDir(spPath); err != nil {
						res.Warnings = append(res.Warnings, fmt.Sprintf("Could not remove %s: %v", spPath, err))
					}
				}
				if !keptServiceDir {
					_ = os.Remove(p)
				}
				continue
			}
			if err := sites.SafeRemoveSiteDir(p); err != nil {
				res.Warnings = append(res.Warnings, fmt.Sprintf("Could not remove %s: %v", p, err))
			}
		}
		if res.CAPreservedCertPath != "" && keepHomeRecoveryDir == "" {
			preserved = append(preserved, res.CAPreservedCertPath)
		}
		sort.Strings(preserved)
		res.PreservedSitesDir = paths.SitesDir
		res.PreservedPaths = preserved
		res.HomeRemoved = false
	} else {
		if _, err := os.Stat(paths.Home); err == nil {
			if err := sites.SafeRemoveSiteDir(paths.Home); err != nil {
				return res, fmt.Errorf("remove SLPRESS_HOME %s: %w", paths.Home, err)
			}
			res.HomeRemoved = true
		}
		if res.CAPreservedCertPath != "" {
			res.PreservedPaths = []string{res.CAPreservedCertPath}
		}
	}

	// 6. Remove pointer file (%LOCALAPPDATA%\SleekLocal\Press\home.toml) and empty parent dir.
	pointerFile := opts.PointerFile
	if pointerFile == "" {
		pointerFile, _ = config.DefaultPointerFilePath()
	}
	if pointerFile != "" {
		if err := os.Remove(pointerFile); err == nil {
			res.PointerRemoved = true
			// Remove empty parent folder cleanly (ignores if non-empty).
			_ = os.Remove(filepath.Dir(pointerFile))
		} else if !errors.Is(err, os.ErrNotExist) {
			res.Warnings = append(res.Warnings, fmt.Sprintf("Could not remove pointer file %s: %v", pointerFile, err))
		}
	}

	return res, nil
}
