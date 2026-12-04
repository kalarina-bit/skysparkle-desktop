package main

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"hash/fnv"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"
)

// preset is a list that ships with the app. All are in adblock format: an entry
// blocks the domain and its subdomains.
type preset struct {
	ID    string `json:"id"`
	Name  string `json:"name"`
	URL   string `json:"url"`
	Group string `json:"group"` // main, security, trackers, content
}

const hz = "https://raw.githubusercontent.com/hagezi/dns-blocklists/main/adblock/"

var presets = []preset{
	{"hz-light", "HaGeZi Light", hz + "light.txt", "main"},
	{"hz-multi", "HaGeZi Normal", hz + "multi.txt", "main"},
	{"hz-pro", "HaGeZi Pro", hz + "pro.txt", "main"},
	{"hz-proplus", "HaGeZi Pro++", hz + "pro.plus.txt", "main"},
	{"hz-ultimate", "HaGeZi Ultimate", hz + "ultimate.txt", "main"},
	{"oisd-small", "OISD Small", "https://small.oisd.nl/", "main"},
	{"oisd-big", "OISD Big", "https://big.oisd.nl/", "main"},
	{"stevenblack", "StevenBlack Unified", "https://raw.githubusercontent.com/StevenBlack/hosts/master/hosts", "main"},

	{"hz-tif", "HaGeZi Threat Intelligence", hz + "tif.txt", "security"},
	{"hz-fake", "HaGeZi Fake", hz + "fake.txt", "security"},
	{"hz-popup", "HaGeZi Pop-Up Ads", hz + "popupads.txt", "security"},
	{"hz-bypass", "HaGeZi DoH/VPN/Proxy Bypass", hz + "doh-vpn-proxy-bypass.txt", "security"},

	{"hz-winoffice", "Windows & Office", hz + "native.winoffice.txt", "trackers"},
	{"hz-apple", "Apple", hz + "native.apple.txt", "trackers"},
	{"hz-samsung", "Samsung", hz + "native.samsung.txt", "trackers"},
	{"hz-xiaomi", "Xiaomi", hz + "native.xiaomi.txt", "trackers"},
	{"hz-huawei", "Huawei", hz + "native.huawei.txt", "trackers"},
	{"hz-amazon", "Amazon", hz + "native.amazon.txt", "trackers"},
	{"hz-tiktok", "TikTok", hz + "native.tiktok.txt", "trackers"},

	{"hz-gambling", "HaGeZi Gambling", hz + "gambling.txt", "content"},
	{"hz-nsfw", "HaGeZi NSFW", hz + "nsfw.txt", "content"},
	{"hz-social", "HaGeZi Social Networks", hz + "social.txt", "content"},
}

func presetByID(id string) (preset, bool) {
	for _, p := range presets {
		if p.ID == id {
			return p, true
		}
	}
	return preset{}, false
}

func hashName(s string) uint64 {
	h := fnv.New64a()
	h.Write([]byte(s))
	return h.Sum64()
}

// loaded is one downloaded list: sorted domain hashes (8 bytes per domain, so even
// several large lists stay small in memory).
type loaded struct {
	hashes  []uint64
	updated time.Time
	err     string
}

type blocklists struct {
	mu       sync.RWMutex
	dir      string
	lists    map[string]*loaded // by list ID
	updating map[string]bool
	merged   []uint64            // enabled lists together, sorted, unique
	block    map[string]struct{} // own rules
	allow    map[string]struct{} // own exceptions (@@domain)
}

func newBlocklists() *blocklists {
	b := &blocklists{dir: filepath.Join(dataDir(), "lists"), lists: map[string]*loaded{}, updating: map[string]bool{}}
	_ = os.MkdirAll(b.dir, 0o700)
	return b
}

var listIDRe = regexp.MustCompile(`^[a-z0-9-]{1,40}$`)

func (b *blocklists) file(id string) string { return filepath.Join(b.dir, id+".txt") }

// parseList reads hosts, plain-domain and adblock formats.
func parseList(r io.Reader) ([]uint64, error) {
	out := make([]uint64, 0, 1<<16)
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 64*1024), 1024*1024)
	for sc.Scan() {
		if d := cleanEntry(sc.Text()); d != "" {
			out = append(out, hashName(d))
		}
	}
	slices.Sort(out)
	return slices.Compact(out), sc.Err()
}

// cleanEntry turns one list line into a domain, or "" for comments and rules it cannot use.
func cleanEntry(line string) string {
	line = strings.TrimSpace(line)
	if line == "" || line[0] == '#' || line[0] == '!' || line[0] == '[' || strings.HasPrefix(line, "@@") {
		return ""
	}
	if i := strings.IndexByte(line, '#'); i >= 0 {
		line = strings.TrimSpace(line[:i])
	}
	if f := strings.Fields(line); len(f) >= 2 { // hosts: "0.0.0.0 example.com"
		line = f[1]
	}
	line = strings.TrimPrefix(line, "||")
	line = strings.TrimSuffix(line, "^")
	line = strings.TrimPrefix(line, "*.")
	line = strings.ToLower(strings.TrimSuffix(line, "."))
	if line == "" || line == "localhost" || line == "0.0.0.0" || strings.ContainsAny(line, "/*|^$ @") || !strings.Contains(line, ".") {
		return ""
	}
	return line
}

// load reads the cached copies of the given lists (at startup and after settings change).
func (b *blocklists) load(cfgs []listCfg) {
	for _, l := range cfgs {
		b.mu.RLock()
		_, have := b.lists[l.ID]
		b.mu.RUnlock()
		if have || !listIDRe.MatchString(l.ID) {
			continue
		}
		f, err := os.Open(b.file(l.ID))
		if err != nil {
			continue
		}
		hs, _ := parseList(f)
		f.Close()
		ld := &loaded{hashes: hs}
		if st, err := os.Stat(b.file(l.ID)); err == nil {
			ld.updated = st.ModTime()
		}
		b.mu.Lock()
		b.lists[l.ID] = ld
		b.mu.Unlock()
	}
}

// rebuild merges the enabled lists and parses the own rules.
func (b *blocklists) rebuild(cfgs []listCfg, rules string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	n := 0
	for _, l := range cfgs {
		if ld := b.lists[l.ID]; l.On && ld != nil {
			n += len(ld.hashes)
		}
	}
	merged := make([]uint64, 0, n)
	for _, l := range cfgs {
		if ld := b.lists[l.ID]; l.On && ld != nil {
			merged = append(merged, ld.hashes...)
		}
	}
	slices.Sort(merged)
	b.merged = slices.Compact(merged)
	b.block, b.allow = parseRules(rules)
}

func parseRules(rules string) (block, allow map[string]struct{}) {
	block, allow = map[string]struct{}{}, map[string]struct{}{}
	for _, line := range strings.Split(rules, "\n") {
		line = strings.TrimSpace(line)
		if strings.HasPrefix(line, "@@") {
			if d := cleanEntry(strings.TrimPrefix(line, "@@")); d != "" {
				allow[d] = struct{}{}
			}
		} else if d := cleanEntry(line); d != "" {
			block[d] = struct{}{}
		}
	}
	return
}

// check says whether a name is blocked and by what: "rules", "list" or "".
func (b *blocklists) check(name string) string {
	b.mu.RLock()
	defer b.mu.RUnlock()
	if len(b.merged) == 0 && len(b.block) == 0 {
		return ""
	}
	for n := name; ; {
		if _, ok := b.allow[n]; ok {
			return ""
		}
		i := strings.IndexByte(n, '.')
		if i < 0 {
			break
		}
		n = n[i+1:]
	}
	for n := name; ; {
		if _, ok := b.block[n]; ok {
			return "rules"
		}
		if _, ok := slices.BinarySearch(b.merged, hashName(n)); ok {
			return "list"
		}
		i := strings.IndexByte(n, '.')
		if i < 0 {
			return ""
		}
		n = n[i+1:]
	}
}

type listInfo struct {
	Count    int    `json:"count"`
	Updated  int64  `json:"updated"`
	Updating bool   `json:"updating"`
	Error    string `json:"error"`
}

func (b *blocklists) info(id string) listInfo {
	b.mu.RLock()
	defer b.mu.RUnlock()
	li := listInfo{Updating: b.updating[id]}
	if ld := b.lists[id]; ld != nil {
		li.Count = len(ld.hashes)
		li.Error = ld.err
		if !ld.updated.IsZero() {
			li.Updated = ld.updated.UnixMilli()
		}
	}
	return li
}

func (b *blocklists) total() (domains int, rules int) {
	b.mu.RLock()
	defer b.mu.RUnlock()
	return len(b.merged), len(b.block) + len(b.allow)
}

func (b *blocklists) anyUpdating() bool {
	b.mu.RLock()
	defer b.mu.RUnlock()
	for _, v := range b.updating {
		if v {
			return true
		}
	}
	return false
}

// download fetches one list and keeps a copy on disk.
func (b *blocklists) download(client *http.Client, id, url string) error {
	if !listIDRe.MatchString(id) {
		return errors.New("bad id")
	}
	b.mu.Lock()
	if b.updating[id] {
		b.mu.Unlock()
		return errors.New("busy")
	}
	b.updating[id] = true
	b.mu.Unlock()

	hs, err := b.fetch(client, id, url)

	b.mu.Lock()
	delete(b.updating, id)
	ld := b.lists[id]
	if ld == nil {
		ld = &loaded{}
		b.lists[id] = ld
	}
	if err != nil {
		ld.err = err.Error()
	} else {
		ld.hashes, ld.updated, ld.err = hs, time.Now(), ""
	}
	b.mu.Unlock()
	return err
}

func (b *blocklists) fetch(client *http.Client, id, url string) ([]uint64, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", appName+"/"+appVersion+" ("+osTag()+")")
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	tmp := b.file(id) + ".tmp"
	f, err := os.Create(tmp)
	if err != nil {
		return nil, err
	}
	hs, perr := parseList(io.TeeReader(io.LimitReader(resp.Body, 128<<20), f))
	f.Close()
	if perr != nil {
		os.Remove(tmp)
		return nil, perr
	}
	if len(hs) == 0 {
		os.Remove(tmp)
		return nil, errors.New("empty list")
	}
	return hs, os.Rename(tmp, b.file(id))
}

func (b *blocklists) remove(id string) {
	b.mu.Lock()
	delete(b.lists, id)
	b.mu.Unlock()
	if listIDRe.MatchString(id) {
		os.Remove(b.file(id))
	}
}
