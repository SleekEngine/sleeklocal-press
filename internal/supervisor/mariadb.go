//go:build windows

package supervisor

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/SleekEngine/sleeklocal-press/internal/config"
	"github.com/SleekEngine/sleeklocal-press/internal/ipc"
	"golang.org/x/sys/windows"
)

// MariaDBManager owns the shared low-RAM portable MariaDB instance inside slpressd's Job Object.
type MariaDBManager struct {
	mu            sync.Mutex
	paths         config.Paths
	cfg           *config.GlobalConfig
	job           *Job
	audit         *ipc.AuditLogger
	activeSitesFn func(branch string) []string
	version       string
	port          int
	dataDir       string
	proc          *ManagedProcess
	logFile       *os.File
	lastErr       string
}

// NewMariaDBManager constructs a MariaDBManager backed by job.
func NewMariaDBManager(paths config.Paths, cfg *config.GlobalConfig, job *Job, audit *ipc.AuditLogger) *MariaDBManager {
	return &MariaDBManager{
		paths: paths,
		cfg:   cfg,
		job:   job,
		audit: audit,
	}
}

// SetActiveSitesProvider registers a callback returning slugs of currently running sites
// using the given MariaDB branch so EnsureRunning fails closed instead of killing MariaDB under active sites.
func (m *MariaDBManager) SetActiveSitesProvider(fn func(branch string) []string) {
	m.mu.Lock()
	m.activeSitesFn = fn
	m.mu.Unlock()
}

// DataDir returns <SLPRESS_HOME>\services\mariadb-<branch>-data.
func (m *MariaDBManager) DataDir(branch string) string {
	return filepath.Join(m.paths.ServicesDir, fmt.Sprintf("mariadb-%s-data", branch))
}

func (m *MariaDBManager) binDir(branch string) string {
	return filepath.Join(m.paths.MariaDBDir, branch, "bin")
}

// EnsureRunning starts shared MariaDB for branch if not already running.
// Returns (port, coldStarted, startDurationMs, error).
func (m *MariaDBManager) EnsureRunning(ctx context.Context, branch string) (int, bool, int64, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	if branch == "" {
		branch = m.cfg.DefaultMariaDB
		if branch == "" {
			branch = "11.4"
		}
	}

	// Already running on requested branch?
	if m.proc != nil && m.proc.Running() && m.version == branch {
		return m.port, false, 0, nil
	}

	// H5: If running a different branch while active sites are still using it, fail closed instead of killing MariaDB under them.
	if m.proc != nil && m.proc.Running() {
		if m.activeSitesFn != nil {
			if active := m.activeSitesFn(m.version); len(active) > 0 {
				return 0, false, 0, ipc.NewError(
					ipc.CodeSiteBusy,
					fmt.Sprintf("Cannot switch shared MariaDB from %s to %s while running site(s) use MariaDB %s: %s.", m.version, branch, m.version, strings.Join(active, ", ")),
					fmt.Sprintf("Stop sites using MariaDB %s first (`slpress stop %s`), then retry.", m.version, active[0]),
					false,
				)
			}
		}
		_ = m.stopLocked(ctx)
	}

	startT := time.Now()
	binDir := m.binDir(branch)
	mariadbd := filepath.Join(binDir, "mariadbd.exe")
	installDB := filepath.Join(binDir, "mariadb-install-db.exe")
	adminExe := filepath.Join(binDir, "mariadb-admin.exe")
	if _, err := os.Stat(mariadbd); err != nil {
		return 0, false, 0, ipc.NewError(
			ipc.CodeRuntimeMissing,
			fmt.Sprintf("MariaDB %s runtime not found at %s.", branch, mariadbd),
			"Run `slpress init` to install the default MariaDB runtime.",
			false,
		)
	}

	secrets, err := LoadOrCreateSecrets(m.paths.SecretsFile)
	if err != nil {
		return 0, false, 0, fmt.Errorf("load DPAPI secrets: %w", err)
	}

	// Ensure tmp\mariadb exists (cleared on slpressd boot).
	if err := os.MkdirAll(m.paths.TmpMariaDB, 0o700); err != nil {
		return 0, false, 0, err
	}

	// Check configured MariaDB port and auto-fallback if occupied.
	port := m.cfg.MariaDBPort
	if port <= 0 {
		port = 3307
	}
	if !IsLocalPortFree(port) {
		owner := DescribePortOwner(port)
		fallbackPort, fpErr := PickFreePortInRange(3307, 3399)
		if fpErr != nil {
			return 0, false, 0, ipc.NewError(
				ipc.CodePortInUse,
				fmt.Sprintf("MariaDB port %d is in use by %s and no fallback port in 3307-3399 is free.", port, owner),
				"Stop the conflicting service or configure `mariadb_port` in config.toml.",
				false,
			)
		}
		if m.audit != nil {
			_ = m.audit.Log("mariadb_port_fallback", uint32(os.Getpid()), "", fmt.Sprintf("port %d busy (%s); fell back to %d", port, owner, fallbackPort))
		}
		port = fallbackPort
		m.cfg.MariaDBPort = port
		_ = config.WriteGlobalConfig(m.paths.ConfigFile, *m.cfg)
	}

	dataDir := m.DataDir(branch)
	myIniPath := filepath.Join(dataDir, "my.ini")
	errLogPath := filepath.Join(m.paths.LogsDir, fmt.Sprintf("mariadb-%s-error.log", branch))
	if err := os.MkdirAll(m.paths.LogsDir, 0o700); err != nil {
		return 0, false, 0, err
	}

	// First-time data directory bootstrap using mariadb-install-db.exe.
	// Use Windows 8.3 short paths when non-ASCII characters are present so mariadb-install-db.exe
	// (ANSI CRT on Windows) never fails writing my.ini / piping to mysqld's stdin.
	mysqlSysDir := filepath.Join(dataDir, "mysql")
	if _, err := os.Stat(mysqlSysDir); os.IsNotExist(err) {
		if err := os.MkdirAll(dataDir, 0o700); err != nil {
			return 0, false, 0, fmt.Errorf("create mariadb data dir: %w", err)
		}
		bootDataDir := shortPathIfNonASCII(dataDir)
		bootTmpDir := shortPathIfNonASCII(m.paths.TmpMariaDB)
		initCmd := exec.CommandContext(ctx, installDB,
			"--datadir="+bootDataDir,
			"--password="+secrets.MariaDBRootPassword,
			fmt.Sprintf("--port=%d", port),
		)
		initCmd.Dir = binDir
		initCmd.Env = MergeEnv(os.Environ(), map[string]string{
			"TEMP": bootTmpDir,
			"TMP":  bootTmpDir,
		})
		initCmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
		out, initErr := initCmd.CombinedOutput()
		if initErr != nil {
			// Clean half-initialized directory so retry succeeds cleanly.
			_ = os.RemoveAll(dataDir)
			return 0, false, 0, fmt.Errorf("mariadb-install-db.exe failed: %v (%s)", initErr, strings.TrimSpace(string(out)))
		}
	}

	// Write tuned low-RAM my.ini strictly keeping tmpdir & logs inside <SLPRESS_HOME>.
	bufPool := m.cfg.InnoDBBufferPoolSize
	if m.cfg.UltraLowRAM && (strings.TrimSpace(bufPool) == "" || strings.EqualFold(strings.TrimSpace(bufPool), "32M")) {
		bufPool = "16M"
	}
	iniContent := BuildMariaDBConfig(port, shortPathIfNonASCII(dataDir), shortPathIfNonASCII(m.paths.TmpMariaDB), shortPathIfNonASCII(errLogPath), bufPool)
	if err := os.WriteFile(myIniPath, []byte(iniContent), 0o600); err != nil {
		return 0, false, 0, fmt.Errorf("write my.ini: %w", err)
	}

	// Rotate MariaDB error log if > 10 MB before start.
	rotateLogIfOversized(errLogPath, 10*1024*1024, 2)
	logFile, err := os.OpenFile(errLogPath, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return 0, false, 0, fmt.Errorf("open mariadb error log: %w", err)
	}

	proc, err := m.job.StartProcess(ProcessSpec{
		ExePath: mariadbd,
		Args: []string{
			"--defaults-file=" + myIniPath,
			"--console",
		},
		Dir: binDir,
		Env: MergeEnv(os.Environ(), map[string]string{
			"TEMP": m.paths.TmpMariaDB,
			"TMP":  m.paths.TmpMariaDB,
		}),
		Stdout: logFile,
		Stderr: logFile,
	})
	if err != nil {
		_ = logFile.Close()
		m.lastErr = err.Error()
		return 0, false, 0, fmt.Errorf("start mariadbd.exe: %w", err)
	}

	// Wait up to 35 seconds for MariaDB readiness (cold HDD start can take 3-15s).
	if err := waitForMariaDBReady(ctx, adminExe, port, secrets.MariaDBRootPassword, proc, 35*time.Second); err != nil {
		_ = proc.Terminate()
		<-proc.WaitCh()
		_ = logFile.Close()
		m.lastErr = err.Error()
		return 0, false, 0, fmt.Errorf("mariadb %s failed to become ready on port %d: %w", branch, port, err)
	}

	m.proc = proc
	m.logFile = logFile
	m.version = branch
	m.port = port
	m.dataDir = dataDir
	m.lastErr = ""
	durMs := time.Since(startT).Milliseconds()
	return port, true, durMs, nil
}

// BuildMariaDBConfig generates the low-RAM, HDD-friendly MariaDB my.ini.
func shortPathIfNonASCII(p string) string {
	hasNonASCII := false
	for _, r := range p {
		if r > 0x7F {
			hasNonASCII = true
			break
		}
	}
	if !hasNonASCII {
		return p
	}
	ptr, err := windows.UTF16PtrFromString(p)
	if err != nil {
		return p
	}
	buf := make([]uint16, 260)
	n, err := windows.GetShortPathName(ptr, &buf[0], uint32(len(buf)))
	if err != nil || n == 0 {
		return p
	}
	if int(n) >= len(buf) {
		buf = make([]uint16, n+1)
		n, err = windows.GetShortPathName(ptr, &buf[0], uint32(len(buf)))
		if err != nil || n == 0 {
			return p
		}
	}
	return windows.UTF16ToString(buf[:n])
}

func BuildMariaDBConfig(port int, dataDir, tmpDir, errLog, bufferPool string) string {
	if strings.TrimSpace(bufferPool) == "" {
		bufferPool = "32M"
	}
	slash := func(p string) string { return filepath.ToSlash(p) }
	return fmt.Sprintf(`# SleekLocal shared low-RAM MariaDB configuration
[mysqld]
port = %d
bind-address = 127.0.0.1
skip-name-resolve
performance_schema = OFF
datadir = %s
tmpdir = %s
log_error = %s
innodb_buffer_pool_size = %s
innodb_log_buffer_size = 1M
aria_pagecache_buffer_size = 1M
key_buffer_size = 64K
table_definition_cache = 64
max_connections = 25
table_open_cache = 128
tmp_table_size = 16M
max_heap_table_size = 16M
`, port, slash(dataDir), slash(tmpDir), slash(errLog), bufferPool)
}

func waitForMariaDBReady(ctx context.Context, adminExe string, port int, rootPW string, proc *ManagedProcess, timeout time.Duration) error {
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case exitErr := <-proc.WaitCh():
			return fmt.Errorf("mariadbd exited prematurely: %v", exitErr)
		default:
		}

		pingCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
		cmd := exec.CommandContext(pingCtx, adminExe,
			"--protocol=TCP",
			"--host=127.0.0.1",
			fmt.Sprintf("--port=%d", port),
			"--user=root",
			"--password="+rootPW,
			"ping",
		)
		cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
		out, err := cmd.CombinedOutput()
		cancel()
		if err == nil && strings.Contains(strings.ToLower(string(out)), "alive") {
			return nil
		}
		time.Sleep(150 * time.Millisecond)
	}
	return fmt.Errorf("timed out after %s waiting for mariadb-admin ping", timeout)
}

// Stop gracefully shuts down shared MariaDB via mariadb-admin shutdown.
func (m *MariaDBManager) Stop(ctx context.Context) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.stopLocked(ctx)
}

func (m *MariaDBManager) stopLocked(ctx context.Context) error {
	if m.proc == nil {
		return nil
	}
	proc := m.proc
	logFile := m.logFile
	branch := m.version
	port := m.port

	m.proc = nil
	m.logFile = nil

	if proc.Running() {
		if secrets, err := LoadOrCreateSecrets(m.paths.SecretsFile); err == nil {
			adminExe := filepath.Join(m.binDir(branch), "mariadb-admin.exe")
			shutCtx, cancel := context.WithTimeout(ctx, 8*time.Second)
			cmd := exec.CommandContext(shutCtx, adminExe,
				"--protocol=TCP",
				"--host=127.0.0.1",
				fmt.Sprintf("--port=%d", port),
				"--user=root",
				"--password="+secrets.MariaDBRootPassword,
				"shutdown",
			)
			cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
			_ = cmd.Run()
			cancel()
		}

		select {
		case <-proc.WaitCh():
		case <-time.After(10 * time.Second):
			_ = proc.Terminate()
			<-proc.WaitCh()
		}
	}

	if logFile != nil {
		_ = logFile.Close()
	}
	return nil
}

// Status returns live MariaDB status and measured RSS.
func (m *MariaDBManager) Status() ipc.ServiceStatusInfo {
	m.mu.Lock()
	defer m.mu.Unlock()

	info := ipc.ServiceStatusInfo{
		Name:      "mariadb",
		Version:   m.version,
		Port:      m.port,
		DataDir:   m.dataDir,
		LastError: m.lastErr,
	}
	if m.proc != nil && m.proc.Running() {
		info.Running = true
		info.PID = m.proc.PID()
		info.Endpoint = fmt.Sprintf("127.0.0.1:%d", m.port)
		info.RSSMB = ProcessRSSMB(info.PID)
	}
	return info
}

// PID returns the active mariadbd.exe PID or 0 if stopped.
func (m *MariaDBManager) PID() uint32 {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.proc != nil && m.proc.Running() {
		return m.proc.PID()
	}
	return 0
}

// RootPassword reads the DPAPI-encrypted root password (used internally by slpressd).
func (m *MariaDBManager) RootPassword() (string, error) {
	sec, err := LoadOrCreateSecrets(m.paths.SecretsFile)
	if err != nil {
		return "", err
	}
	return sec.MariaDBRootPassword, nil
}

func rotateLogIfOversized(path string, maxBytes int64, keep int) {
	fi, err := os.Stat(path)
	if err != nil || fi.Size() < maxBytes {
		return
	}
	for i := keep; i >= 1; i-- {
		dst := fmt.Sprintf("%s.%d", path, i)
		var src string
		if i == 1 {
			src = path
		} else {
			src = fmt.Sprintf("%s.%d", path, i-1)
		}
		_ = os.Remove(dst)
		_ = os.Rename(src, dst)
	}
}
