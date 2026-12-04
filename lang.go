package main

import (
	"runtime"
	"strings"
)

// langs the interface is translated into; the page holds the texts, this side only
// needs the codes and the few strings of the tray menu.
var langs = []string{"en", "lt", "ru", "de", "ja", "zh"}

func validLang(l string) bool {
	for _, x := range langs {
		if x == l {
			return true
		}
	}
	return false
}

// langFromLocale maps "ru-RU", "de_DE.UTF-8", "zh-Hans-CN" and the like to a supported code.
func langFromLocale(l string) string {
	l = strings.ToLower(strings.TrimSpace(l))
	for _, x := range langs {
		if strings.HasPrefix(l, x) {
			return x
		}
	}
	return "en"
}

func osTag() string {
	if runtime.GOOS == "linux" {
		return "Linux"
	}
	return "Windows"
}

var trTexts = map[string]map[string]string{
	"en": {"open": "Open Skysparkle", "prot": "Protection", "exit": "Exit", "on": "protected", "off": "off", "tray": "Skysparkle keeps working here. Right-click the icon to exit."},
	"lt": {"open": "Atidaryti Skysparkle", "prot": "Apsauga", "exit": "Išeiti", "on": "apsaugota", "off": "išjungta", "tray": "Skysparkle toliau veikia čia. Spustelėkite piktogramą dešiniuoju pelės klavišu, kad išeitumėte."},
	"ru": {"open": "Открыть Skysparkle", "prot": "Защита", "exit": "Выйти", "on": "защита включена", "off": "выключено", "tray": "Skysparkle продолжает работать здесь. Чтобы выйти, нажмите на значок правой кнопкой."},
	"de": {"open": "Skysparkle öffnen", "prot": "Schutz", "exit": "Beenden", "on": "geschützt", "off": "aus", "tray": "Skysparkle läuft hier weiter. Zum Beenden mit der rechten Maustaste auf das Symbol klicken."},
	"ja": {"open": "Skysparkle を開く", "prot": "保護", "exit": "終了", "on": "保護中", "off": "オフ", "tray": "Skysparkle はここで動作を続けます。終了するにはアイコンを右クリックしてください。"},
	"zh": {"open": "打开 Skysparkle", "prot": "保护", "exit": "退出", "on": "已保护", "off": "已关闭", "tray": "Skysparkle 会在这里继续运行。右键点击图标即可退出。"},
}

func trText(k string) string {
	lang := "en"
	if theApp != nil {
		lang = theApp.cfg.get().Lang
	}
	if m, ok := trTexts[lang]; ok {
		return m[k]
	}
	return trTexts["en"][k]
}
