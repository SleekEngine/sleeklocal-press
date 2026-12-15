//go:build windows

package ipc

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestUserOnlyPipeSDDL(t *testing.T) {
	sddl, err := UserOnlyPipeSDDL()
	if err != nil {
		t.Fatalf("UserOnlyPipeSDDL: %v", err)
	}
	if !strings.HasPrefix(sddl, "D:P(A;;GA;;;S-1-") || !strings.HasSuffix(sddl, ")") {
		t.Fatalf("unexpected SDDL format: %q", sddl)
	}
}

func TestNamedPipeRoundTripAndServerVerification(t *testing.T) {
	pipeName := fmt.Sprintf(`\\.\pipe\sleeklocal-test-%d-%d`, os.Getpid(), time.Now().UnixNano())
	selfExe, err := os.Executable()
	if err != nil {
		t.Fatalf("os.Executable: %v", err)
	}

	srv, err := NewPipeServer(pipeName, func(ctx context.Context, callerPID uint32, req RPCRequest) (any, error) {
		if callerPID == 0 {
			t.Errorf("expected non-zero callerPID")
		}
		if req.Op == OpDaemonStatus {
			return DaemonStatusInfo{
				Running:  true,
				PID:      uint32(os.Getpid()),
				PipeName: pipeName,
			}, nil
		}
		return nil, NewError(CodeInvalidArgument, "unexpected op", "", false)
	})
	if err != nil {
		t.Fatalf("NewPipeServer: %v", err)
	}
	defer srv.Destroy()

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	ready := make(chan struct{})
	serveErrCh := make(chan error, 1)
	go func() {
		serveErrCh <- srv.Serve(ctx, ready)
	}()

	select {
	case <-ready:
	case <-time.After(3 * time.Second):
		t.Fatalf("pipe server did not become ready")
	}

	// 1. Valid server path -> succeeds & returns verified ServerIdentity.
	var status DaemonStatusInfo
	ident, err := CallPipe(ctx, ClientOptions{
		PipeName:           pipeName,
		ExpectedServerPath: selfExe,
		DialTimeout:        2 * time.Second,
	}, OpDaemonStatus, nil, &status)
	if err != nil {
		t.Fatalf("CallPipe valid server failed: %v", err)
	}
	if ident.PID != uint32(os.Getpid()) || !status.Running {
		t.Fatalf("unexpected ident=%+v status=%+v", ident, status)
	}

	// 2. Wrong ExpectedServerPath -> client MUST refuse untrusted server.
	_, err = CallPipe(ctx, ClientOptions{
		PipeName:           pipeName,
		ExpectedServerPath: `C:\Windows\System32\notepad.exe`,
		DialTimeout:        2 * time.Second,
	}, OpDaemonStatus, nil, &status)
	if err == nil || !strings.Contains(err.Error(), "Refused untrusted Named Pipe server") {
		t.Fatalf("expected untrusted pipe server rejection, got: %v", err)
	}

	// 3. Disallowed RPC op -> refused.
	if IsAllowedOp("shell.exec") {
		t.Fatalf("shell.exec must never be allowed")
	}
	_, err = CallPipe(ctx, ClientOptions{
		PipeName:           pipeName,
		ExpectedServerPath: selfExe,
	}, "shell.exec", nil, nil)
	if err == nil {
		t.Fatalf("expected disallowed op error")
	}

	cancel()
	srv.Close()
	select {
	case err := <-serveErrCh:
		if err != nil {
			t.Fatalf("Serve returned error on clean shutdown: %v", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatalf("Serve did not exit on cancel")
	}
}

func TestAuditLogger(t *testing.T) {
	dir := t.TempDir()
	logPath := filepath.Join(dir, "logs", "audit.log")
	al := NewAuditLogger(logPath)
	if err := al.Log("daemon.start", 1234, "", "test details"); err != nil {
		t.Fatalf("AuditLogger.Log: %v", err)
	}
	raw, err := os.ReadFile(logPath)
	if err != nil {
		t.Fatalf("read audit.log: %v", err)
	}
	var entry AuditEntry
	if err := json.Unmarshal([]byte(strings.TrimSpace(string(raw))), &entry); err != nil {
		t.Fatalf("unmarshal audit entry: %v", err)
	}
	if entry.Event != "daemon.start" || entry.CallerPID != 1234 || entry.Details != "test details" {
		t.Fatalf("unexpected audit entry: %+v", entry)
	}
}
