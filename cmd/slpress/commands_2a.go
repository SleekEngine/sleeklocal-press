//go:build windows

package main

import (
	"context"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/SleekEngine/sleeklocal-press/internal/config"
	"github.com/SleekEngine/sleeklocal-press/internal/ipc"
	"github.com/SleekEngine/sleeklocal-press/internal/mcp"
)

// extractAsyncWaitFlags parses --async and --wait (default true) before any `--` separator.
func extractAsyncWaitFlags(args []string) (asyncMode bool, cleaned []string) {
	cleaned = make([]string, 0, len(args))
	afterDash := false
	for _, a := range args {
		if !afterDash && a == "--" {
			afterDash = true
			cleaned = append(cleaned, a)
			continue
		}
		if !afterDash {
			switch a {
			case "--async", "-async":
				asyncMode = true
				continue
			case "--wait", "-wait":
				asyncMode = false
				continue
			}
		}
		cleaned = append(cleaned, a)
	}
	return asyncMode, cleaned
}

// cmdMCP runs the native thin MCP server (stdio default; optional hardened --http 127.0.0.1:<port>).
// Returns an exit code directly so stdout stays 100% clean for JSON-RPC framing.
func cmdMCP(args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("mcp", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	var httpAddr string
	fs.StringVar(&httpAddr, "http", "", "Optional hardened loopback HTTP bind address (e.g. 127.0.0.1:18999)")
	if err := fs.Parse(args); err != nil {
		fmt.Fprintf(stderr, "Error: %v\nUsage: slpress mcp [--http 127.0.0.1:<port>]\n", err)
		return 1
	}

	// Ensure slpressd is running so MCP clients connect smoothly on first tool call.
	if _, err := ensureDaemonStarted(); err != nil {
		apiErr := ipc.AsAPIError(err)
		fmt.Fprintf(stderr, "Warning [%s]: %s (Hint: %s)\n", apiErr.Code, apiErr.Message, apiErr.Hint)
	}

	caller := mcp.PipeCaller{Opts: pipeClientOpts()}
	srv := mcp.NewServer(Version, caller)

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	if strings.TrimSpace(httpAddr) != "" {
		httpSrv, info, err := srv.StartHTTP(httpAddr)
		if err != nil {
			fmt.Fprintf(stderr, "Error starting MCP HTTP server: %v\n", err)
			return 1
		}
		fmt.Fprintf(stderr, "SleekLocal MCP HTTP server listening on %s\n", info.Endpoint)
		fmt.Fprintf(stderr, "Authorization: Bearer %s\n", info.BearerToken)
		<-ctx.Done()
		shutCtx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		_ = httpSrv.Shutdown(shutCtx)
		return 0
	}

	if err := srv.ServeStdio(ctx, stdin, stdout); err != nil {
		fmt.Fprintf(stderr, "MCP stdio server error: %v\n", err)
		return 1
	}
	return 0
}

func cmdAgentGuide() any {
	return map[string]any{
		"guide": mcp.AgentInstructions,
	}
}

func cmdJob(args []string) (any, error) {
	if len(args) == 0 {
		return nil, ipc.NewError(ipc.CodeInvalidArgument, "Missing job subcommand.", "Usage: slpress job <status|list|wait> ...", false)
	}
	sub := args[0]
	rest := args[1:]
	if _, err := ensureDaemonStarted(); err != nil {
		return nil, err
	}

	switch sub {
	case "status":
		if len(rest) != 1 {
			return nil, ipc.NewError(ipc.CodeInvalidArgument, "Expected job ID.", "Usage: slpress job status <job_id> [--json]", false)
		}
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		var out ipc.JobInfo
		if _, err := ipc.CallPipe(ctx, pipeClientOpts(), ipc.OpJobStatus, ipc.JobStatusParams{JobID: rest[0]}, &out); err != nil {
			return nil, err
		}
		return out, nil

	case "wait":
		if len(rest) != 1 {
			return nil, ipc.NewError(ipc.CodeInvalidArgument, "Expected job ID.", "Usage: slpress job wait <job_id> [--json]", false)
		}
		return waitForJob(rest[0], 15*time.Minute)

	case "list":
		reordered := reorderFlagsFirst(rest, map[string]bool{
			"--site": true, "--status": true, "--limit": true,
		})
		fs := flag.NewFlagSet("job list", flag.ContinueOnError)
		fs.SetOutput(io.Discard)
		var (
			siteSlug string
			status   string
			limit    int
		)
		fs.StringVar(&siteSlug, "site", "", "Filter by site slug")
		fs.StringVar(&status, "status", "", "Filter by status (running, completed, failed)")
		fs.IntVar(&limit, "limit", 50, "Maximum jobs to return")
		if err := fs.Parse(reordered); err != nil {
			return nil, ipc.NewError(ipc.CodeInvalidArgument, err.Error(), "Usage: slpress job list [--site <slug>] [--status running|completed|failed] [--json]", false)
		}
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		var out ipc.JobListResult
		if _, err := ipc.CallPipe(ctx, pipeClientOpts(), ipc.OpJobList, ipc.JobListParams{
			SiteSlug: siteSlug,
			Status:   status,
			Limit:    limit,
		}, &out); err != nil {
			return nil, err
		}
		return out, nil

	default:
		return nil, ipc.NewError(ipc.CodeInvalidArgument, fmt.Sprintf("Unknown job subcommand %q.", sub), "Usage: slpress job <status|list|wait> ...", false)
	}
}

func waitForJob(jobID string, timeout time.Duration) (ipc.JobInfo, error) {
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		var info ipc.JobInfo
		_, err := ipc.CallPipe(ctx, pipeClientOpts(), ipc.OpJobStatus, ipc.JobStatusParams{JobID: jobID}, &info)
		cancel()
		if err != nil {
			return ipc.JobInfo{}, err
		}
		if info.Status != "running" {
			if info.Status == "failed" && info.Error != nil {
				return info, info.Error
			}
			return info, nil
		}
		time.Sleep(350 * time.Millisecond)
	}
	return ipc.JobInfo{}, ipc.NewError(ipc.CodeTimeout, fmt.Sprintf("Timed out waiting for job %s.", jobID), fmt.Sprintf("Check status with `slpress job status %s`.", jobID), true)
}

func cmdSiteRequest(args []string) (any, error) {
	reordered := reorderFlagsFirst(args, map[string]bool{
		"--method": true, "-method": true,
		"--path": true, "-path": true,
		"--body": true, "-body": true,
	})
	fs := flag.NewFlagSet("request", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	var (
		method  string
		reqPath string
		body    string
		asAdmin bool
	)
	fs.StringVar(&method, "method", "GET", "HTTP method")
	fs.StringVar(&reqPath, "path", "/", "Request path")
	fs.StringVar(&body, "body", "", "Optional request body")
	fs.BoolVar(&asAdmin, "as-admin", false, "Authenticate as site admin via internal one-time HMAC token")
	if err := fs.Parse(reordered); err != nil {
		return nil, ipc.NewError(ipc.CodeInvalidArgument, err.Error(), "Usage: slpress request <slug> [--method GET] [--path /] [--body ...] [--as-admin] [--json]", false)
	}
	pos := fs.Args()
	if len(pos) < 1 || len(pos) > 2 {
		return nil, ipc.NewError(ipc.CodeInvalidArgument, "Expected site slug (and optional path).", "Usage: slpress request <slug> [path] [--method GET] [--as-admin] [--json]", false)
	}
	slug := pos[0]
	if len(pos) == 2 && reqPath == "/" {
		reqPath = pos[1]
	}
	if err := config.ValidateSlug(slug); err != nil {
		return nil, err
	}
	if _, err := ensureDaemonStarted(); err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()
	var out ipc.SiteRequestResult
	if _, err := ipc.CallPipe(ctx, pipeClientOpts(), ipc.OpSiteRequest, ipc.SiteRequestParams{
		Slug:    slug,
		Method:  method,
		Path:    reqPath,
		Body:    body,
		AsAdmin: asAdmin,
	}, &out); err != nil {
		return nil, err
	}
	return out, nil
}

func cmdSiteDBQuery(args []string) (any, error) {
	reordered := reorderFlagsFirst(args, map[string]bool{"--limit": true, "-limit": true})
	fs := flag.NewFlagSet("db-query", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	var limit int
	fs.IntVar(&limit, "limit", 200, "Maximum rows to return (max 200)")
	if err := fs.Parse(reordered); err != nil {
		return nil, ipc.NewError(ipc.CodeInvalidArgument, err.Error(), "Usage: slpress db-query <slug> \"<SELECT ...>\" [--limit 200] [--json]", false)
	}
	pos := fs.Args()
	if len(pos) < 2 {
		return nil, ipc.NewError(ipc.CodeInvalidArgument, "Expected site slug and read-only SQL query.", "Usage: slpress db-query <slug> \"<SELECT ...>\" [--limit 200] [--json]", false)
	}
	slug := pos[0]
	sqlText := strings.Join(pos[1:], " ")
	if err := config.ValidateSlug(slug); err != nil {
		return nil, err
	}
	if _, err := ensureDaemonStarted(); err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	var out ipc.SiteDBQueryResult
	if _, err := ipc.CallPipe(ctx, pipeClientOpts(), ipc.OpSiteDBQuery, ipc.SiteDBQueryParams{
		Slug:  slug,
		SQL:   sqlText,
		Limit: limit,
	}, &out); err != nil {
		return nil, err
	}
	return out, nil
}

func cmdSiteLogin(args []string) (any, error) {
	reordered := reorderFlagsFirst(args, map[string]bool{"--user": true, "-user": true})
	fs := flag.NewFlagSet("login", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	var user string
	fs.StringVar(&user, "user", "", "WordPress username (default site admin)")
	if err := fs.Parse(reordered); err != nil {
		return nil, ipc.NewError(ipc.CodeInvalidArgument, err.Error(), "Usage: slpress login <slug> [--user admin] [--json]", false)
	}
	pos := fs.Args()
	if len(pos) != 1 {
		return nil, ipc.NewError(ipc.CodeInvalidArgument, "Expected site slug.", "Usage: slpress login <slug> [--user admin] [--json]", false)
	}
	if err := config.ValidateSlug(pos[0]); err != nil {
		return nil, err
	}
	if _, err := ensureDaemonStarted(); err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	var out ipc.SiteLoginURLResult
	if _, err := ipc.CallPipe(ctx, pipeClientOpts(), ipc.OpSiteLoginURL, ipc.SiteLoginURLParams{
		Slug: pos[0],
		User: user,
	}, &out); err != nil {
		return nil, err
	}
	return out, nil
}

func cmdSiteDBVersion(args []string) (any, error) {
	asyncMode, cleaned := extractAsyncWaitFlags(args)
	if len(cleaned) != 2 {
		return nil, ipc.NewError(ipc.CodeInvalidArgument, "Expected site slug and target DB version (11.4, 11.8, 12.3, 10.11, or sqlite).", "Usage: slpress db-version <slug> <version|sqlite> [--async|--wait] [--json]", false)
	}
	if err := config.ValidateSlug(cleaned[0]); err != nil {
		return nil, err
	}
	if _, err := ensureDaemonStarted(); err != nil {
		return nil, err
	}
	params := ipc.SiteSwitchRuntimeParams{
		Slug:      cleaned[0],
		DBVersion: cleaned[1],
		Async:     asyncMode,
	}
	if asyncMode {
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		var job ipc.JobInfo
		if _, err := ipc.CallPipe(ctx, pipeClientOpts(), ipc.OpSiteSwitchRuntime, params, &job); err != nil {
			return nil, err
		}
		return job, nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Minute)
	defer cancel()
	var out ipc.SiteSwitchRuntimeResult
	if _, err := ipc.CallPipe(ctx, pipeClientOpts(), ipc.OpSiteSwitchRuntime, params, &out); err != nil {
		return nil, err
	}
	return out, nil
}

func renderHuman2A(w io.Writer, cmd string, data any) bool {
	switch v := data.(type) {
	case ipc.JobInfo:
		fmt.Fprintf(w, "Job %s [%s] kind=%s site=%s stage=%s (%d%%)\n", v.JobID, v.Status, v.Kind, v.SiteSlug, v.Stage, v.Progress)
		if v.Error != nil {
			fmt.Fprintf(w, "  Error [%s]: %s\n", v.Error.Code, v.Error.Message)
		}
		return true
	case ipc.JobListResult:
		if v.Count == 0 {
			fmt.Fprintln(w, "No background jobs recorded.")
			return true
		}
		for _, j := range v.Jobs {
			fmt.Fprintf(w, "  %-28s %-10s %-20s %-14s %3d%% %s\n", j.JobID, j.Status, j.Kind, j.SiteSlug, j.Progress, j.Stage)
		}
		return true
	case ipc.SiteRequestResult:
		fmt.Fprintf(w, "%s %s -> %s (%dms, %d bytes, truncated=%v)\n", v.Method, v.URL, v.Status, v.LatencyMs, v.BodyBytes, v.BodyTruncated)
		if len(v.NewDebugLogLines) > 0 {
			fmt.Fprintf(w, "  New debug.log lines (%d):\n", len(v.NewDebugLogLines))
			for _, ln := range v.NewDebugLogLines {
				fmt.Fprintf(w, "    %s\n", ln)
			}
		}
		if len(v.NewPHPErrorLines) > 0 {
			fmt.Fprintf(w, "  New php-error.log lines (%d):\n", len(v.NewPHPErrorLines))
			for _, ln := range v.NewPHPErrorLines {
				fmt.Fprintf(w, "    %s\n", ln)
			}
		}
		return true
	case ipc.SiteDBQueryResult:
		fmt.Fprintf(w, "Query on %s (%s): %d row(s) in %dms (truncated=%v, redacted=%v)\n",
			v.Slug, v.DBMode, v.RowCount, v.DurationMs, v.Truncated, v.Redacted)
		if v.RedactionHint != "" {
			fmt.Fprintf(w, "  Note: %s\n", v.RedactionHint)
		}
		for _, row := range v.Rows {
			fmt.Fprintf(w, "  %v\n", row)
		}
		return true
	case ipc.SiteLoginURLResult:
		fmt.Fprintf(w, "One-time admin login URL for %s (user=%s, expires %s):\n  %s\n", v.Slug, v.UserLogin, v.ExpiresAt, v.URL)
		return true
	case ipc.SiteSwitchRuntimeResult:
		fmt.Fprintf(w, "Switched runtime for %s (%dms, snapshot=%s, restarted=%v)\n", v.Slug, v.DurationMs, v.AutoSnapshotID, v.Restarted)
		fmt.Fprintf(w, "  PHP: %s -> %s | WP: %s -> %s | DB: %s/%s -> %s/%s\n",
			v.OldPHPVersion, v.NewPHPVersion, v.OldWPVersion, v.NewWPVersion,
			v.OldDBMode, v.OldDBVersion, v.NewDBMode, v.NewDBVersion)
		for _, n := range v.Notes {
			fmt.Fprintf(w, "  Note: %s\n", n)
		}
		return true
	}
	if cmd == "agent-guide" {
		if m, ok := data.(map[string]any); ok {
			if g, ok := m["guide"].(string); ok {
				fmt.Fprintln(w, g)
				return true
			}
		}
	}
	return false
}
