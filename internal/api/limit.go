package api

import (
	"net"
	"net/http"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"
)

type bucket struct {
	tokens float64
	last   time.Time
}

type limiter struct {
	mu      sync.Mutex
	buckets map[string]*bucket
	rate    float64
	burst   float64
}

func newLimiter(perMinute float64) *limiter {
	if perMinute <= 0 {
		return nil
	}
	return &limiter{buckets: map[string]*bucket{}, rate: perMinute / 60, burst: perMinute}
}

func (l *limiter) allow(key string) bool {
	if l == nil {
		return true
	}
	now := time.Now()
	l.mu.Lock()
	defer l.mu.Unlock()
	b := l.buckets[key]
	if b == nil {
		l.buckets[key] = &bucket{tokens: l.burst - 1, last: now}
		return true
	}
	elapsed := now.Sub(b.last).Seconds()
	b.tokens += elapsed * l.rate
	if b.tokens > l.burst {
		b.tokens = l.burst
	}
	b.last = now
	if b.tokens < 1 {
		return false
	}
	b.tokens--
	return true
}

func envRate(name string, fallback float64) float64 {
	raw := strings.TrimSpace(os.Getenv(name))
	if raw == "" {
		return fallback
	}
	n, err := strconv.ParseFloat(raw, 64)
	if err != nil {
		return fallback
	}
	return n
}

func clientIP(r *http.Request) string {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return r.RemoteAddr
	}
	return host
}

func parseTrustedProxies(raw string) []*net.IPNet {
	var out []*net.IPNet
	for _, part := range strings.Split(raw, ",") {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		if !strings.Contains(part, "/") {
			if ip := net.ParseIP(part); ip != nil {
				bits := 32
				if ip.To4() == nil {
					bits = 128
				}
				part = ip.String() + "/" + strconv.Itoa(bits)
			}
		}
		_, network, err := net.ParseCIDR(part)
		if err == nil {
			out = append(out, network)
		}
	}
	return out
}

func (s *Server) trustedProxy(r *http.Request) bool {
	ip := net.ParseIP(clientIP(r))
	if ip == nil {
		return false
	}
	if ip.IsLoopback() {
		return true
	}
	for _, network := range s.trusted {
		if network.Contains(ip) {
			return true
		}
	}
	return false
}

func (s *Server) requestProto(r *http.Request) string {
	if r.TLS != nil {
		return "https"
	}
	if s.trustedProxy(r) && strings.EqualFold(r.Header.Get("X-Forwarded-Proto"), "https") {
		return "https"
	}
	return "http"
}

func llmPath(path string) bool {
	switch {
	case path == "/api/propose", path == "/api/lessons/assess", path == "/api/lessons/preview-activation", path == "/api/evaluations":
		return true
	case strings.HasSuffix(path, "/turns"), strings.HasSuffix(path, "/evaluate"), strings.Contains(path, "/specialists/"):
		return true
	default:
		return false
	}
}

func (s *Server) rateLimit(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if s.DisableRateLimit {
			next.ServeHTTP(w, r)
			return
		}
		switch {
		case r.URL.Path == "/api/auth/login" || r.URL.Path == "/api/auth/oidc/login" || r.URL.Path == "/api/auth/oidc/callback":
			if !s.loginLimit.allow(clientIP(r)) {
				writeJSON(w, http.StatusTooManyRequests, map[string]any{"error": "rate limit exceeded"})
				return
			}
		case webhookPath(r.URL.Path):
			if !s.webhookLimit.allow(clientIP(r)) {
				writeJSON(w, http.StatusTooManyRequests, map[string]any{"error": "rate limit exceeded"})
				return
			}
		case llmPath(r.URL.Path) && r.Method == http.MethodPost:
			key := actor(r).ID
			if key == "" {
				key = clientIP(r)
			}
			if !s.llmLimit.allow(key) {
				writeJSON(w, http.StatusTooManyRequests, map[string]any{"error": "rate limit exceeded"})
				return
			}
		}
		next.ServeHTTP(w, r)
	})
}
