//go:build windows

package domains

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

const (
	seeMaskNoCloseProcess = 0x00000040
	seeMaskNoAsync        = 0x00000100
	seeMaskFlagNoUI       = 0x00000400
	swHide                = 0
)

var (
	shell32DLL         = windows.NewLazySystemDLL("shell32.dll")
	procShellExecuteEx = shell32DLL.NewProc("ShellExecuteExW")

	// ErrUACCancelled indicates the user dismissed or declined the Windows UAC elevation prompt (ERROR_CANCELLED).
	ErrUACCancelled = errors.New("windows UAC elevation was cancelled by the user")
	// ErrElevationTimeout indicates the context deadline expired while waiting for the elevated child process.
	// Note: timing out does not terminate the elevated child process; callers must re-verify post-conditions.
	ErrElevationTimeout = errors.New("timed out waiting for elevated process; the elevated operation may still be running")
	// ErrElevationNoProcessHandle indicates ShellExecuteExW returned success without an inspectable process handle.
	ErrElevationNoProcessHandle = errors.New("elevated process launched without a trackable process handle; cannot confirm completion")
)

// ElevationExitError reports a non-zero exit status from an elevated child process.
type ElevationExitError struct {
	Exe      string
	ExitCode uint32
}

func (e *ElevationExitError) Error() string {
	return fmt.Sprintf("elevated process %s exited with code %d", filepath.Base(e.Exe), e.ExitCode)
}

// shellExecuteInfoW matches Win32 SHELLEXECUTEINFOW on Windows (amd64/arm64/386).
type shellExecuteInfoW struct {
	cbSize         uint32
	fMask          uint32
	hwnd           uintptr
	lpVerb         *uint16
	lpFile         *uint16
	lpParameters   *uint16
	lpDirectory    *uint16
	nShow          int32
	hInstApp       uintptr
	lpIDList       uintptr
	lpClass        *uint16
	hkeyClass      uintptr
	dwHotKey       uint32
	hIconOrMonitor uintptr
	hProcess       windows.Handle
}

// JoinWindowsArgs safely formats arguments for Win32 CommandLineToArgvW / Go os.Args
// without passing through PowerShell or cmd.exe.
func JoinWindowsArgs(args []string) (string, error) {
	if len(args) == 0 {
		return "", nil
	}
	escaped := make([]string, len(args))
	for i, a := range args {
		if strings.ContainsAny(a, "\x00\r\n") {
			return "", fmt.Errorf("invalid control character in Windows argument %d", i)
		}
		escaped[i] = syscall.EscapeArg(a)
	}
	return strings.Join(escaped, " "), nil
}

// runElevatedProcess executes exe with args under Windows UAC ("runas") using ShellExecuteExW.
// It explicitly distinguishes UAC cancellation, missing process handles, context timeout/cancellation,
// and non-zero exit codes.
var runElevatedProcess = defaultRunElevatedProcess

// defaultElevatedChildTimeout bounds how long we wait for the elevated child process AFTER
// ShellExecuteExW returns a process handle (independent of how long the user spent on the UAC prompt).
var (
	defaultElevatedChildTimeout = 45 * time.Second
	shellExecuteExFn            = func(sei *shellExecuteInfoW) (bool, error) {
		r1, _, lastErr := procShellExecuteEx.Call(uintptr(unsafe.Pointer(sei)))
		if r1 == 0 {
			return false, lastErr
		}
		return true, nil
	}
)

func defaultRunElevatedProcess(ctx context.Context, exe string, args []string) error {
	if err := ctx.Err(); err != nil {
		return fmt.Errorf("%w: %v", ErrElevationTimeout, err)
	}
	if strings.TrimSpace(exe) == "" || strings.ContainsAny(exe, "\x00\r\n") {
		return fmt.Errorf("invalid executable path for elevation")
	}
	params, err := JoinWindowsArgs(args)
	if err != nil {
		return err
	}

	verbPtr, err := windows.UTF16PtrFromString("runas")
	if err != nil {
		return err
	}
	filePtr, err := windows.UTF16PtrFromString(exe)
	if err != nil {
		return err
	}
	var paramsPtr *uint16
	if params != "" {
		paramsPtr, err = windows.UTF16PtrFromString(params)
		if err != nil {
			return err
		}
	}

	sei := shellExecuteInfoW{
		cbSize:       uint32(unsafe.Sizeof(shellExecuteInfoW{})),
		fMask:        seeMaskNoCloseProcess | seeMaskNoAsync | seeMaskFlagNoUI,
		lpVerb:       verbPtr,
		lpFile:       filePtr,
		lpParameters: paramsPtr,
		nShow:        swHide,
	}

	ok, lastErr := shellExecuteExFn(&sei)
	if !ok {
		if errors.Is(lastErr, windows.ERROR_CANCELLED) {
			return ErrUACCancelled
		}
		return fmt.Errorf("ShellExecuteExW(%s) failed: %w", filepath.Base(exe), lastErr)
	}

	if sei.hProcess == 0 {
		return ErrElevationNoProcessHandle
	}
	defer windows.CloseHandle(sei.hProcess)

	// Once ShellExecuteExW succeeds and returns sei.hProcess, the user has already approved UAC
	// and the elevated child is actively executing. Wait with a fresh post-UAC child execution
	// deadline rather than failing immediately if the pre-UAC ctx expired while the prompt was open.
	childTimeout := defaultElevatedChildTimeout
	if childTimeout <= 0 {
		childTimeout = 45 * time.Second
	}
	childDeadline := time.Now().Add(childTimeout)
	const pollSliceMs = 100
	for {
		waitRes, waitErr := windows.WaitForSingleObject(sei.hProcess, pollSliceMs)
		switch waitRes {
		case windows.WAIT_OBJECT_0:
			var exitCode uint32
			if err := windows.GetExitCodeProcess(sei.hProcess, &exitCode); err != nil {
				return fmt.Errorf("read elevated process exit code: %w", err)
			}
			if exitCode != 0 {
				return &ElevationExitError{Exe: exe, ExitCode: exitCode}
			}
			return nil
		case uint32(windows.WAIT_TIMEOUT):
			if time.Now().After(childDeadline) {
				return fmt.Errorf("%w: elevated child did not exit within %s", ErrElevationTimeout, childTimeout)
			}
			continue
		default:
			if waitErr != nil {
				return fmt.Errorf("wait for elevated process failed: %w", waitErr)
			}
			return fmt.Errorf("wait for elevated process returned unexpected status 0x%x", waitRes)
		}
	}
}

// findSiblingSleekExe locates `slpress.exe` next to the current executable (slpress.exe, slpressd.exe, or slpress-desktop.exe).
var findSiblingSleekExe = defaultFindSiblingSleekExe

func defaultFindSiblingSleekExe() string {
	self, err := os.Executable()
	if err != nil || strings.TrimSpace(self) == "" {
		return ""
	}
	if strings.EqualFold(filepath.Base(self), "slpress.exe") {
		return self
	}
	candidate := filepath.Join(filepath.Dir(self), "slpress.exe")
	if fi, err := os.Stat(candidate); err == nil && !fi.IsDir() {
		return candidate
	}
	return ""
}

// ExecuteElevatedNetHelper executes the tightly restricted `_elevate-net` operations inside an
// already-elevated `slpress.exe` process. It accepts ONLY:
//   - hostsAdd / hostsRemove (validated `<slug>.(test|local)` targeting hardcoded Windows hosts file)
//   - hostsClean (removes ONLY `# BEGIN SleekLocal Press`..`# END SleekLocal Press` from hardcoded Windows hosts file)
//   - trustCAHome + expectedThumbprint (re-validates canonical `<home>\services\caddy\data\pki\authorities\local\root.crt` X.509 & thumbprint)
//   - untrustCAThumbprint (strictly validated 40-char hex SHA-1 thumbprint)
type ElevateNetOptions struct {
	HostsAdd            string
	HostsRemove         string
	HostsClean          bool
	TrustCAHome         string
	ExpectedThumbprint  string
	UntrustCAThumbprint string
	// hostsPathOverride is unexported and used only in package unit tests; production always uses DefaultWindowsHostsPath.
	hostsPathOverride string
}

func ExecuteElevatedNetHelper(ctx context.Context, opts ElevateNetOptions) error {
	hostsActionCount := 0
	if strings.TrimSpace(opts.HostsAdd) != "" {
		hostsActionCount++
	}
	if strings.TrimSpace(opts.HostsRemove) != "" {
		hostsActionCount++
	}
	if opts.HostsClean {
		hostsActionCount++
	}
	if hostsActionCount > 1 {
		return fmt.Errorf("only one hosts operation may be specified")
	}

	hasTrust := strings.TrimSpace(opts.TrustCAHome) != "" || strings.TrimSpace(opts.ExpectedThumbprint) != ""
	hasUntrust := strings.TrimSpace(opts.UntrustCAThumbprint) != ""
	if hasTrust && hasUntrust {
		return fmt.Errorf("cannot combine trust-ca and untrust-ca in one invocation")
	}
	if hostsActionCount == 0 && !hasTrust && !hasUntrust {
		return fmt.Errorf("no elevated network action specified")
	}

	hostsPath := DefaultWindowsHostsPath
	if opts.hostsPathOverride != "" {
		hostsPath = opts.hostsPathOverride
	}

	if opts.HostsAdd != "" {
		dom, err := ValidateManagedDomain(opts.HostsAdd)
		if err != nil {
			return err
		}
		if err := UpdateHostsEntry(hostsPath, dom, true, "", false); err != nil {
			return err
		}
	} else if opts.HostsRemove != "" {
		dom, err := ValidateManagedDomain(opts.HostsRemove)
		if err != nil {
			return err
		}
		if err := UpdateHostsEntry(hostsPath, dom, false, "", false); err != nil {
			return err
		}
	} else if opts.HostsClean {
		if _, err := RemoveAllManagedHosts(hostsPath, "", false); err != nil {
			return err
		}
	}

	if hasTrust {
		home := strings.TrimSpace(opts.TrustCAHome)
		wantThumb := strings.ToLower(strings.TrimSpace(opts.ExpectedThumbprint))
		if home == "" || !IsValidSHA1Thumbprint(wantThumb) {
			return fmt.Errorf("trust-ca requires a valid SleekLocal home path and 40-char hex thumbprint")
		}
		paths := configPathsForElevation(home)
		validated, err := ValidateLocalCACert(paths, LocalCARootCertPath(paths), time.Now())
		if err != nil {
			return fmt.Errorf("CA certificate re-validation failed: %w", err)
		}
		if !strings.EqualFold(validated.Thumbprint, wantThumb) {
			return fmt.Errorf("CA certificate thumbprint mismatch: expected %s, got %s", wantThumb, validated.Thumbprint)
		}
		if err := certStoreOps.AddDER(ctx, StoreLocalMachine, validated.RawDER); err != nil {
			return fmt.Errorf("import local Root CA into LocalMachine\\Root: %w", err)
		}
	}

	if hasUntrust {
		thumb := strings.ToLower(strings.TrimSpace(opts.UntrustCAThumbprint))
		if !IsValidSHA1Thumbprint(thumb) {
			return fmt.Errorf("invalid SHA-1 thumbprint %q", opts.UntrustCAThumbprint)
		}
		if err := certStoreOps.Delete(ctx, StoreLocalMachine, thumb); err != nil {
			return fmt.Errorf("remove Root CA %s from LocalMachine\\Root: %w", thumb, err)
		}
	}

	return nil
}
