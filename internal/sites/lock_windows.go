//go:build windows

package sites

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"golang.org/x/sys/windows"

	"github.com/SleekEngine/sleeklocal-press/internal/ipc"
)

const (
	// DefaultSiteLockTimeout is the maximum time to wait for a per-site LockFileEx lock before returning SITE_BUSY.
	DefaultSiteLockTimeout = 30 * time.Second

	// lockByteOffset places the mandatory Win32 LockFileEx region far beyond the JSON metadata header
	// at offset 0 so contending processes can still read owner PID/command/started_at for diagnostics.
	lockByteOffset uint32 = 0x7FFF0000
)

// LockInfo is written into <site>\.sleek.lock for diagnostics while the OS lock is held.
type LockInfo struct {
	PID       uint32 `json:"pid"`
	Command   string `json:"command"`
	StartedAt string `json:"started_at"`
}

// SiteLock represents a held Win32 LockFileEx lock on a site's .sleek.lock file.
// Windows automatically releases the lock if the owning process crashes or loses power.
type SiteLock struct {
	path    string
	handle  windows.Handle
	mu      sync.Mutex
	closed  bool
	info    LockInfo
}

// AcquireSiteLock acquires an exclusive OS-level Win32 LockFileEx lock on lockPath.
// It retries until timeout (default 30s) and returns canonical SITE_BUSY naming the current holder on timeout.
func AcquireSiteLock(ctx context.Context, slug, lockPath, command string, ownerPID uint32, timeout time.Duration) (*SiteLock, error) {
	if timeout <= 0 {
		timeout = DefaultSiteLockTimeout
	}
	if ownerPID == 0 {
		ownerPID = uint32(os.Getpid())
	}
	if err := os.MkdirAll(filepath.Dir(lockPath), 0o700); err != nil {
		return nil, fmt.Errorf("create site lock dir: %w", err)
	}

	pathPtr, err := windows.UTF16PtrFromString(lockPath)
	if err != nil {
		return nil, fmt.Errorf("encode lock path: %w", err)
	}

	h, err := windows.CreateFile(
		pathPtr,
		windows.GENERIC_READ|windows.GENERIC_WRITE,
		windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE,
		nil,
		windows.OPEN_ALWAYS,
		windows.FILE_ATTRIBUTE_NORMAL,
		0,
	)
	if err != nil {
		return nil, fmt.Errorf("open %s: %w", lockPath, err)
	}

	deadline := time.Now().Add(timeout)
	for {
		ov := &windows.Overlapped{Offset: lockByteOffset}
		lockErr := windows.LockFileEx(
			h,
			windows.LOCKFILE_EXCLUSIVE_LOCK|windows.LOCKFILE_FAIL_IMMEDIATELY,
			0,
			1,
			0,
			ov,
		)
		if lockErr == nil {
			info := LockInfo{
				PID:       ownerPID,
				Command:   command,
				StartedAt: time.Now().UTC().Format(time.RFC3339),
			}
			_ = writeLockMetadata(h, info)
			return &SiteLock{
				path:   lockPath,
				handle: h,
				info:   info,
			}, nil
		}

		if lockErr != windows.ERROR_LOCK_VIOLATION && lockErr != windows.ERROR_IO_PENDING {
			_ = windows.CloseHandle(h)
			return nil, fmt.Errorf("LockFileEx %s: %w", lockPath, lockErr)
		}

		if time.Now().After(deadline) {
			holder := readLockMetadata(h)
			_ = windows.CloseHandle(h)
			msg := fmt.Sprintf("Site %q is busy (timed out after %s waiting for lock).", slug, timeout.Round(time.Millisecond))
			if holder.PID != 0 || holder.Command != "" {
				msg = fmt.Sprintf("Site %q is busy: locked by PID %d (%s) since %s.", slug, holder.PID, holder.Command, holder.StartedAt)
			}
			return nil, ipc.NewError(
				ipc.CodeSiteBusy,
				msg,
				"Wait for the active operation to complete and retry.",
				true,
			)
		}

		select {
		case <-ctx.Done():
			_ = windows.CloseHandle(h)
			return nil, ipc.NewError(
				ipc.CodeTimeout,
				fmt.Sprintf("Cancelled while waiting for site %q lock: %v", slug, ctx.Err()),
				"Retry once the active operation finishes.",
				true,
			)
		case <-time.After(50 * time.Millisecond):
		}
	}
}

// Info returns the LockInfo written by this lock holder.
func (l *SiteLock) Info() LockInfo {
	if l == nil {
		return LockInfo{}
	}
	return l.info
}

// Release unlocks the OS LockFileEx region and closes the underlying Windows handle.
func (l *SiteLock) Release() error {
	if l == nil {
		return nil
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.closed {
		return nil
	}
	l.closed = true

	ov := &windows.Overlapped{Offset: lockByteOffset}
	_ = windows.UnlockFileEx(l.handle, 0, 1, 0, ov)
	return windows.CloseHandle(l.handle)
}

func writeLockMetadata(h windows.Handle, info LockInfo) error {
	data, err := json.MarshalIndent(info, "", "  ")
	if err != nil {
		return err
	}
	data = append(data, '\n')

	if _, err := windows.SetFilePointer(h, 0, nil, windows.FILE_BEGIN); err != nil {
		return err
	}
	if err := windows.SetEndOfFile(h); err != nil {
		return err
	}
	var written uint32
	if err := windows.WriteFile(h, data, &written, nil); err != nil {
		return err
	}
	return windows.FlushFileBuffers(h)
}

func readLockMetadata(h windows.Handle) LockInfo {
	if _, err := windows.SetFilePointer(h, 0, nil, windows.FILE_BEGIN); err != nil {
		return LockInfo{}
	}
	buf := make([]byte, 4096)
	var n uint32
	if err := windows.ReadFile(h, buf, &n, nil); err != nil || n == 0 {
		return LockInfo{}
	}
	var info LockInfo
	if err := json.Unmarshal([]byte(strings.TrimSpace(string(buf[:n]))), &info); err != nil {
		return LockInfo{}
	}
	return info
}
