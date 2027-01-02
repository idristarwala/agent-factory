package secrets

import (
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"

	"github.com/idristarwala/agent-factory/internal/redact"
)

const (
	leaseBytes       = 32
	maxBrokerBody    = 8 << 10
	defaultLeaseTTL  = 15 * time.Minute
	defaultRateLimit = 30
	rateWindow       = time.Minute
)

// Credential is a short-lived access token returned to a lease holder.
// Refresh tokens and vault keys never leave the broker.
type Credential struct {
	AccessToken string
	TokenType   string
	ExpiresIn   int
}

// Resolver looks up a live access token for a declared connector.
// tenant and domain are the lease's bound identity; empty means the default tenant.
type Resolver func(provider, tenant, domain string, scopes []string) (Credential, error)

type lease struct {
	id        string
	token     string
	provider  string
	tenant    string
	domain    string
	scopes    []string
	expires   time.Time
	hits      []time.Time
	rateLimit int
}

// TokenBroker mints short-lived loopback bearer leases for MCP servers and add-ons.
type TokenBroker struct {
	mu       sync.Mutex
	leases   map[string]*lease
	resolver Resolver
	httpLn   net.Listener
	unixLn   net.Listener
	server   *http.Server
	unixPath string
	baseURL  string
	closed   bool
}

// StartBroker listens on 127.0.0.1:0 and, on POSIX, an optional private Unix socket.
func StartBroker(resolver Resolver) (*TokenBroker, error) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return nil, err
	}
	b := &TokenBroker{
		leases:   map[string]*lease{},
		resolver: resolver,
		httpLn:   ln,
		baseURL:  "http://" + ln.Addr().String(),
	}
	mux := http.NewServeMux()
	mux.HandleFunc("/v1/token", b.handleToken)
	mux.HandleFunc("/healthz", func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"ok":true}`))
	})
	b.server = &http.Server{Handler: mux, ReadHeaderTimeout: 5 * time.Second}
	go func() { _ = b.server.Serve(ln) }()
	if runtime.GOOS != "windows" {
		dir, err := os.MkdirTemp("", "af-lease-")
		if err == nil {
			path := filepath.Join(dir, "broker.sock")
			uln, listenErr := net.Listen("unix", path)
			if listenErr == nil {
				b.unixLn = uln
				b.unixPath = path
				go func() { _ = b.server.Serve(uln) }()
			}
		}
	}
	return b, nil
}

// URL is the loopback lease endpoint base.
func (b *TokenBroker) URL() string {
	if b == nil {
		return ""
	}
	return b.baseURL
}

// UnixPath is the optional POSIX socket path.
func (b *TokenBroker) UnixPath() string {
	if b == nil {
		return ""
	}
	return b.unixPath
}

// Mint creates a 32-byte lease bound to one provider and scope set.
func (b *TokenBroker) Mint(provider string, scopes []string, ttl time.Duration) (id, token string, err error) {
	return b.MintFor(provider, "", "", scopes, ttl)
}

// MintFor creates a lease bound to one provider, tenant, domain, and scope set.
func (b *TokenBroker) MintFor(provider, tenant, domain string, scopes []string, ttl time.Duration) (id, token string, err error) {
	if b == nil {
		return "", "", fmt.Errorf("token broker is not running")
	}
	provider = strings.TrimSpace(provider)
	if provider == "" {
		return "", "", fmt.Errorf("lease provider is required")
	}
	if ttl <= 0 {
		ttl = defaultLeaseTTL
	}
	raw := make([]byte, leaseBytes)
	if _, err := rand.Read(raw); err != nil {
		return "", "", err
	}
	token = hex.EncodeToString(raw)
	idRaw := make([]byte, 8)
	if _, err := rand.Read(idRaw); err != nil {
		return "", "", err
	}
	id = "lease_" + hex.EncodeToString(idRaw)
	item := &lease{
		id: id, token: token, provider: provider,
		tenant: strings.TrimSpace(tenant), domain: strings.TrimSpace(domain),
		scopes: append([]string{}, scopes...), expires: time.Now().Add(ttl),
		rateLimit: defaultRateLimit,
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.closed {
		return "", "", fmt.Errorf("token broker is closed")
	}
	b.sweepLocked(time.Now())
	b.leases[id] = item
	redact.Register(token)
	return id, token, nil
}

// Revoke invalidates and forgets a lease immediately.
func (b *TokenBroker) Revoke(id string) {
	if b == nil {
		return
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if item := b.leases[id]; item != nil {
		b.dropLocked(item)
	}
}

func (b *TokenBroker) dropLocked(item *lease) {
	delete(b.leases, item.id)
	redact.Unregister(item.token)
}

// sweepLocked forgets expired leases so a long-running broker stays small.
func (b *TokenBroker) sweepLocked(now time.Time) {
	for _, item := range b.leases {
		if now.After(item.expires) {
			b.dropLocked(item)
		}
	}
}

// Close shuts down listeners and revokes every lease.
func (b *TokenBroker) Close() error {
	if b == nil {
		return nil
	}
	b.mu.Lock()
	b.closed = true
	for _, item := range b.leases {
		b.dropLocked(item)
	}
	b.mu.Unlock()
	var err error
	if b.server != nil {
		err = b.server.Close()
	}
	if b.httpLn != nil {
		_ = b.httpLn.Close()
	}
	if b.unixLn != nil {
		_ = b.unixLn.Close()
	}
	if b.unixPath != "" {
		_ = os.Remove(b.unixPath)
		_ = os.Remove(filepath.Dir(b.unixPath))
	}
	return err
}

func (b *TokenBroker) handleToken(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, maxBrokerBody)
	raw, err := io.ReadAll(r.Body)
	if err != nil {
		http.Error(w, "request body too large", http.StatusRequestEntityTooLarge)
		return
	}
	var req struct {
		Provider string   `json:"provider"`
		Scopes   []string `json:"scopes"`
	}
	if len(raw) > 0 {
		if err := json.Unmarshal(raw, &req); err != nil {
			http.Error(w, "invalid json", http.StatusBadRequest)
			return
		}
	}
	auth := strings.TrimSpace(strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer "))
	item, status, msg := b.authorize(auth, req.Provider, req.Scopes)
	if item == nil {
		http.Error(w, msg, status)
		return
	}
	if b.resolver == nil {
		http.Error(w, "credential resolver is not configured", http.StatusServiceUnavailable)
		return
	}
	cred, err := b.resolver(item.provider, item.tenant, item.domain, item.scopes)
	if err != nil {
		http.Error(w, "credential unavailable", http.StatusBadGateway)
		return
	}
	if cred.TokenType == "" {
		cred.TokenType = "Bearer"
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{
		"access_token": cred.AccessToken,
		"token_type":   cred.TokenType,
		"expires_in":   cred.ExpiresIn,
		"provider":     item.provider,
	})
}

func (b *TokenBroker) authorize(token, provider string, scopes []string) (*lease, int, string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.sweepLocked(time.Now())
	var matched *lease
	for _, item := range b.leases {
		if constantTimeEqual(item.token, token) {
			matched = item
			break
		}
	}
	if matched == nil {
		return nil, http.StatusUnauthorized, "lease is missing, expired, or revoked"
	}
	if !b.allowRate(matched) {
		return nil, http.StatusTooManyRequests, "lease rate limit exceeded"
	}
	if provider != "" && provider != matched.provider {
		return nil, http.StatusForbidden, "lease is not valid for that provider"
	}
	if !scopesAllowed(matched.scopes, scopes) {
		return nil, http.StatusForbidden, "lease is not valid for those scopes"
	}
	return matched, 0, ""
}

func (b *TokenBroker) allowRate(item *lease) bool {
	now := time.Now()
	kept := item.hits[:0]
	for _, hit := range item.hits {
		if now.Sub(hit) <= rateWindow {
			kept = append(kept, hit)
		}
	}
	item.hits = kept
	if len(item.hits) >= item.rateLimit {
		return false
	}
	item.hits = append(item.hits, now)
	return true
}

func constantTimeEqual(a, b string) bool {
	if len(a) != len(b) {
		// Compare against a dummy of equal length so missing tokens still take similar time.
		dummy := make([]byte, len(a))
		subtle.ConstantTimeCompare([]byte(a), dummy)
		return false
	}
	return subtle.ConstantTimeCompare([]byte(a), []byte(b)) == 1
}

func scopesAllowed(granted, requested []string) bool {
	if len(requested) == 0 {
		return true
	}
	have := map[string]bool{}
	for _, scope := range granted {
		have[scope] = true
	}
	for _, scope := range requested {
		if !have[scope] {
			return false
		}
	}
	return true
}

// SanitizeEnv copies env, dropping raw connector secrets, and injects lease coordinates.
func SanitizeEnv(env []string, brokerURL, leaseToken, provider string, drop []string) []string {
	dropSet := map[string]bool{}
	for _, name := range drop {
		dropSet[name] = true
	}
	out := make([]string, 0, len(env)+3)
	for _, pair := range env {
		name, _, _ := strings.Cut(pair, "=")
		if dropSet[name] {
			continue
		}
		upper := strings.ToUpper(name)
		if strings.Contains(upper, "REFRESH_TOKEN") || strings.Contains(upper, "CLIENT_SECRET") || strings.HasSuffix(upper, "_API_KEY") {
			continue
		}
		out = append(out, pair)
	}
	if brokerURL != "" {
		out = append(out, "AGENT_FACTORY_LEASE_URL="+brokerURL)
	}
	if leaseToken != "" {
		out = append(out, "AGENT_FACTORY_LEASE_TOKEN="+leaseToken)
	}
	if provider != "" {
		out = append(out, "AGENT_FACTORY_LEASE_PROVIDER="+provider)
	}
	return out
}
