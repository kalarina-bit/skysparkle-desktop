//go:build linux && !nogui

package main

import (
	_ "embed"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
)

// On Linux the local server listens on an unprivileged port, so the window runs as the
// user. Only one step needs root: a systemd-resolved drop-in that points the system at
// that address. dns-helper.sh does it and is started through pkexec; after
// "skysparkle-dns --install" polkit lets the signed-in user run it without a password.

const (
	listenAddr    = "127.0.0.153:5300"
	resolvedDrop  = "/run/systemd/resolved.conf.d/skysparkle.conf" // /run: gone after a reboot
	installedHelp = "/usr/local/libexec/skysparkle-dns/dns-helper"
)

//go:embed linux/dns-helper.sh
var helperScript string

func resolvedActive() bool {
	if _, err := os.Stat("/run/systemd/resolve"); err != nil {
		return false
	}
	// programs read /etc/resolv.conf; it has to lead to resolved for the switch to matter
	if t, err := filepath.EvalSymlinks("/etc/resolv.conf"); err == nil && strings.HasPrefix(t, "/run/systemd/resolve/") {
		return true
	}
	b, _ := os.ReadFile("/etc/resolv.conf")
	return strings.Contains(string(b), "127.0.0.53")
}

func runHelper(args ...string) error {
	var cmd *exec.Cmd
	if fi, err := os.Stat(installedHelp); err == nil && fi.Mode().IsRegular() {
		cmd = exec.Command("pkexec", append([]string{installedHelp}, args...)...)
	} else {
		// not installed: the same script, passed inline; polkit asks for the password
		cmd = exec.Command("pkexec", append([]string{"/bin/sh", "-c", helperScript, "dns-helper"}, args...)...)
	}
	out, err := cmd.CombinedOutput()
	msg := strings.TrimSpace(string(out))
	if err != nil {
		if strings.Contains(msg, "no_resolved") {
			return errors.New("no_resolved")
		}
		return fmt.Errorf("sys: %v: %s", err, msg)
	}
	return nil
}

func sysEnableDNS(*configStore) error {
	if !resolvedActive() {
		return errors.New("no_resolved")
	}
	return runHelper("on", listenAddr, strconv.Itoa(os.Getpid()))
}

func sysRestoreDNS(*configStore) error {
	if _, err := os.Stat(resolvedDrop); err != nil {
		return nil // nothing of ours is active
	}
	return runHelper("off")
}

// sysAdapters returns what the loop compares between checks: the drop-in as it is now.
func sysAdapters() string {
	b, _ := os.ReadFile(resolvedDrop)
	return string(b)
}

func sysNeedsReapply() bool {
	b, err := os.ReadFile(resolvedDrop)
	return resolvedActive() && (err != nil || !strings.Contains(string(b), "DNS="+listenAddr))
}

func autostartFile() string {
	dir, err := os.UserConfigDir()
	if err != nil {
		dir = filepath.Join(os.Getenv("HOME"), ".config")
	}
	return filepath.Join(dir, "autostart", "skysparkle-dns.desktop")
}

func sysSetAutostart(on bool) error {
	f := autostartFile()
	if !on {
		if err := os.Remove(f); err != nil && !os.IsNotExist(err) {
			return err
		}
		return nil
	}
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	_ = os.MkdirAll(filepath.Dir(f), 0o755)
	return os.WriteFile(f, []byte(desktopEntry(exe, true)), 0o644)
}

func desktopEntry(exe string, background bool) string {
	execLine := strconv.Quote(exe)
	if background {
		execLine += " --background"
	}
	return "[Desktop Entry]\nType=Application\nName=Skysparkle DNS\nGenericName=Encrypted DNS\n" +
		"Comment=Encrypted DNS with blocklists\nExec=" + execLine + "\nIcon=skysparkle-dns\n" +
		"Terminal=false\nCategories=Network;Security;\nStartupWMClass=skysparkle-dns\n" +
		"Keywords=dns;doh;privacy;adblock;\n" +
		map[bool]string{true: "X-GNOME-Autostart-enabled=true\n", false: ""}[background]
}

func sysOSName() string {
	name := "Linux"
	if b, err := os.ReadFile("/etc/os-release"); err == nil {
		for _, l := range strings.Split(string(b), "\n") {
			if v, ok := strings.CutPrefix(l, "PRETTY_NAME="); ok {
				name = strings.Trim(v, `"'`)
			}
		}
	}
	if b, err := os.ReadFile("/proc/sys/kernel/osrelease"); err == nil {
		k := strings.TrimSpace(string(b))
		if i := strings.IndexAny(k, "-+"); i > 0 {
			k = k[:i]
		}
		name += " · kernel " + k
	}
	return name
}

func sysLang() string {
	for _, k := range []string{"LC_ALL", "LC_MESSAGES", "LANGUAGE", "LANG"} {
		if v := os.Getenv(k); v != "" && v != "C" && v != "POSIX" {
			return langFromLocale(v)
		}
	}
	return "en"
}

func openURL(u string) {
	if !strings.HasPrefix(u, "https://") {
		return
	}
	cmd := exec.Command("xdg-open", u)
	if cmd.Start() == nil {
		go cmd.Wait()
	}
}
