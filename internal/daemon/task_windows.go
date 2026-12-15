//go:build windows

package daemon

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/xml"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"time"
	"unicode/utf16"

	"github.com/SleekEngine/sleeklocal-press/internal/config"
	"github.com/SleekEngine/sleeklocal-press/internal/ipc"
	"golang.org/x/sys/windows"
)

const (
	// TaskName is the per-user Windows Scheduled Task name (zero Admin required).
	TaskName = "SleekLocal-Press-Daemon"
)

// TaskInfo summarizes the state of the SleekLocal-Press-Daemon Scheduled Task.
type TaskInfo struct {
	Registered                  bool   `json:"registered"`
	TaskName                    string `json:"task_name"`
	Command                     string `json:"command,omitempty"`
	Arguments                   string `json:"arguments,omitempty"`
	ExecutionTimeLimit          string `json:"execution_time_limit,omitempty"`
	DisallowStartIfOnBatteries  bool   `json:"disallow_start_if_on_batteries"`
	StopIfGoingOnBatteries      bool   `json:"stop_if_going_on_batteries"`
	MultipleInstancesPolicy     string `json:"multiple_instances_policy,omitempty"`
	RestartInterval             string `json:"restart_interval,omitempty"`
	RestartCount                int    `json:"restart_count,omitempty"`
	StartAtLogon                bool   `json:"start_at_logon"`
	QueryError                  string `json:"query_error,omitempty"`
}

// StartResult reports how slpressd was launched and verified.
type StartResult struct {
	AlreadyRunning bool   `json:"already_running"`
	LaunchMode     string `json:"launch_mode"` // "already_running", "scheduled_task", "breakaway_fallback", "in_job_fallback"
	PID            uint32 `json:"pid"`
	DaemonExe      string `json:"daemon_exe"`
	PipeName       string `json:"pipe_name"`
	TaskRegistered bool   `json:"task_registered"`
	StartMs        int64  `json:"start_ms"`
	SandboxWarning string `json:"sandbox_warning,omitempty"`
}

// FindDaemonBinary resolves slpressd.exe next to the current executable (or in PATH as fallback).
func FindDaemonBinary() (string, error) {
	if self, err := os.Executable(); err == nil {
		dir := filepath.Dir(self)
		candidate := filepath.Join(dir, "slpressd.exe")
		if fi, statErr := os.Stat(candidate); statErr == nil && !fi.IsDir() {
			return candidate, nil
		}
	}
	if p, err := exec.LookPath("slpressd.exe"); err == nil {
		return filepath.Abs(p)
	}
	return "", ipc.NewError(
		ipc.CodeRuntimeMissing,
		"Could not locate slpressd.exe alongside slpress.exe.",
		"Build or install both slpress.exe and slpressd.exe into the same directory.",
		false,
	)
}

// BuildTaskXML generates the Task Scheduler 1.2 XML for the per-user SleekLocal-Press-Daemon task.
func BuildTaskXML(userSID, sleekdPath, workDir string) string {
	return BuildTaskXMLWithArgs(userSID, sleekdPath, "serve", workDir)
}

// BuildTaskXMLWithArgs generates Task Scheduler 1.2 XML with custom slpressd arguments (e.g. "serve" or "serve --tray").
func BuildTaskXMLWithArgs(userSID, sleekdPath, arguments, workDir string) string {
	return BuildTaskXMLFull(userSID, sleekdPath, arguments, workDir, false)
}

// BuildTaskXMLFull generates Task Scheduler 1.2 XML with optional Windows sign-in logon trigger.
func BuildTaskXMLFull(userSID, sleekdPath, arguments, workDir string, startAtLogon bool) string {
	if strings.TrimSpace(arguments) == "" {
		arguments = "serve"
	}
	esc := func(s string) string {
		var b bytes.Buffer
		_ = xml.EscapeText(&b, []byte(s))
		return b.String()
	}
	triggersXML := "<Triggers />"
	if startAtLogon {
		triggersXML = fmt.Sprintf(`<Triggers>
    <LogonTrigger>
      <Enabled>true</Enabled>
      <UserId>%s</UserId>
    </LogonTrigger>
  </Triggers>`, esc(userSID))
	}
	return fmt.Sprintf(`<?xml version="1.0" encoding="UTF-16"?>
<Task version="1.2" xmlns="http://schemas.microsoft.com/windows/2004/02/mit/task">
  <RegistrationInfo>
    <Description>SleekLocal background daemon (slpressd) — manages local WordPress runtimes outside transient shell/agent job sandboxes.</Description>
  </RegistrationInfo>
  %s
  <Principals>
    <Principal id="Author">
      <UserId>%s</UserId>
      <LogonType>InteractiveToken</LogonType>
      <RunLevel>LeastPrivilege</RunLevel>
    </Principal>
  </Principals>
  <Settings>
    <MultipleInstancesPolicy>IgnoreNew</MultipleInstancesPolicy>
    <DisallowStartIfOnBatteries>false</DisallowStartIfOnBatteries>
    <StopIfGoingOnBatteries>false</StopIfGoingOnBatteries>
    <AllowHardTerminate>true</AllowHardTerminate>
    <StartWhenAvailable>false</StartWhenAvailable>
    <RunOnlyIfNetworkAvailable>false</RunOnlyIfNetworkAvailable>
    <IdleSettings>
      <StopOnIdleEnd>false</StopOnIdleEnd>
      <RestartOnIdle>false</RestartOnIdle>
    </IdleSettings>
    <AllowStartOnDemand>true</AllowStartOnDemand>
    <Enabled>true</Enabled>
    <Hidden>true</Hidden>
    <RunOnlyIfIdle>false</RunOnlyIfIdle>
    <WakeToRun>false</WakeToRun>
    <ExecutionTimeLimit>PT0S</ExecutionTimeLimit>
    <Priority>5</Priority>
    <RestartOnFailure>
      <Interval>PT1M</Interval>
      <Count>3</Count>
    </RestartOnFailure>
  </Settings>
  <Actions Context="Author">
    <Exec>
      <Command>%s</Command>
      <Arguments>%s</Arguments>
      <WorkingDirectory>%s</WorkingDirectory>
    </Exec>
  </Actions>
</Task>
`, triggersXML, esc(userSID), esc(sleekdPath), esc(arguments), esc(workDir))
}

func encodeUTF16LEWithBOM(s string) []byte {
	units := utf16.Encode([]rune(s))
	out := make([]byte, 2+len(units)*2)
	out[0] = 0xFF
	out[1] = 0xFE
	for i, u := range units {
		binary.LittleEndian.PutUint16(out[2+i*2:], u)
	}
	return out
}

// RegisterScheduledTask creates or updates the per-user SleekLocal-Press-Daemon task (zero Admin required).
// Temporary XML is written strictly inside tmpDir (<SLPRESS_HOME>\tmp), never C:\Temp.
func RegisterScheduledTask(sleekdPath, workDir, tmpDir string) error {
	return RegisterScheduledTaskWithArgs(sleekdPath, "serve", workDir, tmpDir)
}

// RegisterScheduledTaskWithArgs creates or updates the per-user SleekLocal-Press-Daemon task with custom arguments.
func RegisterScheduledTaskWithArgs(sleekdPath, arguments, workDir, tmpDir string) error {
	// Preserve existing StartAtLogon preference if the task is already registered.
	existing := QueryScheduledTask()
	return RegisterScheduledTaskFull(sleekdPath, arguments, workDir, tmpDir, existing.StartAtLogon)
}

// RegisterScheduledTaskFull creates or updates the per-user SleekLocal-Press-Daemon task with explicit logon-trigger setting.
func RegisterScheduledTaskFull(sleekdPath, arguments, workDir, tmpDir string, startAtLogon bool) error {
	userSID, err := ipc.CurrentUserSIDString()
	if err != nil {
		return fmt.Errorf("resolve user SID for scheduled task: %w", err)
	}
	if err := os.MkdirAll(tmpDir, 0o700); err != nil {
		return fmt.Errorf("create tmp dir for task xml: %w", err)
	}
	xmlPath := filepath.Join(tmpDir, fmt.Sprintf("sleeklocal-task-%d.xml", os.Getpid()))
	xmlContent := BuildTaskXMLFull(userSID, sleekdPath, arguments, workDir, startAtLogon)
	if err := os.WriteFile(xmlPath, encodeUTF16LEWithBOM(xmlContent), 0o600); err != nil {
		return fmt.Errorf("write task xml: %w", err)
	}
	defer os.Remove(xmlPath)

	cmd := exec.Command("schtasks.exe", "/Create", "/TN", TaskName, "/XML", xmlPath, "/F")
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
	out, err := cmd.CombinedOutput()
	if err != nil {
		return fmt.Errorf("schtasks /Create %s failed: %v (%s)", TaskName, err, strings.TrimSpace(string(out)))
	}
	return nil
}

// SetStartAtLogon updates SleekLocal-Press-Daemon Scheduled Task to start in the tray at Windows sign-in (or on-demand only).
func SetStartAtLogon(sleekdPath, workDir, tmpDir string, enabled bool) error {
	args := "serve"
	if enabled {
		args = "serve --tray"
	}
	return RegisterScheduledTaskFull(sleekdPath, args, workDir, tmpDir, enabled)
}

// DeleteScheduledTask removes SleekLocal-Press-Daemon from Task Scheduler.
func DeleteScheduledTask() error {
	cmd := exec.Command("schtasks.exe", "/Delete", "/TN", TaskName, "/F")
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
	out, err := cmd.CombinedOutput()
	if err != nil {
		msg := strings.TrimSpace(string(out))
		if strings.Contains(strings.ToLower(msg), "cannot find") {
			return nil
		}
		return fmt.Errorf("schtasks /Delete %s failed: %v (%s)", TaskName, err, msg)
	}
	return nil
}

// QueryScheduledTask inspects SleekLocal-Press-Daemon XML via schtasks /Query.
func QueryScheduledTask() TaskInfo {
	info := TaskInfo{TaskName: TaskName}
	cmd := exec.Command("schtasks.exe", "/Query", "/TN", TaskName, "/XML")
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
	out, err := cmd.CombinedOutput()
	if err != nil {
		info.QueryError = strings.TrimSpace(string(out))
		return info
	}

	raw := decodeTaskXMLBytes(out)
	// After decoding UTF-16LE bytes to UTF-8, normalize the XML declaration so Go's encoding/xml parses it without a CharsetReader.
	raw = strings.Replace(raw, `encoding="UTF-16"`, `encoding="UTF-8"`, 1)
	raw = strings.Replace(raw, `encoding="utf-16"`, `encoding="UTF-8"`, 1)
	var parsed struct {
		Triggers struct {
			LogonTrigger []struct {
				Enabled string `xml:"Enabled"`
			} `xml:"LogonTrigger"`
		} `xml:"Triggers"`
		Settings struct {
			MultipleInstancesPolicy    string `xml:"MultipleInstancesPolicy"`
			DisallowStartIfOnBatteries bool   `xml:"DisallowStartIfOnBatteries"`
			StopIfGoingOnBatteries     bool   `xml:"StopIfGoingOnBatteries"`
			ExecutionTimeLimit         string `xml:"ExecutionTimeLimit"`
			RestartOnFailure           struct {
				Interval string `xml:"Interval"`
				Count    int    `xml:"Count"`
			} `xml:"RestartOnFailure"`
		} `xml:"Settings"`
		Actions struct {
			Exec struct {
				Command   string `xml:"Command"`
				Arguments string `xml:"Arguments"`
			} `xml:"Exec"`
		} `xml:"Actions"`
	}
	if err := xml.Unmarshal([]byte(raw), &parsed); err != nil {
		info.Registered = true
		info.QueryError = fmt.Sprintf("parse task xml: %v", err)
		return info
	}

	info.Registered = true
	for _, lt := range parsed.Triggers.LogonTrigger {
		if !strings.EqualFold(strings.TrimSpace(lt.Enabled), "false") {
			info.StartAtLogon = true
		}
	}
	info.Command = strings.TrimSpace(parsed.Actions.Exec.Command)
	info.Arguments = strings.TrimSpace(parsed.Actions.Exec.Arguments)
	info.ExecutionTimeLimit = strings.TrimSpace(parsed.Settings.ExecutionTimeLimit)
	info.DisallowStartIfOnBatteries = parsed.Settings.DisallowStartIfOnBatteries
	info.StopIfGoingOnBatteries = parsed.Settings.StopIfGoingOnBatteries
	info.MultipleInstancesPolicy = strings.TrimSpace(parsed.Settings.MultipleInstancesPolicy)
	info.RestartInterval = strings.TrimSpace(parsed.Settings.RestartOnFailure.Interval)
	info.RestartCount = parsed.Settings.RestartOnFailure.Count
	return info
}

func decodeTaskXMLBytes(b []byte) string {
	// schtasks /Query /XML outputs UTF-16LE with or without BOM depending on codepage, or UTF-8.
	if len(b) >= 2 && b[0] == 0xFF && b[1] == 0xFE {
		u := make([]uint16, (len(b)-2)/2)
		for i := range u {
			u[i] = binary.LittleEndian.Uint16(b[2+i*2:])
		}
		return string(utf16.Decode(u))
	}
	if len(b) >= 4 && b[1] == 0x00 && b[3] == 0x00 {
		u := make([]uint16, len(b)/2)
		for i := range u {
			u[i] = binary.LittleEndian.Uint16(b[i*2:])
		}
		return string(utf16.Decode(u))
	}
	return string(b)
}

// StartOptions controls how StartDaemonWithConfig launches slpressd.
type StartOptions struct {
	TrayMode     bool
	RegisterTask bool // Only true for explicit `daemon start --tray`, init, installer, or Desktop autostart toggle.
}

// StartDaemon ensures slpressd is running and reachable over the verified Named Pipe
// without registering a permanent Scheduled Task.
func StartDaemon(ctx context.Context, paths config.Paths, sleekdPath string) (StartResult, error) {
	return StartDaemonWithConfig(ctx, paths, sleekdPath, StartOptions{TrayMode: false, RegisterTask: false})
}

// StartDaemonWithOptions ensures slpressd is running (optionally hosting the Windows System Tray icon).
// Only registers the per-user Scheduled Task when trayMode is explicitly requested (e.g. `slpress daemon start --tray`).
func StartDaemonWithOptions(ctx context.Context, paths config.Paths, sleekdPath string, trayMode bool) (StartResult, error) {
	return StartDaemonWithConfig(ctx, paths, sleekdPath, StartOptions{TrayMode: trayMode, RegisterTask: trayMode})
}

// StartDaemonWithConfig ensures slpressd is running with explicit control over tray hosting and Scheduled Task registration.
// Launch order:
// 1. Existing verified slpressd on Named Pipe
// 2. Per-user Scheduled Task SleekLocal-Press-Daemon (registered only when opts.RegisterTask is true, or reused if already registered for the exact sleekdPath)
// 3. Detached process with CREATE_BREAKAWAY_FROM_JOB fallback
// 4. In-job detached fallback with explicit SANDBOX_BLOCKED warning
func StartDaemonWithConfig(ctx context.Context, paths config.Paths, sleekdPath string, opts StartOptions) (StartResult, error) {
	startT := time.Now()
	if sleekdPath == "" {
		var err error
		sleekdPath, err = FindDaemonBinary()
		if err != nil {
			return StartResult{}, err
		}
	}
	sleekdPath, _ = filepath.Abs(sleekdPath)
	trayMode := opts.TrayMode
	taskArgs := "serve"
	if trayMode {
		taskArgs = "serve --tray"
	}

	clientOpts := ipc.ClientOptions{
		PipeName:           ipc.DefaultPipeName,
		ExpectedServerPath: sleekdPath,
		DialTimeout:        500 * time.Millisecond,
	}

	// 1. Already running?
	var st ipc.DaemonStatusInfo
	if ident, err := ipc.CallPipe(ctx, clientOpts, ipc.OpDaemonStatus, nil, &st); err == nil && st.Running {
		ti := QueryScheduledTask()
		return StartResult{
			AlreadyRunning: true,
			LaunchMode:     "already_running",
			PID:            ident.PID,
			DaemonExe:      ident.ExePath,
			PipeName:       ipc.DefaultPipeName,
			TaskRegistered: ti.Registered,
			StartMs:        time.Since(startT).Milliseconds(),
		}, nil
	}

	// 2. Use per-user Scheduled Task ONLY when explicitly requested (opts.RegisterTask)
	// OR when an existing task already points to this exact slpressd binary (never silently registering a new task on CLI auto-start).
	taskRegistered := false
	var taskErr error
	tryScheduledTask := false
	if opts.RegisterTask {
		if err := RegisterScheduledTaskWithArgs(sleekdPath, taskArgs, paths.Home, paths.TmpDir); err == nil {
			taskRegistered = true
			tryScheduledTask = true
		} else {
			taskErr = err
		}
	} else {
		ti := QueryScheduledTask()
		if ti.Registered && strings.EqualFold(filepath.Clean(ti.Command), filepath.Clean(sleekdPath)) {
			taskRegistered = true
			tryScheduledTask = true
		}
	}
	if tryScheduledTask {
		runCmd := exec.Command("schtasks.exe", "/Run", "/TN", TaskName)
		runCmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
		out, runErr := runCmd.CombinedOutput()
		if runErr == nil {
			if ident, waitErr := waitForPipeReady(ctx, clientOpts, 6*time.Second); waitErr == nil {
				return StartResult{
					LaunchMode:     "scheduled_task",
					PID:            ident.PID,
					DaemonExe:      ident.ExePath,
					PipeName:       ipc.DefaultPipeName,
					TaskRegistered: true,
					StartMs:        time.Since(startT).Milliseconds(),
				}, nil
			} else {
				taskErr = fmt.Errorf("scheduled task launched but pipe not ready: %w", waitErr)
			}
		} else {
			taskErr = fmt.Errorf("schtasks /Run failed: %v (%s)", runErr, strings.TrimSpace(string(out)))
		}
	}

	// 3. Fallback: launch detached with CREATE_BREAKAWAY_FROM_JOB.
	launchMode := "breakaway_fallback"
	sandboxWarning := ""
	if taskErr != nil {
		sandboxWarning = fmt.Sprintf("Scheduled Task launch unavailable (%v); used CREATE_BREAKAWAY_FROM_JOB fallback.", taskErr)
	}

	err := spawnDetachedDaemon(sleekdPath, paths.Home, true, trayMode)
	if err != nil {
		// 4. Final fallback: parent Job Object blocks CREATE_BREAKAWAY_FROM_JOB.
		launchMode = "in_job_fallback"
		sandboxWarning = fmt.Sprintf("SANDBOX_BLOCKED: Scheduled Task unavailable (%v) and CREATE_BREAKAWAY_FROM_JOB was blocked (%v). Running slpressd inside parent job; background sites may terminate when this shell/agent exits.", taskErr, err)
		if err2 := spawnDetachedDaemon(sleekdPath, paths.Home, false, trayMode); err2 != nil {
			return StartResult{}, ipc.NewError(
				ipc.CodeSandboxBlocked,
				fmt.Sprintf("Failed to launch slpressd via Scheduled Task (%v) and direct spawn (%v).", taskErr, err2),
				"Start `slpress daemon start` from a regular Windows terminal or verify Task Scheduler service is running.",
				true,
			)
		}
	}

	ident, waitErr := waitForPipeReady(ctx, clientOpts, 8*time.Second)
	if waitErr != nil {
		return StartResult{}, ipc.NewError(
			ipc.CodeDaemonUnreachable,
			fmt.Sprintf("slpressd started (%s) but Named Pipe %s did not become ready: %v", launchMode, ipc.DefaultPipeName, waitErr),
			fmt.Sprintf("Check %s\\logs\\slpressd.log for startup errors.", paths.Home),
			true,
		)
	}

	return StartResult{
		LaunchMode:     launchMode,
		PID:            ident.PID,
		DaemonExe:      ident.ExePath,
		PipeName:       ipc.DefaultPipeName,
		TaskRegistered: taskRegistered,
		StartMs:        time.Since(startT).Milliseconds(),
		SandboxWarning: sandboxWarning,
	}, nil
}

func spawnDetachedDaemon(sleekdPath, workDir string, breakaway, trayMode bool) error {
	flags := uint32(windows.DETACHED_PROCESS | windows.CREATE_NEW_PROCESS_GROUP | windows.CREATE_NO_WINDOW)
	if breakaway {
		flags |= windows.CREATE_BREAKAWAY_FROM_JOB
	}
	args := []string{"serve"}
	if trayMode {
		args = append(args, "--tray")
	}
	cmd := exec.Command(sleekdPath, args...)
	cmd.Dir = workDir
	cmd.SysProcAttr = &syscall.SysProcAttr{
		CreationFlags: flags,
		HideWindow:    true,
	}
	if err := cmd.Start(); err != nil {
		return err
	}
	_ = cmd.Process.Release()
	return nil
}

func waitForPipeReady(ctx context.Context, opts ipc.ClientOptions, timeout time.Duration) (ipc.ServerIdentity, error) {
	deadline := time.Now().Add(timeout)
	var lastErr error
	for time.Now().Before(deadline) {
		if ctx.Err() != nil {
			return ipc.ServerIdentity{}, ctx.Err()
		}
		var st ipc.DaemonStatusInfo
		ident, err := ipc.CallPipe(ctx, opts, ipc.OpDaemonStatus, nil, &st)
		if err == nil && st.Running {
			return ident, nil
		}
		lastErr = err
		time.Sleep(100 * time.Millisecond)
	}
	if lastErr == nil {
		lastErr = errors.New("timeout waiting for daemon pipe")
	}
	return ipc.ServerIdentity{}, lastErr
}

// WaitForProcessExit blocks until pid exits or timeout elapses.
// Guarantees slpressd (and its Windows Job Object children like mariadbd) have fully exited before returning.
func WaitForProcessExit(pid uint32, timeout time.Duration) bool {
	if pid == 0 {
		return true
	}
	h, err := windows.OpenProcess(windows.SYNCHRONIZE, false, pid)
	if err != nil {
		// Process already exited.
		return true
	}
	defer windows.CloseHandle(h)

	ms := uint32(timeout.Milliseconds())
	if ms == 0 {
		ms = 1
	}
	res, err := windows.WaitForSingleObject(h, ms)
	return err == nil && res == windows.WAIT_OBJECT_0
}
