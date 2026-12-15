//go:build windows

package main

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"syscall"
	"time"

	sleeklocal "github.com/SleekEngine/sleeklocal-press"
	"github.com/SleekEngine/sleeklocal-press/internal/config"
	"github.com/SleekEngine/sleeklocal-press/internal/daemon"
	"github.com/SleekEngine/sleeklocal-press/internal/domains"
	"github.com/SleekEngine/sleeklocal-press/internal/ipc"
	"github.com/SleekEngine/sleeklocal-press/internal/runtimes"
	"github.com/SleekEngine/sleeklocal-press/internal/sites"
	"github.com/SleekEngine/sleeklocal-press/internal/supervisor"
	"github.com/SleekEngine/sleeklocal-press/internal/tray"
	"github.com/SleekEngine/sleeklocal-press/internal/updater"
	"golang.org/x/sys/windows"
)

func (d *DaemonServer) rpcConfigThemeSet(callerPID uint32, rawParams json.RawMessage) (ipc.ConfigThemeResult, error) {
	var p ipc.ConfigThemeParams
	if err := json.Unmarshal(rawParams, &p); err != nil {
		return ipc.ConfigThemeResult{}, ipc.NewError(ipc.CodeInvalidArgument, "Invalid theme parameters.", "Pass theme as `system`, `light`, or `dark`.", false)
	}
	norm, ok := config.NormalizeTheme(p.Theme)
	if !ok || strings.TrimSpace(p.Theme) == "" {
		return ipc.ConfigThemeResult{}, ipc.NewError(ipc.CodeInvalidArgument, fmt.Sprintf("Unsupported theme %q.", p.Theme), "Use `system`, `light`, or `dark`.", false)
	}
	d.mu.Lock()
	cfg := d.cfg
	cfg.Theme = norm
	err := config.WriteGlobalConfig(d.paths.ConfigFile, cfg)
	if err == nil {
		d.cfg = cfg
	}
	d.mu.Unlock()
	if err != nil {
		return ipc.ConfigThemeResult{}, ipc.NewError(ipc.CodeInternalError, fmt.Sprintf("Failed to save theme preference: %v", err), "Check write permissions on config.toml.", false)
	}
	_ = d.audit.Log("config.theme.set", callerPID, "", "theme="+norm)
	return ipc.ConfigThemeResult{Theme: norm}, nil
}

func (d *DaemonServer) rpcConfigWorkspaceSet(callerPID uint32, rawParams json.RawMessage) (ipc.ConfigWorkspaceResult, error) {
	var p ipc.ConfigWorkspaceParams
	if err := json.Unmarshal(rawParams, &p); err != nil {
		return ipc.ConfigWorkspaceResult{}, ipc.NewError(ipc.CodeInvalidArgument, "Invalid workspace settings payload.", "Verify preferred_editor, custom_editor_path, or backup_export_dir.", false)
	}
	d.mu.Lock()
	cfg := d.cfg
	d.mu.Unlock()

	if p.PreferredEditor != nil {
		ed := strings.ToLower(strings.TrimSpace(*p.PreferredEditor))
		switch ed {
		case "", "auto", "vscode", "cursor", "windsurf", "antigravity", "kiro", "phpstorm", "custom":
			if ed == "" {
				ed = "auto"
			}
			cfg.PreferredEditor = ed
		default:
			return ipc.ConfigWorkspaceResult{}, ipc.NewError(ipc.CodeInvalidArgument, fmt.Sprintf("Unsupported preferred editor %q.", *p.PreferredEditor), "Choose auto, vscode, cursor, windsurf, antigravity, kiro, phpstorm, or custom.", false)
		}
	}
	if p.CustomEditorPath != nil {
		cp := strings.TrimSpace(*p.CustomEditorPath)
		if cp != "" {
			if strings.ContainsAny(cp, "\r\n\x00") || !filepath.IsAbs(cp) || !strings.HasSuffix(strings.ToLower(cp), ".exe") {
				return ipc.ConfigWorkspaceResult{}, ipc.NewError(ipc.CodeInvalidArgument, "Custom editor path must be an absolute path to a .exe executable.", "Select an installed editor executable (e.g. Code.exe).", false)
			}
			fi, err := os.Stat(cp)
			if err != nil || fi.IsDir() {
				return ipc.ConfigWorkspaceResult{}, ipc.NewError(ipc.CodeInvalidArgument, fmt.Sprintf("Custom editor executable not found at %s.", cp), "Verify the file path and try again.", false)
			}
			cp = filepath.Clean(cp)
		}
		cfg.CustomEditorPath = cp
	}
	if p.BackupExportDir != nil {
		validDir, vErr := config.ValidateBackupExportDir(*p.BackupExportDir)
		if vErr != nil {
			return ipc.ConfigWorkspaceResult{}, vErr
		}
		cfg.BackupExportDir = validDir
	}

	d.mu.Lock()
	err := config.WriteGlobalConfig(d.paths.ConfigFile, cfg)
	if err == nil {
		d.cfg = cfg
	}
	d.mu.Unlock()
	if err != nil {
		return ipc.ConfigWorkspaceResult{}, ipc.NewError(ipc.CodeInternalError, fmt.Sprintf("Failed to save workspace settings: %v", err), "Check write permissions on config.toml.", false)
	}
	_ = d.audit.Log("config.workspace.set", callerPID, "", fmt.Sprintf("editor=%s backup_dir=%s", cfg.PreferredEditor, cfg.BackupExportDir))
	return ipc.ConfigWorkspaceResult{
		PreferredEditor:  cfg.PreferredEditor,
		CustomEditorPath: cfg.CustomEditorPath,
		BackupExportDir:  cfg.BackupExportDir,
	}, nil
}

func (d *DaemonServer) rpcSystemAutostartSet(callerPID uint32, rawParams json.RawMessage) (ipc.SystemAutostartResult, error) {
	var p ipc.SystemAutostartParams
	if err := json.Unmarshal(rawParams, &p); err != nil {
		return ipc.SystemAutostartResult{}, ipc.NewError(ipc.CodeInvalidArgument, "Invalid autostart parameters.", "Pass { enabled: true|false }.", false)
	}
	selfExe, err := os.Executable()
	if err != nil {
		return ipc.SystemAutostartResult{}, err
	}
	if err := daemon.SetStartAtLogon(selfExe, d.paths.Home, d.paths.TmpDir, p.Enabled); err != nil {
		return ipc.SystemAutostartResult{}, ipc.NewError(ipc.CodeInternalError, fmt.Sprintf("Failed to update Windows sign-in task: %v", err), "Verify Windows Task Scheduler is available.", false)
	}
	d.mu.Lock()
	cfg := d.cfg
	cfg.StartAtSignIn = p.Enabled
	_ = config.WriteGlobalConfig(d.paths.ConfigFile, cfg)
	d.cfg = cfg
	d.mu.Unlock()
	d.invalidateTaskStatusCache()
	_ = d.audit.Log("system.autostart.set", callerPID, "", fmt.Sprintf("enabled=%v", p.Enabled))
	return ipc.SystemAutostartResult{
		Enabled:        p.Enabled,
		TaskRegistered: true,
	}, nil
}

func (d *DaemonServer) rpcSystemDiagnosticsExport(ctx context.Context, callerPID uint32, rawParams json.RawMessage) (ipc.DiagnosticsExportResult, error) {
	var p ipc.DiagnosticsExportParams
	if len(rawParams) > 0 {
		_ = json.Unmarshal(rawParams, &p)
	}
	statusInfo, _ := d.rpcDaemonStatus(ctx)
	sitesList, _ := d.rpcSiteList(ctx)
	rtList, _ := d.rpcRuntimesList(ctx)
	doctorPayload := map[string]any{
		"generated_at": time.Now().UTC().Format(time.RFC3339),
		"version":      Version,
		"daemon":       statusInfo,
		"sites":        sitesList,
		"runtimes":     rtList,
		"vc_runtime":   config.CheckVCRuntime(),
	}
	res, err := sites.ExportDiagnosticsBundle(d.paths, doctorPayload, p.OutPath)
	if err != nil {
		return ipc.DiagnosticsExportResult{}, ipc.NewError(ipc.CodeInternalError, fmt.Sprintf("Failed to export diagnostic logs: %v", err), "Choose a writable destination path and retry.", false)
	}
	_ = d.audit.Log("system.diagnostics.export", callerPID, "", fmt.Sprintf("zip=%s files=%d redacted=%d", res.ZipPath, res.FilesIncluded, res.RedactedFiles))
	return ipc.DiagnosticsExportResult{
		ZipPath:       res.ZipPath,
		SizeBytes:     res.SizeBytes,
		FilesIncluded: res.FilesIncluded,
		RedactedFiles: res.RedactedFiles,
	}, nil
}

func (d *DaemonServer) rpcSiteMetadata(ctx context.Context, callerPID uint32, rawParams json.RawMessage) (ipc.SiteMetadataResult, error) {
	var p ipc.SiteMetadataParams
	if err := json.Unmarshal(rawParams, &p); err != nil || strings.TrimSpace(p.Slug) == "" {
		return ipc.SiteMetadataResult{}, ipc.NewError(ipc.CodeInvalidArgument, "Missing site slug for metadata update.", "Specify slug, optional group, and optional tags.", false)
	}
	rec, err := d.getSiteOrNotFound(ctx, p.Slug)
	if err != nil {
		return ipc.SiteMetadataResult{}, err
	}
	if err := requireUnprotected(rec, "site metadata updates"); err != nil {
		return ipc.SiteMetadataResult{}, err
	}
	normGroup, err := config.NormalizeSiteGroup(p.Group)
	if err != nil {
		return ipc.SiteMetadataResult{}, err
	}
	rawTags := make([]config.SiteTag, 0, len(p.Tags))
	for _, t := range p.Tags {
		rawTags = append(rawTags, config.SiteTag{Name: t.Name, Color: t.Color})
	}
	normTags, err := config.NormalizeSiteTags(rawTags)
	if err != nil {
		return ipc.SiteMetadataResult{}, err
	}

	sp := d.paths.SitePathsFor(rec.Slug)
	lk, err := sites.AcquireSiteLock(ctx, rec.Slug, sp.LockFile, "slpress meta "+rec.Slug, callerPID, sites.DefaultSiteLockTimeout)
	if err != nil {
		return ipc.SiteMetadataResult{}, err
	}
	defer lk.Release()

	manifest, err := config.LoadSiteManifest(sp.ManifestFile)
	if err != nil {
		return ipc.SiteMetadataResult{}, err
	}
	manifest.Group = normGroup
	manifest.Tags = normTags
	manifest.UpdatedAt = time.Now().UTC().Format(time.RFC3339)
	if err := config.SaveSiteManifest(sp.ManifestFile, manifest); err != nil {
		return ipc.SiteMetadataResult{}, err
	}

	tagsJSON := "[]"
	if len(normTags) > 0 {
		if b, jErr := json.Marshal(normTags); jErr == nil {
			tagsJSON = string(b)
		}
	}
	rec.Group = normGroup
	rec.TagsJSON = tagsJSON
	rec.UpdatedAt = manifest.UpdatedAt
	if err := d.store.UpsertSite(ctx, rec); err != nil {
		return ipc.SiteMetadataResult{}, err
	}

	outTags := make([]ipc.SiteTagInfo, 0, len(normTags))
	for _, t := range normTags {
		outTags = append(outTags, ipc.SiteTagInfo{Name: t.Name, Color: t.Color})
	}
	_ = d.audit.Log("site.metadata", callerPID, rec.Slug, fmt.Sprintf("group=%q tags=%d", normGroup, len(outTags)))
	return ipc.SiteMetadataResult{
		Slug:  rec.Slug,
		Group: normGroup,
		Tags:  outTags,
	}, nil
}

func (d *DaemonServer) rpcSiteFlushCaches(ctx context.Context, callerPID uint32, rawParams json.RawMessage) (ipc.SiteFlushCachesResult, error) {
	var p ipc.SiteSlugParams
	if err := json.Unmarshal(rawParams, &p); err != nil || strings.TrimSpace(p.Slug) == "" {
		return ipc.SiteFlushCachesResult{}, ipc.NewError(ipc.CodeInvalidArgument, "Missing site slug.", "Usage: slpress flush-cache <slug>", false)
	}
	rec, err := d.getSiteOrNotFound(ctx, p.Slug)
	if err != nil {
		return ipc.SiteFlushCachesResult{}, err
	}
	if err := requireUnprotected(rec, "cache flushing"); err != nil {
		return ipc.SiteFlushCachesResult{}, err
	}
	sp := d.paths.SitePathsFor(rec.Slug)
	lk, err := sites.AcquireSiteLock(ctx, rec.Slug, sp.LockFile, "slpress flush-cache "+rec.Slug, callerPID, sites.DefaultSiteLockTimeout)
	if err != nil {
		return ipc.SiteFlushCachesResult{}, err
	}
	defer lk.Release()

	manifest, err := config.LoadSiteManifest(sp.ManifestFile)
	if err != nil {
		return ipc.SiteFlushCachesResult{}, err
	}
	if strings.EqualFold(manifest.DBMode, "mariadb") {
		if _, _, _, dbErr := d.mariadb.EnsureRunning(ctx, manifest.DBVersion); dbErr != nil {
			return ipc.SiteFlushCachesResult{}, dbErr
		}
		defer d.stopIdleMariaDBIfUnused(context.Background())
	}

	res, err := sites.FlushSiteCaches(ctx, d.paths, manifest, sp)
	if err != nil {
		return ipc.SiteFlushCachesResult{}, err
	}
	_ = d.audit.Log("site.flush_caches", callerPID, rec.Slug, fmt.Sprintf("obj=%v rewrite=%v builders=%s", res.ObjectCacheFlushed, res.RewriteFlushed, strings.Join(res.BuilderCaches, ",")))
	return ipc.SiteFlushCachesResult{
		Slug:               rec.Slug,
		ObjectCacheFlushed: res.ObjectCacheFlushed,
		RewriteFlushed:     res.RewriteFlushed,
		BuilderCaches:      res.BuilderCaches,
		DurationMs:         res.DurationMs,
	}, nil
}

func (d *DaemonServer) rpcSiteDBCredentials(ctx context.Context, callerPID uint32, rawParams json.RawMessage) (ipc.SiteDBCredentialsResult, error) {
	var p ipc.SiteDBCredentialsParams
	if err := json.Unmarshal(rawParams, &p); err != nil || strings.TrimSpace(p.Slug) == "" {
		return ipc.SiteDBCredentialsResult{}, ipc.NewError(ipc.CodeInvalidArgument, "Missing site slug.", "Specify a site slug to inspect local DB connection details.", false)
	}
	rec, err := d.getSiteOrNotFound(ctx, p.Slug)
	if err != nil {
		return ipc.SiteDBCredentialsResult{}, err
	}
	sp := d.paths.SitePathsFor(rec.Slug)
	manifest, err := config.LoadSiteManifest(sp.ManifestFile)
	if err != nil {
		return ipc.SiteDBCredentialsResult{}, err
	}
	if !strings.EqualFold(manifest.DBMode, "mariadb") {
		return ipc.SiteDBCredentialsResult{
			Slug:     rec.Slug,
			DBMode:   manifest.DBMode,
			Database: sites.ResolveSQLiteDBPath(sp.PublicDir),
		}, nil
	}
	sec, err := sites.LoadSiteDBSecrets(sp.SecretsFile)
	if err != nil {
		return ipc.SiteDBCredentialsResult{}, ipc.NewError(ipc.CodeInternalError, fmt.Sprintf("Failed to load site database credentials: %v", err), "Verify site secrets file permissions.", false)
	}
	res := ipc.SiteDBCredentialsResult{
		Slug:           rec.Slug,
		DBMode:         "mariadb",
		Host:           "127.0.0.1",
		Port:           d.activeMariaDBPort(),
		Database:       sec.DBName,
		Username:       sec.DBUser,
		PasswordMasked: "••••••••••••••••",
	}
	// Security guardrail: only reveal plaintext DB password when explicitly requested by verified SleekLocal Press Desktop UI.
	if p.Reveal {
		selfExe, _ := os.Executable()
		callerExe, cErr := ipc.ProcessExePath(callerPID)
		if cErr == nil && isExpectedSiblingExe(selfExe, callerExe, "slpress-desktop.exe") {
			res.Password = sec.DBPassword
			_ = d.audit.Log("site.db.credentials_reveal", callerPID, rec.Slug, "revealed_to=desktop_ui")
		} else {
			return ipc.SiteDBCredentialsResult{}, ipc.NewError(
				ipc.CodeHumanConfirmRequired,
				"Database password reveal is only permitted from SleekLocal Press Desktop UI.",
				"Open SleekLocal Press Desktop -> Site Overview -> External DB Connection to reveal or copy the password.",
				false,
			)
		}
	}
	return res, nil
}

func (d *DaemonServer) rpcSystemTrustCA(ctx context.Context, callerPID uint32) (ipc.SystemTrustCAResult, error) {
	trusted, warn := domains.TrustLocalCA(ctx, d.paths)
	d.invalidateCATrustCache()
	certExists := domains.LocalCACertExists(d.paths)
	_ = d.audit.Log("system.trust_ca", callerPID, "", fmt.Sprintf("trusted=%v cert_exists=%v", trusted, certExists))
	return ipc.SystemTrustCAResult{
		Trusted:    trusted,
		CertExists: certExists,
		Warning:    warn,
	}, nil
}

func (d *DaemonServer) rpcSiteStopAll(ctx context.Context, callerPID uint32) (ipc.SiteStopAllResult, error) {
	startT := time.Now()
	d.mu.Lock()
	slugs := make([]string, 0, len(d.runningSites))
	for slug := range d.runningSites {
		slugs = append(slugs, slug)
	}
	d.mu.Unlock()
	sort.Strings(slugs)

	var stopped []string
	for _, slug := range slugs {
		raw, _ := ipc.MarshalParams(ipc.SiteSlugParams{Slug: slug})
		if _, err := d.rpcSiteStop(ctx, callerPID, raw); err != nil {
			d.logger.Printf("site.stop_all warning stopping %s: %v", slug, err)
			continue
		}
		stopped = append(stopped, slug)
	}

	d.mu.Lock()
	totalRAM := d.totalRAMLocked()
	d.mu.Unlock()

	_ = d.audit.Log("site.stop_all", callerPID, "", fmt.Sprintf("stopped_count=%d slugs=%s", len(stopped), strings.Join(stopped, ",")))
	return ipc.SiteStopAllResult{
		StoppedSlugs: stopped,
		StoppedCount: len(stopped),
		TotalRAMMB:   totalRAM,
		DurationMs:   time.Since(startT).Milliseconds(),
	}, nil
}

func (d *DaemonServer) rpcSiteIdleStop(ctx context.Context, callerPID uint32, rawParams json.RawMessage) (ipc.SiteIdleStopResult, error) {
	var p ipc.SiteIdleStopParams
	if err := json.Unmarshal(rawParams, &p); err != nil || strings.TrimSpace(p.Slug) == "" {
		return ipc.SiteIdleStopResult{}, ipc.NewError(ipc.CodeInvalidArgument, "Missing idle-stop parameters.", "Provide slug and idle_stop_minutes (0 to disable, or 1..1440).", false)
	}
	if p.IdleStopMinutes < 0 || p.IdleStopMinutes > 1440 {
		return ipc.SiteIdleStopResult{}, ipc.NewError(ipc.CodeInvalidArgument, "idle_stop_minutes must be 0 (off) or between 1 and 1440 minutes.", "Choose 0, 15, 30, or 60 minutes.", false)
	}
	rec, err := d.getSiteOrNotFound(ctx, p.Slug)
	if err != nil {
		return ipc.SiteIdleStopResult{}, err
	}
	sp := d.paths.SitePathsFor(rec.Slug)
	lk, err := sites.AcquireSiteLock(ctx, rec.Slug, sp.LockFile, "sleek idle-stop "+rec.Slug, callerPID, sites.DefaultSiteLockTimeout)
	if err != nil {
		return ipc.SiteIdleStopResult{}, err
	}
	defer lk.Release()

	manifest, err := config.LoadSiteManifest(sp.ManifestFile)
	if err != nil {
		return ipc.SiteIdleStopResult{}, err
	}
	manifest.IdleStopMinutes = p.IdleStopMinutes
	manifest.UpdatedAt = time.Now().UTC().Format(time.RFC3339)
	if err := config.SaveSiteManifest(sp.ManifestFile, manifest); err != nil {
		return ipc.SiteIdleStopResult{}, err
	}

	d.touchSiteActivity(rec.Slug)
	_ = d.audit.Log("site.idle_stop", callerPID, rec.Slug, fmt.Sprintf("idle_stop_minutes=%d", p.IdleStopMinutes))
	return ipc.SiteIdleStopResult{
		Slug:            rec.Slug,
		IdleStopMinutes: p.IdleStopMinutes,
		Enabled:         p.IdleStopMinutes > 0,
	}, nil
}

func (d *DaemonServer) touchSiteActivity(slug string) {
	d.mu.Lock()
	if rs, ok := d.runningSites[slug]; ok {
		rs.lastActivity = time.Now()
	}
	d.mu.Unlock()
}

// startIdleStopWatcher stops running sites whose optional idle_stop_minutes threshold has elapsed.
// Strictly OFF by default (0 minutes) and checks gently every 30 seconds.
func (d *DaemonServer) startIdleStopWatcher(ctx context.Context) {
	ticker := time.NewTicker(30 * time.Second)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			d.checkIdleStopSites(ctx)
		}
	}
}

func (d *DaemonServer) checkIdleStopSites(ctx context.Context) {
	d.mu.Lock()
	type candidate struct {
		slug         string
		lastActivity time.Time
	}
	var cands []candidate
	for slug, rs := range d.runningSites {
		last := rs.lastActivity
		if last.IsZero() {
			last = rs.started
		}
		cands = append(cands, candidate{slug: slug, lastActivity: last})
	}
	globalIdleMin := d.cfg.IdleStopMinutes
	d.mu.Unlock()

	now := time.Now()
	for _, c := range cands {
		sp := d.paths.SitePathsFor(c.slug)
		limitMin := globalIdleMin
		if m, err := config.LoadSiteManifest(sp.ManifestFile); err == nil && m.IdleStopMinutes > 0 {
			limitMin = m.IdleStopMinutes
		}
		if limitMin <= 0 {
			continue
		}
		lastAct := c.lastActivity
		// Refresh activity if WordPress debug.log or PHP error log was recently written.
		for _, p := range []string{sp.PHPErrorLog, filepath.Join(sp.PublicDir, "wp-content", "debug.log")} {
			if fi, err := os.Stat(p); err == nil && fi.ModTime().After(lastAct) {
				lastAct = fi.ModTime()
			}
		}
		if now.Sub(lastAct) >= time.Duration(limitMin)*time.Minute {
			d.logger.Printf("idle-stop: stopping %s after %d idle minutes", c.slug, limitMin)
			raw, _ := ipc.MarshalParams(ipc.SiteSlugParams{Slug: c.slug})
			if _, err := d.rpcSiteStop(ctx, uint32(os.Getpid()), raw); err == nil {
				_ = d.audit.Log("site.idle_stopped", uint32(os.Getpid()), c.slug, fmt.Sprintf("idle_minutes=%d", limitMin))
			}
		}
	}
}

func (d *DaemonServer) rpcRuntimesList(ctx context.Context) (ipc.RuntimesListResult, error) {
	manifest, _, _, source, err := runtimes.LoadEffectiveManifest(
		d.paths,
		sleeklocal.EmbeddedRuntimesJSON,
		sleeklocal.EmbeddedRuntimesSig,
		runtimes.TrustedPublicKeys,
	)
	if err != nil {
		return ipc.RuntimesListResult{}, err
	}
	mgr := runtimes.NewManager(d.paths, manifest, nil)
	used := d.usedRuntimeIDs(ctx)

	d.mu.Lock()
	liveProgress := make(map[string]runtimes.RuntimeProgressEvent, len(d.runtimeProgress))
	for k, v := range d.runtimeProgress {
		liveProgress[k] = v
	}
	d.mu.Unlock()

	defaultsReady := true
	items := make([]ipc.RuntimeItemInfo, 0, len(manifest.Entries))
	for _, e := range manifest.Entries {
		targetDir, primaryBin, _ := mgr.InstallTarget(e)
		installed := false
		var sizeBytes int64
		if fi, statErr := os.Stat(primaryBin); statErr == nil && !fi.IsDir() {
			installed = true
			if e.ArchiveType == "file" {
				sizeBytes = fi.Size()
			} else {
				sizeBytes = runtimes.DirSizeBytes(targetDir)
			}
		}
		if e.Default && !installed {
			defaultsReady = false
		}
		prog, hasProg := liveProgress[e.ID]
		instState := prog.State
		if instState == "" && installed {
			instState = "installed"
		}
		var dlBytes, totBytes, bps int64
		if hasProg && (prog.State == "downloading" || prog.State == "extracting") {
			dlBytes = prog.DownloadedBytes
			totBytes = prog.TotalBytes
			bps = prog.BytesPerSec
		}
		items = append(items, ipc.RuntimeItemInfo{
			ID:              e.ID,
			Kind:            e.Kind,
			Version:         e.Version,
			Default:         e.Default,
			Installed:       installed,
			InstallState:    instState,
			InstallPath:     targetDir,
			DownloadedBytes: dlBytes,
			TotalBytes:      totBytes,
			BytesPerSec:     bps,
			InUse:           used[e.ID],
			SizeBytes:       sizeBytes,
			StatusNote:      e.Notes,
		})
	}

	return ipc.RuntimesListResult{
		ManifestSource: source,
		UpdatedAt:      manifest.UpdatedAt,
		RuntimesDir:    d.paths.RuntimesDir,
		DefaultsReady:  defaultsReady,
		TotalBytes:     runtimes.DirSizeBytes(d.paths.RuntimesDir),
		HomeDiskBytes:  runtimes.DirSizeBytes(d.paths.Home),
		Runtimes:       items,
	}, nil
}

func (d *DaemonServer) rpcSystemInitRuntimes(ctx context.Context, callerPID uint32, rawParams json.RawMessage) (any, error) {
	var p ipc.SystemInitRuntimesParams
	if len(rawParams) > 0 {
		_ = json.Unmarshal(rawParams, &p)
	}

	// Deduplicate concurrent async init requests so reopening Desktop re-attaches cleanly.
	if p.Async {
		d.mu.Lock()
		existingID := d.runtimeInitJobID
		d.mu.Unlock()
		if existingID != "" {
			if rec, err := d.store.GetJob(ctx, existingID); err == nil && rec.Status == "running" {
				return jobRecordToInfo(rec), nil
			}
		}
	}

	manifest, _, _, _, err := runtimes.LoadEffectiveManifest(
		d.paths,
		sleeklocal.EmbeddedRuntimesJSON,
		sleeklocal.EmbeddedRuntimesSig,
		runtimes.TrustedPublicKeys,
	)
	if err != nil {
		return nil, err
	}
	defaults := manifest.Defaults()

	runInit := func(jctx context.Context, setStage func(string, int)) (any, error) {
		startT := time.Now()
		report := func(stage string, progress int) {
			if setStage != nil {
				setStage(stage, progress)
			}
		}

		// Ensure core home dirs, config, DPAPI secrets, and per-user scheduled task exist cleanly.
		_ = d.paths.EnsureDirs()
		_, _ = config.LoadOrCreateGlobalConfig(d.paths.ConfigFile)
		_, _ = supervisor.LoadOrCreateSecrets(d.paths.SecretsFile)

		d.mu.Lock()
		for _, e := range defaults {
			d.runtimeProgress[e.ID] = runtimes.RuntimeProgressEvent{
				ID:      e.ID,
				Kind:    e.Kind,
				Version: e.Version,
				State:   "pending",
			}
		}
		d.mu.Unlock()
		defer func() {
			d.mu.Lock()
			d.runtimeInitJobID = ""
			for _, e := range defaults {
				delete(d.runtimeProgress, e.ID)
			}
			d.mu.Unlock()
		}()

		report("init_runtimes", 5)
		mgr := runtimes.NewManager(d.paths, manifest, nil)
		results, initErr := mgr.InitDefaultsWithProgress(jctx, func(ev runtimes.RuntimeProgressEvent) {
			d.mu.Lock()
			d.runtimeProgress[ev.ID] = ev
			d.mu.Unlock()
			stage := fmt.Sprintf("init_runtimes:%d/%d", ev.Completed, ev.Total)
			report(stage, ev.Percent)
		})
		if initErr != nil {
			return ipc.SystemInitRuntimesResult{}, initErr
		}

		// Best-effort Scheduled Task registration matching `slpress init`.
		if selfExe, sErr := os.Executable(); sErr == nil {
			_ = daemon.RegisterScheduledTask(selfExe, d.paths.Home, d.paths.TmpDir)
			d.invalidateTaskStatusCache()
		}

		var installedCount, cachedCount int
		ids := make([]string, 0, len(results))
		for _, r := range results {
			ids = append(ids, r.ID)
			if r.Status == "cached" {
				cachedCount++
			} else {
				installedCount++
			}
		}
		totalBytes := runtimes.DirSizeBytes(d.paths.RuntimesDir)
		_ = d.audit.Log("system.init_runtimes", callerPID, "", fmt.Sprintf("total=%d installed=%d cached=%d bytes=%d duration_ms=%d",
			len(results), installedCount, cachedCount, totalBytes, time.Since(startT).Milliseconds()))

		return ipc.SystemInitRuntimesResult{
			TotalCount:     len(results),
			InstalledCount: installedCount,
			CachedCount:    cachedCount,
			RuntimeIDs:     ids,
			TotalBytes:     totalBytes,
			DurationMs:     time.Since(startT).Milliseconds(),
		}, nil
	}

	if p.Async {
		job, jErr := d.startAsyncJob("system_init_runtimes", "", "init_runtimes", runInit)
		if jErr != nil {
			return nil, jErr
		}
		d.mu.Lock()
		d.runtimeInitJobID = job.JobID
		d.mu.Unlock()
		return job, nil
	}
	return runInit(ctx, nil)
}

func (d *DaemonServer) rpcRuntimesInstall(ctx context.Context, callerPID uint32, rawParams json.RawMessage) (any, error) {
	var p ipc.RuntimeIDParams
	if err := json.Unmarshal(rawParams, &p); err != nil || strings.TrimSpace(p.ID) == "" {
		return nil, ipc.NewError(ipc.CodeInvalidArgument, "Missing runtime ID to install.", "Choose a valid PHP, MariaDB, or tool runtime from the catalog.", false)
	}
	id := strings.TrimSpace(p.ID)

	manifest, _, _, _, err := runtimes.LoadEffectiveManifest(
		d.paths,
		sleeklocal.EmbeddedRuntimesJSON,
		sleeklocal.EmbeddedRuntimesSig,
		runtimes.TrustedPublicKeys,
	)
	if err != nil {
		return nil, err
	}
	entry, ok := manifest.FindByID(id)
	if !ok {
		return nil, ipc.NewError(ipc.CodeInvalidArgument, fmt.Sprintf("Unknown runtime ID %q.", id), "Run `slpress runtimes list` to view available runtimes.", false)
	}

	runInstall := func(jctx context.Context, setStage func(string, int)) (any, error) {
		report := func(stage string, progress int) {
			if setStage != nil {
				setStage(stage, progress)
			}
		}
		report("downloading_runtime", 10)
		d.mu.Lock()
		d.runtimeProgress[entry.ID] = runtimes.RuntimeProgressEvent{
			ID:      entry.ID,
			Kind:    entry.Kind,
			Version: entry.Version,
			State:   "downloading",
		}
		d.mu.Unlock()
		defer func() {
			d.mu.Lock()
			delete(d.runtimeProgress, entry.ID)
			d.mu.Unlock()
		}()

		mgr := runtimes.NewManager(d.paths, manifest, nil)
		res, iErr := mgr.EnsureInstalledWithProgress(jctx, entry, func(ev runtimes.RuntimeProgressEvent) {
			d.mu.Lock()
			d.runtimeProgress[ev.ID] = ev
			d.mu.Unlock()
			switch ev.State {
			case "downloading":
				report("downloading_runtime", ev.Percent)
			case "extracting":
				report("extracting_runtime", ev.Percent)
			}
		})
		if iErr != nil {
			return ipc.RuntimeInstallResult{}, iErr
		}
		report("verifying_runtime", 92)
		targetDir, primaryBin, _ := mgr.InstallTarget(entry)
		var sizeBytes int64
		if fi, statErr := os.Stat(primaryBin); statErr == nil && !fi.IsDir() {
			if entry.ArchiveType == "file" {
				sizeBytes = fi.Size()
			} else {
				sizeBytes = runtimes.DirSizeBytes(targetDir)
			}
		}
		_ = d.audit.Log("runtimes.install", callerPID, entry.ID, fmt.Sprintf("version=%s status=%s bytes=%d", entry.Version, res.Status, sizeBytes))
		return ipc.RuntimeInstallResult{
			ID:        entry.ID,
			Kind:      entry.Kind,
			Version:   entry.Version,
			Status:    res.Status,
			Path:      res.PrimaryBinary,
			SizeBytes: sizeBytes,
		}, nil
	}

	if p.Async {
		return d.startAsyncJob("runtime_install", entry.ID, "downloading_runtime", runInstall)
	}
	return runInstall(ctx, nil)
}

func (d *DaemonServer) rpcSystemUpdateStatus() (ipc.UpdateStatusResult, error) {
	res := ipc.UpdateStatusResult{
		CurrentVersion: Version,
	}
	if self, err := os.Executable(); err == nil {
		res.BinDir = filepath.Dir(self)
	}
	meta, err := updater.LoadStagedUpdate(d.paths)
	if err != nil {
		res.Message = "Up to date (no staged update pending)."
		return res, nil
	}
	var names []string
	allPresent := len(meta.Binaries) > 0
	for _, b := range meta.Binaries {
		names = append(names, b.Name)
		if _, statErr := os.Stat(b.StagedPath); statErr != nil {
			allPresent = false
		}
	}
	if !allPresent {
		res.Message = "No staged update pending."
		return res, nil
	}
	res.Staged = true
	res.StagedAt = meta.StagedAt
	res.ReleaseURL = meta.ReleaseURL
	res.VerifiedKeyIndex = meta.VerifiedKeyIndex
	res.VerifiedKeyLabel = meta.VerifiedKeyLabel
	res.TrustedComment = meta.TrustedComment
	res.StagedBinaries = names
	res.BinDir = meta.BinDir
	res.Message = fmt.Sprintf("Verified update staged (%d binaries) — ready to apply when convenient.", len(names))
	return res, nil
}

func (d *DaemonServer) rpcSystemUpdateStage(ctx context.Context, callerPID uint32, rawParams json.RawMessage) (ipc.UpdateStatusResult, error) {
	var p ipc.UpdateStageParams
	if len(rawParams) > 0 {
		_ = json.Unmarshal(rawParams, &p)
	}
	selfExe, err := os.Executable()
	if err != nil {
		return ipc.UpdateStatusResult{}, err
	}
	binDir := filepath.Dir(selfExe)
	meta, err := updater.StageSelfUpdate(ctx, d.paths, binDir, p.ReleaseURL, runtimes.TrustedPublicKeys, nil)
	if err != nil {
		return ipc.UpdateStatusResult{}, err
	}
	var names []string
	for _, b := range meta.Binaries {
		names = append(names, b.Name)
	}
	_ = d.audit.Log("system.update.stage", callerPID, "", fmt.Sprintf("release_url=%s key=%s binaries=%s", meta.ReleaseURL, meta.VerifiedKeyLabel, strings.Join(names, ",")))
	return ipc.UpdateStatusResult{
		CurrentVersion:   Version,
		Staged:           true,
		StagedAt:         meta.StagedAt,
		ReleaseURL:       meta.ReleaseURL,
		VerifiedKeyIndex: meta.VerifiedKeyIndex,
		VerifiedKeyLabel: meta.VerifiedKeyLabel,
		TrustedComment:   meta.TrustedComment,
		StagedBinaries:   names,
		BinDir:           meta.BinDir,
		Message:          fmt.Sprintf("Verified update staged (%d binaries) — click Apply Now when ready.", len(names)),
	}, nil
}

// --- Pure-Go Windows System Tray Integration ---

func (d *DaemonServer) startTray() error {
	t, err := tray.Start(tray.Callbacks{
		GetSnapshot:   d.traySnapshot,
		OpenDashboard: d.launchOrFocusDesktopUI,
		ToggleSite:    d.trayToggleSite,
		StopAllSites: func() {
			ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
			defer cancel()
			_, _ = d.rpcSiteStopAll(ctx, uint32(os.Getpid()))
		},
		QuitDaemon: func() {
			_ = d.audit.Log("daemon.stop_requested", uint32(os.Getpid()), "", "requested via Windows System Tray")
			d.logger.Printf("daemon quit requested from Windows System Tray")
			if d.pipeSrv != nil {
				d.pipeSrv.Close()
			}
			if d.cancel != nil {
				d.cancel()
			}
		},
		OnError: func(err error) {
			d.logger.Printf("tray error: %v", err)
		},
	})
	if err != nil {
		return err
	}
	d.mu.Lock()
	d.tray = t
	d.mu.Unlock()
	d.logger.Printf("Windows System Tray icon active (pure-Go Shell_NotifyIconW)")
	return nil
}

func (d *DaemonServer) traySnapshot() tray.Snapshot {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()

	d.reconcileManifests(ctx)
	recs, _ := d.store.ListSites(ctx)

	d.mu.Lock()
	defer d.mu.Unlock()

	items := make([]tray.SiteItem, 0, len(recs))
	runningCount := 0
	for _, r := range recs {
		_, isRun := d.runningSites[r.Slug]
		if isRun {
			runningCount++
		}
		items = append(items, tray.SiteItem{
			Slug:    r.Slug,
			Running: isRun,
			URL:     siteURL(r),
		})
	}
	return tray.Snapshot{
		RunningSites: runningCount,
		TotalSites:   len(recs),
		TotalRAMMB:   d.totalRAMLocked(),
		Sites:        items,
	}
}

func (d *DaemonServer) trayToggleSite(slug string, start bool) {
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	raw, _ := ipc.MarshalParams(ipc.SiteSlugParams{Slug: slug})
	if start {
		if _, err := d.rpcSiteStart(ctx, uint32(os.Getpid()), raw); err != nil {
			d.logger.Printf("tray start %s failed: %v", slug, err)
		}
		return
	}
	if _, err := d.rpcSiteStop(ctx, uint32(os.Getpid()), raw); err != nil {
		d.logger.Printf("tray stop %s failed: %v", slug, err)
	}
}

func (d *DaemonServer) launchOrFocusDesktopUI() {
	if tray.FocusWindowByTitle("SleekLocal") {
		return
	}
	self, err := os.Executable()
	if err != nil {
		d.logger.Printf("tray open dashboard: resolve self exe: %v", err)
		return
	}
	desktopExe := filepath.Join(filepath.Dir(self), "slpress-desktop.exe")
	if fi, statErr := os.Stat(desktopExe); statErr != nil || fi.IsDir() {
		d.logger.Printf("tray open dashboard: %s not found", desktopExe)
		return
	}
	cmd := exec.Command(desktopExe)
	cmd.Dir = d.paths.Home
	cmd.SysProcAttr = &syscall.SysProcAttr{
		CreationFlags: windows.DETACHED_PROCESS | windows.CREATE_NEW_PROCESS_GROUP,
		HideWindow:    false,
	}
	if err := cmd.Start(); err != nil {
		d.logger.Printf("tray open dashboard: launch failed: %v", err)
		return
	}
	_ = cmd.Process.Release()
}
