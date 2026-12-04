package main

import (
	"fmt"
	"net/url"
	"strings"
	"sync"
	"time"
)

// theApp is the running app; the window and tray code reach it from their callbacks.
var theApp *app

// app ties the engine, the system DNS settings and the UI together.
type app struct {
	cfg *configStore
	st  *stats
	bl  *blocklists
	eng *engine

	mu       sync.Mutex
	busy     bool
	lastErr  string // code shown in the UI; cleared by the next successful action
	testMs   int
	adapters string // connected adapters when DNS was last applied

	quit chan struct{}
}

func newApp(addrs []string) *app {
	cfg := loadConfig()
	st := loadStats()
	bl := newBlocklists()
	a := &app{cfg: cfg, st: st, bl: bl, eng: newEngine(cfg, st, bl, addrs), quit: make(chan struct{})}
	c := cfg.get()
	bl.load(c.Lists)
	bl.rebuild(c.Lists, c.Rules)
	return a
}

// async runs a slow action (PowerShell, network) off the UI thread.
func (a *app) async(f func() error) bool {
	a.mu.Lock()
	if a.busy {
		a.mu.Unlock()
		return false
	}
	a.busy = true
	a.mu.Unlock()
	go func() {
		err := f()
		a.mu.Lock()
		a.busy = false
		if err != nil {
			a.lastErr = errCode(err)
		} else {
			a.lastErr = ""
		}
		a.mu.Unlock()
	}()
	return true
}

func errCode(err error) string {
	s := err.Error()
	switch {
	case strings.HasPrefix(s, "no_key"):
		return "no_key"
	case strings.HasPrefix(s, "bad_url"):
		return "bad_url"
	case strings.HasPrefix(s, "no_resolved"):
		return "no_resolved"
	case strings.HasPrefix(s, "port_busy"):
		return "port_busy"
	case strings.Contains(s, "http_401"), strings.Contains(s, "http_403"):
		return "bad_key"
	case strings.Contains(s, "http_404"):
		return "bad_server"
	case strings.Contains(s, "http_429"):
		return "limit"
	case strings.Contains(s, "no_network"):
		return "network"
	case strings.HasPrefix(s, "sys:"):
		return "sys"
	}
	return "network"
}

// enable starts the local server first and only then points Windows at it,
// so the computer is never left without a working DNS.
func (a *app) enable() error {
	if err := a.eng.start(); err != nil {
		return err
	}
	if _, err := a.eng.test(); err != nil {
		a.eng.stop()
		return err
	}
	if err := sysEnableDNS(a.cfg); err != nil {
		a.eng.stop()
		_ = sysRestoreDNS(a.cfg)
		return err
	}
	a.eng.sysDNS.Store(true)
	a.mu.Lock()
	a.adapters = sysAdapters()
	a.mu.Unlock()
	a.cfg.update(func(c *Config) { c.Protection = true })
	go a.fetchMissingLists()
	return nil
}

func (a *app) disable(remember bool) error {
	err := sysRestoreDNS(a.cfg)
	a.eng.sysDNS.Store(false)
	a.eng.stop()
	if remember {
		a.cfg.update(func(c *Config) { c.Protection = false })
	}
	return err
}

func (a *app) toggle(on bool) bool {
	return a.async(func() error {
		if on {
			return a.enable()
		}
		return a.disable(true)
	})
}

// ---- server ----

func (a *app) saveKey(input string) string {
	k := parseKey(input)
	if k == "" {
		return "bad_format"
	}
	a.cfg.update(func(c *Config) { c.Key = k; c.Provider = "skysparkle" })
	a.serverChanged()
	return ""
}

func (a *app) removeKey() {
	a.cfg.update(func(c *Config) { c.Key = "" })
	if a.cfg.get().Provider == "skysparkle" {
		a.async(func() error { return a.disable(false) })
	}
}

func (a *app) setProvider(id string) string {
	if _, ok := providerByID(id); !ok && id != customID {
		return "bad_url"
	}
	a.cfg.update(func(c *Config) { c.Provider = id })
	a.serverChanged()
	return ""
}

func (a *app) setCustom(u string, h3 bool) string {
	u = strings.TrimSpace(u)
	if !validCustomURL(u) {
		return "bad_url"
	}
	a.cfg.update(func(c *Config) { c.CustomURL = u; c.CustomHTTP3 = h3; c.Provider = customID })
	a.serverChanged()
	return ""
}

func (a *app) setHTTP3(on bool) {
	a.cfg.update(func(c *Config) { c.HTTP3 = on })
	a.eng.resetConns()
}

// serverChanged checks the new server and, if the protection is on, keeps it on with the new one.
func (a *app) serverChanged() {
	a.eng.clearCache()
	a.eng.resetConns()
	a.async(func() error {
		ms, err := a.eng.test()
		a.mu.Lock()
		a.testMs = ms
		a.mu.Unlock()
		if err != nil {
			return err
		}
		if !a.eng.isRunning() {
			return a.enable()
		}
		return nil
	})
}

// ---- blocklists ----

func (a *app) setList(id string, on bool) {
	if _, ok := presetByID(id); !ok {
		found := false
		for _, l := range a.cfg.get().Lists {
			found = found || l.ID == id
		}
		if !found {
			return
		}
	}
	a.cfg.update(func(c *Config) {
		for i := range c.Lists {
			if c.Lists[i].ID == id {
				c.Lists[i].On = on
				return
			}
		}
		c.Lists = append(c.Lists, listCfg{ID: id, On: on})
	})
	a.applyLists()
	if on {
		go a.fetchMissingLists()
	}
}

func (a *app) addList(name, u string) string {
	u = strings.TrimSpace(u)
	pu, err := url.Parse(u)
	if err != nil || (pu.Scheme != "https" && pu.Scheme != "http") || pu.Host == "" {
		return "bad_url"
	}
	name = strings.TrimSpace(name)
	if name == "" {
		name = pu.Host
	}
	if len([]rune(name)) > 60 {
		name = string([]rune(name)[:60])
	}
	id := fmt.Sprintf("my-%d", time.Now().UnixNano()%1e12)
	a.cfg.update(func(c *Config) {
		c.Lists = append(c.Lists, listCfg{ID: id, Name: name, URL: u, On: true, Custom: true})
	})
	go func() {
		if a.bl.download(a.eng.client, id, u) == nil {
			a.applyLists()
		}
	}()
	return ""
}

func (a *app) removeList(id string) {
	a.cfg.update(func(c *Config) {
		out := c.Lists[:0]
		for _, l := range c.Lists {
			if !(l.ID == id && l.Custom) {
				out = append(out, l)
			}
		}
		c.Lists = out
	})
	a.bl.remove(id)
	a.applyLists()
}

func (a *app) setRules(rules string) {
	if len(rules) > 200_000 {
		rules = rules[:200_000]
	}
	a.cfg.update(func(c *Config) { c.Rules = rules })
	a.applyLists()
}

func (a *app) applyLists() {
	c := a.cfg.get()
	a.bl.load(c.Lists)
	a.bl.rebuild(c.Lists, c.Rules)
	a.eng.clearCache()
}

func listURL(l listCfg) string {
	if p, ok := presetByID(l.ID); ok {
		return p.URL
	}
	return l.URL
}

// fetchMissingLists downloads enabled lists that have no copy yet.
func (a *app) fetchMissingLists() {
	changed := false
	for _, l := range a.cfg.get().Lists {
		if l.On && a.bl.info(l.ID).Count == 0 && listURL(l) != "" {
			if a.bl.download(a.eng.client, l.ID, listURL(l)) == nil {
				changed = true
			}
		}
	}
	if changed {
		a.applyLists()
	}
}

// updateLists refreshes all enabled lists (or only those older than maxAge).
func (a *app) updateLists(maxAge time.Duration) {
	changed := false
	for _, l := range a.cfg.get().Lists {
		inf := a.bl.info(l.ID)
		if !l.On || listURL(l) == "" || (maxAge > 0 && inf.Updated > 0 && time.Since(time.UnixMilli(inf.Updated)) < maxAge) {
			continue
		}
		if a.bl.download(a.eng.client, l.ID, listURL(l)) == nil {
			changed = true
		}
	}
	if changed {
		a.applyLists()
	}
}

func (a *app) setAutostart(on bool) {
	a.async(func() error {
		if err := sysSetAutostart(on); err != nil {
			return err
		}
		a.cfg.update(func(c *Config) { c.Autostart = on })
		return nil
	})
}

// startup restores the previous state: protection on if it was on when the app last ran.
func (a *app) startup() {
	c := a.cfg.get()
	if _, err := currentServer(c); c.Protection && err == nil {
		a.async(func() error {
			// the network may not be up yet right after logon
			var err error
			for i := 0; i < 6; i++ {
				if err = a.enable(); err == nil {
					return nil
				}
				if errCode(err) != "network" {
					break
				}
				time.Sleep(5 * time.Second)
			}
			_ = sysRestoreDNS(a.cfg)
			return err
		})
	} else {
		// a crash or power loss may have left Windows pointing at 127.0.0.1
		go sysRestoreDNS(a.cfg)
		go a.fetchMissingLists()
	}
	go a.loop()
}

func (a *app) loop() {
	save := time.NewTicker(time.Minute)
	check := time.NewTicker(15 * time.Second)
	lists := time.NewTicker(time.Hour)
	defer save.Stop()
	defer check.Stop()
	defer lists.Stop()
	for {
		select {
		case <-a.quit:
			return
		case <-save.C:
			a.st.save()
		case <-check.C:
			// a newly connected adapter (another Wi-Fi card, cable, USB modem) comes with
			// its own DNS servers: take it over too. Only on change, so VPN clients that
			// manage their own adapter are not fought every 15 seconds.
			if a.eng.isRunning() {
				cur := sysAdapters()
				a.mu.Lock()
				changed := cur != a.adapters
				a.mu.Unlock()
				if changed && sysNeedsReapply() {
					a.async(func() error {
						err := sysEnableDNS(a.cfg)
						a.mu.Lock()
						a.adapters = sysAdapters()
						a.mu.Unlock()
						return err
					})
				} else if changed {
					a.mu.Lock()
					a.adapters = cur
					a.mu.Unlock()
				}
			}
		case <-lists.C:
			go a.updateLists(24 * time.Hour)
		}
	}
}

// shutdown gives Windows its DNS back; the saved preference stays as it was.
func (a *app) shutdown() {
	select {
	case <-a.quit:
	default:
		close(a.quit)
	}
	if a.eng.isRunning() {
		_ = a.disable(false)
	}
	a.st.save()
}

// ---- state for the page ----

type uiList struct {
	ID     string `json:"id"`
	Name   string `json:"name"`
	URL    string `json:"url"`
	Group  string `json:"group"`
	On     bool   `json:"on"`
	Custom bool   `json:"custom"`
	listInfo
}

type uiState struct {
	Version     string       `json:"version"`
	OS          string       `json:"os"`
	Lang        string       `json:"lang"`
	Theme       string       `json:"theme"`
	HasKey      bool         `json:"hasKey"`
	KeyHint     string       `json:"keyHint"`
	Provider    string       `json:"provider"`
	CustomURL   string       `json:"customUrl"`
	CustomHTTP3 bool         `json:"customHttp3"`
	HTTP3       bool         `json:"http3"`
	Providers   []provider   `json:"providers"`
	NeedSetup   bool         `json:"needSetup"`
	Protection  bool         `json:"protection"`
	Busy        bool         `json:"busy"`
	Error       string       `json:"error"`
	TestMs      int          `json:"testMs"`
	Engine      engineStatus `json:"engine"`
	Lists       []uiList     `json:"lists"`
	ListsBusy   bool         `json:"listsBusy"`
	Blocked     int          `json:"blockedDomains"`
	RuleCount   int          `json:"ruleCount"`
	Rules       string       `json:"rules"`
	Autostart   bool         `json:"autostart"`
	Bootstrap   string       `json:"bootstrap"`
	Stats       summary      `json:"stats"`
}

func (a *app) state(hours int) uiState {
	c := a.cfg.get()
	k := parseKey(c.Key)
	hint := ""
	if k != "" {
		hint = k[:4] + "••••••••" + k[len(k)-4:]
	}
	on := map[string]listCfg{}
	for _, l := range c.Lists {
		on[l.ID] = l
	}
	var lists []uiList
	for _, p := range presets {
		lists = append(lists, uiList{ID: p.ID, Name: p.Name, URL: p.URL, Group: p.Group, On: on[p.ID].On, listInfo: a.bl.info(p.ID)})
	}
	for _, l := range c.Lists {
		if l.Custom {
			lists = append(lists, uiList{ID: l.ID, Name: l.Name, URL: l.URL, Group: "custom", On: l.On, Custom: true, listInfo: a.bl.info(l.ID)})
		}
	}
	domains, rules := a.bl.total()
	a.mu.Lock()
	busy, lastErr, testMs := a.busy, a.lastErr, a.testMs
	a.mu.Unlock()
	_, srvErr := currentServer(c)
	return uiState{
		Version:     appVersion,
		OS:          sysOSName(),
		Lang:        c.Lang,
		Theme:       c.Theme,
		HasKey:      k != "",
		KeyHint:     hint,
		Provider:    c.Provider,
		CustomURL:   c.CustomURL,
		CustomHTTP3: c.CustomHTTP3,
		HTTP3:       c.HTTP3,
		Providers:   providers,
		NeedSetup:   srvErr != nil,
		Protection:  c.Protection,
		Busy:        busy,
		Error:       lastErr,
		TestMs:      testMs,
		Engine:      a.eng.status(),
		Lists:       lists,
		ListsBusy:   a.bl.anyUpdating(),
		Blocked:     domains,
		RuleCount:   rules,
		Rules:       c.Rules,
		Autostart:   c.Autostart,
		Bootstrap:   strings.Join(c.Bootstrap, ", "),
		Stats:       a.st.summary(hours),
	}
}

func (a *app) setBootstrap(s string) string {
	var out []string
	for _, f := range strings.FieldsFunc(s, func(r rune) bool { return r == ',' || r == ' ' || r == ';' }) {
		if ipOK(f) {
			out = append(out, f)
		} else {
			return "bad_ip"
		}
	}
	if len(out) == 0 {
		return "bad_ip"
	}
	a.cfg.update(func(c *Config) { c.Bootstrap = out })
	return ""
}
