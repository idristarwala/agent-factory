// Package egress provides one SSRF-safe HTTP client for outbound fetches.
package egress

import (
	"context"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"os"
	"strings"
	"sync"
	"time"
)

const (
	AllowlistEnv = "AGENT_FACTORY_EGRESS_ALLOWLIST"
	maxRedirects = 5
)

// Policy decides which hosts and IPs an outbound request may reach.
type Policy struct {
	AllowHosts   []string
	AllowPrivate bool
}

// FromEnv loads the operator private-host allowlist.
func FromEnv() Policy {
	return Policy{AllowHosts: splitList(os.Getenv(AllowlistEnv))}
}

// LoopbackForTest is the explicit test allowlist for httptest servers.
func LoopbackForTest() Policy {
	return Policy{AllowHosts: []string{"127.0.0.1", "::1", "localhost"}, AllowPrivate: false}
}

func splitList(raw string) []string {
	var out []string
	for _, part := range strings.Split(raw, ",") {
		part = strings.ToLower(strings.TrimSpace(part))
		if part != "" {
			out = append(out, part)
		}
	}
	return out
}

// AllowedHost reports whether host is on this policy's allowlist.
func (p Policy) AllowedHost(host string) bool {
	return p.allowedHost(host)
}

func (p Policy) allowedHost(host string) bool {
	host = strings.ToLower(strings.TrimSpace(host))
	if host == "" {
		return false
	}
	for _, allowed := range p.AllowHosts {
		if host == allowed {
			return true
		}
		if ip := net.ParseIP(host); ip != nil {
			if allowedIP := net.ParseIP(allowed); allowedIP != nil && allowedIP.Equal(ip) {
				return true
			}
		}
	}
	return false
}

// BlockedIP reports whether an address is loopback, private, link-local, CGNAT, or otherwise unsafe.
func BlockedIP(ip net.IP) bool {
	if ip == nil {
		return true
	}
	if mapped := ip.To4(); mapped != nil {
		ip = mapped
	}
	if ip.IsLoopback() || ip.IsPrivate() || ip.IsLinkLocalUnicast() || ip.IsLinkLocalMulticast() || ip.IsUnspecified() || ip.IsMulticast() {
		return true
	}
	if ip4 := ip.To4(); ip4 != nil {
		if ip4[0] == 0 {
			return true
		}
		if ip4[0] == 169 && ip4[1] == 254 {
			return true
		}
		if ip4[0] == 100 && ip4[1] >= 64 && ip4[1] <= 127 {
			return true
		}
		return false
	}
	if v6 := ip.To16(); v6 != nil {
		if v6[0] == 0xfc || v6[0] == 0xfd {
			return true
		}
		if v6[0] == 0xfe && v6[1]&0xc0 == 0x80 {
			return true
		}
		// NAT64 well-known prefix 64:ff9b::/96
		if v6[0] == 0x00 && v6[1] == 0x64 && v6[2] == 0xff && v6[3] == 0x9b {
			zero := true
			for i := 4; i < 12; i++ {
				if v6[i] != 0 {
					zero = false
					break
				}
			}
			if zero {
				return true
			}
		}
		// 6to4 2002::/16
		if v6[0] == 0x20 && v6[1] == 0x02 {
			return true
		}
	}
	return false
}

func blockedHost(host string) bool {
	switch host {
	case "localhost", "localhost.localdomain", "metadata.google.internal", "metadata", "0.0.0.0":
		return true
	}
	return strings.HasSuffix(host, ".localhost") || strings.HasSuffix(host, ".local") || strings.HasSuffix(host, ".internal")
}

// ValidateURL checks scheme, credentials, and host/IP policy before a request is sent.
func (p Policy) ValidateURL(raw *url.URL) error {
	if raw == nil {
		return fmt.Errorf("url is required")
	}
	scheme := strings.ToLower(raw.Scheme)
	host := strings.ToLower(raw.Hostname())
	if host == "" {
		return fmt.Errorf("url host is required")
	}
	if raw.User != nil {
		return fmt.Errorf("url must not include credentials")
	}
	allowed := p.allowedHost(host) || p.AllowPrivate
	if scheme != "https" && !(allowed && scheme == "http") {
		return fmt.Errorf("url must use https")
	}
	if !allowed && blockedHost(host) {
		return fmt.Errorf("url host is not allowed")
	}
	if ip := net.ParseIP(host); ip != nil && BlockedIP(ip) && !allowed {
		return fmt.Errorf("url must not target a private or local address")
	}
	return nil
}

func (p Policy) allowIP(host string, ip net.IP) bool {
	if p.AllowPrivate || p.allowedHost(host) {
		return true
	}
	if ip4 := ip.To4(); ip4 != nil && p.allowedHost(ip4.String()) {
		return true
	}
	return !BlockedIP(ip)
}

// DialContext resolves the host and refuses blocked addresses at connect time.
func (p Policy) DialContext(ctx context.Context, network, address string) (net.Conn, error) {
	host, port, err := net.SplitHostPort(address)
	if err != nil {
		return nil, err
	}
	if ip := net.ParseIP(host); ip != nil {
		if !p.allowIP(host, ip) {
			return nil, fmt.Errorf("egress to %s is refused", host)
		}
		dialer := net.Dialer{Timeout: 15 * time.Second}
		return dialer.DialContext(ctx, network, address)
	}
	if blockedHost(strings.ToLower(host)) && !p.allowedHost(host) && !p.AllowPrivate {
		return nil, fmt.Errorf("egress to %s is refused", host)
	}
	ips, err := net.DefaultResolver.LookupIPAddr(ctx, host)
	if err != nil {
		return nil, err
	}
	var allowed []net.IPAddr
	for _, item := range ips {
		if p.allowIP(host, item.IP) {
			allowed = append(allowed, item)
		}
	}
	if len(allowed) == 0 {
		return nil, fmt.Errorf("egress to %s is refused", host)
	}
	dialer := net.Dialer{Timeout: 15 * time.Second}
	var last error
	for _, item := range allowed {
		conn, dialErr := dialer.DialContext(ctx, network, net.JoinHostPort(item.IP.String(), port))
		if dialErr != nil {
			last = dialErr
			continue
		}
		if remote, ok := conn.RemoteAddr().(*net.TCPAddr); ok && !p.allowIP(host, remote.IP) {
			_ = conn.Close()
			return nil, fmt.Errorf("egress to %s is refused", remote.IP)
		}
		return conn, nil
	}
	if last != nil {
		return nil, last
	}
	return nil, fmt.Errorf("egress to %s is refused", host)
}

// CheckRedirect re-validates every hop and strips credentials on cross-origin redirects.
func (p Policy) CheckRedirect(req *http.Request, via []*http.Request) error {
	if len(via) >= maxRedirects {
		return fmt.Errorf("too many redirects")
	}
	if err := p.ValidateURL(req.URL); err != nil {
		return err
	}
	if len(via) > 0 && !sameOrigin(via[0].URL, req.URL) {
		req.Header.Del("Authorization")
		req.Header.Del("Cookie")
	}
	return nil
}

func sameOrigin(a, b *url.URL) bool {
	if a == nil || b == nil {
		return false
	}
	return strings.EqualFold(a.Scheme, b.Scheme) && strings.EqualFold(a.Host, b.Host)
}

// checkedTransport applies the policy to every request, the first one included.
type checkedTransport struct {
	policy Policy
	next   *http.Transport
}

func (t checkedTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	if err := t.policy.ValidateURL(req.URL); err != nil {
		if req.Body != nil {
			_ = req.Body.Close()
		}
		return nil, err
	}
	return t.next.RoundTrip(req)
}

func (t checkedTransport) CloseIdleConnections() { t.next.CloseIdleConnections() }

// Client returns an HTTP client that enforces this policy on every request, dial, and redirect.
func (p Policy) Client(timeout time.Duration) *http.Client {
	if timeout <= 0 {
		timeout = 15 * time.Second
	}
	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.DialContext = p.DialContext
	transport.Proxy = http.ProxyFromEnvironment
	return &http.Client{
		Timeout:       timeout,
		Transport:     checkedTransport{policy: p, next: transport},
		CheckRedirect: p.CheckRedirect,
	}
}

var (
	defaultMu     sync.Mutex
	defaultClient *http.Client
	defaultPolicy Policy
	defaultSet    bool
)

// DefaultClient is the process-wide SSRF-safe client using FromEnv.
func DefaultClient() *http.Client {
	defaultMu.Lock()
	defer defaultMu.Unlock()
	policy := FromEnv()
	if !defaultSet || !samePolicy(defaultPolicy, policy) {
		defaultPolicy = policy
		defaultClient = policy.Client(15 * time.Second)
		defaultSet = true
	}
	return defaultClient
}

func samePolicy(a, b Policy) bool {
	if a.AllowPrivate != b.AllowPrivate || len(a.AllowHosts) != len(b.AllowHosts) {
		return false
	}
	for i := range a.AllowHosts {
		if a.AllowHosts[i] != b.AllowHosts[i] {
			return false
		}
	}
	return true
}

// Do sends req with the default policy client.
func Do(req *http.Request) (*http.Response, error) {
	return DefaultClient().Do(req)
}
