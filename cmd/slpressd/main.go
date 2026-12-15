// Command slpressd is the single lightweight background daemon that owns state.db,
// Windows Job Objects, PHP-CGI supervisors, Caddy, shared MariaDB, and the SMTP catcher.
// CRITICAL INVARIANT: slpressd is the ONLY binary permitted to import internal/state (modernc.org/sqlite).
package main

import (
	"context"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"path/filepath"
	"runtime"
	"runtime/debug"
	"syscall"

	"github.com/SleekEngine/sleeklocal-press/internal/config"
	"github.com/SleekEngine/sleeklocal-press/internal/ipc"
	"github.com/SleekEngine/sleeklocal-press/internal/state"
)

var Version = "0.1.0"

func main() {
	// Zero-risk Go runtime memory dieting for the background daemon (< 25 MB idle budget).
	debug.SetGCPercent(50)
	debug.SetMemoryLimit(16 << 20)

	args := os.Args[1:]
	if len(args) > 0 && args[0] == "serve" {
		os.Exit(runServe(args[1:]))
	}

	var (
		jsonOut  bool
		initDB   bool
		showVer  bool
		trayMode bool
	)
	fs := flag.NewFlagSet("slpressd", flag.ExitOnError)
	fs.BoolVar(&jsonOut, "json", false, "Emit schema-1 JSON output")
	fs.BoolVar(&initDB, "init-db", false, "Initialize and verify <SLPRESS_HOME>\\state.db then exit")
	fs.BoolVar(&showVer, "version", false, "Show slpressd version")
	fs.BoolVar(&trayMode, "tray", false, "Host the lightweight pure-Go Windows System Tray icon")
	_ = fs.Parse(args)

	if showVer {
		info := map[string]any{
			"binary":  "slpressd",
			"version": Version,
			"go":      runtime.Version(),
			"os":      runtime.GOOS,
			"arch":    runtime.GOARCH,
		}
		if jsonOut {
			_ = ipc.WriteJSON(os.Stdout, info)
		} else {
			fmt.Printf("slpressd %s (%s %s/%s)\n", Version, runtime.Version(), runtime.GOOS, runtime.GOARCH)
		}
		return
	}

	if initDB {
		os.Exit(runInitDB(jsonOut))
	}

	// Default invocation (no subcommand) starts the daemon server.
	var serveArgs []string
	if trayMode {
		serveArgs = []string{"--tray"}
	}
	os.Exit(runServe(serveArgs))
}

func runServe(args []string) int {
	var trayMode bool
	sfs := flag.NewFlagSet("slpressd serve", flag.ContinueOnError)
	sfs.BoolVar(&trayMode, "tray", false, "Host the lightweight pure-Go Windows System Tray icon")
	_ = sfs.Parse(args)
	res, err := config.ResolveHome()
	if err != nil {
		apiErr := ipc.AsAPIError(err)
		fmt.Fprintf(os.Stderr, "Error [%s]: %s\nHint: %s\n", apiErr.Code, apiErr.Message, apiErr.Hint)
		return 1
	}

	// Canonicalize SLPRESS_HOME via GetFinalPathNameByHandle and acquire BOTH
	// a non-blocking exclusive <home>\slpressd.lock (LockFileEx) AND the canonicalized Named Mutex
	// BEFORE opening state.db, clearing tmp/, calling FailStaleRunningJobs, or binding SMTP/Caddy.
	// If another slpressd already owns this SLPRESS_HOME (even via junction or \\?\ alias), exit immediately.
	instanceLock, acquired, mErr := acquireDaemonLock(res.Home)
	if mErr != nil {
		fmt.Fprintf(os.Stderr, "Error acquiring slpressd single-instance lock: %v\n", mErr)
		return 1
	}
	if !acquired {
		return 0
	}
	defer instanceLock.Release()

	// Use the canonicalized normal DOS path so downstream tools (SQLite, MariaDB, Caddy) never receive \\?\ prefixes.
	res.Home = canonicalizeHomePath(res.Home)
	// Preserve original casing if the path exists and wasn't \\?\, by calling getFinalPathForDir directly.
	if fp, ok := getFinalPathForDir(res.Home); ok {
		res.Home = filepath.Clean(stripExtendedPrefix(fp))
	}

	paths := config.NewPaths(res.Home)
	if err := paths.EnsureDirs(); err != nil {
		fmt.Fprintf(os.Stderr, "Error creating SleekLocal dirs: %v\n", err)
		return 1
	}

	globalCfg, err := config.LoadOrCreateGlobalConfig(paths.ConfigFile)
	if err != nil {
		fmt.Fprintf(os.Stderr, "Error loading config.toml: %v\n", err)
		return 1
	}

	store, err := state.Open(paths.StateDB)
	if err != nil {
		fmt.Fprintf(os.Stderr, "Error opening state.db: %v\n", err)
		return 1
	}
	defer store.Close()

	srv, err := newDaemonServer(res, paths, globalCfg, store, trayMode)
	if err != nil {
		fmt.Fprintf(os.Stderr, "Error starting slpressd server: %v\n", err)
		return 1
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	if err := srv.Run(ctx); err != nil {
		fmt.Fprintf(os.Stderr, "slpressd stopped with error: %v\n", err)
		return 1
	}
	return 0
}

func runInitDB(jsonOut bool) int {
	res, err := config.ResolveHome()
	if err != nil {
		apiErr := ipc.AsAPIError(err)
		if jsonOut {
			_ = ipc.WriteErrorJSON(os.Stdout, apiErr)
		} else {
			fmt.Fprintf(os.Stderr, "Error [%s]: %s\nHint: %s\n", apiErr.Code, apiErr.Message, apiErr.Hint)
		}
		return 1
	}

	paths := config.NewPaths(res.Home)
	if err := paths.EnsureDirs(); err != nil {
		apiErr := ipc.AsAPIError(err)
		if jsonOut {
			_ = ipc.WriteErrorJSON(os.Stdout, apiErr)
		} else {
			fmt.Fprintf(os.Stderr, "Error: %v\n", err)
		}
		return 1
	}

	store, err := state.Open(paths.StateDB)
	if err != nil {
		apiErr := ipc.AsAPIError(err)
		if jsonOut {
			_ = ipc.WriteErrorJSON(os.Stdout, apiErr)
		} else {
			fmt.Fprintf(os.Stderr, "Error opening state.db: %v\n", err)
		}
		return 1
	}
	defer store.Close()

	schemaVer, err := store.SchemaVersion(context.Background())
	if err != nil {
		apiErr := ipc.AsAPIError(err)
		if jsonOut {
			_ = ipc.WriteErrorJSON(os.Stdout, apiErr)
		} else {
			fmt.Fprintf(os.Stderr, "Error reading state.db schema: %v\n", err)
		}
		return 1
	}

	payload := map[string]any{
		"binary":         "slpressd",
		"version":        Version,
		"home":           res.Home,
		"home_source":    res.Source,
		"state_db":       paths.StateDB,
		"schema_version": schemaVer,
		"init_db":        true,
	}
	if jsonOut {
		_ = ipc.WriteJSON(os.Stdout, payload)
	} else {
		fmt.Printf("slpressd %s ready (home=%s, state_db=%s, schema=%s)\n", Version, res.Home, paths.StateDB, schemaVer)
	}
	return 0
}
