package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
)

const keepHours = 7*24 + 1

type bucket struct {
	Requests  int64 `json:"r"`
	Encrypted int64 `json:"e"`
	Blocked   int64 `json:"b"`
}

type blockedEntry struct {
	Domain string `json:"domain"`
	Type   string `json:"type"`
	Source string `json:"source"` // "list" or "server"
	At     int64  `json:"at"`     // unix ms
}

type logEntry struct {
	At     int64  `json:"at"`
	Domain string `json:"domain"`
	Type   string `json:"type"`
	Status string `json:"status"` // ok, cache, blocked, error
	Ms     int    `json:"ms"`
}

type stats struct {
	mu        sync.Mutex
	path      string
	Hours     map[int64]*bucket `json:"hours"` // unix hour -> counters
	Blocked   []blockedEntry    `json:"blocked"`
	TopBlock  map[string]int64  `json:"topBlocked"`
	latencies []int             // last upstream round trips, ms
	log       []logEntry
	dirty     bool
}

func loadStats() *stats {
	s := &stats{path: filepath.Join(dataDir(), "stats.json")}
	if b, err := os.ReadFile(s.path); err == nil {
		_ = json.Unmarshal(b, s)
	}
	if s.Hours == nil {
		s.Hours = map[int64]*bucket{}
	}
	if s.TopBlock == nil {
		s.TopBlock = map[string]int64{}
	}
	return s
}

func hourOf(t time.Time) int64 { return t.Unix() / 3600 }

func (s *stats) bucket(now time.Time) *bucket {
	h := hourOf(now)
	b := s.Hours[h]
	if b == nil {
		b = &bucket{}
		s.Hours[h] = b
		for k := range s.Hours {
			if k < h-keepHours {
				delete(s.Hours, k)
			}
		}
	}
	return b
}

func (s *stats) record(domain string, qtype uint16, status string, ms int, upstream bool, source string) {
	now := time.Now()
	s.mu.Lock()
	defer s.mu.Unlock()
	b := s.bucket(now)
	b.Requests++
	if status != "blocked" && status != "error" {
		b.Encrypted++
	}
	if upstream && status != "error" {
		s.latencies = append(s.latencies, ms)
		if len(s.latencies) > 300 {
			s.latencies = s.latencies[len(s.latencies)-300:]
		}
	}
	if status == "blocked" {
		b.Blocked++
		s.Blocked = append(s.Blocked, blockedEntry{domain, typeName(qtype), source, now.UnixMilli()})
		if len(s.Blocked) > 200 {
			s.Blocked = s.Blocked[len(s.Blocked)-200:]
		}
		s.TopBlock[domain]++
		if len(s.TopBlock) > 5000 {
			s.trimTop()
		}
	}
	s.log = append(s.log, logEntry{now.UnixMilli(), domain, typeName(qtype), status, ms})
	if len(s.log) > 1000 {
		s.log = s.log[len(s.log)-1000:]
	}
	s.dirty = true
}

func (s *stats) trimTop() {
	type kv struct {
		k string
		v int64
	}
	all := make([]kv, 0, len(s.TopBlock))
	for k, v := range s.TopBlock {
		all = append(all, kv{k, v})
	}
	sort.Slice(all, func(i, j int) bool { return all[i].v > all[j].v })
	s.TopBlock = map[string]int64{}
	for i := 0; i < len(all) && i < 2000; i++ {
		s.TopBlock[all[i].k] = all[i].v
	}
}

func (s *stats) save() {
	s.mu.Lock()
	if !s.dirty {
		s.mu.Unlock()
		return
	}
	b, err := json.Marshal(s)
	s.dirty = false
	s.mu.Unlock()
	if err != nil {
		return
	}
	tmp := s.path + ".tmp"
	if os.WriteFile(tmp, b, 0o600) == nil {
		_ = os.Rename(tmp, s.path)
	}
}

func (s *stats) reset() {
	s.mu.Lock()
	s.Hours = map[int64]*bucket{}
	s.Blocked = nil
	s.TopBlock = map[string]int64{}
	s.latencies = nil
	s.log = nil
	s.dirty = true
	s.mu.Unlock()
	s.save()
}

type point struct {
	T int64 `json:"t"` // unix ms of the start of the slot
	R int64 `json:"r"`
	B int64 `json:"b"`
}

type summary struct {
	Requests  int64          `json:"requests"`
	Encrypted int64          `json:"encrypted"`
	Blocked   int64          `json:"blocked"`
	Series    []point        `json:"series"`
	AvgMs     int            `json:"avgMs"`
	Recent    []int          `json:"recent"` // last round trips for the bar card
	Blocks    []blockedEntry `json:"blockedList"`
	Top       []topEntry     `json:"top"`
}

type topEntry struct {
	Domain string `json:"domain"`
	Count  int64  `json:"count"`
}

// summary for the last `hours` hours; the chart uses `slots` points.
func (s *stats) summary(hours int) summary {
	now := time.Now()
	cur := hourOf(now)
	s.mu.Lock()
	defer s.mu.Unlock()
	var out summary
	slotHours := 1
	if hours > 48 {
		slotHours = 6
	}
	first := cur - int64(hours) + 1
	for h := first; h <= cur; h += int64(slotHours) {
		p := point{T: h * 3600 * 1000}
		for k := h; k < h+int64(slotHours) && k <= cur; k++ {
			if b := s.Hours[k]; b != nil {
				p.R += b.Requests
				p.B += b.Blocked
				out.Requests += b.Requests
				out.Encrypted += b.Encrypted
				out.Blocked += b.Blocked
			}
		}
		out.Series = append(out.Series, p)
	}
	if n := len(s.latencies); n > 0 {
		sum := 0
		for _, v := range s.latencies {
			sum += v
		}
		out.AvgMs = (sum + n/2) / n
		from := n - 14
		if from < 0 {
			from = 0
		}
		out.Recent = append([]int(nil), s.latencies[from:]...)
	}
	for i := len(s.Blocked) - 1; i >= 0 && len(out.Blocks) < 30; i-- {
		out.Blocks = append(out.Blocks, s.Blocked[i])
	}
	top := make([]topEntry, 0, len(s.TopBlock))
	for k, v := range s.TopBlock {
		top = append(top, topEntry{k, v})
	}
	sort.Slice(top, func(i, j int) bool { return top[i].Count > top[j].Count })
	if len(top) > 8 {
		top = top[:8]
	}
	out.Top = top
	return out
}

func (s *stats) recentLog(filter string, limit int) []logEntry {
	f := strings.ToLower(strings.TrimSpace(filter))
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]logEntry, 0, limit)
	for i := len(s.log) - 1; i >= 0 && len(out) < limit; i-- {
		e := s.log[i]
		if f == "" || strings.Contains(e.Domain, f) || strings.EqualFold(e.Status, f) {
			out = append(out, e)
		}
	}
	return out
}
