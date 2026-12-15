//go:build windows

package main

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"golang.org/x/sys/windows"
)

// daemonInstanceLock holds both the filesystem lock (<home>\slpressd.lock via LockFileEx)
// and the per-user canonicalized Windows Named Mutex.
type daemonInstanceLock struct {
	lockFile windows.Handle
	mutex    windows.Handle
}

func (l *daemonInstanceLock) Release() {
	if l == nil {
		return
	}
	if l.mutex != 0 {
		_ = windows.CloseHandle(l.mutex)
		l.mutex = 0
	}
	if l.lockFile != 0 {
		var ov windows.Overlapped
		_ = windows.UnlockFileEx(l.lockFile, 0, 1, 0, &ov)
		_ = windows.CloseHandle(l.lockFile)
		l.lockFile = 0
	}
}

// canonicalizeHomePath resolves junctions, symlinks, subst drives, relative paths,
// and Win32 extended-length (`\\?\`) prefixes to one canonical normalized DOS path
// using GetFinalPathNameByHandle.
func canonicalizeHomePath(home string) string {
	raw := strings.TrimSpace(home)
	if raw == "" {
		return ""
	}
	// Strip \\?\ prefix for fallback string normalization while trying handle resolution first.
	if resolved, ok := getFinalPathForDir(raw); ok {
		return normalizeCanonicalPath(resolved)
	}
	clean := stripExtendedPrefix(raw)
	if abs, err := filepath.Abs(clean); err == nil {
		clean = abs
	}
	if resolved, ok := getFinalPathForDir(clean); ok {
		return normalizeCanonicalPath(resolved)
	}
	// Walk up to nearest existing parent (e.g., before EnsureDirs creates the leaf folder).
	cur := filepath.Clean(clean)
	var suffix []string
	for {
		if resolved, ok := getFinalPathForDir(cur); ok {
			parts := append([]string{stripExtendedPrefix(resolved)}, reverseStrings(suffix)...)
			return normalizeCanonicalPath(filepath.Join(parts...))
		}
		parent := filepath.Dir(cur)
		if parent == cur {
			break
		}
		suffix = append(suffix, filepath.Base(cur))
		cur = parent
	}
	return normalizeCanonicalPath(clean)
}

func getFinalPathForDir(p string) (string, bool) {
	ptr, err := windows.UTF16PtrFromString(p)
	if err != nil {
		return "", false
	}
	h, err := windows.CreateFile(
		ptr,
		0, // metadata-only open; succeeds without blocking other handles
		windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE,
		nil,
		windows.OPEN_EXISTING,
		windows.FILE_FLAG_BACKUP_SEMANTICS,
		0,
	)
	if err != nil {
		return "", false
	}
	defer windows.CloseHandle(h)

	buf := make([]uint16, 512)
	for {
		// flags = 0 corresponds to FILE_NAME_NORMALIZED (0x0) | VOLUME_NAME_DOS (0x0).
		n, gErr := windows.GetFinalPathNameByHandle(h, &buf[0], uint32(len(buf)), 0)
		if gErr != nil {
			return "", false
		}
		if int(n) < len(buf) {
			return windows.UTF16ToString(buf[:n]), true
		}
		buf = make([]uint16, n+1)
	}
}

func stripExtendedPrefix(p string) string {
	if strings.HasPrefix(p, `\\?\UNC\`) {
		return `\\` + strings.TrimPrefix(p, `\\?\UNC\`)
	}
	if strings.HasPrefix(p, `\\?\`) {
		return strings.TrimPrefix(p, `\\?\`)
	}
	return p
}

func normalizeCanonicalPath(p string) string {
	p = stripExtendedPrefix(strings.TrimSpace(p))
	p = filepath.Clean(p)
	return strings.ToLower(p)
}

func reverseStrings(in []string) []string {
	out := make([]string, len(in))
	for i := range in {
		out[i] = in[len(in)-1-i]
	}
	return out
}

// daemonMutexName returns a per-user, canonicalized SLPRESS_HOME-scoped Windows Named Mutex identifier
// so concurrent slpressd launches (including via NTFS junctions or \\?\ aliases) resolve to the exact
// same mutex and exit immediately with zero side effects.
func daemonMutexName(home string) string {
	norm := canonicalizeHomePath(home)
	sum := sha256.Sum256([]byte(norm))
	return `Local\SleekLocal-Press-Daemon-` + hex.EncodeToString(sum[:8])
}

// acquireDaemonLock acquires BOTH:
//  1. A non-blocking exclusive LockFileEx lock on <canonicalHome>\slpressd.lock
//  2. The canonicalized per-user SLPRESS_HOME-scoped Windows Named Mutex
//
// Returns (lock, true, nil) if this process is the sole owner, or (nil, false, nil)
// if another slpressd instance already owns this SLPRESS_HOME (instant clean exit).
func acquireDaemonLock(home string) (*daemonInstanceLock, bool, error) {
	canon := canonicalizeHomePath(home)
	if canon == "" {
		return nil, false, fmt.Errorf("empty SLPRESS_HOME path")
	}

	// Ensure canonical home directory exists so we can open slpressd.lock immediately.
	if err := os.MkdirAll(canon, 0o700); err != nil {
		return nil, false, fmt.Errorf("prepare SLPRESS_HOME %s for daemon lock: %w", canon, err)
	}
	// Re-canonicalize now that directory is guaranteed to exist.
	canon = canonicalizeHomePath(canon)

	lockPath := filepath.Join(canon, "slpressd.lock")
	lockPtr, err := windows.UTF16PtrFromString(lockPath)
	if err != nil {
		return nil, false, fmt.Errorf("encode daemon lock file path: %w", err)
	}
	fileHandle, err := windows.CreateFile(
		lockPtr,
		windows.GENERIC_READ|windows.GENERIC_WRITE,
		windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE,
		nil,
		windows.OPEN_ALWAYS,
		windows.FILE_ATTRIBUTE_NORMAL,
		0,
	)
	if err != nil {
		if errors.Is(err, windows.ERROR_SHARING_VIOLATION) || errors.Is(err, windows.ERROR_LOCK_VIOLATION) {
			return nil, false, nil
		}
		return nil, false, fmt.Errorf("open daemon lock file %s: %w", lockPath, err)
	}

	var ov windows.Overlapped
	lockErr := windows.LockFileEx(
		fileHandle,
		windows.LOCKFILE_EXCLUSIVE_LOCK|windows.LOCKFILE_FAIL_IMMEDIATELY,
		0,
		1,
		0,
		&ov,
	)
	if lockErr != nil {
		_ = windows.CloseHandle(fileHandle)
		if errors.Is(lockErr, windows.ERROR_LOCK_VIOLATION) || errors.Is(lockErr, windows.ERROR_SHARING_VIOLATION) {
			return nil, false, nil
		}
		return nil, false, fmt.Errorf("lock daemon lock file %s: %w", lockPath, lockErr)
	}

	// Second layer: per-user canonicalized Named Mutex.
	mutexHandle, acquired, mErr := acquireDaemonMutex(canon)
	if mErr != nil || !acquired {
		var uov windows.Overlapped
		_ = windows.UnlockFileEx(fileHandle, 0, 1, 0, &uov)
		_ = windows.CloseHandle(fileHandle)
		return nil, false, mErr
	}

	return &daemonInstanceLock{
		lockFile: fileHandle,
		mutex:    mutexHandle,
	}, true, nil
}

// acquireDaemonMutex acquires the per-user canonicalized SLPRESS_HOME-scoped single-instance mutex.
// Returns (handle, true, nil) if this process is the sole owner, or (0, false, nil)
// if another slpressd instance already owns the mutex (ERROR_ALREADY_EXISTS).
func acquireDaemonMutex(home string) (windows.Handle, bool, error) {
	name := daemonMutexName(home)
	namePtr, err := windows.UTF16PtrFromString(name)
	if err != nil {
		return 0, false, fmt.Errorf("encode daemon mutex name: %w", err)
	}
	h, err := windows.CreateMutex(nil, false, namePtr)
	if errors.Is(err, windows.ERROR_ALREADY_EXISTS) {
		if h != 0 {
			_ = windows.CloseHandle(h)
		}
		return 0, false, nil
	}
	if err != nil {
		if h != 0 {
			_ = windows.CloseHandle(h)
		}
		return 0, false, fmt.Errorf("create daemon mutex %s: %w", name, err)
	}
	return h, true, nil
}

func releaseDaemonMutex(h windows.Handle) {
	if h != 0 {
		_ = windows.CloseHandle(h)
	}
}
