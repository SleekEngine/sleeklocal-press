package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/SleekEngine/sleeklocal-press/internal/config"
	"github.com/SleekEngine/sleeklocal-press/internal/daemon"
	"github.com/SleekEngine/sleeklocal-press/internal/ipc"
	"github.com/SleekEngine/sleeklocal-press/internal/runtimes"
	"github.com/SleekEngine/sleeklocal-press/internal/updater"
)

func cmdImportLocalWP(args []string) (any, error) {
	asyncMode, cleaned := extractAsyncWaitFlags(args)
	reordered := reorderFlagsFirst(cleaned, map[string]bool{
		"--slug": true, "-slug": true,
		"--php": true, "-php": true,
		"--tld": true, "-tld": true,
	})
	fs := flag.NewFlagSet("import-localwp", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	var (
		slug      string
		phpVer    string
		httpsFlag bool
		portFlag  bool
		tld       string
		noStart   bool
	)
	fs.StringVar(&slug, "slug", "", "Target site slug (derived from folder name if omitted)")
	fs.StringVar(&phpVer, "php", "", "PHP branch (default 8.4)")
	fs.BoolVar(&httpsFlag, "https", true, "Enable .test HTTPS after import (default true)")
	fs.BoolVar(&portFlag, "port", false, "Use localhost port mode instead of .test HTTPS")
	fs.StringVar(&tld, "tld", "test", "HTTPS TLD (test or local)")
	fs.BoolVar(&noStart, "no-start", false, "Do not start site after import")
	if err := parseSubcommandFlags(fs, reordered, "Usage: slpress import-localwp <folder> [--slug <slug>] [--php 8.4] [--port] [--https=true] [--async|--wait]"); err != nil {
		return nil, err
	}
	pos := fs.Args()
	if len(pos) != 1 {
		return nil, ipc.NewError(ipc.CodeInvalidArgument, "Expected LocalWP folder path.", "Usage: slpress import-localwp <folder> [--slug <slug>] [--port] [--async|--wait]", false)
	}
	absFolder, err := filepath.Abs(pos[0])
	if err != nil {
		return nil, ipc.NewError(ipc.CodeInvalidArgument, err.Error(), "Provide a valid LocalWP folder path.", false)
	}
	if _, err := ensureDaemonStarted(); err != nil {
		return nil, err
	}

	useHTTPS := httpsFlag && !portFlag
	params := ipc.SiteImportLocalWPParams{
		Folder:     absFolder,
		Slug:       slug,
		PHPVersion: phpVer,
		HTTPS:      useHTTPS,
		PortOnly:   !useHTTPS,
		TLD:        tld,
		NoStart:    noStart,
		Async:      asyncMode,
	}
	if asyncMode {
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		var job ipc.JobInfo
		if _, err := ipc.CallPipe(ctx, pipeClientOpts(), ipc.OpSiteImportLocalWP, params, &job); err != nil {
			return nil, err
		}
		return job, nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Minute)
	defer cancel()
	var out ipc.SiteImportLocalWPResult
	if _, err := ipc.CallPipe(ctx, pipeClientOpts(), ipc.OpSiteImportLocalWP, params, &out); err != nil {
		return nil, err
	}
	return out, nil
}

func cmdSiteExport(args []string) (any, error) {
	asyncMode, cleaned := extractAsyncWaitFlags(args)
	reordered := reorderFlagsFirst(cleaned, map[string]bool{
		"--out": true, "-out": true,
	})
	fs := flag.NewFlagSet("export", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	var outPath string
	fs.StringVar(&outPath, "out", "", "Destination .zip path")
	if err := parseSubcommandFlags(fs, reordered, "Usage: slpress export <slug> [--out file.zip|dir] [--async|--wait]"); err != nil {
		return nil, err
	}
	pos := fs.Args()
	if len(pos) != 1 {
		return nil, ipc.NewError(ipc.CodeInvalidArgument, "Expected site slug.", "Usage: slpress export <slug> [--out file.zip] [--async|--wait]", false)
	}
	if err := config.ValidateSlug(pos[0]); err != nil {
		return nil, err
	}
	if outPath != "" {
		validOut, vErr := config.ValidateExportOutputPath(outPath, pos[0])
		if vErr != nil {
			return nil, vErr
		}
		outPath = validOut
	}
	if _, err := ensureDaemonStarted(); err != nil {
		return nil, err
	}
	params := ipc.SiteExportParams{
		Slug:    pos[0],
		OutPath: outPath,
		Async:   asyncMode,
	}
	if asyncMode {
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		var job ipc.JobInfo
		if _, err := ipc.CallPipe(ctx, pipeClientOpts(), ipc.OpSiteExport, params, &job); err != nil {
			return nil, err
		}
		return job, nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
	defer cancel()
	var out ipc.SiteExportResult
	if _, err := ipc.CallPipe(ctx, pipeClientOpts(), ipc.OpSiteExport, params, &out); err != nil {
		return nil, err
	}
	return out, nil
}

func cmdSiteImport(args []string) (any, error) {
	asyncMode, cleaned := extractAsyncWaitFlags(args)
	reordered := reorderFlagsFirst(cleaned, map[string]bool{
		"--php": true, "-php": true,
		"--db": true, "-db": true,
		"--tld": true, "-tld": true,
	})
	fs := flag.NewFlagSet("import", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	var (
		phpVer    string
		dbMode    string
		httpsFlag bool
		portFlag  bool
		tld       string
		noStart   bool
	)
	fs.StringVar(&phpVer, "php", "", "Override PHP branch")
	fs.StringVar(&dbMode, "db", "", "Override DB mode (mariadb or sqlite)")
	fs.BoolVar(&httpsFlag, "https", true, "Enable .test HTTPS (default true)")
	fs.BoolVar(&portFlag, "port", false, "Use localhost port mode instead of .test HTTPS")
	fs.StringVar(&tld, "tld", "test", "HTTPS TLD (test or local)")
	fs.BoolVar(&noStart, "no-start", false, "Do not start site after import")
	if err := parseSubcommandFlags(fs, reordered, "Usage: slpress import <file.zip> <new-slug> [--port] [--https=true] [--async|--wait]"); err != nil {
		return nil, err
	}
	pos := fs.Args()
	if len(pos) != 2 {
		return nil, ipc.NewError(ipc.CodeInvalidArgument, "Expected archive path and target slug.", "Usage: slpress import <file.zip> <new-slug> [--port] [--async|--wait]", false)
	}
	absZip, err := filepath.Abs(pos[0])
	if err != nil {
		return nil, ipc.NewError(ipc.CodeInvalidArgument, err.Error(), "Provide a valid .zip path.", false)
	}
	if err := config.ValidateSlug(pos[1]); err != nil {
		return nil, err
	}
	if _, err := ensureDaemonStarted(); err != nil {
		return nil, err
	}

	useHTTPS := httpsFlag && !portFlag
	params := ipc.SiteImportParams{
		ZipPath:    absZip,
		Slug:       pos[1],
		PHPVersion: phpVer,
		DBMode:     dbMode,
		HTTPS:      useHTTPS,
		PortOnly:   !useHTTPS,
		TLD:        tld,
		NoStart:    noStart,
		Async:      asyncMode,
	}
	if asyncMode {
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		var job ipc.JobInfo
		if _, err := ipc.CallPipe(ctx, pipeClientOpts(), ipc.OpSiteImport, params, &job); err != nil {
			return nil, err
		}
		return job, nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
	defer cancel()
	var out ipc.SiteImportResult
	if _, err := ipc.CallPipe(ctx, pipeClientOpts(), ipc.OpSiteImport, params, &out); err != nil {
		return nil, err
	}
	return out, nil
}

func cmdBlueprint(args []string) (any, error) {
	if len(args) == 0 {
		return nil, ipc.NewError(ipc.CodeInvalidArgument, "Missing blueprint subcommand.", "Usage: slpress blueprint <list|save <slug> <name> [--sanitize]|delete <name>>", false)
	}
	if _, err := ensureDaemonStarted(); err != nil {
		return nil, err
	}

	switch args[0] {
	case "list":
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		var out ipc.BlueprintListResult
		if _, err := ipc.CallPipe(ctx, pipeClientOpts(), ipc.OpBlueprintList, nil, &out); err != nil {
			return nil, err
		}
		return out, nil

	case "save":
		asyncMode, cleaned := extractAsyncWaitFlags(args[1:])
		reordered := reorderFlagsFirst(cleaned, map[string]bool{})
		fs := flag.NewFlagSet("blueprint save", flag.ContinueOnError)
		fs.SetOutput(io.Discard)
		var sanitize bool
		fs.BoolVar(&sanitize, "sanitize", false, "Strip non-admin users, customer emails, WooCommerce orders/sessions, and reset admin password")
		if err := fs.Parse(reordered); err != nil {
			return nil, ipc.NewError(ipc.CodeInvalidArgument, err.Error(), "Usage: slpress blueprint save <slug> <name> [--sanitize] [--async|--wait]", false)
		}
		pos := fs.Args()
		if len(pos) != 2 {
			return nil, ipc.NewError(ipc.CodeInvalidArgument, "Expected site slug and blueprint name.", "Usage: slpress blueprint save <slug> <name> [--sanitize] [--async|--wait]", false)
		}
		if err := config.ValidateSlug(pos[0]); err != nil {
			return nil, err
		}
		params := ipc.BlueprintSaveParams{
			Slug:     pos[0],
			Name:     pos[1],
			Sanitize: sanitize,
			Async:    asyncMode,
		}
		if asyncMode {
			ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
			defer cancel()
			var job ipc.JobInfo
			if _, err := ipc.CallPipe(ctx, pipeClientOpts(), ipc.OpBlueprintSave, params, &job); err != nil {
				return nil, err
			}
			return job, nil
		}
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
		defer cancel()
		var out ipc.BlueprintSaveResult
		if _, err := ipc.CallPipe(ctx, pipeClientOpts(), ipc.OpBlueprintSave, params, &out); err != nil {
			return nil, err
		}
		return out, nil

	case "delete":
		if len(args) != 2 {
			return nil, ipc.NewError(ipc.CodeInvalidArgument, "Expected blueprint name.", "Usage: slpress blueprint delete <name>", false)
		}
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		var out ipc.BlueprintDeleteResult
		if _, err := ipc.CallPipe(ctx, pipeClientOpts(), ipc.OpBlueprintDelete, ipc.BlueprintDeleteParams{Name: args[1]}, &out); err != nil {
			return nil, err
		}
		return out, nil

	default:
		return nil, ipc.NewError(ipc.CodeInvalidArgument, fmt.Sprintf("Unknown blueprint subcommand %q.", args[0]), "Usage: slpress blueprint <list|save|delete>", false)
	}
}

func cmdSiteShare(args []string, promptOut io.Writer) (any, error) {
	reordered := reorderFlagsFirst(args, map[string]bool{
		"--ttl": true, "-ttl": true,
	})
	fs := flag.NewFlagSet("share", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	var (
		ttl    string
		noAuth bool
	)
	fs.StringVar(&ttl, "ttl", "2h", "Preview tunnel auto-expiry TTL (default 2h, max 24h)")
	fs.BoolVar(&noAuth, "no-auth", false, "Disable default HTTP Basic Auth (webhook testing only)")
	if err := fs.Parse(reordered); err != nil {
		return nil, ipc.NewError(ipc.CodeInvalidArgument, err.Error(), "Usage: slpress share <slug> start [--ttl 2h] [--no-auth] | stop | status", false)
	}
	pos := fs.Args()
	if len(pos) < 2 {
		return nil, ipc.NewError(ipc.CodeInvalidArgument, "Expected site slug and action (start|stop|status).", "Usage: slpress share <slug> start [--ttl 2h] [--no-auth] | stop", false)
	}
	slug := pos[0]
	action := strings.ToLower(strings.TrimSpace(pos[1]))
	if err := config.ValidateSlug(slug); err != nil {
		return nil, err
	}
	if _, err := ensureDaemonStarted(); err != nil {
		return nil, err
	}

	params := ipc.SiteShareParams{
		Slug:   slug,
		Action: action,
		TTL:    ttl,
		NoAuth: noAuth,
	}
	// Require explicit human confirmation before starting an unauthenticated (--no-auth) public preview tunnel.
	if action == "start" && noAuth {
		if !ipc.IsInteractiveConsole() {
			return nil, ipc.NewError(
				ipc.CodeHumanConfirmRequired,
				"Starting a public preview tunnel with --no-auth (no password) requires an interactive Windows terminal (TTY).",
				fmt.Sprintf("Run `slpress share %s start --no-auth` interactively, or omit --no-auth to keep default HTTP Basic Auth.", slug),
				false,
			)
		}
		fmt.Fprintf(promptOut, "\nWARNING: --no-auth disables HTTP Basic Auth and exposes %q publicly to anyone with the URL.\n", slug)
		expected := "NO-AUTH " + slug
		line, readErr := ipc.ReadInteractiveLine(promptOut, fmt.Sprintf("Type %q to confirm starting an unauthenticated preview tunnel: ", expected))
		if readErr != nil || line != expected {
			return nil, ipc.NewError(ipc.CodeHumanConfirmRequired, "Unauthenticated preview share cancelled.", "Omit --no-auth to share with default HTTP Basic Auth.", false)
		}
		params.ConfirmNoAuth = true
	}

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	var out ipc.SiteShareResult
	_, err := ipc.CallPipe(ctx, pipeClientOpts(), ipc.OpSiteShare, params, &out)
	if err != nil {
		var apiErr *ipc.APIError
		if errors.As(err, &apiErr) && apiErr.Code == ipc.CodeHumanConfirmRequired && action == "start" {
			if !ipc.IsInteractiveConsole() {
				return nil, apiErr
			}
			fmt.Fprintf(promptOut, "\nWARNING: %s\n", apiErr.Message)
			expected := "SHARE " + slug
			line, readErr := ipc.ReadInteractiveLine(promptOut, fmt.Sprintf("Type %q to confirm sharing this site publicly: ", expected))
			if readErr != nil || line != expected {
				return nil, ipc.NewError(ipc.CodeHumanConfirmRequired, "Preview share cancelled.", "Sanitize the site into a blueprint before sharing if it contains customer data.", false)
			}
			params.ConfirmCustomerData = true
			if _, retryErr := ipc.CallPipe(ctx, pipeClientOpts(), ipc.OpSiteShare, params, &out); retryErr != nil {
				return nil, retryErr
			}
			return out, nil
		}
		return nil, err
	}
	return out, nil
}

func cmdRuntimesUpdate(args []string) (any, error) {
	fs := flag.NewFlagSet("runtimes update", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	var manifestURL string
	fs.StringVar(&manifestURL, "manifest-url", "", "Override signed runtimes.json URL (for mirrors or testing)")
	if err := fs.Parse(args); err != nil {
		return nil, ipc.NewError(ipc.CodeInvalidArgument, err.Error(), "Usage: slpress runtimes update [--manifest-url <url>] [--json]", false)
	}
	res, err := config.ResolveHome()
	if err != nil {
		return nil, err
	}
	paths := config.NewPaths(res.Home)
	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()
	return updater.UpdateRuntimesManifest(ctx, paths, manifestURL, runtimes.TrustedPublicKeys, nil)
}

func cmdSelfUpdate(args []string) (any, error) {
	fs := flag.NewFlagSet("self-update", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	var (
		releaseURL string
		applyNow   bool
	)
	fs.StringVar(&releaseURL, "release-url", "", "Override release base URL containing checksums.txt + .minisig + binaries")
	fs.BoolVar(&applyNow, "apply-now", false, "Apply staged update now (stops slpressd, swaps binaries, restarts slpressd, and restores running sites)")
	if err := fs.Parse(args); err != nil {
		return nil, ipc.NewError(ipc.CodeInvalidArgument, err.Error(), "Usage: slpress self-update [--release-url <url>] [--apply-now] [--json]", false)
	}

	res, err := config.ResolveHome()
	if err != nil {
		return nil, err
	}
	paths := config.NewPaths(res.Home)
	exePath, err := os.Executable()
	if err != nil {
		return nil, err
	}
	binDir := filepath.Dir(exePath)

	// Step 1: If not applying yet, stage verified *.new.exe and pause for explicit --apply-now confirmation.
	if !applyNow {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
		defer cancel()
		meta, err := updater.StageSelfUpdate(ctx, paths, binDir, releaseURL, runtimes.TrustedPublicKeys, nil)
		if err != nil {
			return nil, err
		}
		return map[string]any{
			"staged":                true,
			"applied":               false,
			"awaiting_confirmation": true,
			"release_url":           meta.ReleaseURL,
			"verified_key_index":    meta.VerifiedKeyIndex,
			"verified_key_label":    meta.VerifiedKeyLabel,
			"trusted_comment":       meta.TrustedComment,
			"bin_dir":               meta.BinDir,
			"binaries":              meta.Binaries,
			"next_step":             "Run `slpress self-update --apply-now` to stop slpressd, swap binaries, and restore running sites.",
		}, nil
	}

	// Step 2: --apply-now. Stage first only if no staged update exists yet.
	if _, loadErr := updater.LoadStagedUpdate(paths); loadErr != nil {
		if strings.TrimSpace(releaseURL) == "" && strings.TrimSpace(os.Getenv("SLEEK_RELEASE_URL")) == "" {
			return nil, ipc.NewError(
				ipc.CodeInvalidArgument,
				"No staged update found.",
				"Run `slpress self-update` first to download and verify binaries, then run `slpress self-update --apply-now`.",
				false,
			)
		}
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
		_, sErr := updater.StageSelfUpdate(ctx, paths, binDir, releaseURL, runtimes.TrustedPublicKeys, nil)
		cancel()
		if sErr != nil {
			return nil, sErr
		}
	}

	// Record whether slpressd is running and which sites are currently running so we restore them after swap!
	var (
		daemonWasRunning bool
		daemonPID        uint32
		runningSlugs     []string
	)
	if st, stErr := queryDaemonStatusOrStopped(res); stErr == nil && st.Running {
		daemonWasRunning = true
		daemonPID = st.PID

		listCtx, listCancel := context.WithTimeout(context.Background(), 5*time.Second)
		var siteList []ipc.SiteSummary
		if _, err := ipc.CallPipe(listCtx, pipeClientOpts(), ipc.OpSiteList, nil, &siteList); err == nil {
			for _, s := range siteList {
				if s.Status == "running" {
					runningSlugs = append(runningSlugs, s.Slug)
				}
			}
		}
		listCancel()

		// Stop slpressd cleanly and block on OS process exit before swapping slpressd.exe!
		stopCtx, stopCancel := context.WithTimeout(context.Background(), 20*time.Second)
		opts := pipeClientOpts()
		opts.DialTimeout = 2 * time.Second
		var stopResp map[string]any
		ident, stopErr := ipc.CallPipe(stopCtx, opts, ipc.OpDaemonStop, ipc.DaemonStopParams{Reason: "slpress self-update --apply-now"}, &stopResp)
		stopCancel()
		if stopErr == nil && ident.PID != 0 {
			daemonPID = ident.PID
		}
		if daemonPID != 0 {
			if !daemon.WaitForProcessExit(daemonPID, 25*time.Second) {
				return nil, ipc.NewError(
					ipc.CodeTimeout,
					fmt.Sprintf("Timed out waiting for slpressd (PID %d) to exit before binary swap.", daemonPID),
					"Stop slpressd manually with `slpress daemon stop` and retry `slpress self-update --apply-now`.",
					true,
				)
			}
		}
	}

	// Perform atomic Windows rename-swap: .exe -> .exe.old -> .new.exe.
	swapRes, err := updater.ApplyStagedSwap(paths)
	if err != nil {
		return nil, err
	}

	// Restart slpressd (if it was running or had running sites) and restore previously running sites!
	daemonRestarted := false
	var newDaemonPID uint32
	var restoredSites []string
	var restoreErrors []string

	if daemonWasRunning || len(runningSlugs) > 0 {
		startCtx, startCancel := context.WithTimeout(context.Background(), 20*time.Second)
		startRes, startErr := daemon.StartDaemon(startCtx, paths, filepath.Join(binDir, "slpressd.exe"))
		startCancel()
		if startErr != nil {
			return nil, startErr
		}
		daemonRestarted = true
		newDaemonPID = startRes.PID

		for _, slug := range runningSlugs {
			rCtx, rCancel := context.WithTimeout(context.Background(), 90*time.Second)
			var sr ipc.SiteActionResult
			_, rErr := ipc.CallPipe(rCtx, pipeClientOpts(), ipc.OpSiteStart, ipc.SiteSlugParams{Slug: slug}, &sr)
			rCancel()
			if rErr != nil {
				restoreErrors = append(restoreErrors, fmt.Sprintf("%s: %s", slug, ipc.AsAPIError(rErr).Message))
			} else {
				restoredSites = append(restoredSites, slug)
			}
		}
	}

	return map[string]any{
		"applied":               true,
		"bin_dir":               swapRes.BinDir,
		"swapped":               swapRes.Swapped,
		"old_artifacts":         swapRes.OldArtifacts,
		"verified_key_index":    swapRes.VerifiedKey,
		"verified_key_label":    swapRes.KeyLabel,
		"daemon_was_running":    daemonWasRunning,
		"daemon_restarted":      daemonRestarted,
		"new_daemon_pid":        newDaemonPID,
		"previously_running":    runningSlugs,
		"restored_sites":        restoredSites,
		"restore_errors":        restoreErrors,
	}, nil
}

func renderHuman2B(w io.Writer, cmd string, data any) bool {
	switch v := data.(type) {
	case ipc.SiteImportLocalWPResult:
		fmt.Fprintf(w, "Imported LocalWP site %q -> %s (%s, %dms)\n", v.Slug, v.URL, v.Status, v.DurationMs)
		fmt.Fprintf(w, "  SQL Source:  %s (%s)\n", v.SQLSource, strings.Join(v.SQLFiles, ", "))
		fmt.Fprintf(w, "  URL Replace: %s -> %s (%d passes, divi_cache_cleared=%v)\n", v.OldURL, v.URL, v.URLReplacePass, v.DiviCacheClear)
		for _, warn := range v.Warnings {
			fmt.Fprintf(w, "  Warning:     %s\n", warn)
		}
		return true

	case ipc.SiteExportResult:
		fmt.Fprintf(w, "Exported site %q -> %s (%.2f MB, %d files, %dms)\n",
			v.SourceSlug, v.ZipPath, float64(v.SizeBytes)/(1024*1024), v.FilesCount, v.DurationMs)
		fmt.Fprintf(w, "  Excluded: %d sleek MU-plugin(s), %d mounted NTFS junction(s)\n", v.SkippedSleekMUPlugins, v.SkippedJunctions)
		return true

	case ipc.SiteImportResult:
		fmt.Fprintf(w, "Imported %s -> site %q at %s (%s, %dms)\n", v.SourceKind, v.Slug, v.URL, v.Status, v.DurationMs)
		fmt.Fprintf(w, "  URL Replace: %s -> %s (%d passes)\n", v.OldURL, v.URL, v.URLReplacePass)
		if v.CAWarning != "" {
			fmt.Fprintf(w, "  Notice:      %s\n", v.CAWarning)
		}
		for _, warn := range v.Warnings {
			fmt.Fprintf(w, "  Warning:     %s\n", warn)
		}
		return true

	case ipc.BlueprintListResult:
		if v.Count == 0 {
			fmt.Fprintln(w, "No blueprints saved yet.")
			return true
		}
		fmt.Fprintf(w, "Saved Blueprints (%d):\n", v.Count)
		for _, bp := range v.Blueprints {
			fmt.Fprintf(w, "  %-22s %.2f MB  PHP %-4s %-7s sanitized=%-5v (%s)\n",
				bp.Name, float64(bp.SizeBytes)/(1024*1024), bp.PHPVersion, bp.DBMode, bp.Sanitized, bp.CreatedAt)
		}
		return true

	case ipc.BlueprintSaveResult:
		fmt.Fprintf(w, "Saved blueprint %q from %q -> %s (%.2f MB, sanitized=%v, %dms)\n",
			v.Name, v.SourceSlug, v.ZipPath, float64(v.SizeBytes)/(1024*1024), v.Sanitized, v.DurationMs)
		if v.DevAdminPassword != "" {
			fmt.Fprintf(w, "  Sanitized Dev Admin Password: %s\n", v.DevAdminPassword)
		}
		return true

	case ipc.BlueprintDeleteResult:
		fmt.Fprintf(w, "Deleted blueprint %q (freed %.2f MB).\n", v.Name, float64(v.FreedBytes)/(1024*1024))
		return true

	case ipc.SiteShareResult:
		if !v.Active {
			fmt.Fprintf(w, "Preview share for %q: inactive (%s)\n", v.Slug, v.Message)
			return true
		}
		fmt.Fprintf(w, "Preview tunnel active for %q:\n", v.Slug)
		fmt.Fprintf(w, "  Public URL:       %s\n", v.PublicURL)
		fmt.Fprintf(w, "  Preview Listener: %s\n", v.PreviewListenerURL)
		if v.AuthEnabled {
			fmt.Fprintf(w, "  HTTP Basic Auth:  username=%s password=%s (shown once)\n", v.AuthUsername, v.AuthPassword)
		} else {
			fmt.Fprintf(w, "  HTTP Basic Auth:  DISABLED (--no-auth)\n")
		}
		fmt.Fprintf(w, "  Expires At:       %s\n", v.ExpiresAt)
		fmt.Fprintf(w, "  Log Path:         %s\n", v.LogPath)
		return true

	case updater.RuntimesUpdateResult:
		fmt.Fprintf(w, "Updated signed runtimes.json -> %s (%d entries, verified by key #%d [%s])\n",
			v.SavedPath, v.EntryCount, v.VerifiedKeyIndex, v.VerifiedKeyLabel)
		if len(v.OutdatedInstalled) > 0 {
			fmt.Fprintf(w, "  Newer runtime versions available: %s\n", strings.Join(v.OutdatedInstalled, ", "))
		}
		return true
	}

	if cmd == "self-update" || cmd == "update" {
		if m, ok := data.(map[string]any); ok {
			if m["applied"] == true {
				fmt.Fprintf(w, "Self-update applied cleanly (key #%v [%v], swapped=%v, restored_sites=%v).\n",
					m["verified_key_index"], m["verified_key_label"], m["swapped"], m["restored_sites"])
			} else {
				fmt.Fprintf(w, "Self-update staged and verified (key #%v [%v]).\n  Next step: %v\n",
					m["verified_key_index"], m["verified_key_label"], m["next_step"])
			}
			return true
		}
	}
	return false
}
