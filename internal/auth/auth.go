package auth

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"fmt"
	"strings"
)

const (
	CookieName     = "agent_factory_session"
	SessionMetaKey = "auth_session_secret"
	BootstrapEnv   = "AGENT_FACTORY_BOOTSTRAP_TOKEN"
	OriginsEnv     = "AGENT_FACTORY_ALLOWED_ORIGINS"
)

func NewToken() (string, error) {
	var b [32]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", err
	}
	return hex.EncodeToString(b[:]), nil
}

func HashToken(token string) string {
	sum := sha256.Sum256([]byte(token))
	return hex.EncodeToString(sum[:])
}

func NewSecret() (string, error) {
	return NewToken()
}

func SignSession(secret, sessionID string) string {
	mac := hmac.New(sha256.New, []byte(secret))
	_, _ = mac.Write([]byte(sessionID))
	return sessionID + "." + hex.EncodeToString(mac.Sum(nil))
}

func ParseSession(secret, cookie string) (string, bool) {
	sessionID, sig, ok := strings.Cut(cookie, ".")
	if !ok || sessionID == "" || sig == "" {
		return "", false
	}
	want := SignSession(secret, sessionID)
	_, wantSig, _ := strings.Cut(want, ".")
	if subtle.ConstantTimeCompare([]byte(sig), []byte(wantSig)) != 1 {
		return "", false
	}
	return sessionID, true
}

func BearerToken(header string) string {
	header = strings.TrimSpace(header)
	if header == "" {
		return ""
	}
	const prefix = "Bearer "
	if len(header) < len(prefix) || !strings.EqualFold(header[:len(prefix)], prefix) {
		return ""
	}
	return strings.TrimSpace(header[len(prefix):])
}

func AllowedOrigins(raw string) []string {
	var out []string
	for _, part := range strings.Split(raw, ",") {
		part = strings.TrimSpace(part)
		if part != "" && part != "*" {
			out = append(out, part)
		}
	}
	return out
}

func OriginAllowed(origin, host, proto string, allowed []string) bool {
	if origin == "" {
		return true
	}
	if proto == "" {
		proto = "http"
	}
	same := proto + "://" + host
	if strings.EqualFold(origin, same) {
		return true
	}
	for _, item := range allowed {
		if strings.EqualFold(origin, item) {
			return true
		}
	}
	return false
}

func FormatPrincipal(id, name string, authorities []string) string {
	return fmt.Sprintf("%s (%s) [%s]", name, id, strings.Join(authorities, ", "))
}
