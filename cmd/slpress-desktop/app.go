//go:build windows

// Package main implements slpress-desktop.exe — an ultra-light Wails v2 thin-client desktop window.
// CRITICAL INVARIANT: cmd/slpress-desktop MUST NEVER import modernc.org/sqlite, internal/state,
// internal/sites, or any orchestration package. Every action talks exclusively to slpressd over its
// verified Windows Named Pipe (\\.\pipe\sleeklocal-press-daemon).
package main

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/SleekEngine/sleeklocal-press/internal/config"
	"github.com/SleekEngine/sleeklocal-press/internal/ipc"
	"github.com/wailsapp/wails/v2/pkg/runtime"
	"golang.org/x/sys/windows"
)

var Version = "0.1.0"

// UIResult is the uniform response envelope returned to the Wails frontend.
type UIResult struct {
	OK    bool          `json:"ok"`
	Data  any           `json:"data,omitempty"`
	Error *ipc.APIError `json:"error,omitempty"`
}

func okResult(data any) UIResult {
	return UIResult{OK: true, Data: data}
}

func errResult(err error) UIResult {
	return UIResult{OK: false, Error: ipc.AsAPIError(err)}
}

// App is the Wails v2 thin-client controller bound to the WebView2 UI.
type App struct {
	ctx            context.Context
	homeRes        config.HomeResolution
	paths          config.Paths
	startedAt      time.Time
	benchReadyFile string
	initialView    string
	initialTheme   string
	daemonPID      atomic.Uint32
}

var procAllowSetForegroundWindow = modUser32Desktop.NewProc("AllowSetForegroundWindow")

// allowSetForegroundWindow grants slpressd.exe foreground activation permission so Windows
// presents UAC consent prompts in front of SleekLocal Press Desktop rather than flashing in the taskbar (M2).
func allowSetForegroundWindow(pid uint32) {
	if pid == 0 {
		return
	}
	_, _, _ = procAllowSetForegroundWindow.Call(uintptr(pid))
}

func NewApp(homeRes config.HomeResolution, paths config.Paths, startedAt time.Time, benchReadyFile, initialView, initialTheme string) *App {
	return &App{
		homeRes:        homeRes,
		paths:          paths,
		startedAt:      startedAt,
		benchReadyFile: benchReadyFile,
		initialView:    strings.TrimSpace(initialView),
		initialTheme:   strings.TrimSpace(initialTheme),
	}
}

func (a *App) startup(ctx context.Context) {
	a.ctx = ctx
	go func() {
		time.Sleep(150 * time.Millisecond)
		ApplyWindowAppIcon("SleekLocal Press")
		ApplyFramelessWindowPolish("SleekLocal Press")
	}()
}

func (a *App) domReady(ctx context.Context) {
	ApplyFramelessWindowPolish("SleekLocal Press")
	if a.benchReadyFile != "" {
		payload := map[string]any{
			"pid":          os.Getpid(),
			"dom_ready_ms": time.Since(a.startedAt).Milliseconds(),
			"webview_dir":  a.paths.WebViewDir,
			"ready_at":     time.Now().UTC().Format(time.RFC3339Nano),
		}
		if b, err := json.MarshalIndent(payload, "", "  "); err == nil {
			_ = os.WriteFile(a.benchReadyFile, b, 0o600)
		}
	}
}

func findSiblingBinary(name string) string {
	if self, err := os.Executable(); err == nil {
		candidate := filepath.Join(filepath.Dir(self), name)
		if fi, statErr := os.Stat(candidate); statErr == nil && !fi.IsDir() {
			return candidate
		}
	}
	if p, err := exec.LookPath(name); err == nil {
		if abs, aErr := filepath.Abs(p); aErr == nil {
			return abs
		}
		return p
	}
	return ""
}

var ensureDaemonMu sync.Mutex

// ensureDaemonRunning ensures slpressd --tray is running without importing orchestration packages.
// Serialized via ensureDaemonMu and NEVER spawns a duplicate slpressd if the Named Pipe
// already exists (e.g. during a transient RPC timeout while slpressd is busy provisioning a site).
func ensureDaemonRunning(workDir string) error {
	ensureDaemonMu.Lock()
	defer ensureDaemonMu.Unlock()

	if ipc.NamedPipeExists(ipc.DefaultPipeName) {
		var st ipc.DaemonStatusInfo
		ctx, cancel := context.WithTimeout(context.Background(), 1500*time.Millisecond)
		_, err := ipc.CallPipe(ctx, ipc.ClientOptions{
			PipeName:           ipc.DefaultPipeName,
			ExpectedServerPath: findSiblingBinary("slpressd.exe"),
			DialTimeout:        1200 * time.Millisecond,
		}, ipc.OpDaemonStatus, nil, &st)
		cancel()
		if err == nil && st.Running {
			return nil
		}
		// If the pipe still exists (e.g. daemon is alive and transiently busy), NEVER spawn a duplicate slpressd!
		if ipc.NamedPipeExists(ipc.DefaultPipeName) {
			if err != nil && ipc.AsAPIError(err).Code == ipc.CodeTimeout {
				return nil
			}
			return nil
		}
	}

	if sleekExe := findSiblingBinary("slpress.exe"); sleekExe != "" {
		cmd := exec.Command(sleekExe, "daemon", "start", "--tray", "--json")
		cmd.Dir = workDir
		cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
		if _, runErr := cmd.CombinedOutput(); runErr == nil {
			return nil
		} else {
			return ipc.NewError(ipc.CodeDaemonUnreachable, "SleekLocal's background service couldn't start automatically.", "Click Start Service to try again, or restart SleekLocal.", true)
		}
	}

	sleekdExe := findSiblingBinary("slpressd.exe")
	if sleekdExe == "" {
		return ipc.NewError(ipc.CodeRuntimeMissing, "SleekLocal's background service file (slpressd.exe) wasn't found.", "Reinstall SleekLocal or keep slpress.exe, slpressd.exe, and slpress-desktop.exe in the same folder.", false)
	}
	cmd := exec.Command(sleekdExe, "serve", "--tray")
	cmd.Dir = workDir
	cmd.SysProcAttr = &syscall.SysProcAttr{
		CreationFlags: windows.DETACHED_PROCESS | windows.CREATE_NEW_PROCESS_GROUP | windows.CREATE_NO_WINDOW,
		HideWindow:    true,
	}
	if startErr := cmd.Start(); startErr != nil {
		return startErr
	}
	_ = cmd.Process.Release()

	var st ipc.DaemonStatusInfo
	deadline := time.Now().Add(6 * time.Second)
	for time.Now().Before(deadline) {
		pctx, pcancel := context.WithTimeout(context.Background(), 500*time.Millisecond)
		_, perr := ipc.CallPipe(pctx, ipc.ClientOptions{
			PipeName:           ipc.DefaultPipeName,
			ExpectedServerPath: sleekdExe,
			DialTimeout:        400 * time.Millisecond,
		}, ipc.OpDaemonStatus, nil, &st)
		pcancel()
		if perr == nil && st.Running {
			return nil
		}
		time.Sleep(120 * time.Millisecond)
	}
	return ipc.NewError(ipc.CodeDaemonUnreachable, "SleekLocal's background service didn't start in time.", "Click Start Service to retry, or restart SleekLocal.", true)
}

func (a *App) pipeOpts() ipc.ClientOptions {
	return ipc.ClientOptions{
		PipeName:           ipc.DefaultPipeName,
		ExpectedServerPath: findSiblingBinary("slpressd.exe"),
		DialTimeout:        3 * time.Second,
	}
}

func (a *App) callRPC(timeout time.Duration, op string, params any, out any) error {
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	ident, err := ipc.CallPipe(ctx, a.pipeOpts(), op, params, out)
	if ident.PID != 0 {
		a.daemonPID.Store(ident.PID)
	}
	return err
}

func (a *App) callRPCAutoStart(timeout time.Duration, op string, params any, out any) error {
	err := a.callRPC(timeout, op, params, out)
	if err == nil {
		return nil
	}
	apiErr := ipc.AsAPIError(err)
	// ONLY spawn slpressd when the Named Pipe is genuinely absent — NEVER on transient
	// RPC timeouts or busy errors while slpressd is alive.
	if apiErr.Code != ipc.CodeDaemonUnreachable || ipc.NamedPipeExists(ipc.DefaultPipeName) {
		return err
	}
	if startErr := ensureDaemonRunning(a.paths.Home); startErr != nil {
		return startErr
	}
	return a.callRPC(timeout, op, params, out)
}

// grantDaemonForeground ensures we have slpressd's current verified PID and calls Win32
// AllowSetForegroundWindow(daemonPID) before RPCs that may trigger Windows UAC prompts (M2).
func (a *App) grantDaemonForeground() {
	pid := a.daemonPID.Load()
	if pid == 0 {
		var st ipc.DaemonStatusInfo
		_ = a.callRPCAutoStart(3*time.Second, ipc.OpDaemonStatus, nil, &st)
		pid = a.daemonPID.Load()
	}
	allowSetForegroundWindow(pid)
}

func (a *App) callRPCAutoStartForUAC(timeout time.Duration, op string, params any, out any) error {
	a.grantDaemonForeground()
	err := a.callRPC(timeout, op, params, out)
	if err == nil {
		return nil
	}
	apiErr := ipc.AsAPIError(err)
	if apiErr.Code != ipc.CodeDaemonUnreachable || ipc.NamedPipeExists(ipc.DefaultPipeName) {
		return err
	}
	a.daemonPID.Store(0)
	if startErr := ensureDaemonRunning(a.paths.Home); startErr != nil {
		return startErr
	}
	a.grantDaemonForeground()
	return a.callRPC(timeout, op, params, out)
}

// --- Frameless Window Controls ---

func (a *App) WindowMinimize() {
	if a.ctx != nil {
		runtime.WindowMinimise(a.ctx)
	}
}

func (a *App) WindowToggleMaximize() bool {
	if a.ctx == nil {
		return false
	}
	runtime.WindowToggleMaximise(a.ctx)
	return runtime.WindowIsMaximised(a.ctx)
}

func (a *App) WindowIsMaximized() bool {
	if a.ctx == nil {
		return false
	}
	return runtime.WindowIsMaximised(a.ctx)
}

func (a *App) WindowClose() {
	if a.ctx != nil {
		runtime.Quit(a.ctx)
	}
}

// --- Daemon & System Overview ---

func (a *App) GetAppInfo() UIResult {
	wvVer, _ := DetectWebView2Version()
	return okResult(map[string]any{
		"version":          Version,
		"home":             a.paths.Home,
		"runtimes_dir":     a.paths.RuntimesDir,
		"home_source":      a.homeRes.Source,
		"webview_data_dir": a.paths.WebViewDir,
		"webview2_version": wvVer,
		"startup_ms":       time.Since(a.startedAt).Milliseconds(),
		"pid":              os.Getpid(),
		"initial_view":     a.initialView,
		"theme":            a.initialTheme,
	})
}

// SetTheme persists the user's theme preference ("system", "light", or "dark") in config.toml via slpressd
// and immediately updates the native Windows 10/11 window titlebar and background.
func (a *App) SetTheme(theme string) UIResult {
	norm, ok := config.NormalizeTheme(theme)
	if !ok || strings.TrimSpace(theme) == "" {
		return errResult(ipc.NewError(ipc.CodeInvalidArgument, fmt.Sprintf("Unsupported theme %q.", theme), "Choose system, light, or dark.", false))
	}
	var res ipc.ConfigThemeResult
	if err := a.callRPCAutoStart(5*time.Second, ipc.OpConfigThemeSet, ipc.ConfigThemeParams{Theme: norm}, &res); err != nil {
		return errResult(err)
	}
	a.initialTheme = res.Theme
	a.applyNativeWindowTheme(res.Theme)
	return okResult(res)
}

// SyncNativeTitlebar updates the native Windows titlebar/background when the resolved theme changes.
func (a *App) SyncNativeTitlebar(pref, resolved string) UIResult {
	if a.ctx == nil {
		return okResult(map[string]any{"synced": false})
	}
	switch strings.ToLower(strings.TrimSpace(pref)) {
	case "dark":
		runtime.WindowSetDarkTheme(a.ctx)
		runtime.WindowSetBackgroundColour(a.ctx, 6, 11, 18, 255)
	case "light":
		runtime.WindowSetLightTheme(a.ctx)
		runtime.WindowSetBackgroundColour(a.ctx, 247, 248, 250, 255)
	default:
		runtime.WindowSetSystemDefaultTheme(a.ctx)
		if strings.ToLower(strings.TrimSpace(resolved)) == "dark" {
			runtime.WindowSetBackgroundColour(a.ctx, 6, 11, 18, 255)
		} else {
			runtime.WindowSetBackgroundColour(a.ctx, 247, 248, 250, 255)
		}
	}
	return okResult(map[string]any{"synced": true})
}

func (a *App) applyNativeWindowTheme(theme string) {
	if a.ctx == nil {
		return
	}
	switch theme {
	case "dark":
		runtime.WindowSetDarkTheme(a.ctx)
		runtime.WindowSetBackgroundColour(a.ctx, 6, 11, 18, 255)
	case "light":
		runtime.WindowSetLightTheme(a.ctx)
		runtime.WindowSetBackgroundColour(a.ctx, 247, 248, 250, 255)
	default:
		runtime.WindowSetSystemDefaultTheme(a.ctx)
	}
}

func (a *App) GetDaemonStatus() UIResult {
	var st ipc.DaemonStatusInfo
	if err := a.callRPCAutoStart(5*time.Second, ipc.OpDaemonStatus, nil, &st); err != nil {
		return errResult(err)
	}
	return okResult(st)
}

// StartDaemon explicitly starts the background service if offline and returns its live status.
func (a *App) StartDaemon() UIResult {
	if err := ensureDaemonRunning(a.paths.Home); err != nil {
		return errResult(err)
	}
	var st ipc.DaemonStatusInfo
	if err := a.callRPC(5*time.Second, ipc.OpDaemonStatus, nil, &st); err != nil {
		return errResult(err)
	}
	return okResult(st)
}

func (a *App) StopAllSites() UIResult {
	var res ipc.SiteStopAllResult
	if err := a.callRPCAutoStart(60*time.Second, ipc.OpSiteStopAll, nil, &res); err != nil {
		return errResult(err)
	}
	return okResult(res)
}

func (a *App) GetRuntimes() UIResult {
	var res ipc.RuntimesListResult
	if err := a.callRPCAutoStart(15*time.Second, ipc.OpRuntimesList, nil, &res); err != nil {
		return errResult(err)
	}
	return okResult(res)
}

func (a *App) RunGC() UIResult {
	var res ipc.GCResult
	if err := a.callRPCAutoStart(60*time.Second, ipc.OpSystemGC, nil, &res); err != nil {
		return errResult(err)
	}
	return okResult(res)
}

func (a *App) PruneRuntimes() UIResult {
	var res ipc.RuntimePruneResult
	if err := a.callRPCAutoStart(30*time.Second, ipc.OpRuntimesPrune, nil, &res); err != nil {
		return errResult(err)
	}
	return okResult(res)
}

func (a *App) RemoveRuntime(id string) UIResult {
	var res ipc.RuntimeRemoveResult
	if err := a.callRPCAutoStart(30*time.Second, ipc.OpRuntimesRemove, ipc.RuntimeIDParams{ID: id}, &res); err != nil {
		return errResult(err)
	}
	return okResult(res)
}

func (a *App) InstallRuntime(id string) UIResult {
	var job ipc.JobInfo
	if err := a.callRPCAutoStart(15*time.Second, ipc.OpRuntimesInstall, ipc.RuntimeIDParams{ID: strings.TrimSpace(id), Async: true}, &job); err != nil {
		return errResult(err)
	}
	return okResult(job)
}

func (a *App) InitDefaultRuntimes() UIResult {
	var job ipc.JobInfo
	if err := a.callRPCAutoStart(15*time.Second, ipc.OpSystemInitRuntimes, ipc.SystemInitRuntimesParams{Async: true}, &job); err != nil {
		return errResult(err)
	}
	return okResult(job)
}

func (a *App) GetUpdateStatus() UIResult {
	var res ipc.UpdateStatusResult
	if err := a.callRPCAutoStart(10*time.Second, ipc.OpSystemUpdateStatus, nil, &res); err != nil {
		return errResult(err)
	}
	return okResult(res)
}

func (a *App) StageUpdate(releaseURL string) UIResult {
	var res ipc.UpdateStatusResult
	if err := a.callRPCAutoStart(2*time.Minute, ipc.OpSystemUpdateStage, ipc.UpdateStageParams{ReleaseURL: strings.TrimSpace(releaseURL)}, &res); err != nil {
		return errResult(err)
	}
	return okResult(res)
}

// ApplyStagedUpdate delegates the deferred binary swap to slpress.exe self-update --apply-now
// and exits slpress-desktop.exe so Windows can rename-swap slpress-desktop.exe cleanly.
func (a *App) ApplyStagedUpdate() UIResult {
	self, err := os.Executable()
	if err != nil {
		return errResult(err)
	}
	sleekExe := filepath.Join(filepath.Dir(self), "slpress.exe")
	if _, statErr := os.Stat(sleekExe); statErr != nil {
		return errResult(ipc.NewError(ipc.CodeRuntimeMissing, "slpress.exe not found next to slpress-desktop.exe.", "Run `slpress self-update --apply-now` from a terminal.", false))
	}
	cmd := exec.Command(sleekExe, "self-update", "--apply-now")
	cmd.Dir = a.paths.Home
	cmd.SysProcAttr = &syscall.SysProcAttr{
		CreationFlags: windows.DETACHED_PROCESS | windows.CREATE_NEW_PROCESS_GROUP | windows.CREATE_NO_WINDOW,
		HideWindow:    true,
	}
	if err := cmd.Start(); err != nil {
		return errResult(err)
	}
	_ = cmd.Process.Release()
	go func() {
		time.Sleep(250 * time.Millisecond)
		if a.ctx != nil {
			runtime.Quit(a.ctx)
		}
	}()
	return okResult(map[string]any{"applying": true})
}

// --- Sites List & Lifecycle ---

func (a *App) ListSites() UIResult {
	var list []ipc.SiteSummary
	if err := a.callRPCAutoStart(10*time.Second, ipc.OpSiteList, nil, &list); err != nil {
		return errResult(err)
	}
	if list == nil {
		list = []ipc.SiteSummary{}
	}
	return okResult(list)
}

func (a *App) GetSiteDetail(slug string) UIResult {
	var detail ipc.SiteDetail
	if err := a.callRPCAutoStart(15*time.Second, ipc.OpSiteStatus, ipc.SiteSlugParams{Slug: slug}, &detail); err != nil {
		return errResult(err)
	}
	return okResult(detail)
}

func (a *App) CreateSite(p ipc.SiteCreateParams) UIResult {
	p.Async = true
	var job ipc.JobInfo
	if err := a.callRPCAutoStartForUAC(15*time.Second, ipc.OpSiteCreate, p, &job); err != nil {
		return errResult(err)
	}
	return okResult(job)
}

func (a *App) StartSite(slug string) UIResult {
	var res ipc.SiteActionResult
	if err := a.callRPCAutoStart(90*time.Second, ipc.OpSiteStart, ipc.SiteSlugParams{Slug: slug}, &res); err != nil {
		return errResult(err)
	}
	return okResult(res)
}

func (a *App) StopSite(slug string) UIResult {
	var res ipc.SiteActionResult
	if err := a.callRPCAutoStart(30*time.Second, ipc.OpSiteStop, ipc.SiteSlugParams{Slug: slug}, &res); err != nil {
		return errResult(err)
	}
	return okResult(res)
}

func (a *App) DeleteSite(slug string, confirmManualSnapshots bool) UIResult {
	var res ipc.SiteDeleteResult
	if err := a.callRPCAutoStart(60*time.Second, ipc.OpSiteDelete, ipc.SiteSlugParams{
		Slug:                   slug,
		ConfirmManualSnapshots: confirmManualSnapshots,
	}, &res); err != nil {
		return errResult(err)
	}
	return okResult(res)
}

func (a *App) OpenURL(rawURL string) UIResult {
	if err := OpenExternalTarget(rawURL); err != nil {
		return errResult(err)
	}
	return okResult(map[string]any{"opened": rawURL})
}

func (a *App) OpenWPAdmin(slug string) UIResult {
	var res ipc.SiteLoginURLResult
	if err := a.callRPCAutoStart(30*time.Second, ipc.OpSiteLoginURL, ipc.SiteLoginURLParams{Slug: slug}, &res); err != nil {
		return errResult(err)
	}
	if err := OpenExternalTarget(res.URL); err != nil {
		return errResult(err)
	}
	return okResult(res)
}

func (a *App) OpenAdminer(slug string) UIResult {
	var res ipc.SiteAdminerResult
	if err := a.callRPCAutoStart(30*time.Second, ipc.OpSiteAdminer, ipc.SiteSlugParams{Slug: slug}, &res); err != nil {
		return errResult(err)
	}
	if err := OpenExternalTarget(res.URL); err != nil {
		return errResult(err)
	}
	return okResult(res)
}

func (a *App) OpenFolder(path string) UIResult {
	if err := OpenExternalTarget(path); err != nil {
		return errResult(err)
	}
	return okResult(map[string]any{"opened": path})
}

func (a *App) OpenSiteBackupsFolder(slug string) UIResult {
	if err := config.ValidateSlug(slug); err != nil {
		return errResult(err)
	}
	sp := a.paths.SitePathsFor(slug)
	sitesRoot := filepath.Clean(a.paths.SitesDir)
	snapsDir := filepath.Clean(sp.SnapshotsDir)
	rel, relErr := filepath.Rel(sitesRoot, snapsDir)
	if relErr != nil || rel == "." || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return errResult(ipc.NewError(ipc.CodeInvalidArgument, "Refused to open backups folder outside the SleekLocal sites folder.", "Refresh the site list or check that the site folder still exists.", false))
	}
	if fi, err := os.Stat(sp.Root); err != nil || !fi.IsDir() {
		return errResult(ipc.NewError(ipc.CodeSiteNotFound, fmt.Sprintf("Site %q folder not found.", slug), "Refresh the site list and try again.", false))
	}
	if err := os.MkdirAll(snapsDir, 0o700); err != nil {
		return errResult(err)
	}
	if err := OpenExternalTarget(snapsDir); err != nil {
		return errResult(err)
	}
	return okResult(map[string]any{"opened": snapsDir})
}

// --- Protected Site Guardrail (Human Challenge-Code Flow) ---

func (a *App) ProtectSiteOn(slug string) UIResult {
	var res ipc.SiteProtectResult
	if err := a.callRPCAutoStart(15*time.Second, ipc.OpSiteProtectOn, ipc.SiteSlugParams{Slug: slug}, &res); err != nil {
		return errResult(err)
	}
	return okResult(res)
}

func (a *App) RequestProtectChallenge(slug string) UIResult {
	var res ipc.SiteProtectChallengeResult
	if err := a.callRPCAutoStart(10*time.Second, ipc.OpSiteProtectChallenge, ipc.SiteSlugParams{Slug: slug}, &res); err != nil {
		return errResult(err)
	}
	return okResult(res)
}

func (a *App) ProtectSiteOff(slug, challengeCode string) UIResult {
	var res ipc.SiteProtectResult
	if err := a.callRPCAutoStart(15*time.Second, ipc.OpSiteProtectOff, ipc.SiteProtectOffParams{
		Slug:          slug,
		ChallengeCode: strings.TrimSpace(challengeCode),
		UIConfirmed:   true,
	}, &res); err != nil {
		return errResult(err)
	}
	return okResult(res)
}

// --- Site Detail: Runtime, Domain, Port, Idle-Stop ---

func (a *App) SwitchRuntime(p ipc.SiteSwitchRuntimeParams) UIResult {
	p.Async = true
	var job ipc.JobInfo
	if err := a.callRPCAutoStart(15*time.Second, ipc.OpSiteSwitchRuntime, p, &job); err != nil {
		return errResult(err)
	}
	return okResult(job)
}

func (a *App) UpdateWPCore(slug string, all bool) UIResult {
	var job ipc.JobInfo
	if err := a.callRPCAutoStart(15*time.Second, ipc.OpSiteCoreUpdate, ipc.SiteCoreUpdateParams{
		Slug:  slug,
		All:   all,
		Async: true,
	}, &job); err != nil {
		return errResult(err)
	}
	return okResult(job)
}

func (a *App) SwitchDomain(p ipc.SiteDomainParams) UIResult {
	var res ipc.SiteDomainResult
	if err := a.callRPCAutoStartForUAC(90*time.Second, ipc.OpSiteDomain, p, &res); err != nil {
		return errResult(err)
	}
	return okResult(res)
}

func (a *App) SetSitePort(slug, newPort string) UIResult {
	var job ipc.JobInfo
	if err := a.callRPCAutoStart(15*time.Second, ipc.OpSitePort, ipc.SitePortParams{
		Slug:    slug,
		NewPort: newPort,
		Async:   true,
	}, &job); err != nil {
		return errResult(err)
	}
	return okResult(job)
}

func (a *App) SetIdleStop(slug string, minutes int) UIResult {
	var res ipc.SiteIdleStopResult
	if err := a.callRPCAutoStart(15*time.Second, ipc.OpSiteIdleStop, ipc.SiteIdleStopParams{
		Slug:            slug,
		IdleStopMinutes: minutes,
	}, &res); err != nil {
		return errResult(err)
	}
	return okResult(res)
}

// --- Site Detail: Snapshots, Logs, Mail, Mounts ---

func (a *App) ListSnapshots(slug string) UIResult {
	var res ipc.SnapshotListResult
	if err := a.callRPCAutoStart(15*time.Second, ipc.OpSnapshotList, ipc.SiteSlugParams{Slug: slug}, &res); err != nil {
		return errResult(err)
	}
	return okResult(res)
}

func (a *App) SaveSnapshot(slug, label string, includeFiles bool) UIResult {
	var job ipc.JobInfo
	if err := a.callRPCAutoStart(15*time.Second, ipc.OpSnapshotSave, ipc.SnapshotSaveParams{
		Slug:         slug,
		Label:        label,
		IncludeFiles: includeFiles,
		Async:        true,
	}, &job); err != nil {
		return errResult(err)
	}
	return okResult(job)
}

func (a *App) RestoreSnapshot(slug, id string) UIResult {
	var job ipc.JobInfo
	if err := a.callRPCAutoStart(15*time.Second, ipc.OpSnapshotRestore, ipc.SnapshotIDParams{
		Slug:  slug,
		ID:    id,
		Async: true,
	}, &job); err != nil {
		return errResult(err)
	}
	return okResult(job)
}

func (a *App) DeleteSnapshot(slug, id string) UIResult {
	var res ipc.SnapshotActionResult
	if err := a.callRPCAutoStart(30*time.Second, ipc.OpSnapshotDelete, ipc.SnapshotIDParams{Slug: slug, ID: id}, &res); err != nil {
		return errResult(err)
	}
	return okResult(res)
}

func (a *App) GetLogs(slug, source, severity string, tail int) UIResult {
	var res ipc.SiteLogsResult
	if err := a.callRPCAutoStart(15*time.Second, ipc.OpSiteLogs, ipc.SiteLogsParams{
		Slug:     slug,
		Source:   source,
		Severity: severity,
		Tail:     tail,
	}, &res); err != nil {
		return errResult(err)
	}
	return okResult(res)
}

func (a *App) ListMail(slug string, limit int) UIResult {
	if limit <= 0 {
		limit = 50
	}
	var res ipc.MailListResult
	if err := a.callRPCAutoStart(15*time.Second, ipc.OpMailList, ipc.MailListParams{
		Slug:        slug,
		Limit:       limit,
		IncludeBody: true,
	}, &res); err != nil {
		return errResult(err)
	}
	return okResult(res)
}

func (a *App) ClearMail(slug string) UIResult {
	var res ipc.MailClearResult
	if err := a.callRPCAutoStart(15*time.Second, ipc.OpMailClear, ipc.SiteSlugParams{Slug: slug}, &res); err != nil {
		return errResult(err)
	}
	return okResult(res)
}

func (a *App) MountFolder(slug, localDir, mountType, asName string) UIResult {
	var res ipc.SiteMountResult
	if err := a.callRPCAutoStart(30*time.Second, ipc.OpSiteMount, ipc.SiteMountParams{
		Slug:     slug,
		LocalDir: localDir,
		Type:     mountType,
		AsName:   asName,
	}, &res); err != nil {
		return errResult(err)
	}
	return okResult(res)
}

func (a *App) UnmountFolder(slug, name string) UIResult {
	var res ipc.SiteMountResult
	if err := a.callRPCAutoStart(30*time.Second, ipc.OpSiteUnmount, ipc.SiteUnmountParams{
		Slug: slug,
		Name: name,
	}, &res); err != nil {
		return errResult(err)
	}
	return okResult(res)
}

// --- Site Detail: Dev Toggles & Xdebug ---

func (a *App) GetSiteConfig(slug string) UIResult {
	var res ipc.SiteConfigResult
	if err := a.callRPCAutoStart(30*time.Second, ipc.OpSiteConfig, ipc.SiteConfigParams{Slug: slug}, &res); err != nil {
		return errResult(err)
	}
	return okResult(res)
}

func (a *App) UpdateSiteConfig(p ipc.SiteConfigParams) UIResult {
	var res ipc.SiteConfigResult
	if err := a.callRPCAutoStart(30*time.Second, ipc.OpSiteConfig, p, &res); err != nil {
		return errResult(err)
	}
	return okResult(res)
}

func (a *App) ReloadSitePHP(slug string) UIResult {
	var res ipc.SiteConfigResult
	if err := a.callRPCAutoStart(30*time.Second, ipc.OpSiteConfig, ipc.SiteConfigParams{
		Slug:      strings.TrimSpace(slug),
		ReloadPHP: true,
	}, &res); err != nil {
		return errResult(err)
	}
	return okResult(res)
}

func (a *App) OpenPHPIni(slug string) UIResult {
	if err := config.ValidateSlug(slug); err != nil {
		return errResult(err)
	}
	var cfg ipc.SiteConfigResult
	if err := a.callRPCAutoStart(15*time.Second, ipc.OpSiteConfig, ipc.SiteConfigParams{Slug: slug}, &cfg); err != nil {
		return errResult(err)
	}
	iniPath := filepath.Clean(strings.TrimSpace(cfg.PHPIniPath))
	if iniPath == "" || !strings.EqualFold(filepath.Base(iniPath), "php.ini") {
		return errResult(ipc.NewError(ipc.CodeInvalidArgument, "Could not resolve site php.ini path.", "Start the site once or apply PHP settings to generate php.ini.", false))
	}
	sitesRoot := filepath.Clean(a.paths.SitesDir)
	rel, relErr := filepath.Rel(sitesRoot, iniPath)
	if relErr != nil || rel == "." || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return errResult(ipc.NewError(ipc.CodeInvalidArgument, "Refused to open php.ini outside the SleekLocal sites folder.", "Refresh the site list or check that the site folder still exists.", false))
	}
	if fi, err := os.Stat(iniPath); err != nil || fi.IsDir() {
		return errResult(ipc.NewError(ipc.CodeInternalError, fmt.Sprintf("php.ini does not exist yet at %s.", iniPath), "Start the site once or click Apply Settings to generate php.ini.", false))
	}
	if err := OpenExternalTarget(iniPath); err != nil {
		return errResult(err)
	}
	return okResult(map[string]any{"opened": iniPath})
}

func (a *App) SetXdebug(slug, action string) UIResult {
	var res ipc.SiteXdebugResult
	if err := a.callRPCAutoStart(90*time.Second, ipc.OpSiteXdebug, ipc.SiteXdebugParams{
		Slug:   slug,
		Action: action,
	}, &res); err != nil {
		return errResult(err)
	}
	return okResult(res)
}

func (a *App) SetImagick(slug, action string) UIResult {
	var res ipc.SiteImagickResult
	if err := a.callRPCAutoStart(5*time.Minute, ipc.OpSiteImagick, ipc.SiteImagickParams{
		Slug:   slug,
		Action: action,
	}, &res); err != nil {
		return errResult(err)
	}
	return okResult(res)
}

func (a *App) FlushSiteCaches(slug string) UIResult {
	var res ipc.SiteFlushCachesResult
	if err := a.callRPCAutoStart(60*time.Second, ipc.OpSiteFlushCaches, ipc.SiteSlugParams{Slug: slug}, &res); err != nil {
		return errResult(err)
	}
	return okResult(res)
}

func (a *App) OpenWPConfig(slug string) UIResult {
	if err := config.ValidateSlug(slug); err != nil {
		return errResult(err)
	}
	sp := a.paths.SitePathsFor(slug)
	wpCfg := filepath.Clean(filepath.Join(sp.PublicDir, "wp-config.php"))
	sitesRoot := filepath.Clean(a.paths.SitesDir)
	rel, relErr := filepath.Rel(sitesRoot, wpCfg)
	if relErr != nil || rel == "." || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return errResult(ipc.NewError(ipc.CodeInvalidArgument, "Refused to open wp-config.php outside the SleekLocal sites folder.", "Refresh the site list or check that the site folder still exists.", false))
	}
	if fi, err := os.Stat(wpCfg); err != nil || fi.IsDir() {
		return errResult(ipc.NewError(ipc.CodeInternalError, fmt.Sprintf("wp-config.php does not exist at %s.", wpCfg), "Verify WordPress installation files.", false))
	}
	if err := OpenExternalTarget(wpCfg); err != nil {
		return errResult(err)
	}
	return okResult(map[string]any{"opened": wpCfg})
}

func (a *App) OpenSiteShell(slug string) UIResult {
	if err := config.ValidateSlug(slug); err != nil {
		return errResult(err)
	}
	var detail ipc.SiteDetail
	if err := a.callRPCAutoStart(15*time.Second, ipc.OpSiteStatus, ipc.SiteSlugParams{Slug: slug}, &detail); err != nil {
		return errResult(err)
	}
	terminal, err := LaunchSiteShell(a.paths, detail)
	if err != nil {
		return errResult(err)
	}
	return okResult(map[string]any{"terminal": terminal, "slug": slug})
}

func (a *App) OpenSiteInEditor(slug string) UIResult {
	if err := config.ValidateSlug(slug); err != nil {
		return errResult(err)
	}
	sp := a.paths.SitePathsFor(slug)
	pubDir := filepath.Clean(sp.PublicDir)
	sitesRoot := filepath.Clean(a.paths.SitesDir)
	rel, relErr := filepath.Rel(sitesRoot, pubDir)
	if relErr != nil || rel == "." || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return errResult(ipc.NewError(ipc.CodeInvalidArgument, "Refused to open directory outside the SleekLocal sites folder.", "Verify site paths.", false))
	}
	if fi, err := os.Stat(pubDir); err != nil || !fi.IsDir() {
		return errResult(ipc.NewError(ipc.CodeSiteNotFound, fmt.Sprintf("Site public folder not found at %s.", pubDir), "Refresh the site list and retry.", false))
	}
	gcfg, _ := config.LoadOrCreateGlobalConfig(a.paths.ConfigFile)
	detected := DetectInstalledEditors()
	active, ok := ResolveActiveEditor(gcfg.PreferredEditor, gcfg.CustomEditorPath, detected)
	if !ok {
		return errResult(ipc.NewError(ipc.CodeRuntimeMissing, "No supported code editor found (VS Code, Cursor, Windsurf, Antigravity, Kiro, PhpStorm).", "Set a custom editor .exe path in Tools & Maintenance.", false))
	}
	if err := LaunchEditorSafe(active.ExePath, pubDir); err != nil {
		return errResult(err)
	}
	return okResult(map[string]any{"editor": active.Name, "path": pubDir})
}

func (a *App) GetSiteDBCredentials(slug string, reveal bool) UIResult {
	var res ipc.SiteDBCredentialsResult
	if err := a.callRPCAutoStart(15*time.Second, ipc.OpSiteDBCredentials, ipc.SiteDBCredentialsParams{
		Slug:   slug,
		Reveal: reveal,
	}, &res); err != nil {
		return errResult(err)
	}
	return okResult(res)
}

func (a *App) SetSiteMetadata(slug, group string, tags []ipc.SiteTagInfo) UIResult {
	var res ipc.SiteMetadataResult
	if err := a.callRPCAutoStart(15*time.Second, ipc.OpSiteMetadata, ipc.SiteMetadataParams{
		Slug:  slug,
		Group: group,
		Tags:  tags,
	}, &res); err != nil {
		return errResult(err)
	}
	return okResult(res)
}

func (a *App) ExportDiagnosticLogs(outPath string) UIResult {
	var res ipc.DiagnosticsExportResult
	if err := a.callRPCAutoStart(60*time.Second, ipc.OpSystemDiagnosticsExport, ipc.DiagnosticsExportParams{OutPath: outPath}, &res); err != nil {
		return errResult(err)
	}
	return okResult(res)
}

func (a *App) SetStartAtSignIn(enabled bool) UIResult {
	var res ipc.SystemAutostartResult
	if err := a.callRPCAutoStart(15*time.Second, ipc.OpSystemAutostartSet, ipc.SystemAutostartParams{Enabled: enabled}, &res); err != nil {
		return errResult(err)
	}
	return okResult(res)
}

func (a *App) GetCLIStatus() UIResult {
	sleekExe := findSiblingBinary("slpress.exe")
	binDir := ""
	if sleekExe != "" {
		binDir = filepath.Dir(sleekExe)
	} else if self, err := os.Executable(); err == nil {
		binDir = filepath.Dir(self)
		sleekExe = filepath.Join(binDir, "slpress.exe")
	}
	inPath := IsDirInUserPath(binDir)
	return okResult(map[string]any{
		"sleek_exe": sleekExe,
		"bin_dir":   binDir,
		"in_path":   inPath,
	})
}

func (a *App) AddCLIToUserPath() UIResult {
	sleekExe := findSiblingBinary("slpress.exe")
	binDir := ""
	if sleekExe != "" {
		binDir = filepath.Dir(sleekExe)
	} else if self, err := os.Executable(); err == nil {
		binDir = filepath.Dir(self)
	}
	if binDir == "" {
		return errResult(ipc.NewError(ipc.CodeRuntimeMissing, "Could not determine SleekLocal binary folder.", "Ensure slpress.exe is in the same directory as slpress-desktop.exe.", false))
	}
	added, err := AddDirToUserPath(binDir)
	if err != nil {
		return errResult(err)
	}
	return okResult(map[string]any{
		"bin_dir": binDir,
		"added":   added,
		"in_path": true,
	})
}

func (a *App) GetWorkspacePrefs() UIResult {
	gcfg, _ := config.LoadOrCreateGlobalConfig(a.paths.ConfigFile)
	detected := DetectInstalledEditors()
	active, hasActive := ResolveActiveEditor(gcfg.PreferredEditor, gcfg.CustomEditorPath, detected)
	activeName := ""
	if hasActive {
		activeName = active.Name
	}
	pref := gcfg.PreferredEditor
	if pref == "" {
		pref = "auto"
	}
	return okResult(map[string]any{
		"preferred_editor":   pref,
		"custom_editor_path": gcfg.CustomEditorPath,
		"backup_export_dir":  gcfg.BackupExportDir,
		"active_editor_name": activeName,
		"editors":            detected,
	})
}

func (a *App) SetWorkspacePrefs(p ipc.ConfigWorkspaceParams) UIResult {
	var res ipc.ConfigWorkspaceResult
	if err := a.callRPCAutoStart(10*time.Second, ipc.OpConfigWorkspaceSet, p, &res); err != nil {
		return errResult(err)
	}
	return a.GetWorkspacePrefs()
}

func (a *App) PickExecutable(title string) UIResult {
	if a.ctx == nil {
		return errResult(fmt.Errorf("window context not ready"))
	}
	p, err := runtime.OpenFileDialog(a.ctx, runtime.OpenDialogOptions{
		Title: title,
		Filters: []runtime.FileFilter{
			{DisplayName: "Executables (*.exe)", Pattern: "*.exe"},
		},
	})
	if err != nil {
		return errResult(err)
	}
	return okResult(map[string]any{"path": p})
}

// --- Site Detail: Clone, Export, Blueprint, Preview Share ---

func (a *App) CloneSite(p ipc.SiteCloneParams) UIResult {
	p.Async = true
	var job ipc.JobInfo
	if err := a.callRPCAutoStartForUAC(15*time.Second, ipc.OpSiteClone, p, &job); err != nil {
		return errResult(err)
	}
	return okResult(job)
}

func (a *App) ExportSite(slug, outPath string) UIResult {
	var job ipc.JobInfo
	if err := a.callRPCAutoStart(15*time.Second, ipc.OpSiteExport, ipc.SiteExportParams{
		Slug:    slug,
		OutPath: outPath,
		Async:   true,
	}, &job); err != nil {
		return errResult(err)
	}
	return okResult(job)
}

func (a *App) ListBlueprints() UIResult {
	var res ipc.BlueprintListResult
	if err := a.callRPCAutoStart(15*time.Second, ipc.OpBlueprintList, nil, &res); err != nil {
		return errResult(err)
	}
	return okResult(res)
}

func (a *App) SaveBlueprint(slug, name string, sanitize bool) UIResult {
	var job ipc.JobInfo
	if err := a.callRPCAutoStart(15*time.Second, ipc.OpBlueprintSave, ipc.BlueprintSaveParams{
		Slug:     slug,
		Name:     name,
		Sanitize: sanitize,
		Async:    true,
	}, &job); err != nil {
		return errResult(err)
	}
	return okResult(job)
}

func (a *App) DeleteBlueprint(name string) UIResult {
	var res ipc.BlueprintDeleteResult
	if err := a.callRPCAutoStart(15*time.Second, ipc.OpBlueprintDelete, ipc.BlueprintDeleteParams{Name: name}, &res); err != nil {
		return errResult(err)
	}
	return okResult(res)
}

func (a *App) SiteShare(p ipc.SiteShareParams) UIResult {
	var res ipc.SiteShareResult
	if err := a.callRPCAutoStart(90*time.Second, ipc.OpSiteShare, p, &res); err != nil {
		return errResult(err)
	}
	return okResult(res)
}

// --- LocalWP Importer & Native Windows Dialogs ---

func (a *App) ImportLocalWP(p ipc.SiteImportLocalWPParams) UIResult {
	p.Async = true
	var job ipc.JobInfo
	if err := a.callRPCAutoStartForUAC(15*time.Second, ipc.OpSiteImportLocalWP, p, &job); err != nil {
		return errResult(err)
	}
	return okResult(job)
}

func (a *App) PickDirectory(title string) UIResult {
	if a.ctx == nil {
		return errResult(fmt.Errorf("window context not ready"))
	}
	dir, err := runtime.OpenDirectoryDialog(a.ctx, runtime.OpenDialogOptions{
		Title: title,
	})
	if err != nil {
		return errResult(err)
	}
	return okResult(map[string]any{"path": dir})
}

func (a *App) PickSaveZip(title, defaultFilename string) UIResult {
	if a.ctx == nil {
		return errResult(fmt.Errorf("window context not ready"))
	}
	defaultDir := ""
	if gcfg, err := config.LoadOrCreateGlobalConfig(a.paths.ConfigFile); err == nil && strings.TrimSpace(gcfg.BackupExportDir) != "" {
		if fi, statErr := os.Stat(gcfg.BackupExportDir); statErr == nil && fi.IsDir() {
			defaultDir = gcfg.BackupExportDir
		}
	}
	outPath, err := runtime.SaveFileDialog(a.ctx, runtime.SaveDialogOptions{
		Title:            title,
		DefaultDirectory: defaultDir,
		DefaultFilename:  defaultFilename,
		Filters: []runtime.FileFilter{
			{DisplayName: "ZIP Archives (*.zip)", Pattern: "*.zip"},
		},
	})
	if err != nil {
		return errResult(err)
	}
	return okResult(map[string]any{"path": outPath})
}

// --- Async Jobs & AI / MCP Connect Panel ---

func (a *App) ListJobs(limit int) UIResult {
	if limit <= 0 {
		limit = 20
	}
	var res ipc.JobListResult
	if err := a.callRPCAutoStart(10*time.Second, ipc.OpJobList, ipc.JobListParams{Limit: limit}, &res); err != nil {
		return errResult(err)
	}
	return okResult(res)
}

func (a *App) GetJobStatus(jobID string) UIResult {
	var res ipc.JobInfo
	if err := a.callRPCAutoStart(10*time.Second, ipc.OpJobStatus, ipc.JobStatusParams{JobID: jobID}, &res); err != nil {
		return errResult(err)
	}
	return okResult(res)
}

func (a *App) TrustLocalCA() UIResult {
	var res ipc.SystemTrustCAResult
	if err := a.callRPCAutoStartForUAC(90*time.Second, ipc.OpSystemTrustCA, nil, &res); err != nil {
		return errResult(err)
	}
	return okResult(res)
}

func (a *App) GetMCPConnectInfo() UIResult {
	sleekCmd := "slpress"
	if self, err := os.Executable(); err == nil {
		candidate := filepath.Join(filepath.Dir(self), "slpress.exe")
		if _, statErr := os.Stat(candidate); statErr == nil {
			sleekCmd = candidate
		}
	}

	standardJSON, _ := json.MarshalIndent(map[string]any{
		"mcpServers": map[string]any{
			"sleeklocal-press": map[string]any{
				"command": sleekCmd,
				"args":    []string{"mcp"},
			},
		},
	}, "", "  ")

	vscodeJSON, _ := json.MarshalIndent(map[string]any{
		"servers": map[string]any{
			"sleeklocal-press": map[string]any{
				"type":    "stdio",
				"command": sleekCmd,
				"args":    []string{"mcp"},
			},
		},
	}, "", "  ")

	genericStdioJSON, _ := json.MarshalIndent(map[string]any{
		"transport": "stdio",
		"command":   sleekCmd,
		"args":      []string{"mcp"},
	}, "", "  ")

	escapedPath := strings.ReplaceAll(sleekCmd, `\`, `\\`)
	codexTOML := fmt.Sprintf("[mcp_servers.sleeklocal_press]\ncommand = \"%s\"\nargs = [\"mcp\"]\n", escapedPath)
	claudeCLI := fmt.Sprintf(`claude mcp add sleeklocal-press -- "%s" mcp`, sleekCmd)

	installedMap := map[string]bool{}
	for _, ed := range DetectInstalledEditors() {
		if ed.Installed {
			installedMap[ed.ID] = true
		}
	}
	if _, err := exec.LookPath("claude"); err == nil {
		installedMap["claude-code"] = true
	}
	if _, err := exec.LookPath("codex"); err == nil {
		installedMap["codex"] = true
	}
	if appData := os.Getenv("APPDATA"); appData != "" {
		if _, err := os.Stat(filepath.Join(appData, "Claude")); err == nil {
			installedMap["claude-desktop"] = true
		}
	}
	if localApp := os.Getenv("LOCALAPPDATA"); localApp != "" {
		if _, err := os.Stat(filepath.Join(localApp, "AnthropicClaude", "claude.exe")); err == nil {
			installedMap["claude-desktop"] = true
		}
	}

	return okResult(map[string]any{
		"sleek_command": sleekCmd,
		"agent_guide":   ipc.AgentInstructions,
		"clients": []map[string]any{
			{
				"id":          "antigravity",
				"name":        "Antigravity",
				"format":      "JSON",
				"installed":   installedMap["antigravity"],
				"config_hint": "Add to your Antigravity MCP server configuration (mcp_config.json):",
				"snippet":     string(standardJSON),
			},
			{
				"id":          "claude-code",
				"name":        "Claude Code",
				"format":      "JSON / CLI",
				"installed":   installedMap["claude-code"],
				"config_hint": "Run in terminal (`" + claudeCLI + "`) or add to `.mcp.json`:",
				"snippet":     string(standardJSON),
				"cli":         claudeCLI,
			},
			{
				"id":          "codex",
				"name":        "Codex",
				"format":      "TOML / JSON",
				"installed":   installedMap["codex"],
				"config_hint": "Add to `~/.codex/config.toml` (or JSON mcpServers):",
				"snippet":     codexTOML,
				"json":        string(standardJSON),
			},
			{
				"id":          "cursor",
				"name":        "Cursor",
				"format":      "JSON",
				"installed":   installedMap["cursor"],
				"config_hint": "Add to `.cursor/mcp.json` or `~/.cursor/mcp.json`:",
				"snippet":     string(standardJSON),
			},
			{
				"id":          "vscode",
				"name":        "VS Code",
				"format":      "JSON",
				"installed":   installedMap["vscode"],
				"config_hint": "Add to `.vscode/mcp.json` (GitHub Copilot / VS Code MCP):",
				"snippet":     string(vscodeJSON),
			},
			{
				"id":          "windsurf",
				"name":        "Windsurf",
				"format":      "JSON",
				"installed":   installedMap["windsurf"],
				"config_hint": "Add to your Windsurf MCP config (`~/.codeium/windsurf/mcp_config.json`):",
				"snippet":     string(standardJSON),
			},
			{
				"id":          "kiro",
				"name":        "Kiro",
				"format":      "JSON",
				"installed":   installedMap["kiro"],
				"config_hint": "Add to `.kiro/settings/mcp.json` (workspace) or `~/.kiro/settings/mcp.json`:",
				"snippet":     string(standardJSON),
			},
			{
				"id":          "claude-desktop",
				"name":        "Claude Desktop",
				"format":      "JSON",
				"installed":   installedMap["claude-desktop"],
				"config_hint": "Add to `%APPDATA%\\Claude\\claude_desktop_config.json`, then restart Claude Desktop:",
				"snippet":     string(standardJSON),
			},
			{
				"id":          "other-mcp",
				"name":        "Other MCP Client",
				"format":      "JSON",
				"installed":   false,
				"config_hint": "Works with any MCP-compatible AI tool: point a local stdio MCP server at `slpress.exe` with argument `mcp`:",
				"snippet":     string(genericStdioJSON),
			},
		},
	})
}
