//go:build windows

package supervisor

import (
	"fmt"
	"math"
	"net"
	"path/filepath"
	"unsafe"

	"golang.org/x/sys/windows"
)

var (
	modKernel32Mem              = windows.NewLazySystemDLL("kernel32.dll")
	procK32GetProcessMemoryInfo = modKernel32Mem.NewProc("K32GetProcessMemoryInfo")
	modIPHlpAPI                 = windows.NewLazySystemDLL("iphlpapi.dll")
	procGetExtendedTcpTable     = modIPHlpAPI.NewProc("GetExtendedTcpTable")
)

type processMemoryCounters struct {
	CB                         uint32
	PageFaultCount             uint32
	PeakWorkingSetSize         uintptr
	WorkingSetSize             uintptr
	QuotaPeakPagedPoolUsage    uintptr
	QuotaPagedPoolUsage        uintptr
	QuotaPeakNonPagedPoolUsage uintptr
	QuotaNonPagedPoolUsage     uintptr
	PagefileUsage              uintptr
	PeakPagefileUsage          uintptr
}

// ProcessRSSBytes returns the current Working Set Size (RSS) in bytes for pid.
func ProcessRSSBytes(pid uint32) (uint64, error) {
	if pid == 0 {
		return 0, nil
	}
	h, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION|windows.PROCESS_VM_READ, false, pid)
	if err != nil {
		// Fall back to QUERY_LIMITED_INFORMATION only (sufficient on modern Windows).
		h, err = windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, pid)
		if err != nil {
			return 0, err
		}
	}
	defer windows.CloseHandle(h)

	var pmc processMemoryCounters
	pmc.CB = uint32(unsafe.Sizeof(pmc))
	r1, _, callErr := procK32GetProcessMemoryInfo.Call(
		uintptr(h),
		uintptr(unsafe.Pointer(&pmc)),
		uintptr(pmc.CB),
	)
	if r1 == 0 {
		return 0, callErr
	}
	return uint64(pmc.WorkingSetSize), nil
}

// ProcessRSSMB returns Working Set RSS in MiB rounded to 2 decimals.
func ProcessRSSMB(pid uint32) float64 {
	b, err := ProcessRSSBytes(pid)
	if err != nil {
		return 0
	}
	return round2(float64(b) / (1024 * 1024))
}

// SumRSSMB sums Working Set RSS in MiB across the given PIDs (ignoring zero/exited PIDs).
func SumRSSMB(pids ...uint32) float64 {
	var total uint64
	seen := make(map[uint32]struct{}, len(pids))
	for _, pid := range pids {
		if pid == 0 {
			continue
		}
		if _, dup := seen[pid]; dup {
			continue
		}
		seen[pid] = struct{}{}
		if b, err := ProcessRSSBytes(pid); err == nil {
			total += b
		}
	}
	return round2(float64(total) / (1024 * 1024))
}

func round2(v float64) float64 {
	return math.Round(v*100) / 100
}

// IsLocalPortFree returns true if 127.0.0.1:<port> can be bound right now.
func IsLocalPortFree(port int) bool {
	ln, err := net.Listen("tcp", fmt.Sprintf("127.0.0.1:%d", port))
	if err != nil {
		return false
	}
	_ = ln.Close()
	return true
}

// PickFreeLocalPort asks the OS for an unused localhost TCP port.
func PickFreeLocalPort() (int, error) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return 0, err
	}
	port := ln.Addr().(*net.TCPAddr).Port
	_ = ln.Close()
	return port, nil
}

// PickFreePortInRange finds the first free TCP port in [minPort, maxPort].
func PickFreePortInRange(minPort, maxPort int) (int, error) {
	for p := minPort; p <= maxPort; p++ {
		if IsLocalPortFree(p) {
			return p, nil
		}
	}
	return 0, fmt.Errorf("no free local port found in range %d-%d", minPort, maxPort)
}

type mibTCPRowOwnerPID struct {
	State      uint32
	LocalAddr  uint32
	LocalPort  uint32
	RemoteAddr uint32
	RemotePort uint32
	OwningPID  uint32
}

const (
	tcpTableOwnerPIDListener = 3
	afInet                   = 2
)

// DescribePortOwner returns a human-readable process name + PID owning a listening IPv4 TCP port, if detectable.
func DescribePortOwner(port int) string {
	var size uint32
	_, _, _ = procGetExtendedTcpTable.Call(0, uintptr(unsafe.Pointer(&size)), 0, afInet, tcpTableOwnerPIDListener, 0)
	if size == 0 {
		return "another process"
	}
	buf := make([]byte, size)
	r1, _, _ := procGetExtendedTcpTable.Call(
		uintptr(unsafe.Pointer(&buf[0])),
		uintptr(unsafe.Pointer(&size)),
		0,
		afInet,
		tcpTableOwnerPIDListener,
		0,
	)
	if r1 != 0 || len(buf) < 4 {
		return "another process"
	}
	count := *(*uint32)(unsafe.Pointer(&buf[0]))
	rowSize := unsafe.Sizeof(mibTCPRowOwnerPID{})
	for i := uint32(0); i < count; i++ {
		off := 4 + uintptr(i)*rowSize
		if off+rowSize > uintptr(len(buf)) {
			break
		}
		row := (*mibTCPRowOwnerPID)(unsafe.Pointer(&buf[off]))
		// LocalPort is stored in network byte order in the low 16 bits.
		p := int((row.LocalPort&0xFF)<<8 | (row.LocalPort>>8)&0xFF)
		if p == port {
			name := processBaseName(row.OwningPID)
			if name != "" {
				return fmt.Sprintf("%s (PID %d)", name, row.OwningPID)
			}
			return fmt.Sprintf("PID %d", row.OwningPID)
		}
	}
	return "another process"
}

func processBaseName(pid uint32) string {
	h, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, pid)
	if err != nil {
		return ""
	}
	defer windows.CloseHandle(h)
	buf := make([]uint16, 512)
	sz := uint32(len(buf))
	if err := windows.QueryFullProcessImageName(h, 0, &buf[0], &sz); err != nil {
		return ""
	}
	return filepath.Base(windows.UTF16ToString(buf[:sz]))
}
