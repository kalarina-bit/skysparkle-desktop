package main

import (
	"errors"
	"net/url"
	"strings"
)

// provider is a DNS-over-HTTPS server. Only independent services: non-profits,
// communities and small operators, no ad or cloud companies (same policy as SparkleDNS).
type provider struct {
	ID        string   `json:"id"`
	Name      string   `json:"name"`
	URL       string   `json:"url"`
	Country   string   `json:"country"` // ISO code, the UI shows the name
	Kind      string   `json:"kind"`    // nonprofit, community, independent
	Filter    string   `json:"filter"`  // none, malware
	HTTP3     bool     `json:"http3"`
	Bootstrap []string `json:"-"`
	Policy    string   `json:"policy"`
	NeedsKey  bool     `json:"needsKey"`
}

const customID = "custom"

var providers = []provider{
	{ID: "skysparkle", Name: "Skysparkle", Country: "LT", Kind: "independent", Filter: "none", HTTP3: true,
		Policy: "https://skysparkle.cc/privacy?lang=en", NeedsKey: true},
	{ID: "quad9", Name: "Quad9", URL: "https://dns.quad9.net/dns-query", Country: "CH", Kind: "nonprofit", Filter: "malware", HTTP3: true,
		Bootstrap: []string{"9.9.9.9", "149.112.112.112"}, Policy: "https://quad9.net/service/privacy/"},
	{ID: "digitale-gesellschaft", Name: "Digitale Gesellschaft", URL: "https://dns.digitale-gesellschaft.ch/dns-query", Country: "CH", Kind: "nonprofit", Filter: "none", HTTP3: true,
		Bootstrap: []string{"185.95.218.42", "185.95.218.43"}, Policy: "https://www.digitale-gesellschaft.ch/dns/"},
	{ID: "applied-privacy", Name: "Applied Privacy", URL: "https://doh.applied-privacy.net/query", Country: "AT", Kind: "nonprofit", Filter: "none",
		Policy: "https://applied-privacy.net/privacy-policy/"},
	{ID: "restena", Name: "Restena", URL: "https://dnspub.restena.lu/dns-query", Country: "LU", Kind: "nonprofit", Filter: "none",
		Policy: "https://www.restena.lu/en/service/public-dns-resolver"},
	{ID: "ffmuc", Name: "Freifunk München", URL: "https://doh.ffmuc.net/dns-query", Country: "DE", Kind: "community", Filter: "none", HTTP3: true,
		Bootstrap: []string{"5.1.66.255", "185.150.99.255"}, Policy: "https://ffmuc.net/dns-privacy/"},
	{ID: "dnsforge", Name: "dnsforge.de", URL: "https://blank.dnsforge.de/dns-query", Country: "DE", Kind: "community", Filter: "none",
		Bootstrap: []string{"78.47.71.194", "138.199.149.249"}, Policy: "https://adminforge.de/datenschutz/"},
	{ID: "uncensoreddns", Name: "UncensoredDNS", URL: "https://anycast.uncensoreddns.org/dns-query", Country: "DK", Kind: "independent", Filter: "none",
		Bootstrap: []string{"91.239.100.100"}, Policy: "https://blog.uncensoreddns.org/faq/"},
	{ID: "libredns", Name: "LibreDNS", URL: "https://doh.libredns.gr/dns-query", Country: "GR", Kind: "community", Filter: "none",
		Bootstrap: []string{"116.202.176.26"}, Policy: "https://libredns.gr/"},
	{ID: "cira", Name: "CIRA Canadian Shield", URL: "https://private.canadianshield.cira.ca/dns-query", Country: "CA", Kind: "nonprofit", Filter: "none",
		Bootstrap: []string{"149.112.121.10", "149.112.122.10"}, Policy: "https://www.cira.ca/en/canadian-shield/"},
}

func providerByID(id string) (provider, bool) {
	for _, p := range providers {
		if p.ID == id {
			return p, true
		}
	}
	return provider{}, false
}

// validCustomURL accepts only https:// addresses with a host.
func validCustomURL(s string) bool {
	u, err := url.Parse(strings.TrimSpace(s))
	return err == nil && u.Scheme == "https" && u.Host != "" && !strings.ContainsAny(u.Host, " /")
}

// active is the server currently chosen in the settings, with the address ready to use.
type activeServer struct {
	ID        string
	Name      string
	URL       string
	Host      string
	HTTP3     bool
	Bootstrap []string
}

func currentServer(c Config) (activeServer, error) {
	if c.Provider == customID {
		if !validCustomURL(c.CustomURL) {
			return activeServer{}, errors.New("bad_url")
		}
		u, _ := url.Parse(strings.TrimSpace(c.CustomURL))
		return activeServer{ID: customID, Name: u.Host, URL: u.String(), Host: u.Hostname(), HTTP3: c.CustomHTTP3}, nil
	}
	p, ok := providerByID(c.Provider)
	if !ok {
		p, _ = providerByID("skysparkle")
	}
	a := activeServer{ID: p.ID, Name: p.Name, URL: p.URL, HTTP3: p.HTTP3, Bootstrap: p.Bootstrap}
	if p.NeedsKey {
		k := parseKey(c.Key)
		if k == "" {
			return activeServer{}, errors.New("no_key")
		}
		a.URL = dohBase + k
	}
	if u, err := url.Parse(a.URL); err == nil {
		a.Host = u.Hostname()
	}
	return a, nil
}
