package main

import (
	"embed"
	"encoding/base64"
	"encoding/json"
	"path"
	"runtime"
	"strings"
)

//go:embed ui/index.html ui/fonts/Geist.woff2 ui/fonts/GeistMono.woff2 ui/icons
var uiFS embed.FS

// pageHTML builds the single page: fonts and optional PNG category icons are inlined,
// so the window never needs the network.
func pageHTML() string {
	read := func(p string) []byte { b, _ := uiFS.ReadFile(p); return b }
	html := string(read("ui/index.html"))
	icons := map[string]string{}
	if entries, err := uiFS.ReadDir("ui/icons"); err == nil {
		for _, e := range entries {
			name := e.Name()
			if strings.HasSuffix(name, ".png") {
				icons[strings.TrimSuffix(name, ".png")] = "data:image/png;base64," +
					base64.StdEncoding.EncodeToString(read(path.Join("ui/icons", name)))
			}
		}
	}
	ij, _ := json.Marshal(icons)
	return strings.NewReplacer(
		"__GEIST__", base64.StdEncoding.EncodeToString(read("ui/fonts/Geist.woff2")),
		"__GEISTMONO__", base64.StdEncoding.EncodeToString(read("ui/fonts/GeistMono.woff2")),
		"__CATICONS__", string(ij),
		"__PLATFORM__", runtime.GOOS,
		"__THEME__", currentTheme(),
	).Replace(html)
}

func currentTheme() string {
	if theApp != nil && validTheme(theApp.cfg.get().Theme) {
		return theApp.cfg.get().Theme
	}
	return "system"
}

func validTheme(t string) bool { return t == "system" || t == "light" || t == "dark" }
