// Command sleek is the ultra-lightweight thin CLI (and future MCP stdio bridge).
// CRITICAL INVARIANT: cmd/slpress MUST NEVER import modernc.org/sqlite or internal/state.
package main

import (
	"bytes"
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"time"

	sleeklocal "github.com/SleekEngine/sleeklocal-press"
	"github.com/SleekEngine/sleeklocal-press/internal/caddy"
	"github.com/SleekEngine/sleeklocal-press/internal/config"
	"github.com/SleekEngine/sleeklocal-press/internal/daemon"
	"github.com/SleekEngine/sleeklocal-press/internal/ipc"
	"github.com/SleekEngine/sleeklocal-press/internal/runtimes"
	"github.com/SleekEngine/sleeklocal-press/internal/sites"
	"github.com/SleekEngine/sleeklocal-press/internal/supervisor"
)

var Version = "0.1.0"

func main() {
	os.Exit(run(os.Args[1:], os.Stdout, os.Stderr))
}

func run(args []string, stdout, stderr io.Writer) int {
	jsonOut, cleanedArgs := extractGlobalJSONFlag(args)
	if len(cleanedArgs) == 0 {
		printUsage(stdout)
		return 0
	}

	cmd := cleanedArgs[0]
	rest := cleanedArgs[1:]

	// `slpress mcp` takes over stdin/stdout directly for pure JSON-RPC framing.
	if cmd == "mcp" {
		return cmdMCP(rest, os.Stdin, stdout, stderr)
	}

	var (
		data any
		err  error
	)

	switch cmd {
	case "init":
		data, err = cmdInit(rest, jsonOut, stderr)
	case "doctor":
		data, err = cmdDoctor(rest)
	case "runtimes":
		data, err = cmdRuntimes(rest)
	case "daemon":
		data, err = cmdDaemon(rest)
	case "create":
		data, err = cmdSiteCreate(rest)
	case "delete":
		data, err = cmdSiteDelete(rest)
	case "wp":
		data, err = cmdSiteWP(rest)
	case "mount":
		data, err = cmdSiteMount(rest)
	case "unmount":
		data, err = cmdSiteUnmount(rest)
	case "start":
		data, err = cmdSiteStart(rest)
	case "stop":
		data, err = cmdSiteStop(rest)
	case "list":
		data, err = cmdSiteList(rest)
	case "status":
		data, err = cmdStatus(rest)
	case "domain":
		data, err = cmdSiteDomain(rest)
	case "port":
		data, err = cmdSitePort(rest)
	case "snapshot":
		data, err = cmdSnapshot(rest)
	case "clone":
		data, err = cmdSiteClone(rest)
	case "php":
		data, err = cmdSitePHP(rest)
	case "core-version":
		data, err = cmdCoreVersion(rest)
	case "core-update":
		data, err = cmdCoreUpdate(rest)
	case "config":
		data, err = cmdSiteConfig(rest)
	case "xdebug":
		data, err = cmdSiteXdebug(rest)
	case "imagick":
		data, err = cmdSiteImagick(rest)
	case "flush-cache":
		data, err = cmdSiteFlushCaches(rest)
	case "meta":
		data, err = cmdSiteMetadata(rest)
	case "adminer":
		data, err = cmdSiteAdminer(rest)
	case "logs":
		data, err = cmdSiteLogs(rest)
	case "mail":
		data, err = cmdMail(rest)
	case "gc":
		data, err = cmdGC(rest)
	case "protect":
		data, err = cmdProtect(rest, stderr)
	case "uninstall-ca":
		data, err = cmdUninstallCA(rest)
	case "_elevate-net":
		data, err = cmdElevateNet(rest)
	case "uninstall":
		data, err = cmdUninstall(rest, stderr)
	case "agent-guide":
		data = cmdAgentGuide()
	case "job":
		data, err = cmdJob(rest)
	case "request":
		data, err = cmdSiteRequest(rest)
	case "db-query":
		data, err = cmdSiteDBQuery(rest)
	case "login":
		data, err = cmdSiteLogin(rest)
	case "db-version":
		data, err = cmdSiteDBVersion(rest)
	case "import-localwp":
		data, err = cmdImportLocalWP(rest)
	case "export":
		data, err = cmdSiteExport(rest)
	case "import":
		data, err = cmdSiteImport(rest)
	case "blueprint":
		data, err = cmdBlueprint(rest)
	case "share":
		data, err = cmdSiteShare(rest, stderr)
	case "self-update", "update":
		data, err = cmdSelfUpdate(rest)
	case "ui", "dashboard":
		data, err = cmdOpenUI()
	case "version", "--version", "-v":
		data = map[string]any{
			"binary":  "slpress",
			"version": Version,
			"go":      runtime.Version(),
			"os":      runtime.GOOS,
			"arch":    runtime.GOARCH,
		}
	case "help", "-h", "--help":
		printUsage(stdout)
		return 0
	default:
		err = ipc.NewError(
			ipc.CodeInvalidArgument,
			fmt.Sprintf("Unknown command %q.", cmd),
			"Run `slpress help` to see available commands.",
			false,
		)
	}

	if err != nil {
		var helpErr subcommandHelpError
		if errors.As(err, &helpErr) {
			fmt.Fprint(stdout, helpErr.text)
			return 0
		}
		apiErr := ipc.AsAPIError(err)
		if apiErr.Message == flag.ErrHelp.Error() {
			if apiErr.Hint != "" {
				fmt.Fprintln(stdout, apiErr.Hint)
			} else {
				printUsage(stdout)
			}
			return 0
		}
		if jsonOut {
			_ = ipc.WriteErrorJSON(stdout, apiErr)
		} else {
			fmt.Fprintf(stderr, "Error [%s]: %s\nHint: %s\n", apiErr.Code, apiErr.Message, apiErr.Hint)
		}
		return exitCodeForResult(cmd, nil, apiErr)
	}

	if wpRes, ok := data.(ipc.SiteWPResult); ok {
		if jsonOut {
			_ = ipc.WriteJSON(stdout, wpRes)
		} else {
			if wpRes.Stdout != "" {
				fmt.Fprint(stdout, wpRes.Stdout)
			}
			if wpRes.Stderr != "" {
				fmt.Fprint(stderr, wpRes.Stderr)
			}
		}
		return wpRes.ExitCode
	}

	exitCode := exitCodeForResult(cmd, data, nil)
	if jsonOut {
		_ = ipc.WriteJSON(stdout, data)
		return exitCode
	}
	renderHuman(stdout, cmd, rest, data)
	return exitCode
}

// exitCodeForResult maps command outcomes to documented CLI exit codes.
// For `slpress uninstall`:
//
//	0 = clean uninstall (or CA already absent / removed cleanly)
//	1 = other error
//	2 = PROTECTED_SITE_BLOCKED
//	3 = uninstall completed, local Root CA still trusted (recovery copy saved)
func exitCodeForResult(cmd string, data any, err error) int {
	if err != nil {
		if cmd == "uninstall" && ipc.AsAPIError(err).Code == ipc.CodeProtectedSiteBlocked {
			return daemon.UninstallExitProtectedSite
		}
		return daemon.UninstallExitError
	}
	if uninstRes, ok := data.(daemon.UninstallResult); ok && uninstRes.CAStillTrusted {
		return daemon.UninstallExitCAStillTrusted
	}
	return daemon.UninstallExitOK
}

func pipeClientOpts() ipc.ClientOptions {
	expected, _ := daemon.FindDaemonBinary()
	return ipc.ClientOptions{
		PipeName:           ipc.DefaultPipeName,
		ExpectedServerPath: expected,
		DialTimeout:        3 * time.Second,
	}
}

func cmdInit(args []string, jsonOut bool, progressOut io.Writer) (any, error) {
	fs := flag.NewFlagSet("init", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	var homeFlag string
	fs.StringVar(&homeFlag, "home", "", "Data root directory (written to %LOCALAPPDATA%\\SleekLocal\\home.toml)")
	if err := parseSubcommandFlags(fs, args, "Usage: slpress init --home <path> [--json]"); err != nil {
		return nil, err
	}

	targetHome := strings.TrimSpace(homeFlag)
	if targetHome == "" {
		if res, err := config.ResolveHome(); err == nil {
			targetHome = res.Home
		} else {
			return nil, ipc.NewError(
				ipc.CodeInvalidArgument,
				"Missing --home path for first-time initialization.",
				"Run `slpress init --home D:\\SleekLocal-Press-Data` (or any non-C: path).",
				false,
			)
		}
	}

	if err := config.ValidateHomePath(targetHome); err != nil {
		return nil, err
	}

	absHome, err := filepath.Abs(targetHome)
	if err != nil {
		return nil, ipc.NewError(ipc.CodeInvalidArgument, fmt.Sprintf("Invalid --home path: %v", err), "Provide a valid directory path.", false)
	}

	pointerFile, err := config.WriteHomePointer(absHome)
	if err != nil {
		return nil, ipc.NewError(ipc.CodeInternalError, fmt.Sprintf("Failed to write home.toml: %v", err), "Check permissions on %LOCALAPPDATA%\\SleekLocal.", false)
	}

	paths := config.NewPaths(absHome)
	if err := paths.EnsureDirs(); err != nil {
		return nil, ipc.NewError(ipc.CodeInternalError, fmt.Sprintf("Failed to create SleekLocal Press directories: %v", err), "Verify write access to --home.", false)
	}

	globalCfg, err := config.LoadOrCreateGlobalConfig(paths.ConfigFile)
	if err != nil {
		return nil, ipc.NewError(ipc.CodeInternalError, fmt.Sprintf("Failed to initialize config.toml: %v", err), "Check config.toml permissions.", false)
	}

	// Ensure DPAPI-encrypted MariaDB root secret exists.
	if _, err := supervisor.LoadOrCreateSecrets(paths.SecretsFile); err != nil {
		return nil, ipc.NewError(ipc.CodeInternalError, fmt.Sprintf("Failed to initialize secrets.dpapi: %v", err), "Verify Windows DPAPI availability for current user.", false)
	}

	manifest, keyIdx, trustedComment, _, err := runtimes.LoadEffectiveManifest(
		paths,
		sleeklocal.EmbeddedRuntimesJSON,
		sleeklocal.EmbeddedRuntimesSig,
		runtimes.TrustedPublicKeys,
	)
	if err != nil {
		return nil, err
	}

	var progressFn func(string)
	if !jsonOut {
		progressFn = func(msg string) { fmt.Fprintln(progressOut, msg) }
		fmt.Fprintf(progressOut, "Initializing SleekLocal Press at %s\n", absHome)
		fmt.Fprintf(progressOut, "Pointer written: %s\n", pointerFile)
		fmt.Fprintf(progressOut, "Manifest verified via minisign key #%d (%s)\n", keyIdx+1, trustedComment)
	}

	mgr := runtimes.NewManager(paths, manifest, progressFn)
	results, err := mgr.InitDefaults(context.Background())
	if err != nil {
		return nil, err
	}

	var warnings []string
	if w := config.WarnIfOnCDrive(absHome); w != "" {
		warnings = append(warnings, w)
	}
	vcStatus := config.CheckVCRuntime()
	if !vcStatus.Present && vcStatus.Warning != "" {
		warnings = append(warnings, vcStatus.Warning)
	}

	// Register per-user Scheduled Task SleekLocal-Press-Daemon if slpressd.exe is present.
	taskRegistered := false
	if sleekdPath, err := daemon.FindDaemonBinary(); err == nil {
		if regErr := daemon.RegisterScheduledTask(sleekdPath, paths.Home, paths.TmpDir); regErr != nil {
			warnings = append(warnings, fmt.Sprintf("Scheduled Task %s registration skipped: %v", daemon.TaskName, regErr))
		} else {
			taskRegistered = true
		}
	}

	return map[string]any{
		"home":                 absHome,
		"pointer_file":         pointerFile,
		"config_file":          paths.ConfigFile,
		"secrets_file":         paths.SecretsFile,
		"task_registered":      taskRegistered,
		"global_config":        globalCfg,
		"manifest_key_index":   keyIdx,
		"manifest_comment":     trustedComment,
		"downloaded_count":     len(results),
		"runtimes":             results,
		"c_drive_redirects":    cDriveRedirectSummary(paths),
		"vc_runtime":           vcStatus,
		"warnings":             warnings,
		"total_runtimes_bytes": runtimes.DirSizeBytes(paths.RuntimesDir),
	}, nil
}

func cmdDoctor(args []string) (any, error) {
	reordered := reorderFlagsFirst(args, map[string]bool{
		"--bundle": true, "-bundle": true,
	})
	fs := flag.NewFlagSet("doctor", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	var caddySmoke bool
	var bundlePath string
	fs.BoolVar(&caddySmoke, "caddy-smoke", false, "Run live Caddy AF_UNIX start & reload smoke test")
	fs.StringVar(&bundlePath, "bundle", "", "Export a redacted diagnostic logs .zip bundle to this path")
	if err := parseSubcommandFlags(fs, reordered, "Usage: slpress doctor [--caddy-smoke] [--bundle <file.zip>] [--json]"); err != nil {
		return nil, err
	}

	res, err := config.ResolveHome()
	if err != nil {
		return nil, err
	}
	paths := config.NewPaths(res.Home)
	globalCfg, err := config.LoadOrCreateGlobalConfig(paths.ConfigFile)
	if err != nil {
		return nil, ipc.NewError(ipc.CodeInternalError, err.Error(), "Run `slpress init --home <path>` to repair config.toml.", false)
	}

	manifest, keyIdx, trustedComment, _, err := runtimes.LoadEffectiveManifest(
		paths,
		sleeklocal.EmbeddedRuntimesJSON,
		sleeklocal.EmbeddedRuntimesSig,
		runtimes.TrustedPublicKeys,
	)
	if err != nil {
		return nil, err
	}

	mgr := runtimes.NewManager(paths, manifest, nil)
	statuses := mgr.ListStatuses()

	defaultsReady := true
	missingDefaults := []string{}
	extraInstalled := []string{}
	for _, st := range statuses {
		if st.Default && !st.Installed {
			defaultsReady = false
			missingDefaults = append(missingDefaults, st.ID)
		}
		if !st.Default && st.Installed {
			extraInstalled = append(extraInstalled, st.ID)
		}
	}

	var warnings []string
	if w := config.WarnIfOnCDrive(res.Home); w != "" {
		warnings = append(warnings, w)
	}
	vcStatus := config.CheckVCRuntime()
	if !vcStatus.Present && vcStatus.Warning != "" {
		warnings = append(warnings, vcStatus.Warning)
	}
	if !defaultsReady {
		warnings = append(warnings, fmt.Sprintf("Missing default runtimes: %s. Run `slpress init`.", strings.Join(missingDefaults, ", ")))
	}

	taskInfo := daemon.QueryScheduledTask()
	var daemonStatus ipc.DaemonStatusInfo
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	_, dErr := ipc.CallPipe(ctx, pipeClientOpts(), ipc.OpDaemonStatus, nil, &daemonStatus)
	cancel()
	if dErr != nil {
		daemonStatus = ipc.DaemonStatusInfo{
			Running:        false,
			Home:           res.Home,
			HomeSource:     res.Source,
			PipeName:       ipc.DefaultPipeName,
			TaskRegistered: taskInfo.Registered,
		}
	} else if daemonStatus.Running && daemonStatus.RunningSites > 0 {
		// Warn explicitly whenever a running site's Caddy or shared MariaDB is down.
		if !daemonStatus.Caddy.Running {
			warnings = append(warnings, fmt.Sprintf("Caddy web server is not running while %d site(s) are active. Run `slpress start <slug>` or inspect logs\\caddy-process.log.", daemonStatus.RunningSites))
		}
		if !daemonStatus.MariaDB.Running {
			var siteList []ipc.SiteSummary
			lCtx, lCancel := context.WithTimeout(context.Background(), 2*time.Second)
			_, lErr := ipc.CallPipe(lCtx, pipeClientOpts(), ipc.OpSiteList, nil, &siteList)
			lCancel()
			if lErr == nil {
				var brokenDB []string
				for _, s := range siteList {
					if strings.EqualFold(s.Status, "running") && strings.EqualFold(s.DBMode, "mariadb") {
						brokenDB = append(brokenDB, s.Slug)
					}
				}
				if len(brokenDB) > 0 {
					warnings = append(warnings, fmt.Sprintf("Shared MariaDB is not running while MariaDB site(s) are active: %s. Run `slpress start %s` or inspect logs\\mariadb-*-error.log.", strings.Join(brokenDB, ", "), brokenDB[0]))
				}
			}
		}
	}

	freeBytes, _ := config.DiskFreeBytes(res.Home)
	report := map[string]any{
		"home":                res,
		"home_disk_bytes":     runtimes.DirSizeBytes(paths.Home),
		"runtimes_disk_bytes": runtimes.DirSizeBytes(paths.RuntimesDir),
		"volume_free_bytes":   freeBytes,
		"manifest_verified":   true,
		"manifest_key_index":  keyIdx,
		"manifest_comment":    trustedComment,
		"defaults_ready":      defaultsReady,
		"missing_defaults":    missingDefaults,
		"on_demand_installed": extraInstalled,
		"runtimes":            statuses,
		"daemon":              daemonStatus,
		"scheduled_task":      taskInfo,
		"c_drive_redirects":   cDriveRedirectSummary(paths),
		"vc_runtime":          vcStatus,
		"defender_suggestion": fmt.Sprintf(`Add-MpPreference -ExclusionPath "%s","%s"`, paths.SitesDir, paths.RuntimesDir),
		"warnings":            warnings,
		"global_config":       globalCfg,
	}

	if caddySmoke {
		if !defaultsReady {
			return nil, ipc.NewError(ipc.CodeRuntimeMissing, "Caddy is not installed yet.", "Run `slpress init --home <path>` first.", false)
		}
		smokeCtx, smokeCancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer smokeCancel()
		cm := caddy.NewManager(paths, globalCfg.CaddyAdminFallbackPort)
		smoke, smokeErr := cm.RunSmokeTest(smokeCtx)
		if smokeErr != nil {
			return nil, ipc.NewError(ipc.CodeInternalError, fmt.Sprintf("Caddy smoke test failed: %v", smokeErr), "Inspect Caddy permissions and firewall settings.", true)
		}
		report["caddy_smoke_test"] = smoke
	}

	if strings.TrimSpace(bundlePath) != "" {
		bundleRes, bErr := sites.ExportDiagnosticsBundle(paths, report, bundlePath)
		if bErr != nil {
			return nil, ipc.NewError(ipc.CodeInternalError, fmt.Sprintf("Failed to export diagnostic logs bundle: %v", bErr), "Check output path permissions and retry.", false)
		}
		report["diagnostics_bundle"] = bundleRes
	}

	return report, nil
}

func cmdRuntimes(args []string) (any, error) {
	if len(args) == 0 {
		return nil, ipc.NewError(ipc.CodeInvalidArgument, "Missing runtimes subcommand.", "Usage: slpress runtimes <list|remove <id>|prune> [--json]", false)
	}
	switch args[0] {
	case "list":
		res, err := config.ResolveHome()
		if err != nil {
			return nil, err
		}
		paths := config.NewPaths(res.Home)
		manifest, keyIdx, trustedComment, manifestSrc, err := runtimes.LoadEffectiveManifest(
			paths,
			sleeklocal.EmbeddedRuntimesJSON,
			sleeklocal.EmbeddedRuntimesSig,
			runtimes.TrustedPublicKeys,
		)
		if err != nil {
			return nil, err
		}
		mgr := runtimes.NewManager(paths, manifest, nil)
		return map[string]any{
			"home":               res.Home,
			"manifest_source":    manifestSrc,
			"manifest_updated":   manifest.UpdatedAt,
			"manifest_key_index": keyIdx,
			"manifest_comment":   trustedComment,
			"runtimes":           mgr.ListStatuses(),
		}, nil
	case "update":
		return cmdRuntimesUpdate(args[1:])
	case "remove":
		if len(args) != 2 {
			return nil, ipc.NewError(ipc.CodeInvalidArgument, "Expected runtime ID.", "Usage: slpress runtimes remove <id> [--json]", false)
		}
		if _, err := ensureDaemonStarted(); err != nil {
			return nil, err
		}
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		var out ipc.RuntimeRemoveResult
		if _, err := ipc.CallPipe(ctx, pipeClientOpts(), ipc.OpRuntimesRemove, ipc.RuntimeIDParams{ID: args[1]}, &out); err != nil {
			return nil, err
		}
		return out, nil
	case "prune":
		if len(args) != 1 {
			return nil, ipc.NewError(ipc.CodeInvalidArgument, "Unexpected arguments to `slpress runtimes prune`.", "Usage: slpress runtimes prune [--json]", false)
		}
		if _, err := ensureDaemonStarted(); err != nil {
			return nil, err
		}
		ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
		defer cancel()
		var out ipc.RuntimePruneResult
		if _, err := ipc.CallPipe(ctx, pipeClientOpts(), ipc.OpRuntimesPrune, nil, &out); err != nil {
			return nil, err
		}
		return out, nil
	default:
		return nil, ipc.NewError(ipc.CodeInvalidArgument, fmt.Sprintf("Unknown runtimes subcommand %q.", args[0]), "Usage: slpress runtimes <list|update|remove <id>|prune> [--json]", false)
	}
}

func cmdDaemon(args []string) (any, error) {
	if len(args) == 0 {
		return nil, ipc.NewError(ipc.CodeInvalidArgument, "Missing daemon subcommand.", "Usage: slpress daemon <start|stop|status> [--json]", false)
	}
	res, err := config.ResolveHome()
	if err != nil {
		return nil, err
	}
	paths := config.NewPaths(res.Home)

	switch args[0] {
	case "start":
		trayMode := false
		for _, a := range args[1:] {
			if a == "--tray" || a == "-tray" {
				trayMode = true
			}
		}
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		return daemon.StartDaemonWithOptions(ctx, paths, "", trayMode)

	case "stop":
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		opts := pipeClientOpts()
		opts.DialTimeout = 1 * time.Second
		var stopResp map[string]any
		ident, err := ipc.CallPipe(ctx, opts, ipc.OpDaemonStop, ipc.DaemonStopParams{Reason: "cli slpress daemon stop"}, &stopResp)
		if err != nil {
			var apiErr *ipc.APIError
			if errors.As(err, &apiErr) && apiErr.Code == ipc.CodeDaemonUnreachable {
				return map[string]any{
					"stopped":         true,
					"already_stopped": true,
					"pipe_name":       ipc.DefaultPipeName,
				}, nil
			}
			return nil, err
		}

		// Wait for the actual slpressd OS process (and its Job Object children like MariaDB) to fully exit.
		exited := daemon.WaitForProcessExit(ident.PID, 20*time.Second)
		return map[string]any{
			"stopped":         exited,
			"already_stopped": false,
			"pid":             ident.PID,
			"pipe_name":       ipc.DefaultPipeName,
		}, nil

	case "status":
		return queryDaemonStatusOrStopped(res)

	default:
		return nil, ipc.NewError(ipc.CodeInvalidArgument, fmt.Sprintf("Unknown daemon subcommand %q.", args[0]), "Usage: slpress daemon <start|stop|status> [--json]", false)
	}
}

func queryDaemonStatusOrStopped(res config.HomeResolution) (ipc.DaemonStatusInfo, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()

	var st ipc.DaemonStatusInfo
	_, err := ipc.CallPipe(ctx, pipeClientOpts(), ipc.OpDaemonStatus, nil, &st)
	if err != nil {
		var apiErr *ipc.APIError
		if errors.As(err, &apiErr) && apiErr.Code == ipc.CodeDaemonUnreachable {
			ti := daemon.QueryScheduledTask()
			return ipc.DaemonStatusInfo{
				Running:        false,
				Home:           res.Home,
				HomeSource:     res.Source,
				PipeName:       ipc.DefaultPipeName,
				AuditLogPath:   config.NewPaths(res.Home).AuditLogFile,
				TaskRegistered: ti.Registered,
			}, nil
		}
		return ipc.DaemonStatusInfo{}, err
	}
	return st, nil
}

func ensureDaemonStarted() (config.Paths, error) {
	res, err := config.ResolveHome()
	if err != nil {
		return config.Paths{}, err
	}
	paths := config.NewPaths(res.Home)
	startCtx, startCancel := context.WithTimeout(context.Background(), 15*time.Second)
	_, err = daemon.StartDaemon(startCtx, paths, "")
	startCancel()
	if err != nil {
		return paths, err
	}
	return paths, nil
}

func cmdSiteCreate(args []string) (any, error) {
	asyncMode, cleaned := extractAsyncWaitFlags(args)
	reordered := reorderFlagsFirst(cleaned, map[string]bool{
		"--db": true, "-db": true,
		"--php": true, "-php": true,
		"--blueprint": true, "-blueprint": true,
		"--tld": true, "-tld": true,
		"--title": true, "-title": true,
		"--admin-user": true, "-admin-user": true,
		"--admin-pass": true, "-admin-pass": true,
		"--admin-email": true, "-admin-email": true,
	})
	fs := flag.NewFlagSet("create", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	var (
		dbMode     string
		phpVer     string
		blueprint  string
		httpsFlag  bool
		portFlag   bool
		tld        string
		title      string
		adminUser  string
		adminPass  string
		adminEmail string
		noStart    bool
	)
	fs.StringVar(&dbMode, "db", "mariadb", "Database engine: mariadb (default) or sqlite (Quick Sandbox Mode)")
	fs.StringVar(&phpVer, "php", "", "PHP branch (default 8.4)")
	fs.StringVar(&blueprint, "blueprint", "", "Create site from a saved reusable blueprint")
	fs.BoolVar(&httpsFlag, "https", true, "Enable https://<slug>.test (default true; falls back to localhost port if skipped)")
	fs.BoolVar(&portFlag, "port", false, "Use zero-UAC localhost port mode (http://127.0.0.1:<port>) instead of .test HTTPS")
	fs.StringVar(&tld, "tld", "test", "HTTPS domain TLD: test (default) or local")
	fs.StringVar(&title, "title", "", "WordPress site title")
	fs.StringVar(&adminUser, "admin-user", "admin", "Initial WordPress admin username")
	fs.StringVar(&adminPass, "admin-pass", "", "Initial WordPress admin password (random if omitted)")
	fs.StringVar(&adminEmail, "admin-email", "", "Initial WordPress admin email")
	fs.BoolVar(&noStart, "no-start", false, "Create site without starting PHP/Caddy")
	if err := parseSubcommandFlags(fs, reordered, "Usage: slpress create <slug> [--db mariadb|sqlite] [--php 8.4] [--blueprint <name>] [--port] [--https] [--json]"); err != nil {
		return nil, err
	}
	pos := fs.Args()
	if len(pos) != 1 {
		return nil, ipc.NewError(ipc.CodeInvalidArgument, "Expected exactly one site slug.", "Usage: slpress create <slug> [--db mariadb|sqlite] [--php 8.4] [--blueprint <name>] [--port] [--json]", false)
	}
	slug := pos[0]
	if err := config.ValidateSlug(slug); err != nil {
		return nil, err
	}

	if _, err := ensureDaemonStarted(); err != nil {
		return nil, err
	}

	useHTTPS := httpsFlag && !portFlag
	params := ipc.SiteCreateParams{
		Slug:       slug,
		DBMode:     dbMode,
		PHPVersion: phpVer,
		Blueprint:  blueprint,
		HTTPS:      useHTTPS,
		PortOnly:   !useHTTPS,
		TLD:        tld,
		Title:      title,
		AdminUser:  adminUser,
		AdminPass:  adminPass,
		AdminEmail: adminEmail,
		NoStart:    noStart,
		Async:      asyncMode,
	}
	if asyncMode {
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		var job ipc.JobInfo
		if _, err := ipc.CallPipe(ctx, pipeClientOpts(), ipc.OpSiteCreate, params, &job); err != nil {
			return nil, err
		}
		return job, nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
	defer cancel()
	var result ipc.SiteCreateResult
	if _, err := ipc.CallPipe(ctx, pipeClientOpts(), ipc.OpSiteCreate, params, &result); err != nil {
		return nil, err
	}
	return result, nil
}

func cmdSiteDelete(args []string) (any, error) {
	if len(args) != 1 {
		return nil, ipc.NewError(ipc.CodeInvalidArgument, "Expected exactly one site slug.", "Usage: slpress delete <slug> [--json]", false)
	}
	slug := args[0]
	if err := config.ValidateSlug(slug); err != nil {
		return nil, err
	}
	if _, err := ensureDaemonStarted(); err != nil {
		return nil, err
	}

	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	var result ipc.SiteDeleteResult
	_, err := ipc.CallPipe(ctx, pipeClientOpts(), ipc.OpSiteDelete, ipc.SiteSlugParams{Slug: slug}, &result)
	if err != nil {
		var apiErr *ipc.APIError
		if errors.As(err, &apiErr) && apiErr.Code == ipc.CodeHumanConfirmRequired && ipc.IsInteractiveConsole() {
			answer, rErr := ipc.ReadInteractiveLine(os.Stderr, fmt.Sprintf("%s\nType DELETE %s to confirm permanent deletion: ", apiErr.Message, slug))
			if rErr != nil {
				return nil, rErr
			}
			if answer != "DELETE "+slug {
				return nil, ipc.NewError(ipc.CodeHumanConfirmRequired, "Deletion cancelled by user.", "No files were deleted.", false)
			}
			if _, err2 := ipc.CallPipe(ctx, pipeClientOpts(), ipc.OpSiteDelete, ipc.SiteSlugParams{Slug: slug, ConfirmManualSnapshots: true}, &result); err2 != nil {
				return nil, err2
			}
			return result, nil
		}
		return nil, err
	}
	return result, nil
}

func cmdSiteWP(args []string) (any, error) {
	dashIdx := -1
	for i, a := range args {
		if a == "--" {
			dashIdx = i
			break
		}
	}
	var (
		slug   string
		wpArgs []string
	)
	if dashIdx >= 0 {
		before := args[:dashIdx]
		wpArgs = args[dashIdx+1:]
		if len(before) > 1 {
			return nil, ipc.NewError(ipc.CodeInvalidArgument, "Expected at most one site slug before `--`.", "Usage: slpress wp [slug] -- <args...>", false)
		}
		if len(before) == 1 {
			slug = before[0]
		}
	} else {
		if len(args) < 2 {
			return nil, ipc.NewError(ipc.CodeInvalidArgument, "Missing `--` separator and WP-CLI arguments.", "Usage: slpress wp [slug] -- <args...>", false)
		}
		slug = args[0]
		wpArgs = args[1:]
	}

	if len(wpArgs) == 0 {
		return nil, ipc.NewError(ipc.CodeInvalidArgument, "No WP-CLI arguments provided after `--`.", "Usage: slpress wp [slug] -- <args...>", false)
	}
	if slug != "" {
		if err := config.ValidateSlug(slug); err != nil {
			return nil, err
		}
	}

	cwd, _ := os.Getwd()
	if _, err := ensureDaemonStarted(); err != nil {
		return nil, err
	}

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
	defer cancel()
	var result ipc.SiteWPResult
	params := ipc.SiteWPParams{
		Slug: slug,
		CWD:  cwd,
		Args: wpArgs,
	}
	if _, err := ipc.CallPipe(ctx, pipeClientOpts(), ipc.OpSiteWP, params, &result); err != nil {
		return nil, err
	}
	return result, nil
}

func cmdSiteMount(args []string) (any, error) {
	reordered := reorderFlagsFirst(args, map[string]bool{
		"--type": true, "-type": true,
		"--as": true, "-as": true,
	})
	fs := flag.NewFlagSet("mount", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	var (
		mountType string
		asName    string
	)
	fs.StringVar(&mountType, "type", "plugin", "Mount type: plugin or theme")
	fs.StringVar(&asName, "as", "", "Target folder name inside wp-content/plugins or themes")
	if err := parseSubcommandFlags(fs, reordered, "Usage: slpress mount <slug> <local-dir> [--type plugin|theme] [--as name] [--json]"); err != nil {
		return nil, err
	}
	pos := fs.Args()
	if len(pos) != 2 {
		return nil, ipc.NewError(ipc.CodeInvalidArgument, "Expected <slug> and <local-dir>.", "Usage: slpress mount <slug> <local-dir> [--type plugin|theme] [--as name] [--json]", false)
	}
	slug := pos[0]
	if err := config.ValidateSlug(slug); err != nil {
		return nil, err
	}
	absLocal, err := filepath.Abs(pos[1])
	if err != nil {
		return nil, ipc.NewError(ipc.CodeInvalidArgument, fmt.Sprintf("Invalid local directory: %v", err), "Provide a valid existing directory path.", false)
	}

	if _, err := ensureDaemonStarted(); err != nil {
		return nil, err
	}

	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()
	var result ipc.SiteMountResult
	params := ipc.SiteMountParams{
		Slug:     slug,
		LocalDir: absLocal,
		Type:     mountType,
		AsName:   asName,
	}
	if _, err := ipc.CallPipe(ctx, pipeClientOpts(), ipc.OpSiteMount, params, &result); err != nil {
		return nil, err
	}
	return result, nil
}

func cmdSiteUnmount(args []string) (any, error) {
	if len(args) != 2 {
		return nil, ipc.NewError(ipc.CodeInvalidArgument, "Expected <slug> and <name>.", "Usage: slpress unmount <slug> <name> [--json]", false)
	}
	slug := args[0]
	name := args[1]
	if err := config.ValidateSlug(slug); err != nil {
		return nil, err
	}
	if _, err := ensureDaemonStarted(); err != nil {
		return nil, err
	}

	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()
	var result ipc.SiteMountResult
	if _, err := ipc.CallPipe(ctx, pipeClientOpts(), ipc.OpSiteUnmount, ipc.SiteUnmountParams{Slug: slug, Name: name}, &result); err != nil {
		return nil, err
	}
	return result, nil
}

func cmdSiteStart(args []string) (any, error) {
	if len(args) != 1 {
		return nil, ipc.NewError(ipc.CodeInvalidArgument, "Expected exactly one site slug.", "Usage: slpress start <slug> [--json]", false)
	}
	slug := args[0]
	if err := config.ValidateSlug(slug); err != nil {
		return nil, err
	}

	if _, err := ensureDaemonStarted(); err != nil {
		return nil, err
	}

	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	var result ipc.SiteActionResult
	if _, err := ipc.CallPipe(ctx, pipeClientOpts(), ipc.OpSiteStart, ipc.SiteSlugParams{Slug: slug}, &result); err != nil {
		return nil, err
	}
	return result, nil
}

func cmdSiteStop(args []string) (any, error) {
	if len(args) != 1 {
		return nil, ipc.NewError(ipc.CodeInvalidArgument, "Expected exactly one site slug.", "Usage: slpress stop <slug> [--json]", false)
	}
	slug := args[0]
	if err := config.ValidateSlug(slug); err != nil {
		return nil, err
	}

	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()
	var result ipc.SiteActionResult
	if _, err := ipc.CallPipe(ctx, pipeClientOpts(), ipc.OpSiteStop, ipc.SiteSlugParams{Slug: slug}, &result); err != nil {
		return nil, err
	}
	return result, nil
}

func cmdSiteList(args []string) (any, error) {
	reordered := reorderFlagsFirst(args, map[string]bool{
		"--group": true, "-group": true,
		"--tag": true, "-tag": true,
	})
	fs := flag.NewFlagSet("list", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	var groupFilter string
	var tagFilter string
	fs.StringVar(&groupFilter, "group", "", "Filter sites by group name (case-insensitive)")
	fs.StringVar(&tagFilter, "tag", "", "Filter sites by tag name (case-insensitive)")
	if err := parseSubcommandFlags(fs, reordered, "Usage: slpress list [--group <name>] [--tag <name>] [--json]"); err != nil {
		return nil, err
	}
	if fs.NArg() != 0 {
		return nil, ipc.NewError(ipc.CodeInvalidArgument, "Invalid arguments to `slpress list`.", "Usage: slpress list [--group <name>] [--tag <name>] [--json]", false)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	var allSites []ipc.SiteSummary
	if _, err := ipc.CallPipe(ctx, pipeClientOpts(), ipc.OpSiteList, nil, &allSites); err != nil {
		return nil, err
	}
	gf := strings.ToLower(strings.TrimSpace(groupFilter))
	tf := strings.ToLower(strings.TrimSpace(tagFilter))
	filtered := make([]ipc.SiteSummary, 0, len(allSites))
	for _, s := range allSites {
		if gf != "" && strings.ToLower(strings.TrimSpace(s.Group)) != gf {
			continue
		}
		if tf != "" {
			matched := false
			for _, t := range s.Tags {
				if strings.ToLower(strings.TrimSpace(t.Name)) == tf {
					matched = true
					break
				}
			}
			if !matched {
				continue
			}
		}
		filtered = append(filtered, s)
	}
	return map[string]any{
		"count": len(filtered),
		"sites": filtered,
	}, nil
}

func cmdStatus(args []string) (any, error) {
	res, err := config.ResolveHome()
	if err != nil {
		return nil, err
	}
	if len(args) == 0 {
		return queryDaemonStatusOrStopped(res)
	}
	if len(args) > 1 {
		return nil, ipc.NewError(ipc.CodeInvalidArgument, "Expected at most one site slug.", "Usage: slpress status [slug] [--json]", false)
	}
	slug := args[0]
	if err := config.ValidateSlug(slug); err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	var detail ipc.SiteDetail
	if _, err := ipc.CallPipe(ctx, pipeClientOpts(), ipc.OpSiteStatus, ipc.SiteSlugParams{Slug: slug}, &detail); err != nil {
		return nil, err
	}
	return detail, nil
}

func cDriveRedirectSummary(p config.Paths) map[string]any {
	return map[string]any{
		"caddy_storage":     p.CaddyDataDir,
		"caddy_admin_sock":  p.CaddyAdminSock,
		"wp_cli_env":        p.WPCLIEnv(),
		"php_ini_redirects": p.PHPIniRedirects(),
		"mariadb_tmpdir":    p.TmpMariaDB,
		"downloads_tmp":     p.TmpDownloads,
		"webview_user_data": p.WebViewDir,
	}
}

// extractGlobalJSONFlag extracts `--json` appearing BEFORE any `--` separator,
// so arguments passed after `--` (e.g. `slpress wp mysite -- ...`) are preserved verbatim.
func extractGlobalJSONFlag(args []string) (bool, []string) {
	jsonOut := false
	out := make([]string, 0, len(args))
	afterDashDash := false
	for _, a := range args {
		if !afterDashDash && a == "--" {
			afterDashDash = true
			out = append(out, a)
			continue
		}
		if !afterDashDash && a == "--json" {
			jsonOut = true
			continue
		}
		out = append(out, a)
	}
	return jsonOut, out
}

// reorderFlagsFirst moves flags before positional arguments so Go's stdlib flag.FlagSet
// accepts both `slpress create mysite --db sqlite` and `slpress create --db sqlite mysite`.
func reorderFlagsFirst(args []string, takesValue map[string]bool) []string {
	var flags, pos []string
	for i := 0; i < len(args); i++ {
		a := args[i]
		if a == "--" {
			pos = append(pos, args[i+1:]...)
			break
		}
		if strings.HasPrefix(a, "-") && a != "-" {
			flags = append(flags, a)
			if !strings.Contains(a, "=") && takesValue[a] && i+1 < len(args) {
				i++
				flags = append(flags, args[i])
			}
			continue
		}
		pos = append(pos, a)
	}
	return append(flags, pos...)
}

// subcommandHelpError signals clean `--help` / `-h` output for a subcommand (exits 0).
type subcommandHelpError struct {
	text string
}

func (e subcommandHelpError) Error() string { return e.text }

func parseSubcommandFlags(fs *flag.FlagSet, args []string, usageLine string) error {
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			var buf bytes.Buffer
			if usageLine != "" {
				fmt.Fprintln(&buf, usageLine)
				fmt.Fprintln(&buf, "")
			}
			fmt.Fprintln(&buf, "Options:")
			fs.SetOutput(&buf)
			fs.PrintDefaults()
			fs.SetOutput(io.Discard)
			return subcommandHelpError{text: buf.String()}
		}
		return ipc.NewError(ipc.CodeInvalidArgument, err.Error(), usageLine, false)
	}
	return nil
}

func printUsage(w io.Writer) {
	fmt.Fprintln(w, "SleekLocal Press CLI (sleek) — v" + Version)
	fmt.Fprintln(w, "")
	fmt.Fprintln(w, "Usage:")
	fmt.Fprintln(w, "  slpress mcp [--http 127.0.0.1:<port>]                Start native thin MCP server (stdio default; hardened Bearer HTTP optional)")
	fmt.Fprintln(w, "  slpress agent-guide [--json]                         Print concise AI coding agent usage guide")
	fmt.Fprintln(w, "  slpress job status|wait|list [...] [--json]          Inspect or wait on async background jobs")
	fmt.Fprintln(w, "  slpress request <slug> [--path /] [--method GET] [--as-admin] [--json]")
	fmt.Fprintln(w, "                                                     Test a running page and capture ONLY new debug.log/PHP errors")
	fmt.Fprintln(w, "  slpress db-query <slug> \"<SELECT ...>\" [--json]      Run SELECT-only read-only DB query with default secret redaction")
	fmt.Fprintln(w, "  slpress login <slug> [--user admin] [--json]         Generate 60s single-use local-only WP Admin login URL")
	fmt.Fprintln(w, "  slpress db-version <slug> <11.4|11.8|12.3|10.11|sqlite> [--async|--wait] [--json]")
	fmt.Fprintln(w, "                                                     Switch site DB version/engine via logical migration + auto-snapshot")
	fmt.Fprintln(w, "  slpress import-localwp <folder> [--slug <slug>] [--port] [--https=true] [--async|--wait] [--json]")
	fmt.Fprintln(w, "                                                     Non-destructively import a LocalWP site (default .test HTTPS; pass --port for zero-UAC localhost)")
	fmt.Fprintln(w, "  slpress export <slug> [--out file.zip|dir] [--async|--wait] [--json]")
	fmt.Fprintln(w, "                                                     Export portable site .zip (excludes sleek-*.php & NTFS junctions)")
	fmt.Fprintln(w, "  slpress import <file.zip> <new-slug> [--port] [--https=true] [--async|--wait] [--json]")
	fmt.Fprintln(w, "                                                     Import portable site .zip (default .test HTTPS; pass --port for zero-UAC localhost)")
	fmt.Fprintln(w, "  slpress blueprint list|save <slug> <name> [--sanitize]|delete <name> [--json]")
	fmt.Fprintln(w, "  slpress share <slug> start [--ttl 2h] [--no-auth] | stop | status [--json]")
	fmt.Fprintln(w, "                                                     Hardened on-demand cloudflared preview link (refused on protected sites)")
	fmt.Fprintln(w, "  slpress init --home <path> [--json]                  Anchor home.toml, install defaults & register Scheduled Task")
	fmt.Fprintln(w, "  slpress doctor [--caddy-smoke] [--bundle <file.zip>] [--json]")
	fmt.Fprintln(w, "                                                     Verify health & optionally export redacted diagnostic logs .zip")
	fmt.Fprintln(w, "  slpress runtimes list|update|remove <id>|prune [--json]")
	fmt.Fprintln(w, "  slpress self-update [--release-url <url>] [--apply-now] [--json]")
	fmt.Fprintln(w, "                                                     Dual-key minisign deferred self-update with running-site restore")
	fmt.Fprintln(w, "  slpress daemon start [--tray]|stop|status [--json]   Manage background slpressd daemon")
	fmt.Fprintln(w, "  slpress create <slug> [--db mariadb|sqlite] [--php 8.4] [--blueprint <name>] [--port] [--https=true] [--json]")
	fmt.Fprintln(w, "                                                     Create a WordPress site (default https://<slug>.test; pass --port for zero-UAC 18000-18999)")
	fmt.Fprintln(w, "  slpress delete <slug> [--json]                       Junction-safe delete site + MariaDB DB/users")
	fmt.Fprintln(w, "  slpress start|stop <slug> [--json]                   Start or stop a site")
	fmt.Fprintln(w, "  slpress list [--group <name>] [--tag <name>] [--json]")
	fmt.Fprintln(w, "                                                     List registered sites (filterable by group or tag)")
	fmt.Fprintln(w, "  slpress status [slug] [--json]                       Show daemon or site live health & measured RAM")
	fmt.Fprintln(w, "  slpress domain <slug> --https|--port [--tld test|local] [--json]")
	fmt.Fprintln(w, "                                                     Switch site between zero-admin port and .test HTTPS (3-pass URL replace)")
	fmt.Fprintln(w, "  slpress port <slug> <new-port|auto> [--json]         Move site to a new port (auto-snapshot + 3-pass URL replace)")
	fmt.Fprintln(w, "  slpress clone <src> <dst> [--port] [--https=true] [--json]")
	fmt.Fprintln(w, "                                                     Clone site (default .test HTTPS; pass --port for zero-UAC localhost)")
	fmt.Fprintln(w, "  slpress snapshot save <slug> <label> [--files] | list | restore | delete [--json]")
	fmt.Fprintln(w, "  slpress php <slug> <ver> [--json]                    Switch site PHP version (auto-snapshot + on-demand download + ~1s switch)")
	fmt.Fprintln(w, "  slpress core-version <slug> <ver> [--json]           Switch site WordPress core version (with auto-snapshot)")
	fmt.Fprintln(w, "  slpress core-update <slug>|--all [--json]            Update WordPress core (24h cached API + auto-snapshot)")
	fmt.Fprintln(w, "  slpress config <slug> [--wp-debug=...] [--memory-limit=256M] [--upload-max-filesize=128M] [--post-max-size=128M] [--max-execution-time=120] [--max-input-vars=3000] [--json]")
	fmt.Fprintln(w, "  slpress xdebug <slug> on|off|vscode [--json]         Toggle on-demand Xdebug or generate VS Code launch.json")
	fmt.Fprintln(w, "  slpress imagick <slug> on|off [--json]               Toggle on-demand ImageMagick (Imagick) PHP extension")
	fmt.Fprintln(w, "  slpress flush-cache <slug> [--json]                  Flush WP object cache, rewrite rules, and page-builder CSS caches")
	fmt.Fprintln(w, "  slpress meta <slug> [--group <name>] [--tags t1:mint,t2:blue] [--json]")
	fmt.Fprintln(w, "                                                     Set optional site group and colorful workspace tags")
	fmt.Fprintln(w, "  slpress adminer <slug> [--json]                      Open pinned localhost-only Adminer (site DB user, never root)")
	fmt.Fprintln(w, "  slpress logs <slug> [--source debug|php|caddy|all] [--tail 50] [--json]")
	fmt.Fprintln(w, "  slpress mail list|clear <slug> [--json]              Inspect or clear local site mail inbox")
	fmt.Fprintln(w, "  slpress wp [slug] -- <args...>                       Run WP-CLI (auto-detects mounted folder; LockFileEx serialized)")
	fmt.Fprintln(w, "  slpress mount <slug> <local-dir> [--type plugin|theme] [--as name] [--json]")
	fmt.Fprintln(w, "  slpress unmount <slug> <name> [--json]               Unlink NTFS junction only (external folder untouched)")
	fmt.Fprintln(w, "  slpress protect <slug> on|off [--json]               Enable or interactively unlock audited site protection")
	fmt.Fprintln(w, "  slpress gc [--json]                                  Enforce snapshot/log/mail/core-cache/tmp retention limits")
	fmt.Fprintln(w, "  slpress update|self-update [--apply-now] [--json]    Verify & stage/apply signed SleekLocal Press release updates")
	fmt.Fprintln(w, "  slpress uninstall-ca [--json]                        Remove SleekLocal Press local Root CA from Windows trust store")
	fmt.Fprintln(w, "  slpress uninstall [--keep-sites] [--yes] [--json]    Cleanly uninstall SleekLocal Press (--yes blocks if protected sites exist without --keep-sites)")
	fmt.Fprintln(w, "  slpress version [--json]                             Show CLI version info")
}

func renderHuman(w io.Writer, cmd string, rest []string, data any) {
	switch v := data.(type) {
	case ipc.SiteCreateResult:
		fmt.Fprintf(w, "Created site %s [%s] (%dms)\n", v.Slug, v.Status, v.DurationMs)
		fmt.Fprintf(w, "  URL:         %s (port %d)\n", v.URL, v.Port)
		fmt.Fprintf(w, "  Stack:       WP %s | PHP %s | DB %s/%s\n", v.WPVersion, v.PHPVersion, v.DBMode, v.DBVersion)
		if v.DBName != "" {
			fmt.Fprintf(w, "  Database:    %s (rw=%s, ro=%s)\n", v.DBName, v.DBUser, v.DBROUser)
		}
		fmt.Fprintf(w, "  WP Admin:    %s/wp-admin/ (user=%s, pass=%s)\n", v.URL, v.AdminUser, v.AdminPassword)
		fmt.Fprintf(w, "  RAM:         site=%.2f MB | total=%.2f MB | core_cached=%v\n", v.SiteRAMMB, v.TotalRAMMB, v.WPCoreCached)
		if v.Notice != "" {
			fmt.Fprintf(w, "  Note:        %s\n", v.Notice)
		}
		return
	case ipc.SiteDeleteResult:
		fmt.Fprintf(w, "Deleted site %s (%dms, db_dropped=%v, unlinked_junctions=%d, total_ram=%.2f MB)\n",
			v.Slug, v.DurationMs, v.DBDropped, v.UnlinkedJunctions, v.TotalRAMMB)
		return
	case ipc.SiteMountResult:
		fmt.Fprintf(w, "%s %s %q on site %s (%s -> %s)\n",
			strings.ToUpper(v.Action[:1])+v.Action[1:], v.Mount.Type, v.Mount.Name, v.Slug, v.Mount.TargetPath, v.Mount.SourceDir)
		return
	case daemon.StartResult:
		if v.AlreadyRunning {
			fmt.Fprintf(w, "slpressd is already running (PID %d, pipe %s)\n", v.PID, v.PipeName)
		} else {
			fmt.Fprintf(w, "slpressd started via %s (PID %d, %dms, pipe %s)\n", v.LaunchMode, v.PID, v.StartMs, v.PipeName)
		}
		if v.SandboxWarning != "" {
			fmt.Fprintf(w, "Warning: %s\n", v.SandboxWarning)
		}
		return
	case ipc.DaemonStatusInfo:
		if !v.Running {
			fmt.Fprintf(w, "slpressd: stopped (home=%s, scheduled_task=%v)\n", v.Home, v.TaskRegistered)
			return
		}
		fmt.Fprintf(w, "slpressd %s: running (PID %d, uptime %ds, daemon %.2f MB, total %.2f MB)\n",
			v.Version, v.PID, v.UptimeSeconds, v.DaemonRSSMB, v.TotalRSSMB)
		fmt.Fprintf(w, "  Home:           %s (%s)\n", v.Home, v.HomeSource)
		fmt.Fprintf(w, "  Pipe:           %s\n", v.PipeName)
		fmt.Fprintf(w, "  Scheduled Task: %v\n", v.TaskRegistered)
		fmt.Fprintf(w, "  Sites:          %d running / %d total\n", v.RunningSites, v.TotalSites)
		fmt.Fprintf(w, "  Caddy:          running=%v pid=%d rss=%.2f MB endpoint=%s\n", v.Caddy.Running, v.Caddy.PID, v.Caddy.RSSMB, v.Caddy.Endpoint)
		fmt.Fprintf(w, "  MariaDB:        running=%v pid=%d rss=%.2f MB port=%d\n", v.MariaDB.Running, v.MariaDB.PID, v.MariaDB.RSSMB, v.MariaDB.Port)
		fmt.Fprintf(w, "  SMTP Catcher:   running=%v endpoint=%s\n", v.SMTP.Running, v.SMTP.Endpoint)
		return
	case ipc.SiteActionResult:
		fmt.Fprintf(w, "Site %s: %s (%s, %dms, site=%.2f MB, total=%.2f MB)\n",
			v.Slug, v.Status, v.URL, v.DurationMs, v.SiteRAMMB, v.TotalRAMMB)
		if v.ColdMariaDB {
			fmt.Fprintf(w, "  Cold MariaDB start: %dms | PHP pool: %dms | Caddy: %dms\n", v.MariaDBStartMs, v.PHPStartMs, v.CaddyReloadMs)
		} else if v.PHPStartMs > 0 || v.CaddyReloadMs > 0 {
			fmt.Fprintf(w, "  PHP pool: %dms | Caddy reload: %dms\n", v.PHPStartMs, v.CaddyReloadMs)
		}
		if v.Message != "" {
			fmt.Fprintf(w, "  Note: %s\n", v.Message)
		}
		return
	case ipc.SiteDetail:
		fmt.Fprintf(w, "Site %s [%s]\n", v.Slug, v.Status)
		fmt.Fprintf(w, "  URL:       %s (port %d)\n", v.URL, v.Port)
		if v.WPVersion != "" {
			fmt.Fprintf(w, "  Stack:     WP %s | PHP %s | DB %s %s | protected=%v\n", v.WPVersion, v.PHPVersion, v.DBMode, v.DBVersion, v.Protected)
		} else {
			fmt.Fprintf(w, "  Stack:     PHP %s | DB %s %s | protected=%v\n", v.PHPVersion, v.DBMode, v.DBVersion, v.Protected)
		}
		fmt.Fprintf(w, "  Workers:   %d/%d (RAM %.2f MB, respawns %d)\n", v.WorkersRunning, v.WorkersTarget, v.RAMMB, v.Respawns)
		if v.Status == "running" {
			fmt.Fprintf(w, "  HTTP:      reachable=%v status=%d latency=%dms\n", v.HTTPReachable, v.HTTPStatusCode, v.HTTPLatencyMs)
		}
		fmt.Fprintf(w, "  Public:    %s\n", v.PublicDir)
		if len(v.Mounts) > 0 {
			fmt.Fprintf(w, "  Mounts:\n")
			for _, mnt := range v.Mounts {
				fmt.Fprintf(w, "    - [%s] %s -> %s\n", mnt.Type, mnt.Name, mnt.SourceDir)
			}
		}
		return
	}

	if renderHuman2B(w, cmd, data) {
		return
	}
	if renderHuman2A(w, cmd, data) {
		return
	}
	if renderHuman1C(w, data) {
		return
	}

	m, ok := data.(map[string]any)
	if !ok {
		fmt.Fprintln(w, data)
		return
	}
	switch cmd {
	case "version", "--version", "-v":
		fmt.Fprintf(w, "sleek %s (%s %s/%s)\n", m["version"], m["go"], m["os"], m["arch"])
	case "daemon":
		if len(rest) > 0 && rest[0] == "stop" {
			if m["already_stopped"] == true {
				fmt.Fprintln(w, "slpressd is already stopped.")
			} else {
				fmt.Fprintf(w, "slpressd stopped cleanly (PID %v).\n", m["pid"])
			}
		}
	case "list":
		sites, _ := m["sites"].([]ipc.SiteSummary)
		if len(sites) == 0 {
			fmt.Fprintln(w, "No sites registered yet.")
			return
		}
		for _, s := range sites {
			extra := ""
			if s.Group != "" {
				extra += " [" + s.Group + "]"
			}
			if len(s.Tags) > 0 {
				var tn []string
				for _, t := range s.Tags {
					tn = append(tn, "#"+t.Name)
				}
				extra += " " + strings.Join(tn, " ")
			}
			fmt.Fprintf(w, "  %-20s %-8s %-26s PHP %-4s %-12s %.2f MB (%d/%d workers)%s\n",
				s.Slug, s.Status, s.URL, s.PHPVersion, s.DBMode+"/"+s.DBVersion, s.RAMMB, s.WorkersRunning, s.WorkersTarget, extra)
		}
	case "init":
		fmt.Fprintf(w, "\nSleekLocal Press initialized successfully.\n")
		fmt.Fprintf(w, "  Home:           %s\n", m["home"])
		fmt.Fprintf(w, "  Pointer:        %s\n", m["pointer_file"])
		fmt.Fprintf(w, "  Scheduled Task: %v\n", m["task_registered"])
		fmt.Fprintf(w, "  Runtimes:       %.2f MB total on disk\n", float64(m["total_runtimes_bytes"].(int64))/(1024*1024))
		if results, ok := m["runtimes"].([]runtimes.InstallResult); ok {
			for _, r := range results {
				fmt.Fprintf(w, "    - %-14s %-8s [%-9s] %.2f MB (saved %.1f%%)\n",
					r.ID, r.Version, r.Status, float64(r.Stats.ExtractedBytes)/(1024*1024), r.Stats.SavedPercent)
			}
		}
		if warnings, ok := m["warnings"].([]string); ok {
			for _, warn := range warnings {
				fmt.Fprintf(w, "  Warning:        %s\n", warn)
			}
		}
	case "doctor":
		res := m["home"].(config.HomeResolution)
		fmt.Fprintf(w, "SleekLocal Press Doctor\n")
		fmt.Fprintf(w, "  Home:            %s (source: %s)\n", res.Home, res.Source)
		fmt.Fprintf(w, "  Pointer file:    %s\n", res.PointerFile)
		fmt.Fprintf(w, "  Manifest sig:    verified (key #%d)\n", m["manifest_key_index"].(int)+1)
		fmt.Fprintf(w, "  Defaults ready:  %v\n", m["defaults_ready"])
		fmt.Fprintf(w, "  Runtimes disk:   %.2f MB\n", float64(m["runtimes_disk_bytes"].(int64))/(1024*1024))
		fmt.Fprintf(w, "  Volume free:     %.2f GB\n", float64(m["volume_free_bytes"].(uint64))/(1024*1024*1024))
		if ds, ok := m["daemon"].(ipc.DaemonStatusInfo); ok {
			fmt.Fprintf(w, "  Daemon:          running=%v pid=%d rss=%.2f MB\n", ds.Running, ds.PID, ds.DaemonRSSMB)
		}
		if ti, ok := m["scheduled_task"].(daemon.TaskInfo); ok {
			fmt.Fprintf(w, "  Scheduled Task:  registered=%v limit=%s instances=%s restart=%s x%d\n",
				ti.Registered, ti.ExecutionTimeLimit, ti.MultipleInstancesPolicy, ti.RestartInterval, ti.RestartCount)
		}
		if smoke, ok := m["caddy_smoke_test"].(caddy.SmokeTestResult); ok {
			fmt.Fprintf(w, "  Caddy smoke:     OK=%v transport=%s endpoint=%s start=%dms reload=%dms stop=%dms appdata_created=%v\n",
				smoke.OK, smoke.Transport, smoke.AdminEndpoint, smoke.StartMs, smoke.ReloadMs, smoke.StopMs, smoke.AppDataCaddyDir)
		}
		if bundle, ok := m["diagnostics_bundle"].(sites.DiagnosticsBundleResult); ok {
			fmt.Fprintf(w, "  Diagnostics zip: %s (%d files, %d redacted, %.1f KB)\n",
				bundle.ZipPath, bundle.FilesIncluded, bundle.RedactedFiles, float64(bundle.SizeBytes)/1024.0)
		}
		if warnings, ok := m["warnings"].([]string); ok {
			for _, warn := range warnings {
				fmt.Fprintf(w, "  Warning:         %s\n", warn)
			}
		}
	case "runtimes":
		fmt.Fprintf(w, "SleekLocal Press Runtimes (manifest %s)\n", m["manifest_updated"])
		if list, ok := m["runtimes"].([]runtimes.RuntimeStatus); ok {
			for _, st := range list {
				tag := "on-demand"
				if st.Default {
					tag = "default"
				}
				inst := "not installed"
				if st.Installed {
					inst = fmt.Sprintf("installed (%.2f MB)", float64(st.DiskBytes)/(1024*1024))
				}
				fmt.Fprintf(w, "  %-14s %-8s [%-9s | %-7s] %s\n", st.ID, st.Version, tag, st.Status, inst)
			}
		}
	case "ui", "dashboard":
		fmt.Fprintf(w, "Launched SleekLocal Press Desktop (%s, PID %v)\n", m["exe"], m["pid"])
	}
}

func cmdOpenUI() (any, error) {
	self, err := os.Executable()
	if err != nil {
		return nil, ipc.NewError(ipc.CodeInternalError, fmt.Sprintf("Failed to resolve slpress.exe path: %v", err), "Launch slpress-desktop.exe directly.", false)
	}
	desktopExe := filepath.Join(filepath.Dir(self), "slpress-desktop.exe")
	if fi, statErr := os.Stat(desktopExe); statErr != nil || fi.IsDir() {
		return nil, ipc.NewError(
			ipc.CodeRuntimeMissing,
			fmt.Sprintf("Could not locate slpress-desktop.exe alongside slpress.exe (%s).", desktopExe),
			"Build or install slpress-desktop.exe into the same directory as slpress.exe.",
			false,
		)
	}
	cmd := exec.Command(desktopExe)
	cmd.SysProcAttr = &syscall.SysProcAttr{
		CreationFlags: 0x00000008 | 0x00000200, // DETACHED_PROCESS | CREATE_NEW_PROCESS_GROUP
		HideWindow:    false,
	}
	if err := cmd.Start(); err != nil {
		return nil, ipc.NewError(ipc.CodeInternalError, fmt.Sprintf("Failed to launch slpress-desktop.exe: %v", err), "Run slpress-desktop.exe directly.", false)
	}
	pid := cmd.Process.Pid
	_ = cmd.Process.Release()
	return map[string]any{
		"launched": true,
		"exe":      desktopExe,
		"pid":      pid,
	}, nil
}
