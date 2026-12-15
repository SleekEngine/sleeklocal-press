//go:build windows

package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/SleekEngine/sleeklocal-press/internal/caddy"
	"github.com/SleekEngine/sleeklocal-press/internal/config"
	"github.com/SleekEngine/sleeklocal-press/internal/domains"
	"github.com/SleekEngine/sleeklocal-press/internal/ipc"
	"github.com/SleekEngine/sleeklocal-press/internal/sites"
	"github.com/SleekEngine/sleeklocal-press/internal/state"
)

func (d *DaemonServer) rpcSiteImportLocalWP(ctx context.Context, callerPID uint32, rawParams json.RawMessage) (any, error) {
	var p ipc.SiteImportLocalWPParams
	if err := json.Unmarshal(rawParams, &p); err != nil || strings.TrimSpace(p.Folder) == "" {
		return nil, ipc.NewError(ipc.CodeInvalidArgument, "Missing LocalWP folder path.", "Usage: slpress import-localwp <folder> [--slug <slug>]", false)
	}
	targetSlug := strings.TrimSpace(p.Slug)
	if targetSlug == "" {
		targetSlug = sites.DeriveSlugFromFolder(p.Folder)
	}
	if err := config.ValidateSlug(targetSlug); err != nil {
		return nil, err
	}
	p.Slug = targetSlug

	if p.Async {
		return d.startAsyncJob("site_import_localwp", p.Slug, "importing_localwp", func(jctx context.Context, setStage func(string, int)) (any, error) {
			return d.executeImportLocalWP(jctx, callerPID, p, setStage)
		})
	}
	return d.executeImportLocalWP(ctx, callerPID, p, nil)
}

func (d *DaemonServer) executeImportLocalWP(
	ctx context.Context,
	callerPID uint32,
	p ipc.SiteImportLocalWPParams,
	setStage func(string, int),
) (ipc.SiteImportLocalWPResult, error) {
	startT := time.Now()
	d.reconcileManifests(ctx)
	if _, err := d.store.GetSite(ctx, p.Slug); err == nil {
		return ipc.SiteImportLocalWPResult{}, ipc.NewError(
			ipc.CodeInvalidArgument,
			fmt.Sprintf("Site %q already exists.", p.Slug),
			fmt.Sprintf("Choose another slug with `--slug <name>` or delete %q first.", p.Slug),
			false,
		)
	}

	slug := strings.TrimSpace(p.Slug)
	if slug == "" {
		slug = sites.DeriveSlugFromFolder(p.Folder)
	}
	reservedPort, err := d.reserveSitePort(ctx, slug)
	if err != nil {
		return ipc.SiteImportLocalWPResult{}, err
	}
	defer d.releaseReservedPort(reservedPort, slug)

	res, err := sites.ImportLocalWP(ctx, d.paths, d.cfg, d.mariadb, sites.ImportLocalWPOptions{
		Folder:     p.Folder,
		Slug:       slug,
		PHPVersion: p.PHPVersion,
		FixedPort:  reservedPort,
		ProgressFn: setStage,
	})
	if err != nil {
		d.stopIdleMariaDBIfUnused(ctx)
		return ipc.SiteImportLocalWPResult{}, err
	}

	rec := state.SiteRecord{
		Slug:         res.Manifest.Slug,
		Port:         res.Manifest.Port,
		Domain:       res.Manifest.Domain,
		HTTPSEnabled: res.Manifest.HTTPSEnabled,
		HTTPSPort:    res.Manifest.HTTPSPort,
		PHPVersion:   res.Manifest.PHPVersion,
		DBMode:       res.Manifest.DBMode,
		DBVersion:    res.Manifest.DBVersion,
		Protected:    false,
		Status:       "stopped",
		CreatedAt:    res.Manifest.CreatedAt,
		UpdatedAt:    res.Manifest.UpdatedAt,
	}
	if err := d.store.UpsertSite(ctx, rec); err != nil {
		// Roll back created files/DB if state.db registration fails.
		if mPort, _, _, mErr := d.mariadb.EnsureRunning(context.Background(), res.Manifest.DBVersion); mErr == nil {
			if rootPW, rErr := d.mariadb.RootPassword(); rErr == nil {
				_ = sites.DropMariaDBSite(context.Background(), d.paths, res.Manifest.DBVersion, mPort, rootPW, res.Manifest.Slug)
			}
		}
		_ = sites.SafeRemoveSiteDir(res.SitePaths.Root)
		d.stopIdleMariaDBIfUnused(ctx)
		return ipc.SiteImportLocalWPResult{}, err
	}

	warnings := append([]string(nil), res.Warnings...)
	if !p.PortOnly {
		domRes, domErr := d.switchSiteDomain(ctx, callerPID, rec, "https", p.TLD, false, false, false)
		if domErr == nil {
			if domRes.CAWarning != "" {
				warnings = append(warnings, domRes.CAWarning)
			}
			if updatedRec, gErr := d.store.GetSite(ctx, rec.Slug); gErr == nil {
				rec = updatedRec
			}
		} else {
			warnings = append(warnings, fmt.Sprintf("Imported in localhost port mode (%s); local HTTPS skipped: %s", siteURL(rec), ipc.AsAPIError(domErr).Message))
		}
	}

	status := "stopped"
	if !p.NoStart {
		lk, lkErr := sites.AcquireSiteLock(ctx, rec.Slug, res.SitePaths.LockFile, "slpress import-localwp "+rec.Slug, callerPID, sites.DefaultSiteLockTimeout)
		if lkErr == nil {
			startRes, startErr := d.startSiteLocked(ctx, callerPID, rec, startT)
			_ = lk.Release()
			if startErr == nil {
				status = startRes.Status
				if rec.HTTPSEnabled {
					trusted, tWarn := domains.TrustLocalCA(ctx, d.paths)
					d.invalidateCATrustCache()
					if !trusted && tWarn != "" {
						warnings = append(warnings, tWarn)
					}
				}
			} else {
				warnings = append(warnings, fmt.Sprintf("Site imported cleanly but auto-start failed: %s", ipc.AsAPIError(startErr).Message))
			}
		}
	} else {
		d.stopIdleMariaDBIfUnused(ctx)
	}

	_ = d.audit.Log("site.import_localwp", callerPID, rec.Slug, fmt.Sprintf("src=%s sql_source=%s old_url=%s new_url=%s", res.SourceFolder, res.SQLSource, res.OldURL, siteURL(rec)))

	return ipc.SiteImportLocalWPResult{
		Slug:            rec.Slug,
		URL:             siteURL(rec),
		Port:            rec.Port,
		HTTPSEnabled:    rec.HTTPSEnabled,
		Status:          status,
		PHPVersion:      rec.PHPVersion,
		DBMode:          rec.DBMode,
		DBVersion:       rec.DBVersion,
		WPVersion:       res.Manifest.WPVersion,
		SourceFolder:    res.SourceFolder,
		SQLSource:       res.SQLSource,
		SQLFiles:        res.SQLFiles,
		OldURL:          res.OldURL,
		StaleSQLWarning: res.StaleSQLWarning,
		Warnings:        warnings,
		URLReplacePass:  len(res.URLReplace.Passes),
		DiviCacheClear:  res.URLReplace.DiviCacheCleared,
		DurationMs:      time.Since(startT).Milliseconds(),
	}, nil
}

func (d *DaemonServer) rpcSiteExport(ctx context.Context, callerPID uint32, rawParams json.RawMessage) (any, error) {
	var p ipc.SiteExportParams
	if err := json.Unmarshal(rawParams, &p); err != nil || strings.TrimSpace(p.Slug) == "" {
		return nil, ipc.NewError(ipc.CodeInvalidArgument, "Missing site slug.", "Usage: slpress export <slug> [--out file.zip]", false)
	}
	if err := config.ValidateSlug(p.Slug); err != nil {
		return nil, err
	}
	if strings.TrimSpace(p.OutPath) != "" {
		validOut, vErr := config.ValidateExportOutputPath(p.OutPath, p.Slug)
		if vErr != nil {
			return nil, vErr
		}
		p.OutPath = validOut
	}
	if p.Async {
		return d.startAsyncJob("site_export", p.Slug, "exporting_site", func(jctx context.Context, setStage func(string, int)) (any, error) {
			return d.executeSiteExport(jctx, callerPID, p, setStage)
		})
	}
	return d.executeSiteExport(ctx, callerPID, p, nil)
}

func (d *DaemonServer) executeSiteExport(
	ctx context.Context,
	callerPID uint32,
	p ipc.SiteExportParams,
	setStage func(string, int),
) (ipc.SiteExportResult, error) {
	startT := time.Now()
	d.reconcileManifests(ctx)
	rec, err := d.store.GetSite(ctx, p.Slug)
	if errors.Is(err, state.ErrSiteNotFound) {
		return ipc.SiteExportResult{}, ipc.NewError(ipc.CodeSiteNotFound, fmt.Sprintf("Site %q not found.", p.Slug), "Run `slpress list` to see available sites.", false)
	}
	if err != nil {
		return ipc.SiteExportResult{}, err
	}

	sp := d.paths.SitePathsFor(rec.Slug)
	lk, err := sites.AcquireSiteLock(ctx, rec.Slug, sp.LockFile, "slpress export "+rec.Slug, callerPID, sites.DefaultSiteLockTimeout)
	if err != nil {
		return ipc.SiteExportResult{}, err
	}
	defer lk.Release()

	manifest, err := config.LoadSiteManifest(sp.ManifestFile)
	if err != nil {
		return ipc.SiteExportResult{}, err
	}

	res, err := sites.ExportSite(ctx, d.paths, d.mariadb, manifest, sp, sites.ExportOptions{
		OutPath:    p.OutPath,
		Kind:       "site_export",
		Sanitize:   false,
		ProgressFn: setStage,
	})
	d.stopIdleMariaDBIfUnused(ctx)
	if err != nil {
		return ipc.SiteExportResult{}, err
	}

	mounts := make([]ipc.ExportMountSummary, 0, len(res.Metadata.Mounts))
	for _, m := range res.Metadata.Mounts {
		mounts = append(mounts, ipc.ExportMountSummary{
			Name:      m.Name,
			Type:      m.Type,
			SourceDir: m.SourceDir,
			RelTarget: m.RelTarget,
		})
	}
	_ = d.audit.Log("site.export", callerPID, rec.Slug, fmt.Sprintf("zip=%s bytes=%d skipped_junctions=%d skipped_mu=%d", res.ZipPath, res.SizeBytes, res.SkippedJunctions, res.SkippedSleekMUPlugins))

	return ipc.SiteExportResult{
		SourceSlug:            rec.Slug,
		ZipPath:               res.ZipPath,
		SizeBytes:             res.SizeBytes,
		FilesCount:            res.FilesCount,
		SkippedJunctions:      res.SkippedJunctions,
		SkippedSleekMUPlugins: res.SkippedSleekMUPlugins,
		Mounts:                mounts,
		DurationMs:            time.Since(startT).Milliseconds(),
	}, nil
}

func (d *DaemonServer) rpcSiteImport(ctx context.Context, callerPID uint32, rawParams json.RawMessage) (any, error) {
	var p ipc.SiteImportParams
	if err := json.Unmarshal(rawParams, &p); err != nil || strings.TrimSpace(p.ZipPath) == "" || strings.TrimSpace(p.Slug) == "" {
		return nil, ipc.NewError(ipc.CodeInvalidArgument, "Missing archive path or target slug.", "Usage: slpress import <file.zip> <new-slug>", false)
	}
	if err := config.ValidateSlug(p.Slug); err != nil {
		return nil, err
	}
	if p.Async {
		return d.startAsyncJob("site_import", p.Slug, "importing_archive", func(jctx context.Context, setStage func(string, int)) (any, error) {
			return d.executeSiteImportArchive(jctx, callerPID, p, "", setStage)
		})
	}
	return d.executeSiteImportArchive(ctx, callerPID, p, "", nil)
}

func (d *DaemonServer) executeSiteImportArchive(
	ctx context.Context,
	callerPID uint32,
	p ipc.SiteImportParams,
	blueprintName string,
	setStage func(string, int),
) (ipc.SiteImportResult, error) {
	startT := time.Now()
	d.reconcileManifests(ctx)
	if _, err := d.store.GetSite(ctx, p.Slug); err == nil {
		return ipc.SiteImportResult{}, ipc.NewError(
			ipc.CodeInvalidArgument,
			fmt.Sprintf("Site %q already exists.", p.Slug),
			fmt.Sprintf("Choose another slug or delete %q first.", p.Slug),
			false,
		)
	}

	reservedPort, err := d.reserveSitePort(ctx, p.Slug)
	if err != nil {
		return ipc.SiteImportResult{}, err
	}
	defer d.releaseReservedPort(reservedPort, p.Slug)

	res, err := sites.ImportSiteArchive(ctx, d.paths, d.cfg, d.mariadb, sites.ImportArchiveOptions{
		ZipPath:       p.ZipPath,
		Slug:          p.Slug,
		PHPVersion:    p.PHPVersion,
		DBMode:        p.DBMode,
		BlueprintName: blueprintName,
		FixedPort:     reservedPort,
		ProgressFn:    setStage,
	})
	if err != nil {
		d.stopIdleMariaDBIfUnused(ctx)
		return ipc.SiteImportResult{}, err
	}

	rec := state.SiteRecord{
		Slug:         res.Manifest.Slug,
		Port:         res.Manifest.Port,
		Domain:       res.Manifest.Domain,
		HTTPSEnabled: res.Manifest.HTTPSEnabled,
		HTTPSPort:    res.Manifest.HTTPSPort,
		PHPVersion:   res.Manifest.PHPVersion,
		DBMode:       res.Manifest.DBMode,
		DBVersion:    res.Manifest.DBVersion,
		Protected:    false,
		Status:       "stopped",
		CreatedAt:    res.Manifest.CreatedAt,
		UpdatedAt:    res.Manifest.UpdatedAt,
	}
	if err := d.store.UpsertSite(ctx, rec); err != nil {
		_ = sites.SafeRemoveSiteDir(res.SitePaths.Root)
		d.stopIdleMariaDBIfUnused(ctx)
		return ipc.SiteImportResult{}, err
	}

	var (
		caWarning string
		warnings  []string
	)
	if !p.PortOnly {
		domRes, domErr := d.switchSiteDomain(ctx, callerPID, rec, "https", p.TLD, false, false, false)
		if domErr != nil {
			warnings = append(warnings, fmt.Sprintf("Imported in localhost port mode; local HTTPS skipped (%s). You can enable https://%s.test anytime from site Overview.", ipc.AsAPIError(domErr).Message, rec.Slug))
		} else {
			if domRes.CAWarning != "" {
				caWarning = domRes.CAWarning
			}
			warnings = append(warnings, domRes.Warnings...)
			if updatedRec, gErr := d.store.GetSite(ctx, rec.Slug); gErr == nil {
				rec = updatedRec
			}
		}
	}

	status := "stopped"
	if !p.NoStart {
		lk, lkErr := sites.AcquireSiteLock(ctx, rec.Slug, res.SitePaths.LockFile, "slpress import "+rec.Slug, callerPID, sites.DefaultSiteLockTimeout)
		if lkErr == nil {
			startRes, startErr := d.startSiteLocked(ctx, callerPID, rec, startT)
			_ = lk.Release()
			if startErr == nil {
				status = startRes.Status
				if rec.HTTPSEnabled {
					trusted, tWarn := domains.TrustLocalCA(ctx, d.paths)
					d.invalidateCATrustCache()
					if !trusted && tWarn != "" {
						warnings = append(warnings, tWarn)
					}
				}
			}
		}
	} else {
		d.stopIdleMariaDBIfUnused(ctx)
	}

	skippedMounts := make([]ipc.ExportMountSummary, 0, len(res.SkippedMounts))
	for _, m := range res.SkippedMounts {
		skippedMounts = append(skippedMounts, ipc.ExportMountSummary{
			Name:      m.Name,
			Type:      m.Type,
			SourceDir: m.SourceDir,
			RelTarget: m.RelTarget,
		})
	}

	_ = d.audit.Log("site.import", callerPID, rec.Slug, fmt.Sprintf("kind=%s blueprint=%s url=%s", res.SourceKind, blueprintName, siteURL(rec)))

	return ipc.SiteImportResult{
		Slug:           rec.Slug,
		URL:            siteURL(rec),
		Port:           rec.Port,
		HTTPSEnabled:   rec.HTTPSEnabled,
		Status:         status,
		PHPVersion:     rec.PHPVersion,
		DBMode:         rec.DBMode,
		DBVersion:      rec.DBVersion,
		WPVersion:      res.Manifest.WPVersion,
		SourceKind:     res.SourceKind,
		BlueprintName:  blueprintName,
		OldURL:         res.OldURL,
		URLReplacePass: len(res.URLReplace.Passes),
		DiviCacheClear: res.URLReplace.DiviCacheCleared,
		SkippedMounts:  skippedMounts,
		CAWarning:      caWarning,
		Warnings:       warnings,
		DurationMs:     time.Since(startT).Milliseconds(),
	}, nil
}

func (d *DaemonServer) rpcBlueprintList(ctx context.Context) (ipc.BlueprintListResult, error) {
	items, err := sites.ListBlueprints(d.paths)
	if err != nil {
		return ipc.BlueprintListResult{}, err
	}
	out := make([]ipc.BlueprintSummary, 0, len(items))
	for _, bp := range items {
		out = append(out, ipc.BlueprintSummary{
			Name:       bp.Name,
			ZipPath:    bp.ZipPath,
			SizeBytes:  bp.SizeBytes,
			CreatedAt:  bp.CreatedAt,
			SourceSlug: bp.SourceSlug,
			PHPVersion: bp.PHPVersion,
			DBMode:     bp.DBMode,
			WPVersion:  bp.WPVersion,
			Sanitized:  bp.Sanitized,
		})
	}
	return ipc.BlueprintListResult{
		Count:      len(out),
		Blueprints: out,
	}, nil
}

func (d *DaemonServer) rpcBlueprintSave(ctx context.Context, callerPID uint32, rawParams json.RawMessage) (any, error) {
	var p ipc.BlueprintSaveParams
	if err := json.Unmarshal(rawParams, &p); err != nil || strings.TrimSpace(p.Slug) == "" || strings.TrimSpace(p.Name) == "" {
		return nil, ipc.NewError(ipc.CodeInvalidArgument, "Missing slug or blueprint name.", "Usage: slpress blueprint save <slug> <name> [--sanitize]", false)
	}
	if err := config.ValidateSlug(p.Slug); err != nil {
		return nil, err
	}
	if err := sites.ValidateBlueprintName(p.Name); err != nil {
		return nil, err
	}
	if p.Async {
		return d.startAsyncJob("blueprint_save", p.Slug, "saving_blueprint", func(jctx context.Context, setStage func(string, int)) (any, error) {
			return d.executeBlueprintSave(jctx, callerPID, p, setStage)
		})
	}
	return d.executeBlueprintSave(ctx, callerPID, p, nil)
}

func (d *DaemonServer) executeBlueprintSave(
	ctx context.Context,
	callerPID uint32,
	p ipc.BlueprintSaveParams,
	setStage func(string, int),
) (ipc.BlueprintSaveResult, error) {
	startT := time.Now()
	d.reconcileManifests(ctx)
	rec, err := d.store.GetSite(ctx, p.Slug)
	if errors.Is(err, state.ErrSiteNotFound) {
		return ipc.BlueprintSaveResult{}, ipc.NewError(ipc.CodeSiteNotFound, fmt.Sprintf("Site %q not found.", p.Slug), "Run `slpress list` to see available sites.", false)
	}
	if err != nil {
		return ipc.BlueprintSaveResult{}, err
	}

	sp := d.paths.SitePathsFor(rec.Slug)
	lk, err := sites.AcquireSiteLock(ctx, rec.Slug, sp.LockFile, "slpress blueprint save "+rec.Slug, callerPID, sites.DefaultSiteLockTimeout)
	if err != nil {
		return ipc.BlueprintSaveResult{}, err
	}
	defer lk.Release()

	manifest, err := config.LoadSiteManifest(sp.ManifestFile)
	if err != nil {
		return ipc.BlueprintSaveResult{}, err
	}

	res, err := sites.ExportSite(ctx, d.paths, d.mariadb, manifest, sp, sites.ExportOptions{
		Kind:          "blueprint",
		BlueprintName: p.Name,
		Sanitize:      p.Sanitize,
		ProgressFn:    setStage,
	})
	d.stopIdleMariaDBIfUnused(ctx)
	if err != nil {
		return ipc.BlueprintSaveResult{}, err
	}

	var san *ipc.BlueprintSanitizeSummary
	if res.SanitizeSummary != nil {
		san = &ipc.BlueprintSanitizeSummary{
			RemovedNonAdminUsers: res.SanitizeSummary.RemovedNonAdminUsers,
			StrippedWCOrders:     res.SanitizeSummary.StrippedWCOrders,
			StrippedWCSessions:   res.SanitizeSummary.StrippedWCSessions,
			AnonymizedEmails:     res.SanitizeSummary.AnonymizedEmails,
			AdminPasswordReset:   res.SanitizeSummary.AdminPasswordReset,
		}
	}
	_ = d.audit.Log("blueprint.save", callerPID, rec.Slug, fmt.Sprintf("name=%s sanitized=%v bytes=%d", p.Name, p.Sanitize, res.SizeBytes))

	return ipc.BlueprintSaveResult{
		Name:                  p.Name,
		SourceSlug:            rec.Slug,
		ZipPath:               res.ZipPath,
		SizeBytes:             res.SizeBytes,
		FilesCount:            res.FilesCount,
		SkippedJunctions:      res.SkippedJunctions,
		SkippedSleekMUPlugins: res.SkippedSleekMUPlugins,
		Sanitized:             res.Sanitized,
		SanitizeSummary:       san,
		DevAdminPassword:      res.DevAdminPassword,
		DurationMs:            time.Since(startT).Milliseconds(),
	}, nil
}

func (d *DaemonServer) rpcBlueprintDelete(ctx context.Context, callerPID uint32, rawParams json.RawMessage) (ipc.BlueprintDeleteResult, error) {
	var p ipc.BlueprintDeleteParams
	if err := json.Unmarshal(rawParams, &p); err != nil || strings.TrimSpace(p.Name) == "" {
		return ipc.BlueprintDeleteResult{}, ipc.NewError(ipc.CodeInvalidArgument, "Missing blueprint name.", "Usage: slpress blueprint delete <name>", false)
	}
	zipPath, freed, err := sites.DeleteBlueprint(d.paths, p.Name)
	if err != nil {
		return ipc.BlueprintDeleteResult{}, err
	}
	_ = d.audit.Log("blueprint.delete", callerPID, "", fmt.Sprintf("name=%s freed=%d", p.Name, freed))
	return ipc.BlueprintDeleteResult{
		Name:       p.Name,
		Deleted:    true,
		FreedBytes: freed,
		ZipPath:    zipPath,
	}, nil
}

func (d *DaemonServer) rpcSiteShare(ctx context.Context, callerPID uint32, rawParams json.RawMessage) (ipc.SiteShareResult, error) {
	var p ipc.SiteShareParams
	if err := json.Unmarshal(rawParams, &p); err != nil || strings.TrimSpace(p.Slug) == "" {
		return ipc.SiteShareResult{}, ipc.NewError(ipc.CodeInvalidArgument, "Missing site slug.", "Usage: slpress share <slug> start [--ttl 2h] [--no-auth] | stop", false)
	}
	if err := config.ValidateSlug(p.Slug); err != nil {
		return ipc.SiteShareResult{}, err
	}
	action := strings.ToLower(strings.TrimSpace(p.Action))
	if action == "" {
		action = "status"
	}

	d.reconcileManifests(ctx)
	rec, err := d.store.GetSite(ctx, p.Slug)
	if errors.Is(err, state.ErrSiteNotFound) {
		return ipc.SiteShareResult{}, ipc.NewError(ipc.CodeSiteNotFound, fmt.Sprintf("Site %q not found.", p.Slug), "Run `slpress list` to see available sites.", false)
	}
	if err != nil {
		return ipc.SiteShareResult{}, err
	}

	switch action {
	case "status":
		d.mu.Lock()
		sess, ok := d.previewSessions[rec.Slug]
		d.mu.Unlock()
		if !ok || sess == nil {
			return ipc.SiteShareResult{Slug: rec.Slug, Action: "status", Active: false}, nil
		}
		var pid uint32
		if sess.Proc != nil {
			pid = sess.Proc.PID()
		}
		return ipc.SiteShareResult{
			Slug:               rec.Slug,
			Action:             "status",
			Active:             true,
			PublicURL:          sess.PublicURL,
			PreviewListenerURL: fmt.Sprintf("http://127.0.0.1:%d", sess.PreviewPort),
			PreviewPort:        sess.PreviewPort,
			AuthEnabled:        sess.AuthEnabled,
			AuthUsername:       sess.AuthUser,
			ExpiresAt:          sess.ExpiresAt.UTC().Format(time.RFC3339),
			TTLSeconds:         int64(time.Until(sess.ExpiresAt).Seconds()),
			LogPath:            sess.LogPath,
			CloudflaredPID:     pid,
		}, nil

	case "stop":
		stopped := d.stopPreviewSession(ctx, rec.Slug, callerPID, "user_stop")
		msg := "Preview tunnel stopped."
		if !stopped {
			msg = "No active preview tunnel for this site."
		}
		return ipc.SiteShareResult{
			Slug:    rec.Slug,
			Action:  "stop",
			Active:  false,
			Message: msg,
		}, nil

	case "start":
		// HARD SECURITY RULE: Refused fail-closed on protected=true sites!
		if rec.Protected {
			return ipc.SiteShareResult{}, ipc.NewError(
				ipc.CodeProtectedSiteBlocked,
				fmt.Sprintf("Site %q is protected; preview sharing is refused fail-closed.", rec.Slug),
				fmt.Sprintf("Unlock only if intentional with interactive `slpress protect %s off`.", rec.Slug),
				false,
			)
		}

		ttl := sites.DefaultPreviewTTL
		if strings.TrimSpace(p.TTL) != "" {
			parsed, pErr := time.ParseDuration(strings.TrimSpace(p.TTL))
			if pErr != nil || parsed <= 0 || parsed > sites.MaxPreviewTTL {
				return ipc.SiteShareResult{}, ipc.NewError(
					ipc.CodeInvalidArgument,
					fmt.Sprintf("Invalid --ttl %q (must be between 1s and 24h, e.g. 2h or 30m).", p.TTL),
					"Example: `slpress share mysite start --ttl 2h`",
					false,
				)
			}
			ttl = parsed
		}

		sp := d.paths.SitePathsFor(rec.Slug)
		manifest, err := config.LoadSiteManifest(sp.ManifestFile)
		if err != nil {
			return ipc.SiteShareResult{}, err
		}

		// Ensure the site itself is running so its PHP-CGI pool is ready.
		d.mu.Lock()
		rs, running := d.runningSites[rec.Slug]
		d.mu.Unlock()
		if !running || rs == nil {
			lk, lkErr := sites.AcquireSiteLock(ctx, rec.Slug, sp.LockFile, "slpress share "+rec.Slug, callerPID, sites.DefaultSiteLockTimeout)
			if lkErr != nil {
				return ipc.SiteShareResult{}, lkErr
			}
			_, sErr := d.startSiteLocked(ctx, callerPID, rec, time.Now())
			_ = lk.Release()
			if sErr != nil {
				return ipc.SiteShareResult{}, sErr
			}
			d.mu.Lock()
			rs = d.runningSites[rec.Slug]
			d.mu.Unlock()
		}
		if rs == nil {
			return ipc.SiteShareResult{}, ipc.NewError(ipc.CodeInternalError, "Site PHP pool unavailable for preview.", "Start the site first and retry.", true)
		}

		// Require explicit human confirmation before disabling HTTP Basic Auth (--no-auth).
		if p.NoAuth && !p.ConfirmNoAuth {
			return ipc.SiteShareResult{}, ipc.NewError(
				ipc.CodeHumanConfirmRequired,
				"Starting a public preview tunnel with --no-auth (no password) exposes the site to anyone on the internet and requires explicit human confirmation.",
				fmt.Sprintf("Run `slpress share %s start --no-auth` in an interactive terminal or confirm in SleekLocal Press Desktop, or omit --no-auth to keep default HTTP Basic Auth.", rec.Slug),
				false,
			)
		}

		// Check for customer/order data -> require interactive human confirmation!
		custRep := sites.DetectCustomerData(ctx, d.paths, d.mariadb, manifest, sp)
		if custRep.HasCustomerData && !p.ConfirmCustomerData {
			return ipc.SiteShareResult{}, ipc.NewError(
				ipc.CodeHumanConfirmRequired,
				custRep.Summary+" Sharing publicly requires explicit human confirmation.",
				fmt.Sprintf("Run `slpress share %s start` in an interactive terminal and confirm, or sanitize into a blueprint first.", rec.Slug),
				false,
			)
		}

		// Tear down any existing preview session for this slug cleanly first.
		d.stopPreviewSession(ctx, rec.Slug, callerPID, "restart")

		// Ensure host-gated MU-plugins (including sleek-preview-proxy.php) are installed.
		if err := sites.InstallMUPlugins(sp); err != nil {
			return ipc.SiteShareResult{}, err
		}

		// Ensure cloudflared runtime is downloaded & verified on demand (0 bytes until first use).
		cfRes, err := sites.EnsureCloudflared(ctx, d.paths)
		if err != nil {
			return ipc.SiteShareResult{}, err
		}

		// Allocate dedicated isolated preview port (19500-19999).
		d.mu.Lock()
		usedPreviewPorts := make(map[int]bool, len(d.previewSessions))
		for _, s := range d.previewSessions {
			usedPreviewPorts[s.PreviewPort] = true
		}
		d.mu.Unlock()
		previewPort, err := sites.AllocatePreviewPort(usedPreviewPorts)
		if err != nil {
			return ipc.SiteShareResult{}, err
		}

		var creds sites.PreviewCredentials
		authEnabled := !p.NoAuth
		if authEnabled {
			creds, err = sites.GeneratePreviewCredentials()
			if err != nil {
				return ipc.SiteShareResult{}, err
			}
		}

		expiresAt := time.Now().UTC().Add(ttl)
		// Write initial local preview state file before starting Caddy listener; updated once trycloudflare URL is known.
		previewListenerURL := fmt.Sprintf("http://127.0.0.1:%d", previewPort)
		if err := sites.CreatePreviewStateFile(sp, rec.Slug, previewListenerURL, expiresAt); err != nil {
			return ipc.SiteShareResult{}, err
		}

		// Mount dedicated isolated Caddy preview listener (NO Adminer, NO SLEEK_LOCAL_ONLY, xmlrpc 403, autologin 403).
		fcgiEnv := map[string]string{
			"SLEEK_HOST_KEY":           sp.HostKeyFile,
			"SLEEK_PREVIEW_STATE_FILE": sp.PreviewStateFile,
			"SLEEK_SMTP_PORT":          fmt.Sprintf("%d", d.smtpPort()),
			"SLEEK_DB_HOST":            fmt.Sprintf("127.0.0.1:%d", d.activeMariaDBPort()),
		}
		if d.smtpSrv != nil && d.smtpSrv.Running() {
			fcgiEnv["SLEEK_SMTP_ACTIVE"] = "1"
		}
		pRoute := caddy.PreviewRoute{
			Slug:             rec.Slug,
			Port:             previewPort,
			PublicDir:        sp.PublicDir,
			FastCGIUpstreams: rs.pool.Upstreams(),
			FastCGIEnv:       fcgiEnv,
			BasicAuthUser:    creds.Username,
			BasicAuthHash:    creds.BcryptHash,
		}
		if err := d.caddySvc.UpsertPreviewRoute(ctx, pRoute); err != nil {
			sites.RemovePreviewStateFile(sp)
			return ipc.SiteShareResult{}, err
		}

		// Launch cloudflared inside slpressd's Job Object pointing at the isolated preview listener.
		cfProc, cfLog, publicURL, logPath, cfErr := sites.StartCloudflaredTunnel(ctx, d.paths, d.job, cfRes.PrimaryBinary, rec.Slug, previewPort)
		if cfErr != nil {
			_ = d.caddySvc.RemovePreviewRoute(context.Background(), rec.Slug)
			sites.RemovePreviewStateFile(sp)
			return ipc.SiteShareResult{}, cfErr
		}

		// Update host-side HMAC preview state file with the real public https://*.trycloudflare.com URL.
		if err := sites.CreatePreviewStateFile(sp, rec.Slug, publicURL, expiresAt); err != nil {
			_ = cfProc.Terminate()
			_ = cfLog.Close()
			_ = d.caddySvc.RemovePreviewRoute(context.Background(), rec.Slug)
			sites.RemovePreviewStateFile(sp)
			return ipc.SiteShareResult{}, err
		}

		slugCopy := rec.Slug
		timer := time.AfterFunc(ttl, func() {
			d.stopPreviewSession(context.Background(), slugCopy, uint32(0), "ttl_expired")
		})

		sess := &sites.CloudflaredSession{
			Slug:        rec.Slug,
			PreviewPort: previewPort,
			PublicURL:   publicURL,
			LogPath:     logPath,
			Proc:        cfProc,
			LogFile:     cfLog,
			ExpiresAt:   expiresAt,
			AuthEnabled: authEnabled,
			AuthUser:    creds.Username,
			StopTimer:   timer,
		}
		d.mu.Lock()
		d.previewSessions[rec.Slug] = sess
		d.mu.Unlock()

		_ = d.audit.Log("site.share.start", callerPID, rec.Slug, fmt.Sprintf("url=%s preview_port=%d auth=%v ttl=%s", publicURL, previewPort, authEnabled, ttl))

		return ipc.SiteShareResult{
			Slug:                rec.Slug,
			Action:              "start",
			Active:              true,
			PublicURL:           publicURL,
			PreviewListenerURL:  previewListenerURL,
			PreviewPort:         previewPort,
			AuthEnabled:         authEnabled,
			AuthUsername:        creds.Username,
			AuthPassword:        creds.Password, // Displayed ONCE on start.
			ExpiresAt:           expiresAt.Format(time.RFC3339),
			TTLSeconds:          int64(ttl.Seconds()),
			LogPath:             logPath,
			CloudflaredPID:      cfProc.PID(),
			CustomerDataWarning: custRep.Summary,
		}, nil

	default:
		return ipc.SiteShareResult{}, ipc.NewError(
			ipc.CodeInvalidArgument,
			fmt.Sprintf("Invalid share action %q (expected start, stop, or status).", action),
			"Usage: slpress share <slug> start [--ttl 2h] [--no-auth] | stop",
			false,
		)
	}
}

func (d *DaemonServer) stopPreviewSession(ctx context.Context, slug string, callerPID uint32, reason string) bool {
	d.mu.Lock()
	sess, ok := d.previewSessions[slug]
	if ok {
		delete(d.previewSessions, slug)
	}
	d.mu.Unlock()

	sp := d.paths.SitePathsFor(slug)
	sites.RemovePreviewStateFile(sp)

	if !ok || sess == nil {
		return false
	}
	if sess.StopTimer != nil {
		sess.StopTimer.Stop()
	}
	if sess.Proc != nil {
		_ = sess.Proc.Terminate()
	}
	if sess.LogFile != nil {
		_ = sess.LogFile.Close()
	}
	_ = d.caddySvc.RemovePreviewRoute(ctx, slug)
	_ = d.audit.Log("site.share.stop", callerPID, slug, fmt.Sprintf("reason=%s", reason))
	return true
}

func (d *DaemonServer) stopAllPreviewSessions(ctx context.Context) {
	d.mu.Lock()
	slugs := make([]string, 0, len(d.previewSessions))
	for s := range d.previewSessions {
		slugs = append(slugs, s)
	}
	d.mu.Unlock()
	for _, s := range slugs {
		d.stopPreviewSession(ctx, s, 0, "daemon_shutdown")
	}
}
