//go:build windows

package main

import (
	"fmt"
	"os"
	"strings"
	"unsafe"

	"github.com/SleekEngine/sleeklocal-press/internal/tray"
	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
)

const (
	webview2ClientGUID  = `{F3017226-FE2A-4295-8BDF-00C3A9A7E4C5}`
	webview2DownloadURL = "https://developer.microsoft.com/en-us/microsoft-edge/webview2/#download-section"

	mbYesNo       = 0x00000004
	mbIconWarning = 0x00000030
	mbIconError   = 0x00000010
	mbOK          = 0x00000000
	idYes         = 6

	wmSetIcon = 0x0080
	iconSmall = 0
	iconBig   = 1

	dwmwaWindowCornerPreference = 33
	dwmwcpRound                 = 2
	hwndBroadcast               = 0xFFFF
	wmSettingChange             = 0x001A
	smtoAbortIfHung             = 0x0002
)

var (
	modUser32Desktop             = windows.NewLazySystemDLL("user32.dll")
	modShell32Desktop            = windows.NewLazySystemDLL("shell32.dll")
	modDwmapiDesktop             = windows.NewLazySystemDLL("dwmapi.dll")
	procMessageBoxW              = modUser32Desktop.NewProc("MessageBoxW")
	procShellExecuteW            = modShell32Desktop.NewProc("ShellExecuteW")
	procFindWindowDesktopW       = modUser32Desktop.NewProc("FindWindowW")
	procSendMessageDesktopW      = modUser32Desktop.NewProc("SendMessageW")
	procSendMessageTimeoutW      = modUser32Desktop.NewProc("SendMessageTimeoutW")
	procCreateIconFromResDesktop = modUser32Desktop.NewProc("CreateIconFromResourceEx")
	procDwmExtendFrameIntoClient = modDwmapiDesktop.NewProc("DwmExtendFrameIntoClientArea")
	procDwmSetWindowAttribute    = modDwmapiDesktop.NewProc("DwmSetWindowAttribute")
)

type dwmMargins struct {
	Left, Right, Top, Bottom int32
}

// DetectWebView2Version checks the official Microsoft Edge WebView2 Runtime registry keys
// (both machine-wide WOW6432Node/native and per-user HKCU) and WEBVIEW2_BROWSER_EXECUTABLE_FOLDER.
func DetectWebView2Version() (string, bool) {
	if custom := strings.TrimSpace(os.Getenv("WEBVIEW2_BROWSER_EXECUTABLE_FOLDER")); custom != "" {
		if fi, err := os.Stat(custom); err == nil && fi.IsDir() {
			return "fixed:" + custom, true
		}
	}

	type regTarget struct {
		root registry.Key
		path string
	}
	targets := []regTarget{
		{registry.LOCAL_MACHINE, `SOFTWARE\WOW6432Node\Microsoft\EdgeUpdate\Clients\` + webview2ClientGUID},
		{registry.LOCAL_MACHINE, `SOFTWARE\Microsoft\EdgeUpdate\Clients\` + webview2ClientGUID},
		{registry.CURRENT_USER, `Software\Microsoft\EdgeUpdate\Clients\` + webview2ClientGUID},
	}

	for _, t := range targets {
		k, err := registry.OpenKey(t.root, t.path, registry.QUERY_VALUE)
		if err != nil {
			continue
		}
		pv, _, err := k.GetStringValue("pv")
		_ = k.Close()
		if err == nil && HasValidWebView2Version(pv) {
			return strings.TrimSpace(pv), true
		}
	}
	return "", false
}

// HasValidWebView2Version validates that a registry `pv` string represents an installed runtime (non-empty and not 0.0.0.0).
func HasValidWebView2Version(pv string) bool {
	v := strings.TrimSpace(pv)
	if v == "" || v == "0.0.0.0" {
		return false
	}
	return true
}

// EnsureWebView2OrPrompt verifies Microsoft Edge WebView2 Runtime is installed (handles Windows 10 N/LTSC cleanly).
// Returns true if WebView2 is ready; otherwise shows a clear native dialog with a direct download link and returns false.
func EnsureWebView2OrPrompt() bool {
	if _, ok := DetectWebView2Version(); ok {
		return true
	}

	msg := "SleekLocal Press Desktop requires the Microsoft Edge WebView2 Runtime, which is not installed on this Windows machine (common on Windows 10 N / LTSC).\n\n" +
		"Note: The SleekLocal Press CLI (`slpress`) and MCP server (`slpress mcp`) work without WebView2.\n\n" +
		"Would you like to open Microsoft's official WebView2 Runtime download page now?\n\n" +
		webview2DownloadURL

	res := showMessageBox("SleekLocal — WebView2 Runtime Required", msg, mbYesNo|mbIconWarning)
	if res == idYes {
		_ = OpenExternalTarget(webview2DownloadURL)
	}
	return false
}

// ShowFatalErrorDialog displays a clean native Win32 error box when startup cannot continue.
func ShowFatalErrorDialog(title, message string) {
	_ = showMessageBox(title, message, mbOK|mbIconError)
}

func showMessageBox(title, text string, flags uint32) int {
	tPtr, _ := windows.UTF16PtrFromString(title)
	mPtr, _ := windows.UTF16PtrFromString(text)
	r1, _, _ := procMessageBoxW.Call(
		0,
		uintptr(unsafe.Pointer(mPtr)),
		uintptr(unsafe.Pointer(tPtr)),
		uintptr(flags),
	)
	return int(r1)
}

// OpenExternalTarget opens an http(s) URL or local folder path via Windows ShellExecuteW.
func OpenExternalTarget(target string) error {
	target = strings.TrimSpace(target)
	if target == "" {
		return fmt.Errorf("empty target")
	}
	verbPtr, err := windows.UTF16PtrFromString("open")
	if err != nil {
		return err
	}
	targetPtr, err := windows.UTF16PtrFromString(target)
	if err != nil {
		return err
	}
	r1, _, callErr := procShellExecuteW.Call(
		0,
		uintptr(unsafe.Pointer(verbPtr)),
		uintptr(unsafe.Pointer(targetPtr)),
		0,
		0,
		1, // SW_SHOWNORMAL
	)
	if r1 <= 32 {
		return fmt.Errorf("ShellExecuteW(%s) failed (code %d): %v", target, r1, callErr)
	}
	return nil
}

// ApplyWindowAppIcon assigns the official SleekLocal .ico frames (16px small + 48px big)
// to the Wails window titlebar and Windows taskbar button.
func ApplyWindowAppIcon(windowTitle string) {
	titlePtr, err := windows.UTF16PtrFromString(windowTitle)
	if err != nil {
		return
	}
	hwnd, _, _ := procFindWindowDesktopW.Call(0, uintptr(unsafe.Pointer(titlePtr)))
	if hwnd == 0 {
		return
	}
	createIcon := func(size int) uintptr {
		data, dim := tray.AppIconResource(size)
		if len(data) == 0 {
			return 0
		}
		hicon, _, _ := procCreateIconFromResDesktop.Call(
			uintptr(unsafe.Pointer(&data[0])),
			uintptr(len(data)),
			1,
			0x00030000,
			uintptr(dim),
			uintptr(dim),
			0,
		)
		return hicon
	}
	if hSmall := createIcon(16); hSmall != 0 {
		_, _, _ = procSendMessageDesktopW.Call(hwnd, wmSetIcon, iconSmall, hSmall)
	}
	if hBig := createIcon(48); hBig != 0 {
		_, _, _ = procSendMessageDesktopW.Call(hwnd, wmSetIcon, iconBig, hBig)
	}
}

// ApplyFramelessWindowPolish restores native Windows 10/11 DWM drop shadows and resize frames
// on a frameless Wails window and enables native rounded corners on Windows 11 (best-effort no-op on Win10).
func ApplyFramelessWindowPolish(windowTitle string) {
	titlePtr, err := windows.UTF16PtrFromString(windowTitle)
	if err != nil {
		return
	}
	hwnd, _, _ := procFindWindowDesktopW.Call(0, uintptr(unsafe.Pointer(titlePtr)))
	if hwnd == 0 {
		return
	}
	// 1px DWM client frame margin restores subtle native drop shadow without introducing a caption bar.
	m := dwmMargins{Left: 1, Right: 1, Top: 1, Bottom: 1}
	_, _, _ = procDwmExtendFrameIntoClient.Call(hwnd, uintptr(unsafe.Pointer(&m)))

	// Best-effort Windows 11 native rounded corners (DWMWA_WINDOW_CORNER_PREFERENCE = DWMWCP_ROUND).
	pref := uint32(dwmwcpRound)
	_, _, _ = procDwmSetWindowAttribute.Call(hwnd, dwmwaWindowCornerPreference, uintptr(unsafe.Pointer(&pref)), unsafe.Sizeof(pref))
}

func normalizePathEntry(p string) string {
	s := strings.TrimSpace(p)
	s = strings.Trim(s, `"`)
	for len(s) > 3 && (strings.HasSuffix(s, `\`) || strings.HasSuffix(s, `/`)) {
		s = s[:len(s)-1]
	}
	return strings.ToLower(s)
}

// IsDirInUserPath reports whether dir is present in HKCU\Environment\Path.
func IsDirInUserPath(dir string) bool {
	target := normalizePathEntry(dir)
	if target == "" {
		return false
	}
	k, err := registry.OpenKey(registry.CURRENT_USER, `Environment`, registry.QUERY_VALUE)
	if err != nil {
		return false
	}
	defer k.Close()
	raw, _, err := k.GetStringValue("Path")
	if err != nil {
		return false
	}
	for _, part := range strings.Split(raw, ";") {
		if normalizePathEntry(part) == target {
			return true
		}
	}
	return false
}

// AddDirToUserPath idempotently appends dir to HKCU\Environment\Path (zero Admin required)
// and broadcasts WM_SETTINGCHANGE so new terminals pick up `slpress` immediately.
func AddDirToUserPath(dir string) (added bool, err error) {
	dir = strings.TrimSpace(dir)
	if dir == "" {
		return false, fmt.Errorf("empty directory path")
	}
	target := normalizePathEntry(dir)
	k, _, err := registry.CreateKey(registry.CURRENT_USER, `Environment`, registry.QUERY_VALUE|registry.SET_VALUE)
	if err != nil {
		return false, fmt.Errorf("open HKCU\\Environment: %w", err)
	}
	defer k.Close()

	oldPath, _, err := k.GetStringValue("Path")
	if err != nil && err != registry.ErrNotExist {
		return false, fmt.Errorf("read user PATH: %w", err)
	}
	for _, part := range strings.Split(oldPath, ";") {
		if normalizePathEntry(part) == target {
			return false, nil
		}
	}
	newPath := dir
	if trimmed := strings.TrimRight(oldPath, ";"); trimmed != "" {
		newPath = trimmed + ";" + dir
	}
	if err := k.SetExpandStringValue("Path", newPath); err != nil {
		return false, fmt.Errorf("write user PATH: %w", err)
	}
	// Broadcast WM_SETTINGCHANGE ("Environment") so Windows Explorer and new shells refresh PATH.
	if envPtr, pErr := windows.UTF16PtrFromString("Environment"); pErr == nil {
		var result uintptr
		_, _, _ = procSendMessageTimeoutW.Call(
			hwndBroadcast,
			wmSettingChange,
			0,
			uintptr(unsafe.Pointer(envPtr)),
			smtoAbortIfHung,
			3000,
			uintptr(unsafe.Pointer(&result)),
		)
	}
	return true, nil
}
