package main

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"strconv"
	"sync"
	"sync/atomic"
	"time"

	"github.com/quic-go/quic-go"
	"github.com/quic-go/quic-go/http3"
)

// engine is the local DNS server: it listens on loopback, answers from cache or blocklist
// and forwards everything else to Skysparkle over DNS-over-HTTPS.
type engine struct {
	cfg *configStore
	st  *stats
	bl  *blocklists

	client *http.Client                // HTTP/2 and HTTP/1.1, also used for list downloads
	h3     atomic.Pointer[http.Client] // HTTP/3 over QUIC; replaced when connections are reset
	h3off  atomic.Int64                // unix time until which HTTP/3 is skipped after a failure

	mu        sync.Mutex
	running   bool
	listeners []io.Closer
	lastErr   string
	proto     string
	lastOK    time.Time
	addrs     []string // listen addresses, e.g. "127.0.0.1:53"

	cacheMu sync.Mutex
	cache   map[string]cacheEntry
	hits    atomic.Int64
	misses  atomic.Int64

	flightMu sync.Mutex
	flight   map[string]*call

	bootMu sync.Mutex
	boot   map[string]bootEntry

	sem chan struct{}

	// sysDNS is true while Windows points at this server; the system resolver
	// must not be used for the bootstrap lookup then (it would ask us back).
	sysDNS atomic.Bool
}

type cacheEntry struct {
	msg []byte
	exp time.Time
}

type call struct {
	done chan struct{}
	resp []byte
	err  error
	ms   int
}

type bootEntry struct {
	ips []net.IP
	exp time.Time
}

func newEngine(cfg *configStore, st *stats, bl *blocklists, addrs []string) *engine {
	e := &engine{
		cfg:    cfg,
		st:     st,
		bl:     bl,
		addrs:  addrs,
		cache:  map[string]cacheEntry{},
		flight: map[string]*call{},
		boot:   map[string]bootEntry{},
		sem:    make(chan struct{}, 512),
	}
	tr := &http.Transport{
		Proxy:                 nil,
		DialContext:           e.dial,
		ForceAttemptHTTP2:     true,
		MaxIdleConns:          16,
		MaxIdleConnsPerHost:   8,
		IdleConnTimeout:       120 * time.Second,
		TLSHandshakeTimeout:   6 * time.Second,
		ResponseHeaderTimeout: 6 * time.Second,
		TLSClientConfig:       &tls.Config{MinVersion: tls.VersionTLS12},
	}
	e.client = &http.Client{Transport: tr, Timeout: 8 * time.Second}
	e.h3.Store(e.newH3())
	return e
}

// h3TLS is replaced by tests (self-signed certificates).
var h3TLS = func() *tls.Config { return &tls.Config{MinVersion: tls.VersionTLS13} }

func (e *engine) newH3() *http.Client {
	return &http.Client{Timeout: 5 * time.Second, Transport: &http3.Transport{
		TLSClientConfig: h3TLS(),
		QUICConfig: &quic.Config{KeepAlivePeriod: 20 * time.Second, MaxIdleTimeout: 90 * time.Second,
			HandshakeIdleTimeout: 1500 * time.Millisecond},
		Dial: e.dialQUIC,
	}}
}

func (e *engine) server() (activeServer, error) { return currentServer(e.cfg.get()) }

// resetConns drops open connections, e.g. after the server was changed.
func (e *engine) resetConns() {
	e.client.CloseIdleConnections()
	if old := e.h3.Swap(e.newH3()); old != nil {
		if t, ok := old.Transport.(*http3.Transport); ok {
			go func() { time.Sleep(10 * time.Second); _ = t.Close() }() // let running requests finish
		}
	}
	e.h3off.Store(0)
	e.bootMu.Lock()
	e.boot = map[string]bootEntry{}
	e.bootMu.Unlock()
}

// ---- listening ----

func (e *engine) start() error {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.running {
		return nil
	}
	if _, err := e.server(); err != nil {
		return err
	}
	var ls []io.Closer
	fail := func(err error) error {
		for _, l := range ls {
			l.Close()
		}
		return err
	}
	for i, a := range e.addrs {
		pc, err := net.ListenPacket("udp", a)
		if err != nil {
			if i == 0 {
				return fail(fmt.Errorf("port_busy: %v", err))
			}
			continue // IPv6 loopback is optional
		}
		ls = append(ls, pc)
		go e.serveUDP(pc)
		tl, err := net.Listen("tcp", a)
		if err == nil {
			ls = append(ls, tl)
			go e.serveTCP(tl)
		}
	}
	e.listeners = ls
	e.running = true
	e.lastErr = ""
	go e.warmup()
	return nil
}

func (e *engine) stop() {
	e.mu.Lock()
	defer e.mu.Unlock()
	for _, l := range e.listeners {
		l.Close()
	}
	e.listeners = nil
	e.running = false
}

func (e *engine) isRunning() bool {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.running
}

// warmup opens the HTTPS connection in advance so the first real query is fast.
func (e *engine) warmup() {
	q := buildQuery(0, "skysparkle.cc", typeA)
	_, _, _ = e.forward(q)
}

func (e *engine) serveUDP(pc net.PacketConn) {
	buf := make([]byte, 4096)
	for {
		n, addr, err := pc.ReadFrom(buf)
		if err != nil {
			if errors.Is(err, net.ErrClosed) {
				return
			}
			continue // Windows reports ICMP "port unreachable" as a read error
		}
		pkt := append([]byte(nil), buf[:n]...)
		e.sem <- struct{}{}
		go func() {
			defer func() { <-e.sem }()
			q, err := parseQuestion(pkt)
			if err != nil {
				return
			}
			resp := e.handle(pkt, q)
			if resp == nil {
				return
			}
			if len(resp) > ednsSize(pkt, q) {
				resp = truncated(resp, q)
			}
			_, _ = pc.WriteTo(resp, addr)
		}()
	}
}

func (e *engine) serveTCP(l net.Listener) {
	for {
		c, err := l.Accept()
		if err != nil {
			if errors.Is(err, net.ErrClosed) {
				return
			}
			time.Sleep(50 * time.Millisecond)
			continue
		}
		go func() {
			defer c.Close()
			for {
				_ = c.SetDeadline(time.Now().Add(15 * time.Second))
				var lb [2]byte
				if _, err := io.ReadFull(c, lb[:]); err != nil {
					return
				}
				n := int(binary.BigEndian.Uint16(lb[:]))
				pkt := make([]byte, n)
				if _, err := io.ReadFull(c, pkt); err != nil {
					return
				}
				q, err := parseQuestion(pkt)
				if err != nil {
					return
				}
				resp := e.handle(pkt, q)
				if resp == nil {
					return
				}
				out := make([]byte, 2+len(resp))
				binary.BigEndian.PutUint16(out, uint16(len(resp)))
				copy(out[2:], resp)
				if _, err := c.Write(out); err != nil {
					return
				}
			}
		}()
	}
}

// ---- answering ----

func (e *engine) handle(pkt []byte, q question) []byte {
	if src := e.bl.check(q.Name); src != "" {
		e.st.record(q.Name, q.Type, "blocked", 0, false, src)
		return blockedReply(pkt, q)
	}
	key := q.Name + "|" + strconv.Itoa(int(q.Type)) + "|" + strconv.Itoa(int(q.Class))

	if m := e.cached(key); m != nil {
		e.hits.Add(1)
		copy(m[0:2], pkt[0:2])
		status := "cache"
		if info, err := inspect(m); err == nil && info.ZeroAddr {
			status = "blocked"
		}
		e.st.record(q.Name, q.Type, status, 0, false, "server")
		return m
	}
	e.misses.Add(1)

	resp, ms, err := e.forwardShared(key, pkt)
	if err != nil {
		e.st.record(q.Name, q.Type, "error", ms, true, "")
		return replyHeader(pkt, q, rcodeServFail)
	}
	resp = append([]byte(nil), resp...)
	copy(resp[0:2], pkt[0:2])
	status := "ok"
	if info, err := inspect(resp); err == nil {
		if info.ZeroAddr {
			status = "blocked"
		}
		if info.RCode != rcodeServFail {
			ttl := 30 * time.Second
			if info.HasTTL {
				ttl = time.Duration(info.MinTTL) * time.Second
			}
			if ttl > time.Hour {
				ttl = time.Hour
			}
			if ttl >= 5*time.Second {
				e.store(key, resp, ttl)
			}
		}
	}
	e.st.record(q.Name, q.Type, status, ms, true, "server")
	return resp
}

func (e *engine) cached(key string) []byte {
	e.cacheMu.Lock()
	defer e.cacheMu.Unlock()
	c, ok := e.cache[key]
	if !ok {
		return nil
	}
	if time.Now().After(c.exp) {
		delete(e.cache, key)
		return nil
	}
	return append([]byte(nil), c.msg...)
}

func (e *engine) store(key string, msg []byte, ttl time.Duration) {
	e.cacheMu.Lock()
	defer e.cacheMu.Unlock()
	if len(e.cache) >= 20000 {
		now := time.Now()
		for k, v := range e.cache {
			if now.After(v.exp) {
				delete(e.cache, k)
			}
		}
		if len(e.cache) >= 20000 {
			n := 0
			for k := range e.cache { // map order is random: drop a random quarter
				delete(e.cache, k)
				if n++; n > 5000 {
					break
				}
			}
		}
	}
	e.cache[key] = cacheEntry{append([]byte(nil), msg...), time.Now().Add(ttl)}
}

func (e *engine) clearCache() {
	e.cacheMu.Lock()
	e.cache = map[string]cacheEntry{}
	e.cacheMu.Unlock()
}

func (e *engine) cacheSize() int {
	e.cacheMu.Lock()
	defer e.cacheMu.Unlock()
	return len(e.cache)
}

// forwardShared sends identical concurrent questions upstream only once.
func (e *engine) forwardShared(key string, pkt []byte) ([]byte, int, error) {
	e.flightMu.Lock()
	if c, ok := e.flight[key]; ok {
		e.flightMu.Unlock()
		<-c.done
		return c.resp, c.ms, c.err
	}
	c := &call{done: make(chan struct{})}
	e.flight[key] = c
	e.flightMu.Unlock()

	c.resp, c.ms, c.err = e.forward(pkt)
	if c.err != nil {
		// one quick retry on a fresh connection
		c.resp, c.ms, c.err = e.forward(pkt)
	}
	close(c.done)

	e.flightMu.Lock()
	delete(e.flight, key)
	e.flightMu.Unlock()
	return c.resp, c.ms, c.err
}

// forward sends one question to the chosen server: over HTTP/3 when the server and the
// settings allow it, otherwise (or after an HTTP/3 failure) over HTTP/2.
func (e *engine) forward(pkt []byte) ([]byte, int, error) {
	srv, err := e.server()
	if err != nil {
		return nil, 0, err
	}
	body := append([]byte(nil), pkt...)
	body[0], body[1] = 0, 0 // RFC 8484: ID 0 is cache friendly
	newReq := func() *http.Request {
		req, _ := http.NewRequest(http.MethodPost, srv.URL, bytes.NewReader(body))
		req.Header.Set("Content-Type", "application/dns-message")
		req.Header.Set("Accept", "application/dns-message")
		req.Header.Set("User-Agent", appName+"/"+appVersion+" ("+osTag()+")")
		return req
	}
	start := time.Now()
	var resp *http.Response
	if srv.HTTP3 && e.cfg.get().HTTP3 && time.Now().Unix() >= e.h3off.Load() {
		resp, err = e.h3.Load().Do(newReq())
		if err != nil {
			h3Debug(err)
			// UDP may be blocked on this network: use HTTP/2 for the next 10 minutes
			e.h3off.Store(time.Now().Add(10 * time.Minute).Unix())
			resp = nil
		}
	}
	if resp == nil {
		resp, err = e.client.Do(newReq())
	}
	if err != nil {
		e.setErr(err.Error())
		return nil, int(time.Since(start).Milliseconds()), err
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, 65535))
	ms := int(time.Since(start).Milliseconds())
	if err != nil {
		e.setErr(err.Error())
		return nil, ms, err
	}
	if resp.StatusCode != http.StatusOK {
		msg := "http_" + strconv.Itoa(resp.StatusCode)
		e.setErr(msg)
		return nil, ms, errors.New(msg)
	}
	if len(data) < 12 {
		e.setErr("bad_answer")
		return nil, ms, errors.New("bad_answer")
	}
	e.mu.Lock()
	e.proto = resp.Proto
	e.lastOK = time.Now()
	e.lastErr = ""
	e.mu.Unlock()
	return data, ms, nil
}

func (e *engine) setErr(s string) {
	e.mu.Lock()
	e.lastErr = s
	e.mu.Unlock()
}

// test checks the key against the server without touching the system.
func (e *engine) test() (int, error) {
	q := buildQuery(0, "skysparkle.cc", typeA)
	_, ms, err := e.forward(q)
	return ms, err
}

// ---- bootstrap: the DoH host itself is resolved through plain DNS ----

func (e *engine) dial(ctx context.Context, network, addr string) (net.Conn, error) {
	host, port, err := net.SplitHostPort(addr)
	if err != nil {
		return nil, err
	}
	d := &net.Dialer{Timeout: 5 * time.Second, KeepAlive: 30 * time.Second}
	if ip := net.ParseIP(host); ip != nil {
		return d.DialContext(ctx, network, addr)
	}
	ips, err := e.addrsFor(ctx, host)
	if err != nil {
		return nil, err
	}
	var last error
	for _, ip := range ips {
		c, err := d.DialContext(ctx, "tcp", net.JoinHostPort(ip.String(), port))
		if err == nil {
			return c, nil
		}
		last = err
	}
	return nil, last
}

// dialQUIC opens an HTTP/3 connection, resolving the server name the same way as dial.
func (e *engine) dialQUIC(ctx context.Context, addr string, tlsCfg *tls.Config, cfg *quic.Config) (*quic.Conn, error) {
	host, port, err := net.SplitHostPort(addr)
	if err != nil {
		return nil, err
	}
	ips := []net.IP{net.ParseIP(host)}
	if ips[0] == nil {
		if ips, err = e.addrsFor(ctx, host); err != nil {
			return nil, err
		}
	}
	var last error
	for _, ip := range ips {
		c, err := quic.DialAddrEarly(ctx, net.JoinHostPort(ip.String(), port), tlsCfg, cfg)
		if err == nil {
			return c, nil
		}
		last = err
	}
	return nil, last
}

// addrsFor uses the server's known addresses when the app has them, otherwise the bootstrap DNS.
func (e *engine) addrsFor(ctx context.Context, host string) ([]net.IP, error) {
	if srv, err := e.server(); err == nil && srv.Host == host && len(srv.Bootstrap) > 0 {
		var ips []net.IP
		for _, s := range srv.Bootstrap {
			if ip := net.ParseIP(s); ip != nil {
				ips = append(ips, ip)
			}
		}
		if len(ips) > 0 {
			return ips, nil
		}
	}
	return e.resolve(ctx, host)
}

func (e *engine) resolve(ctx context.Context, host string) ([]net.IP, error) {
	e.bootMu.Lock()
	be, ok := e.boot[host]
	e.bootMu.Unlock()
	if ok && time.Now().Before(be.exp) {
		return be.ips, nil
	}
	var ips []net.IP
	ttl := uint32(300)
	for _, srv := range e.cfg.get().Bootstrap {
		for _, t := range []uint16{typeA, typeAAAA} {
			got, t2, err := lookup(ctx, srv, host, t)
			if err == nil {
				ips = append(ips, got...)
				if t2 < ttl {
					ttl = t2
				}
			}
		}
		if len(ips) > 0 {
			break
		}
	}
	if len(ips) == 0 && !e.sysDNS.Load() {
		// Windows does not use us yet: the normal system resolver is safe to use
		if addrs, err := net.DefaultResolver.LookupIPAddr(ctx, host); err == nil {
			for _, a := range addrs {
				ips = append(ips, a.IP)
			}
		}
	}
	if len(ips) == 0 {
		if ok {
			return be.ips, nil // stale but better than nothing
		}
		return nil, fmt.Errorf("bootstrap: cannot resolve %s", host)
	}
	if ttl < 60 {
		ttl = 60
	}
	e.bootMu.Lock()
	e.boot[host] = bootEntry{ips, time.Now().Add(time.Duration(ttl) * time.Second)}
	e.bootMu.Unlock()
	return ips, nil
}

func lookup(ctx context.Context, server, host string, qtype uint16) ([]net.IP, uint32, error) {
	d := net.Dialer{Timeout: 2 * time.Second}
	c, err := d.DialContext(ctx, "udp", net.JoinHostPort(server, "53"))
	if err != nil {
		return nil, 0, err
	}
	defer c.Close()
	_ = c.SetDeadline(time.Now().Add(2 * time.Second))
	id := uint16(time.Now().UnixNano())
	if _, err := c.Write(buildQuery(id, host, qtype)); err != nil {
		return nil, 0, err
	}
	buf := make([]byte, 1500)
	n, err := c.Read(buf)
	if err != nil {
		return nil, 0, err
	}
	if n < 12 || binary.BigEndian.Uint16(buf) != id {
		return nil, 0, errors.New("bad bootstrap answer")
	}
	raw, ttl := addresses(buf[:n])
	var ips []net.IP
	for _, r := range raw {
		ips = append(ips, net.IP(r))
	}
	if len(ips) == 0 {
		return nil, 0, errors.New("no address")
	}
	return ips, ttl, nil
}

// ---- status for the UI ----

type engineStatus struct {
	Running  bool   `json:"running"`
	Error    string `json:"error"`
	Proto    string `json:"proto"`
	LastOK   int64  `json:"lastOk"`
	Cache    int    `json:"cache"`
	HitRate  int    `json:"hitRate"`
	Upstream string `json:"upstream"`
	ServerID string `json:"serverId"`
}

func (e *engine) status() engineStatus {
	e.mu.Lock()
	s := engineStatus{Running: e.running, Error: e.lastErr, Proto: e.proto}
	if !e.lastOK.IsZero() {
		s.LastOK = e.lastOK.UnixMilli()
	}
	e.mu.Unlock()
	s.Cache = e.cacheSize()
	h, m := e.hits.Load(), e.misses.Load()
	if h+m > 0 {
		s.HitRate = int(h * 100 / (h + m))
	}
	if srv, err := e.server(); err == nil {
		s.Upstream = srv.Name
		s.ServerID = srv.ID
	}
	return s
}

func ipOK(s string) bool { return net.ParseIP(s) != nil }

var h3Debug = func(error) {}
