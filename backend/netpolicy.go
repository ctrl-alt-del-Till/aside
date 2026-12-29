package main

import (
	"bufio"
	"encoding/hex"
	"fmt"
	"log"
	"net"
	"net/http"
	"net/url"
	"os"
	"sort"
	"strings"
	"sync"
)

// Zugriff auf die App: direkt im Heimnetz (http://<IP>:8092) und über
// Tailscale mit HTTPS (tailscale serve auf dem Host, leitet an
// 127.0.0.1:8092 weiter). Erlaubt sind nur die Adressen aus APP_BASE_URL und
// ALLOWED_ORIGINS sowie localhost. X-Forwarded-Angaben gelten nur, wenn die
// Anfrage von einem vertrauenswürdigen Proxy kommt (TRUSTED_PROXIES).

// netPolicy: erlaubte Herkünfte und Hosts, vertrauenswürdige Proxys.
type netPolicy struct {
	origins map[string]bool // normalisiert: scheme://host[:port]
	hosts   map[string]bool // normalisiert: host[:port]
	proxies []*net.IPNet
}

// normalizeOrigin: scheme://host[:port] in Kleinbuchstaben, ohne Standardport.
func normalizeOrigin(raw string) (string, bool) {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return "", false
	}
	return u.Scheme + "://" + normalizeHost(u.Host, u.Scheme), true
}

// normalizeHost: host[:port] in Kleinbuchstaben. Der Standardport des
// Schemas entfällt; ohne Schema werden 80 und 443 entfernt.
func normalizeHost(host, scheme string) string {
	host = strings.ToLower(strings.TrimSpace(host))
	h, port, err := net.SplitHostPort(host)
	if err != nil {
		return host
	}
	if (port == "80" && scheme != "https") || (port == "443" && scheme != "http") {
		if strings.Contains(h, ":") {
			return "[" + h + "]"
		}
		return h
	}
	return host
}

func hostName(host string) string {
	if h, _, err := net.SplitHostPort(host); err == nil {
		return strings.Trim(h, "[]")
	}
	return strings.Trim(host, "[]")
}

func isLoopbackHost(host string) bool {
	h := hostName(host)
	if h == "localhost" {
		return true
	}
	ip := net.ParseIP(h)
	return ip != nil && ip.IsLoopback()
}

// newNetPolicy baut die Regeln aus APP_BASE_URL, ALLOWED_ORIGINS und
// TRUSTED_PROXIES.
func newNetPolicy(baseURL, allowedOrigins, trustedProxies string) (*netPolicy, error) {
	p := &netPolicy{origins: map[string]bool{}, hosts: map[string]bool{}}
	list := []string{baseURL}
	for _, o := range strings.Split(allowedOrigins, ",") {
		if strings.TrimSpace(o) != "" {
			list = append(list, o)
		}
	}
	for _, raw := range list {
		o, ok := normalizeOrigin(raw)
		if !ok {
			return nil, fmt.Errorf("ungültige Adresse in APP_BASE_URL oder ALLOWED_ORIGINS: %q", raw)
		}
		p.origins[o] = true
		p.hosts[strings.SplitN(o, "://", 2)[1]] = true
	}
	switch tp := strings.TrimSpace(trustedProxies); tp {
	case "":
		p.proxies = defaultTrustedProxies()
	case "none":
	default:
		for _, s := range strings.Split(tp, ",") {
			s = strings.TrimSpace(s)
			if s == "" {
				continue
			}
			if !strings.Contains(s, "/") {
				if ip := net.ParseIP(s); ip != nil && ip.To4() != nil {
					s += "/32"
				} else {
					s += "/128"
				}
			}
			_, n, err := net.ParseCIDR(s)
			if err != nil {
				return nil, fmt.Errorf("ungültiger Eintrag in TRUSTED_PROXIES: %q", s)
			}
			p.proxies = append(p.proxies, n)
		}
	}
	return p, nil
}

// defaultTrustedProxies: Loopback und das Standard-Gateway des Containers.
// Über das Gateway kommen in Docker die Verbindungen an 127.0.0.1:<PORT> auf
// dem Host an, also auch die von tailscale serve. Direkte Verbindungen aus
// dem Heimnetz behalten ihre eigene Absenderadresse.
func defaultTrustedProxies() []*net.IPNet {
	_, v4, _ := net.ParseCIDR("127.0.0.0/8")
	_, v6, _ := net.ParseCIDR("::1/128")
	out := []*net.IPNet{v4, v6}
	if gw := defaultGateway("/proc/net/route"); gw != nil {
		out = append(out, &net.IPNet{IP: gw, Mask: net.CIDRMask(32, 32)})
	}
	return out
}

// defaultGateway liest das IPv4-Standard-Gateway aus /proc/net/route.
func defaultGateway(path string) net.IP {
	f, err := os.Open(path)
	if err != nil {
		return nil
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		fields := strings.Fields(sc.Text())
		if len(fields) < 3 || fields[1] != "00000000" {
			continue
		}
		b, err := hex.DecodeString(fields[2])
		if err != nil || len(b) != 4 {
			continue
		}
		return net.IPv4(b[3], b[2], b[1], b[0])
	}
	return nil
}

func (p *netPolicy) originList() []string {
	out := make([]string, 0, len(p.origins))
	for o := range p.origins {
		out = append(out, o)
	}
	sort.Strings(out)
	return out
}

func (p *netPolicy) describeProxies() string {
	if len(p.proxies) == 0 {
		return "keine"
	}
	s := make([]string, len(p.proxies))
	for i, n := range p.proxies {
		s[i] = n.String()
	}
	return strings.Join(s, ", ")
}

func (p *netPolicy) trusted(ip net.IP) bool {
	for _, n := range p.proxies {
		if n.Contains(ip) {
			return true
		}
	}
	return false
}

func remoteIP(r *http.Request) net.IP {
	host, _, err := net.SplitHostPort(strings.TrimSpace(r.RemoteAddr))
	if err != nil {
		host = strings.TrimSpace(r.RemoteAddr)
	}
	return net.ParseIP(host)
}

// fromProxy: die Anfrage kommt von einem vertrauenswürdigen Proxy.
func (p *netPolicy) fromProxy(r *http.Request) bool {
	ip := remoteIP(r)
	return ip != nil && p.trusted(ip)
}

// isHTTPS: die Anfrage kam über HTTPS (direkt oder über den Proxy).
func (p *netPolicy) isHTTPS(r *http.Request) bool {
	if r.TLS != nil {
		return true
	}
	return p.fromProxy(r) && strings.EqualFold(strings.TrimSpace(r.Header.Get("X-Forwarded-Proto")), "https")
}

// clientIP: Absender der Anfrage. X-Forwarded-For gilt nur vom Proxy, dann
// zählt der letzte Eintrag, der nicht selbst ein vertrauenswürdiger Proxy ist.
func (p *netPolicy) clientIP(r *http.Request) string {
	ip := remoteIP(r)
	if ip == nil {
		return strings.TrimSpace(r.RemoteAddr)
	}
	if !p.trusted(ip) {
		return ip.String()
	}
	parts := strings.Split(r.Header.Get("X-Forwarded-For"), ",")
	for i := len(parts) - 1; i >= 0; i-- {
		cand := net.ParseIP(strings.TrimSpace(parts[i]))
		if cand == nil {
			continue
		}
		if !p.trusted(cand) {
			return cand.String()
		}
	}
	return ip.String()
}

func (p *netPolicy) hostAllowed(host string) bool {
	h := normalizeHost(host, "")
	return p.hosts[h] || isLoopbackHost(h)
}

// originAllowed: Origin steht in der Liste, oder Seite und Server laufen
// beide auf localhost unter derselben Adresse.
func (p *netPolicy) originAllowed(origin, host string) bool {
	o, ok := normalizeOrigin(origin)
	if !ok {
		return false
	}
	if p.origins[o] {
		return true
	}
	oh := strings.SplitN(o, "://", 2)[1]
	return isLoopbackHost(oh) && oh == normalizeHost(host, "")
}

func isUnsafeMethod(m string) bool {
	return m != http.MethodGet && m != http.MethodHead && m != http.MethodOptions
}

var (
	rejectedHostsMu sync.Mutex
	rejectedHosts   = map[string]bool{}
)

// middleware prüft Host bei allen Anfragen (auch gegen DNS-Rebinding) und
// Origin bei allen schreibenden Anfragen.
func (p *netPolicy) middleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !p.hostAllowed(r.Host) {
			rejectedHostsMu.Lock()
			first := !rejectedHosts[r.Host] && len(rejectedHosts) < 100
			rejectedHosts[r.Host] = true
			rejectedHostsMu.Unlock()
			if first {
				log.Printf("Anfrage mit nicht erlaubtem Host %q abgelehnt. Eigene Adresse in APP_BASE_URL oder ALLOWED_ORIGINS eintragen.", r.Host)
			}
			w.Header().Set("Content-Type", "text/plain; charset=utf-8")
			w.WriteHeader(http.StatusMisdirectedRequest)
			_, _ = w.Write([]byte("Diese Adresse ist nicht freigegeben (APP_BASE_URL, ALLOWED_ORIGINS).\nThis address is not allowed (APP_BASE_URL, ALLOWED_ORIGINS).\n"))
			return
		}
		if isUnsafeMethod(r.Method) && !p.originAllowed(r.Header.Get("Origin"), r.Host) {
			writeError(w, http.StatusForbidden, "origin_forbidden", "Request origin not allowed")
			return
		}
		next.ServeHTTP(w, r)
	})
}
