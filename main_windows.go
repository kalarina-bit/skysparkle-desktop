//go:build windows

package main

import (
	"os"
	"path/filepath"
	"runtime"
	"sync/atomic"
	"unsafe"

	webview2 "github.com/jchv/go-webview2"
	"golang.org/x/sys/windows"
)

const iconID = 2 // group icon ID assigned by rsrc (manifest is 1)

var (
	user32  = windows.NewLazySystemDLL("user32.dll")
	shell32 = windows.NewLazySystemDLL("shell32.dll")
	dwmapi  = windows.NewLazySystemDLL("dwmapi.dll")

	pSetWindowLongPtrW      = user32.NewProc("SetWindowLongPtrW")
	pCallWindowProcW        = user32.NewProc("CallWindowProcW")
	pShowWindow             = user32.NewProc("ShowWindow")
	pSetForegroundWindow    = user32.NewProc("SetForegroundWindow")
	pIsIconic               = user32.NewProc("IsIconic")
	pCreatePopupMenu        = user32.NewProc("CreatePopupMenu")
	pAppendMenuW            = user32.NewProc("AppendMenuW")
	pTrackPopupMenu         = user32.NewProc("TrackPopupMenu")
	pDestroyMenu            = user32.NewProc("DestroyMenu")
	pGetCursorPos           = user32.NewProc("GetCursorPos")
	pLoadImageW             = user32.NewProc("LoadImageW")
	pGetSystemMetrics       = user32.NewProc("GetSystemMetrics")
	pRegisterWindowMessageW = user32.NewProc("RegisterWindowMessageW")
	pFindWindowW            = user32.NewProc("FindWindowW")
	pDestroyWindow          = user32.NewProc("DestroyWindow")
	pMessageBoxW            = user32.NewProc("MessageBoxW")
	pPostMessageW           = user32.NewProc("PostMessageW")
	pShellNotifyIconW       = shell32.NewProc("Shell_NotifyIconW")
	pDwmSetWindowAttribute  = dwmapi.NewProc("DwmSetWindowAttribute")
	pGetDpiForSystem        = user32.NewProc("GetDpiForSystem")
)

const (
	wmClose           = 0x0010
	wmQueryEndSession = 0x0011
	wmEndSession      = 0x0016
	wmCommand         = 0x0111
	wmLButtonUp       = 0x0202
	wmRButtonUp       = 0x0205
	wmLButtonDblClk   = 0x0203
	wmTray            = 0x8000 + 10 // WM_APP+10 (WM_APP itself is used by the webview library)
	wmShowMain        = 0x8000 + 11

	swHide    = 0
	swShow    = 5
	swRestore = 9

	nimAdd    = 0
	nimModify = 1
	nimDelete = 2
	nifMsg    = 1
	nifIcon   = 2
	nifTip    = 4

	mfString    = 0x0000
	mfSeparator = 0x0800
	mfChecked   = 0x0008
	tpmReturn   = 0x0100
	tpmRight    = 0x0008

	menuOpen   = 1
	menuToggle = 2
	menuExit   = 3
)

type notifyIconData struct {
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

var (
	mainHwnd       uintptr
	origWndProc    uintptr
	trayIcon       uintptr
	taskbarCreated uintptr
	quitting       atomic.Bool
	trayRunning    bool
	balloonShown   bool
	ui             webview2.WebView
)

func u16(s string) *uint16 { p, _ := windows.UTF16PtrFromString(s); return p }

func main() {
	runtime.LockOSThread()
	app0 := newApp([]string{"127.0.0.1:53", "[::1]:53"})

	for _, arg := range os.Args[1:] {
		if arg == "--restore" { // emergency: give Windows its DNS back and exit
			_ = sysRestoreDNS(app0.cfg)
			return
		}
	}
	background := len(os.Args) > 1 && os.Args[1] == "--background"

	// one copy only: a second start brings the running window forward
	if _, err := windows.CreateMutex(nil, false, u16("Local\\SkysparkleDNSApp")); err == windows.ERROR_ALREADY_EXISTS {
		if h, _, _ := pFindWindowW.Call(uintptr(unsafe.Pointer(u16("webview"))), uintptr(unsafe.Pointer(u16(appName)))); h != 0 {
			pPostMessageW.Call(h, wmShowMain, 0, 0)
		}
		return
	}
	if !isAdmin() {
		pMessageBoxW.Call(0, uintptr(unsafe.Pointer(u16("Skysparkle needs administrator rights to change the DNS settings of this computer."))),
			uintptr(unsafe.Pointer(u16(appName))), 0x30)
		return
	}

	theApp = app0
	if theApp.cfg.get().Lang == "" {
		lang := sysLang()
		theApp.cfg.update(func(c *Config) { c.Lang = lang })
	}

	// the process is DPI aware, so sizes are in physical pixels
	dpi := uint(96)
	if pGetDpiForSystem.Find() == nil {
		if d, _, _ := pGetDpiForSystem.Call(); d >= 96 {
			dpi = uint(d)
		}
	}
	px := func(v uint) uint { return v * dpi / 96 }
	sw, _, _ := pGetSystemMetrics.Call(0) // SM_CXSCREEN
	sh, _, _ := pGetSystemMetrics.Call(1)
	width, height := px(1320), px(860)
	if sw > 0 && width > uint(sw)*92/100 {
		width = uint(sw) * 92 / 100
	}
	if sh > 0 && height > uint(sh)*88/100 {
		height = uint(sh) * 88 / 100
	}

	w := webview2.NewWithOptions(webview2.WebViewOptions{
		Debug:     false,
		AutoFocus: true,
		DataPath:  filepath.Join(dataDir(), "WebView2"),
		WindowOptions: webview2.WindowOptions{
			Title:  appName,
			Width:  width,
			Height: height,
			IconId: iconID,
			Center: true,
		},
	})
	if w == nil {
		pMessageBoxW.Call(0, uintptr(unsafe.Pointer(u16("Microsoft Edge WebView2 Runtime is missing. Install it from microsoft.com/edge/webview2 and start Skysparkle again."))),
			uintptr(unsafe.Pointer(u16(appName))), 0x10)
		return
	}
	ui = w
	mainHwnd = uintptr(w.Window())
	if background {
		pShowWindow.Call(mainHwnd, swHide)
	}
	w.SetSize(int(px(960)), int(px(640)), webview2.HintMin)
	titleBarTheme(mainHwnd, theApp.cfg.get().Theme == "dark" || (theApp.cfg.get().Theme != "light" && !sysLightTheme()))

	bind(w)
	w.SetHtml(pageHTML())

	origWndProc, _, _ = pSetWindowLongPtrW.Call(mainHwnd, uintptr(^uintptr(3)), windows.NewCallback(wndProc)) // GWLP_WNDPROC = -4
	taskbarCreated, _, _ = pRegisterWindowMessageW.Call(uintptr(unsafe.Pointer(u16("TaskbarCreated"))))
	addTray()

	theApp.startup()
	w.Run()

	removeTray()
	theApp.shutdown()
}

// titleBarTheme matches the window frame to the page: graphite in the dark theme,
// the light grey of the sidebar in the light one.
func titleBarTheme(hwnd uintptr, dark bool) {
	on := int32(0)
	caption, border := uint32(0x00F3F4F3), uint32(0x00DCDFDC) // COLORREF is BGR
	if dark {
		on = 1
		caption, border = 0x000B0A0A, 0x001C1A18
	}
	pDwmSetWindowAttribute.Call(hwnd, 20, uintptr(unsafe.Pointer(&on)), 4) // DWMWA_USE_IMMERSIVE_DARK_MODE
	pDwmSetWindowAttribute.Call(hwnd, 35, uintptr(unsafe.Pointer(&caption)), 4)
	pDwmSetWindowAttribute.Call(hwnd, 34, uintptr(unsafe.Pointer(&border)), 4)
}

func showMain() {
	if iconic, _, _ := pIsIconic.Call(mainHwnd); iconic != 0 {
		pShowWindow.Call(mainHwnd, swRestore)
	} else {
		pShowWindow.Call(mainHwnd, swShow)
	}
	pSetForegroundWindow.Call(mainHwnd)
}

func wndProc(hwnd, msg, wp, lp uintptr) uintptr {
	switch msg {
	case wmClose:
		if !quitting.Load() {
			// closing the window keeps the protection running in the tray
			pShowWindow.Call(hwnd, swHide)
			if !balloonShown {
				balloonShown = true
				showBalloon()
			}
			return 0
		}
	case wmQueryEndSession:
		return 1
	case wmEndSession:
		if wp != 0 {
			// Windows is shutting down: leave the network settings clean
			theApp.shutdown()
			removeTray()
		}
		return 0
	case wmShowMain:
		showMain()
		return 0
	case wmTray:
		switch lp & 0xFFFF {
		case wmLButtonUp, wmLButtonDblClk:
			showMain()
		case wmRButtonUp:
			trayMenu(hwnd)
		}
		return 0
	}
	if taskbarCreated != 0 && msg == taskbarCreated {
		addTray() // Explorer restarted
	}
	r, _, _ := pCallWindowProcW.Call(origWndProc, hwnd, msg, wp, lp)
	return r
}

func trayData() *notifyIconData {
	d := &notifyIconData{HWnd: mainHwnd, UID: 1, UFlags: nifMsg | nifIcon | nifTip, UCallbackMessage: wmTray}
	d.CbSize = uint32(unsafe.Sizeof(*d))
	if trayIcon == 0 {
		cx, _, _ := pGetSystemMetrics.Call(49) // SM_CXSMICON
		cy, _, _ := pGetSystemMetrics.Call(50)
		var hinst windows.Handle
		_ = windows.GetModuleHandleEx(0, nil, &hinst)
		trayIcon, _, _ = pLoadImageW.Call(uintptr(hinst), iconID, 1, cx, cy, 0)
	}
	d.HIcon = trayIcon
	tip := appName + " DNS"
	if theApp != nil && theApp.eng.isRunning() {
		tip += " — " + trText("on")
	} else {
		tip += " — " + trText("off")
	}
	copy(d.SzTip[:], windows.StringToUTF16(tip))
	return d
}

func showBalloon() {
	d := trayData()
	d.UFlags |= 0x10 // NIF_INFO
	copy(d.SzInfoTitle[:], windows.StringToUTF16(appName))
	copy(d.SzInfo[:], windows.StringToUTF16(trText("tray")))
	pShellNotifyIconW.Call(nimModify, uintptr(unsafe.Pointer(d)))
}

func addTray()    { pShellNotifyIconW.Call(nimAdd, uintptr(unsafe.Pointer(trayData()))) }
func updateTray() { pShellNotifyIconW.Call(nimModify, uintptr(unsafe.Pointer(trayData()))) }
func removeTray() {
	d := &notifyIconData{HWnd: mainHwnd, UID: 1}
	d.CbSize = uint32(unsafe.Sizeof(*d))
	pShellNotifyIconW.Call(nimDelete, uintptr(unsafe.Pointer(d)))
}

func trayMenu(hwnd uintptr) {
	m, _, _ := pCreatePopupMenu.Call()
	pAppendMenuW.Call(m, mfString, menuOpen, uintptr(unsafe.Pointer(u16(trText("open")))))
	flags := uintptr(mfString)
	if theApp.eng.isRunning() {
		flags |= mfChecked
	}
	pAppendMenuW.Call(m, flags, menuToggle, uintptr(unsafe.Pointer(u16(trText("prot")))))
	pAppendMenuW.Call(m, mfSeparator, 0, 0)
	pAppendMenuW.Call(m, mfString, menuExit, uintptr(unsafe.Pointer(u16(trText("exit")))))
	var pt struct{ X, Y int32 }
	pGetCursorPos.Call(uintptr(unsafe.Pointer(&pt)))
	pSetForegroundWindow.Call(hwnd)
	cmd, _, _ := pTrackPopupMenu.Call(m, tpmReturn|tpmRight, uintptr(pt.X), uintptr(pt.Y), 0, hwnd, 0)
	pDestroyMenu.Call(m)
	switch cmd {
	case menuOpen:
		showMain()
	case menuToggle:
		theApp.toggle(!theApp.eng.isRunning())
	case menuExit:
		quitting.Store(true)
		pShowWindow.Call(hwnd, swHide)
		pDestroyWindow.Call(hwnd)
	}
}

// bind exposes the app to the page. Every call returns quickly: slow work runs in
// the background and the page polls getState.
func bind(w webview2.WebView) {
	w.Bind("getState", func(hours int) uiState {
		if hours <= 0 {
			hours = 24 * 7
		}
		st := theApp.state(hours)
		if st.Engine.Running != trayRunning { // runs on the UI thread
			trayRunning = st.Engine.Running
			updateTray()
		}
		return st
	})
	w.Bind("getLog", func(filter string) []logEntry { return theApp.st.recentLog(filter, 300) })
	w.Bind("setProtection", func(on bool) bool { return theApp.toggle(on) })
	w.Bind("saveKey", func(k string) string { return theApp.saveKey(k) })
	w.Bind("removeKey", func() { theApp.removeKey() })
	w.Bind("setProvider", func(id string) string { return theApp.setProvider(id) })
	w.Bind("setCustom", func(u string, h3 bool) string { return theApp.setCustom(u, h3) })
	w.Bind("setHTTP3", func(on bool) { theApp.setHTTP3(on) })
	w.Bind("setList", func(id string, on bool) { theApp.setList(id, on) })
	w.Bind("addList", func(name, u string) string { return theApp.addList(name, u) })
	w.Bind("removeList", func(id string) { theApp.removeList(id) })
	w.Bind("setRules", func(r string) { theApp.setRules(r) })
	w.Bind("updateLists", func() { go theApp.updateLists(0) })
	w.Bind("setAutostart", func(on bool) { theApp.setAutostart(on) })
	w.Bind("setLang", func(l string) {
		if validLang(l) {
			theApp.cfg.update(func(c *Config) { c.Lang = l })
		}
	})
	w.Bind("setTheme", func(t string) {
		if validTheme(t) {
			theApp.cfg.update(func(c *Config) { c.Theme = t })
		}
	})
	w.Bind("themeApplied", func(dark bool) { titleBarTheme(mainHwnd, dark) })
	w.Bind("setBootstrap", func(s string) string { return theApp.setBootstrap(s) })
	w.Bind("clearStats", func() { theApp.st.reset() })
	w.Bind("clearCache", func() { theApp.eng.clearCache() })
	w.Bind("restoreDNS", func() { theApp.async(func() error { return theApp.disable(true) }) })
	w.Bind("openURL", func(u string) { openURL(u) })
	w.Bind("hideWindow", func() { pShowWindow.Call(mainHwnd, swHide) })
}
