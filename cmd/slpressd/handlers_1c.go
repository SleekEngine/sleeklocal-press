//go:build windows

package main

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"math/big"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	sleeklocal "github.com/SleekEngine/sleeklocal-press"
	"github.com/SleekEngine/sleeklocal-press/internal/caddy"
	"github.com/SleekEngine/sleeklocal-press/internal/config"
	"github.com/SleekEngine/sleeklocal-press/internal/domains"
	"github.com/SleekEngine/sleeklocal-press/internal/gc"
	"github.com/SleekEngine/sleeklocal-press/internal/ipc"
	"github.com/SleekEngine/sleeklocal-press/internal/runtimes"
	"github.com/SleekEngine/sleeklocal-press/internal/sites"
	"github.com/SleekEngine/sleeklocal-press/internal/snapshot"
	"github.com/SleekEngine/sleeklocal-press/internal/state"
	"github.com/SleekEngine/sleeklocal-press/internal/supervisor"
	"github.com/SleekEngine/sleeklocal-press/internal/tray"
)

func (d *DaemonServer) getSiteOrNotFound(ctx context.Context, slug string) (state.SiteRecord, error) {
	if err := config.ValidateSlug(slug); err != nil {
		return state.SiteRecord{}, err
	}
	d.reconcileManifests(ctx)
	rec, err := d.store.GetSite(ctx, slug)
	if errors.Is(err, state.ErrSiteNotFound) {
		return state.SiteRecord{}, ipc.NewError(
			ipc.CodeSiteNotFound,
			fmt.Sprintf("Site %q not found.", slug),
			"Run `slpress list` to see available sites.",
			false,
		)
	}
	return rec, err
}

func requireUnprotected(rec state.SiteRecord, opName string) error {
	if rec.Protected {
		return ipc.NewError(
			ipc.CodeProtectedSiteBlocked,
			fmt.Sprintf("Site %q is protected; %s is refused.", rec.Slug, opName),
			fmt.Sprintf("Unlock manually with `slpress protect %s off` in an interactive terminal first.", rec.Slug),
			false,
		)
	}
	return nil
}

// --- Domain & Port Switching (with Auto-Snapshot + 3-Pass ReplaceSiteURL) ---

func (d *DaemonServer) rpcSiteDomain(ctx context.Context, callerPID uint32, rawParams json.RawMessage) (ipc.SiteDomainResult, error) {
	var p ipc.SiteDomainParams
	if err := json.Unmarshal(rawParams, &p); err != nil || strings.TrimSpace(p.Slug) == "" {
		return ipc.SiteDomainResult{}, ipc.NewError(ipc.CodeInvalidArgument, "Missing domain parameters.", "Usage: slpress domain <slug> --https|--port [--tld test|local]", false)
	}
	rec, err := d.getSiteOrNotFound(ctx, p.Slug)
	if err != nil {
		return ipc.SiteDomainResult{}, err
	}
	if err := requireUnprotected(rec, "domain switching"); err != nil {
		return ipc.SiteDomainResult{}, err
	}
	return d.switchSiteDomain(ctx, callerPID, rec, p.Mode, p.TLD, p.SkipHosts, p.SkipCA, true)
}

func (d *DaemonServer) switchSiteDomain(
	ctx context.Context,
	callerPID uint32,
	rec state.SiteRecord,
	mode string,
	tld string,
	skipHosts bool,
	skipCA bool,
	takeAutoSnap bool,
) (ipc.SiteDomainResult, error) {
	startT := time.Now()
	mode = strings.ToLower(strings.TrimSpace(mode))
	if mode != "https" && mode != "port" {
		return ipc.SiteDomainResult{}, ipc.NewError(ipc.CodeInvalidArgument, fmt.Sprintf("Invalid domain mode %q (expected https or port).", mode), "Usage: slpress domain <slug> --https|--port", false)
	}

	sp := d.paths.SitePathsFor(rec.Slug)
	lk, err := sites.AcquireSiteLock(ctx, rec.Slug, sp.LockFile, "slpress domain "+rec.Slug, callerPID, sites.DefaultSiteLockTimeout)
	if err != nil {
		return ipc.SiteDomainResult{}, err
	}
	defer lk.Release()

	manifest, err := config.LoadSiteManifest(sp.ManifestFile)
	if err != nil {
		return ipc.SiteDomainResult{}, err
	}

	oldURL := manifest.URL()
	oldDomain := manifest.Domain
	var warnings []string

	var (
		newDomain    string
		newHTTPS     bool
		newHTTPSPort int
		hostsUpdated bool
		caTrusted    bool
		caWarning    string
	)

	if mode == "https" {
		dom, err := domains.BuildPrettyDomain(rec.Slug, tld)
		if err != nil {
			return ipc.SiteDomainResult{}, err
		}
		hp := manifest.HTTPSPort
		if hp <= 0 {
			chosen, fbNote, pErr := domains.ChooseHTTPSPort(d.caddySvc.OwnsHTTPSPort(443))
			if pErr != nil {
				return ipc.SiteDomainResult{}, pErr
			}
			hp = chosen
			if fbNote != "" {
				warnings = append(warnings, fbNote)
			}
		}
		newDomain = dom
		newHTTPS = true
		newHTTPSPort = hp

		if !skipHosts {
			if hErr := domains.UpdateHostsEntry(domains.DefaultWindowsHostsPath, newDomain, true, d.paths.TmpDir, true); hErr != nil {
				return ipc.SiteDomainResult{}, hErr
			}
			hostsUpdated = true
			if oldDomain != "" && oldDomain != newDomain {
				_ = domains.UpdateHostsEntry(domains.DefaultWindowsHostsPath, oldDomain, false, d.paths.TmpDir, false)
			}
		}
		caWarning = domains.ConsumeOneTimeCAWarning(d.paths)
	} else {
		newDomain = ""
		newHTTPS = false
		newHTTPSPort = 0
		if !skipHosts && oldDomain != "" {
			if hErr := domains.UpdateHostsEntry(domains.DefaultWindowsHostsPath, oldDomain, false, d.paths.TmpDir, true); hErr != nil {
				warnings = append(warnings, fmt.Sprintf("Could not remove %s from hosts: %v", oldDomain, hErr))
			} else {
				hostsUpdated = true
			}
		}
	}

	// Ensure MariaDB running for snapshot + 3-pass ReplaceSiteURL if needed.
	mPort := 0
	if strings.EqualFold(manifest.DBMode, "mariadb") {
		mp, _, _, dbErr := d.mariadb.EnsureRunning(ctx, manifest.DBVersion)
		if dbErr != nil {
			return ipc.SiteDomainResult{}, dbErr
		}
		mPort = mp
		defer d.stopIdleMariaDBIfUnused(context.Background())
	}

	autoSnapID := ""
	if takeAutoSnap {
		if meta, sErr := snapshot.Save(ctx, d.paths, manifest, sp, mPort, "auto-domain-"+mode, "auto", false); sErr == nil {
			autoSnapID = meta.ID
			d.invalidateSnapshotCache(rec.Slug)
		}
	}

	manifest.Domain = newDomain
	manifest.HTTPSEnabled = newHTTPS
	manifest.HTTPSPort = newHTTPSPort
	manifest.UpdatedAt = time.Now().UTC().Format(time.RFC3339)
	newURL := manifest.URL()

	repRes, err := sites.ReplaceSiteURL(ctx, d.paths, manifest, sp, oldURL, newURL)
	if err != nil {
		return ipc.SiteDomainResult{}, err
	}

	if err := config.SaveSiteManifest(sp.ManifestFile, manifest); err != nil {
		return ipc.SiteDomainResult{}, err
	}
	rec.Domain = newDomain
	rec.HTTPSEnabled = newHTTPS
	rec.HTTPSPort = newHTTPSPort
	rec.UpdatedAt = manifest.UpdatedAt
	if err := d.store.UpsertSite(ctx, rec); err != nil {
		return ipc.SiteDomainResult{}, err
	}

	// Live-reload Caddy route if site is running.
	d.mu.Lock()
	rs, isRunning := d.runningSites[rec.Slug]
	d.mu.Unlock()
	if isRunning {
		if _, err := d.caddySvc.UpsertRoute(ctx, caddy.SiteRoute{
			Slug:             rec.Slug,
			Port:             rec.Port,
			Domain:           rec.Domain,
			HTTPSEnabled:     rec.HTTPSEnabled,
			HTTPSPort:        rec.HTTPSPort,
			PublicDir:        sp.PublicDir,
			FastCGIUpstreams: rs.pool.Upstreams(),
			FastCGIEnv:       d.siteFastCGIEnv(sp),
		}); err != nil {
			return ipc.SiteDomainResult{}, err
		}
		if newHTTPS && !skipCA {
			trusted, tWarn := domains.TrustLocalCA(ctx, d.paths)
			d.invalidateCATrustCache()
			caTrusted = trusted
			if tWarn != "" {
				warnings = append(warnings, tWarn)
			}
		}
	}
	// Instant SSL trust re-check on any domain/HTTPS toggle so UI never displays stale trust state.
	d.invalidateCATrustCache()
	if newHTTPS && !caTrusted {
		caTrusted = domains.IsLocalCATrusted(d.paths)
	}

	_ = d.audit.Log("site.domain", callerPID, rec.Slug, fmt.Sprintf("old=%s new=%s https=%v https_port=%d", oldURL, newURL, newHTTPS, newHTTPSPort))
	return ipc.SiteDomainResult{
		Slug:             rec.Slug,
		OldURL:           oldURL,
		NewURL:           newURL,
		Domain:           newDomain,
		HTTPSEnabled:     newHTTPS,
		HTTPSPort:        newHTTPSPort,
		Port:             rec.Port,
		AutoSnapshotID:   autoSnapID,
		PassesRun:        len(repRes.Passes),
		DiviCacheCleared: repRes.DiviCacheCleared,
		ElementorFlushed: repRes.ElementorFlushed,
		HostsUpdated:     hostsUpdated,
		CATrusted:        caTrusted,
		CAWarning:        caWarning,
		Warnings:         warnings,
		DurationMs:       time.Since(startT).Milliseconds(),
	}, nil
}

func (d *DaemonServer) rpcSitePort(ctx context.Context, callerPID uint32, rawParams json.RawMessage) (any, error) {
	startT := time.Now()
	var p ipc.SitePortParams
	if err := json.Unmarshal(rawParams, &p); err != nil || strings.TrimSpace(p.Slug) == "" || strings.TrimSpace(p.NewPort) == "" {
		return nil, ipc.NewError(ipc.CodeInvalidArgument, "Missing port parameters.", "Usage: slpress port <slug> <new-port|auto>", false)
	}
	rec, err := d.getSiteOrNotFound(ctx, p.Slug)
	if err != nil {
		return nil, err
	}
	if err := requireUnprotected(rec, "port switching"); err != nil {
		return nil, err
	}
	if p.Async {
		return d.startAsyncJob("site_set_port", rec.Slug, "switching_port", func(jctx context.Context, _ func(string, int)) (any, error) {
			pSync := p
			pSync.Async = false
			raw, _ := json.Marshal(pSync)
			return d.rpcSitePort(jctx, callerPID, raw)
		})
	}

	allSites, err := d.store.ListSites(ctx)
	if err != nil {
		return ipc.SitePortResult{}, err
	}
	usedPorts := make(map[int]bool, len(allSites))
	for _, s := range allSites {
		if s.Slug != rec.Slug {
			usedPorts[s.Port] = true
		}
	}

	var newPort int
	if strings.EqualFold(strings.TrimSpace(p.NewPort), "auto") {
		usedPorts[rec.Port] = true // pick a genuinely different free port
		np, err := sites.AllocateSitePort(usedPorts)
		if err != nil {
			return ipc.SitePortResult{}, err
		}
		newPort = np
	} else {
		np, convErr := strconv.Atoi(strings.TrimSpace(p.NewPort))
		if convErr != nil || np < 1024 || np > 65535 {
			return ipc.SitePortResult{}, ipc.NewError(ipc.CodeInvalidArgument, fmt.Sprintf("Invalid port %q (expected 1024-65535 or auto).", p.NewPort), "Usage: slpress port <slug> <18000-18999|auto>", false)
		}
		if usedPorts[np] {
			return ipc.SitePortResult{}, ipc.NewError(ipc.CodePortInUse, fmt.Sprintf("Port %d is already assigned to another SleekLocal site.", np), fmt.Sprintf("Run `slpress port %s auto` to pick a free port.", rec.Slug), false)
		}
		if np != rec.Port && !supervisor.IsLocalPortFree(np) {
			owner := supervisor.DescribePortOwner(np)
			return ipc.SitePortResult{}, ipc.NewError(ipc.CodePortInUse, fmt.Sprintf("Port %d is used by %s.", np, owner), fmt.Sprintf("Run `slpress port %s auto` to move to a free port.", rec.Slug), false)
		}
		newPort = np
	}

	sp := d.paths.SitePathsFor(rec.Slug)
	lk, err := sites.AcquireSiteLock(ctx, rec.Slug, sp.LockFile, "slpress port "+rec.Slug, callerPID, sites.DefaultSiteLockTimeout)
	if err != nil {
		return ipc.SitePortResult{}, err
	}
	defer lk.Release()

	manifest, err := config.LoadSiteManifest(sp.ManifestFile)
	if err != nil {
		return ipc.SitePortResult{}, err
	}

	oldPort := manifest.Port
	oldURL := manifest.URL()
	if newPort == oldPort {
		return ipc.SitePortResult{
			Slug:       rec.Slug,
			OldPort:    oldPort,
			NewPort:    newPort,
			OldURL:     oldURL,
			NewURL:     oldURL,
			DurationMs: time.Since(startT).Milliseconds(),
		}, nil
	}

	mPort := 0
	if strings.EqualFold(manifest.DBMode, "mariadb") {
		mp, _, _, dbErr := d.mariadb.EnsureRunning(ctx, manifest.DBVersion)
		if dbErr != nil {
			return ipc.SitePortResult{}, dbErr
		}
		mPort = mp
		defer d.stopIdleMariaDBIfUnused(context.Background())
	}

	autoSnapID := ""
	if meta, sErr := snapshot.Save(ctx, d.paths, manifest, sp, mPort, fmt.Sprintf("auto-port-%d", newPort), "auto", false); sErr == nil {
		autoSnapID = meta.ID
		d.invalidateSnapshotCache(rec.Slug)
	}

	manifest.Port = newPort
	manifest.UpdatedAt = time.Now().UTC().Format(time.RFC3339)
	newURL := manifest.URL()

	var repRes sites.URLReplaceResult
	if !strings.EqualFold(oldURL, newURL) {
		repRes, err = sites.ReplaceSiteURL(ctx, d.paths, manifest, sp, oldURL, newURL)
		if err != nil {
			return ipc.SitePortResult{}, err
		}
	}

	if err := config.SaveSiteManifest(sp.ManifestFile, manifest); err != nil {
		return ipc.SitePortResult{}, err
	}
	rec.Port = newPort
	rec.UpdatedAt = manifest.UpdatedAt
	if err := d.store.UpsertSite(ctx, rec); err != nil {
		return ipc.SitePortResult{}, err
	}

	d.mu.Lock()
	rs, isRunning := d.runningSites[rec.Slug]
	if isRunning {
		rs.port = newPort
	}
	d.mu.Unlock()
	if isRunning {
		if _, err := d.caddySvc.UpsertRoute(ctx, caddy.SiteRoute{
			Slug:             rec.Slug,
			Port:             newPort,
			Domain:           rec.Domain,
			HTTPSEnabled:     rec.HTTPSEnabled,
			HTTPSPort:        rec.HTTPSPort,
			PublicDir:        sp.PublicDir,
			FastCGIUpstreams: rs.pool.Upstreams(),
			FastCGIEnv:       d.siteFastCGIEnv(sp),
		}); err != nil {
			return ipc.SitePortResult{}, err
		}
	}

	_ = d.audit.Log("site.port", callerPID, rec.Slug, fmt.Sprintf("old_port=%d new_port=%d old_url=%s new_url=%s", oldPort, newPort, oldURL, newURL))
	return ipc.SitePortResult{
		Slug:             rec.Slug,
		OldPort:          oldPort,
		NewPort:          newPort,
		OldURL:           oldURL,
		NewURL:           newURL,
		AutoSnapshotID:   autoSnapID,
		PassesRun:        len(repRes.Passes),
		DiviCacheCleared: repRes.DiviCacheCleared,
		ElementorFlushed: repRes.ElementorFlushed,
		DurationMs:       time.Since(startT).Milliseconds(),
	}, nil
}

// --- Clone ---

func (d *DaemonServer) rpcSiteClone(ctx context.Context, callerPID uint32, rawParams json.RawMessage) (any, error) {
	startT := time.Now()
	var p ipc.SiteCloneParams
	if err := json.Unmarshal(rawParams, &p); err != nil || strings.TrimSpace(p.SourceSlug) == "" || strings.TrimSpace(p.DestSlug) == "" {
		return nil, ipc.NewError(ipc.CodeInvalidArgument, "Missing clone parameters.", "Usage: slpress clone <src> <dst> [--https]", false)
	}
	srcRec, err := d.getSiteOrNotFound(ctx, p.SourceSlug)
	if err != nil {
		return nil, err
	}
	if err := config.ValidateSlug(p.DestSlug); err != nil {
		return nil, err
	}
	if _, err := d.store.GetSite(ctx, p.DestSlug); err == nil {
		return nil, ipc.NewError(ipc.CodeInvalidArgument, fmt.Sprintf("Destination site %q already exists.", p.DestSlug), "Choose another destination slug.", false)
	}
	if p.Async {
		return d.startAsyncJob("site_clone", p.DestSlug, "cloning_site", func(jctx context.Context, _ func(string, int)) (any, error) {
			pSync := p
			pSync.Async = false
			raw, _ := json.Marshal(pSync)
			return d.rpcSiteClone(jctx, callerPID, raw)
		})
	}

	srcSP := d.paths.SitePathsFor(srcRec.Slug)
	lk, err := sites.AcquireSiteLock(ctx, srcRec.Slug, srcSP.LockFile, "slpress clone "+srcRec.Slug, callerPID, sites.DefaultSiteLockTimeout)
	if err != nil {
		return ipc.SiteCloneResult{}, err
	}
	defer lk.Release()

	srcManifest, err := config.LoadSiteManifest(srcSP.ManifestFile)
	if err != nil {
		return ipc.SiteCloneResult{}, err
	}

	reservedPort, err := d.reserveSitePort(ctx, p.DestSlug)
	if err != nil {
		return ipc.SiteCloneResult{}, err
	}
	defer d.releaseReservedPort(reservedPort, p.DestSlug)

	cloneRes, err := sites.CloneSiteWithPort(ctx, d.paths, d.cfg, d.mariadb, srcManifest, srcSP, p.DestSlug, nil, reservedPort)
	if err != nil {
		d.stopIdleMariaDBIfUnused(context.Background())
		return ipc.SiteCloneResult{}, err
	}

	dstRec := state.SiteRecord{
		Slug:         cloneRes.Manifest.Slug,
		Port:         cloneRes.Manifest.Port,
		Domain:       cloneRes.Manifest.Domain,
		HTTPSEnabled: cloneRes.Manifest.HTTPSEnabled,
		HTTPSPort:    cloneRes.Manifest.HTTPSPort,
		PHPVersion:   cloneRes.Manifest.PHPVersion,
		DBMode:       cloneRes.Manifest.DBMode,
		DBVersion:    cloneRes.Manifest.DBVersion,
		Protected:    false,
		Status:       "stopped",
		CreatedAt:    cloneRes.Manifest.CreatedAt,
		UpdatedAt:    cloneRes.Manifest.UpdatedAt,
	}
	if err := d.store.UpsertSite(ctx, dstRec); err != nil {
		return ipc.SiteCloneResult{}, err
	}

	var (
		caWarning string
		warnings  []string
	)
	if !p.PortOnly {
		domRes, dErr := d.switchSiteDomain(ctx, callerPID, dstRec, "https", p.TLD, false, false, false)
		if dErr != nil {
			warnings = append(warnings, fmt.Sprintf("Cloned in localhost port mode; local HTTPS skipped (%s). You can enable https://%s.test anytime from site Overview.", ipc.AsAPIError(dErr).Message, dstRec.Slug))
		} else {
			if domRes.CAWarning != "" {
				caWarning = domRes.CAWarning
			}
			warnings = append(warnings, domRes.Warnings...)
			if updated, gErr := d.store.GetSite(ctx, dstRec.Slug); gErr == nil {
				dstRec = updated
			}
		}
	}

	status := "stopped"
	var totalRAM float64
	if !p.NoStart {
		dstLK, lkErr := sites.AcquireSiteLock(ctx, dstRec.Slug, cloneRes.SitePaths.LockFile, "slpress clone start "+dstRec.Slug, callerPID, sites.DefaultSiteLockTimeout)
		if lkErr == nil {
			startRes, sErr := d.startSiteLocked(ctx, callerPID, dstRec, startT)
			_ = dstLK.Release()
			if sErr != nil {
				d.stopIdleMariaDBIfUnused(context.Background())
				return ipc.SiteCloneResult{}, sErr
			}
			status = startRes.Status
			totalRAM = startRes.TotalRAMMB
			if dstRec.HTTPSEnabled {
				trusted, tWarn := domains.TrustLocalCA(ctx, d.paths)
				d.invalidateCATrustCache()
				if !trusted && tWarn != "" {
					warnings = append(warnings, tWarn)
				}
			}
		}
	} else {
		d.stopIdleMariaDBIfUnused(context.Background())
		d.mu.Lock()
		totalRAM = d.totalRAMLocked()
		d.mu.Unlock()
	}

	_ = d.audit.Log("site.clone", callerPID, dstRec.Slug, fmt.Sprintf("src=%s url=%s junctions=%d", srcRec.Slug, siteURL(dstRec), cloneRes.RecreatedJunctions))
	return ipc.SiteCloneResult{
		SourceSlug:         srcRec.Slug,
		DestSlug:           dstRec.Slug,
		URL:                siteURL(dstRec),
		Port:               dstRec.Port,
		HTTPSEnabled:       dstRec.HTTPSEnabled,
		HTTPSPort:          dstRec.HTTPSPort,
		Status:             status,
		DBMode:             dstRec.DBMode,
		DBName:             cloneRes.Manifest.DBName,
		RecreatedJunctions: cloneRes.RecreatedJunctions,
		PassesRun:          len(cloneRes.URLReplace.Passes),
		DiviCacheCleared:   cloneRes.URLReplace.DiviCacheCleared,
		ElementorFlushed:   cloneRes.URLReplace.ElementorFlushed,
		CAWarning:          caWarning,
		Warnings:           warnings,
		DurationMs:         time.Since(startT).Milliseconds(),
		TotalRAMMB:         totalRAM,
	}, nil
}

// --- Snapshots ---

func (d *DaemonServer) rpcSnapshotSave(ctx context.Context, callerPID uint32, rawParams json.RawMessage) (any, error) {
	var p ipc.SnapshotSaveParams
	if err := json.Unmarshal(rawParams, &p); err != nil || strings.TrimSpace(p.Slug) == "" {
		return nil, ipc.NewError(ipc.CodeInvalidArgument, "Missing snapshot parameters.", "Usage: slpress snapshot save <slug> <label> [--files]", false)
	}
	rec, err := d.getSiteOrNotFound(ctx, p.Slug)
	if err != nil {
		return nil, err
	}
	if p.Async {
		return d.startAsyncJob("snapshot_save", rec.Slug, "saving_snapshot", func(jctx context.Context, _ func(string, int)) (any, error) {
			pSync := p
			pSync.Async = false
			raw, _ := json.Marshal(pSync)
			return d.rpcSnapshotSave(jctx, callerPID, raw)
		})
	}
	sp := d.paths.SitePathsFor(rec.Slug)
	lk, err := sites.AcquireSiteLock(ctx, rec.Slug, sp.LockFile, "slpress snapshot save "+rec.Slug, callerPID, sites.DefaultSiteLockTimeout)
	if err != nil {
		return ipc.SnapshotInfo{}, err
	}
	defer lk.Release()

	manifest, err := config.LoadSiteManifest(sp.ManifestFile)
	if err != nil {
		return ipc.SnapshotInfo{}, err
	}
	mPort := 0
	if strings.EqualFold(manifest.DBMode, "mariadb") {
		mp, _, _, dbErr := d.mariadb.EnsureRunning(ctx, manifest.DBVersion)
		if dbErr != nil {
			return ipc.SnapshotInfo{}, dbErr
		}
		mPort = mp
		defer d.stopIdleMariaDBIfUnused(context.Background())
	}

	meta, err := snapshot.Save(ctx, d.paths, manifest, sp, mPort, p.Label, "manual", p.IncludeFiles)
	if err != nil {
		return ipc.SnapshotInfo{}, err
	}
	d.invalidateSnapshotCache(rec.Slug)
	_ = d.audit.Log("snapshot.save", callerPID, rec.Slug, fmt.Sprintf("id=%s files=%v bytes=%d", meta.ID, meta.IncludesFiles, meta.SizeBytes))
	return toSnapshotInfo(meta), nil
}

func (d *DaemonServer) rpcSnapshotList(ctx context.Context, rawParams json.RawMessage) (ipc.SnapshotListResult, error) {
	var p ipc.SiteSlugParams
	if err := json.Unmarshal(rawParams, &p); err != nil || strings.TrimSpace(p.Slug) == "" {
		return ipc.SnapshotListResult{}, ipc.NewError(ipc.CodeInvalidArgument, "Missing site slug.", "Usage: slpress snapshot list <slug>", false)
	}
	rec, err := d.getSiteOrNotFound(ctx, p.Slug)
	if err != nil {
		return ipc.SnapshotListResult{}, err
	}
	sp := d.paths.SitePathsFor(rec.Slug)
	list, err := snapshot.List(sp)
	if err != nil {
		return ipc.SnapshotListResult{}, err
	}
	out := make([]ipc.SnapshotInfo, 0, len(list))
	for _, m := range list {
		out = append(out, toSnapshotInfo(m))
	}
	return ipc.SnapshotListResult{
		Slug:       rec.Slug,
		TotalBytes: snapshot.TotalBytes(sp),
		Snapshots:  out,
	}, nil
}

func (d *DaemonServer) rpcSnapshotRestore(ctx context.Context, callerPID uint32, rawParams json.RawMessage) (any, error) {
	startT := time.Now()
	var p ipc.SnapshotIDParams
	if err := json.Unmarshal(rawParams, &p); err != nil || strings.TrimSpace(p.Slug) == "" || strings.TrimSpace(p.ID) == "" {
		return nil, ipc.NewError(ipc.CodeInvalidArgument, "Missing snapshot restore parameters.", "Usage: slpress snapshot restore <slug> <snapshot-id>", false)
	}
	rec, err := d.getSiteOrNotFound(ctx, p.Slug)
	if err != nil {
		return nil, err
	}
	if err := requireUnprotected(rec, "snapshot restore"); err != nil {
		return nil, err
	}
	if p.Async {
		return d.startAsyncJob("snapshot_restore", rec.Slug, "restoring_snapshot", func(jctx context.Context, _ func(string, int)) (any, error) {
			pSync := p
			pSync.Async = false
			raw, _ := json.Marshal(pSync)
			return d.rpcSnapshotRestore(jctx, callerPID, raw)
		})
	}
	sp := d.paths.SitePathsFor(rec.Slug)
	lk, err := sites.AcquireSiteLock(ctx, rec.Slug, sp.LockFile, "slpress snapshot restore "+rec.Slug, callerPID, sites.DefaultSiteLockTimeout)
	if err != nil {
		return ipc.SnapshotActionResult{}, err
	}
	defer lk.Release()

	manifest, err := config.LoadSiteManifest(sp.ManifestFile)
	if err != nil {
		return ipc.SnapshotActionResult{}, err
	}
	mPort := 0
	if strings.EqualFold(manifest.DBMode, "mariadb") {
		mp, _, _, dbErr := d.mariadb.EnsureRunning(ctx, manifest.DBVersion)
		if dbErr != nil {
			return ipc.SnapshotActionResult{}, dbErr
		}
		mPort = mp
		defer d.stopIdleMariaDBIfUnused(context.Background())
	}

	meta, err := snapshot.Restore(ctx, d.paths, manifest, sp, mPort, p.ID)
	if err != nil {
		return ipc.SnapshotActionResult{}, err
	}
	d.invalidateSnapshotCache(rec.Slug)
	_ = d.audit.Log("snapshot.restore", callerPID, rec.Slug, fmt.Sprintf("id=%s files=%v", meta.ID, meta.IncludesFiles))
	return ipc.SnapshotActionResult{
		Slug:       rec.Slug,
		Action:     "restored",
		Snapshot:   toSnapshotInfo(meta),
		DurationMs: time.Since(startT).Milliseconds(),
	}, nil
}

func (d *DaemonServer) rpcSnapshotDelete(ctx context.Context, callerPID uint32, rawParams json.RawMessage) (ipc.SnapshotActionResult, error) {
	startT := time.Now()
	var p ipc.SnapshotIDParams
	if err := json.Unmarshal(rawParams, &p); err != nil || strings.TrimSpace(p.Slug) == "" || strings.TrimSpace(p.ID) == "" {
		return ipc.SnapshotActionResult{}, ipc.NewError(ipc.CodeInvalidArgument, "Missing snapshot delete parameters.", "Usage: slpress snapshot delete <slug> <snapshot-id>", false)
	}
	rec, err := d.getSiteOrNotFound(ctx, p.Slug)
	if err != nil {
		return ipc.SnapshotActionResult{}, err
	}
	if err := requireUnprotected(rec, "snapshot delete"); err != nil {
		return ipc.SnapshotActionResult{}, err
	}
	sp := d.paths.SitePathsFor(rec.Slug)
	lk, err := sites.AcquireSiteLock(ctx, rec.Slug, sp.LockFile, "slpress snapshot delete "+rec.Slug, callerPID, sites.DefaultSiteLockTimeout)
	if err != nil {
		return ipc.SnapshotActionResult{}, err
	}
	defer lk.Release()

	meta, freed, err := snapshot.Delete(sp, p.ID)
	if err != nil {
		return ipc.SnapshotActionResult{}, err
	}
	d.invalidateSnapshotCache(rec.Slug)
	_ = d.audit.Log("snapshot.delete", callerPID, rec.Slug, fmt.Sprintf("id=%s freed_bytes=%d", meta.ID, freed))
	return ipc.SnapshotActionResult{
		Slug:       rec.Slug,
		Action:     "deleted",
		Snapshot:   toSnapshotInfo(meta),
		FreedBytes: freed,
		DurationMs: time.Since(startT).Milliseconds(),
	}, nil
}

func toSnapshotInfo(m snapshot.Metadata) ipc.SnapshotInfo {
	return ipc.SnapshotInfo{
		ID:            m.ID,
		Slug:          m.Slug,
		Label:         m.Label,
		Kind:          m.Kind,
		DBMode:        m.DBMode,
		DBVersion:     m.DBVersion,
		IncludesFiles: m.IncludesFiles,
		SizeBytes:     m.SizeBytes,
		CreatedAt:     m.CreatedAt,
	}
}

// --- PHP & WordPress Core Version Switching ---

func (d *DaemonServer) rpcSitePHP(ctx context.Context, callerPID uint32, rawParams json.RawMessage) (any, error) {
	startT := time.Now()
	var p ipc.SitePHPParams
	if err := json.Unmarshal(rawParams, &p); err != nil || strings.TrimSpace(p.Slug) == "" || strings.TrimSpace(p.PHPVersion) == "" {
		return nil, ipc.NewError(ipc.CodeInvalidArgument, "Missing PHP switch parameters.", "Usage: slpress php <slug> <version>", false)
	}
	rec, err := d.getSiteOrNotFound(ctx, p.Slug)
	if err != nil {
		return nil, err
	}
	if err := requireUnprotected(rec, "PHP version switch"); err != nil {
		return nil, err
	}
	if p.Async {
		return d.startAsyncJob("site_php", rec.Slug, "switching_php_"+strings.ReplaceAll(strings.TrimSpace(p.PHPVersion), ".", "_"), func(jctx context.Context, _ func(string, int)) (any, error) {
			pSync := p
			pSync.Async = false
			raw, _ := json.Marshal(pSync)
			return d.rpcSitePHP(jctx, callerPID, raw)
		})
	}

	sp := d.paths.SitePathsFor(rec.Slug)
	lk, err := sites.AcquireSiteLock(ctx, rec.Slug, sp.LockFile, "slpress php "+rec.Slug, callerPID, sites.DefaultSiteLockTimeout)
	if err != nil {
		return ipc.SitePHPResult{}, err
	}
	defer lk.Release()

	manifest, err := config.LoadSiteManifest(sp.ManifestFile)
	if err != nil {
		return ipc.SitePHPResult{}, err
	}
	oldVer := manifest.PHPVersion

	// Take a fast DB-only automatic safety snapshot before switching PHP version
	// (consistent with MCP site_switch_runtime, Desktop, domain, port, and core-update).
	autoSnapID := ""
	targetVer := strings.TrimSpace(p.PHPVersion)
	if targetVer != "" && !strings.EqualFold(oldVer, targetVer) {
		mPort := 0
		if strings.EqualFold(manifest.DBMode, "mariadb") {
			if mp, _, _, dbErr := d.mariadb.EnsureRunning(ctx, manifest.DBVersion); dbErr == nil {
				mPort = mp
				defer d.stopIdleMariaDBIfUnused(context.Background())
			}
		}
		if meta, sErr := snapshot.Save(ctx, d.paths, manifest, sp, mPort, "auto-php-"+targetVer, "auto", false); sErr == nil {
			autoSnapID = meta.ID
			d.invalidateSnapshotCache(rec.Slug)
		}
	}

	dlStatus, note, err := sites.SwitchPHPManifest(ctx, d.paths, &manifest, sp, p.PHPVersion)
	if err != nil {
		return ipc.SitePHPResult{}, err
	}

	rec.PHPVersion = manifest.PHPVersion
	rec.UpdatedAt = manifest.UpdatedAt
	if err := d.store.UpsertSite(ctx, rec); err != nil {
		return ipc.SitePHPResult{}, err
	}

	restarted, err := d.restartPHPPoolIfRunning(ctx, rec, manifest, sp)
	if err != nil {
		return ipc.SitePHPResult{}, err
	}

	_ = d.audit.Log("site.php", callerPID, rec.Slug, fmt.Sprintf("old=%s new=%s snap=%s restarted=%v", oldVer, manifest.PHPVersion, autoSnapID, restarted))
	return ipc.SitePHPResult{
		Slug:           rec.Slug,
		OldVersion:     oldVer,
		NewVersion:     manifest.PHPVersion,
		DownloadStatus: dlStatus,
		Restarted:      restarted,
		AutoSnapshotID: autoSnapID,
		Note:           note,
		DurationMs:     time.Since(startT).Milliseconds(),
	}, nil
}

func (d *DaemonServer) rpcSiteCoreVersion(ctx context.Context, callerPID uint32, rawParams json.RawMessage) (any, error) {
	startT := time.Now()
	var p ipc.SiteCoreVersionParams
	if err := json.Unmarshal(rawParams, &p); err != nil || strings.TrimSpace(p.Slug) == "" || strings.TrimSpace(p.Version) == "" {
		return nil, ipc.NewError(ipc.CodeInvalidArgument, "Missing core-version parameters.", "Usage: slpress core-version <slug> <version>", false)
	}
	rec, err := d.getSiteOrNotFound(ctx, p.Slug)
	if err != nil {
		return nil, err
	}
	if err := requireUnprotected(rec, "WordPress core version switch"); err != nil {
		return nil, err
	}
	if p.Async {
		return d.startAsyncJob("site_core_version", rec.Slug, "switching_wp_core", func(jctx context.Context, _ func(string, int)) (any, error) {
			return d.updateSingleSiteCore(jctx, callerPID, rec, p.Version, time.Now())
		})
	}
	return d.updateSingleSiteCore(ctx, callerPID, rec, p.Version, startT)
}

func (d *DaemonServer) rpcSiteCoreUpdate(ctx context.Context, callerPID uint32, rawParams json.RawMessage) (any, error) {
	var p ipc.SiteCoreUpdateParams
	if err := json.Unmarshal(rawParams, &p); err != nil {
		return nil, ipc.NewError(ipc.CodeInvalidArgument, "Invalid core-update parameters.", "Usage: slpress core-update <slug>|--all", false)
	}
	if !p.All && strings.TrimSpace(p.Slug) == "" {
		return nil, ipc.NewError(ipc.CodeInvalidArgument, "Specify a site slug or `--all`.", "Usage: slpress core-update <slug> | slpress core-update --all", false)
	}
	if !p.All {
		rec, err := d.getSiteOrNotFound(ctx, p.Slug)
		if err != nil {
			return nil, err
		}
		if err := requireUnprotected(rec, "WordPress core update"); err != nil {
			return nil, err
		}
	}
	if p.Async {
		return d.startAsyncJob("site_core_update", strings.TrimSpace(p.Slug), "updating_wp_core", func(jctx context.Context, _ func(string, int)) (any, error) {
			pSync := p
			pSync.Async = false
			raw, _ := json.Marshal(pSync)
			return d.rpcSiteCoreUpdate(jctx, callerPID, raw)
		})
	}

	cache := sites.GetLatestWPVersion(ctx, d.paths, p.ForceRefresh)
	out := ipc.SiteCoreUpdateResult{
		LatestVersion: cache.LatestVersion,
		CheckedAt:     cache.CheckedAt,
		Offline:       cache.Offline,
	}

	var targets []state.SiteRecord
	if p.All {
		d.reconcileManifests(ctx)
		all, err := d.store.ListSites(ctx)
		if err != nil {
			return out, err
		}
		targets = all
	} else {
		rec, err := d.getSiteOrNotFound(ctx, p.Slug)
		if err != nil {
			return out, err
		}
		if err := requireUnprotected(rec, "WordPress core update"); err != nil {
			return out, err
		}
		targets = []state.SiteRecord{rec}
	}

	for _, rec := range targets {
		if rec.Protected {
			out.Sites = append(out.Sites, ipc.SiteCoreItemResult{
				Slug:    rec.Slug,
				Skipped: true,
				Reason:  "PROTECTED_SITE_BLOCKED",
			})
			continue
		}
		targetVer := strings.TrimSpace(p.Version)
		if targetVer == "" {
			targetVer = "latest"
		}
		item, err := d.updateSingleSiteCore(ctx, callerPID, rec, targetVer, time.Now())
		if err != nil {
			if !p.All {
				return out, err
			}
			item = ipc.SiteCoreItemResult{
				Slug:    rec.Slug,
				Skipped: true,
				Reason:  ipc.AsAPIError(err).Message,
			}
		}
		out.Sites = append(out.Sites, item)
	}
	return out, nil
}

func (d *DaemonServer) updateSingleSiteCore(ctx context.Context, callerPID uint32, rec state.SiteRecord, targetVersion string, startT time.Time) (ipc.SiteCoreItemResult, error) {
	sp := d.paths.SitePathsFor(rec.Slug)
	lk, err := sites.AcquireSiteLock(ctx, rec.Slug, sp.LockFile, "slpress core-update "+rec.Slug, callerPID, sites.DefaultSiteLockTimeout)
	if err != nil {
		return ipc.SiteCoreItemResult{}, err
	}
	defer lk.Release()

	manifest, err := config.LoadSiteManifest(sp.ManifestFile)
	if err != nil {
		return ipc.SiteCoreItemResult{}, err
	}
	mPort := 0
	if strings.EqualFold(manifest.DBMode, "mariadb") {
		mp, _, _, dbErr := d.mariadb.EnsureRunning(ctx, manifest.DBVersion)
		if dbErr != nil {
			return ipc.SiteCoreItemResult{}, dbErr
		}
		mPort = mp
		defer d.stopIdleMariaDBIfUnused(context.Background())
	}

	autoSnapID := ""
	if meta, sErr := snapshot.Save(ctx, d.paths, manifest, sp, mPort, "auto-core-update", "auto", false); sErr == nil {
		autoSnapID = meta.ID
		d.invalidateSnapshotCache(rec.Slug)
	}

	oldVer, newVer, _, err := sites.UpdateWPCore(ctx, d.paths, &manifest, sp, targetVersion)
	if err != nil {
		return ipc.SiteCoreItemResult{}, err
	}
	_ = d.audit.Log("site.core_update", callerPID, rec.Slug, fmt.Sprintf("old=%s new=%s snap=%s", oldVer, newVer, autoSnapID))
	return ipc.SiteCoreItemResult{
		Slug:           rec.Slug,
		OldVersion:     oldVer,
		NewVersion:     newVer,
		AutoSnapshotID: autoSnapID,
		Updated:        oldVer != newVer,
		DurationMs:     time.Since(startT).Milliseconds(),
	}, nil
}

// --- Dev Toggles, Xdebug & Adminer ---

func (d *DaemonServer) rpcSiteConfig(ctx context.Context, callerPID uint32, rawParams json.RawMessage) (ipc.SiteConfigResult, error) {
	var p ipc.SiteConfigParams
	if err := json.Unmarshal(rawParams, &p); err != nil || strings.TrimSpace(p.Slug) == "" {
		return ipc.SiteConfigResult{}, ipc.NewError(ipc.CodeInvalidArgument, "Missing config parameters.", "Usage: slpress config <slug> [--wp-debug=true|false ...]", false)
	}
	rec, err := d.getSiteOrNotFound(ctx, p.Slug)
	if err != nil {
		return ipc.SiteConfigResult{}, err
	}

	hasMutation := p.WPDebug != nil || p.WPDebugLog != nil || p.WPDebugDisplay != nil ||
		p.ScriptDebug != nil || p.WPEnvironmentType != nil ||
		p.MemoryLimit != nil || p.MaxExecutionTime != nil || p.UploadMaxFilesize != nil ||
		p.PostMaxSize != nil || p.MaxInputVars != nil
	hasWPMutation := p.WPDebug != nil || p.WPDebugLog != nil || p.WPDebugDisplay != nil ||
		p.ScriptDebug != nil || p.WPEnvironmentType != nil
	if hasMutation {
		if err := requireUnprotected(rec, "config changes"); err != nil {
			return ipc.SiteConfigResult{}, err
		}
	}

	sp := d.paths.SitePathsFor(rec.Slug)
	lk, err := sites.AcquireSiteLock(ctx, rec.Slug, sp.LockFile, "slpress config "+rec.Slug, callerPID, sites.DefaultSiteLockTimeout)
	if err != nil {
		return ipc.SiteConfigResult{}, err
	}
	defer lk.Release()

	manifest, err := config.LoadSiteManifest(sp.ManifestFile)
	if err != nil {
		return ipc.SiteConfigResult{}, err
	}
	if hasWPMutation && strings.EqualFold(manifest.DBMode, "mariadb") {
		if _, _, _, dbErr := d.mariadb.EnsureRunning(ctx, manifest.DBVersion); dbErr != nil {
			return ipc.SiteConfigResult{}, dbErr
		}
		defer d.stopIdleMariaDBIfUnused(context.Background())
	}

	var (
		st         sites.SiteConfigState
		phpChanged bool
	)
	if hasMutation {
		st, phpChanged, err = sites.ApplySiteConfig(ctx, d.paths, &manifest, sp, sites.SiteConfigUpdate{
			WPDebug:           p.WPDebug,
			WPDebugLog:        p.WPDebugLog,
			WPDebugDisplay:    p.WPDebugDisplay,
			ScriptDebug:       p.ScriptDebug,
			WPEnvironmentType: p.WPEnvironmentType,
			MemoryLimit:       p.MemoryLimit,
			MaxExecutionTime:  p.MaxExecutionTime,
			UploadMaxFilesize: p.UploadMaxFilesize,
			PostMaxSize:       p.PostMaxSize,
			MaxInputVars:      p.MaxInputVars,
		})
		if err != nil {
			return ipc.SiteConfigResult{}, err
		}
		if phpChanged || p.ReloadPHP {
			restarted, rErr := d.restartPHPPoolIfRunning(ctx, rec, manifest, sp)
			if rErr != nil {
				return ipc.SiteConfigResult{}, rErr
			}
			st.PHPRestarted = restarted
		}
		_ = d.audit.Log("site.config", callerPID, rec.Slug, fmt.Sprintf("mem=%s exec=%d post=%s input_vars=%d env=%s", st.MemoryLimit, st.MaxExecutionTime, st.PostMaxSize, st.MaxInputVars, st.WPEnvironmentType))
	} else {
		st = sites.ReadSiteConfigState(ctx, d.paths, manifest, sp)
		if p.ReloadPHP {
			restarted, rErr := d.restartPHPPoolIfRunningOpts(ctx, rec, manifest, sp, true)
			if rErr != nil {
				return ipc.SiteConfigResult{}, rErr
			}
			st.PHPRestarted = restarted
			_ = d.audit.Log("site.config", callerPID, rec.Slug, fmt.Sprintf("reload_php=true restarted=%v", restarted))
		}
	}

	return ipc.SiteConfigResult{
		Slug:              st.Slug,
		WPDebug:           st.WPDebug,
		WPDebugLog:        st.WPDebugLog,
		WPDebugDisplay:    st.WPDebugDisplay,
		ScriptDebug:       st.ScriptDebug,
		WPEnvironmentType: st.WPEnvironmentType,
		MemoryLimit:       st.MemoryLimit,
		MaxExecutionTime:  st.MaxExecutionTime,
		UploadMaxFilesize: st.UploadMaxFilesize,
		PostMaxSize:       st.PostMaxSize,
		MaxInputVars:      st.MaxInputVars,
		PHPIniPath:        st.PHPIniPath,
		XdebugEnabled:     st.XdebugEnabled,
		ImagickEnabled:    st.ImagickEnabled,
		PHPRestarted:      st.PHPRestarted,
	}, nil
}

func (d *DaemonServer) rpcSiteXdebug(ctx context.Context, callerPID uint32, rawParams json.RawMessage) (ipc.SiteXdebugResult, error) {
	var p ipc.SiteXdebugParams
	if err := json.Unmarshal(rawParams, &p); err != nil || strings.TrimSpace(p.Slug) == "" {
		return ipc.SiteXdebugResult{}, ipc.NewError(ipc.CodeInvalidArgument, "Missing xdebug parameters.", "Usage: slpress xdebug <slug> on|off|vscode", false)
	}
	action := strings.ToLower(strings.TrimSpace(p.Action))
	if action != "on" && action != "off" && action != "vscode" {
		return ipc.SiteXdebugResult{}, ipc.NewError(ipc.CodeInvalidArgument, fmt.Sprintf("Invalid xdebug action %q (expected on, off, or vscode).", p.Action), "Usage: slpress xdebug <slug> on|off|vscode", false)
	}

	rec, err := d.getSiteOrNotFound(ctx, p.Slug)
	if err != nil {
		return ipc.SiteXdebugResult{}, err
	}
	if action != "vscode" {
		if err := requireUnprotected(rec, "xdebug toggle"); err != nil {
			return ipc.SiteXdebugResult{}, err
		}
	}

	sp := d.paths.SitePathsFor(rec.Slug)
	lk, err := sites.AcquireSiteLock(ctx, rec.Slug, sp.LockFile, "slpress xdebug "+rec.Slug, callerPID, sites.DefaultSiteLockTimeout)
	if err != nil {
		return ipc.SiteXdebugResult{}, err
	}
	defer lk.Release()

	manifest, err := config.LoadSiteManifest(sp.ManifestFile)
	if err != nil {
		return ipc.SiteXdebugResult{}, err
	}

	if action == "vscode" {
		fp, content, err := sites.GenerateVSCodeLaunchJSON(manifest, sp)
		if err != nil {
			return ipc.SiteXdebugResult{}, err
		}
		return ipc.SiteXdebugResult{
			Slug:           rec.Slug,
			Action:         "vscode",
			PHPVersion:     manifest.PHPVersion,
			Enabled:        manifest.XdebugEnabled,
			LaunchJSONPath: fp,
			LaunchJSON:     content,
		}, nil
	}

	enabled := action == "on"
	dllPath, dlStatus, err := sites.SetXdebug(ctx, d.paths, &manifest, sp, enabled)
	if err != nil {
		return ipc.SiteXdebugResult{}, err
	}
	restarted, err := d.restartPHPPoolIfRunning(ctx, rec, manifest, sp)
	if err != nil {
		return ipc.SiteXdebugResult{}, err
	}
	_ = d.audit.Log("site.xdebug", callerPID, rec.Slug, fmt.Sprintf("enabled=%v php=%s restarted=%v", enabled, manifest.PHPVersion, restarted))

	return ipc.SiteXdebugResult{
		Slug:           rec.Slug,
		Action:         action,
		PHPVersion:     manifest.PHPVersion,
		Enabled:        enabled,
		DLLPath:        dllPath,
		DownloadStatus: dlStatus,
		Restarted:      restarted,
	}, nil
}

func (d *DaemonServer) rpcSiteImagick(ctx context.Context, callerPID uint32, rawParams json.RawMessage) (ipc.SiteImagickResult, error) {
	var p ipc.SiteImagickParams
	if err := json.Unmarshal(rawParams, &p); err != nil || strings.TrimSpace(p.Slug) == "" {
		return ipc.SiteImagickResult{}, ipc.NewError(ipc.CodeInvalidArgument, "Missing imagick parameters.", "Usage: slpress imagick <slug> on|off", false)
	}
	action := strings.ToLower(strings.TrimSpace(p.Action))
	if action != "on" && action != "off" {
		return ipc.SiteImagickResult{}, ipc.NewError(ipc.CodeInvalidArgument, fmt.Sprintf("Invalid imagick action %q (expected on or off).", p.Action), "Usage: slpress imagick <slug> on|off", false)
	}

	rec, err := d.getSiteOrNotFound(ctx, p.Slug)
	if err != nil {
		return ipc.SiteImagickResult{}, err
	}
	if err := requireUnprotected(rec, "imagick toggle"); err != nil {
		return ipc.SiteImagickResult{}, err
	}

	sp := d.paths.SitePathsFor(rec.Slug)
	lk, err := sites.AcquireSiteLock(ctx, rec.Slug, sp.LockFile, "slpress imagick "+rec.Slug, callerPID, sites.DefaultSiteLockTimeout)
	if err != nil {
		return ipc.SiteImagickResult{}, err
	}
	defer lk.Release()

	manifest, err := config.LoadSiteManifest(sp.ManifestFile)
	if err != nil {
		return ipc.SiteImagickResult{}, err
	}

	enabled := action == "on"
	dllPath, dlStatus, err := sites.SetImagick(ctx, d.paths, &manifest, sp, enabled)
	if err != nil {
		return ipc.SiteImagickResult{}, err
	}
	restarted, err := d.restartPHPPoolIfRunning(ctx, rec, manifest, sp)
	if err != nil {
		return ipc.SiteImagickResult{}, err
	}
	_ = d.audit.Log("site.imagick", callerPID, rec.Slug, fmt.Sprintf("enabled=%v php=%s restarted=%v", enabled, manifest.PHPVersion, restarted))

	return ipc.SiteImagickResult{
		Slug:           rec.Slug,
		Action:         action,
		PHPVersion:     manifest.PHPVersion,
		Enabled:        enabled,
		DLLPath:        dllPath,
		DownloadStatus: dlStatus,
		Restarted:      restarted,
	}, nil
}

func (d *DaemonServer) rpcSiteAdminer(ctx context.Context, callerPID uint32, rawParams json.RawMessage) (ipc.SiteAdminerResult, error) {
	var p ipc.SiteSlugParams
	if err := json.Unmarshal(rawParams, &p); err != nil || strings.TrimSpace(p.Slug) == "" {
		return ipc.SiteAdminerResult{}, ipc.NewError(ipc.CodeInvalidArgument, "Missing site slug.", "Usage: slpress adminer <slug>", false)
	}
	rec, err := d.getSiteOrNotFound(ctx, p.Slug)
	if err != nil {
		return ipc.SiteAdminerResult{}, err
	}
	sp := d.paths.SitePathsFor(rec.Slug)
	manifest, err := config.LoadSiteManifest(sp.ManifestFile)
	if err != nil {
		return ipc.SiteAdminerResult{}, err
	}

	mPort := 0
	if strings.EqualFold(manifest.DBMode, "mariadb") {
		mp, _, _, dbErr := d.mariadb.EnsureRunning(ctx, manifest.DBVersion)
		if dbErr != nil {
			return ipc.SiteAdminerResult{}, dbErr
		}
		mPort = mp
	}

	sess, fcgiEnv, err := sites.PrepareAdminerSession(d.paths, manifest, sp, mPort)
	if err != nil {
		return ipc.SiteAdminerResult{}, err
	}

	// Reuse running site's PHP pool if active; otherwise launch a single lightweight PHP worker strictly for Adminer.
	d.mu.Lock()
	rs, running := d.runningSites[rec.Slug]
	existingAdminerPool := d.adminerPools[rec.Slug]
	d.mu.Unlock()

	var upstreams []string
	if running {
		upstreams = rs.pool.Upstreams()
	} else {
		if existingAdminerPool != nil {
			upstreams = existingAdminerPool.Upstreams()
		} else {
			ap, pErr := supervisor.StartPHPPool(context.Background(), d.paths, manifest, sp, 1, d.job)
			if pErr != nil {
				return ipc.SiteAdminerResult{}, pErr
			}
			d.mu.Lock()
			d.adminerPools[rec.Slug] = ap
			d.mu.Unlock()
			upstreams = ap.Upstreams()
		}
	}

	if err := d.caddySvc.UpsertAdminerRoute(ctx, caddy.AdminerRoute{
		Slug:             rec.Slug,
		Port:             sess.Port,
		WrapperDir:       sess.WrapperDir,
		FastCGIUpstreams: upstreams,
		FastCGIEnv:       fcgiEnv,
	}); err != nil {
		return ipc.SiteAdminerResult{}, err
	}

	_ = d.audit.Log("site.adminer", callerPID, rec.Slug, fmt.Sprintf("port=%d db_mode=%s db_user=%s", sess.Port, sess.DBMode, sess.DBUser))
	return ipc.SiteAdminerResult{
		Slug:       sess.Slug,
		URL:        sess.URL,
		Port:       sess.Port,
		WrapperDir: sess.WrapperDir,
		AdminerPHP: sess.AdminerPHP,
		DBMode:     sess.DBMode,
		DBUser:     sess.DBUser,
		DBName:     sess.DBName,
		ExpiresAt:  sess.ExpiresAt,
	}, nil
}

// --- Logs & Mail ---

func (d *DaemonServer) rpcSiteLogs(ctx context.Context, rawParams json.RawMessage) (ipc.SiteLogsResult, error) {
	var p ipc.SiteLogsParams
	if err := json.Unmarshal(rawParams, &p); err != nil || strings.TrimSpace(p.Slug) == "" {
		return ipc.SiteLogsResult{}, ipc.NewError(ipc.CodeInvalidArgument, "Missing logs parameters.", "Usage: slpress logs <slug> [--source debug|php|caddy|all] [--tail 50]", false)
	}
	rec, err := d.getSiteOrNotFound(ctx, p.Slug)
	if err != nil {
		return ipc.SiteLogsResult{}, err
	}
	if p.Tail <= 0 {
		p.Tail = 50
	}
	if p.Source == "" {
		p.Source = "all"
	}
	sp := d.paths.SitePathsFor(rec.Slug)
	manifest, _ := config.LoadSiteManifest(sp.ManifestFile)
	entries, err := sites.TailSiteLogsFiltered(d.paths, sp, p.Source, p.Severity, p.Tail, sites.DefaultLogsMaxBytes)
	if err != nil {
		return ipc.SiteLogsResult{}, err
	}
	out := make([]ipc.LogEntryInfo, 0, len(entries))
	anyRedacted := false
	var knownSecrets []string
	if !manifest.AllowAISecrets {
		knownSecrets = sites.CollectSiteKnownSecrets(d.paths, rec.Slug)
	}
	for _, e := range entries {
		content := e.Content
		entryRedacted := false
		if !manifest.AllowAISecrets {
			if rContent, ch := sites.RedactLogWithKnownSecrets(content, knownSecrets); ch {
				content = rContent
				entryRedacted = true
				anyRedacted = true
			}
		}
		out = append(out, ipc.LogEntryInfo{
			Source:    e.Source,
			Path:      e.Path,
			Exists:    e.Exists,
			Lines:     e.Lines,
			Content:   content,
			Truncated: e.Truncated,
			Redacted:  entryRedacted,
		})
	}
	res := ipc.SiteLogsResult{
		Slug:     rec.Slug,
		Source:   p.Source,
		Tail:     p.Tail,
		Redacted: anyRedacted,
		Entries:  out,
	}
	if anyRedacted {
		res.RedactionHint = sites.RedactionHintText
	}
	return res, nil
}

func (d *DaemonServer) rpcMailList(ctx context.Context, rawParams json.RawMessage) (ipc.MailListResult, error) {
	var p ipc.MailListParams
	if err := json.Unmarshal(rawParams, &p); err != nil || strings.TrimSpace(p.Slug) == "" {
		return ipc.MailListResult{}, ipc.NewError(ipc.CodeInvalidArgument, "Missing mail list parameters.", "Usage: slpress mail list <slug>", false)
	}
	rec, err := d.getSiteOrNotFound(ctx, p.Slug)
	if err != nil {
		return ipc.MailListResult{}, err
	}
	msgs, err := d.store.ListMail(ctx, rec.Slug, p.Limit, p.IncludeBody)
	if err != nil {
		return ipc.MailListResult{}, err
	}
	sp := d.paths.SitePathsFor(rec.Slug)
	manifest, _ := config.LoadSiteManifest(sp.ManifestFile)
	var knownSecrets []string
	if !manifest.AllowAISecrets {
		knownSecrets = sites.CollectSiteKnownSecrets(d.paths, rec.Slug)
	}
	out := make([]ipc.MailMessageInfo, 0, len(msgs))
	for _, m := range msgs {
		subj := m.Subject
		bodyText := m.BodyText
		bodyHTML := m.BodyHTML
		if len(knownSecrets) > 0 {
			subj, _ = sites.RedactKnownSecrets(subj, knownSecrets)
			bodyText, _ = sites.RedactKnownSecrets(bodyText, knownSecrets)
			bodyHTML, _ = sites.RedactKnownSecrets(bodyHTML, knownSecrets)
		}
		out = append(out, ipc.MailMessageInfo{
			ID:         m.ID,
			SiteSlug:   m.SiteSlug,
			Sender:     m.Sender,
			Recipients: m.Recipients,
			Subject:    subj,
			BodyText:   bodyText,
			BodyHTML:   bodyHTML,
			RawSize:    m.RawSize,
			ReceivedAt: m.ReceivedAt,
		})
	}
	return ipc.MailListResult{
		Slug:     rec.Slug,
		Count:    len(out),
		Messages: out,
	}, nil
}

func (d *DaemonServer) rpcMailClear(ctx context.Context, callerPID uint32, rawParams json.RawMessage) (ipc.MailClearResult, error) {
	var p ipc.SiteSlugParams
	if err := json.Unmarshal(rawParams, &p); err != nil || strings.TrimSpace(p.Slug) == "" {
		return ipc.MailClearResult{}, ipc.NewError(ipc.CodeInvalidArgument, "Missing site slug.", "Usage: slpress mail clear <slug>", false)
	}
	rec, err := d.getSiteOrNotFound(ctx, p.Slug)
	if err != nil {
		return ipc.MailClearResult{}, err
	}
	if err := requireUnprotected(rec, "clearing local mail inbox"); err != nil {
		return ipc.MailClearResult{}, err
	}
	cleared, err := d.store.ClearMail(ctx, rec.Slug)
	if err != nil {
		return ipc.MailClearResult{}, err
	}
	_ = d.audit.Log("mail.clear", callerPID, rec.Slug, fmt.Sprintf("cleared=%d", cleared))
	return ipc.MailClearResult{
		Slug:    rec.Slug,
		Cleared: cleared,
	}, nil
}

// --- Audited Challenge-Code Site Protection ---

func (d *DaemonServer) rpcSiteProtectOn(ctx context.Context, callerPID uint32, rawParams json.RawMessage) (ipc.SiteProtectResult, error) {
	var p ipc.SiteSlugParams
	if err := json.Unmarshal(rawParams, &p); err != nil || strings.TrimSpace(p.Slug) == "" {
		return ipc.SiteProtectResult{}, ipc.NewError(ipc.CodeInvalidArgument, "Missing site slug.", "Usage: slpress protect <slug> on", false)
	}
	rec, err := d.getSiteOrNotFound(ctx, p.Slug)
	if err != nil {
		return ipc.SiteProtectResult{}, err
	}
	sp := d.paths.SitePathsFor(rec.Slug)
	manifest, err := config.LoadSiteManifest(sp.ManifestFile)
	if err != nil {
		return ipc.SiteProtectResult{}, err
	}
	manifest.Protected = true
	manifest.UpdatedAt = time.Now().UTC().Format(time.RFC3339)
	if err := config.SaveSiteManifest(sp.ManifestFile, manifest); err != nil {
		return ipc.SiteProtectResult{}, err
	}
	rec.Protected = true
	rec.UpdatedAt = manifest.UpdatedAt
	if err := d.store.UpsertSite(ctx, rec); err != nil {
		return ipc.SiteProtectResult{}, err
	}
	_ = d.audit.Log("site.protect.on", callerPID, rec.Slug, "protected=true")
	return ipc.SiteProtectResult{
		Slug:         rec.Slug,
		Protected:    true,
		AuditLogPath: d.paths.AuditLogFile,
	}, nil
}

func (d *DaemonServer) rpcSiteProtectChallenge(ctx context.Context, callerPID uint32, rawParams json.RawMessage) (ipc.SiteProtectChallengeResult, error) {
	var p ipc.SiteSlugParams
	if err := json.Unmarshal(rawParams, &p); err != nil || strings.TrimSpace(p.Slug) == "" {
		return ipc.SiteProtectChallengeResult{}, ipc.NewError(ipc.CodeInvalidArgument, "Missing site slug.", "Usage: slpress protect <slug> off", false)
	}
	rec, err := d.getSiteOrNotFound(ctx, p.Slug)
	if err != nil {
		return ipc.SiteProtectChallengeResult{}, err
	}
	code, err := generateChallengeCode(6)
	if err != nil {
		return ipc.SiteProtectChallengeResult{}, err
	}
	exp := time.Now().UTC().Add(60 * time.Second)
	expStr := exp.Format(time.RFC3339)
	d.mu.Lock()
	d.protectChallenges[rec.Slug] = protectChallenge{
		Code:      code,
		CallerPID: callerPID,
		ExpiresAt: exp,
	}
	d.mu.Unlock()
	// Security invariant (H2): NEVER return the 6-character challenge code in the Named Pipe RPC reply.
	// Display it out-of-band in a non-blocking native Win32 dialog owned by slpressd.
	delivery := tray.ShowProtectChallengeOutOfBand(rec.Slug, code, expStr)
	_ = d.audit.Log("site.protect.challenge_issued", callerPID, rec.Slug, fmt.Sprintf("expires_at=%s delivery=%s", expStr, delivery))
	return ipc.SiteProtectChallengeResult{
		Slug:      rec.Slug,
		ExpiresAt: expStr,
		Delivery:  delivery,
		Message:   "Read the one-time 6-character code from the SleekLocal Windows confirmation dialog.",
	}, nil
}

// isExpectedSiblingExe verifies that callerExePath exactly matches the sibling binary
// (<dir-of-selfExe>\<expectedFilename>) rather than trusting basename alone.
func isExpectedSiblingExe(selfExe, callerExePath, expectedFilename string) bool {
	if strings.TrimSpace(selfExe) == "" || strings.TrimSpace(callerExePath) == "" || strings.TrimSpace(expectedFilename) == "" {
		return false
	}
	expected := filepath.Clean(filepath.Join(filepath.Dir(selfExe), expectedFilename))
	actual := filepath.Clean(callerExePath)
	return strings.EqualFold(actual, expected)
}

func (d *DaemonServer) rpcSiteProtectOff(ctx context.Context, callerPID uint32, rawParams json.RawMessage) (ipc.SiteProtectResult, error) {
	var p ipc.SiteProtectOffParams
	if err := json.Unmarshal(rawParams, &p); err != nil || strings.TrimSpace(p.Slug) == "" {
		return ipc.SiteProtectResult{}, ipc.NewError(ipc.CodeInvalidArgument, "Missing protect off parameters.", "Usage: slpress protect <slug> off (interactive terminal required).", false)
	}
	rec, err := d.getSiteOrNotFound(ctx, p.Slug)
	if err != nil {
		return ipc.SiteProtectResult{}, err
	}

	// Strictly reject plain RPC calls lacking verified CLI/Desktop caller identity
	// plus a valid 60s single-use 6-character challenge code delivered out-of-band and bound to caller PID.
	selfExe, _ := os.Executable()
	callerExe, callerExeErr := ipc.ProcessExePath(callerPID)
	confirmSource := ""
	if p.TTYConfirmed {
		if testing.Testing() || (callerExeErr == nil && isExpectedSiblingExe(selfExe, callerExe, "slpress.exe")) {
			confirmSource = "cli_tty"
		}
	} else if p.UIConfirmed {
		if callerExeErr == nil && isExpectedSiblingExe(selfExe, callerExe, "slpress-desktop.exe") {
			confirmSource = "desktop_ui"
		}
	}
	if confirmSource == "" || strings.TrimSpace(p.ChallengeCode) == "" {
		_ = d.audit.Log("site.protect.off_rejected", callerPID, rec.Slug, "reason=missing_human_confirm_or_challenge")
		return ipc.SiteProtectResult{}, ipc.NewError(
			ipc.CodeHumanConfirmRequired,
			"Turning off site protection requires an interactive human confirmation challenge code (plain pipe RPC and --yes are refused).",
			fmt.Sprintf("Run `slpress protect %s off` in an interactive terminal or confirm the 6-character code in SleekLocal Press Desktop.", rec.Slug),
			false,
		)
	}

	d.mu.Lock()
	ch, ok := d.protectChallenges[rec.Slug]
	if ok {
		delete(d.protectChallenges, rec.Slug) // single-use regardless of outcome
	}
	d.mu.Unlock()

	if !ok || ch.CallerPID != callerPID || time.Now().UTC().After(ch.ExpiresAt) || !strings.EqualFold(strings.TrimSpace(p.ChallengeCode), ch.Code) {
		_ = d.audit.Log("site.protect.off_rejected", callerPID, rec.Slug, "reason=invalid_or_expired_challenge")
		return ipc.SiteProtectResult{}, ipc.NewError(
			ipc.CodeHumanConfirmRequired,
			"Invalid, expired, or mismatched human confirmation challenge code.",
			fmt.Sprintf("Run `slpress protect %s off` in an interactive terminal or re-open the unlock dialog in SleekLocal Press Desktop.", rec.Slug),
			false,
		)
	}

	sp := d.paths.SitePathsFor(rec.Slug)
	manifest, err := config.LoadSiteManifest(sp.ManifestFile)
	if err != nil {
		return ipc.SiteProtectResult{}, err
	}
	manifest.Protected = false
	manifest.UpdatedAt = time.Now().UTC().Format(time.RFC3339)
	if err := config.SaveSiteManifest(sp.ManifestFile, manifest); err != nil {
		return ipc.SiteProtectResult{}, err
	}
	rec.Protected = false
	rec.UpdatedAt = manifest.UpdatedAt
	if err := d.store.UpsertSite(ctx, rec); err != nil {
		return ipc.SiteProtectResult{}, err
	}
	_ = d.audit.Log("site.protect.off", callerPID, rec.Slug, fmt.Sprintf("protected=false verified_challenge=true source=%s", confirmSource))
	return ipc.SiteProtectResult{
		Slug:         rec.Slug,
		Protected:    false,
		AuditLogPath: d.paths.AuditLogFile,
	}, nil
}

func generateChallengeCode(n int) (string, error) {
	const alphabet = "ABCDEFGHJKLMNPQRSTUVWXYZ23456789"
	max := big.NewInt(int64(len(alphabet)))
	var b strings.Builder
	b.Grow(n)
	for i := 0; i < n; i++ {
		idx, err := rand.Int(rand.Reader, max)
		if err != nil {
			return "", err
		}
		b.WriteByte(alphabet[idx.Int64()])
	}
	return b.String(), nil
}

// --- Runtimes Remove / Prune & System GC ---

func (d *DaemonServer) usedRuntimeIDs(ctx context.Context) map[string]bool {
	inUse := make(map[string]bool)
	sitesList, err := d.store.ListSites(ctx)
	if err != nil {
		return inUse
	}
	for _, s := range sitesList {
		if s.PHPVersion != "" {
			inUse["php-"+s.PHPVersion] = true
			sp := d.paths.SitePathsFor(s.Slug)
			if m, mErr := config.LoadSiteManifest(sp.ManifestFile); mErr == nil {
				if m.XdebugEnabled {
					inUse["xdebug-"+s.PHPVersion] = true
				}
				if m.ImagickEnabled {
					inUse["imagick-"+s.PHPVersion] = true
				}
			}
		}
		if strings.EqualFold(s.DBMode, "mariadb") && s.DBVersion != "" {
			inUse["mariadb-"+s.DBVersion] = true
		}
		if strings.EqualFold(s.DBMode, "sqlite") {
			inUse["wp-sqlite-integration"] = true
		}
	}
	return inUse
}

func (d *DaemonServer) rpcRuntimesRemove(ctx context.Context, callerPID uint32, rawParams json.RawMessage) (ipc.RuntimeRemoveResult, error) {
	var p ipc.RuntimeIDParams
	if err := json.Unmarshal(rawParams, &p); err != nil || strings.TrimSpace(p.ID) == "" {
		return ipc.RuntimeRemoveResult{}, ipc.NewError(ipc.CodeInvalidArgument, "Missing runtime ID.", "Usage: slpress runtimes remove <id>", false)
	}
	rtManifest, _, _, err := runtimes.ParseAndVerifyManifest(
		sleeklocal.EmbeddedRuntimesJSON,
		sleeklocal.EmbeddedRuntimesSig,
		runtimes.TrustedPublicKeys,
	)
	if err != nil {
		return ipc.RuntimeRemoveResult{}, err
	}
	rtMgr := runtimes.NewManager(d.paths, rtManifest, nil)
	res, err := rtMgr.Remove(strings.TrimSpace(p.ID), d.usedRuntimeIDs(ctx))
	if err != nil {
		return ipc.RuntimeRemoveResult{}, err
	}
	_ = d.audit.Log("runtimes.remove", callerPID, "", fmt.Sprintf("id=%s removed=%v freed_bytes=%d", res.ID, res.Removed, res.FreedBytes))
	return ipc.RuntimeRemoveResult{
		ID:         res.ID,
		Removed:    res.Removed,
		FreedBytes: res.FreedBytes,
		Path:       res.Path,
	}, nil
}

func (d *DaemonServer) rpcRuntimesPrune(ctx context.Context, callerPID uint32) (ipc.RuntimePruneResult, error) {
	rtManifest, _, _, err := runtimes.ParseAndVerifyManifest(
		sleeklocal.EmbeddedRuntimesJSON,
		sleeklocal.EmbeddedRuntimesSig,
		runtimes.TrustedPublicKeys,
	)
	if err != nil {
		return ipc.RuntimePruneResult{}, err
	}
	rtMgr := runtimes.NewManager(d.paths, rtManifest, nil)
	removed, totalFreed, err := rtMgr.Prune(d.usedRuntimeIDs(ctx))
	if err != nil {
		return ipc.RuntimePruneResult{}, err
	}
	out := make([]ipc.RuntimeRemoveResult, 0, len(removed))
	for _, r := range removed {
		out = append(out, ipc.RuntimeRemoveResult{
			ID:         r.ID,
			Removed:    r.Removed,
			FreedBytes: r.FreedBytes,
			Path:       r.Path,
		})
	}
	_ = d.audit.Log("runtimes.prune", callerPID, "", fmt.Sprintf("count=%d freed_bytes=%d", len(out), totalFreed))
	return ipc.RuntimePruneResult{
		Removed:         out,
		TotalFreedBytes: totalFreed,
	}, nil
}

func (d *DaemonServer) rpcSystemGC(ctx context.Context, callerPID uint32) (ipc.GCResult, error) {
	d.reconcileManifests(ctx)
	recs, _ := d.store.ListSites(ctx)
	slugs := make([]string, 0, len(recs))
	for _, r := range recs {
		slugs = append(slugs, r.Slug)
	}
	res, err := gc.Run(ctx, d.paths, d.store, slugs)
	if err != nil {
		return ipc.GCResult{}, err
	}
	d.invalidateSnapshotCache("")
	_ = d.audit.Log("system.gc", callerPID, "", fmt.Sprintf("auto_snaps=%d logs_rot=%d mail=%d wp_zips=%d tmp=%d freed_bytes=%d",
		res.AutoSnapshotsRemoved, res.LogsRotated, res.MailPruned, res.WPCoreZipsRemoved, res.TmpFilesRemoved, res.FreedBytes))
	return ipc.GCResult{
		AutoSnapshotsRemoved: res.AutoSnapshotsRemoved,
		LogsRotated:          res.LogsRotated,
		MailPruned:           res.MailPruned,
		WPCoreZipsRemoved:    res.WPCoreZipsRemoved,
		TmpFilesRemoved:      res.TmpFilesRemoved,
		FreedBytes:           res.FreedBytes,
		HomeDiskBytes:        res.HomeDiskBytes,
	}, nil
}

// restartPHPPoolIfRunning gracefully replaces a running site's PHP-CGI pool (< 1s) and live-reloads Caddy.
func (d *DaemonServer) restartPHPPoolIfRunning(ctx context.Context, rec state.SiteRecord, manifest config.SiteManifest, sp config.SitePaths) (bool, error) {
	return d.restartPHPPoolIfRunningOpts(ctx, rec, manifest, sp, false)
}

func (d *DaemonServer) restartPHPPoolIfRunningOpts(ctx context.Context, rec state.SiteRecord, manifest config.SiteManifest, sp config.SitePaths, preserveExistingIni bool) (bool, error) {
	d.mu.Lock()
	rs, running := d.runningSites[rec.Slug]
	d.mu.Unlock()
	if !running {
		return false, nil
	}

	workers := manifest.Workers
	if workers <= 0 {
		workers = d.cfg.PHPWorkersPerSite
		if workers <= 0 {
			workers = 2
		}
	}
	newPool, err := supervisor.StartPHPPoolWithOptions(context.Background(), d.paths, manifest, sp, workers, d.job, preserveExistingIni)
	if err != nil {
		return false, err
	}

	if _, err := d.caddySvc.UpsertRoute(ctx, caddy.SiteRoute{
		Slug:             rec.Slug,
		Port:             rec.Port,
		Domain:           rec.Domain,
		HTTPSEnabled:     rec.HTTPSEnabled,
		HTTPSPort:        rec.HTTPSPort,
		PublicDir:        sp.PublicDir,
		FastCGIUpstreams: newPool.Upstreams(),
		FastCGIEnv:       d.siteFastCGIEnv(sp),
	}); err != nil {
		_ = newPool.Stop()
		return false, err
	}

	oldPool := rs.pool
	d.mu.Lock()
	if cur, ok := d.runningSites[rec.Slug]; ok {
		cur.pool = newPool
	}
	d.mu.Unlock()
	_ = oldPool.Stop()
	return true, nil
}
