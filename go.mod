module skysparkle

go 1.24.0

toolchain go1.24.7

replace golang.org/x/sys => github.com/golang/sys v0.38.0

require (
	fyne.io/systray v1.12.2
	github.com/godbus/dbus/v5 v5.1.0
	github.com/jchv/go-webview2 v0.0.0-20260205173254-56598839c808
	github.com/quic-go/quic-go v0.59.1
	github.com/webview/webview_go v0.0.0-00010101000000-000000000000
	golang.org/x/sys v0.38.0
)

require (
	github.com/jchv/go-winloader v0.0.0-20250406163304-c1995be93bd1 // indirect
	github.com/quic-go/qpack v0.6.0 // indirect
	golang.org/x/crypto v0.41.0 // indirect
	golang.org/x/net v0.43.0 // indirect
	golang.org/x/text v0.28.0 // indirect
)

replace (
	fyne.io/systray => github.com/fyne-io/systray v1.12.2
	github.com/webview/webview_go => ./third_party/webview_go
	go.uber.org/mock => github.com/uber-go/mock v0.5.2
	golang.org/x/crypto => github.com/golang/crypto v0.41.0
	golang.org/x/mod => github.com/golang/mod v0.27.0
	golang.org/x/net => github.com/golang/net v0.43.0
	golang.org/x/sync => github.com/golang/sync v0.16.0
	golang.org/x/text => github.com/golang/text v0.28.0
	golang.org/x/tools => github.com/golang/tools v0.36.0
	gopkg.in/check.v1 => github.com/go-check/check v0.0.0-20201130134442-10cb98267c6c
	gopkg.in/yaml.v3 => github.com/go-yaml/yaml/v3 v3.0.1
)
