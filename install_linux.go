//go:build linux && !nogui

package main

import (
	_ "embed"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
)

//go:embed linux/cc.skysparkle.dns.policy
var polkitPolicy string

//go:embed icon.png
var iconPNG []byte

const (
	instBin     = "/usr/local/bin/skysparkle-dns"
	instPolicy  = "/usr/share/polkit-1/actions/cc.skysparkle.dns.policy"
	instIcon    = "/usr/local/share/icons/hicolor/256x256/apps/skysparkle-dns.png"
	instDesktop = "/usr/local/share/applications/skysparkle-dns.desktop"
)

// install puts the app in /usr/local and lets polkit run the DNS helper for the
// signed-in user without a password. "sudo ./skysparkle-dns --install"
func install() error {
	if os.Geteuid() != 0 {
		return fmt.Errorf("run it with sudo: sudo %s --install", os.Args[0])
	}
	self, err := os.Executable()
	if err != nil {
		return err
	}
	self, _ = filepath.EvalSymlinks(self)
	bin, err := os.ReadFile(self)
	if err != nil {
		return err
	}
	files := []struct {
		path string
		data []byte
		mode os.FileMode
	}{
		{instBin, bin, 0o755},
		{installedHelp, []byte(helperScript), 0o755},
		{instPolicy, []byte(polkitPolicy), 0o644},
		{instIcon, iconPNG, 0o644},
		{instDesktop, []byte(desktopEntry(instBin, false)), 0o644},
	}
	for _, f := range files {
		if err := os.MkdirAll(filepath.Dir(f.path), 0o755); err != nil {
			return err
		}
		tmp := f.path + ".new"
		if err := os.WriteFile(tmp, f.data, f.mode); err != nil {
			return err
		}
		_ = os.Chmod(tmp, f.mode)
		if err := os.Rename(tmp, f.path); err != nil {
			return err
		}
		fmt.Println("  " + f.path)
	}
	_ = exec.Command("gtk-update-icon-cache", "-q", "-t", "/usr/local/share/icons/hicolor").Run()
	_ = exec.Command("update-desktop-database", "-q", "/usr/local/share/applications").Run()
	fmt.Println("Skysparkle DNS is installed. Start it from the app menu or with: skysparkle-dns")
	return nil
}

func uninstall() error {
	if os.Geteuid() != 0 {
		return fmt.Errorf("run it with sudo: sudo %s --uninstall", os.Args[0])
	}
	_ = exec.Command("/bin/sh", "-c", helperScript, "dns-helper", "off").Run()
	for _, p := range []string{instDesktop, instIcon, instPolicy, installedHelp, instBin} {
		if err := os.Remove(p); err == nil {
			fmt.Println("  removed " + p)
		}
	}
	_ = os.Remove(filepath.Dir(installedHelp))
	fmt.Println("Skysparkle DNS is removed. Settings stay in ~/.config/Skysparkle.")
	return nil
}
