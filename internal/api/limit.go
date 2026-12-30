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

const (
	limiterTTL = 2 * time.Minute
	limiterMax = 4096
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
	l.evictLocked(now)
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

func (l *limiter) evictLocked(now time.Time) {
	for key, item := range l.buckets {
		if now.Sub(item.last) > limiterTTL {
			delete(l.buckets, key)
		}
	}
	for len(l.buckets) > limiterMax {
		var oldestKey string
		var oldest time.Time
		first := true
		for key, item := range l.buckets {
			if first || item.last.Before(oldest) {
				oldestKey = key
				oldest = item.last
				first = false
			}
		}
		if oldestKey == "" {
			return
		}
		delete(l.buckets, oldestKey)
	}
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

func remoteIP(r *http.Request) string {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return r.RemoteAddr
	}
	return host
}

func clientIP(r *http.Request) string {
	return remoteIP(r)
}

func (s *Server) clientIP(r *http.Request) string {
	remote := remoteIP(r)
	if !s.trustedProxy(r) {
		return remote
	}
	forwarded := strings.TrimSpace(r.Header.Get("X-Forwarded-For"))
	if forwarded == "" {
		return remote
	}
	parts := strings.Split(forwarded, ",")
	for i := len(parts) - 1; i >= 0; i-- {
		candidate := strings.TrimSpace(parts[i])
		ip := net.ParseIP(candidate)
		if ip == nil {
			continue
		}
		if s.ipTrusted(ip) {
			continue
		}
		return ip.String()
	}
	return remote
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
	ip := net.ParseIP(remoteIP(r))
	if ip == nil {
		return false
	}
	return s.ipTrusted(ip)
}

func (s *Server) ipTrusted(ip net.IP) bool {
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

func (s *Server) limitLLMByActor(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		desc, ok := LookupRoute(r.Method, r.URL.Path)
		if ok && desc.RateLimitBucket == "llm" {
			if !s.applyRateLimit(w, r) {
				return
			}
		}
		next.ServeHTTP(w, r)
	})
}

func (s *Server) rateLimit(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		desc, ok := LookupRoute(r.Method, r.URL.Path)
		if ok && (desc.RateLimitBucket == "login" || desc.RateLimitBucket == "webhook") {
			if !s.applyRateLimit(w, r) {
				return
			}
		}
		next.ServeHTTP(w, r)
	})
}
