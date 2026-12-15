//go:build windows

// Package tray implements a pure-Go (CGO_ENABLED=0) Windows System Tray icon and native popup menu
// using Win32 Shell_NotifyIconW directly via golang.org/x/sys/windows (zero GCC/MSVC dependencies).
package tray

import (
	"fmt"
	"runtime"
	"sync"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
)

const (
	wmUser          = 0x0400
	wmTrayCallback  = wmUser + 101
	wmDestroy       = 0x0002
	wmClose         = 0x0010
	wmCommand       = 0x0111
	wmLButtonUp     = 0x0202
	wmLButtonDblClk = 0x0203
	wmRButtonUp     = 0x0205
	wmContextMenu   = 0x007B

	nimAdd    = 0x00000000
	nimModify = 0x00000001
	nimDelete = 0x00000002

	nifMessage = 0x00000001
	nifIcon    = 0x00000002
	nifTip     = 0x00000004

	mfString    = 0x00000000
	mfGrayed    = 0x00000001
	mfDisabled  = 0x00000002
	mfSeparator = 0x00000800

	tpmRightButton = 0x0002
	tpmBottomAlign = 0x0020
	tpmReturnCmd   = 0x0100
	tpmNonotify    = 0x0080

	swRestore = 9
	swShow    = 5

	// Menu command IDs
	cmdOpenDashboard = 1001
	cmdStopAll       = 1002
	cmdQuit          = 1003
	cmdSiteBase      = 2000
	maxMenuSites     = 25
)

var (
	modUser32   = windows.NewLazySystemDLL("user32.dll")
	modShell32  = windows.NewLazySystemDLL("shell32.dll")
	modKernel32 = windows.NewLazySystemDLL("kernel32.dll")

	procRegisterClassExW          = modUser32.NewProc("RegisterClassExW")
	procUnregisterClassW          = modUser32.NewProc("UnregisterClassW")
	procCreateWindowExW           = modUser32.NewProc("CreateWindowExW")
	procDestroyWindow             = modUser32.NewProc("DestroyWindow")
	procDefWindowProcW            = modUser32.NewProc("DefWindowProcW")
	procGetMessageW               = modUser32.NewProc("GetMessageW")
	procTranslateMessage          = modUser32.NewProc("TranslateMessage")
	procDispatchMessageW          = modUser32.NewProc("DispatchMessageW")
	procPostMessageW              = modUser32.NewProc("PostMessageW")
	procPostQuitMessage           = modUser32.NewProc("PostQuitMessage")
	procRegisterWindowMessageW    = modUser32.NewProc("RegisterWindowMessageW")
	procCreatePopupMenu           = modUser32.NewProc("CreatePopupMenu")
	procDestroyMenu               = modUser32.NewProc("DestroyMenu")
	procAppendMenuW               = modUser32.NewProc("AppendMenuW")
	procSetMenuDefaultItem        = modUser32.NewProc("SetMenuDefaultItem")
	procTrackPopupMenuEx          = modUser32.NewProc("TrackPopupMenuEx")
	procSetForegroundWindow       = modUser32.NewProc("SetForegroundWindow")
	procGetCursorPos              = modUser32.NewProc("GetCursorPos")
	procCreateIconFromResourceEx  = modUser32.NewProc("CreateIconFromResourceEx")
	procDestroyIcon               = modUser32.NewProc("DestroyIcon")
	procFindWindowW               = modUser32.NewProc("FindWindowW")
	procShowWindow                = modUser32.NewProc("ShowWindow")
	procShellNotifyIconW          = modShell32.NewProc("Shell_NotifyIconW")
	procGetModuleHandleW          = modKernel32.NewProc("GetModuleHandleW")
)

type wndClassExW struct {
	CbSize        uint32
	Style         uint32
	LpfnWndProc   uintptr
	CbClsExtra    int32
	CbWndExtra    int32
	HInstance     uintptr
	HIcon         uintptr
	HCursor       uintptr
	HbrBackground uintptr
	LpszMenuName  *uint16
	LpszClassName *uint16
	HIconSm       uintptr
}

type point struct {
	X int32
	Y int32
}

type msg struct {
	HWnd    uintptr
	Message uint32
	WParam  uintptr
	LParam  uintptr
	Time    uint32
	Pt      point
}

type notifyIconDataW struct {
	CbSize           uint32
	HWnd             uintptr
	UID              uint32
	UFlags           uint32
	UCallbackMessage uint32
	HIcon            uintptr
	SzTip            [128]uint16
	DwState          uint32
	DwStateMask      uint32
	SzInfo           [256]uint16
	UVersion         uint32
	SzInfoTitle      [64]uint16
	DwInfoFlags      uint32
	GuidItem         windows.GUID
	HBalloonIcon     uintptr
}

// SiteItem is a lightweight snapshot of a site shown in the Windows System Tray menu.
type SiteItem struct {
	Slug    string
	Running bool
	URL     string
}

// Snapshot is queried fresh each time the user opens the tray menu.
type Snapshot struct {
	RunningSites int
	TotalSites   int
	TotalRAMMB   float64
	Sites        []SiteItem
}

// Callbacks wires tray user actions back into slpressd.
type Callbacks struct {
	GetSnapshot   func() Snapshot
	OpenDashboard func()
	ToggleSite    func(slug string, start bool)
	StopAllSites  func()
	QuitDaemon    func()
	OnError       func(error)
}

// Tray owns the pure-Go Win32 tray icon and message loop.
type Tray struct {
	cb Callbacks

	mu               sync.Mutex
	hwnd             uintptr
	hicon            uintptr
	hinst            uintptr
	className        *uint16
	taskbarCreatedID uint32
	running          bool
	stopped          bool
	done             chan struct{}
}

var (
	activeTrayMu sync.RWMutex
	activeTrays  = map[uintptr]*Tray{}
	wndProcOnce  sync.Once
	wndProcPtr   uintptr
)

// Start launches the Win32 System Tray icon on a dedicated OS-locked thread and waits until the icon is registered.
func Start(cb Callbacks) (*Tray, error) {
	t := &Tray{
		cb:   cb,
		done: make(chan struct{}),
	}

	ready := make(chan error, 1)
	go t.runLoop(ready)
	if err := <-ready; err != nil {
		return nil, err
	}
	return t, nil
}

// Stop removes the tray icon and terminates the Win32 message loop cleanly.
func (t *Tray) Stop() {
	if t == nil {
		return
	}
	t.mu.Lock()
	if t.stopped {
		t.mu.Unlock()
		return
	}
	t.stopped = true
	hwnd := t.hwnd
	t.mu.Unlock()

	if hwnd != 0 {
		_, _, _ = procPostMessageW.Call(hwnd, wmClose, 0, 0)
	}
	<-t.done
}

// FocusWindowByTitle brings an already-open desktop window with the given title to the foreground.
// Returns true if an existing window was found and restored.
func FocusWindowByTitle(title string) bool {
	titlePtr, err := windows.UTF16PtrFromString(title)
	if err != nil {
		return false
	}
	hwnd, _, _ := procFindWindowW.Call(0, uintptr(unsafe.Pointer(titlePtr)))
	if hwnd == 0 {
		return false
	}
	_, _, _ = procShowWindow.Call(hwnd, swRestore)
	_, _, _ = procShowWindow.Call(hwnd, swShow)
	_, _, _ = procSetForegroundWindow.Call(hwnd)
	return true
}

func (t *Tray) runLoop(ready chan<- error) {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	defer close(t.done)

	hinst, _, _ := procGetModuleHandleW.Call(0)
	t.hinst = hinst

	// Create 32x32 HICON directly from embedded official SleekLocal .ico (zero temp files).
	iconData, iconDim := AppIconResource(32)
	if len(iconData) == 0 {
		ready <- fmt.Errorf("embedded sleeklocal.ico resource unavailable")
		return
	}
	hicon, _, iconErr := procCreateIconFromResourceEx.Call(
		uintptr(unsafe.Pointer(&iconData[0])),
		uintptr(len(iconData)),
		1,          // fIcon = TRUE
		0x00030000, // version
		uintptr(iconDim),
		uintptr(iconDim),
		0, // LR_DEFAULTCOLOR
	)
	if hicon == 0 {
		ready <- fmt.Errorf("create tray icon: %v", iconErr)
		return
	}
	t.hicon = hicon
	defer func() {
		_, _, _ = procDestroyIcon.Call(hicon)
	}()

	wndProcOnce.Do(func() {
		wndProcPtr = syscall.NewCallback(trayWndProc)
	})

	clsName, err := windows.UTF16PtrFromString(fmt.Sprintf("SleekLocalPressTrayClass_%d", windows.GetCurrentProcessId()))
	if err != nil {
		ready <- err
		return
	}
	t.className = clsName

	wc := wndClassExW{
		CbSize:        uint32(unsafe.Sizeof(wndClassExW{})),
		LpfnWndProc:   wndProcPtr,
		HInstance:     hinst,
		HIcon:         hicon,
		HIconSm:       hicon,
		LpszClassName: clsName,
	}
	atom, _, regErr := procRegisterClassExW.Call(uintptr(unsafe.Pointer(&wc)))
	if atom == 0 {
		ready <- fmt.Errorf("RegisterClassExW: %v", regErr)
		return
	}
	defer func() {
		_, _, _ = procUnregisterClassW.Call(uintptr(unsafe.Pointer(clsName)), hinst)
	}()

	winTitle, _ := windows.UTF16PtrFromString("SleekLocal Press Tray")
	hwnd, _, winErr := procCreateWindowExW.Call(
		0,
		uintptr(unsafe.Pointer(clsName)),
		uintptr(unsafe.Pointer(winTitle)),
		0,
		0, 0, 0, 0,
		0, 0, hinst, 0,
	)
	if hwnd == 0 {
		ready <- fmt.Errorf("CreateWindowExW: %v", winErr)
		return
	}

	taskbarMsgName, _ := windows.UTF16PtrFromString("TaskbarCreated")
	tbID, _, _ := procRegisterWindowMessageW.Call(uintptr(unsafe.Pointer(taskbarMsgName)))

	t.mu.Lock()
	t.hwnd = hwnd
	t.taskbarCreatedID = uint32(tbID)
	t.running = true
	t.mu.Unlock()

	activeTrayMu.Lock()
	activeTrays[hwnd] = t
	activeTrayMu.Unlock()
	defer func() {
		activeTrayMu.Lock()
		delete(activeTrays, hwnd)
		activeTrayMu.Unlock()
	}()

	if err := t.addNotifyIcon("SleekLocal Press - Local WordPress Workspace"); err != nil {
		_, _, _ = procDestroyWindow.Call(hwnd)
		ready <- err
		return
	}
	defer t.deleteNotifyIcon()

	ready <- nil

	var m msg
	for {
		ret, _, _ := procGetMessageW.Call(uintptr(unsafe.Pointer(&m)), 0, 0, 0)
		if int32(ret) <= 0 {
			break
		}
		_, _, _ = procTranslateMessage.Call(uintptr(unsafe.Pointer(&m)))
		_, _, _ = procDispatchMessageW.Call(uintptr(unsafe.Pointer(&m)))
	}
}

func (t *Tray) addNotifyIcon(tip string) error {
	nid := t.buildNotifyIconData(tip)
	r1, _, err := procShellNotifyIconW.Call(nimAdd, uintptr(unsafe.Pointer(&nid)))
	if r1 == 0 {
		return fmt.Errorf("Shell_NotifyIconW(NIM_ADD): %v", err)
	}
	return nil
}

func (t *Tray) modifyNotifyIconTip(tip string) {
	nid := t.buildNotifyIconData(tip)
	_, _, _ = procShellNotifyIconW.Call(nimModify, uintptr(unsafe.Pointer(&nid)))
}

func (t *Tray) deleteNotifyIcon() {
	t.mu.Lock()
	hwnd := t.hwnd
	t.mu.Unlock()
	if hwnd == 0 {
		return
	}
	nid := notifyIconDataW{
		CbSize: uint32(unsafe.Sizeof(notifyIconDataW{})),
		HWnd:   hwnd,
		UID:    1,
	}
	_, _, _ = procShellNotifyIconW.Call(nimDelete, uintptr(unsafe.Pointer(&nid)))
}

func (t *Tray) buildNotifyIconData(tip string) notifyIconDataW {
	t.mu.Lock()
	hwnd := t.hwnd
	hicon := t.hicon
	t.mu.Unlock()

	nid := notifyIconDataW{
		CbSize:           uint32(unsafe.Sizeof(notifyIconDataW{})),
		HWnd:             hwnd,
		UID:              1,
		UFlags:           nifMessage | nifIcon | nifTip,
		UCallbackMessage: wmTrayCallback,
		HIcon:            hicon,
	}
	copyUTF16(nid.SzTip[:], tip)
	return nid
}

func copyUTF16(dst []uint16, s string) {
	u, err := windows.UTF16FromString(s)
	if err != nil {
		return
	}
	n := copy(dst, u)
	if len(dst) > 0 && n == len(dst) {
		dst[len(dst)-1] = 0
	}
}

func trayWndProc(hwnd uintptr, message uint32, wParam, lParam uintptr) uintptr {
	activeTrayMu.RLock()
	t := activeTrays[hwnd]
	activeTrayMu.RUnlock()

	if t != nil {
		if t.taskbarCreatedID != 0 && message == t.taskbarCreatedID {
			_ = t.addNotifyIcon("SleekLocal Press - Local WordPress Workspace")
			return 0
		}
		switch message {
		case wmTrayCallback:
			ev := uint32(lParam & 0xFFFF)
			switch ev {
			case wmLButtonDblClk:
				if t.cb.OpenDashboard != nil {
					go t.cb.OpenDashboard()
				}
				return 0
			case wmRButtonUp, wmLButtonUp, wmContextMenu:
				t.showPopupMenu()
				return 0
			}
		case wmClose:
			_, _, _ = procDestroyWindow.Call(hwnd)
			return 0
		case wmDestroy:
			_, _, _ = procPostQuitMessage.Call(0)
			return 0
		}
	}

	ret, _, _ := procDefWindowProcW.Call(hwnd, uintptr(message), wParam, lParam)
	return ret
}

func (t *Tray) showPopupMenu() {
	var snap Snapshot
	if t.cb.GetSnapshot != nil {
		snap = t.cb.GetSnapshot()
	}

	tip := fmt.Sprintf("SleekLocal Press - %d/%d running (%.1f MB)", snap.RunningSites, snap.TotalSites, snap.TotalRAMMB)
	t.modifyNotifyIconTip(tip)

	hmenu, _, _ := procCreatePopupMenu.Call()
	if hmenu == 0 {
		return
	}
	defer procDestroyMenu.Call(hmenu)

	appendMenuItem(hmenu, mfString, cmdOpenDashboard, "Open Dashboard")
	_, _, _ = procSetMenuDefaultItem.Call(hmenu, cmdOpenDashboard, 0)
	appendMenuSeparator(hmenu)

	statusLabel := fmt.Sprintf("Status: %d running · %.1f MB RAM", snap.RunningSites, snap.TotalRAMMB)
	appendMenuItem(hmenu, mfString|mfGrayed|mfDisabled, 0, statusLabel)

	siteActions := make(map[uint32]SiteItem)
	if len(snap.Sites) == 0 {
		appendMenuItem(hmenu, mfString|mfGrayed|mfDisabled, 0, "  (No sites created yet)")
	} else {
		limit := len(snap.Sites)
		if limit > maxMenuSites {
			limit = maxMenuSites
		}
		for i := 0; i < limit; i++ {
			s := snap.Sites[i]
			id := uint32(cmdSiteBase + i)
			siteActions[id] = s
			label := fmt.Sprintf("○ %s — Start", s.Slug)
			if s.Running {
				label = fmt.Sprintf("● %s — Stop", s.Slug)
			}
			appendMenuItem(hmenu, mfString, id, label)
		}
		if len(snap.Sites) > maxMenuSites {
			appendMenuItem(hmenu, mfString|mfGrayed|mfDisabled, 0, fmt.Sprintf("  +%d more in Dashboard...", len(snap.Sites)-maxMenuSites))
		}
	}

	appendMenuSeparator(hmenu)
	stopAllFlags := uint32(mfString)
	if snap.RunningSites == 0 {
		stopAllFlags |= mfGrayed | mfDisabled
	}
	appendMenuItem(hmenu, stopAllFlags, cmdStopAll, "Stop All Sites")
	appendMenuItem(hmenu, mfString, cmdQuit, "Quit SleekLocal Press")

	var pt point
	_, _, _ = procGetCursorPos.Call(uintptr(unsafe.Pointer(&pt)))

	t.mu.Lock()
	hwnd := t.hwnd
	t.mu.Unlock()

	_, _, _ = procSetForegroundWindow.Call(hwnd)
	cmdID, _, _ := procTrackPopupMenuEx.Call(
		hmenu,
		tpmRightButton|tpmBottomAlign|tpmReturnCmd|tpmNonotify,
		uintptr(pt.X),
		uintptr(pt.Y),
		hwnd,
		0,
	)
	// Required Win32 trick so subsequent menu dismissals behave reliably.
	_, _, _ = procPostMessageW.Call(hwnd, 0, 0, 0)

	switch uint32(cmdID) {
	case 0:
		return
	case cmdOpenDashboard:
		if t.cb.OpenDashboard != nil {
			go t.cb.OpenDashboard()
		}
	case cmdStopAll:
		if t.cb.StopAllSites != nil {
			go t.cb.StopAllSites()
		}
	case cmdQuit:
		if t.cb.QuitDaemon != nil {
			go t.cb.QuitDaemon()
		}
	default:
		if s, ok := siteActions[uint32(cmdID)]; ok && t.cb.ToggleSite != nil {
			go t.cb.ToggleSite(s.Slug, !s.Running)
		}
	}
}

func appendMenuItem(hmenu uintptr, flags uint32, id uint32, text string) {
	ptr, err := windows.UTF16PtrFromString(text)
	if err != nil {
		return
	}
	_, _, _ = procAppendMenuW.Call(hmenu, uintptr(flags), uintptr(id), uintptr(unsafe.Pointer(ptr)))
}

func appendMenuSeparator(hmenu uintptr) {
	_, _, _ = procAppendMenuW.Call(hmenu, mfSeparator, 0, 0)
}
