//go:build windows

package osport

import (
	_ "embed"
	"encoding/binary"
	"encoding/json"
	"log"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"syscall"
	"unsafe"

	"github.com/jchv/go-webview2"
	"golang.org/x/sys/windows"
)

//go:embed assets/bxw.ico
var bxwIconBytes []byte

//go:embed assets/ui.html
var uiHTML string

var (
	user32   = windows.NewLazySystemDLL("user32.dll")
	dwmapi   = windows.NewLazySystemDLL("dwmapi.dll")
	kernel32 = windows.NewLazySystemDLL("kernel32.dll")
	shell32  = windows.NewLazySystemDLL("shell32.dll")

	procEnumWindows              = user32.NewProc("EnumWindows")
	procIsWindowVisible          = user32.NewProc("IsWindowVisible")
	procGetWindowTextLengthW     = user32.NewProc("GetWindowTextLengthW")
	procGetClassNameW            = user32.NewProc("GetClassNameW")
	procGetWindowThreadProcessId = user32.NewProc("GetWindowThreadProcessId")
	procGetForegroundWindow      = user32.NewProc("GetForegroundWindow")
	procIsIconic                 = user32.NewProc("IsIconic")
	procShowWindow               = user32.NewProc("ShowWindow")
	procAttachThreadInput        = user32.NewProc("AttachThreadInput")
	procSetWindowPos             = user32.NewProc("SetWindowPos")
	procSetForegroundWindow      = user32.NewProc("SetForegroundWindow")
	procBringWindowToTop         = user32.NewProc("BringWindowToTop")
	procGetThreadDesktop         = user32.NewProc("GetThreadDesktop")
	procGetUserObjectInfoW       = user32.NewProc("GetUserObjectInformationW")
	procGetCurrentThreadId       = kernel32.NewProc("GetCurrentThreadId")

	procRegisterClassExW      = user32.NewProc("RegisterClassExW")
	procCreateWindowExW       = user32.NewProc("CreateWindowExW")
	procDestroyWindow         = user32.NewProc("DestroyWindow")
	procDefWindowProcW        = user32.NewProc("DefWindowProcW")
	procCallWindowProcW       = user32.NewProc("CallWindowProcW")
	procSetWindowLongPtrW     = user32.NewProc("SetWindowLongPtrW")
	procSendMessageW          = user32.NewProc("SendMessageW")
	procPostMessageW          = user32.NewProc("PostMessageW")
	procReleaseCapture        = user32.NewProc("ReleaseCapture")
	procSystemParametersInfoW = user32.NewProc("SystemParametersInfoW")
	procLoadCursorW           = user32.NewProc("LoadCursorW")
	procGetCursorPos          = user32.NewProc("GetCursorPos")
	procGetWindowRect         = user32.NewProc("GetWindowRect")
	procGetClientRect         = user32.NewProc("GetClientRect")
	procScreenToClient        = user32.NewProc("ScreenToClient")
	procSendInput             = user32.NewProc("SendInput")
	procSetDpiAwarenessCtx    = user32.NewProc("SetProcessDpiAwarenessContext")
	procCreateIconFromResEx   = user32.NewProc("CreateIconFromResourceEx")
	procCreatePopupMenu       = user32.NewProc("CreatePopupMenu")
	procAppendMenuW           = user32.NewProc("AppendMenuW")
	procTrackPopupMenu        = user32.NewProc("TrackPopupMenu")
	procDestroyMenu           = user32.NewProc("DestroyMenu")
	procDestroyIcon           = user32.NewProc("DestroyIcon")
	procRegisterHotKey        = user32.NewProc("RegisterHotKey")
	procUnregisterHotKey      = user32.NewProc("UnregisterHotKey")
	procShellNotifyIconW      = shell32.NewProc("Shell_NotifyIconW")

	procOpenClipboard    = user32.NewProc("OpenClipboard")
	procCloseClipboard   = user32.NewProc("CloseClipboard")
	procEmptyClipboard   = user32.NewProc("EmptyClipboard")
	procSetClipboardData = user32.NewProc("SetClipboardData")
	procGlobalAlloc      = kernel32.NewProc("GlobalAlloc")
	procGlobalLock       = kernel32.NewProc("GlobalLock")
	procGlobalUnlock     = kernel32.NewProc("GlobalUnlock")
	procRtlMoveMemory    = kernel32.NewProc("RtlMoveMemory")

	procDwmSetWindowAttribute = dwmapi.NewProc("DwmSetWindowAttribute")
)

const (
	swShowNoActivate = 4
	swShow           = 5
	swMinimize       = 6
	swRestore        = 9

	swpNoSize     = 0x0001
	swpNoMove     = 0x0002
	swpNoActivate = 0x0010
	swpShowWindow = 0x0040

	wsPopup        = 0x80000000
	wsVisible      = 0x10000000
	wsSysMenu      = 0x00080000
	wsMinimizeBox  = 0x00020000
	wsThickFrame   = 0x00040000
	wsExTopmost    = 0x00000008
	wsExAppWindow  = 0x00040000
	wsExNoActivate = 0x08000000

	wmDestroy       = 0x0002
	wmSize          = 0x0005
	wmClose         = 0x0010
	wmGetMinMaxInfo = 0x0024
	wmSetIcon       = 0x0080
	wmNcHitTest     = 0x0084
	wmNcLButtonDown = 0x00A1
	wmLButtonUp     = 0x0202
	wmRButtonUp     = 0x0205
	wmExitSizeMove  = 0x0232
	wmApp           = 0x8000
	wmTrayIcon      = wmApp + 3

	htClient      = 1
	htCaption     = 2
	htLeft        = 10
	htRight       = 11
	htTop         = 12
	htTopLeft     = 13
	htTopRight    = 14
	htBottom      = 15
	htBottomLeft  = 16
	htBottomRight = 17

	nimAdd      = 0x00000000
	nimDelete   = 0x00000002
	nifMessage  = 0x00000001
	nifIcon     = 0x00000002
	nifTip      = 0x00000004
	tpmRetCmd   = 0x0100
	tpmNonotify = 0x0080

	vkLWin          = 0x5B
	inputKeyboard   = 1
	keyeventfKeyUp  = 0x0002
	cfUnicodeText   = 13
	gmemMoveable    = 0x0002
	spiGetWorkArea  = 0x0030
	dwmwaDarkMode   = 20
	dwmwaCornerPref = 33
	dwmwcpRound     = 2
	idcArrow        = 32512

	wmHotkey        = 0x0312
	modAlt          = 0x0001
	modShift        = 0x0004
	hotkeyOverlayID = 1
	vkB             = 0x42

	defaultOverlayW = int32(470)
	defaultOverlayH = int32(380)
)

type winRect struct {
	Left, Top, Right, Bottom int32
}

type winPoint struct {
	X, Y int32
}

type minMaxInfo struct {
	PtReserved     winPoint
	PtMaxSize      winPoint
	PtMaxPosition  winPoint
	PtMinTrackSize winPoint
	PtMaxTrackSize winPoint
}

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

type keybdInput struct {
	WVk         uint16
	WScan       uint16
	DwFlags     uint32
	Time        uint32
	DwExtraInfo uintptr
}

type winInput struct {
	Type uint32
	Ki   keybdInput
	_    [8]byte
}

type notifyIconDataW struct {
	CbSize           uint32
	Hwnd             uintptr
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
	GuidItem         [16]byte
	HBalloonIcon     uintptr
}

// IsInteractiveDesktop checks whether the current thread's desktop is "Default".
func (winPlatform) IsInteractiveDesktop() (string, bool) {
	tid, _, _ := procGetCurrentThreadId.Call()
	hDesk, _, _ := procGetThreadDesktop.Call(tid)
	if hDesk == 0 {
		return "", true
	}
	var buf [128]uint16
	var needed uint32
	r, _, _ := procGetUserObjectInfoW.Call(
		hDesk, 2, uintptr(unsafe.Pointer(&buf[0])), uintptr(len(buf)*2), uintptr(unsafe.Pointer(&needed)),
	)
	if r == 0 {
		return "", true
	}
	name := windows.UTF16ToString(buf[:])
	return name, strings.EqualFold(name, "Default")
}

// CopyText copies s to the Windows clipboard as CF_UNICODETEXT.
func (winPlatform) CopyText(s string) error {
	utf16, err := windows.UTF16FromString(s)
	if err != nil {
		return err
	}
	r, _, _ := procOpenClipboard.Call(0)
	if r == 0 {
		return windows.GetLastError()
	}
	defer procCloseClipboard.Call()
	procEmptyClipboard.Call()

	byteLen := uintptr(len(utf16) * 2)
	hMem, _, _ := procGlobalAlloc.Call(gmemMoveable, byteLen)
	if hMem == 0 {
		return windows.GetLastError()
	}
	ptr, _, _ := procGlobalLock.Call(hMem)
	if ptr == 0 {
		return windows.GetLastError()
	}
	procRtlMoveMemory.Call(ptr, uintptr(unsafe.Pointer(&utf16[0])), byteLen)
	procGlobalUnlock.Call(hMem)
	procSetClipboardData.Call(cfUnicodeText, hMem)
	return nil
}

// HideCmdWindow configures cmd with CREATE_NO_WINDOW so no console flashes.
func (winPlatform) HideCmdWindow(cmd *exec.Cmd) {
	if cmd == nil {
		return
	}
	cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: 0x08000000}
}

func findProfileWindow(profileDir string) windows.HWND {
	if strings.TrimSpace(profileDir) == "" {
		return 0
	}
	needle := strings.ToLower(profileDir)
	var found windows.HWND

	cb := syscall.NewCallback(func(hwnd uintptr, lparam uintptr) uintptr {
		vis, _, _ := procIsWindowVisible.Call(hwnd)
		if vis == 0 {
			return 1
		}
		tlen, _, _ := procGetWindowTextLengthW.Call(hwnd)
		if tlen == 0 {
			return 1
		}
		var cls [64]uint16
		n, _, _ := procGetClassNameW.Call(hwnd, uintptr(unsafe.Pointer(&cls[0])), uintptr(len(cls)))
		if n == 0 || !strings.HasPrefix(windows.UTF16ToString(cls[:n]), "Chrome_WidgetWin_") {
			return 1
		}
		var pid uint32
		procGetWindowThreadProcessId.Call(hwnd, uintptr(unsafe.Pointer(&pid)))
		if pid == 0 {
			return 1
		}
		cl := processCommandLine(pid)
		if cl != "" && strings.Contains(strings.ToLower(cl), needle) {
			found = windows.HWND(hwnd)
			return 0
		}
		return 1
	})
	procEnumWindows.Call(cb, 0)
	return found
}

// FocusProfileWindow brings the browser window for profileDir to the top.
func (winPlatform) FocusProfileWindow(profileDir string) bool {
	hwnd := findProfileWindow(profileDir)
	if hwnd == 0 {
		return false
	}
	iconic, _, _ := procIsIconic.Call(uintptr(hwnd))
	if iconic != 0 {
		procShowWindow.Call(uintptr(hwnd), swRestore)
	} else {
		procShowWindow.Call(uintptr(hwnd), swShow)
	}

	fg, _, _ := procGetForegroundWindow.Call()
	curTid, _, _ := procGetCurrentThreadId.Call()
	targetTid, _, _ := procGetWindowThreadProcessId.Call(uintptr(hwnd), 0)
	var fgTid uintptr
	if fg != 0 {
		fgTid, _, _ = procGetWindowThreadProcessId.Call(fg, 0)
	}
	if fgTid != 0 && fgTid != curTid {
		procAttachThreadInput.Call(curTid, fgTid, 1)
		defer procAttachThreadInput.Call(curTid, fgTid, 0)
	}
	if targetTid != 0 && targetTid != curTid && targetTid != fgTid {
		procAttachThreadInput.Call(curTid, targetTid, 1)
		defer procAttachThreadInput.Call(curTid, targetTid, 0)
	}

	hwndTopmost := ^uintptr(0)
	hwndNoTopmost := ^uintptr(1)
	procSetWindowPos.Call(uintptr(hwnd), hwndTopmost, 0, 0, 0, 0, swpNoMove|swpNoSize|swpShowWindow)
	procSetWindowPos.Call(uintptr(hwnd), hwndNoTopmost, 0, 0, 0, 0, swpNoMove|swpNoSize|swpShowWindow)
	procSetForegroundWindow.Call(uintptr(hwnd))
	procBringWindowToTop.Call(uintptr(hwnd))
	return true
}

// SendProfileWindowToBack pushes the browser window behind other windows without closing it.
func (winPlatform) SendProfileWindowToBack(profileDir string) bool {
	hwnd := findProfileWindow(profileDir)
	if hwnd == 0 {
		return false
	}
	const hwndBottom = uintptr(1)
	procSetWindowPos.Call(uintptr(hwnd), hwndBottom, 0, 0, 0, 0, swpNoMove|swpNoSize|swpNoActivate)
	return true
}

// CaptureForeground returns the window that currently holds focus.
func (winPlatform) CaptureForeground() uintptr {
	fg, _, _ := procGetForegroundWindow.Call()
	return fg
}

// RestoreForeground re-asserts handle as the foreground window. Used around a
// background tab open so Chrome raising itself never steals the user's focus
// (e.g. while they are typing in the bxw composer or their editor).
func (winPlatform) RestoreForeground(handle uintptr) {
	if handle == 0 {
		return
	}
	cur, _, _ := procGetForegroundWindow.Call()
	if cur == handle {
		return
	}
	curTid, _, _ := procGetCurrentThreadId.Call()
	targetTid, _, _ := procGetWindowThreadProcessId.Call(handle, 0)
	var fgTid uintptr
	if cur != 0 {
		fgTid, _, _ = procGetWindowThreadProcessId.Call(cur, 0)
	}
	if fgTid != 0 && fgTid != curTid {
		procAttachThreadInput.Call(curTid, fgTid, 1)
		defer procAttachThreadInput.Call(curTid, fgTid, 0)
	}
	if targetTid != 0 && targetTid != curTid && targetTid != fgTid {
		procAttachThreadInput.Call(curTid, targetTid, 1)
		defer procAttachThreadInput.Call(curTid, targetTid, 0)
	}
	procSetForegroundWindow.Call(handle)
	procBringWindowToTop.Call(handle)
}

// TileProfileAndOverlay snaps Chrome to the left 72% and bxw to the right 28%.
func (winPlatform) TileProfileAndOverlay(profileDir string) bool {
	var rc winRect
	procSystemParametersInfoW.Call(spiGetWorkArea, 0, uintptr(unsafe.Pointer(&rc)), 0)
	w := rc.Right - rc.Left
	h := rc.Bottom - rc.Top
	chromeW := (w * 72) / 100
	bxwW := w - chromeW

	ok := false
	if ch := findProfileWindow(profileDir); ch != 0 {
		procShowWindow.Call(uintptr(ch), swRestore)
		procSetWindowPos.Call(uintptr(ch), 0, uintptr(rc.Left), uintptr(rc.Top), uintptr(chromeW), uintptr(h), swpNoActivate)
		ok = true
	}

	key := strings.ToLower(profileDir)
	overlayMu.Lock()
	st := overlays[key]
	var ovHwnd uintptr
	if st != nil {
		ovHwnd = st.hwnd
		st.userMoved = true
		st.posX = rc.Left + chromeW
		st.posY = rc.Top
	}
	overlayMu.Unlock()
	if ovHwnd != 0 {
		procShowWindow.Call(ovHwnd, swShowNoActivate)
		procSetWindowPos.Call(ovHwnd, ^uintptr(0), uintptr(rc.Left+chromeW), uintptr(rc.Top), uintptr(bxwW), uintptr(h), swpNoActivate)
	}
	return ok
}

// SetOverlayAlwaysOnTop toggles HWND_TOPMOST on the overlay window.
func (winPlatform) SetOverlayAlwaysOnTop(profileDir string, onTop bool) {
	key := strings.ToLower(profileDir)
	overlayMu.Lock()
	st := overlays[key]
	var hwnd uintptr
	if st != nil {
		hwnd = st.hwnd
	}
	overlayMu.Unlock()
	if hwnd == 0 {
		return
	}
	z := ^uintptr(1) // HWND_NOTOPMOST
	if onTop {
		z = ^uintptr(0) // HWND_TOPMOST
	}
	procSetWindowPos.Call(hwnd, z, 0, 0, 0, 0, swpNoMove|swpNoSize|swpNoActivate)
}

type overlayState struct {
	key        string
	req        OverlayPrompt
	hwnd       uintptr
	wv         webview2.WebView
	origWP     uintptr
	bigIcon    uintptr
	smallIcon  uintptr
	userMoved  bool
	posX, posY int32
	expandedH  int32
	compact    bool
	activeTab  string
}

var (
	overlayMu        sync.Mutex
	overlays         = make(map[string]*overlayState)
	overlayByHwnd    = make(map[uintptr]*overlayState)
	overlayClassOnce sync.Once
	dpiOnce          sync.Once
	overlayClassName = windows.StringToUTF16Ptr("bxwWebViewOverlayClass")
	overlaySubProc   = syscall.NewCallback(hostWndProc)
)

// PromptWindowOverlay launches or updates the WebView2 floating command center.
func (winPlatform) PromptWindowOverlay(req OverlayPrompt) {
	if strings.TrimSpace(req.ProfileDir) == "" {
		return
	}
	key := strings.ToLower(req.ProfileDir)

	overlayMu.Lock()
	existing := overlays[key]
	if existing != nil {
		existing.key = key
		if req.ProfileDir != "" {
			existing.req.ProfileDir = req.ProfileDir
		}
		if req.Browser != "" {
			existing.req.Browser = req.Browser
		}
		existing.req.Title = req.Title
		existing.req.Subtitle = req.Subtitle
		existing.req.Urgent = req.Urgent
		existing.req.Origin = req.Origin
		existing.req.BlockedCap = req.BlockedCap
		if req.OnPrompt != nil {
			existing.req.OnPrompt = req.OnPrompt
		}
		if req.OnCancel != nil {
			existing.req.OnCancel = req.OnCancel
		}
		if req.OnSwitchTab != nil {
			existing.req.OnSwitchTab = req.OnSwitchTab
		}
		if req.OnApproveOnce != nil {
			existing.req.OnApproveOnce = req.OnApproveOnce
		}
		if req.OnApproveSession != nil {
			existing.req.OnApproveSession = req.OnApproveSession
		}
		if req.OnApproveAlways != nil {
			existing.req.OnApproveAlways = req.OnApproveAlways
		}
		if req.OnSaveProfile != nil {
			existing.req.OnSaveProfile = req.OnSaveProfile
		}
		if req.OnGetProfile != nil {
			existing.req.OnGetProfile = req.OnGetProfile
		}
		if req.OnRequestPreview != nil {
			existing.req.OnRequestPreview = req.OnRequestPreview
		}
		if req.OnListTabs != nil {
			existing.req.OnListTabs = req.OnListTabs
		}
		if req.OnOpenURL != nil {
			existing.req.OnOpenURL = req.OnOpenURL
		}
		if req.OnCloseTab != nil {
			existing.req.OnCloseTab = req.OnCloseTab
		}
		if req.OnListMacros != nil {
			existing.req.OnListMacros = req.OnListMacros
		}
		if req.OnRunMacro != nil {
			existing.req.OnRunMacro = req.OnRunMacro
		}
		if req.OnBatchCSV != nil {
			existing.req.OnBatchCSV = req.OnBatchCSV
		}
		if req.OnDevWatch != nil {
			existing.req.OnDevWatch = req.OnDevWatch
		}
		if req.OnAPIRequest != nil {
			existing.req.OnAPIRequest = req.OnAPIRequest
		}
		wv := existing.wv
		hwnd := existing.hwnd
		overlayMu.Unlock()
		if wv != nil {
			kind := "idle"
			if req.Urgent {
				kind = "guardrail"
			}
			pushUIState(wv, hwnd, map[string]any{
				"kind":        kind,
				"title":       req.Title,
				"detail":      req.Subtitle,
				"origin":      req.Origin,
				"blocked_cap": req.BlockedCap,
			})
		}
		return
	}
	st := &overlayState{
		key: key,
		req: req,
	}
	overlays[key] = st
	overlayMu.Unlock()

	go runWebViewOverlayLoop(st)
}

// DismissOverlay closes any active overlay for profileDir.
func (winPlatform) DismissOverlay(profileDir string) {
	if strings.TrimSpace(profileDir) == "" {
		return
	}
	key := strings.ToLower(profileDir)
	overlayMu.Lock()
	st := overlays[key]
	var hwnd uintptr
	if st != nil {
		hwnd = st.hwnd
	}
	overlayMu.Unlock()
	if hwnd != 0 {
		procPostMessageW.Call(hwnd, wmClose, 0, 0)
	}
}

// SetOverlayActiveTab updates the active-tab label and URL in the WebView2 UI.
func (winPlatform) SetOverlayActiveTab(profileDir, tabLabel, tabURL string) {
	if strings.TrimSpace(profileDir) == "" {
		return
	}
	key := strings.ToLower(profileDir)
	overlayMu.Lock()
	st := overlays[key]
	var wv webview2.WebView
	var hwnd uintptr
	if st != nil {
		st.activeTab = tabLabel
		wv = st.wv
		hwnd = st.hwnd
	}
	overlayMu.Unlock()
	if wv != nil {
		pushUIState(wv, hwnd, map[string]any{
			"active_tab": tabLabel,
			"active_url": tabURL,
		})
	}
}

func pushUIState(wv webview2.WebView, hwnd uintptr, payload map[string]any) {
	if wv == nil {
		return
	}
	if k, _ := payload["kind"].(string); k == "needs_context" || k == "guardrail" {
		if hwnd != 0 {
			if iconic, _, _ := procIsIconic.Call(hwnd); iconic != 0 {
				procShowWindow.Call(hwnd, swRestore)
			} else {
				procShowWindow.Call(hwnd, swShow)
			}
			procSetWindowPos.Call(hwnd, ^uintptr(0), 0, 0, 0, 0, swpNoMove|swpNoSize|swpShowWindow)
			procSetForegroundWindow.Call(hwnd)
		}
	}
	b, err := json.Marshal(payload)
	if err != nil {
		return
	}
	js := "window.__bxwUpdate && window.__bxwUpdate(" + string(b) + ");"
	wv.Dispatch(func() { wv.Eval(js) })
}

func runWebViewOverlayLoop(st *overlayState) {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()

	dpiOnce.Do(func() {
		procSetDpiAwarenessCtx.Call(^uintptr(3)) // DPI_AWARENESS_CONTEXT_PER_MONITOR_AWARE_V2
	})

	bigIcon, smallIcon := loadBxwIcons()

	wv := webview2.NewWithOptions(webview2.WebViewOptions{
		AutoFocus: false,
		DataPath:  filepath.Join(winPlatform{}.DataRoot(), "webview2"),
		WindowOptions: webview2.WindowOptions{
			Title:  "bxw — Browser Assistant",
			Width:  uint(defaultOverlayW),
			Height: uint(defaultOverlayH),
		},
	})
	if wv == nil {
		overlayMu.Lock()
		delete(overlays, st.key)
		overlayMu.Unlock()
		return
	}
	hwnd := uintptr(wv.Window())

	gwlStyle := ^uintptr(15)   // GWL_STYLE (-16)
	gwlExStyle := ^uintptr(19) // GWL_EXSTYLE (-20)
	procSetWindowLongPtrW.Call(hwnd, gwlStyle, wsPopup|wsVisible|wsSysMenu|wsMinimizeBox|wsThickFrame)
	procSetWindowLongPtrW.Call(hwnd, gwlExStyle, wsExTopmost|wsExAppWindow)

	var rc winRect
	procSystemParametersInfoW.Call(spiGetWorkArea, 0, uintptr(unsafe.Pointer(&rc)), 0)
	x := rc.Right - defaultOverlayW - 16
	y := rc.Bottom - defaultOverlayH - 16
	procSetWindowPos.Call(hwnd, ^uintptr(0), uintptr(x), uintptr(y), uintptr(defaultOverlayW), uintptr(defaultOverlayH), swpNoActivate|0x0020)

	darkMode := uint32(1)
	procDwmSetWindowAttribute.Call(hwnd, dwmwaDarkMode, uintptr(unsafe.Pointer(&darkMode)), 4)
	cornerPref := uint32(dwmwcpRound)
	procDwmSetWindowAttribute.Call(hwnd, dwmwaCornerPref, uintptr(unsafe.Pointer(&cornerPref)), 4)

	if bigIcon != 0 {
		procSendMessageW.Call(hwnd, wmSetIcon, 1, bigIcon)
	}
	if smallIcon != 0 {
		procSendMessageW.Call(hwnd, wmSetIcon, 0, smallIcon)
	}
	registerTrayIcon(hwnd, smallIcon)

	gwlWndProc := ^uintptr(3)
	origWP, _, _ := procSetWindowLongPtrW.Call(hwnd, gwlWndProc, overlaySubProc)
	procRegisterHotKey.Call(hwnd, hotkeyOverlayID, modAlt|modShift, vkB)

	overlayMu.Lock()
	st.hwnd = hwnd
	st.wv = wv
	st.origWP = origWP
	st.bigIcon = bigIcon
	st.smallIcon = smallIcon
	overlayByHwnd[hwnd] = st
	overlayMu.Unlock()

	_ = wv.Bind("__bxwHost", func(raw string) {
		handleUIMessage(st, raw)
	})
	wv.SetHtml(uiHTML)

	initPayload := map[string]any{
		"kind":        "idle",
		"title":       st.req.Title,
		"detail":      st.req.Subtitle,
		"origin":      st.req.Origin,
		"blocked_cap": st.req.BlockedCap,
	}
	pushUIState(wv, hwnd, initPayload)
	if st.req.OnListTabs != nil {
		go func() {
			if tabs := st.req.OnListTabs(); len(tabs) > 0 {
				lbl := tabs[0].Title
				if lbl == "" {
					lbl = tabs[0].URL
				}
				pushUIState(wv, hwnd, map[string]any{
					"tabs":       tabs,
					"active_url": tabs[0].URL,
					"active_tab": lbl,
				})
			}
		}()
	}

	wv.Run()
	wv.Destroy()
}

func handleUIMessage(st *overlayState, raw string) {
	var msg map[string]any
	if json.Unmarshal([]byte(raw), &msg) != nil {
		return
	}
	typ, _ := msg["type"].(string)
	log.Printf("[overlay] ui msg=%q", typ)
	hwnd := st.hwnd

	switch typ {
	case "drag":
		if hwnd != 0 {
			procReleaseCapture.Call()
			procSendMessageW.Call(hwnd, wmNcLButtonDown, htCaption, 0)
		}
	case "minimize":
		if hwnd != 0 {
			procShowWindow.Call(hwnd, swMinimize)
		}
	case "close":
		if hwnd != 0 {
			procPostMessageW.Call(hwnd, wmClose, 0, 0)
		}
	case "showBrowser":
		winPlatform{}.FocusProfileWindow(st.req.ProfileDir)
	case "hideBrowser":
		winPlatform{}.SendProfileWindowToBack(st.req.ProfileDir)
	case "tile":
		winPlatform{}.TileProfileAndOverlay(st.req.ProfileDir)
	case "pin":
		onTop, _ := msg["onTop"].(bool)
		winPlatform{}.SetOverlayAlwaysOnTop(st.req.ProfileDir, onTop)
	case "setCompact":
		compact, _ := msg["compact"].(bool)
		if hwnd != 0 {
			var wr, wa winRect
			procGetWindowRect.Call(hwnd, uintptr(unsafe.Pointer(&wr)))
			procSystemParametersInfoW.Call(spiGetWorkArea, 0, uintptr(unsafe.Pointer(&wa)), 0)
			curW := wr.Right - wr.Left
			if curW < 340 {
				curW = defaultOverlayW
			}
			overlayMu.Lock()
			st.compact = compact
			var newH int32
			if compact {
				if curH := wr.Bottom - wr.Top; curH > 140 {
					st.expandedH = curH
				}
				newH = 130
			} else {
				newH = st.expandedH
				if newH < 156 {
					newH = defaultOverlayH
				}
			}
			overlayMu.Unlock()
			newY := wr.Bottom - newH
			if newY < wa.Top+8 {
				newY = wa.Top + 8
			}
			procSetWindowPos.Call(hwnd, 0, uintptr(wr.Left), uintptr(newY), uintptr(curW), uintptr(newH), swpNoActivate|0x0004)
		}
	case "mic":
		if hwnd != 0 {
			procSetForegroundWindow.Call(hwnd)
			inputs := [4]winInput{
				{Type: inputKeyboard, Ki: keybdInput{WVk: vkLWin}},
				{Type: inputKeyboard, Ki: keybdInput{WVk: 'H'}},
				{Type: inputKeyboard, Ki: keybdInput{WVk: 'H', DwFlags: keyeventfKeyUp}},
				{Type: inputKeyboard, Ki: keybdInput{WVk: vkLWin, DwFlags: keyeventfKeyUp}},
			}
			procSendInput.Call(uintptr(len(inputs)), uintptr(unsafe.Pointer(&inputs[0])), unsafe.Sizeof(inputs[0]))
		}
	case "cancel":
		if st.req.OnCancel != nil {
			go st.req.OnCancel()
		}
	case "reset":
		if st.req.OnReset != nil {
			go st.req.OnReset()
		}
		pushUIState(st.wv, hwnd, map[string]any{
			"kind":        "idle",
			"title":       "Ready",
			"detail":      "",
			"origin":      "",
			"blocked_cap": "",
			"steps":       []StepItem{},
		})
	case "switchTab":
		if id, _ := msg["tabId"].(string); id != "" && st.req.OnSwitchTab != nil {
			go st.req.OnSwitchTab(id)
		}
	case "openUrl":
		if rawURL, _ := msg["url"].(string); rawURL != "" && st.req.OnOpenURL != nil {
			go st.req.OnOpenURL(rawURL)
		}
	case "closeTab":
		if id, _ := msg["tabId"].(string); id != "" && st.req.OnCloseTab != nil {
			go func() {
				_ = st.req.OnCloseTab(id)
				if st.req.OnListTabs != nil {
					pushUIState(st.wv, hwnd, map[string]any{"tabs": st.req.OnListTabs()})
				}
			}()
		}
	case "copy":
		if txt, _ := msg["text"].(string); txt != "" {
			_ = winPlatform{}.CopyText(txt)
		}
	case "listMacros":
		if st.req.OnListMacros != nil {
			go func() {
				pushUIState(st.wv, hwnd, map[string]any{"macros": st.req.OnListMacros()})
			}()
		}
	case "runMacro":
		if name, _ := msg["name"].(string); name != "" && st.req.OnRunMacro != nil {
			go func() {
				pushUIState(st.wv, hwnd, map[string]any{"kind": "working", "title": "Running macro " + name + "..."})
				res := st.req.OnRunMacro(name, func(pr PromptResult) {
					pushUIState(st.wv, hwnd, map[string]any{"kind": pr.Kind, "title": pr.Title, "detail": pr.Detail})
				})
				pushUIState(st.wv, hwnd, map[string]any{"kind": res.Kind, "title": res.Title, "detail": res.Detail})
			}()
		}
	case "batchCsv":
		name, _ := msg["name"].(string)
		content, _ := msg["content"].(string)
		goal, _ := msg["goal"].(string)
		if content != "" && st.req.OnBatchCSV != nil {
			go func() {
				pushUIState(st.wv, hwnd, map[string]any{"kind": "working", "title": "Running CSV batch..."})
				res := st.req.OnBatchCSV(name, content, goal, func(pr PromptResult) {
					pushUIState(st.wv, hwnd, map[string]any{"kind": pr.Kind, "title": pr.Title, "detail": pr.Detail})
				})
				pushUIState(st.wv, hwnd, map[string]any{"kind": res.Kind, "title": res.Title, "detail": res.Detail})
			}()
		}
	case "listTabs":
		if st.req.OnListTabs != nil {
			go func() {
				tabs := st.req.OnListTabs()
				pushUIState(st.wv, hwnd, map[string]any{"tabs": tabs})
			}()
		}
	case "approveOnce":
		origin, _ := msg["origin"].(string)
		capName, _ := msg["cap"].(string)
		if st.req.OnApproveOnce != nil {
			st.req.OnApproveOnce(origin, capName)
		}
	case "approveSession":
		origin, _ := msg["origin"].(string)
		capName, _ := msg["cap"].(string)
		if st.req.OnApproveSession != nil {
			st.req.OnApproveSession(origin, capName)
		}
	case "approveAlways":
		origin, _ := msg["origin"].(string)
		capName, _ := msg["cap"].(string)
		if st.req.OnApproveAlways != nil {
			st.req.OnApproveAlways(origin, capName)
		}
	case "getProfile":
		if st.req.OnGetProfile != nil {
			go func() {
				prof := st.req.OnGetProfile()
				pushUIState(st.wv, hwnd, map[string]any{"profile": prof})
			}()
		}
	case "setMode":
		modeVal, _ := msg["mode"].(string)
		if st.req.OnSetMode != nil {
			go func() {
				activeMode := st.req.OnSetMode(modeVal)
				if activeMode != "" {
					pushUIState(st.wv, hwnd, map[string]any{"mode": activeMode})
				}
			}()
		}
	case "getSiteBadge":
		tabID, _ := msg["tabId"].(string)
		if st.req.OnSiteBadge != nil {
			go func() {
				badge := st.req.OnSiteBadge(tabID)
				pushUIState(st.wv, hwnd, map[string]any{"siteBadge": badge})
			}()
		}
	case "devWatchPoll":
		if st.req.OnDevWatch != nil {
			go func() {
				rawJSON := st.req.OnDevWatch()
				if rawJSON == "" || st.wv == nil || hwnd == 0 {
					return
				}
				js := "window.__bxwDevWatch && window.__bxwDevWatch(" + rawJSON + ");"
				st.wv.Dispatch(func() { st.wv.Eval(js) })
			}()
		}
	case "apiRequest":
		if st.req.OnAPIRequest != nil {
			method, _ := msg["method"].(string)
			reqURL, _ := msg["url"].(string)
			headers, _ := msg["headers"].(string)
			body, _ := msg["body"].(string)
			go func() {
				rawJSON := st.req.OnAPIRequest(method, reqURL, headers, body)
				if rawJSON == "" || st.wv == nil || hwnd == 0 {
					return
				}
				js := "window.__bxwApiResult && window.__bxwApiResult(" + rawJSON + ");"
				st.wv.Dispatch(func() { st.wv.Eval(js) })
			}()
		}
	case "saveProfile":
		if patch, _ := msg["patch"].(string); patch != "" && st.req.OnSaveProfile != nil {
			go func() {
				if err := st.req.OnSaveProfile(patch); err != nil {
					pushUIState(st.wv, hwnd, map[string]any{"kind": "error", "title": "Profile error", "detail": err.Error()})
				} else {
					pushUIState(st.wv, hwnd, map[string]any{"kind": "done", "title": "Profile saved ✓"})
				}
			}()
		}
	case "requestPreview":
		if st.req.OnRequestPreview != nil {
			go func() {
				if uri := st.req.OnRequestPreview(); uri != "" {
					pushUIState(st.wv, hwnd, map[string]any{"preview": uri})
				}
			}()
		}
	case "submit":
		prompt, _ := msg["prompt"].(string)
		if strings.TrimSpace(prompt) == "" {
			return
		}
		go func() {
			pushUIState(st.wv, hwnd, map[string]any{"kind": "working", "title": "Working..."})
			var res PromptResult
			if st.req.OnPrompt != nil {
				res = st.req.OnPrompt(prompt, func(pr PromptResult) {
					pushUIState(st.wv, hwnd, map[string]any{
						"kind":        pr.Kind,
						"title":       pr.Title,
						"detail":      pr.Detail,
						"active_tab":  pr.ActiveTab,
						"active_url":  pr.ActiveURL,
						"tool_event":  pr.ToolEvent,
						"origin":      pr.Origin,
						"blocked_cap": pr.BlockedCap,
						"steps":       pr.Steps,
					})
				})
			} else {
				_ = winPlatform{}.CopyText(prompt)
				res = PromptResult{Kind: "done", Title: "Copied to clipboard ✓"}
			}
			pushUIState(st.wv, hwnd, map[string]any{
				"kind":        res.Kind,
				"title":       res.Title,
				"detail":      res.Detail,
				"active_tab":  res.ActiveTab,
				"active_url":  res.ActiveURL,
				"origin":      res.Origin,
				"blocked_cap": res.BlockedCap,
				"steps":       res.Steps,
			})
		}()
	}
}

func hostWndProc(hwnd uintptr, msg uint32, wParam, lParam uintptr) uintptr {
	overlayMu.Lock()
	st := overlayByHwnd[hwnd]
	var origWP uintptr
	if st != nil {
		origWP = st.origWP
	}
	overlayMu.Unlock()

	switch msg {
	case wmGetMinMaxInfo:
		mmi := *(**minMaxInfo)(unsafe.Pointer(&lParam))
		minH := int32(156)
		if st != nil {
			overlayMu.Lock()
			if st.compact {
				minH = 120
			}
			overlayMu.Unlock()
		}
		mmi.PtMinTrackSize = winPoint{X: 340, Y: minH}
		mmi.PtMaxTrackSize = winPoint{X: 780, Y: 760}
		return 0

	case wmNcHitTest:
		var wr winRect
		if ok, _, _ := procGetWindowRect.Call(hwnd, uintptr(unsafe.Pointer(&wr))); ok != 0 {
			x := int32(int16(lParam & 0xFFFF))
			y := int32(int16((lParam >> 16) & 0xFFFF))
			const border = int32(6)
			left := x < wr.Left+border
			right := x >= wr.Right-border
			top := y < wr.Top+border
			bottom := y >= wr.Bottom-border
			switch {
			case top && left:
				return htTopLeft
			case top && right:
				return htTopRight
			case bottom && left:
				return htBottomLeft
			case bottom && right:
				return htBottomRight
			case left:
				return htLeft
			case right:
				return htRight
			case top:
				return htTop
			case bottom:
				return htBottom
			}
		}

	case wmExitSizeMove:
		var wr winRect
		if ok, _, _ := procGetWindowRect.Call(hwnd, uintptr(unsafe.Pointer(&wr))); ok != 0 && st != nil {
			overlayMu.Lock()
			st.userMoved = true
			st.posX = wr.Left
			st.posY = wr.Top
			overlayMu.Unlock()
		}

	case wmTrayIcon:
		switch lParam {
		case wmLButtonUp:
			procShowWindow.Call(hwnd, swRestore)
			procSetWindowPos.Call(hwnd, ^uintptr(0), 0, 0, 0, 0, swpNoMove|swpNoSize|swpShowWindow)
		case wmRButtonUp:
			showTrayMenu(hwnd)
		}
		return 0

	case wmHotkey:
		if wParam == hotkeyOverlayID {
			iconic, _, _ := procIsIconic.Call(hwnd)
			vis, _, _ := procIsWindowVisible.Call(hwnd)
			if iconic != 0 || vis == 0 {
				procShowWindow.Call(hwnd, swRestore)
				procSetWindowPos.Call(hwnd, ^uintptr(0), 0, 0, 0, 0, swpNoMove|swpNoSize|swpShowWindow)
			} else {
				procShowWindow.Call(hwnd, swMinimize)
			}
			return 0
		}

	case wmDestroy:
		procUnregisterHotKey.Call(hwnd, hotkeyOverlayID)
		unregisterTrayIcon(hwnd)
		overlayMu.Lock()
		if cur, ok := overlayByHwnd[hwnd]; ok {
			if cur.bigIcon != 0 {
				procDestroyIcon.Call(cur.bigIcon)
			}
			if cur.smallIcon != 0 && cur.smallIcon != cur.bigIcon {
				procDestroyIcon.Call(cur.smallIcon)
			}
			delete(overlayByHwnd, hwnd)
			delete(overlays, cur.key)
		}
		overlayMu.Unlock()
	}

	if origWP != 0 {
		ret, _, _ := procCallWindowProcW.Call(origWP, hwnd, uintptr(msg), wParam, lParam)
		return ret
	}
	ret, _, _ := procDefWindowProcW.Call(hwnd, uintptr(msg), wParam, lParam)
	return ret
}

func loadBxwIcons() (bigIcon, smallIcon uintptr) {
	if len(bxwIconBytes) < 6 {
		return 0, 0
	}
	count := int(binary.LittleEndian.Uint16(bxwIconBytes[4:6]))
	if len(bxwIconBytes) < 6+count*16 {
		return 0, 0
	}
	for i := 0; i < count; i++ {
		off := 6 + i*16
		w := int(bxwIconBytes[off])
		if w == 0 {
			w = 256
		}
		sz := int(binary.LittleEndian.Uint32(bxwIconBytes[off+8 : off+12]))
		imgOff := int(binary.LittleEndian.Uint32(bxwIconBytes[off+12 : off+16]))
		if imgOff+sz > len(bxwIconBytes) || sz <= 0 {
			continue
		}
		h, _, _ := procCreateIconFromResEx.Call(
			uintptr(unsafe.Pointer(&bxwIconBytes[imgOff])),
			uintptr(sz), 1, 0x00030000, uintptr(w), uintptr(w), 0,
		)
		if h == 0 {
			continue
		}
		if w == 48 || (w == 32 && bigIcon == 0) {
			bigIcon = h
		}
		if w == 16 || (w == 32 && smallIcon == 0) {
			smallIcon = h
		}
	}
	if bigIcon == 0 {
		bigIcon = smallIcon
	}
	if smallIcon == 0 {
		smallIcon = bigIcon
	}
	return bigIcon, smallIcon
}

func registerTrayIcon(hwnd, icon uintptr) {
	var nid notifyIconDataW
	nid.CbSize = uint32(unsafe.Sizeof(nid))
	nid.Hwnd = hwnd
	nid.UID = 1
	nid.UFlags = nifMessage | nifIcon | nifTip
	nid.UCallbackMessage = wmTrayIcon
	nid.HIcon = icon
	tip, _ := windows.UTF16FromString("bxw — Browser Assistant")
	copy(nid.SzTip[:], tip)
	procShellNotifyIconW.Call(nimAdd, uintptr(unsafe.Pointer(&nid)))
}

func unregisterTrayIcon(hwnd uintptr) {
	var nid notifyIconDataW
	nid.CbSize = uint32(unsafe.Sizeof(nid))
	nid.Hwnd = hwnd
	nid.UID = 1
	procShellNotifyIconW.Call(nimDelete, uintptr(unsafe.Pointer(&nid)))
}

func showTrayMenu(hwnd uintptr) {
	menu, _, _ := procCreatePopupMenu.Call()
	if menu == 0 {
		return
	}
	defer procDestroyMenu.Call(menu)

	lbl1 := windows.StringToUTF16Ptr("Show Browser")
	lbl2 := windows.StringToUTF16Ptr("Show Command Bar")
	lbl3 := windows.StringToUTF16Ptr("Quit bxw Overlay")
	procAppendMenuW.Call(menu, 0, 1, uintptr(unsafe.Pointer(lbl1)))
	procAppendMenuW.Call(menu, 0, 2, uintptr(unsafe.Pointer(lbl2)))
	procAppendMenuW.Call(menu, 0, 3, uintptr(unsafe.Pointer(lbl3)))

	var pt winPoint
	procGetCursorPos.Call(uintptr(unsafe.Pointer(&pt)))
	procSetForegroundWindow.Call(hwnd)
	cmd, _, _ := procTrackPopupMenu.Call(menu, tpmRetCmd|tpmNonotify, uintptr(pt.X), uintptr(pt.Y), 0, hwnd, 0)

	switch cmd {
	case 1:
		overlayMu.Lock()
		var profDir string
		if st := overlayByHwnd[hwnd]; st != nil {
			profDir = st.req.ProfileDir
		}
		overlayMu.Unlock()
		if profDir != "" {
			winPlatform{}.FocusProfileWindow(profDir)
		}
	case 2:
		procShowWindow.Call(hwnd, swRestore)
		procSetWindowPos.Call(hwnd, ^uintptr(0), 0, 0, 0, 0, swpNoMove|swpNoSize|swpShowWindow)
	case 3:
		procDestroyWindow.Call(hwnd)
	}
}
