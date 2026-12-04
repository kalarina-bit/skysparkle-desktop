package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"sync"
)

const (
	appName    = "Skysparkle"
	appVersion = "1.2.0"
	siteURL    = "https://skysparkle.cc"
	keyPageURL = "https://skysparkle.cc/login"
	privacyURL = "https://skysparkle.cc/privacy?lang=en"
)

// dohBase is a variable only so tests can point it at a local server.
var dohBase = "https://skysparkle.cc/dns/"

var (
	keyRe   = regexp.MustCompile(`^[A-Za-z0-9_-]{24}$`)
	keyInRe = regexp.MustCompile(`/dns/([A-Za-z0-9_-]{24})(?:[/?#].*)?$`)
)

// parseKey accepts the key itself or the whole address copied from the account page.
func parseKey(input string) string {
	t := strings.TrimSpace(input)
	if keyRe.MatchString(t) {
		return t
	}
	if m := keyInRe.FindStringSubmatch(t); m != nil {
		return m[1]
	}
	return ""
}

// savedDNS keeps the DNS servers an interface had before Skysparkle took over.
// Empty lists mean the interface got its DNS from DHCP.
type savedDNS struct {
	V4 string `json:"v4"`
	V6 string `json:"v6"`
}

// listCfg is one blocklist the user switched on or added.
type listCfg struct {
	ID     string `json:"id"`
	Name   string `json:"name,omitempty"` // own lists only
	URL    string `json:"url,omitempty"`  // own lists only
	On     bool   `json:"on"`
	Custom bool   `json:"custom,omitempty"`
}

type Config struct {
	Key         string              `json:"key"`
	Provider    string              `json:"provider"`
	CustomURL   string              `json:"customUrl"`
	CustomHTTP3 bool                `json:"customHttp3"`
	HTTP3       bool                `json:"http3"`
	Protection  bool                `json:"protection"`
	Lists       []listCfg           `json:"lists"`
	Rules       string              `json:"rules"`
	Autostart   bool                `json:"autostart"`
	Bootstrap   []string            `json:"bootstrap"`
	Lang        string              `json:"lang"`
	Theme       string              `json:"theme"` // system, light or dark
	Saved       map[string]savedDNS `json:"saved"` // by interface index
}

type configStore struct {
	mu   sync.Mutex
	path string
	c    Config
}

func dataDir() string {
	base, err := os.UserCacheDir() // %LOCALAPPDATA% on Windows
	if runtime.GOOS == "linux" {
		base, err = os.UserConfigDir() // ~/.config
	}
	if err != nil {
		base = os.TempDir()
	}
	dir := filepath.Join(base, appName)
	_ = os.MkdirAll(dir, 0o700)
	return dir
}

func loadConfig() *configStore {
	s := &configStore{path: filepath.Join(dataDir(), "config.json")}
	s.c = Config{
		Provider:  "skysparkle",
		HTTP3:     true,
		Lists:     []listCfg{{ID: "hz-pro", On: true}},
		Bootstrap: []string{"9.9.9.9", "149.112.112.112"},
	}
	if b, err := os.ReadFile(s.path); err == nil {
		_ = json.Unmarshal(b, &s.c)
	}
	if s.c.Provider == "" {
		s.c.Provider = "skysparkle"
	}
	if len(s.c.Bootstrap) == 0 {
		s.c.Bootstrap = []string{"9.9.9.9", "149.112.112.112"}
	}
	if s.c.Saved == nil {
		s.c.Saved = map[string]savedDNS{}
	}
	return s
}

func (s *configStore) get() Config {
	s.mu.Lock()
	defer s.mu.Unlock()
	c := s.c
	c.Bootstrap = append([]string(nil), s.c.Bootstrap...)
	c.Lists = append([]listCfg(nil), s.c.Lists...)
	c.Saved = map[string]savedDNS{}
	for k, v := range s.c.Saved {
		c.Saved[k] = v
	}
	return c
}

func (s *configStore) update(f func(c *Config)) {
	s.mu.Lock()
	f(&s.c)
	b, _ := json.MarshalIndent(s.c, "", "  ")
	s.mu.Unlock()
	tmp := s.path + ".tmp"
	if os.WriteFile(tmp, b, 0o600) == nil {
		_ = os.Rename(tmp, s.path)
	}
}
