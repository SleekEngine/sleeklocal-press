//go:build windows

package ipc

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"path/filepath"
	"strings"
	"sync"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

const (
	pipeRejectRemoteClients = 0x00000008
	maxPipeMessageBytes     = 4 * 1024 * 1024 // 4 MiB hard cap
	pipeBufferSize          = 64 * 1024
)

var (
	modKernel32                     = windows.NewLazySystemDLL("kernel32.dll")
	procGetNamedPipeServerProcessId = modKernel32.NewProc("GetNamedPipeServerProcessId")
	procGetNamedPipeClientProcessId = modKernel32.NewProc("GetNamedPipeClientProcessId")
	procWaitNamedPipeW              = modKernel32.NewProc("WaitNamedPipeW")
)

// Handler handles one validated, typed RPC request over the Named Pipe.
type Handler func(ctx context.Context, callerPID uint32, req RPCRequest) (any, error)

// PipeServer listens on a user-only DACL Windows Named Pipe and dispatches fixed typed RPCs.
type PipeServer struct {
	pipeName      string
	handler       Handler
	stopEvent     windows.Handle
	firstHandle   windows.Handle
	sa            *windows.SecurityAttributes
	pipeNameUTF16 *uint16
	closeOnce     sync.Once
	wg            sync.WaitGroup
}

// NewPipeServer constructs a hardened Windows Named Pipe server.
func NewPipeServer(pipeName string, handler Handler) (*PipeServer, error) {
	if pipeName == "" {
		pipeName = DefaultPipeName
	}
	ev, err := windows.CreateEvent(nil, 1, 0, nil) // manual-reset, initially non-signaled
	if err != nil {
		return nil, fmt.Errorf("create pipe stop event: %w", err)
	}
	return &PipeServer{
		pipeName:  pipeName,
		handler:   handler,
		stopEvent: ev,
	}, nil
}

// CurrentUserSIDString returns the SID string (e.g. "S-1-5-21-...") of the current process user.
func CurrentUserSIDString() (string, error) {
	tok, err := windows.OpenCurrentProcessToken()
	if err != nil {
		return "", fmt.Errorf("open current process token: %w", err)
	}
	defer tok.Close()
	tu, err := tok.GetTokenUser()
	if err != nil {
		return "", fmt.Errorf("get token user: %w", err)
	}
	return tu.User.Sid.String(), nil
}

// UserOnlyPipeSDDL returns the SDDL string granting GENERIC_ALL strictly to the current user (protected DACL).
func UserOnlyPipeSDDL() (string, error) {
	sidStr, err := CurrentUserSIDString()
	if err != nil {
		return "", err
	}
	// D:P = Protected DACL (no inherited ACEs), (A;;GA;;;<userSID>) = Allow Generic All to current user ONLY.
	return fmt.Sprintf("D:P(A;;GA;;;%s)", sidStr), nil
}

func buildUserOnlySecurityAttributes() (*windows.SecurityAttributes, error) {
	sddl, err := UserOnlyPipeSDDL()
	if err != nil {
		return nil, err
	}
	sd, err := windows.SecurityDescriptorFromString(sddl)
	if err != nil {
		return nil, fmt.Errorf("build user-only security descriptor (%s): %w", sddl, err)
	}
	return &windows.SecurityAttributes{
		Length:             uint32(unsafe.Sizeof(windows.SecurityAttributes{})),
		SecurityDescriptor: sd,
		InheritHandle:      0,
	}, nil
}

// Bind creates the initial Named Pipe instance with FILE_FLAG_FIRST_PIPE_INSTANCE
// before the daemon performs any destructive startup housekeeping (like clearing tmp/ or
// marking stale jobs failed). Calling Bind() is idempotent and optional (Serve calls it if needed).
func (s *PipeServer) Bind() error {
	if s.firstHandle != 0 {
		return nil
	}
	sa, err := buildUserOnlySecurityAttributes()
	if err != nil {
		return err
	}
	pipeNameUTF16, err := windows.UTF16PtrFromString(s.pipeName)
	if err != nil {
		return fmt.Errorf("encode pipe name: %w", err)
	}
	openMode := uint32(windows.PIPE_ACCESS_DUPLEX | windows.FILE_FLAG_OVERLAPPED | windows.FILE_FLAG_FIRST_PIPE_INSTANCE)
	pipeMode := uint32(windows.PIPE_TYPE_BYTE | windows.PIPE_READMODE_BYTE | windows.PIPE_WAIT | pipeRejectRemoteClients)
	h, err := windows.CreateNamedPipe(
		pipeNameUTF16,
		openMode,
		pipeMode,
		windows.PIPE_UNLIMITED_INSTANCES,
		pipeBufferSize,
		pipeBufferSize,
		5000,
		sa,
	)
	if err != nil {
		return fmt.Errorf("create named pipe %s (is another slpressd already running?): %w", s.pipeName, err)
	}
	s.sa = sa
	s.pipeNameUTF16 = pipeNameUTF16
	s.firstHandle = h
	return nil
}

// Serve accepts client connections until ctx is canceled or Close() is called.
// The ready channel (if non-nil) is closed immediately after the first pipe instance is created.
func (s *PipeServer) Serve(ctx context.Context, ready chan<- struct{}) error {
	if err := s.Bind(); err != nil {
		return err
	}
	sa := s.sa
	pipeNameUTF16 := s.pipeNameUTF16

	go func() {
		<-ctx.Done()
		_ = windows.SetEvent(s.stopEvent)
	}()

	signaledReady := false
	firstInstance := true

	for {
		if ctx.Err() != nil {
			break
		}

		var h windows.Handle
		if firstInstance && s.firstHandle != 0 {
			h = s.firstHandle
			s.firstHandle = 0
		} else {
			openMode := uint32(windows.PIPE_ACCESS_DUPLEX | windows.FILE_FLAG_OVERLAPPED)
			if firstInstance {
				openMode |= windows.FILE_FLAG_FIRST_PIPE_INSTANCE
			}
			pipeMode := uint32(windows.PIPE_TYPE_BYTE | windows.PIPE_READMODE_BYTE | windows.PIPE_WAIT | pipeRejectRemoteClients)

			var err error
			h, err = windows.CreateNamedPipe(
				pipeNameUTF16,
				openMode,
				pipeMode,
				windows.PIPE_UNLIMITED_INSTANCES,
				pipeBufferSize,
				pipeBufferSize,
				5000,
				sa,
			)
			if err != nil {
				if firstInstance {
					return fmt.Errorf("create named pipe %s (is another slpressd already running?): %w", s.pipeName, err)
				}
				// Transient error after first instance; stop if closing.
				if isSignaled(s.stopEvent) || ctx.Err() != nil {
					break
				}
				time.Sleep(50 * time.Millisecond)
				continue
			}
		}
		firstInstance = false
		if !signaledReady && ready != nil {
			close(ready)
			signaledReady = true
		}

		connected, err := waitForPipeClient(h, s.stopEvent)
		if err != nil || !connected {
			_ = windows.CloseHandle(h)
			if isSignaled(s.stopEvent) || ctx.Err() != nil {
				break
			}
			continue
		}

		s.wg.Add(1)
		go func(conn windows.Handle) {
			defer s.wg.Done()
			defer func() {
				_ = windows.FlushFileBuffers(conn)
				_ = windows.DisconnectNamedPipe(conn)
				_ = windows.CloseHandle(conn)
			}()
			s.handleConn(ctx, conn)
		}(h)
	}

	s.wg.Wait()
	return nil
}

// Close stops accepting new pipe connections and waits for active handlers.
func (s *PipeServer) Close() {
	s.closeOnce.Do(func() {
		if s.stopEvent != 0 {
			_ = windows.SetEvent(s.stopEvent)
		}
	})
}

// Destroy releases the stop event handle and any unconsumed first pipe instance after Serve returns.
func (s *PipeServer) Destroy() {
	s.Close()
	if s.firstHandle != 0 {
		_ = windows.CloseHandle(s.firstHandle)
		s.firstHandle = 0
	}
	if s.stopEvent != 0 {
		_ = windows.CloseHandle(s.stopEvent)
		s.stopEvent = 0
	}
}

// TimeoutForOp returns an operation-appropriate deadline so heavy synchronous commands
// (like large `wp db import`, `search-replace`, or cold `site.create`) are not killed at 2 minutes,
// while routine operations remain snappy.
func TimeoutForOp(op string) time.Duration {
	switch op {
	case OpSiteWP,
		OpSiteCreate,
		OpSiteClone,
		OpSitePort,
		OpSiteDomain,
		OpSnapshotSave,
		OpSnapshotRestore,
		OpSitePHP,
		OpSiteCoreVersion,
		OpSiteCoreUpdate,
		OpSiteSwitchRuntime,
		OpSiteImportLocalWP,
		OpSiteExport,
		OpSiteImport,
		OpBlueprintSave,
		OpSiteShare,
		OpRuntimesInstall,
		OpSystemUpdateStage:
		return 10 * time.Minute
	default:
		return 2 * time.Minute
	}
}

func (s *PipeServer) handleConn(ctx context.Context, conn windows.Handle) {
	readCtx, readCancel := context.WithTimeout(ctx, 15*time.Second)
	callerPID, _ := getNamedPipeClientProcessId(conn)

	rawReq, err := readFramedMessage(readCtx, conn)
	readCancel()
	if err != nil {
		return
	}

	var req RPCRequest
	if err := json.Unmarshal(rawReq, &req); err != nil {
		wCtx, wCancel := context.WithTimeout(ctx, 10*time.Second)
		defer wCancel()
		resp := RPCResponse{
			OK:    false,
			Error: NewError(CodeInvalidArgument, fmt.Sprintf("Malformed RPC request: %v", err), "Use the official sleek CLI or MCP client.", false),
		}
		_ = writeRPCResponse(wCtx, conn, resp)
		return
	}

	if !IsAllowedOp(req.Op) {
		wCtx, wCancel := context.WithTimeout(ctx, 10*time.Second)
		defer wCancel()
		resp := RPCResponse{
			OK:    false,
			Error: NewError(CodeInvalidArgument, fmt.Sprintf("RPC operation %q is not permitted.", req.Op), "Only fixed typed SleekLocal operations are accepted over IPC.", false),
		}
		_ = writeRPCResponse(wCtx, conn, resp)
		return
	}

	reqCtx, cancel := context.WithTimeout(ctx, TimeoutForOp(req.Op))
	defer cancel()

	data, callErr := s.handler(reqCtx, callerPID, req)
	var resp RPCResponse
	if callErr != nil {
		resp = RPCResponse{
			OK:    false,
			Error: AsAPIError(callErr),
		}
	} else {
		var rawData json.RawMessage
		if data != nil {
			b, mErr := json.Marshal(data)
			if mErr != nil {
				resp = RPCResponse{
					OK:    false,
					Error: NewError(CodeInternalError, fmt.Sprintf("Failed to encode RPC response: %v", mErr), "Retry the command or inspect slpressd logs.", false),
				}
				_ = writeRPCResponse(reqCtx, conn, resp)
				return
			}
			rawData = b
		}
		resp = RPCResponse{
			OK:   true,
			Data: rawData,
		}
	}

	_ = writeRPCResponse(reqCtx, conn, resp)
}

func writeRPCResponse(ctx context.Context, conn windows.Handle, resp RPCResponse) error {
	payload, err := json.Marshal(resp)
	if err != nil {
		return err
	}
	return writeFramedMessage(ctx, conn, payload)
}

// ClientOptions controls hardened Named Pipe connection and server identity verification.
type ClientOptions struct {
	PipeName           string
	ExpectedServerPath string // Full path to expected slpressd.exe; if empty, verifies executable basename is slpressd.exe and same-user SID.
	DialTimeout        time.Duration
}

// ServerIdentity holds verified process identity of the Named Pipe server.
type ServerIdentity struct {
	PID        uint32
	ExePath    string
	UserSID    string
}

// CallPipe connects to slpressd's Named Pipe, verifies server PID + executable path + same-user SID,
// sends one typed RPCRequest, and decodes the response data into out (if non-nil).
func CallPipe(ctx context.Context, opts ClientOptions, op string, params any, out any) (ServerIdentity, error) {
	if !IsAllowedOp(op) {
		return ServerIdentity{}, NewError(CodeInvalidArgument, fmt.Sprintf("Unsupported RPC operation %q.", op), "Upgrade sleek CLI or check command syntax.", false)
	}
	pipeName := opts.PipeName
	if pipeName == "" {
		pipeName = DefaultPipeName
	}
	dialTimeout := opts.DialTimeout
	if dialTimeout <= 0 {
		dialTimeout = 3 * time.Second
	}

	handle, err := dialNamedPipe(ctx, pipeName, dialTimeout)
	if err != nil {
		if errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled) || errors.Is(err, windows.ERROR_PIPE_BUSY) {
			return ServerIdentity{}, NewError(
				CodeTimeout,
				fmt.Sprintf("SleekLocal background service is busy (%s): %v", op, err),
				"Wait a moment and retry.",
				true,
			)
		}
		return ServerIdentity{}, NewError(
			CodeDaemonUnreachable,
			fmt.Sprintf("Could not connect to slpressd (%s): %v", pipeName, err),
			"Run `slpress daemon start` to start the background daemon.",
			true,
		)
	}
	defer windows.CloseHandle(handle)

	// CRITICAL SECURITY CHECK: Verify server PID, executable path, and same-user SID BEFORE transmitting any bytes.
	ident, err := verifyPipeServerIdentity(handle, opts.ExpectedServerPath)
	if err != nil {
		return ServerIdentity{}, NewError(
			CodeDaemonUnreachable,
			fmt.Sprintf("Refused untrusted Named Pipe server on %s: %v", pipeName, err),
			"Stop the conflicting process and restart slpressd cleanly via `slpress daemon start`.",
			false,
		)
	}

	rawParams, err := MarshalParams(params)
	if err != nil {
		return ident, err
	}
	reqBytes, err := json.Marshal(RPCRequest{Op: op, Params: rawParams})
	if err != nil {
		return ident, err
	}

	if err := writeFramedMessage(ctx, handle, reqBytes); err != nil {
		if errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled) {
			return ident, NewError(CodeTimeout, fmt.Sprintf("Timed out sending %s to the SleekLocal background service.", op), "The background service is busy; retry in a moment.", true)
		}
		return ident, NewError(CodeDaemonUnreachable, fmt.Sprintf("Failed sending RPC %s to slpressd: %v", op, err), "Check `slpress daemon status`.", true)
	}

	respBytes, err := readFramedMessage(ctx, handle)
	if err != nil {
		if errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled) {
			return ident, NewError(CodeTimeout, fmt.Sprintf("Timed out waiting for %s from the SleekLocal background service.", op), "The background service is still running; retry in a moment.", true)
		}
		return ident, NewError(CodeDaemonUnreachable, fmt.Sprintf("Failed reading RPC %s response from slpressd: %v", op, err), "Check `slpress daemon status`.", true)
	}

	var resp RPCResponse
	if err := json.Unmarshal(respBytes, &resp); err != nil {
		return ident, NewError(CodeInternalError, fmt.Sprintf("Invalid JSON response from slpressd: %v", err), "Ensure sleek and slpressd versions match.", false)
	}
	if !resp.OK {
		if resp.Error != nil {
			return ident, resp.Error
		}
		return ident, NewError(CodeInternalError, "slpressd returned an unspecified error.", "Run `slpress daemon status`.", false)
	}

	if out != nil && len(resp.Data) > 0 {
		if err := json.Unmarshal(resp.Data, out); err != nil {
			return ident, NewError(CodeInternalError, fmt.Sprintf("Failed to decode RPC %s payload: %v", op, err), "Ensure sleek and slpressd versions match.", false)
		}
	}
	return ident, nil
}

// NamedPipeExists reports whether pipeName currently exists in the Windows Named Pipe namespace.
// Returns false only when the pipe is genuinely absent (ERROR_FILE_NOT_FOUND); returns true if the
// pipe exists and is either available or transiently busy (ERROR_SEM_TIMEOUT / ERROR_PIPE_BUSY).
func NamedPipeExists(pipeName string) bool {
	if pipeName == "" {
		pipeName = DefaultPipeName
	}
	pipeNamePtr, err := windows.UTF16PtrFromString(pipeName)
	if err != nil {
		return false
	}
	r1, _, callErr := procWaitNamedPipeW.Call(uintptr(unsafe.Pointer(pipeNamePtr)), uintptr(1))
	if r1 != 0 {
		return true
	}
	if errors.Is(callErr, windows.ERROR_FILE_NOT_FOUND) {
		return false
	}
	// ERROR_SEM_TIMEOUT / ERROR_PIPE_BUSY / ERROR_ACCESS_DENIED all mean a pipe endpoint exists.
	return errors.Is(callErr, windows.ERROR_SEM_TIMEOUT) || errors.Is(callErr, windows.ERROR_PIPE_BUSY) || errors.Is(callErr, windows.ERROR_ACCESS_DENIED)
}

func dialNamedPipe(ctx context.Context, pipeName string, timeout time.Duration) (windows.Handle, error) {
	pipeNamePtr, err := windows.UTF16PtrFromString(pipeName)
	if err != nil {
		return 0, err
	}
	deadline := time.Now().Add(timeout)
	for {
		if ctx.Err() != nil {
			return 0, ctx.Err()
		}
		h, err := windows.CreateFile(
			pipeNamePtr,
			windows.GENERIC_READ|windows.GENERIC_WRITE,
			0,
			nil,
			windows.OPEN_EXISTING,
			windows.FILE_FLAG_OVERLAPPED,
			0,
		)
		if err == nil {
			return h, nil
		}
		if errors.Is(err, windows.ERROR_PIPE_BUSY) && time.Now().Before(deadline) {
			rem := time.Until(deadline)
			waitMs := uint32(rem.Milliseconds())
			if waitMs > 250 {
				waitMs = 250
			}
			if waitMs == 0 {
				waitMs = 1
			}
			_, _, _ = procWaitNamedPipeW.Call(uintptr(unsafe.Pointer(pipeNamePtr)), uintptr(waitMs))
			continue
		}
		return 0, err
	}
}

// verifyPipeServerIdentity enforces GetNamedPipeServerProcessId + same-user SID + executable path check.
func verifyPipeServerIdentity(pipeHandle windows.Handle, expectedServerPath string) (ServerIdentity, error) {
	serverPID, err := getNamedPipeServerProcessId(pipeHandle)
	if err != nil {
		return ServerIdentity{}, fmt.Errorf("GetNamedPipeServerProcessId: %w", err)
	}
	if serverPID == 0 {
		return ServerIdentity{}, errors.New("server PID is 0")
	}

	proc, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, serverPID)
	if err != nil {
		return ServerIdentity{}, fmt.Errorf("open server process PID %d: %w", serverPID, err)
	}
	defer windows.CloseHandle(proc)

	// Verify executable image path.
	buf := make([]uint16, 1024)
	size := uint32(len(buf))
	if err := windows.QueryFullProcessImageName(proc, 0, &buf[0], &size); err != nil {
		return ServerIdentity{}, fmt.Errorf("query server exe path (PID %d): %w", serverPID, err)
	}
	serverExe := windows.UTF16ToString(buf[:size])

	// Verify server process user SID matches current user SID.
	var procTok windows.Token
	if err := windows.OpenProcessToken(proc, windows.TOKEN_QUERY, &procTok); err != nil {
		return ServerIdentity{}, fmt.Errorf("open server process token (PID %d): %w", serverPID, err)
	}
	defer procTok.Close()

	serverTU, err := procTok.GetTokenUser()
	if err != nil {
		return ServerIdentity{}, fmt.Errorf("read server token user (PID %d): %w", serverPID, err)
	}
	serverSID := serverTU.User.Sid.String()

	mySID, err := CurrentUserSIDString()
	if err != nil {
		return ServerIdentity{}, fmt.Errorf("read current user SID: %w", err)
	}
	if !strings.EqualFold(serverSID, mySID) {
		return ServerIdentity{}, fmt.Errorf("server SID %s does not match current user SID %s", serverSID, mySID)
	}

	ident := ServerIdentity{
		PID:     serverPID,
		ExePath: serverExe,
		UserSID: serverSID,
	}

	if strings.TrimSpace(expectedServerPath) != "" {
		cleanGot := normalizeWinPath(serverExe)
		cleanExp := normalizeWinPath(expectedServerPath)
		if !strings.EqualFold(cleanGot, cleanExp) {
			return ident, fmt.Errorf("server executable %q does not match expected %q", serverExe, expectedServerPath)
		}
	} else {
		base := strings.ToLower(filepath.Base(serverExe))
		if base != "slpressd.exe" {
			return ident, fmt.Errorf("server executable %q is not slpressd.exe", serverExe)
		}
	}

	return ident, nil
}

// ProcessExePath returns the full executable image path for a local Windows PID.
func ProcessExePath(pid uint32) (string, error) {
	if pid == 0 {
		return "", errors.New("pid is 0")
	}
	proc, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, pid)
	if err != nil {
		return "", fmt.Errorf("open process %d: %w", pid, err)
	}
	defer windows.CloseHandle(proc)

	buf := make([]uint16, 1024)
	size := uint32(len(buf))
	if err := windows.QueryFullProcessImageName(proc, 0, &buf[0], &size); err != nil {
		return "", fmt.Errorf("query process image name %d: %w", pid, err)
	}
	return windows.UTF16ToString(buf[:size]), nil
}

func normalizeWinPath(p string) string {
	abs, err := filepath.Abs(p)
	if err == nil {
		p = abs
	}
	if eval, err := filepath.EvalSymlinks(p); err == nil {
		p = eval
	}
	return filepath.Clean(p)
}

func getNamedPipeServerProcessId(h windows.Handle) (uint32, error) {
	var pid uint32
	r1, _, err := procGetNamedPipeServerProcessId.Call(uintptr(h), uintptr(unsafe.Pointer(&pid)))
	if r1 == 0 {
		return 0, err
	}
	return pid, nil
}

func getNamedPipeClientProcessId(h windows.Handle) (uint32, error) {
	var pid uint32
	r1, _, err := procGetNamedPipeClientProcessId.Call(uintptr(h), uintptr(unsafe.Pointer(&pid)))
	if r1 == 0 {
		return 0, err
	}
	return pid, nil
}

func waitForPipeClient(h windows.Handle, stopEvent windows.Handle) (bool, error) {
	ev, err := windows.CreateEvent(nil, 1, 0, nil)
	if err != nil {
		return false, err
	}
	defer windows.CloseHandle(ev)

	var ov windows.Overlapped
	ov.HEvent = ev

	err = windows.ConnectNamedPipe(h, &ov)
	if err == nil || errors.Is(err, windows.ERROR_PIPE_CONNECTED) {
		return true, nil
	}
	if !errors.Is(err, windows.ERROR_IO_PENDING) {
		return false, err
	}

	handles := []windows.Handle{ev, stopEvent}
	res, wErr := windows.WaitForMultipleObjects(handles, false, windows.INFINITE)
	if wErr != nil {
		_ = windows.CancelIoEx(h, &ov)
		return false, wErr
	}
	if res == windows.WAIT_OBJECT_0+1 {
		_ = windows.CancelIoEx(h, &ov)
		return false, nil
	}

	var transferred uint32
	if err := windows.GetOverlappedResult(h, &ov, &transferred, false); err != nil {
		return false, err
	}
	return true, nil
}

func isSignaled(ev windows.Handle) bool {
	res, err := windows.WaitForSingleObject(ev, 0)
	return err == nil && res == windows.WAIT_OBJECT_0
}

func writeFramedMessage(ctx context.Context, h windows.Handle, payload []byte) error {
	if len(payload) > maxPipeMessageBytes {
		return fmt.Errorf("message size %d exceeds %d-byte limit", len(payload), maxPipeMessageBytes)
	}
	frame := make([]byte, 4+len(payload))
	binary.BigEndian.PutUint32(frame[:4], uint32(len(payload)))
	copy(frame[4:], payload)
	return writeAllOverlapped(ctx, h, frame)
}

func readFramedMessage(ctx context.Context, h windows.Handle) ([]byte, error) {
	var hdr [4]byte
	if err := readFullOverlapped(ctx, h, hdr[:]); err != nil {
		return nil, err
	}
	length := binary.BigEndian.Uint32(hdr[:])
	if length == 0 || length > maxPipeMessageBytes {
		return nil, fmt.Errorf("invalid frame length %d", length)
	}
	buf := make([]byte, length)
	if err := readFullOverlapped(ctx, h, buf); err != nil {
		return nil, err
	}
	return buf, nil
}

func readFullOverlapped(ctx context.Context, h windows.Handle, buf []byte) error {
	off := 0
	for off < len(buf) {
		n, err := readSomeOverlapped(ctx, h, buf[off:])
		off += n
		if err != nil {
			if off == len(buf) {
				return nil
			}
			return err
		}
		if n == 0 {
			return io.ErrUnexpectedEOF
		}
	}
	return nil
}

func writeAllOverlapped(ctx context.Context, h windows.Handle, buf []byte) error {
	off := 0
	for off < len(buf) {
		n, err := writeSomeOverlapped(ctx, h, buf[off:])
		off += n
		if err != nil {
			return err
		}
		if n == 0 {
			return io.ErrShortWrite
		}
	}
	return nil
}

func readSomeOverlapped(ctx context.Context, h windows.Handle, buf []byte) (int, error) {
	ev, err := windows.CreateEvent(nil, 1, 0, nil)
	if err != nil {
		return 0, err
	}
	defer windows.CloseHandle(ev)

	var ov windows.Overlapped
	ov.HEvent = ev
	var done uint32

	err = windows.ReadFile(h, buf, &done, &ov)
	if err == nil {
		return int(done), nil
	}
	if !errors.Is(err, windows.ERROR_IO_PENDING) {
		return int(done), err
	}

	if err := waitOverlapped(ctx, h, ev, &ov); err != nil {
		return 0, err
	}
	if err := windows.GetOverlappedResult(h, &ov, &done, false); err != nil {
		return int(done), err
	}
	return int(done), nil
}

func writeSomeOverlapped(ctx context.Context, h windows.Handle, buf []byte) (int, error) {
	ev, err := windows.CreateEvent(nil, 1, 0, nil)
	if err != nil {
		return 0, err
	}
	defer windows.CloseHandle(ev)

	var ov windows.Overlapped
	ov.HEvent = ev
	var done uint32

	err = windows.WriteFile(h, buf, &done, &ov)
	if err == nil {
		return int(done), nil
	}
	if !errors.Is(err, windows.ERROR_IO_PENDING) {
		return int(done), err
	}

	if err := waitOverlapped(ctx, h, ev, &ov); err != nil {
		return 0, err
	}
	if err := windows.GetOverlappedResult(h, &ov, &done, false); err != nil {
		return int(done), err
	}
	return int(done), nil
}

func waitOverlapped(ctx context.Context, h windows.Handle, ev windows.Handle, ov *windows.Overlapped) error {
	if ctx.Done() == nil {
		_, err := windows.WaitForSingleObject(ev, windows.INFINITE)
		return err
	}
	cancelEv, err := windows.CreateEvent(nil, 1, 0, nil)
	if err != nil {
		return err
	}
	defer windows.CloseHandle(cancelEv)

	stopWatch := make(chan struct{})
	go func() {
		select {
		case <-ctx.Done():
			_ = windows.SetEvent(cancelEv)
		case <-stopWatch:
		}
	}()
	defer close(stopWatch)

	handles := []windows.Handle{ev, cancelEv}
	res, wErr := windows.WaitForMultipleObjects(handles, false, windows.INFINITE)
	if wErr != nil {
		_ = windows.CancelIoEx(h, ov)
		return wErr
	}
	if res == windows.WAIT_OBJECT_0+1 {
		_ = windows.CancelIoEx(h, ov)
		var dummy uint32
		_ = windows.GetOverlappedResult(h, ov, &dummy, true)
		return ctx.Err()
	}
	return nil
}
