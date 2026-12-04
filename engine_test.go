package main

import (
	"crypto/tls"
	"encoding/binary"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// fake upstream: answers every A question with 1.2.3.4 (TTL 120), "ads.server.test" with 0.0.0.0
func fakeDoH(t *testing.T, hits *atomic.Int64) *httptest.Server {
	return httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasPrefix(r.URL.Path, "/dns/AAAAAAAAAAAAAAAAAAAAAAAA") {
			w.WriteHeader(403)
			return
		}
		hits.Add(1)
		body, _ := io.ReadAll(r.Body)
		q, err := parseQuestion(body)
		if err != nil {
			w.WriteHeader(400)
			return
		}
		if binary.BigEndian.Uint16(body) != 0 {
			t.Errorf("upstream ID should be 0")
		}
		resp := replyHeader(body, q, rcodeNoError)
		if q.Type == typeA {
			ip := []byte{1, 2, 3, 4}
			if q.Name == "ads.server.test" {
				ip = []byte{0, 0, 0, 0}
			}
			binary.BigEndian.PutUint16(resp[6:], 1)
			rr := []byte{0xC0, 0x0C, 0, 1, 0, 1, 0, 0, 0, 120, 0, 4}
			resp = append(resp, append(rr, ip...)...)
		}
		w.Header().Set("Content-Type", "application/dns-message")
		w.Write(resp)
	}))
}

func ask(t *testing.T, addr, name string, qtype uint16) []byte {
	c, err := net.Dial("udp", addr)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	c.SetDeadline(time.Now().Add(5 * time.Second))
	q := buildQuery(0xBEEF, name, qtype)
	c.Write(q)
	buf := make([]byte, 2048)
	n, err := c.Read(buf)
	if err != nil {
		t.Fatalf("%s: %v", name, err)
	}
	if binary.BigEndian.Uint16(buf) != 0xBEEF {
		t.Fatalf("wrong id")
	}
	return buf[:n]
}

func TestEngine(t *testing.T) {
	tmp := t.TempDir()
	os.Setenv("XDG_CACHE_HOME", tmp)
	os.Setenv("XDG_CONFIG_HOME", tmp)
	var hits atomic.Int64
	srv := fakeDoH(t, &hits)
	srv.EnableHTTP2 = true
	srv.StartTLS()
	defer srv.Close()
	dohBase = srv.URL + "/dns/"

	a := newApp([]string{"127.0.0.1:15353", "[::1]:15353"})
	a.eng.client.Transport.(*http.Transport).TLSClientConfig = &tls.Config{InsecureSkipVerify: true}
	a.cfg.update(func(c *Config) {
		c.Key = parseKey("https://x/dns/AAAAAAAAAAAAAAAAAAAAAAAA")
		c.Provider = "skysparkle"
		c.HTTP3 = false
	})
	a.bl.merged = []uint64{hashName("doubleclick.net")}
	if err := a.eng.start(); err != nil {
		t.Fatal(err)
	}
	defer a.eng.stop()

	r := ask(t, "127.0.0.1:15353", "Example.com", typeA)
	addrs, _ := addresses(r)
	if len(addrs) != 1 || net.IP(addrs[0]).String() != "1.2.3.4" {
		t.Fatalf("bad answer %v", addrs)
	}
	before := hits.Load()
	ask(t, "127.0.0.1:15353", "example.com", typeA) // from cache
	if hits.Load() != before {
		t.Fatalf("cache miss")
	}
	r = ask(t, "127.0.0.1:15353", "ad.g.doubleclick.net", typeA)
	addrs, _ = addresses(r)
	if len(addrs) != 1 || !net.IP(addrs[0]).Equal(net.IPv4zero) {
		t.Fatalf("not blocked: %v", addrs)
	}
	ask(t, "127.0.0.1:15353", "ads.server.test", typeA)
	r = ask(t, "127.0.0.1:15353", "example.org", typeAAAA)
	if info, _ := inspect(r); info.RCode != 0 {
		t.Fatalf("aaaa rcode %d", info.RCode)
	}

	// TCP
	c, err := net.Dial("tcp", "127.0.0.1:15353")
	if err != nil {
		t.Fatal(err)
	}
	q := buildQuery(7, "tcp.example", typeA)
	c.Write(append([]byte{0, byte(len(q))}, q...))
	var lb [2]byte
	io.ReadFull(c, lb[:])
	resp := make([]byte, binary.BigEndian.Uint16(lb[:]))
	io.ReadFull(c, resp)
	c.Close()
	if a2, _ := addresses(resp); len(a2) != 1 {
		t.Fatalf("tcp answer %v", a2)
	}

	s := a.st.summary(24)
	t.Logf("requests=%d encrypted=%d blocked=%d avg=%dms proto=%s blocks=%v", s.Requests, s.Encrypted, s.Blocked, s.AvgMs, a.eng.status().Proto, s.Blocks)
	if s.Requests != 6 || s.Blocked != 2 {
		t.Fatalf("stats %+v", s)
	}
	if a.eng.status().Proto != "HTTP/2.0" {
		t.Fatalf("proto %s", a.eng.status().Proto)
	}

	// wrong key
	a.cfg.update(func(c *Config) { c.Key = "BBBBBBBBBBBBBBBBBBBBBBBB" })
	if _, err := a.eng.test(); err == nil || errCode(err) != "bad_key" {
		t.Fatalf("expected bad_key, got %v", err)
	}
	a.st.save()
	if _, err := os.Stat(a.st.path); err != nil {
		t.Fatal(err)
	}
}

func TestParseList(t *testing.T) {
	in := "# c\n0.0.0.0 a.com\n||b.com^\nc.com # x\n*.d.com\nlocalhost\n@@||ok.com^\n||b.com^\n"
	hs, _ := parseList(strings.NewReader(in))
	for _, d := range []string{"a.com", "b.com", "c.com", "d.com"} {
		if _, ok := slices.BinarySearch(hs, hashName(d)); !ok {
			t.Errorf("missing %s", d)
		}
	}
	if len(hs) != 4 {
		t.Errorf("got %d entries", len(hs))
	}
}
