package main

import (
	"crypto/tls"
	"encoding/binary"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/quic-go/quic-go/http3"
)

// HTTP/3 to a custom server, then the fallback to HTTP/2 when HTTP/3 is switched off.
func TestHTTP3AndCustom(t *testing.T) {
	d := t.TempDir()
	os.Setenv("XDG_CACHE_HOME", d)
	os.Setenv("XDG_CONFIG_HOME", d)
	h := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		q, err := parseQuestion(body)
		if err != nil {
			w.WriteHeader(400)
			return
		}
		resp := replyHeader(body, q, rcodeNoError)
		binary.BigEndian.PutUint16(resp[6:], 1)
		resp = append(resp, 0xC0, 0x0C, 0, 1, 0, 1, 0, 0, 0, 60, 0, 4, 10, 0, 0, 1)
		w.Header().Set("Content-Type", "application/dns-message")
		w.Write(resp)
	})
	// HTTP/2 server on TCP and HTTP/3 on the same port number over UDP
	ts := httptest.NewUnstartedServer(h)
	ts.EnableHTTP2 = true
	ts.StartTLS()
	defer ts.Close()
	port := ts.Listener.Addr().(*net.TCPAddr).Port
	udp, err := net.ListenUDP("udp", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: port})
	if err != nil {
		t.Skip("udp port busy")
	}
	h3s := &http3.Server{Handler: h, TLSConfig: http3.ConfigureTLSConfig(ts.TLS.Clone())}
	go h3s.Serve(udp)
	defer h3s.Close()

	h3Debug = func(err error) { t.Log("h3:", err) }
	h3TLS = func() *tls.Config { return &tls.Config{InsecureSkipVerify: true, MinVersion: tls.VersionTLS13} }
	a := newApp([]string{"127.0.0.1:15354"})
	a.eng.client.Transport.(*http.Transport).TLSClientConfig = &tls.Config{InsecureSkipVerify: true}
	url := strings.Replace(ts.URL, "127.0.0.1", "127.0.0.1", 1) + "/dns-query"
	if r := a.setCustom(url, true); r != "" {
		t.Fatal(r)
	}
	a.cfg.update(func(c *Config) { c.HTTP3 = true })
	for i := 0; i < 200; i++ { // wait for the background check started by setCustom
		a.mu.Lock()
		b := a.busy
		a.mu.Unlock()
		if !b {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if _, err := a.eng.test(); err != nil {
		t.Fatal(err)
	}
	if p := a.eng.status().Proto; p != "HTTP/3.0" {
		t.Fatalf("expected HTTP/3.0, got %s", p)
	}
	a.setHTTP3(false)
	if _, err := a.eng.test(); err != nil {
		t.Fatal(err)
	}
	if p := a.eng.status().Proto; p != "HTTP/2.0" {
		t.Fatalf("expected HTTP/2.0, got %s", p)
	}
	t.Log("HTTP/3 and HTTP/2 both answered")
}

func TestRules(t *testing.T) {
	d := t.TempDir()
	os.Setenv("XDG_CACHE_HOME", d)
	os.Setenv("XDG_CONFIG_HOME", d)
	b := newBlocklists()
	b.lists["x"] = &loaded{hashes: []uint64{hashName("ads.example"), hashName("tracker.net")}}
	b.rebuild([]listCfg{{ID: "x", On: true}}, "evil.org\n@@good.tracker.net\n# comment\n||spam.io^")
	cases := map[string]string{
		"ads.example": "list", "a.b.ads.example": "list", "tracker.net": "list",
		"good.tracker.net": "", "x.good.tracker.net": "", "evil.org": "rules", "www.evil.org": "rules",
		"spam.io": "rules", "example.com": "",
	}
	for n, want := range cases {
		if got := b.check(n); got != want {
			t.Errorf("%s: got %q want %q", n, got, want)
		}
	}
	b.rebuild([]listCfg{{ID: "x", On: false}}, "")
	if b.check("ads.example") != "" {
		t.Error("disabled list still blocks")
	}
}
