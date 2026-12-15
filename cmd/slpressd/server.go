//go:build windows

package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"runtime/debug"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/SleekEngine/sleeklocal-press/internal/caddy"
	"github.com/SleekEngine/sleeklocal-press/internal/config"
	"github.com/SleekEngine/sleeklocal-press/internal/daemon"
	"github.com/SleekEngine/sleeklocal-press/internal/domains"
	"github.com/SleekEngine/sleeklocal-press/internal/ipc"
	"github.com/SleekEngine/sleeklocal-press/internal/mail"
	"github.com/SleekEngine/sleeklocal-press/internal/runtimes"
	"github.com/SleekEngine/sleeklocal-press/internal/sites"
	"github.com/SleekEngine/sleeklocal-press/internal/snapshot"
	"github.com/SleekEngine/sleeklocal-press/internal/state"
	"github.com/SleekEngine/sleeklocal-press/internal/supervisor"
	"github.com/SleekEngine/sleeklocal-press/internal/tray"
)

type protectChallenge struct {
	Code      string
	CallerPID uint32
	ExpiresAt time.Time
}

type runningSite struct {
	slug         string
	dbMode       string
	dbVersion    string
	port         int
	pool         *supervisor.PHPPool
	started      time.Time
	lastActivity time.Time
}

// DaemonServer owns state.db, Windows Job Object, Caddy, shared MariaDB, PHP-CGI pools, and Named Pipe IPC.
type DaemonServer struct {
	homeRes   config.HomeResolution
	paths     config.Paths
	cfg       config.GlobalConfig
	store     *state.Store
	job       *supervisor.Job
	caddySvc  *caddy.Service
	mariadb   *supervisor.MariaDBManager
	smtpSrv   *mail.Server
	audit     *ipc.AuditLogger
	pipeSrv   *ipc.PipeServer
	logger    *log.Logger
	logFile   *os.File
	startedAt time.Time
	trayMode  bool

	cancel       context.CancelFunc
	stopOnce     sync.Once
	shuttingDown atomic.Bool
	serviceMu    sync.Mutex
	portAllocMu  sync.Mutex
	reservedPorts map[int]string

	jobMirrorMu sync.RWMutex
	jobMirror   map[string]ipc.JobInfo

	mu                sync.Mutex
	tray              *tray.Tray
	runningSites      map[string]*runningSite
	adminerPools      map[string]*supervisor.PHPPool
	previewSessions   map[string]*sites.CloudflaredSession
	protectChallenges map[string]protectChallenge

	// M10 caches: avoid spawning schtasks.exe, certutil.exe, or walking snapshot dirs on every 6s Desktop refresh.
	taskStatusCached     bool
	taskStatusRegistered bool
	taskStartAtLogon     bool
	taskStatusCheckedAt  time.Time
	caTrustCached        bool
	caTrustVal           bool
	caTrustCheckedAt     time.Time
	caTrustGen           uint64
	snapBytesCache   map[string]int64
	runtimeInitJobID string
	runtimeProgress  map[string]runtimes.RuntimeProgressEvent
}

func newDaemonServer(homeRes config.HomeResolution, paths config.Paths, cfg config.GlobalConfig, store *state.Store, trayMode bool) (*DaemonServer, error) {
	cfgCopy := cfg
	ds := &DaemonServer{
		homeRes:           homeRes,
		paths:             paths,
		cfg:               cfgCopy,
		store:             store,
		startedAt:         time.Now().UTC(),
		trayMode:          trayMode,
		runningSites:      make(map[string]*runningSite),
		adminerPools:      make(map[string]*supervisor.PHPPool),
		previewSessions:   make(map[string]*sites.CloudflaredSession),
		protectChallenges: make(map[string]protectChallenge),
		snapBytesCache:    make(map[string]int64),
		runtimeProgress:   make(map[string]runtimes.RuntimeProgressEvent),
		reservedPorts:     make(map[int]string),
		jobMirror:         make(map[string]ipc.JobInfo),
	}

	// Acquire Named Pipe with FILE_FLAG_FIRST_PIPE_INSTANCE BEFORE clearing tmp/,
	// failing stale running jobs, or binding SMTP so a conflicting instance never causes side effects.
	pipeSrv, err := ipc.NewPipeServer(ipc.DefaultPipeName, ds.handleRPC)
	if err != nil {
		return nil, err
	}
	if err := pipeSrv.Bind(); err != nil {
		pipeSrv.Destroy()
		return nil, err
	}
	ds.pipeSrv = pipeSrv

	// Clear <SLPRESS_HOME>\tmp on every slpressd start and recreate required subdirs.
	clearTmpDir(paths)
	if err := paths.EnsureDirs(); err != nil {
		pipeSrv.Destroy()
		return nil, err
	}
	cleanupOldExecutables()

	// Ensure DPAPI secrets exist on daemon boot.
	if _, err := supervisor.LoadOrCreateSecrets(paths.SecretsFile); err != nil {
		pipeSrv.Destroy()
		return nil, fmt.Errorf("initialize DPAPI secrets: %w", err)
	}

	logPath := filepath.Join(paths.LogsDir, "slpressd.log")
	logFile, err := os.OpenFile(logPath, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		pipeSrv.Destroy()
		return nil, fmt.Errorf("open slpressd.log: %w", err)
	}
	// Ensure UTF-8 BOM on freshly created slpressd.log so Windows PowerShell / Notepad decode non-ASCII paths cleanly.
	if fi, stErr := logFile.Stat(); stErr == nil && fi.Size() == 0 {
		_, _ = logFile.Write([]byte{0xEF, 0xBB, 0xBF})
	}
	logger := log.New(logFile, "[slpressd] ", log.LstdFlags|log.LUTC)

	job, err := supervisor.NewJob()
	if err != nil {
		_ = logFile.Close()
		pipeSrv.Destroy()
		return nil, err
	}

	audit := ipc.NewAuditLogger(paths.AuditLogFile)
	mariadb := supervisor.NewMariaDBManager(paths, &ds.cfg, job, audit)
	caddySvc := caddy.NewService(paths, cfg.CaddyAdminFallbackPort, job)

	ds.job = job
	ds.caddySvc = caddySvc
	ds.mariadb = mariadb
	ds.audit = audit
	ds.logger = logger
	ds.logFile = logFile

	// H5: Fail closed if a site requests a different MariaDB branch while active sites use the current branch.
	mariadb.SetActiveSitesProvider(func(branch string) []string {
		ds.mu.Lock()
		defer ds.mu.Unlock()
		var active []string
		for slug, rs := range ds.runningSites {
			if !strings.EqualFold(rs.dbMode, "mariadb") {
				continue
			}
			b := strings.TrimSpace(rs.dbVersion)
			if b == "" {
				b = ds.cfg.DefaultMariaDB
				if b == "" {
					b = "11.4"
				}
			}
			if strings.EqualFold(b, branch) {
				active = append(active, slug)
			}
		}
		sort.Strings(active)
		return active
	})

	// Default reboot_restore = "none": ensure state.db accurately marks sites stopped on daemon boot.
	_ = store.ResetAllSiteStatuses(context.Background(), "stopped")
	if staleErr, mErr := json.Marshal(ipc.NewError(ipc.CodeInternalError, "Daemon restarted while background job was running.", "Re-run the operation if needed.", true)); mErr == nil {
		_, _ = store.FailStaleRunningJobs(context.Background(), string(staleErr))
	}
	ds.reconcileManifests(context.Background())

	// Start built-in pure-Go local SMTP mail catcher (default 127.0.0.1:1025 with clash fallback).
	if smtpSrv, actualSMTPPort, fellBack, smtpErr := mail.Start(ds.cfg.SMTPPort, daemonMailSink{d: ds}); smtpErr != nil {
		ds.logger.Printf("warning: SMTP mail catcher failed to start: %v", smtpErr)
	} else {
		ds.smtpSrv = smtpSrv
		if fellBack && actualSMTPPort != ds.cfg.SMTPPort {
			owner := supervisor.DescribePortOwner(ds.cfg.SMTPPort)
			_ = ds.audit.Log("smtp_port_fallback", uint32(os.Getpid()), "", fmt.Sprintf("port %d busy (%s); fell back to %d", ds.cfg.SMTPPort, owner, actualSMTPPort))
			ds.cfg.SMTPPort = actualSMTPPort
			_ = config.WriteGlobalConfig(ds.paths.ConfigFile, ds.cfg)
		}
		ds.logger.Printf("SMTP mail catcher listening on 127.0.0.1:%d", actualSMTPPort)
	}

	return ds, nil
}

func (d *DaemonServer) Run(ctx context.Context) error {
	runCtx, cancel := context.WithCancel(ctx)
	d.cancel = cancel
	defer cancel()

	_ = d.audit.Log("daemon.start", uint32(os.Getpid()), "", fmt.Sprintf("version=%s home=%s pipe=%s tray=%v", Version, d.paths.Home, ipc.DefaultPipeName, d.trayMode))
	d.logger.Printf("started slpressd %s (pid=%d, home=%s, pipe=%s, tray=%v)", Version, os.Getpid(), d.paths.Home, ipc.DefaultPipeName, d.trayMode)

	readyCh := make(chan struct{})
	if d.trayMode {
		go func() {
			select {
			case <-readyCh:
				if err := d.startTray(); err != nil {
					d.logger.Printf("warning: Windows System Tray failed to start: %v", err)
				}
			case <-runCtx.Done():
			}
		}()
	}

	go d.startIdleStopWatcher(runCtx)
	go d.startServiceWatchdog(runCtx)

	// Reclaim initialization heap cleanly once ready so idle slpressd stays lean.
	debug.FreeOSMemory()

	err := d.pipeSrv.Serve(runCtx, readyCh)
	d.Shutdown()
	return err
}

func (d *DaemonServer) Shutdown() {
	d.stopOnce.Do(func() {
		d.shuttingDown.Store(true)
		d.logger.Printf("shutting down slpressd (pid=%d)...", os.Getpid())
		d.mu.Lock()
		tr := d.tray
		d.tray = nil
		d.mu.Unlock()
		if tr != nil {
			tr.Stop()
		}
		if d.pipeSrv != nil {
			d.pipeSrv.Close()
		}
		if d.smtpSrv != nil {
			_ = d.smtpSrv.Stop()
		}

		shutCtx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()

		// 0. Stop any active cloudflared preview tunnels cleanly first.
		d.stopAllPreviewSessions(shutCtx)

		d.mu.Lock()
		sites := make([]*runningSite, 0, len(d.runningSites))
		for _, rs := range d.runningSites {
			sites = append(sites, rs)
		}
		d.runningSites = make(map[string]*runningSite)
		aPools := make([]*supervisor.PHPPool, 0, len(d.adminerPools))
		for _, ap := range d.adminerPools {
			aPools = append(aPools, ap)
		}
		d.adminerPools = make(map[string]*supervisor.PHPPool)
		d.mu.Unlock()

		// 1. Stop Caddy first so no new FastCGI requests hit PHP pools.
		if err := d.caddySvc.Stop(shutCtx); err != nil {
			d.logger.Printf("caddy stop error: %v", err)
		}
		// 2. Stop every site's supervised PHP-CGI pool (and any ephemeral Adminer pools).
		for _, ap := range aPools {
			_ = ap.Stop()
		}
		for _, rs := range sites {
			if err := rs.pool.Stop(); err != nil {
				d.logger.Printf("php pool stop error (%s): %v", rs.slug, err)
			}
			_ = d.store.UpdateSiteStatus(shutCtx, rs.slug, "stopped")
		}
		// 3. Gracefully stop shared MariaDB.
		if err := d.mariadb.Stop(shutCtx); err != nil {
			d.logger.Printf("mariadb stop error: %v", err)
		}
		_ = d.store.ResetAllSiteStatuses(shutCtx, "stopped")

		// 4. Close Windows Job Object (guarantees 0 orphan processes).
		if err := d.job.Close(); err != nil {
			d.logger.Printf("job close error: %v", err)
		}
		if d.pipeSrv != nil {
			d.pipeSrv.Destroy()
		}
		_ = d.audit.Log("daemon.stopped", uint32(os.Getpid()), "", "clean shutdown complete")
		d.logger.Printf("slpressd shutdown complete")
		if d.logFile != nil {
			_ = d.logFile.Close()
		}
	})
}

func (d *DaemonServer) handleRPC(ctx context.Context, callerPID uint32, req ipc.RPCRequest) (res any, err error) {
	defer func() {
		if r := recover(); r != nil {
			stack := string(debug.Stack())
			if d.logger != nil {
				d.logger.Printf("PANIC recovered in RPC %q (caller=%d): %v\n%s", req.Op, callerPID, r, stack)
			}
			if d.audit != nil {
				_ = d.audit.Log("rpc.panic", callerPID, req.Op, fmt.Sprintf("recovered panic: %v", r))
			}
			res = nil
			err = ipc.NewError(
				ipc.CodeInternalError,
				fmt.Sprintf("Internal error while handling %s: %v", req.Op, r),
				"The daemon stayed online. Check slpressd.log and retry the operation.",
				true,
			)
		}
	}()
	return d.dispatchRPC(ctx, callerPID, req)
}

func (d *DaemonServer) dispatchRPC(ctx context.Context, callerPID uint32, req ipc.RPCRequest) (any, error) {
	switch req.Op {
	case ipc.OpDaemonStatus:
		return d.rpcDaemonStatus(ctx)
	case ipc.OpDaemonStop:
		return d.rpcDaemonStop(callerPID, req.Params)
	case ipc.OpSiteList:
		return d.rpcSiteList(ctx)
	case ipc.OpSiteStatus:
		return d.rpcSiteStatus(ctx, req.Params)
	case ipc.OpSiteStart:
		return d.rpcSiteStart(ctx, callerPID, req.Params)
	case ipc.OpSiteStop:
		return d.rpcSiteStop(ctx, callerPID, req.Params)
	case ipc.OpSiteCreate:
		return d.rpcSiteCreate(ctx, callerPID, req.Params)
	case ipc.OpSiteDelete:
		return d.rpcSiteDelete(ctx, callerPID, req.Params)
	case ipc.OpSiteWP:
		return d.rpcSiteWP(ctx, callerPID, req.Params)
	case ipc.OpSiteMount:
		return d.rpcSiteMount(ctx, callerPID, req.Params)
	case ipc.OpSiteUnmount:
		return d.rpcSiteUnmount(ctx, callerPID, req.Params)
	case ipc.OpSiteDomain:
		return d.rpcSiteDomain(ctx, callerPID, req.Params)
	case ipc.OpSitePort:
		return d.rpcSitePort(ctx, callerPID, req.Params)
	case ipc.OpSiteClone:
		return d.rpcSiteClone(ctx, callerPID, req.Params)
	case ipc.OpSitePHP:
		return d.rpcSitePHP(ctx, callerPID, req.Params)
	case ipc.OpSiteCoreVersion:
		return d.rpcSiteCoreVersion(ctx, callerPID, req.Params)
	case ipc.OpSiteCoreUpdate:
		return d.rpcSiteCoreUpdate(ctx, callerPID, req.Params)
	case ipc.OpSiteConfig:
		return d.rpcSiteConfig(ctx, callerPID, req.Params)
	case ipc.OpSiteXdebug:
		return d.rpcSiteXdebug(ctx, callerPID, req.Params)
	case ipc.OpSiteImagick:
		return d.rpcSiteImagick(ctx, callerPID, req.Params)
	case ipc.OpSiteMetadata:
		return d.rpcSiteMetadata(ctx, callerPID, req.Params)
	case ipc.OpSiteFlushCaches:
		return d.rpcSiteFlushCaches(ctx, callerPID, req.Params)
	case ipc.OpSiteDBCredentials:
		return d.rpcSiteDBCredentials(ctx, callerPID, req.Params)
	case ipc.OpSiteAdminer:
		return d.rpcSiteAdminer(ctx, callerPID, req.Params)
	case ipc.OpSiteLogs:
		return d.rpcSiteLogs(ctx, req.Params)
	case ipc.OpSiteProtectOn:
		return d.rpcSiteProtectOn(ctx, callerPID, req.Params)
	case ipc.OpSiteProtectChallenge:
		return d.rpcSiteProtectChallenge(ctx, callerPID, req.Params)
	case ipc.OpSiteProtectOff:
		return d.rpcSiteProtectOff(ctx, callerPID, req.Params)
	case ipc.OpSnapshotSave:
		return d.rpcSnapshotSave(ctx, callerPID, req.Params)
	case ipc.OpSnapshotList:
		return d.rpcSnapshotList(ctx, req.Params)
	case ipc.OpSnapshotRestore:
		return d.rpcSnapshotRestore(ctx, callerPID, req.Params)
	case ipc.OpSnapshotDelete:
		return d.rpcSnapshotDelete(ctx, callerPID, req.Params)
	case ipc.OpMailList:
		return d.rpcMailList(ctx, req.Params)
	case ipc.OpMailClear:
		return d.rpcMailClear(ctx, callerPID, req.Params)
	case ipc.OpRuntimesInstall:
		return d.rpcRuntimesInstall(ctx, callerPID, req.Params)
	case ipc.OpRuntimesRemove:
		return d.rpcRuntimesRemove(ctx, callerPID, req.Params)
	case ipc.OpRuntimesPrune:
		return d.rpcRuntimesPrune(ctx, callerPID)
	case ipc.OpSystemGC:
		return d.rpcSystemGC(ctx, callerPID)
	case ipc.OpJobStatus:
		return d.rpcJobStatus(ctx, req.Params)
	case ipc.OpJobList:
		return d.rpcJobList(ctx, req.Params)
	case ipc.OpSiteRequest:
		return d.rpcSiteRequest(ctx, callerPID, req.Params)
	case ipc.OpSiteDBQuery:
		return d.rpcSiteDBQuery(ctx, callerPID, req.Params)
	case ipc.OpSiteLoginURL:
		return d.rpcSiteLoginURL(ctx, callerPID, req.Params)
	case ipc.OpSiteSwitchRuntime:
		return d.rpcSiteSwitchRuntime(ctx, callerPID, req.Params)
	case ipc.OpSiteImportLocalWP:
		return d.rpcSiteImportLocalWP(ctx, callerPID, req.Params)
	case ipc.OpSiteExport:
		return d.rpcSiteExport(ctx, callerPID, req.Params)
	case ipc.OpSiteImport:
		return d.rpcSiteImport(ctx, callerPID, req.Params)
	case ipc.OpBlueprintList:
		return d.rpcBlueprintList(ctx)
	case ipc.OpBlueprintSave:
		return d.rpcBlueprintSave(ctx, callerPID, req.Params)
	case ipc.OpBlueprintDelete:
		return d.rpcBlueprintDelete(ctx, callerPID, req.Params)
	case ipc.OpSiteShare:
		return d.rpcSiteShare(ctx, callerPID, req.Params)
	case ipc.OpSiteStopAll:
		return d.rpcSiteStopAll(ctx, callerPID)
	case ipc.OpSiteIdleStop:
		return d.rpcSiteIdleStop(ctx, callerPID, req.Params)
	case ipc.OpRuntimesList:
		return d.rpcRuntimesList(ctx)
	case ipc.OpSystemUpdateStatus:
		return d.rpcSystemUpdateStatus()
	case ipc.OpSystemUpdateStage:
		return d.rpcSystemUpdateStage(ctx, callerPID, req.Params)
	case ipc.OpSystemTrustCA:
		return d.rpcSystemTrustCA(ctx, callerPID)
	case ipc.OpSystemAutostartSet:
		return d.rpcSystemAutostartSet(callerPID, req.Params)
	case ipc.OpSystemDiagnosticsExport:
		return d.rpcSystemDiagnosticsExport(ctx, callerPID, req.Params)
	case ipc.OpSystemInitRuntimes:
		return d.rpcSystemInitRuntimes(ctx, callerPID, req.Params)
	case ipc.OpConfigThemeSet:
		return d.rpcConfigThemeSet(callerPID, req.Params)
	case ipc.OpConfigWorkspaceSet:
		return d.rpcConfigWorkspaceSet(callerPID, req.Params)
	default:
		return nil, ipc.NewError(ipc.CodeInvalidArgument, fmt.Sprintf("Unknown RPC op %q.", req.Op), "Use a supported sleek CLI command.", false)
	}
}

func (d *DaemonServer) rpcDaemonStatus(ctx context.Context) (ipc.DaemonStatusInfo, error) {
	d.reconcileManifests(ctx)
	sites, err := d.store.ListSites(ctx)
	if err != nil {
		return ipc.DaemonStatusInfo{}, err
	}

	caddySt := d.caddySvc.Status()
	mariaSt := d.mariadb.Status()

	d.mu.Lock()
	trayActive := d.tray != nil
	theme := d.cfg.Theme
	if theme == "" {
		theme = "system"
	}
	preferredEditor := d.cfg.PreferredEditor
	customEditorPath := d.cfg.CustomEditorPath
	backupExportDir := d.cfg.BackupExportDir
	cfgStartAtSignIn := d.cfg.StartAtSignIn
	runningCount := len(d.runningSites)
	allPIDs := []uint32{uint32(os.Getpid())}
	if caddySt.PID != 0 {
		allPIDs = append(allPIDs, caddySt.PID)
	}
	if mariaSt.PID != 0 {
		allPIDs = append(allPIDs, mariaSt.PID)
	}
	for _, rs := range d.runningSites {
		snap := rs.pool.Snapshot()
		allPIDs = append(allPIDs, snap.PIDs...)
	}
	d.mu.Unlock()

	taskRegistered, taskLogon := d.cachedTaskStatus()
	startAtSignIn := cfgStartAtSignIn || taskLogon
	caCertExists := domains.LocalCACertExists(d.paths)
	caTrusted := d.cachedLocalCATrusted(caCertExists)
	return ipc.DaemonStatusInfo{
		Running:           true,
		PID:               uint32(os.Getpid()),
		Version:           Version,
		Home:              d.paths.Home,
		HomeSource:        d.homeRes.Source,
		PipeName:          ipc.DefaultPipeName,
		StartedAt:         d.startedAt.Format(time.RFC3339),
		UptimeSeconds:     int64(time.Since(d.startedAt).Seconds()),
		DaemonRSSMB:       supervisor.ProcessRSSMB(uint32(os.Getpid())),
		TotalRSSMB:        supervisor.SumRSSMB(allPIDs...),
		Caddy:             caddySt,
		MariaDB:           mariaSt,
		SMTP:              d.smtpStatus(),
		RunningSites:      runningCount,
		TotalSites:        len(sites),
		AuditLogPath:      d.paths.AuditLogFile,
		TaskRegistered:    taskRegistered,
		StartAtSignIn:     startAtSignIn,
		TrayActive:        trayActive,
		Theme:             theme,
		PreferredEditor:   preferredEditor,
		CustomEditorPath:  customEditorPath,
		BackupExportDir:   backupExportDir,
		LocalCATrusted:    caTrusted,
		LocalCACertExists: caCertExists,
	}, nil
}

func (d *DaemonServer) cachedLocalCATrusted(certExists bool) bool {
	if !certExists {
		d.invalidateCATrustCache()
		return false
	}
	d.mu.Lock()
	if d.caTrustCached && time.Since(d.caTrustCheckedAt) < 30*time.Second {
		val := d.caTrustVal
		d.mu.Unlock()
		return val
	}
	gen := d.caTrustGen
	d.mu.Unlock()

	trusted := domains.IsLocalCATrusted(d.paths)
	d.mu.Lock()
	// Generation guard (L7): ignore result if invalidateCATrustCache() ran while the check was in flight.
	if d.caTrustGen == gen {
		d.caTrustCached = true
		d.caTrustVal = trusted
		d.caTrustCheckedAt = time.Now()
	}
	d.mu.Unlock()
	return trusted
}

func (d *DaemonServer) invalidateCATrustCache() {
	d.mu.Lock()
	d.caTrustGen++
	d.caTrustCached = false
	d.caTrustVal = false
	d.mu.Unlock()
}

// cachedTaskStatus avoids spawning schtasks.exe on every 6s Desktop refresh (M10).
func (d *DaemonServer) cachedTaskStatus() (bool, bool) {
	d.mu.Lock()
	if d.taskStatusCached && time.Since(d.taskStatusCheckedAt) < 5*time.Minute {
		reg, logon := d.taskStatusRegistered, d.taskStartAtLogon
		d.mu.Unlock()
		return reg, logon
	}
	d.mu.Unlock()

	info := daemon.QueryScheduledTask()
	d.mu.Lock()
	d.taskStatusCached = true
	d.taskStatusRegistered = info.Registered
	d.taskStartAtLogon = info.StartAtLogon
	d.taskStatusCheckedAt = time.Now()
	d.mu.Unlock()
	return info.Registered, info.StartAtLogon
}

func (d *DaemonServer) invalidateTaskStatusCache() {
	d.mu.Lock()
	d.taskStatusCached = false
	d.mu.Unlock()
}

// cachedSnapshotBytesLocked returns cached snapshot total bytes for slug (populated once until invalidated).
func (d *DaemonServer) cachedSnapshotBytesLocked(slug string, sp config.SitePaths) int64 {
	if b, ok := d.snapBytesCache[slug]; ok {
		return b
	}
	b := snapshot.TotalBytes(sp)
	d.snapBytesCache[slug] = b
	return b
}

// invalidateSnapshotCache clears the cached snapshot size for one site (or all sites if slug == "").
func (d *DaemonServer) invalidateSnapshotCache(slug string) {
	d.mu.Lock()
	if slug == "" {
		clear(d.snapBytesCache)
	} else {
		delete(d.snapBytesCache, slug)
	}
	d.mu.Unlock()
}

func (d *DaemonServer) rpcDaemonStop(callerPID uint32, rawParams json.RawMessage) (map[string]any, error) {
	var p ipc.DaemonStopParams
	if len(rawParams) > 0 {
		_ = json.Unmarshal(rawParams, &p)
	}
	details := "requested via Named Pipe"
	if p.Reason != "" {
		details = p.Reason
	}
	_ = d.audit.Log("daemon.stop_requested", callerPID, "", details)
	d.logger.Printf("daemon.stop requested by PID %d (%s)", callerPID, details)

	// Trigger shutdown right after this RPC response finishes flushing.
	go func() {
		time.Sleep(50 * time.Millisecond)
		if d.pipeSrv != nil {
			d.pipeSrv.Close()
		}
		if d.smtpSrv != nil {
			_ = d.smtpSrv.Stop()
		}
		if d.cancel != nil {
			d.cancel()
		}
	}()

	return map[string]any{
		"stopping": true,
		"pid":      uint32(os.Getpid()),
	}, nil
}

func (d *DaemonServer) rpcSiteList(ctx context.Context) ([]ipc.SiteSummary, error) {
	d.reconcileManifests(ctx)
	records, err := d.store.ListSites(ctx)
	if err != nil {
		return nil, err
	}

	latestWP := sites.GetLatestWPVersion(ctx, d.paths, false).LatestVersion

	// Snapshot running site pools and cached snapshot sizes under a brief lock
	// so disk I/O (manifest reads / snapshot walks) never blocks daemon.status or job.status.
	type poolSnap struct {
		ram            float64
		workersRunning int
		workersTarget  int
		respawns       uint64
	}
	d.mu.Lock()
	runningSnaps := make(map[string]poolSnap, len(d.runningSites))
	for slug, rs := range d.runningSites {
		snap := rs.pool.Snapshot()
		runningSnaps[slug] = poolSnap{
			ram:            snap.RAMMB,
			workersRunning: snap.WorkersRunning,
			workersTarget:  snap.WorkersTarget,
			respawns:       snap.Respawns,
		}
	}
	cachedSnaps := make(map[string]int64, len(d.snapBytesCache))
	for k, v := range d.snapBytesCache {
		cachedSnaps[k] = v
	}
	d.mu.Unlock()

	computedSnaps := make(map[string]int64)
	out := make([]ipc.SiteSummary, 0, len(records))
	for _, rec := range records {
		sp := d.paths.SitePathsFor(rec.Slug)
		wpVer := ""
		xdebugOn := false
		imagickOn := false
		idleStopMin := 0
		group := rec.Group
		var tags []ipc.SiteTagInfo
		if m, mErr := config.LoadSiteManifest(sp.ManifestFile); mErr == nil {
			wpVer = m.WPVersion
			xdebugOn = m.XdebugEnabled
			imagickOn = m.ImagickEnabled
			idleStopMin = m.IdleStopMinutes
			if m.Group != "" || group == "" {
				group = m.Group
			}
			for _, t := range m.Tags {
				tags = append(tags, ipc.SiteTagInfo{Name: t.Name, Color: t.Color})
			}
		}
		if len(tags) == 0 && rec.TagsJSON != "" && rec.TagsJSON != "[]" {
			_ = json.Unmarshal([]byte(rec.TagsJSON), &tags)
		}
		snapBytes, ok := cachedSnaps[rec.Slug]
		if !ok {
			snapBytes = snapshot.TotalBytes(sp)
			computedSnaps[rec.Slug] = snapBytes
		}
		snapMB := float64(snapBytes) / (1024 * 1024)
		sum := ipc.SiteSummary{
			Slug:              rec.Slug,
			URL:               siteURL(rec),
			Port:              rec.Port,
			Domain:            rec.Domain,
			HTTPSEnabled:      rec.HTTPSEnabled,
			HTTPSPort:         rec.HTTPSPort,
			Status:            "stopped",
			PHPVersion:        rec.PHPVersion,
			WPVersion:         wpVer,
			WPLatestVersion:   latestWP,
			WPUpdateAvailable: sites.IsVersionOutdated(wpVer, latestWP),
			DBMode:            rec.DBMode,
			DBVersion:         rec.DBVersion,
			Protected:         rec.Protected,
			XdebugEnabled:     xdebugOn,
			ImagickEnabled:    imagickOn,
			Group:             group,
			Tags:              tags,
			IdleStopMinutes:   idleStopMin,
			SnapshotsMB:       round2(snapMB),
		}
		if ps, ok := runningSnaps[rec.Slug]; ok {
			sum.Status = "running"
			sum.RAMMB = ps.ram
			sum.WorkersRunning = ps.workersRunning
			sum.WorkersTarget = ps.workersTarget
			sum.Respawns = ps.respawns
		}
		out = append(out, sum)
	}
	if len(computedSnaps) > 0 {
		d.mu.Lock()
		for k, v := range computedSnaps {
			if _, exists := d.snapBytesCache[k]; !exists {
				d.snapBytesCache[k] = v
			}
		}
		d.mu.Unlock()
	}
	return out, nil
}

func (d *DaemonServer) rpcSiteStatus(ctx context.Context, rawParams json.RawMessage) (ipc.SiteDetail, error) {
	var p ipc.SiteSlugParams
	if err := json.Unmarshal(rawParams, &p); err != nil || strings.TrimSpace(p.Slug) == "" {
		return ipc.SiteDetail{}, ipc.NewError(ipc.CodeInvalidArgument, "Missing site slug.", "Usage: slpress status <slug>", false)
	}
	if err := config.ValidateSlug(p.Slug); err != nil {
		return ipc.SiteDetail{}, err
	}

	d.reconcileManifests(ctx)
	rec, err := d.store.GetSite(ctx, p.Slug)
	if errors.Is(err, state.ErrSiteNotFound) {
		return ipc.SiteDetail{}, ipc.NewError(
			ipc.CodeSiteNotFound,
			fmt.Sprintf("Site %q not found.", p.Slug),
			"Run `slpress list` to see available sites.",
			false,
		)
	}
	if err != nil {
		return ipc.SiteDetail{}, err
	}

	sp := d.paths.SitePathsFor(rec.Slug)
	mariaSt := d.mariadb.Status()

	var (
		wpVer       string
		xdebugOn    bool
		imagickOn   bool
		idleStopMin int
		group       = rec.Group
		tags        []ipc.SiteTagInfo
		mounts      []ipc.MountInfo
	)
	if m, mErr := config.LoadSiteManifest(sp.ManifestFile); mErr == nil {
		wpVer = m.WPVersion
		xdebugOn = m.XdebugEnabled
		imagickOn = m.ImagickEnabled
		idleStopMin = m.IdleStopMinutes
		if m.Group != "" || group == "" {
			group = m.Group
		}
		for _, t := range m.Tags {
			tags = append(tags, ipc.SiteTagInfo{Name: t.Name, Color: t.Color})
		}
		for _, mnt := range m.Mounts {
			mounts = append(mounts, ipc.MountInfo{
				Name:       mnt.Name,
				Type:       mnt.Type,
				SourceDir:  mnt.SourceDir,
				TargetPath: mnt.TargetPath,
				CreatedAt:  mnt.CreatedAt,
			})
		}
	}
	if len(tags) == 0 && rec.TagsJSON != "" && rec.TagsJSON != "[]" {
		_ = json.Unmarshal([]byte(rec.TagsJSON), &tags)
	}
	latestWP := sites.GetLatestWPVersion(ctx, d.paths, false).LatestVersion
	d.mu.Lock()
	snapMB := float64(d.cachedSnapshotBytesLocked(rec.Slug, sp)) / (1024 * 1024)
	d.mu.Unlock()

	detail := ipc.SiteDetail{
		SiteSummary: ipc.SiteSummary{
			Slug:              rec.Slug,
			URL:               siteURL(rec),
			Port:              rec.Port,
			Domain:            rec.Domain,
			HTTPSEnabled:      rec.HTTPSEnabled,
			HTTPSPort:         rec.HTTPSPort,
			Status:            "stopped",
			PHPVersion:        rec.PHPVersion,
			WPVersion:         wpVer,
			WPLatestVersion:   latestWP,
			WPUpdateAvailable: sites.IsVersionOutdated(wpVer, latestWP),
			DBMode:            rec.DBMode,
			DBVersion:         rec.DBVersion,
			Protected:         rec.Protected,
			XdebugEnabled:     xdebugOn,
			ImagickEnabled:    imagickOn,
			Group:             group,
			Tags:              tags,
			IdleStopMinutes:   idleStopMin,
			SnapshotsMB:       round2(snapMB),
		},
		PublicDir:      sp.PublicDir,
		PHPIniPath:     sp.PHPIniFile,
		Mounts:         mounts,
		CaddyEndpoint:  d.caddySvc.Endpoint(),
		MariaDBRunning: mariaSt.Running,
		MariaDBPort:    mariaSt.Port,
		CreatedAt:      rec.CreatedAt,
		UpdatedAt:      rec.UpdatedAt,
	}

	d.mu.Lock()
	rs, running := d.runningSites[rec.Slug]
	d.mu.Unlock()

	if running {
		snap := rs.pool.Snapshot()
		detail.Status = "running"
		detail.RAMMB = snap.RAMMB
		detail.WorkersRunning = snap.WorkersRunning
		detail.WorkersTarget = snap.WorkersTarget
		detail.Respawns = snap.Respawns
		detail.WorkerPIDs = snap.PIDs
		detail.WorkerPorts = snap.Ports
		detail.LastRespawnMs = snap.LastRespawnMs
		detail.PHPIniPath = snap.PHPIniPath
		reachable, code, latMs := caddy.CheckSiteHTTPTarget(ctx, rec.Port, rec.Domain, rec.HTTPSEnabled, rec.HTTPSPort)
		detail.HTTPReachable = reachable
		detail.HTTPStatusCode = code
		detail.HTTPLatencyMs = latMs
	}

	return detail, nil
}

func (d *DaemonServer) rpcSiteStart(ctx context.Context, callerPID uint32, rawParams json.RawMessage) (any, error) {
	startT := time.Now()
	var p ipc.SiteSlugParams
	if err := json.Unmarshal(rawParams, &p); err != nil || strings.TrimSpace(p.Slug) == "" {
		return nil, ipc.NewError(ipc.CodeInvalidArgument, "Missing site slug.", "Usage: slpress start <slug>", false)
	}
	if err := config.ValidateSlug(p.Slug); err != nil {
		return nil, err
	}
	if p.Async {
		return d.startAsyncJob("site_start", p.Slug, "starting_site", func(jctx context.Context, _ func(string, int)) (any, error) {
			pSync := p
			pSync.Async = false
			raw, _ := json.Marshal(pSync)
			return d.rpcSiteStart(jctx, callerPID, raw)
		})
	}

	d.reconcileManifests(ctx)
	rec, err := d.store.GetSite(ctx, p.Slug)
	if errors.Is(err, state.ErrSiteNotFound) {
		return ipc.SiteActionResult{}, ipc.NewError(
			ipc.CodeSiteNotFound,
			fmt.Sprintf("Site %q not found.", p.Slug),
			"Run `slpress list` to see available sites.",
			false,
		)
	}
	if err != nil {
		return ipc.SiteActionResult{}, err
	}

	sp := d.paths.SitePathsFor(rec.Slug)
	lk, err := sites.AcquireSiteLock(ctx, rec.Slug, sp.LockFile, "slpress start "+rec.Slug, callerPID, sites.DefaultSiteLockTimeout)
	if err != nil {
		return ipc.SiteActionResult{}, err
	}
	defer lk.Release()

	return d.startSiteLocked(ctx, callerPID, rec, startT)
}

func (d *DaemonServer) startSiteLocked(ctx context.Context, callerPID uint32, rec state.SiteRecord, startT time.Time) (ipc.SiteActionResult, error) {
	d.mu.Lock()
	existing, ok := d.runningSites[rec.Slug]
	d.mu.Unlock()
	if ok {
		// Verify & heal shared MariaDB, Caddy (with all running site routes),
		// and PHP-CGI workers even when the slug is already tracked in d.runningSites.
		d.serviceMu.Lock()
		healedServices := make([]string, 0, 3)
		var coldMariaDB bool
		var mariaDBStartMs int64
		if strings.EqualFold(rec.DBMode, "mariadb") && !d.mariadb.Status().Running {
			if _, cold, ms, dbErr := d.mariadb.EnsureRunning(ctx, rec.DBVersion); dbErr != nil {
				d.serviceMu.Unlock()
				return ipc.SiteActionResult{}, dbErr
			} else {
				coldMariaDB = cold
				mariaDBStartMs = ms
				healedServices = append(healedServices, "mariadb")
				d.logger.Printf("healed shared MariaDB during start %s (%dms)", rec.Slug, ms)
			}
		}
		if existing.pool == nil || existing.pool.Snapshot().WorkersRunning == 0 {
			sp := d.paths.SitePathsFor(rec.Slug)
			manifest, mErr := config.LoadSiteManifest(sp.ManifestFile)
			if mErr == nil {
				workers := manifest.Workers
				if workers <= 0 {
					workers = d.cfg.PHPWorkersPerSite
					if workers <= 0 {
						workers = 2
					}
				}
				if newPool, pErr := supervisor.StartPHPPool(context.Background(), d.paths, manifest, sp, workers, d.job); pErr == nil {
					oldPool := existing.pool
					d.mu.Lock()
					if rs, still := d.runningSites[rec.Slug]; still {
						rs.pool = newPool
						existing = rs
					}
					d.mu.Unlock()
					if oldPool != nil {
						_ = oldPool.Stop()
					}
					healedServices = append(healedServices, "php-cgi")
				}
			}
		}
		if !d.caddySvc.Status().Running || len(healedServices) > 0 {
			if !d.caddySvc.Status().Running {
				healedServices = append(healedServices, "caddy")
			}
			if syncErr := d.syncAllRunningCaddyRoutes(ctx); syncErr != nil {
				d.serviceMu.Unlock()
				return ipc.SiteActionResult{}, syncErr
			}
		}
		d.serviceMu.Unlock()

		d.mu.Lock()
		snap := existing.pool.Snapshot()
		totalRAM := d.totalRAMLocked()
		d.mu.Unlock()

		msg := "Site is already running."
		if len(healedServices) > 0 {
			msg = fmt.Sprintf("Site was active; recovered unhealthy service(s): %s.", strings.Join(healedServices, ", "))
			_ = d.audit.Log("site.start.healed", callerPID, rec.Slug, fmt.Sprintf("healed=%s", strings.Join(healedServices, ",")))
		}
		return ipc.SiteActionResult{
			Slug:           rec.Slug,
			Status:         "running",
			URL:            siteURL(rec),
			Port:           rec.Port,
			DurationMs:     time.Since(startT).Milliseconds(),
			ColdMariaDB:    coldMariaDB,
			MariaDBStartMs: mariaDBStartMs,
			SiteRAMMB:      snap.RAMMB,
			TotalRAMMB:     totalRAM,
			Message:        msg,
		}, nil
	}

	sp := d.paths.SitePathsFor(rec.Slug)
	manifest, mErr := config.LoadSiteManifest(sp.ManifestFile)
	if mErr != nil {
		// Fall back to state.db record if sleek.site.toml is missing.
		manifest = config.SiteManifest{
			Slug:              rec.Slug,
			Port:              rec.Port,
			Domain:            rec.Domain,
			HTTPSEnabled:      rec.HTTPSEnabled,
			PHPVersion:        rec.PHPVersion,
			DBMode:            rec.DBMode,
			DBVersion:         rec.DBVersion,
			Protected:         rec.Protected,
			MemoryLimit:       "256M",
			MaxExecutionTime:  120,
			UploadMaxFilesize: "128M",
			Workers:           d.cfg.PHPWorkersPerSite,
			CreatedAt:         rec.CreatedAt,
			UpdatedAt:         rec.UpdatedAt,
		}
	}
	if manifest.Workers <= 0 {
		manifest.Workers = d.cfg.PHPWorkersPerSite
		if manifest.Workers <= 0 {
			manifest.Workers = 2
		}
	}

	if _, err := os.Stat(sp.PublicDir); err != nil {
		return ipc.SiteActionResult{}, ipc.NewError(
			ipc.CodeInternalError,
			fmt.Sprintf("Site public directory %s does not exist.", sp.PublicDir),
			"Verify site files in <SLPRESS_HOME>\\sites\\<slug>\\public.",
			false,
		)
	}

	// Verify target site HTTP port is free before launching workers.
	if !supervisor.IsLocalPortFree(rec.Port) {
		owner := supervisor.DescribePortOwner(rec.Port)
		return ipc.SiteActionResult{}, ipc.NewError(
			ipc.CodePortInUse,
			fmt.Sprintf("Port %d is used by %s.", rec.Port, owner),
			fmt.Sprintf("Run `slpress port %s auto` to move the site to a free port.", rec.Slug),
			false,
		)
	}

	// 1. Start shared MariaDB if this site uses MariaDB.
	var (
		coldMariaDB    bool
		mariaDBStartMs int64
	)
	if strings.EqualFold(rec.DBMode, "mariadb") {
		_, cold, ms, dbErr := d.mariadb.EnsureRunning(ctx, rec.DBVersion)
		if dbErr != nil {
			return ipc.SiteActionResult{}, dbErr
		}
		coldMariaDB = cold
		mariaDBStartMs = ms
	}

	// 2. Start supervised PHP-CGI pool inside Windows Job Object.
	phpT := time.Now()
	pool, err := supervisor.StartPHPPool(context.Background(), d.paths, manifest, sp, manifest.Workers, d.job)
	if err != nil {
		d.stopIdleMariaDBIfUnused(ctx)
		return ipc.SiteActionResult{}, err
	}
	phpStartMs := time.Since(phpT).Milliseconds()

	// 3. Add/reload Caddy FastCGI route over AF_UNIX admin socket (injecting host key paths strictly outside public/).
	caddyReloadMs, err := d.caddySvc.UpsertRoute(ctx, caddy.SiteRoute{
		Slug:             rec.Slug,
		Port:             rec.Port,
		Domain:           rec.Domain,
		HTTPSEnabled:     rec.HTTPSEnabled,
		HTTPSPort:        rec.HTTPSPort,
		PublicDir:        sp.PublicDir,
		FastCGIUpstreams: pool.Upstreams(),
		FastCGIEnv:       d.siteFastCGIEnv(sp),
	})
	if err != nil {
		_ = pool.Stop()
		d.stopIdleMariaDBIfUnused(ctx)
		return ipc.SiteActionResult{}, err
	}

	d.mu.Lock()
	now := time.Now()
	d.runningSites[rec.Slug] = &runningSite{
		slug:         rec.Slug,
		dbMode:       rec.DBMode,
		dbVersion:    rec.DBVersion,
		port:         rec.Port,
		pool:         pool,
		started:      now,
		lastActivity: now,
	}
	snap := pool.Snapshot()
	totalRAM := d.totalRAMLocked()
	d.mu.Unlock()

	_ = d.store.UpdateSiteStatus(ctx, rec.Slug, "running")
	_ = d.audit.Log("site.start", callerPID, rec.Slug, fmt.Sprintf("url=%s php=%s db=%s/%s cold_mariadb=%v duration_ms=%d",
		siteURL(rec), rec.PHPVersion, rec.DBMode, rec.DBVersion, coldMariaDB, time.Since(startT).Milliseconds()))
	d.logger.Printf("started site %s on %s (php=%s, workers=%d, cold_mariadb=%v, total_ms=%d)",
		rec.Slug, siteURL(rec), rec.PHPVersion, snap.WorkersRunning, coldMariaDB, time.Since(startT).Milliseconds())

	return ipc.SiteActionResult{
		Slug:           rec.Slug,
		Status:         "running",
		URL:            siteURL(rec),
		Port:           rec.Port,
		DurationMs:     time.Since(startT).Milliseconds(),
		ColdMariaDB:    coldMariaDB,
		MariaDBStartMs: mariaDBStartMs,
		PHPStartMs:     phpStartMs,
		CaddyReloadMs:  caddyReloadMs,
		SiteRAMMB:      snap.RAMMB,
		TotalRAMMB:     totalRAM,
	}, nil
}

func (d *DaemonServer) rpcSiteStop(ctx context.Context, callerPID uint32, rawParams json.RawMessage) (any, error) {
	startT := time.Now()
	var p ipc.SiteSlugParams
	if err := json.Unmarshal(rawParams, &p); err != nil || strings.TrimSpace(p.Slug) == "" {
		return nil, ipc.NewError(ipc.CodeInvalidArgument, "Missing site slug.", "Usage: slpress stop <slug>", false)
	}
	if err := config.ValidateSlug(p.Slug); err != nil {
		return nil, err
	}
	if p.Async {
		return d.startAsyncJob("site_stop", p.Slug, "stopping_site", func(jctx context.Context, _ func(string, int)) (any, error) {
			pSync := p
			pSync.Async = false
			raw, _ := json.Marshal(pSync)
			return d.rpcSiteStop(jctx, callerPID, raw)
		})
	}

	d.reconcileManifests(ctx)
	rec, err := d.store.GetSite(ctx, p.Slug)
	if errors.Is(err, state.ErrSiteNotFound) {
		return ipc.SiteActionResult{}, ipc.NewError(
			ipc.CodeSiteNotFound,
			fmt.Sprintf("Site %q not found.", p.Slug),
			"Run `slpress list` to see available sites.",
			false,
		)
	}
	if err != nil {
		return ipc.SiteActionResult{}, err
	}

	sp := d.paths.SitePathsFor(rec.Slug)
	lk, err := sites.AcquireSiteLock(ctx, rec.Slug, sp.LockFile, "slpress stop "+rec.Slug, callerPID, sites.DefaultSiteLockTimeout)
	if err != nil {
		return ipc.SiteActionResult{}, err
	}
	defer lk.Release()

	return d.stopSiteLocked(ctx, callerPID, rec, startT)
}

func (d *DaemonServer) stopSiteLocked(ctx context.Context, callerPID uint32, rec state.SiteRecord, startT time.Time) (ipc.SiteActionResult, error) {
	// Always tear down any active preview tunnel when stopping a site.
	d.stopPreviewSession(ctx, rec.Slug, callerPID, "site_stop")

	d.mu.Lock()
	rs, running := d.runningSites[rec.Slug]
	if running {
		delete(d.runningSites, rec.Slug)
	}
	ap, hasAdminerPool := d.adminerPools[rec.Slug]
	if hasAdminerPool {
		delete(d.adminerPools, rec.Slug)
	}
	d.mu.Unlock()
	if hasAdminerPool && ap != nil {
		_ = ap.Stop()
	}

	if !running {
		_ = d.store.UpdateSiteStatus(ctx, rec.Slug, "stopped")
		d.mu.Lock()
		totalRAM := d.totalRAMLocked()
		d.mu.Unlock()
		return ipc.SiteActionResult{
			Slug:       rec.Slug,
			Status:     "stopped",
			URL:        siteURL(rec),
			Port:       rec.Port,
			DurationMs: time.Since(startT).Milliseconds(),
			TotalRAMMB: totalRAM,
			Message:    "Site was already stopped.",
		}, nil
	}

	// 1. Remove route from Caddy (stops Caddy automatically if this was the last running site).
	if err := d.caddySvc.RemoveRoute(ctx, rec.Slug); err != nil {
		d.logger.Printf("caddy remove route %s error: %v", rec.Slug, err)
	}

	// 2. Stop supervised PHP-CGI pool cleanly.
	if err := rs.pool.Stop(); err != nil {
		d.logger.Printf("php pool stop %s error: %v", rec.Slug, err)
	}

	// 3. If no remaining running MariaDB sites exist, stop shared MariaDB to restore < 25 MB idle RAM.
	d.stopIdleMariaDBIfUnused(ctx)

	_ = d.store.UpdateSiteStatus(ctx, rec.Slug, "stopped")
	_ = d.audit.Log("site.stop", callerPID, rec.Slug, fmt.Sprintf("duration_ms=%d", time.Since(startT).Milliseconds()))
	d.logger.Printf("stopped site %s (duration_ms=%d)", rec.Slug, time.Since(startT).Milliseconds())

	d.mu.Lock()
	totalRAM := d.totalRAMLocked()
	d.mu.Unlock()
	debug.FreeOSMemory()

	return ipc.SiteActionResult{
		Slug:       rec.Slug,
		Status:     "stopped",
		URL:        siteURL(rec),
		Port:       rec.Port,
		DurationMs: time.Since(startT).Milliseconds(),
		TotalRAMMB: totalRAM,
	}, nil
}

func (d *DaemonServer) rpcSiteCreate(ctx context.Context, callerPID uint32, rawParams json.RawMessage) (any, error) {
	var p ipc.SiteCreateParams
	if err := json.Unmarshal(rawParams, &p); err != nil || strings.TrimSpace(p.Slug) == "" {
		return nil, ipc.NewError(ipc.CodeInvalidArgument, "Missing site slug.", "Usage: slpress create <slug> [--db mariadb|sqlite] [--php 8.4]", false)
	}
	if err := config.ValidateSlug(p.Slug); err != nil {
		return nil, err
	}
	// Fast-fail invalid admin email/username before queueing async job or extracting WP.
	if err := sites.ValidateAdminCredentials(p.AdminUser, p.AdminEmail); err != nil {
		return nil, err
	}
	if p.Async {
		// Fast fail validation before queueing background job.
		d.reconcileManifests(ctx)
		if _, err := d.store.GetSite(ctx, p.Slug); err == nil {
			return nil, ipc.NewError(
				ipc.CodeInvalidArgument,
				fmt.Sprintf("Site %q already exists.", p.Slug),
				fmt.Sprintf("Choose another slug or delete it first with `slpress delete %s`.", p.Slug),
				false,
			)
		}
		initialStage := "preparing_database"
		if !p.PortOnly {
			initialStage = "waiting_for_uac_hosts"
		}
		return d.startAsyncJob("site_create", p.Slug, initialStage, func(jctx context.Context, setStage func(string, int)) (any, error) {
			pSync := p
			pSync.Async = false
			return d.executeSiteCreate(jctx, callerPID, pSync, setStage)
		})
	}
	// Detach sync create provisioning & rollback from client pipe disconnect so an
	// interrupted CLI process never aborts cleanup or leaves orphan sites\<slug> directories.
	detachedCtx, detachedCancel := context.WithTimeout(context.Background(), 15*time.Minute)
	defer detachedCancel()
	return d.executeSiteCreate(detachedCtx, callerPID, p, nil)
}

func (d *DaemonServer) executeSiteCreate(ctx context.Context, callerPID uint32, p ipc.SiteCreateParams, setStage func(string, int)) (ipc.SiteCreateResult, error) {
	startT := time.Now()
	report := func(stage string, progress int) {
		if setStage != nil {
			setStage(stage, progress)
		}
	}

	d.reconcileManifests(ctx)
	if _, err := d.store.GetSite(ctx, p.Slug); err == nil {
		return ipc.SiteCreateResult{}, ipc.NewError(
			ipc.CodeInvalidArgument,
			fmt.Sprintf("Site %q already exists.", p.Slug),
			fmt.Sprintf("Choose another slug or delete it first with `slpress delete %s`.", p.Slug),
			false,
		)
	}

	wantHTTPS := !p.PortOnly

	// If --blueprint <name> was specified, provision directly from the saved blueprint archive
	// (regenerates 8 fresh WP salts + runs 3-pass ReplaceSiteURL + installs host-gated MU-plugins).
	if strings.TrimSpace(p.Blueprint) != "" {
		normGroup, gErr := config.NormalizeSiteGroup(p.Group)
		if gErr != nil {
			return ipc.SiteCreateResult{}, gErr
		}
		impRes, impErr := d.executeSiteImportArchive(ctx, callerPID, ipc.SiteImportParams{
			Slug:       p.Slug,
			PHPVersion: p.PHPVersion,
			DBMode:     p.DBMode,
			HTTPS:      wantHTTPS,
			PortOnly:   p.PortOnly,
			TLD:        p.TLD,
			NoStart:    p.NoStart,
		}, strings.TrimSpace(p.Blueprint), setStage)
		if impErr != nil {
			return ipc.SiteCreateResult{}, impErr
		}
		if normGroup != "" {
			sp := d.paths.SitePathsFor(impRes.Slug)
			if m, mErr := config.LoadSiteManifest(sp.ManifestFile); mErr == nil {
				m.Group = normGroup
				m.UpdatedAt = time.Now().UTC().Format(time.RFC3339)
				_ = config.SaveSiteManifest(sp.ManifestFile, m)
			}
			if rec, rErr := d.store.GetSite(ctx, impRes.Slug); rErr == nil {
				rec.Group = normGroup
				rec.UpdatedAt = time.Now().UTC().Format(time.RFC3339)
				_ = d.store.UpsertSite(ctx, rec)
			}
		}
		var siteRAM, totalRAM float64
		d.mu.Lock()
		if rs, ok := d.runningSites[impRes.Slug]; ok {
			siteRAM = rs.pool.Snapshot().RAMMB
		}
		totalRAM = d.totalRAMLocked()
		d.mu.Unlock()
		return ipc.SiteCreateResult{
			Slug:         impRes.Slug,
			URL:          impRes.URL,
			Port:         impRes.Port,
			HTTPSEnabled: impRes.HTTPSEnabled,
			DBMode:       impRes.DBMode,
			DBVersion:    impRes.DBVersion,
			PHPVersion:   impRes.PHPVersion,
			WPVersion:    impRes.WPVersion,
			Status:       impRes.Status,
			DurationMs:   time.Since(startT).Milliseconds(),
			SiteRAMMB:    siteRAM,
			TotalRAMMB:   totalRAM,
		}, nil
	}

	// Reserve the allocated site port immediately under the daemon allocator lock so
	// concurrent creates/imports/clones can never pick the same port and hit UNIQUE constraint.
	reservedPort, err := d.reserveSitePort(ctx, p.Slug)
	if err != nil {
		return ipc.SiteCreateResult{}, err
	}
	defer d.releaseReservedPort(reservedPort, p.Slug)

	// Default to https://<slug>.test (like LocalWP), falling back cleanly to localhost port mode
	// if Windows UAC is declined, elevation is unavailable, or ports 443 and 8443 are both busy.
	var (
		preDomain    string
		preHTTPS     bool
		preHTTPSPort int
		caWarning    string
		fallbackNote string
	)
	if wantHTTPS {
		report("waiting_for_uac_hosts", 10)
		dom, dErr := domains.BuildPrettyDomain(p.Slug, p.TLD)
		if dErr != nil {
			return ipc.SiteCreateResult{}, dErr
		}
		hp, fbNote, pErr := domains.ChooseHTTPSPort(d.caddySvc.OwnsHTTPSPort(443))
		if pErr != nil {
			caWarning = fmt.Sprintf("Created in localhost port mode; local HTTPS skipped (%s). You can enable https://%s anytime from site Overview.", ipc.AsAPIError(pErr).Message, dom)
		} else if hErr := domains.UpdateHostsEntry(domains.DefaultWindowsHostsPath, dom, true, d.paths.TmpDir, true); hErr != nil {
			caWarning = fmt.Sprintf("Created in localhost port mode; local HTTPS skipped (%s). You can enable https://%s anytime from site Overview.", ipc.AsAPIError(hErr).Message, dom)
		} else {
			preDomain = dom
			preHTTPS = true
			preHTTPSPort = hp
			fallbackNote = fbNote
			caWarning = domains.ConsumeOneTimeCAWarning(d.paths)
		}
	}

	prov, err := sites.ProvisionSite(ctx, d.paths, d.cfg, d.mariadb, sites.CreateOptions{
		Slug:       p.Slug,
		DBMode:     p.DBMode,
		PHPVersion: p.PHPVersion,
		HTTPS:      preHTTPS,
		Domain:     preDomain,
		HTTPSPort:  preHTTPSPort,
		Title:      p.Title,
		AdminUser:  p.AdminUser,
		AdminPass:  p.AdminPass,
		AdminEmail: p.AdminEmail,
		Group:      p.Group,
		FixedPort:  reservedPort,
		OnProgress: report,
	})
	if err != nil {
		if preHTTPS && preDomain != "" {
			_ = domains.UpdateHostsEntry(domains.DefaultWindowsHostsPath, preDomain, false, d.paths.TmpDir, true)
		}
		d.stopIdleMariaDBIfUnused(ctx)
		return ipc.SiteCreateResult{}, err
	}

	rec := state.SiteRecord{
		Slug:         prov.Manifest.Slug,
		Port:         prov.Manifest.Port,
		Domain:       prov.Manifest.Domain,
		HTTPSEnabled: prov.Manifest.HTTPSEnabled,
		HTTPSPort:    prov.Manifest.HTTPSPort,
		PHPVersion:   prov.Manifest.PHPVersion,
		DBMode:       prov.Manifest.DBMode,
		DBVersion:    prov.Manifest.DBVersion,
		Protected:    prov.Manifest.Protected,
		Group:        prov.Manifest.Group,
		Status:       "stopped",
		CreatedAt:    prov.Manifest.CreatedAt,
		UpdatedAt:    prov.Manifest.UpdatedAt,
	}
	if err := d.store.UpsertSite(ctx, rec); err != nil {
		// Roll back files and DB if state.db registration fails so zero orphan dir remains.
		if strings.EqualFold(prov.Manifest.DBMode, "mariadb") {
			if mPort, _, _, mErr := d.mariadb.EnsureRunning(context.Background(), prov.Manifest.DBVersion); mErr == nil {
				if rootPW, rErr := d.mariadb.RootPassword(); rErr == nil {
					_ = sites.DropMariaDBSite(context.Background(), d.paths, prov.Manifest.DBVersion, mPort, rootPW, prov.Manifest.Slug)
				}
			}
		}
		_ = os.Remove(prov.SitePaths.HostKeyFile)
		_ = os.Remove(prov.SitePaths.LoginTokFile)
		_ = sites.SafeRemoveSiteDir(prov.SitePaths.Root)
		if preHTTPS && preDomain != "" {
			_ = domains.UpdateHostsEntry(domains.DefaultWindowsHostsPath, preDomain, false, d.paths.TmpDir, true)
		}
		d.stopIdleMariaDBIfUnused(context.Background())
		return ipc.SiteCreateResult{}, err
	}

	status := "stopped"
	var siteRAM, totalRAM float64
	if !p.NoStart {
		report("starting_site", 86)
		lk, lkErr := sites.AcquireSiteLock(ctx, rec.Slug, prov.SitePaths.LockFile, "slpress create "+rec.Slug, callerPID, sites.DefaultSiteLockTimeout)
		if lkErr != nil {
			d.stopIdleMariaDBIfUnused(ctx)
			return ipc.SiteCreateResult{}, lkErr
		}
		startRes, startErr := d.startSiteLocked(ctx, callerPID, rec, startT)
		_ = lk.Release()
		if startErr != nil {
			d.stopIdleMariaDBIfUnused(ctx)
			return ipc.SiteCreateResult{}, startErr
		}
		status = startRes.Status
		siteRAM = startRes.SiteRAMMB
		totalRAM = startRes.TotalRAMMB

		// Trust Caddy's local Root CA on first HTTPS site (zero UAC on subsequent sites once trusted).
		if rec.HTTPSEnabled {
			report("trusting_local_ssl", 94)
			trusted, tWarn := domains.TrustLocalCA(ctx, d.paths)
			d.invalidateCATrustCache()
			if !trusted && tWarn != "" {
				if caWarning != "" {
					caWarning += " " + tWarn
				} else {
					caWarning = tWarn
				}
			}
		}
	} else {
		d.stopIdleMariaDBIfUnused(ctx)
		d.mu.Lock()
		totalRAM = d.totalRAMLocked()
		d.mu.Unlock()
	}
	if fallbackNote != "" {
		if caWarning != "" {
			caWarning = fallbackNote + " " + caWarning
		} else {
			caWarning = fallbackNote
		}
	}

	_ = d.audit.Log("site.create", callerPID, rec.Slug, fmt.Sprintf("url=%s php=%s db=%s/%s wp=%s cached=%v duration_ms=%d",
		siteURL(rec), rec.PHPVersion, rec.DBMode, rec.DBVersion, prov.Manifest.WPVersion, prov.WPCoreCached, time.Since(startT).Milliseconds()))
	d.logger.Printf("created site %s on %s (php=%s, db=%s/%s, wp=%s, cached=%v, total_ms=%d)",
		rec.Slug, siteURL(rec), rec.PHPVersion, rec.DBMode, rec.DBVersion, prov.Manifest.WPVersion, prov.WPCoreCached, time.Since(startT).Milliseconds())

	return ipc.SiteCreateResult{
		Slug:          rec.Slug,
		URL:           siteURL(rec),
		Port:          rec.Port,
		Domain:        rec.Domain,
		HTTPSEnabled:  rec.HTTPSEnabled,
		HTTPSPort:     rec.HTTPSPort,
		Status:        status,
		PHPVersion:    rec.PHPVersion,
		DBMode:        rec.DBMode,
		DBVersion:     rec.DBVersion,
		DBName:        prov.Manifest.DBName,
		DBUser:        prov.Manifest.DBUser,
		DBROUser:      prov.Manifest.DBROUser,
		WPVersion:     prov.Manifest.WPVersion,
		AdminUser:     prov.AdminUser,
		AdminPassword: prov.AdminPassword,
		AdminEmail:    prov.AdminEmail,
		WPCoreCached:  prov.WPCoreCached,
		Notice:        prov.SQLiteNotice,
		CAWarning:     caWarning,
		DurationMs:    time.Since(startT).Milliseconds(),
		SiteRAMMB:     siteRAM,
		TotalRAMMB:    totalRAM,
	}, nil
}

func (d *DaemonServer) rpcSiteDelete(ctx context.Context, callerPID uint32, rawParams json.RawMessage) (ipc.SiteDeleteResult, error) {
	startT := time.Now()
	var p ipc.SiteSlugParams
	if err := json.Unmarshal(rawParams, &p); err != nil || strings.TrimSpace(p.Slug) == "" {
		return ipc.SiteDeleteResult{}, ipc.NewError(ipc.CodeInvalidArgument, "Missing site slug.", "Usage: slpress delete <slug>", false)
	}
	if err := config.ValidateSlug(p.Slug); err != nil {
		return ipc.SiteDeleteResult{}, err
	}

	d.reconcileManifests(ctx)
	rec, err := d.store.GetSite(ctx, p.Slug)
	if errors.Is(err, state.ErrSiteNotFound) {
		return ipc.SiteDeleteResult{}, ipc.NewError(
			ipc.CodeSiteNotFound,
			fmt.Sprintf("Site %q not found.", p.Slug),
			"Run `slpress list` to see available sites.",
			false,
		)
	}
	if err != nil {
		return ipc.SiteDeleteResult{}, err
	}
	if rec.Protected {
		return ipc.SiteDeleteResult{}, ipc.NewError(
			ipc.CodeProtectedSiteBlocked,
			fmt.Sprintf("Site %q is protected and cannot be deleted.", rec.Slug),
			fmt.Sprintf("Unlock manually with `slpress protect %s off` before deleting.", rec.Slug),
			false,
		)
	}

	sp := d.paths.SitePathsFor(rec.Slug)
	if !p.ConfirmManualSnapshots {
		if manualCount := snapshot.CountManual(sp); manualCount > 0 {
			return ipc.SiteDeleteResult{}, ipc.NewError(
				ipc.CodeHumanConfirmRequired,
				fmt.Sprintf("Site %q has %d manual snapshot(s) that would be permanently deleted.", rec.Slug, manualCount),
				fmt.Sprintf("Delete manual snapshots first (`slpress snapshot list %s` / `slpress snapshot delete %s <id>`) or confirm interactively in a terminal.", rec.Slug, rec.Slug),
				false,
			)
		}
	}

	lk, err := sites.AcquireSiteLock(ctx, rec.Slug, sp.LockFile, "sleek delete "+rec.Slug, callerPID, sites.DefaultSiteLockTimeout)
	if err != nil {
		return ipc.SiteDeleteResult{}, err
	}

	// Count mounted junctions before removal.
	unlinkedCount := 0
	if m, mErr := config.LoadSiteManifest(sp.ManifestFile); mErr == nil {
		unlinkedCount = len(m.Mounts)
	}

	// 1. Stop site if running.
	if _, err := d.stopSiteLocked(ctx, callerPID, rec, startT); err != nil {
		_ = lk.Release()
		return ipc.SiteDeleteResult{}, err
	}

	// 2. If MariaDB mode, drop database & RW/RO users cleanly.
	dbDropped := false
	if strings.EqualFold(rec.DBMode, "mariadb") {
		mPort, _, _, dbErr := d.mariadb.EnsureRunning(ctx, rec.DBVersion)
		if dbErr != nil {
			_ = lk.Release()
			return ipc.SiteDeleteResult{}, dbErr
		}
		rootPW, pwErr := d.mariadb.RootPassword()
		if pwErr != nil {
			d.stopIdleMariaDBIfUnused(ctx)
			_ = lk.Release()
			return ipc.SiteDeleteResult{}, pwErr
		}
		if dropErr := sites.DropMariaDBSite(ctx, d.paths, rec.DBVersion, mPort, rootPW, rec.Slug); dropErr != nil {
			d.stopIdleMariaDBIfUnused(ctx)
			_ = lk.Release()
			return ipc.SiteDeleteResult{}, dropErr
		}
		dbDropped = true
		d.stopIdleMariaDBIfUnused(ctx)
	}

	// 3. Remove host key, login token, Adminer wrapper/token, and any managed hosts entry strictly outside public/.
	_ = os.Remove(sp.HostKeyFile)
	_ = os.Remove(sp.LoginTokFile)
	_ = os.Remove(filepath.Join(d.paths.TokensDir, rec.Slug+"-adminer.json"))
	_ = os.RemoveAll(filepath.Join(d.paths.AdminerServiceDir, rec.Slug))
	if rec.Domain != "" {
		// Remove managed <slug>.test from Windows hosts cleanly on delete (elevating only if actually present).
		if hErr := domains.UpdateHostsEntry(domains.DefaultWindowsHostsPath, rec.Domain, false, d.paths.TmpDir, true); hErr != nil {
			d.logger.Printf("warning: could not remove %s from Windows hosts during delete %s: %v", rec.Domain, rec.Slug, hErr)
		}
	}

	// 4. Release LockFileEx handle right before deleting the site directory tree.
	_ = lk.Release()

	// 5. Junction-safe removal: checks FILE_ATTRIBUTE_REPARSE_POINT and unlinks ONLY junctions!
	if err := sites.SafeRemoveSiteDir(sp.Root); err != nil {
		return ipc.SiteDeleteResult{}, ipc.NewError(
			ipc.CodeInternalError,
			fmt.Sprintf("Failed to remove site directory %s: %v", sp.Root, err),
			"Close any editors or terminals holding open handles inside the site directory and retry.",
			true,
		)
	}

	// 6. Remove from state.db and audit.
	if err := d.store.DeleteSite(ctx, rec.Slug); err != nil {
		return ipc.SiteDeleteResult{}, err
	}
	d.invalidateSnapshotCache(rec.Slug)
	_ = d.audit.Log("site.delete", callerPID, rec.Slug, fmt.Sprintf("db_dropped=%v unlinked_junctions=%d duration_ms=%d",
		dbDropped, unlinkedCount, time.Since(startT).Milliseconds()))
	d.logger.Printf("deleted site %s (db_dropped=%v, unlinked_junctions=%d, total_ms=%d)",
		rec.Slug, dbDropped, unlinkedCount, time.Since(startT).Milliseconds())

	d.mu.Lock()
	totalRAM := d.totalRAMLocked()
	d.mu.Unlock()
	debug.FreeOSMemory()

	return ipc.SiteDeleteResult{
		Slug:              rec.Slug,
		Deleted:           true,
		UnlinkedJunctions: unlinkedCount,
		DBDropped:         dbDropped,
		DurationMs:        time.Since(startT).Milliseconds(),
		TotalRAMMB:        totalRAM,
	}, nil
}

func (d *DaemonServer) rpcSiteWP(ctx context.Context, callerPID uint32, rawParams json.RawMessage) (any, error) {
	var p ipc.SiteWPParams
	if err := json.Unmarshal(rawParams, &p); err != nil {
		return nil, ipc.NewError(ipc.CodeInvalidArgument, "Invalid WP-CLI parameters.", "Usage: slpress wp [slug] -- <args...>", false)
	}
	if len(p.Args) == 0 {
		return nil, ipc.NewError(ipc.CodeInvalidArgument, "Missing WP-CLI arguments after `--`.", "Usage: slpress wp [slug] -- <args...>", false)
	}
	if p.FromMCP && strings.TrimSpace(p.Slug) != "" && config.ValidateSlug(strings.TrimSpace(p.Slug)) == nil {
		spCheck := d.paths.SitePathsFor(strings.TrimSpace(p.Slug))
		mCheck, _ := config.LoadSiteManifest(spCheck.ManifestFile)
		if !mCheck.AllowAISecrets {
			if blockedCmd, blocked := sites.IsBlockedMCPWPCLICommand(p.Args); blocked {
				return nil, ipc.NewError(
					ipc.CodeProtectedSiteBlocked,
					fmt.Sprintf("WP-CLI %q is refused over MCP while allow_ai_secrets is false because arbitrary PHP execution can bypass secret redaction.", blockedCmd),
					"Set allow_ai_secrets = true in sleek.site.toml to allow eval/eval-file/shell over MCP, or use a structured WP-CLI subcommand.",
					false,
				)
			}
		}
	}
	if p.Async {
		return d.startAsyncJob("wp_cli", strings.TrimSpace(p.Slug), "running_wp_cli", func(jctx context.Context, _ func(string, int)) (any, error) {
			pSync := p
			pSync.Async = false
			raw, _ := json.Marshal(pSync)
			return d.rpcSiteWP(jctx, callerPID, raw)
		})
	}

	d.reconcileManifests(ctx)

	slug := strings.TrimSpace(p.Slug)
	if slug == "" {
		manifests := d.loadAllManifests(ctx)
		detected, err := sites.DetectSiteFromCWD(p.CWD, manifests, d.paths)
		if err != nil {
			return ipc.SiteWPResult{}, err
		}
		slug = detected
	}
	if err := config.ValidateSlug(slug); err != nil {
		return ipc.SiteWPResult{}, err
	}

	rec, err := d.store.GetSite(ctx, slug)
	if errors.Is(err, state.ErrSiteNotFound) {
		return ipc.SiteWPResult{}, ipc.NewError(
			ipc.CodeSiteNotFound,
			fmt.Sprintf("Site %q not found.", slug),
			"Run `slpress list` to see available sites.",
			false,
		)
	}
	if err != nil {
		return ipc.SiteWPResult{}, err
	}

	sp := d.paths.SitePathsFor(rec.Slug)
	manifest, mErr := config.LoadSiteManifest(sp.ManifestFile)
	if mErr != nil {
		manifest = config.SiteManifest{
			Slug:       rec.Slug,
			Port:       rec.Port,
			PHPVersion: rec.PHPVersion,
			DBMode:     rec.DBMode,
			DBVersion:  rec.DBVersion,
			Protected:  rec.Protected,
		}
	}

	// Serialize WP-CLI execution via Win32 LockFileEx (30s -> SITE_BUSY).
	cmdLabel := "slpress wp " + rec.Slug + " -- " + strings.Join(p.Args, " ")
	if len(cmdLabel) > 120 {
		cmdLabel = cmdLabel[:120] + "..."
	}
	lk, err := sites.AcquireSiteLock(ctx, rec.Slug, sp.LockFile, cmdLabel, callerPID, sites.DefaultSiteLockTimeout)
	if err != nil {
		return ipc.SiteWPResult{}, err
	}
	defer lk.Release()

	// Refuse eval, eval-file, shell, and --exec/--require over MCP unless allow_ai_secrets = true.
	if p.FromMCP && !manifest.AllowAISecrets {
		if blockedCmd, blocked := sites.IsBlockedMCPWPCLICommand(p.Args); blocked {
			return ipc.SiteWPResult{}, ipc.NewError(
				ipc.CodeProtectedSiteBlocked,
				fmt.Sprintf("WP-CLI %q is refused over MCP while allow_ai_secrets is false because arbitrary PHP execution can bypass secret redaction.", blockedCmd),
				"Set allow_ai_secrets = true in sleek.site.toml to allow eval/eval-file/shell over MCP, or use a structured WP-CLI subcommand.",
				false,
			)
		}
	}

	// Check protected-site guardrail: strict read-only whitelist + --skip-plugins --skip-themes on protected sites.
	isRisky, needsFiles, autoLabel := snapshot.IsRiskyWPCLIWrite(p.Args)
	execArgs := p.Args
	if rec.Protected {
		if isRisky || !isProtectedReadOnlyWPCLI(p.Args) {
			return ipc.SiteWPResult{}, ipc.NewError(
				ipc.CodeProtectedSiteBlocked,
				fmt.Sprintf("Site %q is protected; WP-CLI command (%s) is not in the read-only allowlist and is refused.", rec.Slug, strings.Join(p.Args, " ")),
				fmt.Sprintf("Unlock manually with `slpress protect %s off` in an interactive terminal before modifying.", rec.Slug),
				false,
			)
		}
		execArgs = appendSkipPluginsThemes(p.Args)
	}

	// Ensure shared MariaDB is running during WP-CLI if site uses MariaDB; stop afterward if idle.
	mPort := 0
	if strings.EqualFold(rec.DBMode, "mariadb") {
		mp, _, _, dbErr := d.mariadb.EnsureRunning(ctx, rec.DBVersion)
		if dbErr != nil {
			return ipc.SiteWPResult{}, dbErr
		}
		mPort = mp
		defer d.stopIdleMariaDBIfUnused(context.Background())
	}

	autoSnapID := ""
	if isRisky {
		if meta, sErr := snapshot.Save(ctx, d.paths, manifest, sp, mPort, autoLabel, "auto", needsFiles); sErr == nil {
			autoSnapID = meta.ID
			d.invalidateSnapshotCache(rec.Slug)
		}
	}

	extraEnv := map[string]string{
		"SLEEK_SMTP_PORT": fmt.Sprintf("%d", d.smtpPort()),
	}
	if mPort > 0 {
		extraEnv["SLEEK_DB_HOST"] = fmt.Sprintf("127.0.0.1:%d", mPort)
	}
	if d.smtpSrv != nil && d.smtpSrv.Running() {
		extraEnv["SLEEK_SMTP_ACTIVE"] = "1"
	}

	res, err := sites.RunWPCLIWithEnv(ctx, d.paths, manifest, sp, execArgs, sites.DefaultWPCLIOutputLimit, extraEnv)
	if err != nil {
		return ipc.SiteWPResult{}, err
	}

	stdout := res.Stdout
	stderr := res.Stderr
	redacted := false
	redactionHint := ""
	if !manifest.AllowAISecrets {
		knownSecrets := sites.CollectSiteKnownSecrets(d.paths, rec.Slug)
		if rOut, changed := sites.RedactWPCLIOutput(p.Args, stdout); changed {
			stdout = rOut
			redacted = true
		}
		if rOut, changed := sites.RedactKnownSecrets(stdout, knownSecrets); changed {
			stdout = rOut
			redacted = true
		}
		if rErr, changed := sites.RedactLogWithKnownSecrets(stderr, knownSecrets); changed {
			stderr = rErr
			redacted = true
		}
		if redacted {
			redactionHint = sites.RedactionHintText
		}
	}

	return ipc.SiteWPResult{
		Slug:           res.Slug,
		Args:           p.Args,
		ExitCode:       res.ExitCode,
		Stdout:         stdout,
		Stderr:         stderr,
		Truncated:      res.Truncated,
		Redacted:       redacted,
		RedactionHint:  redactionHint,
		AutoSnapshotID: autoSnapID,
		DurationMs:     res.DurationMs,
	}, nil
}

func (d *DaemonServer) rpcSiteMount(ctx context.Context, callerPID uint32, rawParams json.RawMessage) (ipc.SiteMountResult, error) {
	var p ipc.SiteMountParams
	if err := json.Unmarshal(rawParams, &p); err != nil || strings.TrimSpace(p.Slug) == "" || strings.TrimSpace(p.LocalDir) == "" {
		return ipc.SiteMountResult{}, ipc.NewError(ipc.CodeInvalidArgument, "Missing mount parameters.", "Usage: slpress mount <slug> <local-dir> [--type plugin|theme] [--as name]", false)
	}
	if err := config.ValidateSlug(p.Slug); err != nil {
		return ipc.SiteMountResult{}, err
	}

	d.reconcileManifests(ctx)
	rec, err := d.store.GetSite(ctx, p.Slug)
	if errors.Is(err, state.ErrSiteNotFound) {
		return ipc.SiteMountResult{}, ipc.NewError(ipc.CodeSiteNotFound, fmt.Sprintf("Site %q not found.", p.Slug), "Run `slpress list` to see available sites.", false)
	}
	if err != nil {
		return ipc.SiteMountResult{}, err
	}

	sp := d.paths.SitePathsFor(rec.Slug)
	lk, err := sites.AcquireSiteLock(ctx, rec.Slug, sp.LockFile, "slpress mount "+rec.Slug, callerPID, sites.DefaultSiteLockTimeout)
	if err != nil {
		return ipc.SiteMountResult{}, err
	}
	defer lk.Release()

	manifest, err := config.LoadSiteManifest(sp.ManifestFile)
	if err != nil {
		return ipc.SiteMountResult{}, err
	}
	manifest.Protected = rec.Protected

	mnt, err := sites.MountLocalDir(sp, &manifest, p.LocalDir, p.Type, p.AsName)
	if err != nil {
		return ipc.SiteMountResult{}, err
	}
	_ = d.audit.Log("site.mount", callerPID, rec.Slug, fmt.Sprintf("name=%s type=%s source=%s target=%s", mnt.Name, mnt.Type, mnt.SourceDir, mnt.TargetPath))

	return ipc.SiteMountResult{
		Slug:   rec.Slug,
		Action: "mounted",
		Mount: ipc.MountInfo{
			Name:       mnt.Name,
			Type:       mnt.Type,
			SourceDir:  mnt.SourceDir,
			TargetPath: mnt.TargetPath,
			CreatedAt:  mnt.CreatedAt,
		},
	}, nil
}

func (d *DaemonServer) rpcSiteUnmount(ctx context.Context, callerPID uint32, rawParams json.RawMessage) (ipc.SiteMountResult, error) {
	var p ipc.SiteUnmountParams
	if err := json.Unmarshal(rawParams, &p); err != nil || strings.TrimSpace(p.Slug) == "" || strings.TrimSpace(p.Name) == "" {
		return ipc.SiteMountResult{}, ipc.NewError(ipc.CodeInvalidArgument, "Missing unmount parameters.", "Usage: slpress unmount <slug> <name>", false)
	}
	if err := config.ValidateSlug(p.Slug); err != nil {
		return ipc.SiteMountResult{}, err
	}

	d.reconcileManifests(ctx)
	rec, err := d.store.GetSite(ctx, p.Slug)
	if errors.Is(err, state.ErrSiteNotFound) {
		return ipc.SiteMountResult{}, ipc.NewError(ipc.CodeSiteNotFound, fmt.Sprintf("Site %q not found.", p.Slug), "Run `slpress list` to see available sites.", false)
	}
	if err != nil {
		return ipc.SiteMountResult{}, err
	}

	sp := d.paths.SitePathsFor(rec.Slug)
	lk, err := sites.AcquireSiteLock(ctx, rec.Slug, sp.LockFile, "slpress unmount "+rec.Slug, callerPID, sites.DefaultSiteLockTimeout)
	if err != nil {
		return ipc.SiteMountResult{}, err
	}
	defer lk.Release()

	manifest, err := config.LoadSiteManifest(sp.ManifestFile)
	if err != nil {
		return ipc.SiteMountResult{}, err
	}
	manifest.Protected = rec.Protected

	mnt, err := sites.UnmountLocalDir(sp, &manifest, p.Name)
	if err != nil {
		return ipc.SiteMountResult{}, err
	}
	_ = d.audit.Log("site.unmount", callerPID, rec.Slug, fmt.Sprintf("name=%s type=%s target=%s", mnt.Name, mnt.Type, mnt.TargetPath))

	return ipc.SiteMountResult{
		Slug:   rec.Slug,
		Action: "unmounted",
		Mount: ipc.MountInfo{
			Name:       mnt.Name,
			Type:       mnt.Type,
			SourceDir:  mnt.SourceDir,
			TargetPath: mnt.TargetPath,
			CreatedAt:  mnt.CreatedAt,
		},
	}, nil
}

func (d *DaemonServer) loadAllManifests(ctx context.Context) []config.SiteManifest {
	records, err := d.store.ListSites(ctx)
	if err != nil {
		return nil
	}
	out := make([]config.SiteManifest, 0, len(records))
	for _, r := range records {
		sp := d.paths.SitePathsFor(r.Slug)
		if m, mErr := config.LoadSiteManifest(sp.ManifestFile); mErr == nil {
			out = append(out, m)
		} else {
			out = append(out, config.SiteManifest{
				Slug:       r.Slug,
				Port:       r.Port,
				PHPVersion: r.PHPVersion,
				DBMode:     r.DBMode,
				DBVersion:  r.DBVersion,
			})
		}
	}
	return out
}

func (d *DaemonServer) stopIdleMariaDBIfUnused(ctx context.Context) {
	d.mu.Lock()
	hasMariaDBSite := false
	for _, rs := range d.runningSites {
		if strings.EqualFold(rs.dbMode, "mariadb") {
			hasMariaDBSite = true
			break
		}
	}
	d.mu.Unlock()

	if !hasMariaDBSite && d.mariadb.PID() != 0 {
		if err := d.mariadb.Stop(ctx); err != nil {
			d.logger.Printf("stop idle mariadb error: %v", err)
		}
	}
}

func (d *DaemonServer) totalRAMLocked() float64 {
	pids := []uint32{uint32(os.Getpid())}
	if pid := d.caddySvc.PID(); pid != 0 {
		pids = append(pids, pid)
	}
	if pid := d.mariadb.PID(); pid != 0 {
		pids = append(pids, pid)
	}
	for _, rs := range d.runningSites {
		pids = append(pids, rs.pool.Snapshot().PIDs...)
	}
	return supervisor.SumRSSMB(pids...)
}

// syncAllRunningCaddyRoutes builds an authoritative route list for every active site in
// d.runningSites and pushes it to Caddy, restarting Caddy if it crashed so zero routes are lost.
func (d *DaemonServer) syncAllRunningCaddyRoutes(ctx context.Context) error {
	d.mu.Lock()
	active := make([]*runningSite, 0, len(d.runningSites))
	for _, rs := range d.runningSites {
		active = append(active, rs)
	}
	d.mu.Unlock()

	if len(active) == 0 {
		return nil
	}

	routes := make([]caddy.SiteRoute, 0, len(active))
	for _, rs := range active {
		if rs.pool == nil {
			continue
		}
		sp := d.paths.SitePathsFor(rs.slug)
		var domain string
		var httpsEnabled bool
		var httpsPort int
		port := rs.port
		if rec, err := d.store.GetSite(ctx, rs.slug); err == nil {
			port = rec.Port
			domain = rec.Domain
			httpsEnabled = rec.HTTPSEnabled
			httpsPort = rec.HTTPSPort
		} else if m, mErr := config.LoadSiteManifest(sp.ManifestFile); mErr == nil {
			port = m.Port
			domain = m.Domain
			httpsEnabled = m.HTTPSEnabled
			httpsPort = m.HTTPSPort
		}
		routes = append(routes, caddy.SiteRoute{
			Slug:             rs.slug,
			Port:             port,
			Domain:           domain,
			HTTPSEnabled:     httpsEnabled,
			HTTPSPort:        httpsPort,
			PublicDir:        sp.PublicDir,
			FastCGIUpstreams: rs.pool.Upstreams(),
			FastCGIEnv:       d.siteFastCGIEnv(sp),
		})
	}
	if len(routes) == 0 {
		return nil
	}
	return d.caddySvc.SyncRoutes(ctx, routes)
}

// startServiceWatchdog monitors shared MariaDB and Caddy while any site is running and
// automatically restarts either service with exponential backoff if it crashes or is killed.
// Does zero work (no syscalls, no allocations) when no sites are running.
func (d *DaemonServer) startServiceWatchdog(ctx context.Context) {
	ticker := time.NewTicker(1 * time.Second)
	defer ticker.Stop()

	const (
		minBackoff = 500 * time.Millisecond
		maxBackoff = 15 * time.Second
	)
	var (
		mariaBackoff     = minBackoff
		mariaNextRetryAt time.Time
		mariaHealthyAt   time.Time

		caddyBackoff     = minBackoff
		caddyNextRetryAt time.Time
		caddyHealthyAt   time.Time
	)

	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			if d.shuttingDown.Load() {
				return
			}

			d.mu.Lock()
			runningCount := len(d.runningSites)
			mariaBranch := ""
			for _, rs := range d.runningSites {
				if strings.EqualFold(rs.dbMode, "mariadb") {
					b := strings.TrimSpace(rs.dbVersion)
					if b == "" {
						b = d.cfg.DefaultMariaDB
						if b == "" {
							b = "11.4"
						}
					}
					mariaBranch = b
					break
				}
			}
			d.mu.Unlock()

			if runningCount == 0 {
				mariaBackoff = minBackoff
				caddyBackoff = minBackoff
				mariaHealthyAt = time.Time{}
				caddyHealthyAt = time.Time{}
				continue
			}

			now := time.Now()

			// 1. Check shared MariaDB if any active site requires MariaDB.
			if mariaBranch != "" {
				if d.mariadb.Status().Running {
					if mariaHealthyAt.IsZero() {
						mariaHealthyAt = now
					} else if now.Sub(mariaHealthyAt) >= 10*time.Second {
						mariaBackoff = minBackoff
					}
				} else if now.After(mariaNextRetryAt) {
					mariaHealthyAt = time.Time{}
					d.serviceMu.Lock()
					if !d.shuttingDown.Load() && d.hasRunningMariaDBSite() && !d.mariadb.Status().Running {
						d.logger.Printf("watchdog: shared MariaDB %s stopped unexpectedly while sites are running; restarting...", mariaBranch)
						_ = d.audit.Log("mariadb.crash_detected", uint32(os.Getpid()), "", "branch="+mariaBranch)
						rCtx, rCancel := context.WithTimeout(ctx, 40*time.Second)
						_, _, ms, rErr := d.mariadb.EnsureRunning(rCtx, mariaBranch)
						rCancel()
						if rErr != nil {
							d.logger.Printf("watchdog: MariaDB restart failed (retry in %s): %v", mariaBackoff, rErr)
							mariaNextRetryAt = time.Now().Add(mariaBackoff)
							mariaBackoff *= 2
							if mariaBackoff > maxBackoff {
								mariaBackoff = maxBackoff
							}
						} else {
							d.logger.Printf("watchdog: shared MariaDB %s recovered in %dms", mariaBranch, ms)
							_ = d.audit.Log("mariadb.recovered", uint32(os.Getpid()), "", fmt.Sprintf("branch=%s ms=%d", mariaBranch, ms))
							mariaHealthyAt = time.Now()
							mariaNextRetryAt = time.Time{}
						}
					}
					d.serviceMu.Unlock()
				}
			}

			// 2. Check Caddy whenever any site is active and re-sync all running site routes.
			if d.caddySvc.Status().Running {
				if caddyHealthyAt.IsZero() {
					caddyHealthyAt = now
				} else if now.Sub(caddyHealthyAt) >= 10*time.Second {
					caddyBackoff = minBackoff
				}
			} else if now.After(caddyNextRetryAt) {
				caddyHealthyAt = time.Time{}
				d.serviceMu.Lock()
				if !d.shuttingDown.Load() && d.runningSiteCount() > 0 && !d.caddySvc.Status().Running {
					d.logger.Printf("watchdog: Caddy stopped unexpectedly while %d site(s) are running; restarting and re-syncing routes...", d.runningSiteCount())
					_ = d.audit.Log("caddy.crash_detected", uint32(os.Getpid()), "", fmt.Sprintf("running_sites=%d", d.runningSiteCount()))
					rCtx, rCancel := context.WithTimeout(ctx, 20*time.Second)
					rErr := d.syncAllRunningCaddyRoutes(rCtx)
					rCancel()
					if rErr != nil {
						d.logger.Printf("watchdog: Caddy restart failed (retry in %s): %v", caddyBackoff, rErr)
						caddyNextRetryAt = time.Now().Add(caddyBackoff)
						caddyBackoff *= 2
						if caddyBackoff > maxBackoff {
							caddyBackoff = maxBackoff
						}
					} else {
						d.logger.Printf("watchdog: Caddy recovered and re-synced %d running site route(s)", d.runningSiteCount())
						_ = d.audit.Log("caddy.recovered", uint32(os.Getpid()), "", fmt.Sprintf("running_sites=%d", d.runningSiteCount()))
						caddyHealthyAt = time.Now()
						caddyNextRetryAt = time.Time{}
					}
				}
				d.serviceMu.Unlock()
			}
		}
	}
}

func (d *DaemonServer) hasRunningMariaDBSite() bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	for _, rs := range d.runningSites {
		if strings.EqualFold(rs.dbMode, "mariadb") {
			return true
		}
	}
	return false
}

func (d *DaemonServer) runningSiteCount() int {
	d.mu.Lock()
	defer d.mu.Unlock()
	return len(d.runningSites)
}

// reserveSitePort atomically allocates and reserves a unique port under portAllocMu so
// concurrent site creates, clones, and imports can never pick the same port.
func (d *DaemonServer) reserveSitePort(ctx context.Context, slug string) (int, error) {
	d.portAllocMu.Lock()
	defer d.portAllocMu.Unlock()

	existingSites, err := d.store.ListSites(ctx)
	if err != nil {
		return 0, err
	}
	usedPorts := make(map[int]bool, len(existingSites)+len(d.reservedPorts))
	for _, s := range existingSites {
		usedPorts[s.Port] = true
	}
	for port := range d.reservedPorts {
		usedPorts[port] = true
	}
	port, err := sites.AllocateSitePort(usedPorts)
	if err != nil {
		return 0, err
	}
	if d.reservedPorts == nil {
		d.reservedPorts = make(map[int]string)
	}
	d.reservedPorts[port] = slug
	return port, nil
}

func (d *DaemonServer) releaseReservedPort(port int, slug string) {
	if port <= 0 {
		return
	}
	d.portAllocMu.Lock()
	if cur, ok := d.reservedPorts[port]; ok && (cur == slug || slug == "") {
		delete(d.reservedPorts, port)
	}
	d.portAllocMu.Unlock()
}

// reconcileManifests imports any <SLPRESS_HOME>\sites\<slug>\sleek.site.toml not yet in state.db.
func (d *DaemonServer) reconcileManifests(ctx context.Context) {
	entries, err := os.ReadDir(d.paths.SitesDir)
	if err != nil {
		return
	}
	for _, ent := range entries {
		if !ent.IsDir() {
			continue
		}
		slug := ent.Name()
		if config.ValidateSlug(slug) != nil {
			continue
		}
		sp := d.paths.SitePathsFor(slug)
		manifest, err := config.LoadSiteManifest(sp.ManifestFile)
		if err != nil || manifest.Slug != slug || manifest.Port <= 0 {
			continue
		}
		if _, getErr := d.store.GetSite(ctx, slug); errors.Is(getErr, state.ErrSiteNotFound) {
			tagsJSON := "[]"
			if len(manifest.Tags) > 0 {
				if b, jErr := json.Marshal(manifest.Tags); jErr == nil {
					tagsJSON = string(b)
				}
			}
			_ = d.store.UpsertSite(ctx, state.SiteRecord{
				Slug:         manifest.Slug,
				Port:         manifest.Port,
				Domain:       manifest.Domain,
				HTTPSEnabled: manifest.HTTPSEnabled,
				HTTPSPort:    manifest.HTTPSPort,
				PHPVersion:   manifest.PHPVersion,
				DBMode:       manifest.DBMode,
				DBVersion:    manifest.DBVersion,
				Protected:    manifest.Protected,
				Group:        manifest.Group,
				TagsJSON:     tagsJSON,
				Status:       "stopped",
				CreatedAt:    manifest.CreatedAt,
				UpdatedAt:    manifest.UpdatedAt,
			})
		}
	}
}

func siteURL(r state.SiteRecord) string {
	if r.HTTPSEnabled && r.Domain != "" {
		if r.HTTPSPort > 0 && r.HTTPSPort != 443 {
			return fmt.Sprintf("https://%s:%d", r.Domain, r.HTTPSPort)
		}
		return "https://" + r.Domain
	}
	return fmt.Sprintf("http://127.0.0.1:%d", r.Port)
}

func round2(v float64) float64 {
	return float64(int(v*100+0.5)) / 100
}

func clearTmpDir(paths config.Paths) {
	entries, err := os.ReadDir(paths.TmpDir)
	if err != nil {
		return
	}
	for _, ent := range entries {
		_ = os.RemoveAll(filepath.Join(paths.TmpDir, ent.Name()))
	}
}

func cleanupOldExecutables() {
	removeOld := func() {
		exe, err := os.Executable()
		if err != nil {
			return
		}
		dir := filepath.Dir(exe)
		entries, err := os.ReadDir(dir)
		if err != nil {
			return
		}
		for _, ent := range entries {
			if !ent.IsDir() && strings.HasSuffix(strings.ToLower(ent.Name()), ".exe.old") {
				_ = os.Remove(filepath.Join(dir, ent.Name()))
			}
		}
	}
	removeOld()
	// Also sweep after 3s so slpress.exe.old (held open until slpress self-update --apply-now exits) is cleaned promptly.
	go func() {
		time.Sleep(3 * time.Second)
		removeOld()
	}()
}
