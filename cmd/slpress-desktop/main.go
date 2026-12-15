//go:build windows

package main

import (
	"embed"
	"flag"
	"fmt"
	"os"
	"runtime/debug"
	"time"

	"github.com/SleekEngine/sleeklocal-press/internal/config"
	"github.com/SleekEngine/sleeklocal-press/internal/ipc"
	"github.com/wailsapp/wails/v2"
	"github.com/wailsapp/wails/v2/pkg/options"
	"github.com/wailsapp/wails/v2/pkg/options/assetserver"
	wailswindows "github.com/wailsapp/wails/v2/pkg/options/windows"
)

//go:embed all:frontend/dist
var assets embed.FS

func main() {
	startedAt := time.Now()
	// Keep Go runtime overhead minimal alongside WebView2.
	debug.SetGCPercent(50)

	var (
		benchReadyFile string
		initialView    string
		themeOverride  string
	)
	fs := flag.NewFlagSet("slpress-desktop", flag.ContinueOnError)
	fs.StringVar(&benchReadyFile, "bench-ready-file", "", "Optional path to write DOM-ready launch telemetry JSON")
	fs.StringVar(&initialView, "view", "", "Optional initial view deep-link (sites, mcp, tools, detail:<slug>[:<tab>])")
	fs.StringVar(&themeOverride, "theme", "", "Optional startup theme preview override (system, light, dark)")
	_ = fs.Parse(os.Args[1:])

	// 1. Pre-flight check for Microsoft Edge WebView2 Runtime (clean prompt on Windows 10 N/LTSC).
	if !EnsureWebView2OrPrompt() {
		os.Exit(1)
	}

	// 2. Resolve SLPRESS_HOME via fixed pointer file %LOCALAPPDATA%\SleekLocal\Press\home.toml.
	homeRes, err := config.ResolveHome()
	if err != nil {
		apiErr := ipc.AsAPIError(err)
		ShowFatalErrorDialog(
			"SleekLocal Press - Initialization Required",
			fmt.Sprintf("%s\n\n%s", apiErr.Message, apiErr.Hint),
		)
		os.Exit(1)
	}

	paths := config.NewPaths(homeRes.Home)
	if err := os.MkdirAll(paths.WebViewDir, 0o700); err != nil {
		ShowFatalErrorDialog(
			"SleekLocal Press - Storage Error",
			fmt.Sprintf("Could not create WebView2 data directory %s:\n%v", paths.WebViewDir, err),
		)
		os.Exit(1)
	}

	// Anchor WebView2 user data strictly inside <SLPRESS_HOME>\services\webview (zero C:\Users\...\EBWebView writes).
	_ = os.Setenv("WEBVIEW2_USER_DATA_FOLDER", paths.WebViewDir)
	if os.Getenv("WEBVIEW2_ADDITIONAL_BROWSER_ARGUMENTS") == "" {
		// Measured on Windows 10 i3-4160T: saves ~18 MB Private RAM and ~355 ms warm launch time with zero visual regression.
		_ = os.Setenv("WEBVIEW2_ADDITIONAL_BROWSER_ARGUMENTS", "--disable-gpu --disable-software-rasterizer --disable-extensions --disable-sync --disable-background-networking --disable-component-update --disable-features=msSmartScreenProtection,Translate,OptimizationHints,MediaRouter --renderer-process-limit=1")
	}
	_ = os.Setenv("TEMP", paths.TmpDir)
	_ = os.Setenv("TMP", paths.TmpDir)

	// 3. Read persisted theme preference from config.toml to configure native titlebar & prevent startup flash.
	initialTheme := "system"
	if cfg, cfgErr := config.LoadOrCreateGlobalConfig(paths.ConfigFile); cfgErr == nil {
		if norm, ok := config.NormalizeTheme(cfg.Theme); ok {
			initialTheme = norm
		}
	}
	if norm, ok := config.NormalizeTheme(themeOverride); ok && themeOverride != "" {
		initialTheme = norm
	}

	winTheme := wailswindows.SystemDefault
	bgColour := &options.RGBA{R: 247, G: 248, B: 250, A: 255}
	switch initialTheme {
	case "light":
		winTheme = wailswindows.Light
		bgColour = &options.RGBA{R: 247, G: 248, B: 250, A: 255}
	case "dark":
		winTheme = wailswindows.Dark
		bgColour = &options.RGBA{R: 6, G: 11, B: 18, A: 255}
	}

	// 4. Ensure slpressd --tray is running in the background without blocking window creation.
	go func() {
		_ = ensureDaemonRunning(paths.Home)
	}()

	app := NewApp(homeRes, paths, startedAt, benchReadyFile, initialView, initialTheme)

	err = wails.Run(&options.App{
		Title:             "SleekLocal Press",
		Width:             1240,
		Height:            790,
		MinWidth:          960,
		MinHeight:         620,
		Frameless:         true,
		DisableResize:     false,
		HideWindowOnClose: false, // Closing the window MUST exit slpress-desktop.exe completely -> 0 MB WebView2 RAM idle.
		BackgroundColour:  bgColour,
		AssetServer: &assetserver.Options{
			Assets: assets,
		},
		OnStartup:  app.startup,
		OnDomReady: app.domReady,
		Bind: []any{
			app,
		},
		Windows: &wailswindows.Options{
			WebviewIsTransparent: false,
			WindowIsTranslucent:  false,
			DisableWindowIcon:    false,
			WebviewUserDataPath:  paths.WebViewDir,
			Theme:                winTheme,
		},
	})
	if err != nil {
		ShowFatalErrorDialog("SleekLocal Press Desktop Error", err.Error())
		os.Exit(1)
	}
}
