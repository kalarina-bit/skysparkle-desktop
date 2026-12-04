<p align="center">
  <img src="assets/icon.png" width="96" alt="Skysparkle DNS icon">
</p>

<h1 align="center">Skysparkle DNS for Windows &amp; Linux</h1>

<p align="center">
  <b>Encrypted DNS over HTTPS for your whole computer, with blocklists and a live query log</b><br>
  <sub>Only DNS goes through the app — the rest of your traffic stays on your normal connection. Also <a href="https://github.com/kalarina-bit/Sparkledns">for Android</a>.</sub>
</p>

<p align="center">
  <a href="https://github.com/kalarina-bit/skysparkle-desktop/releases/latest"><img src="https://img.shields.io/github/v/release/kalarina-bit/skysparkle-desktop?style=flat-square&label=release&labelColor=0a0a0b&color=2a2a2e" alt="Latest release"></a>
  <img src="https://img.shields.io/badge/windows-10%20%7C%2011-2a2a2e?style=flat-square&labelColor=0a0a0b" alt="Windows 10 and 11">
  <img src="https://img.shields.io/badge/linux-systemd--resolved-2a2a2e?style=flat-square&labelColor=0a0a0b" alt="Linux with systemd-resolved">
  <a href="LICENSE"><img src="https://img.shields.io/badge/license-GPL--3.0-2a2a2e?style=flat-square&labelColor=0a0a0b" alt="License: GPL-3.0"></a>
</p>

<p align="center">
  <a href="https://github.com/kalarina-bit/skysparkle-desktop/releases/latest"><img src="assets/badge_windows.png" height="52" alt="Download for Windows"></a>
  <a href="https://github.com/kalarina-bit/skysparkle-desktop/releases/latest"><img src="assets/badge_linux.png" height="52" alt="Download for Linux"></a>
</p>

<p align="center">
  <picture>
    <source media="(prefers-color-scheme: dark)" srcset="assets/screenshots/dashboard-dark.png">
    <img src="assets/screenshots/dashboard-light.png" width="860" alt="Skysparkle DNS dashboard">
  </picture>
</p>

<p align="center">
  <picture>
    <source media="(prefers-color-scheme: dark)" srcset="assets/screenshots/activity-dark.png">
    <img src="assets/screenshots/activity-light.png" width="280" alt="Activity: every request, live">
  </picture>
  <picture>
    <source media="(prefers-color-scheme: dark)" srcset="assets/screenshots/blocklists-dark.png">
    <img src="assets/screenshots/blocklists-light.png" width="280" alt="Blocklists">
  </picture>
  <picture>
    <source media="(prefers-color-scheme: dark)" srcset="assets/screenshots/settings-dark.png">
    <img src="assets/screenshots/settings-light.png" width="280" alt="Settings: independent DoH servers">
  </picture>
</p>

## Features

- **One switch for the whole computer** — every DNS request goes to the server you choose over DNS-over-HTTPS, HTTP/3 when the server supports it, HTTP/2 otherwise.
- **Independent servers** — Skysparkle with your personal key, Quad9, Digitale Gesellschaft, Applied Privacy, Restena, UncensoredDNS, LibreDNS, Freifunk München, dnsforge.de, CIRA Canadian Shield or your own DoH address.
- **Blocklists** — 22 ready-made lists (HaGeZi, OISD, StevenBlack, device telemetry, content), your own list URLs and rules. They run on your computer and update once a day.
- **Live query log** — every request with its result and time, filters for blocked and cached answers, and the most blocked domains.
- **Light and dark** — follows the system or your choice, in English, Lithuanian, Russian, German, Japanese and Chinese.
- **Private by design** — statistics and the log stay on your computer. No accounts, no analytics, no ads.

## Install

### Windows 10 / 11

Download **`Skysparkle-Setup.exe`** from the [latest release](https://github.com/kalarina-bit/skysparkle-desktop/releases/latest) and run it. It installs to `Program Files`, adds a Start menu shortcut and an entry in *Installed apps*. If you'd rather not install anything, take the portable **`Skysparkle.exe`**.

The app asks for administrator rights, because only an administrator can change the DNS settings of Windows. Closing the window keeps protection running in the tray. The build is not code-signed yet, so SmartScreen may show *Unknown publisher* — choose *More info → Run anyway*.

### Linux

Works on desktops with **systemd-resolved**: Ubuntu 22.04+, Fedora, Linux Mint, Pop!_OS and others. It needs WebKitGTK 4.1:

```sh
sudo apt install libwebkit2gtk-4.1-0     # Ubuntu, Debian, Mint
sudo dnf install webkit2gtk4.1           # Fedora
```

Download **`skysparkle-dns-linux-x86_64.tar.gz`**, unpack it and install once:

```sh
tar xzf skysparkle-dns-linux-x86_64.tar.gz
cd skysparkle-dns-linux-x86_64
sudo ./skysparkle-dns --install
```

Skysparkle DNS is then in the app menu and switches DNS without asking for a password. You can also run `./skysparkle-dns` straight from the folder; then the system asks for your password each time. The tray icon shows up on KDE, Cinnamon, XFCE and GNOME with the AppIndicator extension; without a tray, closing the window ends the app.

### If something goes wrong

**Settings → Restore** gives the system its previous DNS servers back, and so does `Skysparkle.exe --restore` or `skysparkle-dns --restore`. On Linux, a reboot always clears the setting too.

## How it works

The app runs a small DNS server on loopback and sends every request to the chosen DoH server. Blocklists and your rules answer right there, so a blocked domain never reaches any server.

- **Windows** — the server listens on `127.0.0.1:53` and `[::1]:53`, and every connected adapter is pointed at it through PowerShell. The previous DNS servers are saved and restored when protection is turned off or the app exits.
- **Linux** — the server listens on `127.0.0.153:5300` as your user. A systemd-resolved drop-in in `/run/systemd/resolved.conf.d/` (`DNS=127.0.0.153:5300`, `Domains=~.`) sends the whole system there. Only writing that file needs root: [`linux/dns-helper.sh`](linux/dns-helper.sh) does it through `pkexec`. While protection is on, the helper also starts a small `skysparkle-dns-guard` unit that removes the drop-in if the app dies.

The DoH server's own name is looked up through the bootstrap DNS (Quad9 by default), so the app never asks itself.

## Build

Requires Go 1.24 or newer.

**Windows** — the exe is cross-compiled from any system:

```sh
GOOS=windows GOARCH=amd64 CGO_ENABLED=0 go build -trimpath -ldflags "-H windowsgui -s -w" -o dist/Skysparkle.exe .
makensis -DVERSION=1.2.0 installer/skysparkle.nsi   # optional: dist/Skysparkle-Setup.exe (NSIS 3)
```

**Linux** — needs cgo and the GTK/WebKit headers:

```sh
sudo apt install build-essential pkg-config libgtk-3-dev libwebkit2gtk-4.1-dev   # Ubuntu, Debian
sudo dnf install gcc pkgconf-pkg-config gtk3-devel webkit2gtk4.1-devel           # Fedora
go build -trimpath -ldflags "-s -w" -o dist/skysparkle-dns .
```

**Tests** (engine, HTTP/3, blocklists) run anywhere; `nogui` skips the window code:

```sh
go test -tags nogui ./...
```

Every push builds both versions and the installer in GitHub Actions; a `v*` tag publishes them as a release.

`rsrc_windows_amd64.syso` holds the Windows icon and manifest (administrator rights, DPI awareness). After changing `icon.ico` or `app.manifest`:

```sh
go install github.com/akavel/rsrc@latest
rsrc -manifest app.manifest -ico icon.ico -arch amd64 -o rsrc_windows_amd64.syso
```

<details>
<summary><b>Project layout</b></summary>

| File | What it does |
|---|---|
| `main_windows.go` | Window (WebView2), tray icon, single instance, bindings for the page |
| `main_linux.go` | Window (WebKitGTK), tray icon, single instance, bindings for the page |
| `install_linux.go` | `--install` / `--uninstall` on Linux |
| `app.go` | Protection on/off, server and list settings, state for the page |
| `engine.go` | Local DNS server, cache, DoH over HTTP/3 and HTTP/2, bootstrap lookup |
| `providers.go` | Built-in DoH servers and the custom server |
| `blocklist.go` | Blocklist presets, downloads, own rules, lookups |
| `sys_windows.go` | Switching Windows DNS (PowerShell), autostart task, OS info |
| `sys_linux.go` | Switching DNS through systemd-resolved, autostart entry, OS info |
| `linux/` | Root helper for systemd-resolved and its polkit action |
| `dnsmsg.go` | DNS message parsing and building |
| `stats.go` | Counters, chart data, activity log |
| `config.go` | Settings file (`%LOCALAPPDATA%\Skysparkle`, `~/.config/Skysparkle`) |
| `lang.go` | Language codes and the tray menu texts |
| `ui/index.html` | The whole interface; `ui.go` inlines the fonts and the logo |
| `installer/skysparkle.nsi` | Windows installer (NSIS) |

</details>

## Third-party

- [go-webview2](https://github.com/jchv/go-webview2) — MIT (Windows)
- [webview_go](https://github.com/webview/webview_go) — MIT (Linux; a copy in `third_party/webview_go`)
- [systray](https://github.com/fyne-io/systray) — Apache-2.0 (Linux)
- [godbus](https://github.com/godbus/dbus) — BSD-2-Clause (Linux)
- [quic-go](https://github.com/quic-go/quic-go) — MIT
- [Lucide](https://lucide.dev) icons — ISC (`ui/LUCIDE-LICENSE`)
- [Geist](https://vercel.com/font) fonts — SIL OFL 1.1 (`ui/fonts/OFL.txt`)

## Sponsor

<a href="https://skysparkle.cc"><picture><source media="(prefers-color-scheme: dark)" srcset="assets/skysparkle-dark.svg"><img src="assets/skysparkle.svg" width="20" alt=""></picture></a> Sponsored by **[Skysparkle](https://skysparkle.cc)** — independent encrypted DNS from Lithuania and the app's default server. Help keep the servers running: [support Skysparkle](https://buy.stripe.com/00wcN48ak8ZHgdIghof7i00).

## License

[GPL-3.0](LICENSE)
