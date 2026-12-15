//go:build windows

package tray

import (
	"fmt"
	"runtime"
	"sync"
	"testing"
	"unsafe"

	"golang.org/x/sys/windows"
)

const (
	mbOK              = 0x00000000
	mbIconInformation = 0x00000040
	mbSetForeground   = 0x00010000
	mbTopmost         = 0x00040000
)

var (
	procMessageBoxW        = modUser32.NewProc("MessageBoxW")
	procMessageBoxTimeoutW = modUser32.NewProc("MessageBoxTimeoutW")

	challengeHookMu sync.Mutex
	challengeHook   func(slug, code, expiresAt string)
)

// SetProtectChallengeTestHook installs a test-only callback used instead of a native Win32 dialog
// during `go test` runs. Ignored outside `testing.Testing()`.
func SetProtectChallengeTestHook(fn func(slug, code, expiresAt string)) {
	if !testing.Testing() {
		return
	}
	challengeHookMu.Lock()
	challengeHook = fn
	challengeHookMu.Unlock()
}

// ShowProtectChallengeOutOfBand displays the 6-character protected-site unlock code
// strictly out-of-band in a non-blocking native Win32 dialog owned by slpressd so automated
// Named Pipe callers can never read the challenge code from the RPC reply.
func ShowProtectChallengeOutOfBand(slug, code, expiresAt string) string {
	if testing.Testing() {
		challengeHookMu.Lock()
		fn := challengeHook
		challengeHookMu.Unlock()
		if fn != nil {
			fn(slug, code, expiresAt)
		}
		return "test_hook"
	}

	title := "SleekLocal Press - Protected Site Unlock Code"
	body := fmt.Sprintf(
		"Site: %s\r\n\r\nOne-time 6-character confirmation code:\r\n\r\n        %s\r\n\r\n"+
			"Type this code in SleekLocal Press Desktop or your interactive terminal to disable site protection.\r\n"+
			"This code expires in 60 seconds and is never returned over IPC.",
		slug, code,
	)

	go func() {
		runtime.LockOSThread()
		defer runtime.UnlockOSThread()

		titlePtr, err1 := windows.UTF16PtrFromString(title)
		bodyPtr, err2 := windows.UTF16PtrFromString(body)
		if err1 != nil || err2 != nil {
			return
		}
		flags := uintptr(mbOK | mbIconInformation | mbSetForeground | mbTopmost)
		if procMessageBoxTimeoutW.Find() == nil {
			// Auto-dismiss after 65 seconds if the user does not click OK.
			_, _, _ = procMessageBoxTimeoutW.Call(
				0,
				uintptr(unsafe.Pointer(bodyPtr)),
				uintptr(unsafe.Pointer(titlePtr)),
				flags,
				0,
				uintptr(65000),
			)
			return
		}
		_, _, _ = procMessageBoxW.Call(
			0,
			uintptr(unsafe.Pointer(bodyPtr)),
			uintptr(unsafe.Pointer(titlePtr)),
			flags,
		)
	}()

	return "windows_dialog"
}
