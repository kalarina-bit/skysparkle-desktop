//go:build windows

package main

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"syscall"
	"unicode/utf16"
	"unsafe"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
)

const createNoWindow = 0x08000000

// runPS runs a PowerShell script without showing a console window.
func runPS(script string) (string, error) {
	u := utf16.Encode([]rune("$ProgressPreference='SilentlyContinue'\n" + script))
	b := make([]byte, len(u)*2)
	for i, v := range u {
		b[i*2] = byte(v)
		b[i*2+1] = byte(v >> 8)
	}
	cmd := exec.Command("powershell.exe", "-NoProfile", "-NonInteractive", "-ExecutionPolicy", "Bypass",
		"-EncodedCommand", base64.StdEncoding.EncodeToString(b))
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: createNoWindow}
	out, err := cmd.CombinedOutput()
	if err != nil {
		return string(out), fmt.Errorf("sys: %v: %s", err, strings.TrimSpace(string(out)))
	}
	return strings.TrimSpace(string(out)), nil
}

const enableScript = `
$ErrorActionPreference = 'Stop'
$res = @()
$cfgs = Get-NetIPConfiguration -ErrorAction SilentlyContinue | Where-Object { $_.NetAdapter.Status -eq 'Up' -and ($_.IPv4DefaultGateway -or $_.IPv6DefaultGateway) }
foreach ($c in $cfgs) {
  $g = $c.NetAdapter.InterfaceGuid
  $v4 = (Get-ItemProperty -Path "HKLM:\SYSTEM\CurrentControlSet\Services\Tcpip\Parameters\Interfaces\$g" -Name NameServer -ErrorAction SilentlyContinue).NameServer
  $v6 = (Get-ItemProperty -Path "HKLM:\SYSTEM\CurrentControlSet\Services\Tcpip6\Parameters\Interfaces\$g" -Name NameServer -ErrorAction SilentlyContinue).NameServer
  $res += [pscustomobject]@{ idx = [string]$c.InterfaceIndex; v4 = [string]$v4; v6 = [string]$v6 }
  try { Set-DnsClientServerAddress -InterfaceIndex $c.InterfaceIndex -ServerAddresses @('127.0.0.1','::1') }
  catch { Set-DnsClientServerAddress -InterfaceIndex $c.InterfaceIndex -ServerAddresses @('127.0.0.1') }
}
Clear-DnsClientCache
ConvertTo-Json -Compress -InputObject @($res)
`

func isLoopbackList(s string) bool {
	return strings.Contains(s, "127.0.0.1") || strings.Contains(s, "::1")
}

// sysEnableDNS points every connected adapter at 127.0.0.1 / ::1 and remembers what was there.
func sysEnableDNS(cfg *configStore) error {
	out, err := runPS(enableScript)
	if err != nil {
		return err
	}
	var res []struct {
		Idx string `json:"idx"`
		V4  string `json:"v4"`
		V6  string `json:"v6"`
	}
	if i := strings.Index(out, "["); i >= 0 {
		out = out[i:]
	}
	if err := json.Unmarshal([]byte(out), &res); err != nil {
		return fmt.Errorf("sys: %v", err)
	}
	if len(res) == 0 {
		return errors.New("sys: no_network")
	}
	cfg.update(func(c *Config) {
		for _, r := range res {
			if isLoopbackList(r.V4) || isLoopbackList(r.V6) {
				// already ours (left over from a crash): keep what was saved before
				if _, ok := c.Saved[r.Idx]; !ok {
					c.Saved[r.Idx] = savedDNS{}
				}
				continue
			}
			c.Saved[r.Idx] = savedDNS{V4: strings.TrimSpace(r.V4), V6: strings.TrimSpace(r.V6)}
		}
	})
	return nil
}

// sysRestoreDNS gives every adapter that points at loopback its previous DNS back
// (or DHCP when it had none).
func sysRestoreDNS(cfg *configStore) error {
	saved, _ := json.Marshal(cfg.get().Saved)
	script := `
$ErrorActionPreference = 'Continue'
$saved = ConvertFrom-Json @'
` + string(saved) + `
'@
$byIdx = Get-DnsClientServerAddress | Group-Object InterfaceIndex
foreach ($grp in $byIdx) {
  $all = @($grp.Group | ForEach-Object { $_.ServerAddresses })
  if (-not (($all -contains '127.0.0.1') -or ($all -contains '::1'))) { continue }
  $idx = [string]$grp.Name
  $s = $saved.$idx
  $list = @()
  if ($s) {
    $list += @($s.v4 -split '[ ,;]' | Where-Object { $_ -and $_ -ne '127.0.0.1' })
    $list += @($s.v6 -split '[ ,;]' | Where-Object { $_ -and $_ -ne '::1' })
  }
  if ($list.Count -gt 0) { Set-DnsClientServerAddress -InterfaceIndex ([int]$idx) -ServerAddresses $list }
  else { Set-DnsClientServerAddress -InterfaceIndex ([int]$idx) -ResetServerAddresses }
}
Clear-DnsClientCache
'ok'
`
	_, err := runPS(script)
	if err == nil {
		cfg.update(func(c *Config) { c.Saved = map[string]savedDNS{} })
	}
	return err
}

// sysNeedsReapply is a cheap check (no PowerShell): is there a connected adapter
// with a gateway whose DNS is not ours?
func sysNeedsReapply() bool {
	var size uint32 = 15000
	for i := 0; i < 3; i++ {
		buf := make([]byte, size)
		aa := (*windows.IpAdapterAddresses)(unsafe.Pointer(&buf[0]))
		err := windows.GetAdaptersAddresses(windows.AF_UNSPEC, windows.GAA_FLAG_INCLUDE_GATEWAYS, 0, aa, &size)
		if err == windows.ERROR_BUFFER_OVERFLOW {
			continue
		}
		if err != nil {
			return false
		}
		for a := aa; a != nil; a = a.Next {
			if a.OperStatus != windows.IfOperStatusUp || a.FirstGatewayAddress == nil {
				continue
			}
			ours := false
			for d := a.FirstDnsServerAddress; d != nil; d = d.Next {
				if ip := d.Address.IP(); ip != nil && ip.IsLoopback() {
					ours = true
					break
				}
			}
			if !ours {
				return true
			}
		}
		return false
	}
	return false
}

// sysAdapters lists the connected adapters that have a gateway, e.g. "12,17".
func sysAdapters() string {
	var size uint32 = 15000
	for i := 0; i < 3; i++ {
		buf := make([]byte, size)
		aa := (*windows.IpAdapterAddresses)(unsafe.Pointer(&buf[0]))
		err := windows.GetAdaptersAddresses(windows.AF_UNSPEC, windows.GAA_FLAG_INCLUDE_GATEWAYS, 0, aa, &size)
		if err == windows.ERROR_BUFFER_OVERFLOW {
			continue
		}
		if err != nil {
			return ""
		}
		var ids []string
		for a := aa; a != nil; a = a.Next {
			if a.OperStatus == windows.IfOperStatusUp && a.FirstGatewayAddress != nil {
				ids = append(ids, fmt.Sprint(a.IfIndex))
			}
		}
		return strings.Join(ids, ",")
	}
	return ""
}

func psQuote(s string) string { return "'" + strings.ReplaceAll(s, "'", "''") + "'" }

// sysSetAutostart registers a logon task that starts the app elevated without a UAC prompt,
// also on battery power.
func sysSetAutostart(on bool) error {
	if !on {
		_, err := runPS(`Unregister-ScheduledTask -TaskName 'Skysparkle' -Confirm:$false -ErrorAction SilentlyContinue; 'ok'`)
		return err
	}
	exe, err := os.Executable()
	if err != nil {
		return fmt.Errorf("sys: %v", err)
	}
	script := `
$ErrorActionPreference = 'Stop'
$user = "$env:USERDOMAIN\$env:USERNAME"
$a = New-ScheduledTaskAction -Execute ` + psQuote(exe) + ` -Argument '--background'
$t = New-ScheduledTaskTrigger -AtLogOn -User $user
$p = New-ScheduledTaskPrincipal -UserId $user -RunLevel Highest -LogonType Interactive
$s = New-ScheduledTaskSettingsSet -AllowStartIfOnBatteries -DontStopIfGoingOnBatteries -ExecutionTimeLimit ([TimeSpan]::Zero) -MultipleInstances IgnoreNew
Register-ScheduledTask -TaskName 'Skysparkle' -Action $a -Trigger $t -Principal $p -Settings $s -Force | Out-Null
'ok'
`
	_, err = runPS(script)
	return err
}

func sysOSName() string {
	v := windows.RtlGetVersion()
	if v.MajorVersion == 10 && v.BuildNumber >= 22000 {
		return fmt.Sprintf("Windows 11 · build %d", v.BuildNumber)
	}
	return fmt.Sprintf("Windows %d.%d · build %d", v.MajorVersion, v.MinorVersion, v.BuildNumber)
}

func sysLang() string {
	langs, err := windows.GetUserPreferredUILanguages(windows.MUI_LANGUAGE_NAME)
	if err != nil || len(langs) == 0 {
		return "en"
	}
	return langFromLocale(langs[0])
}

func openURL(u string) {
	if !strings.HasPrefix(u, "https://") {
		return
	}
	verb, _ := windows.UTF16PtrFromString("open")
	file, _ := windows.UTF16PtrFromString(u)
	_ = windows.ShellExecute(0, verb, file, nil, nil, windows.SW_SHOWNORMAL)
}

func isAdmin() bool {
	return windows.GetCurrentProcessToken().IsElevated()
}

// sysLightTheme reads the "apps use light theme" switch of Windows (default: light).
func sysLightTheme() bool {
	k, err := registry.OpenKey(registry.CURRENT_USER, `Software\Microsoft\Windows\CurrentVersion\Themes\Personalize`, registry.QUERY_VALUE)
	if err != nil {
		return true
	}
	defer k.Close()
	v, _, err := k.GetIntegerValue("AppsUseLightTheme")
	return err != nil || v != 0
}
