//go:build linux && !nogui

package main

/*
#cgo pkg-config: gtk+-3.0
#include <gtk/gtk.h>
#include <stdlib.h>

extern void goWindowClose(void);

static gboolean sky_on_delete(GtkWidget *w, GdkEvent *e, gpointer d) {
	goWindowClose();
	return TRUE; // the Go side decides: hide to the tray or quit
}
static void sky_prepare(const char *name) { g_set_prgname(name); g_set_application_name("Skysparkle DNS"); }
static void sky_hook(void *win) { g_signal_connect(G_OBJECT(win), "delete-event", G_CALLBACK(sky_on_delete), NULL); }
static void sky_dark(gboolean on) {
	GtkSettings *s = gtk_settings_get_default();
	if (s) g_object_set(G_OBJECT(s), "gtk-application-prefer-dark-theme", on, NULL);
}
static void sky_hide(void *win) { gtk_widget_hide(GTK_WIDGET(win)); }
static void sky_show(void *win) {
	gtk_widget_show(GTK_WIDGET(win));
	gtk_window_deiconify(GTK_WINDOW(win));
	gtk_window_present(GTK_WINDOW(win));
}
static void sky_iconify(void *win) { gtk_window_iconify(GTK_WINDOW(win)); }
static void sky_center(void *win) { gtk_window_set_position(GTK_WINDOW(win), GTK_WIN_POS_CENTER); }
static void sky_workarea(int *w, int *h) {
	*w = 0; *h = 0;
	GdkDisplay *d = gdk_display_get_default();
	if (!d) return;
	GdkMonitor *m = gdk_display_get_primary_monitor(d);
	if (!m && gdk_display_get_n_monitors(d) > 0) m = gdk_display_get_monitor(d, 0);
	if (!m) return;
	GdkRectangle r;
	gdk_monitor_get_workarea(m, &r);
	*w = r.width; *h = r.height;
}
static void sky_icon(void *win, const unsigned char *data, int len) {
	GdkPixbufLoader *l = gdk_pixbuf_loader_new();
	if (gdk_pixbuf_loader_write(l, data, len, NULL) && gdk_pixbuf_loader_close(l, NULL)) {
		GdkPixbuf *p = gdk_pixbuf_loader_get_pixbuf(l);
		if (p) { gtk_window_set_icon(GTK_WINDOW(win), p); gtk_window_set_default_icon(p); }
	} else {
		gdk_pixbuf_loader_close(l, NULL);
	}
	g_object_unref(l);
}
*/
import "C"

import (
	"fmt"
	"net"
	"os"
	"os/signal"
	"strconv"
	"sync/atomic"
	"syscall"
	"unsafe"

	"fyne.io/systray"
	"github.com/godbus/dbus/v5"
	webview "github.com/webview/webview_go"
)

var (
	ui           webview.WebView
	win          unsafe.Pointer
	quitting     atomic.Bool
	hasTray      bool
	trayRunning  bool
	balloonShown bool
	mToggle      *systray.MenuItem
)

func main() {
	for _, arg := range os.Args[1:] {
		switch arg {
		case "--restore": // emergency: give the system its DNS back and exit
			if err := sysRestoreDNS(nil); err != nil {
				fmt.Fprintln(os.Stderr, err)
				os.Exit(1)
			}
			return
		case "--install", "--uninstall":
			f := install
			if arg == "--uninstall" {
				f = uninstall
			}
			if err := f(); err != nil {
				fmt.Fprintln(os.Stderr, err)
				os.Exit(1)
			}
			return
		case "--help", "-h":
			fmt.Println("skysparkle-dns [--background] | --install | --uninstall | --restore")
			return
		}
	}
	background := len(os.Args) > 1 && os.Args[1] == "--background"

	// one copy only: a second start brings the running window forward
	sock := "@skysparkle-dns-" + strconv.Itoa(os.Getuid())
	if c, err := net.Dial("unix", sock); err == nil {
		c.Write([]byte("show\n"))
		c.Close()
		return
	}
	ln, err := net.Listen("unix", sock)
	if err != nil {
		fmt.Fprintln(os.Stderr, "Skysparkle:", err)
		return
	}

	theApp = newApp([]string{listenAddr})
	if theApp.cfg.get().Lang == "" {
		lang := sysLang()
		theApp.cfg.update(func(c *Config) { c.Lang = lang })
	}

	name := C.CString("skysparkle-dns")
	C.sky_prepare(name)
	C.free(unsafe.Pointer(name))

	w := webview.New(false)
	if w == nil {
		fmt.Fprintln(os.Stderr, "Skysparkle: cannot open a window (is WebKitGTK 4.1 installed?)")
		return
	}
	ui = w
	win = w.Window()
	// the page follows prefers-color-scheme, which WebKitGTK takes from GTK: tell GTK
	// what the desktop (or the saved choice) wants before the page loads
	switch theApp.cfg.get().Theme {
	case "dark":
		C.sky_dark(C.TRUE)
	case "light":
		C.sky_dark(C.FALSE)
	default:
		if portalDark() {
			C.sky_dark(C.TRUE)
		}
	}
	w.SetTitle(appName)
	width, height := 1320, 860
	var sw, sh C.int
	C.sky_workarea(&sw, &sh)
	if sw > 0 && width > int(sw)*92/100 {
		width = int(sw) * 92 / 100
	}
	if sh > 0 && height > int(sh)*88/100 {
		height = int(sh) * 88 / 100
	}
	w.SetSize(960, 640, webview.HintMin)
	w.SetSize(width, height, webview.HintNone)
	C.sky_center(win)
	icon := C.CBytes(iconPNG)
	C.sky_icon(win, (*C.uchar)(icon), C.int(len(iconPNG)))
	C.free(icon)
	C.sky_hook(win)

	bind(w)
	w.SetHtml(pageHTML())

	hasTray = trayAvailable()
	var trayEnd func()
	if hasTray {
		start, end := systray.RunWithExternalLoop(trayReady, nil)
		start()
		trayEnd = end
	}
	if background {
		if hasTray {
			C.sky_hide(win)
		} else {
			C.sky_iconify(win)
		}
	}

	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			c.Close()
			w.Dispatch(showMain)
		}
	}()
	sig := make(chan os.Signal, 1)
	signal.Notify(sig, syscall.SIGINT, syscall.SIGTERM, syscall.SIGHUP)
	go func() {
		<-sig
		quit()
	}()

	theApp.startup()
	w.Run()

	ln.Close()
	if trayEnd != nil {
		trayEnd()
	}
	theApp.shutdown()
	w.Destroy()
}

//export goWindowClose
func goWindowClose() {
	if quitting.Load() {
		return
	}
	if !hasTray {
		// no tray to come back from: closing the window ends the app (and turns DNS back)
		quit()
		return
	}
	C.sky_hide(win)
	if !balloonShown {
		balloonShown = true
		go notify(trText("tray"))
	}
}

func quit() {
	if quitting.Swap(true) {
		return
	}
	ui.Dispatch(func() {
		C.sky_hide(win)
		ui.Terminate()
	})
}

func showMain() { C.sky_show(win) }

// trayAvailable: GNOME without the AppIndicator extension has no tray at all.
func trayAvailable() bool {
	conn, err := dbus.SessionBus()
	if err != nil {
		return false
	}
	var owner string
	return conn.BusObject().Call("org.freedesktop.DBus.GetNameOwner", 0, "org.kde.StatusNotifierWatcher").Store(&owner) == nil
}

func trayReady() {
	systray.SetIcon(iconPNG)
	systray.SetTitle(appName)
	updateTray()
	systray.SetOnTapped(func() { ui.Dispatch(showMain) })
	mOpen := systray.AddMenuItem(trText("open"), "")
	mToggle = systray.AddMenuItemCheckbox(trText("prot"), "", theApp.eng.isRunning())
	systray.AddSeparator()
	mExit := systray.AddMenuItem(trText("exit"), "")
	go func() {
		for {
			select {
			case <-mOpen.ClickedCh:
				ui.Dispatch(showMain)
			case <-mToggle.ClickedCh:
				theApp.toggle(!theApp.eng.isRunning())
			case <-mExit.ClickedCh:
				quit()
				return
			}
		}
	}()
}

func updateTray() {
	if !hasTray {
		return
	}
	tip := appName + " DNS — " + trText("off")
	if theApp.eng.isRunning() {
		tip = appName + " DNS — " + trText("on")
	}
	systray.SetTooltip(tip)
	if mToggle != nil {
		if theApp.eng.isRunning() {
			mToggle.Check()
		} else {
			mToggle.Uncheck()
		}
	}
}

func notify(text string) {
	conn, err := dbus.SessionBus()
	if err != nil {
		return
	}
	obj := conn.Object("org.freedesktop.Notifications", "/org/freedesktop/Notifications")
	obj.Call("org.freedesktop.Notifications.Notify", 0, appName, uint32(0), "skysparkle-dns",
		appName, text, []string{}, map[string]dbus.Variant{}, int32(6000))
}

// bind exposes the app to the page. Every call returns quickly: slow work runs in
// the background and the page polls getState.
func bind(w webview.WebView) {
	w.Bind("getState", func(hours int) uiState {
		if hours <= 0 {
			hours = 24 * 7
		}
		st := theApp.state(hours)
		if st.Engine.Running != trayRunning {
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
			if hasTray { // menu texts follow the language
				go func() {
					systray.ResetMenu()
					trayReady()
				}()
			}
		}
	})
	w.Bind("setTheme", func(t string) {
		if validTheme(t) {
			theApp.cfg.update(func(c *Config) { c.Theme = t })
		}
	})
	w.Bind("themeApplied", func(dark bool) {
		v := C.gboolean(C.FALSE)
		if dark {
			v = C.TRUE
		}
		C.sky_dark(v)
	})
	w.Bind("setBootstrap", func(s string) string { return theApp.setBootstrap(s) })
	w.Bind("clearStats", func() { theApp.st.reset() })
	w.Bind("clearCache", func() { theApp.eng.clearCache() })
	w.Bind("restoreDNS", func() { theApp.async(func() error { return theApp.disable(true) }) })
	w.Bind("openURL", func(u string) { openURL(u) })
	w.Bind("hideWindow", func() {
		if hasTray {
			C.sky_hide(win)
		} else {
			C.sky_iconify(win)
		}
	})
}

// portalDark asks the desktop portal for the colour scheme (GNOME, KDE): 1 means dark.
func portalDark() bool {
	conn, err := dbus.SessionBus()
	if err != nil {
		return false
	}
	var v dbus.Variant
	obj := conn.Object("org.freedesktop.portal.Desktop", "/org/freedesktop/portal/desktop")
	if obj.Call("org.freedesktop.portal.Settings.ReadOne", 0, "org.freedesktop.appearance", "color-scheme").Store(&v) != nil {
		if obj.Call("org.freedesktop.portal.Settings.Read", 0, "org.freedesktop.appearance", "color-scheme").Store(&v) != nil {
			return false
		}
	}
	for {
		inner, ok := v.Value().(dbus.Variant)
		if !ok {
			break
		}
		v = inner
	}
	n, ok := v.Value().(uint32)
	return ok && n == 1
}
