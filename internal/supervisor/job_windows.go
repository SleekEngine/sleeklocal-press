//go:build windows

package supervisor

import (
	"errors"
	"fmt"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"unicode/utf16"
	"unsafe"

	"golang.org/x/sys/windows"
)

// Job owns a Windows Job Object configured with JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE.
// Closing the Job Object (or exiting slpressd) automatically terminates every assigned child process tree.
type Job struct {
	mu     sync.Mutex
	handle windows.Handle
	closed bool
}

// NewJob creates a Windows Job Object with JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE.
func NewJob() (*Job, error) {
	h, err := windows.CreateJobObject(nil, nil)
	if err != nil {
		return nil, fmt.Errorf("CreateJobObject: %w", err)
	}

	var info windows.JOBOBJECT_EXTENDED_LIMIT_INFORMATION
	info.BasicLimitInformation.LimitFlags = windows.JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE
	if _, err := windows.SetInformationJobObject(
		h,
		windows.JobObjectExtendedLimitInformation,
		uintptr(unsafe.Pointer(&info)),
		uint32(unsafe.Sizeof(info)),
	); err != nil {
		_ = windows.CloseHandle(h)
		return nil, fmt.Errorf("SetInformationJobObject(KILL_ON_JOB_CLOSE): %w", err)
	}

	return &Job{handle: h}, nil
}

// Close closes the Job Object handle, terminating every child process still inside the job.
func (j *Job) Close() error {
	if j == nil {
		return nil
	}
	j.mu.Lock()
	defer j.mu.Unlock()
	if j.closed || j.handle == 0 {
		return nil
	}
	j.closed = true
	err := windows.CloseHandle(j.handle)
	j.handle = 0
	return err
}

// ProcessSpec describes a child process to spawn suspended inside the Job Object.
type ProcessSpec struct {
	ExePath string
	Args    []string
	Dir     string
	Env     []string
	Stdout  *os.File // Optional; defaults to NUL
	Stderr  *os.File // Optional; defaults to NUL
}

// ManagedProcess wraps a child process started atomically inside a Job Object
// (CREATE_SUSPENDED -> AssignProcessToJobObject -> ResumeThread) with a SINGLE wait-owner goroutine.
type ManagedProcess struct {
	pid        uint32
	procHandle windows.Handle
	mu         sync.Mutex
	exited     atomic.Bool
	exitCode   atomic.Uint32
	done       chan error
}

// StartProcess creates a child process suspended, assigns it to the Job Object before its first instruction runs,
// resumes the main thread, and starts a single wait-owner goroutine.
func (j *Job) StartProcess(spec ProcessSpec) (*ManagedProcess, error) {
	j.mu.Lock()
	jobHandle := j.handle
	closed := j.closed
	j.mu.Unlock()
	if closed || jobHandle == 0 {
		return nil, errors.New("job object is closed")
	}

	appName, err := windows.UTF16PtrFromString(spec.ExePath)
	if err != nil {
		return nil, fmt.Errorf("encode exe path: %w", err)
	}
	cmdLineStr := buildCommandLine(spec.ExePath, spec.Args)
	cmdLineUTF16, err := windows.UTF16FromString(cmdLineStr)
	if err != nil {
		return nil, fmt.Errorf("encode command line: %w", err)
	}

	var dirPtr *uint16
	if spec.Dir != "" {
		dirPtr, err = windows.UTF16PtrFromString(spec.Dir)
		if err != nil {
			return nil, fmt.Errorf("encode work dir: %w", err)
		}
	}

	var envPtr *uint16
	var envBlock []uint16
	if len(spec.Env) > 0 {
		envBlock = buildEnvBlockUTF16(spec.Env)
		envPtr = &envBlock[0]
	}

	// Open NUL for any unspecified stdio stream so child processes never inherit console handles.
	nulIn, err := os.OpenFile(os.DevNull, os.O_RDONLY, 0)
	if err != nil {
		return nil, fmt.Errorf("open NUL stdin: %w", err)
	}
	defer nulIn.Close()

	var nulOut *os.File
	stdoutFile := spec.Stdout
	stderrFile := spec.Stderr
	if stdoutFile == nil || stderrFile == nil {
		nulOut, err = os.OpenFile(os.DevNull, os.O_WRONLY, 0)
		if err != nil {
			return nil, fmt.Errorf("open NUL stdout/stderr: %w", err)
		}
		defer nulOut.Close()
		if stdoutFile == nil {
			stdoutFile = nulOut
		}
		if stderrFile == nil {
			stderrFile = nulOut
		}
	}

	curProc := windows.CurrentProcess()
	dupHandle := func(f *os.File) (windows.Handle, error) {
		var h windows.Handle
		if err := windows.DuplicateHandle(curProc, windows.Handle(f.Fd()), curProc, &h, 0, true, windows.DUPLICATE_SAME_ACCESS); err != nil {
			return 0, err
		}
		return h, nil
	}

	hIn, err := dupHandle(nulIn)
	if err != nil {
		return nil, fmt.Errorf("dup stdin handle: %w", err)
	}
	defer windows.CloseHandle(hIn)

	hOut, err := dupHandle(stdoutFile)
	if err != nil {
		return nil, fmt.Errorf("dup stdout handle: %w", err)
	}
	defer windows.CloseHandle(hOut)

	hErr, err := dupHandle(stderrFile)
	if err != nil {
		return nil, fmt.Errorf("dup stderr handle: %w", err)
	}
	defer windows.CloseHandle(hErr)

	// Restrict handle inheritance strictly to {hIn, hOut, hErr} so state.db & Named Pipe handles never leak into children.
	attrList, err := windows.NewProcThreadAttributeList(1)
	if err != nil {
		return nil, fmt.Errorf("NewProcThreadAttributeList: %w", err)
	}
	defer attrList.Delete()

	inheritList := []windows.Handle{hIn, hOut, hErr}
	if err := attrList.Update(
		windows.PROC_THREAD_ATTRIBUTE_HANDLE_LIST,
		unsafe.Pointer(&inheritList[0]),
		uintptr(len(inheritList))*unsafe.Sizeof(inheritList[0]),
	); err != nil {
		return nil, fmt.Errorf("UpdateProcThreadAttribute(HANDLE_LIST): %w", err)
	}

	var si windows.StartupInfoEx
	si.Cb = uint32(unsafe.Sizeof(si))
	si.Flags = windows.STARTF_USESTDHANDLES | windows.STARTF_USESHOWWINDOW
	si.ShowWindow = windows.SW_HIDE
	si.StdInput = hIn
	si.StdOutput = hOut
	si.StdErr = hErr
	si.ProcThreadAttributeList = attrList.List()

	var pi windows.ProcessInformation
	creationFlags := uint32(
		windows.CREATE_SUSPENDED |
			windows.CREATE_NO_WINDOW |
			windows.CREATE_UNICODE_ENVIRONMENT |
			windows.EXTENDED_STARTUPINFO_PRESENT,
	)

	if err := windows.CreateProcess(
		appName,
		&cmdLineUTF16[0],
		nil,
		nil,
		true, // inherit ONLY handles listed in PROC_THREAD_ATTRIBUTE_HANDLE_LIST
		creationFlags,
		envPtr,
		dirPtr,
		&si.StartupInfo,
		&pi,
	); err != nil {
		return nil, fmt.Errorf("CreateProcess(%s): %w", spec.ExePath, err)
	}

	// Assign to Job Object BEFORE ResumeThread so zero child/grandchild race window exists.
	if err := windows.AssignProcessToJobObject(jobHandle, pi.Process); err != nil {
		_ = windows.TerminateProcess(pi.Process, 1)
		_ = windows.CloseHandle(pi.Thread)
		_ = windows.CloseHandle(pi.Process)
		return nil, fmt.Errorf("AssignProcessToJobObject(%s, pid=%d): %w", spec.ExePath, pi.ProcessId, err)
	}

	if _, err := windows.ResumeThread(pi.Thread); err != nil {
		_ = windows.TerminateProcess(pi.Process, 1)
		_ = windows.CloseHandle(pi.Thread)
		_ = windows.CloseHandle(pi.Process)
		return nil, fmt.Errorf("ResumeThread(%s, pid=%d): %w", spec.ExePath, pi.ProcessId, err)
	}
	_ = windows.CloseHandle(pi.Thread)

	mp := &ManagedProcess{
		pid:        pi.ProcessId,
		procHandle: pi.Process,
		done:       make(chan error, 1),
	}

	// Single wait-owner goroutine (hardening invariant).
	go func() {
		_, waitErr := windows.WaitForSingleObject(pi.Process, windows.INFINITE)
		var code uint32
		if waitErr == nil {
			_ = windows.GetExitCodeProcess(pi.Process, &code)
		}
		mp.exitCode.Store(code)
		mp.exited.Store(true)

		mp.mu.Lock()
		h := mp.procHandle
		mp.procHandle = 0
		mp.mu.Unlock()
		if h != 0 {
			_ = windows.CloseHandle(h)
		}

		if waitErr != nil {
			mp.done <- waitErr
		} else if code != 0 {
			mp.done <- fmt.Errorf("process exited with code %d", code)
		} else {
			mp.done <- nil
		}
		close(mp.done)
	}()

	return mp, nil
}

// PID returns the OS process ID.
func (p *ManagedProcess) PID() uint32 {
	if p == nil {
		return 0
	}
	return p.pid
}

// Running reports whether the process has not yet exited.
func (p *ManagedProcess) Running() bool {
	return p != nil && !p.exited.Load()
}

// WaitCh returns the channel closed when the process exits.
func (p *ManagedProcess) WaitCh() <-chan error {
	return p.done
}

// Terminate forcefully terminates the process if still running.
func (p *ManagedProcess) Terminate() error {
	if p == nil || p.exited.Load() {
		return nil
	}
	p.mu.Lock()
	h := p.procHandle
	p.mu.Unlock()
	if h == 0 {
		return nil
	}
	err := windows.TerminateProcess(h, 1)
	if errors.Is(err, windows.ERROR_ACCESS_DENIED) && p.exited.Load() {
		return nil
	}
	return err
}

func buildCommandLine(exe string, args []string) string {
	parts := make([]string, 0, 1+len(args))
	parts = append(parts, windows.EscapeArg(exe))
	for _, a := range args {
		parts = append(parts, windows.EscapeArg(a))
	}
	return strings.Join(parts, " ")
}

func buildEnvBlockUTF16(env []string) []uint16 {
	var out []uint16
	for _, kv := range env {
		if kv == "" {
			continue
		}
		out = append(out, utf16.Encode([]rune(kv))...)
		out = append(out, 0)
	}
	if len(out) == 0 {
		out = append(out, 0)
	}
	out = append(out, 0)
	return out
}

// MergeEnv overlays overrides (case-insensitive on Windows) onto base environment variables.
func MergeEnv(base []string, overrides map[string]string) []string {
	out := make([]string, 0, len(base)+len(overrides))
	for _, kv := range base {
		k, _, ok := strings.Cut(kv, "=")
		if !ok {
			continue
		}
		skip := false
		for okKey := range overrides {
			if strings.EqualFold(k, okKey) {
				skip = true
				break
			}
		}
		if !skip {
			out = append(out, kv)
		}
	}
	for k, v := range overrides {
		out = append(out, k+"="+v)
	}
	return out
}
