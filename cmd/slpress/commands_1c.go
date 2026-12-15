//go:build windows

package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"strconv"
	"strings"
	"time"

	"github.com/SleekEngine/sleeklocal-press/internal/config"
	"github.com/SleekEngine/sleeklocal-press/internal/daemon"
	"github.com/SleekEngine/sleeklocal-press/internal/domains"
	"github.com/SleekEngine/sleeklocal-press/internal/ipc"
)

func cmdSiteDomain(args []string) (any, error) {
	reordered := reorderFlagsFirst(args, map[string]bool{
		"--tld": true, "-tld": true,
	})
	fs := flag.NewFlagSet("domain", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	var (
		useHTTPS  bool
		usePort   bool
		tld       string
		skipHosts bool
		skipCA    bool
	)
	fs.BoolVar(&useHTTPS, "https", false, "Enable opt-in .test (or .local) HTTPS")
	fs.BoolVar(&usePort, "port", false, "Switch back to zero-admin localhost port mode")
	fs.StringVar(&tld, "tld", "test", "Domain TLD: test (default) or local")
	fs.BoolVar(&skipHosts, "skip-hosts", false, "Skip modifying Windows hosts file")
	fs.BoolVar(&skipCA, "skip-ca", false, "Skip local CA trust prompt")
	if err := fs.Parse(reordered); err != nil {
		return nil, ipc.NewError(ipc.CodeInvalidArgument, err.Error(), "Usage: slpress domain <slug> --https|--port [--tld test|local] [--json]", false)
	}
	pos := fs.Args()
	if len(pos) != 1 || useHTTPS == usePort {
		return nil, ipc.NewError(ipc.CodeInvalidArgument, "Specify one site slug and either `--https` or `--port`.", "Usage: slpress domain <slug> --https|--port [--tld test|local] [--json]", false)
	}
	slug := pos[0]
	if err := config.ValidateSlug(slug); err != nil {
		return nil, err
	}
	mode := "port"
	if useHTTPS {
		mode = "https"
	}
	if _, err := ensureDaemonStarted(); err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	var out ipc.SiteDomainResult
	if _, err := ipc.CallPipe(ctx, pipeClientOpts(), ipc.OpSiteDomain, ipc.SiteDomainParams{
		Slug:      slug,
		Mode:      mode,
		TLD:       tld,
		SkipHosts: skipHosts,
		SkipCA:    skipCA,
	}, &out); err != nil {
		return nil, err
	}
	return out, nil
}

func cmdSitePort(args []string) (any, error) {
	asyncMode, cleaned := extractAsyncWaitFlags(args)
	if len(cleaned) != 2 {
		return nil, ipc.NewError(ipc.CodeInvalidArgument, "Expected site slug and new port (or `auto`).", "Usage: slpress port <slug> <new-port|auto> [--async|--wait] [--json]", false)
	}
	slug, newPort := cleaned[0], cleaned[1]
	if err := config.ValidateSlug(slug); err != nil {
		return nil, err
	}
	if _, err := ensureDaemonStarted(); err != nil {
		return nil, err
	}
	params := ipc.SitePortParams{
		Slug:    slug,
		NewPort: newPort,
		Async:   asyncMode,
	}
	if asyncMode {
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		var job ipc.JobInfo
		if _, err := ipc.CallPipe(ctx, pipeClientOpts(), ipc.OpSitePort, params, &job); err != nil {
			return nil, err
		}
		return job, nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	var out ipc.SitePortResult
	if _, err := ipc.CallPipe(ctx, pipeClientOpts(), ipc.OpSitePort, params, &out); err != nil {
		return nil, err
	}
	return out, nil
}

func cmdSnapshot(args []string) (any, error) {
	if len(args) == 0 {
		return nil, ipc.NewError(ipc.CodeInvalidArgument, "Missing snapshot subcommand.", "Usage: slpress snapshot <save|list|restore|delete> ...", false)
	}
	sub := args[0]
	rest := args[1:]
	if _, err := ensureDaemonStarted(); err != nil {
		return nil, err
	}

	switch sub {
	case "save":
		asyncMode, cleaned := extractAsyncWaitFlags(rest)
		reordered := reorderFlagsFirst(cleaned, nil)
		fs := flag.NewFlagSet("snapshot save", flag.ContinueOnError)
		fs.SetOutput(io.Discard)
		var includeFiles bool
		fs.BoolVar(&includeFiles, "files", false, "Also archive wp-content (excluding uploads/cache/junctions)")
		if err := fs.Parse(reordered); err != nil {
			return nil, ipc.NewError(ipc.CodeInvalidArgument, err.Error(), "Usage: slpress snapshot save <slug> <label> [--files] [--async|--wait] [--json]", false)
		}
		pos := fs.Args()
		if len(pos) < 1 || len(pos) > 2 {
			return nil, ipc.NewError(ipc.CodeInvalidArgument, "Expected site slug and snapshot label.", "Usage: slpress snapshot save <slug> <label> [--files] [--async|--wait] [--json]", false)
		}
		slug := pos[0]
		label := "manual"
		if len(pos) == 2 {
			label = pos[1]
		}
		if err := config.ValidateSlug(slug); err != nil {
			return nil, err
		}
		params := ipc.SnapshotSaveParams{
			Slug:         slug,
			Label:        label,
			IncludeFiles: includeFiles,
			Async:        asyncMode,
		}
		if asyncMode {
			ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
			defer cancel()
			var job ipc.JobInfo
			if _, err := ipc.CallPipe(ctx, pipeClientOpts(), ipc.OpSnapshotSave, params, &job); err != nil {
				return nil, err
			}
			return job, nil
		}
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
		defer cancel()
		var out ipc.SnapshotInfo
		if _, err := ipc.CallPipe(ctx, pipeClientOpts(), ipc.OpSnapshotSave, params, &out); err != nil {
			return nil, err
		}
		return out, nil

	case "list":
		if len(rest) != 1 {
			return nil, ipc.NewError(ipc.CodeInvalidArgument, "Expected site slug.", "Usage: slpress snapshot list <slug> [--json]", false)
		}
		if err := config.ValidateSlug(rest[0]); err != nil {
			return nil, err
		}
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		var out ipc.SnapshotListResult
		if _, err := ipc.CallPipe(ctx, pipeClientOpts(), ipc.OpSnapshotList, ipc.SiteSlugParams{Slug: rest[0]}, &out); err != nil {
			return nil, err
		}
		return out, nil

	case "restore":
		asyncMode, cleaned := extractAsyncWaitFlags(rest)
		if len(cleaned) != 2 {
			return nil, ipc.NewError(ipc.CodeInvalidArgument, "Expected site slug and snapshot ID.", "Usage: slpress snapshot restore <slug> <snapshot-id> [--async|--wait] [--json]", false)
		}
		if err := config.ValidateSlug(cleaned[0]); err != nil {
			return nil, err
		}
		params := ipc.SnapshotIDParams{Slug: cleaned[0], ID: cleaned[1], Async: asyncMode}
		if asyncMode {
			ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
			defer cancel()
			var job ipc.JobInfo
			if _, err := ipc.CallPipe(ctx, pipeClientOpts(), ipc.OpSnapshotRestore, params, &job); err != nil {
				return nil, err
			}
			return job, nil
		}
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
		defer cancel()
		var out ipc.SnapshotActionResult
		if _, err := ipc.CallPipe(ctx, pipeClientOpts(), ipc.OpSnapshotRestore, params, &out); err != nil {
			return nil, err
		}
		return out, nil

	case "delete":
		if len(rest) != 2 {
			return nil, ipc.NewError(ipc.CodeInvalidArgument, "Expected site slug and snapshot ID.", "Usage: slpress snapshot delete <slug> <snapshot-id> [--json]", false)
		}
		if err := config.ValidateSlug(rest[0]); err != nil {
			return nil, err
		}
		ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
		defer cancel()
		var out ipc.SnapshotActionResult
		if _, err := ipc.CallPipe(ctx, pipeClientOpts(), ipc.OpSnapshotDelete, ipc.SnapshotIDParams{Slug: rest[0], ID: rest[1]}, &out); err != nil {
			return nil, err
		}
		return out, nil

	default:
		return nil, ipc.NewError(ipc.CodeInvalidArgument, fmt.Sprintf("Unknown snapshot subcommand %q.", sub), "Usage: slpress snapshot <save|list|restore|delete> ...", false)
	}
}

func cmdSiteClone(args []string) (any, error) {
	asyncMode, cleaned := extractAsyncWaitFlags(args)
	reordered := reorderFlagsFirst(cleaned, map[string]bool{
		"--tld": true, "-tld": true,
	})
	fs := flag.NewFlagSet("clone", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	var (
		httpsFlag bool
		portFlag  bool
		tld       string
		noStart   bool
	)
	fs.BoolVar(&httpsFlag, "https", true, "Enable .test HTTPS on the cloned site (default true)")
	fs.BoolVar(&portFlag, "port", false, "Use localhost port mode instead of .test HTTPS")
	fs.StringVar(&tld, "tld", "test", "Domain TLD when HTTPS is enabled")
	fs.BoolVar(&noStart, "no-start", false, "Clone without starting the destination site")
	if err := parseSubcommandFlags(fs, reordered, "Usage: slpress clone <src> <dst> [--port] [--https=true] [--json]"); err != nil {
		return nil, err
	}
	pos := fs.Args()
	if len(pos) != 2 {
		return nil, ipc.NewError(ipc.CodeInvalidArgument, "Expected source slug and destination slug.", "Usage: slpress clone <src> <dst> [--port] [--json]", false)
	}
	if err := config.ValidateSlug(pos[0]); err != nil {
		return nil, err
	}
	if err := config.ValidateSlug(pos[1]); err != nil {
		return nil, err
	}
	if _, err := ensureDaemonStarted(); err != nil {
		return nil, err
	}
	useHTTPS := httpsFlag && !portFlag
	params := ipc.SiteCloneParams{
		SourceSlug: pos[0],
		DestSlug:   pos[1],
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
		if _, err := ipc.CallPipe(ctx, pipeClientOpts(), ipc.OpSiteClone, params, &job); err != nil {
			return nil, err
		}
		return job, nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
	defer cancel()
	var out ipc.SiteCloneResult
	if _, err := ipc.CallPipe(ctx, pipeClientOpts(), ipc.OpSiteClone, params, &out); err != nil {
		return nil, err
	}
	return out, nil
}

func cmdSitePHP(args []string) (any, error) {
	asyncMode, cleaned := extractAsyncWaitFlags(args)
	if len(cleaned) != 2 {
		return nil, ipc.NewError(ipc.CodeInvalidArgument, "Expected site slug and PHP version.", "Usage: slpress php <slug> <8.4|8.5|8.3|8.2|8.1> [--async|--wait] [--json]", false)
	}
	if err := config.ValidateSlug(cleaned[0]); err != nil {
		return nil, err
	}
	if _, err := ensureDaemonStarted(); err != nil {
		return nil, err
	}
	params := ipc.SitePHPParams{
		Slug:       cleaned[0],
		PHPVersion: cleaned[1],
		Async:      asyncMode,
	}
	if asyncMode {
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		var job ipc.JobInfo
		if _, err := ipc.CallPipe(ctx, pipeClientOpts(), ipc.OpSitePHP, params, &job); err != nil {
			return nil, err
		}
		return job, nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	var out ipc.SitePHPResult
	if _, err := ipc.CallPipe(ctx, pipeClientOpts(), ipc.OpSitePHP, params, &out); err != nil {
		return nil, err
	}
	return out, nil
}

func cmdCoreVersion(args []string) (any, error) {
	asyncMode, cleaned := extractAsyncWaitFlags(args)
	if len(cleaned) != 2 {
		return nil, ipc.NewError(ipc.CodeInvalidArgument, "Expected site slug and WordPress version.", "Usage: slpress core-version <slug> <version> [--async|--wait] [--json]", false)
	}
	if err := config.ValidateSlug(cleaned[0]); err != nil {
		return nil, err
	}
	if _, err := ensureDaemonStarted(); err != nil {
		return nil, err
	}
	params := ipc.SiteCoreVersionParams{
		Slug:    cleaned[0],
		Version: cleaned[1],
		Async:   asyncMode,
	}
	if asyncMode {
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		var job ipc.JobInfo
		if _, err := ipc.CallPipe(ctx, pipeClientOpts(), ipc.OpSiteCoreVersion, params, &job); err != nil {
			return nil, err
		}
		return job, nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	var out ipc.SiteCoreItemResult
	if _, err := ipc.CallPipe(ctx, pipeClientOpts(), ipc.OpSiteCoreVersion, params, &out); err != nil {
		return nil, err
	}
	return out, nil
}

func cmdCoreUpdate(args []string) (any, error) {
	asyncMode, cleaned := extractAsyncWaitFlags(args)
	reordered := reorderFlagsFirst(cleaned, nil)
	fs := flag.NewFlagSet("core-update", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	var (
		allFlag      bool
		forceRefresh bool
	)
	fs.BoolVar(&allFlag, "all", false, "Update all non-protected sites")
	fs.BoolVar(&forceRefresh, "refresh", false, "Bypass 24h WordPress API cache")
	if err := fs.Parse(reordered); err != nil {
		return nil, ipc.NewError(ipc.CodeInvalidArgument, err.Error(), "Usage: slpress core-update <slug>|--all [--json]", false)
	}
	pos := fs.Args()
	var slug string
	if !allFlag {
		if len(pos) != 1 {
			return nil, ipc.NewError(ipc.CodeInvalidArgument, "Expected site slug or `--all`.", "Usage: slpress core-update <slug>|--all [--json]", false)
		}
		slug = pos[0]
		if err := config.ValidateSlug(slug); err != nil {
			return nil, err
		}
	}
	if _, err := ensureDaemonStarted(); err != nil {
		return nil, err
	}
	params := ipc.SiteCoreUpdateParams{
		Slug:         slug,
		All:          allFlag,
		ForceRefresh: forceRefresh,
		Async:        asyncMode,
	}
	if asyncMode {
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		var job ipc.JobInfo
		if _, err := ipc.CallPipe(ctx, pipeClientOpts(), ipc.OpSiteCoreUpdate, params, &job); err != nil {
			return nil, err
		}
		return job, nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
	defer cancel()
	var out ipc.SiteCoreUpdateResult
	if _, err := ipc.CallPipe(ctx, pipeClientOpts(), ipc.OpSiteCoreUpdate, params, &out); err != nil {
		return nil, err
	}
	return out, nil
}

func cmdSiteConfig(args []string) (any, error) {
	reordered := reorderFlagsFirst(args, map[string]bool{
		"--wp-debug": true, "--wp-debug-log": true, "--wp-debug-display": true,
		"--script-debug": true, "--wp-environment-type": true, "--env": true,
		"--memory-limit": true, "--max-execution-time": true, "--upload-max-filesize": true,
		"--post-max-size": true, "--max-input-vars": true,
		"-wp-debug": true, "-wp-debug-log": true, "-wp-debug-display": true,
		"-script-debug": true, "-wp-environment-type": true, "-env": true,
		"-memory-limit": true, "-max-execution-time": true, "-upload-max-filesize": true,
		"-post-max-size": true, "-max-input-vars": true,
	})
	fs := flag.NewFlagSet("config", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	var (
		wpDebug      string
		wpDebugLog   string
		wpDebugDisp  string
		scriptDebug  string
		wpEnv        string
		memLimit     string
		maxExec      string
		uploadMax    string
		postMax      string
		maxInputVars string
	)
	fs.StringVar(&wpDebug, "wp-debug", "", "Set WP_DEBUG (true|false)")
	fs.StringVar(&wpDebugLog, "wp-debug-log", "", "Set WP_DEBUG_LOG (true|false)")
	fs.StringVar(&wpDebugDisp, "wp-debug-display", "", "Set WP_DEBUG_DISPLAY (true|false)")
	fs.StringVar(&scriptDebug, "script-debug", "", "Set SCRIPT_DEBUG (true|false)")
	fs.StringVar(&wpEnv, "wp-environment-type", "", "Set WP_ENVIRONMENT_TYPE (local|development|staging|production)")
	fs.StringVar(&wpEnv, "env", "", "Alias for --wp-environment-type")
	fs.StringVar(&memLimit, "memory-limit", "", "Set PHP memory_limit (32M-8G, e.g. 256M, 512M, 1G)")
	fs.StringVar(&maxExec, "max-execution-time", "", "Set PHP max_execution_time in seconds (5-3600, e.g. 120, 300)")
	fs.StringVar(&uploadMax, "upload-max-filesize", "", "Set PHP upload_max_filesize (1M-4G, e.g. 128M, 1G)")
	fs.StringVar(&postMax, "post-max-size", "", "Set PHP post_max_size (1M-4G, e.g. 128M, 256M, 1G)")
	fs.StringVar(&maxInputVars, "max-input-vars", "", "Set PHP max_input_vars (500-100000, e.g. 3000, 5000)")
	if err := parseSubcommandFlags(fs, reordered, "Usage: slpress config <slug> [--wp-debug=true|false] [--memory-limit=256M] [--upload-max-filesize=128M] [--post-max-size=128M] [--max-execution-time=120] [--max-input-vars=3000] [--json]"); err != nil {
		return nil, err
	}
	pos := fs.Args()
	if len(pos) != 1 {
		return nil, ipc.NewError(ipc.CodeInvalidArgument, "Expected site slug.", "Usage: slpress config <slug> [options] [--json]", false)
	}
	slug := pos[0]
	if err := config.ValidateSlug(slug); err != nil {
		return nil, err
	}

	params := ipc.SiteConfigParams{Slug: slug}
	parseOptBool := func(raw, name string) (*bool, error) {
		if raw == "" {
			return nil, nil
		}
		b, err := strconv.ParseBool(strings.ToLower(strings.TrimSpace(raw)))
		if err != nil {
			return nil, ipc.NewError(ipc.CodeInvalidArgument, fmt.Sprintf("Invalid boolean for %s: %q.", name, raw), "Use true or false.", false)
		}
		return &b, nil
	}
	var err error
	if params.WPDebug, err = parseOptBool(wpDebug, "--wp-debug"); err != nil {
		return nil, err
	}
	if params.WPDebugLog, err = parseOptBool(wpDebugLog, "--wp-debug-log"); err != nil {
		return nil, err
	}
	if params.WPDebugDisplay, err = parseOptBool(wpDebugDisp, "--wp-debug-display"); err != nil {
		return nil, err
	}
	if params.ScriptDebug, err = parseOptBool(scriptDebug, "--script-debug"); err != nil {
		return nil, err
	}
	if wpEnv != "" {
		params.WPEnvironmentType = &wpEnv
	}
	if memLimit != "" {
		params.MemoryLimit = &memLimit
	}
	if uploadMax != "" {
		params.UploadMaxFilesize = &uploadMax
	}
	if postMax != "" {
		params.PostMaxSize = &postMax
	}
	if maxExec != "" {
		n, convErr := strconv.Atoi(strings.TrimSpace(maxExec))
		if convErr != nil {
			return nil, ipc.NewError(ipc.CodeInvalidArgument, fmt.Sprintf("Invalid --max-execution-time %q.", maxExec), "Provide an integer number of seconds (5-3600).", false)
		}
		params.MaxExecutionTime = &n
	}
	if maxInputVars != "" {
		n, convErr := strconv.Atoi(strings.TrimSpace(maxInputVars))
		if convErr != nil {
			return nil, ipc.NewError(ipc.CodeInvalidArgument, fmt.Sprintf("Invalid --max-input-vars %q.", maxInputVars), "Provide an integer between 500 and 100000 (e.g. 3000).", false)
		}
		params.MaxInputVars = &n
	}

	if _, err := ensureDaemonStarted(); err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	var out ipc.SiteConfigResult
	if _, err := ipc.CallPipe(ctx, pipeClientOpts(), ipc.OpSiteConfig, params, &out); err != nil {
		return nil, err
	}
	return out, nil
}

func cmdSiteXdebug(args []string) (any, error) {
	if len(args) != 2 {
		return nil, ipc.NewError(ipc.CodeInvalidArgument, "Expected site slug and action (`on`, `off`, or `vscode`).", "Usage: slpress xdebug <slug> on|off|vscode [--json]", false)
	}
	if err := config.ValidateSlug(args[0]); err != nil {
		return nil, err
	}
	if _, err := ensureDaemonStarted(); err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()
	var out ipc.SiteXdebugResult
	if _, err := ipc.CallPipe(ctx, pipeClientOpts(), ipc.OpSiteXdebug, ipc.SiteXdebugParams{
		Slug:   args[0],
		Action: args[1],
	}, &out); err != nil {
		return nil, err
	}
	return out, nil
}

func cmdSiteImagick(args []string) (any, error) {
	if len(args) != 2 {
		return nil, ipc.NewError(ipc.CodeInvalidArgument, "Expected site slug and action (`on` or `off`).", "Usage: slpress imagick <slug> on|off [--json]", false)
	}
	if err := config.ValidateSlug(args[0]); err != nil {
		return nil, err
	}
	if _, err := ensureDaemonStarted(); err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	var out ipc.SiteImagickResult
	if _, err := ipc.CallPipe(ctx, pipeClientOpts(), ipc.OpSiteImagick, ipc.SiteImagickParams{
		Slug:   args[0],
		Action: args[1],
	}, &out); err != nil {
		return nil, err
	}
	return out, nil
}

func cmdSiteFlushCaches(args []string) (any, error) {
	if len(args) != 1 {
		return nil, ipc.NewError(ipc.CodeInvalidArgument, "Expected site slug.", "Usage: slpress flush-cache <slug> [--json]", false)
	}
	if err := config.ValidateSlug(args[0]); err != nil {
		return nil, err
	}
	if _, err := ensureDaemonStarted(); err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	var out ipc.SiteFlushCachesResult
	if _, err := ipc.CallPipe(ctx, pipeClientOpts(), ipc.OpSiteFlushCaches, ipc.SiteSlugParams{Slug: args[0]}, &out); err != nil {
		return nil, err
	}
	return out, nil
}

func cmdSiteMetadata(args []string) (any, error) {
	reordered := reorderFlagsFirst(args, map[string]bool{
		"--group": true, "-group": true,
		"--tags": true, "-tags": true,
	})
	fs := flag.NewFlagSet("meta", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	var group string
	var tagsRaw string
	fs.StringVar(&group, "group", "", "Optional site group name (empty clears group)")
	fs.StringVar(&tagsRaw, "tags", "", "Comma-separated tags (e.g. client:blue,woo:purple)")
	if err := parseSubcommandFlags(fs, reordered, "Usage: slpress meta <slug> [--group <name>] [--tags name:color,...] [--json]"); err != nil {
		return nil, err
	}
	pos := fs.Args()
	if len(pos) != 1 {
		return nil, ipc.NewError(ipc.CodeInvalidArgument, "Expected site slug.", "Usage: slpress meta <slug> [--group <name>] [--tags name:color,...] [--json]", false)
	}
	if err := config.ValidateSlug(pos[0]); err != nil {
		return nil, err
	}
	var rawSiteTags []config.SiteTag
	if strings.TrimSpace(tagsRaw) != "" {
		for _, tok := range strings.Split(tagsRaw, ",") {
			tok = strings.TrimSpace(tok)
			if tok == "" {
				continue
			}
			name := tok
			color := ""
			if idx := strings.LastIndex(tok, ":"); idx > 0 {
				name = strings.TrimSpace(tok[:idx])
				color = strings.TrimSpace(tok[idx+1:])
			}
			rawSiteTags = append(rawSiteTags, config.SiteTag{Name: name, Color: color})
		}
	}
	normTags, err := config.NormalizeSiteTags(rawSiteTags)
	if err != nil {
		return nil, err
	}
	tags := make([]ipc.SiteTagInfo, 0, len(normTags))
	for _, t := range normTags {
		tags = append(tags, ipc.SiteTagInfo{Name: t.Name, Color: t.Color})
	}
	if _, err := ensureDaemonStarted(); err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	var out ipc.SiteMetadataResult
	if _, err := ipc.CallPipe(ctx, pipeClientOpts(), ipc.OpSiteMetadata, ipc.SiteMetadataParams{
		Slug:  pos[0],
		Group: group,
		Tags:  tags,
	}, &out); err != nil {
		return nil, err
	}
	return out, nil
}

func cmdSiteAdminer(args []string) (any, error) {
	if len(args) != 1 {
		return nil, ipc.NewError(ipc.CodeInvalidArgument, "Expected site slug.", "Usage: slpress adminer <slug> [--json]", false)
	}
	if err := config.ValidateSlug(args[0]); err != nil {
		return nil, err
	}
	if _, err := ensureDaemonStarted(); err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()
	var out ipc.SiteAdminerResult
	if _, err := ipc.CallPipe(ctx, pipeClientOpts(), ipc.OpSiteAdminer, ipc.SiteSlugParams{Slug: args[0]}, &out); err != nil {
		return nil, err
	}
	return out, nil
}

func cmdSiteLogs(args []string) (any, error) {
	reordered := reorderFlagsFirst(args, map[string]bool{
		"--source": true, "-source": true,
		"--tail": true, "-tail": true,
		"--severity": true, "-severity": true,
	})
	fs := flag.NewFlagSet("logs", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	var (
		source   string
		tail     int
		severity string
	)
	fs.StringVar(&source, "source", "all", "Log source: debug, php, caddy, or all")
	fs.IntVar(&tail, "tail", 50, "Number of lines to tail")
	fs.StringVar(&severity, "severity", "", "Optional severity filter: fatal, error, warning, notice, all")
	if err := fs.Parse(reordered); err != nil {
		return nil, ipc.NewError(ipc.CodeInvalidArgument, err.Error(), "Usage: slpress logs <slug> [--source debug|php|caddy|all] [--tail 50] [--severity error] [--json]", false)
	}
	pos := fs.Args()
	if len(pos) != 1 {
		return nil, ipc.NewError(ipc.CodeInvalidArgument, "Expected site slug.", "Usage: slpress logs <slug> [--source debug|php|caddy|all] [--tail 50] [--json]", false)
	}
	if err := config.ValidateSlug(pos[0]); err != nil {
		return nil, err
	}
	if _, err := ensureDaemonStarted(); err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	var out ipc.SiteLogsResult
	if _, err := ipc.CallPipe(ctx, pipeClientOpts(), ipc.OpSiteLogs, ipc.SiteLogsParams{
		Slug:     pos[0],
		Source:   source,
		Tail:     tail,
		Severity: severity,
	}, &out); err != nil {
		return nil, err
	}
	return out, nil
}

func cmdMail(args []string) (any, error) {
	if len(args) < 2 {
		return nil, ipc.NewError(ipc.CodeInvalidArgument, "Expected `list` or `clear` and site slug.", "Usage: slpress mail list|clear <slug> [--json]", false)
	}
	sub := args[0]
	rest := args[1:]
	if _, err := ensureDaemonStarted(); err != nil {
		return nil, err
	}

	switch sub {
	case "list":
		reordered := reorderFlagsFirst(rest, map[string]bool{"--limit": true})
		fs := flag.NewFlagSet("mail list", flag.ContinueOnError)
		fs.SetOutput(io.Discard)
		var limit int
		var body bool
		fs.IntVar(&limit, "limit", 50, "Max messages to list")
		fs.BoolVar(&body, "body", false, "Include email text/HTML bodies")
		if err := fs.Parse(reordered); err != nil {
			return nil, ipc.NewError(ipc.CodeInvalidArgument, err.Error(), "Usage: slpress mail list <slug> [--limit 50] [--body] [--json]", false)
		}
		pos := fs.Args()
		if len(pos) != 1 {
			return nil, ipc.NewError(ipc.CodeInvalidArgument, "Expected site slug.", "Usage: slpress mail list <slug> [--json]", false)
		}
		if err := config.ValidateSlug(pos[0]); err != nil {
			return nil, err
		}
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		var out ipc.MailListResult
		if _, err := ipc.CallPipe(ctx, pipeClientOpts(), ipc.OpMailList, ipc.MailListParams{
			Slug:        pos[0],
			Limit:       limit,
			IncludeBody: body,
		}, &out); err != nil {
			return nil, err
		}
		return out, nil

	case "clear":
		if len(rest) != 1 {
			return nil, ipc.NewError(ipc.CodeInvalidArgument, "Expected site slug.", "Usage: slpress mail clear <slug> [--json]", false)
		}
		if err := config.ValidateSlug(rest[0]); err != nil {
			return nil, err
		}
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		var out ipc.MailClearResult
		if _, err := ipc.CallPipe(ctx, pipeClientOpts(), ipc.OpMailClear, ipc.SiteSlugParams{Slug: rest[0]}, &out); err != nil {
			return nil, err
		}
		return out, nil

	default:
		return nil, ipc.NewError(ipc.CodeInvalidArgument, fmt.Sprintf("Unknown mail subcommand %q.", sub), "Usage: slpress mail list|clear <slug> [--json]", false)
	}
}

func cmdGC(args []string) (any, error) {
	if len(args) != 0 {
		return nil, ipc.NewError(ipc.CodeInvalidArgument, "Unexpected arguments to `slpress gc`.", "Usage: slpress gc [--json]", false)
	}
	if _, err := ensureDaemonStarted(); err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	var out ipc.GCResult
	if _, err := ipc.CallPipe(ctx, pipeClientOpts(), ipc.OpSystemGC, nil, &out); err != nil {
		return nil, err
	}
	return out, nil
}

// cmdProtect implements audited site protection:
// - `slpress protect <slug> on` sets protected=true immediately and audits it.
// - `slpress protect <slug> off` strictly rejects non-TTY stdin and --yes flags, requests a short-lived
//   6-char challenge code from slpressd, requires the human to type it in an interactive Windows console,
//   and logs every change to <SLPRESS_HOME>\logs\audit.log.
func cmdProtect(args []string, promptOut io.Writer) (any, error) {
	// Explicitly reject any attempt to pass --yes / -y / --force.
	for _, a := range args {
		if a == "--yes" || a == "-y" || a == "--force" || a == "-f" {
			return nil, ipc.NewError(
				ipc.CodeHumanConfirmRequired,
				"Non-interactive bypass flags (--yes / --force) are strictly forbidden for `slpress protect`.",
				"Run `slpress protect <slug> off` interactively in a Windows terminal and type the confirmation code.",
				false,
			)
		}
	}
	if len(args) != 2 {
		return nil, ipc.NewError(ipc.CodeInvalidArgument, "Expected site slug and `on` or `off`.", "Usage: slpress protect <slug> on|off [--json]", false)
	}
	slug := args[0]
	mode := strings.ToLower(strings.TrimSpace(args[1]))
	if err := config.ValidateSlug(slug); err != nil {
		return nil, err
	}
	if mode != "on" && mode != "off" {
		return nil, ipc.NewError(ipc.CodeInvalidArgument, fmt.Sprintf("Invalid protect mode %q (expected on or off).", args[1]), "Usage: slpress protect <slug> on|off", false)
	}

	if mode == "off" && !ipc.IsInteractiveConsole() {
		return nil, ipc.NewError(
			ipc.CodeHumanConfirmRequired,
			fmt.Sprintf("Refusing to disable protection on %q without an interactive Windows terminal (TTY).", slug),
			fmt.Sprintf("Open an interactive terminal yourself and run `slpress protect %s off`.", slug),
			false,
		)
	}

	if _, err := ensureDaemonStarted(); err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()

	if mode == "on" {
		var out ipc.SiteProtectResult
		if _, err := ipc.CallPipe(ctx, pipeClientOpts(), ipc.OpSiteProtectOn, ipc.SiteSlugParams{Slug: slug}, &out); err != nil {
			return nil, err
		}
		return out, nil
	}

	// Interactive out-of-band challenge-code flow for `protect off`.
	// The 6-character code is NEVER returned over IPC; slpressd shows it in a native Windows dialog.
	var ch ipc.SiteProtectChallengeResult
	if _, err := ipc.CallPipe(ctx, pipeClientOpts(), ipc.OpSiteProtectChallenge, ipc.SiteSlugParams{Slug: slug}, &ch); err != nil {
		return nil, err
	}
	prompt := fmt.Sprintf("Site %q is protected. Read the 6-character confirmation code from the SleekLocal Press Windows dialog (expires %s) and type it here: ", slug, ch.ExpiresAt)
	typed, err := ipc.ReadInteractiveLine(promptOut, prompt)
	if err != nil {
		return nil, err
	}
	var out ipc.SiteProtectResult
	if _, err := ipc.CallPipe(ctx, pipeClientOpts(), ipc.OpSiteProtectOff, ipc.SiteProtectOffParams{
		Slug:          slug,
		ChallengeCode: typed,
		TTYConfirmed:  true,
	}, &out); err != nil {
		return nil, err
	}
	return out, nil
}

func cmdUninstallCA(args []string) (any, error) {
	fs := flag.NewFlagSet("uninstall-ca", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	var allowElevate bool
	fs.BoolVar(&allowElevate, "allow-elevate", ipc.IsInteractiveConsole(), "Allow Windows UAC prompt if Administrator permission is required")
	if err := fs.Parse(args); err != nil || fs.NArg() != 0 {
		return nil, ipc.NewError(ipc.CodeInvalidArgument, "Unexpected arguments to `slpress uninstall-ca`.", "Usage: slpress uninstall-ca [--allow-elevate] [--json]", false)
	}
	res, err := config.ResolveHome()
	if err != nil {
		return nil, err
	}
	paths := config.NewPaths(res.Home)
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	removed, msg, err := domains.UninstallLocalCA(ctx, paths, allowElevate)
	if err != nil {
		return nil, err
	}
	return map[string]any{
		"removed": removed,
		"message": msg,
	}, nil
}

// cmdElevateNet is an internal, tightly constrained subcommand launched via Windows UAC
// (`ShellExecuteExW` "runas") to perform ONLY validated hosts-block edits and exact-thumbprint
// local Root CA trust/untrust operations. It accepts no arbitrary paths, commands, or shell strings.
func cmdElevateNet(args []string) (any, error) {
	fs := flag.NewFlagSet("_elevate-net", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	var opts domains.ElevateNetOptions
	fs.StringVar(&opts.HostsAdd, "hosts-add", "", "Add validated <slug>.(test|local) to SleekLocal Press hosts block")
	fs.StringVar(&opts.HostsRemove, "hosts-remove", "", "Remove validated <slug>.(test|local) from SleekLocal Press hosts block")
	fs.BoolVar(&opts.HostsClean, "hosts-clean", false, "Remove SleekLocal Press managed hosts block")
	fs.StringVar(&opts.TrustCAHome, "trust-ca-home", "", "SleekLocal Press home directory whose validated local Root CA should be trusted")
	fs.StringVar(&opts.ExpectedThumbprint, "expected-thumbprint", "", "Expected 40-char hex SHA-1 thumbprint of the local Root CA")
	fs.StringVar(&opts.UntrustCAThumbprint, "untrust-ca-thumbprint", "", "Exact 40-char hex SHA-1 thumbprint to remove from LocalMachine\\Root")
	if err := fs.Parse(args); err != nil || fs.NArg() != 0 {
		return nil, ipc.NewError(ipc.CodeInvalidArgument, "Invalid arguments for internal elevation helper.", "This command is invoked internally by SleekLocal.", false)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()
	if err := domains.ExecuteElevatedNetHelper(ctx, opts); err != nil {
		return nil, ipc.NewError(ipc.CodeInternalError, err.Error(), "Verify permissions and local CA state, then retry.", false)
	}
	return map[string]any{"ok": true}, nil
}

func cmdUninstall(args []string, promptOut io.Writer) (any, error) {
	for _, a := range args {
		if a == "--force" || a == "-f" {
			return nil, ipc.NewError(
				ipc.CodeHumanConfirmRequired,
				"Bypass flag `--force` is forbidden for `slpress uninstall`.",
				"Run `slpress uninstall [--keep-sites]` interactively, or `slpress uninstall --yes [--keep-sites]` when no protected sites would be deleted.",
				false,
			)
		}
	}
	fs := flag.NewFlagSet("uninstall", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	var (
		keepSites      bool
		yesFlag        bool
		deleteAllSites bool
		allowElevate   bool
	)
	fs.BoolVar(&keepSites, "keep-sites", false, "Preserve sites\\, MariaDB databases, secrets.dpapi, blueprints\\, and config.toml while removing daemon, task, hosts, CA, and runtimes")
	fs.BoolVar(&yesFlag, "yes", false, "Confirm uninstall non-interactively (without a TTY, requires --keep-sites or --delete-all-sites)")
	fs.BoolVar(&yesFlag, "y", false, "Alias for --yes")
	fs.BoolVar(&deleteAllSites, "delete-all-sites", false, "Explicitly confirm deleting all unprotected sites and databases in non-interactive --yes mode")
	fs.BoolVar(&allowElevate, "allow-elevate", false, "Allow Windows UAC prompts during --yes uninstall (used by interactive Add/Remove Programs)")
	if err := fs.Parse(args); err != nil {
		return nil, ipc.NewError(ipc.CodeInvalidArgument, err.Error(), "Usage: slpress uninstall [--keep-sites] [--yes [--delete-all-sites] [--allow-elevate]] [--json]", false)
	}

	if !yesFlag && !ipc.IsInteractiveConsole() {
		return nil, ipc.NewError(
			ipc.CodeHumanConfirmRequired,
			"Refusing to run `slpress uninstall` without an interactive Windows terminal (TTY).",
			"Run `slpress uninstall [--keep-sites]` in an interactive terminal, or pass `--yes --keep-sites`.",
			false,
		)
	}
	// M19: Prevent automated agents from wiping unprotected sites with a plain `slpress uninstall --yes`.
	if yesFlag && !ipc.IsInteractiveConsole() && !keepSites && !deleteAllSites {
		return nil, ipc.NewError(
			ipc.CodeHumanConfirmRequired,
			"Refusing non-interactive `slpress uninstall --yes` without `--keep-sites` or `--delete-all-sites`.",
			"Pass `--yes --keep-sites` to preserve sites and databases, run interactively in a terminal, or pass `--yes --delete-all-sites` to delete all unprotected sites.",
			false,
		)
	}

	res, err := config.ResolveHome()
	if err != nil {
		var apiErr *ipc.APIError
		if yesFlag && errors.As(err, &apiErr) && apiErr.Code == ipc.CodeInitRequired {
			// Allow Windows Add/Remove Programs uninstall hook to succeed cleanly if `slpress init` was never run.
			_ = daemon.DeleteScheduledTask()
			return daemon.UninstallResult{
				KeepSites:   keepSites,
				TaskRemoved: true,
				Warnings:    []string{"SleekLocal Press was not initialized (no home.toml found); cleaned up Scheduled Task if present."},
			}, nil
		}
		return nil, err
	}

	if !yesFlag {
		scopeMsg := fmt.Sprintf("This will stop slpressd, remove Scheduled Task, hosts block, local CA, home.toml, and DELETE %s.", res.Home)
		if keepSites {
			scopeMsg = fmt.Sprintf("This will stop slpressd, remove Scheduled Task, hosts block, local CA, home.toml, and clean %s (preserving sites\\).", res.Home)
		}
		typed, err := ipc.ReadInteractiveLine(promptOut, scopeMsg+"\nType UNINSTALL to confirm: ")
		if err != nil {
			return nil, err
		}
		if typed != "UNINSTALL" {
			return nil, ipc.NewError(ipc.CodeHumanConfirmRequired, "Uninstall cancelled by user.", "Nothing was removed.", false)
		}
	}

	// Pass context.Background() so daemon.Uninstall gives each step (daemon stop, CA removal,
	// and store verification) its own bounded context instead of one shared deadline (M2).
	return daemon.Uninstall(context.Background(), daemon.UninstallOptions{
		HomeDir:        res.Home,
		PointerFile:    res.PointerFile,
		KeepSites:      keepSites,
		NonInteractive: yesFlag,
		AllowElevate:   !yesFlag || allowElevate,
	})
}

func renderHuman1C(w io.Writer, data any) bool {
	switch v := data.(type) {
	case ipc.SiteDomainResult:
		fmt.Fprintf(w, "Updated domain for %s: %s -> %s (%dms, %d URL-replace passes)\n", v.Slug, v.OldURL, v.NewURL, v.DurationMs, v.PassesRun)
		if v.AutoSnapshotID != "" {
			fmt.Fprintf(w, "  Auto-snapshot: %s\n", v.AutoSnapshotID)
		}
		if v.CAWarning != "" {
			fmt.Fprintf(w, "  Notice:        %s\n", v.CAWarning)
		}
		for _, warn := range v.Warnings {
			fmt.Fprintf(w, "  Warning:       %s\n", warn)
		}
		return true
	case ipc.SitePortResult:
		fmt.Fprintf(w, "Moved %s from port %d to %d (%s -> %s, %dms, %d passes)\n", v.Slug, v.OldPort, v.NewPort, v.OldURL, v.NewURL, v.DurationMs, v.PassesRun)
		if v.AutoSnapshotID != "" {
			fmt.Fprintf(w, "  Auto-snapshot: %s\n", v.AutoSnapshotID)
		}
		return true
	case ipc.SiteCloneResult:
		fmt.Fprintf(w, "Cloned %s -> %s [%s] (%s, %dms, junctions=%d, %d passes)\n",
			v.SourceSlug, v.DestSlug, v.Status, v.URL, v.DurationMs, v.RecreatedJunctions, v.PassesRun)
		if v.CAWarning != "" {
			fmt.Fprintf(w, "  Notice:        %s\n", v.CAWarning)
		}
		for _, warn := range v.Warnings {
			fmt.Fprintf(w, "  Warning:       %s\n", warn)
		}
		return true
	case ipc.SnapshotInfo:
		fmt.Fprintf(w, "Saved snapshot %s for %s (kind=%s, files=%v, %.2f MB)\n",
			v.ID, v.Slug, v.Kind, v.IncludesFiles, float64(v.SizeBytes)/(1024*1024))
		return true
	case ipc.SnapshotListResult:
		fmt.Fprintf(w, "Snapshots for %s (total %.2f MB):\n", v.Slug, float64(v.TotalBytes)/(1024*1024))
		if len(v.Snapshots) == 0 {
			fmt.Fprintln(w, "  (none)")
			return true
		}
		for _, s := range v.Snapshots {
			fmt.Fprintf(w, "  %-34s [%-6s] files=%-5v %.2f MB  %s\n", s.ID, s.Kind, s.IncludesFiles, float64(s.SizeBytes)/(1024*1024), s.CreatedAt)
		}
		return true
	case ipc.SnapshotActionResult:
		fmt.Fprintf(w, "%s snapshot %s on %s (%dms)\n", strings.Title(v.Action), v.Snapshot.ID, v.Slug, v.DurationMs)
		return true
	case ipc.SitePHPResult:
		fmt.Fprintf(w, "Switched %s PHP: %s -> %s (%s, restarted=%v, %dms)\n", v.Slug, v.OldVersion, v.NewVersion, v.DownloadStatus, v.Restarted, v.DurationMs)
		if v.Note != "" {
			fmt.Fprintf(w, "  Note: %s\n", v.Note)
		}
		return true
	case ipc.SiteCoreItemResult:
		fmt.Fprintf(w, "WordPress core on %s: %s -> %s (updated=%v, snap=%s, %dms)\n", v.Slug, v.OldVersion, v.NewVersion, v.Updated, v.AutoSnapshotID, v.DurationMs)
		return true
	case ipc.SiteCoreUpdateResult:
		fmt.Fprintf(w, "WordPress core update (latest=%s, offline=%v):\n", v.LatestVersion, v.Offline)
		for _, item := range v.Sites {
			if item.Skipped {
				fmt.Fprintf(w, "  %-20s skipped (%s)\n", item.Slug, item.Reason)
			} else {
				fmt.Fprintf(w, "  %-20s %s -> %s (updated=%v, snap=%s)\n", item.Slug, item.OldVersion, item.NewVersion, item.Updated, item.AutoSnapshotID)
			}
		}
		return true
	case ipc.SiteConfigResult:
		fmt.Fprintf(w, "Config for %s (php_restarted=%v):\n", v.Slug, v.PHPRestarted)
		fmt.Fprintf(w, "  WP_DEBUG=%s  WP_DEBUG_LOG=%s  WP_DEBUG_DISPLAY=%s  SCRIPT_DEBUG=%s  WP_ENVIRONMENT_TYPE=%s\n",
			v.WPDebug, v.WPDebugLog, v.WPDebugDisplay, v.ScriptDebug, v.WPEnvironmentType)
		fmt.Fprintf(w, "  memory_limit=%s  max_execution_time=%d  upload_max_filesize=%s  xdebug=%v  imagick=%v\n",
			v.MemoryLimit, v.MaxExecutionTime, v.UploadMaxFilesize, v.XdebugEnabled, v.ImagickEnabled)
		return true
	case ipc.SiteXdebugResult:
		if v.Action == "vscode" {
			fmt.Fprintf(w, "Generated VS Code launch.json for %s at %s\n", v.Slug, v.LaunchJSONPath)
		} else {
			fmt.Fprintf(w, "Xdebug on %s (PHP %s): enabled=%v (restarted=%v)\n", v.Slug, v.PHPVersion, v.Enabled, v.Restarted)
		}
		return true
	case ipc.SiteImagickResult:
		fmt.Fprintf(w, "ImageMagick (Imagick) on %s (PHP %s): enabled=%v (restarted=%v)\n", v.Slug, v.PHPVersion, v.Enabled, v.Restarted)
		return true
	case ipc.SiteFlushCachesResult:
		fmt.Fprintf(w, "Flushed caches for %s (object=%v, rewrite=%v, builders=%s, %dms)\n",
			v.Slug, v.ObjectCacheFlushed, v.RewriteFlushed, strings.Join(v.BuilderCaches, ","), v.DurationMs)
		return true
	case ipc.SiteMetadataResult:
		fmt.Fprintf(w, "Updated metadata for %s (group=%q, tags=%d)\n", v.Slug, v.Group, len(v.Tags))
		return true
	case ipc.SiteAdminerResult:
		fmt.Fprintf(w, "Adminer ready for %s (user=%s, db=%s, expires=%s):\n  %s\n", v.Slug, v.DBUser, v.DBName, v.ExpiresAt, v.URL)
		return true
	case ipc.SiteLogsResult:
		for _, e := range v.Entries {
			fmt.Fprintf(w, "=== %s (%s, exists=%v, lines=%d) ===\n", e.Source, e.Path, e.Exists, e.Lines)
			if e.Content != "" {
				fmt.Fprintln(w, e.Content)
			}
		}
		return true
	case ipc.MailListResult:
		fmt.Fprintf(w, "Mail inbox for %s (%d messages):\n", v.Slug, v.Count)
		for _, m := range v.Messages {
			fmt.Fprintf(w, "  #%-4d %-20s %-30s %s\n", m.ID, m.ReceivedAt, m.Recipients, m.Subject)
		}
		return true
	case ipc.MailClearResult:
		fmt.Fprintf(w, "Cleared %d mail message(s) for %s.\n", v.Cleared, v.Slug)
		return true
	case ipc.SiteProtectResult:
		fmt.Fprintf(w, "Site %s protection: protected=%v (audited in %s)\n", v.Slug, v.Protected, v.AuditLogPath)
		return true
	case ipc.RuntimeRemoveResult:
		fmt.Fprintf(w, "Runtime %s: removed=%v (freed %.2f MB)\n", v.ID, v.Removed, float64(v.FreedBytes)/(1024*1024))
		return true
	case ipc.RuntimePruneResult:
		fmt.Fprintf(w, "Pruned %d unused runtime(s) (freed %.2f MB).\n", len(v.Removed), float64(v.TotalFreedBytes)/(1024*1024))
		return true
	case ipc.GCResult:
		fmt.Fprintf(w, "GC complete: freed %.2f MB (auto_snaps=%d, logs_rotated=%d, mail_pruned=%d, wp_zips=%d, tmp=%d; home=%.2f MB)\n",
			float64(v.FreedBytes)/(1024*1024), v.AutoSnapshotsRemoved, v.LogsRotated, v.MailPruned, v.WPCoreZipsRemoved, v.TmpFilesRemoved, float64(v.HomeDiskBytes)/(1024*1024))
		return true
	case daemon.UninstallResult:
		fmt.Fprintf(w, "SleekLocal Press uninstalled (home=%s, keep_sites=%v, daemon_stopped=%v, task_removed=%v, hosts_cleaned=%v, ca_removed=%v, ca_still_trusted=%v, pointer_removed=%v)\n",
			v.HomeDir, v.KeepSites, v.DaemonStopped, v.TaskRemoved, v.HostsCleaned, v.CARemoved, v.CAStillTrusted, v.PointerRemoved)
		if v.CAPreservedCertPath != "" {
			fmt.Fprintf(w, "  CA recovery cert: %s\n", v.CAPreservedCertPath)
		}
		if v.CARecoveryCleanupPath != "" {
			fmt.Fprintf(w, "  CA cleanup guide: %s\n", v.CARecoveryCleanupPath)
		}
		for _, warn := range v.Warnings {
			fmt.Fprintf(w, "  Warning:          %s\n", warn)
		}
		return true
	}
	return false
}
