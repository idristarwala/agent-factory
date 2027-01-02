package redact

import (
	"regexp"
	"strings"
	"sync"
	"unicode/utf8"
)

const (
	defaultHoldback = 160
	// maxPEMHold bounds how much of a PEM block without an END line is kept.
	maxPEMHold = 16 << 10
	// maxPEMLine is longer than any real BEGIN or END line.
	maxPEMLine = 96
)

var (
	pemBeginPattern = regexp.MustCompile(`-----BEGIN [A-Z0-9 ]+-----`)
	pemBlockPattern = regexp.MustCompile(`(?s)-----BEGIN [A-Z0-9 ]+-----.*?-----END [A-Z0-9 ]+-----`)
	pemEndPattern   = regexp.MustCompile(`-----END [A-Z0-9 ]+-----`)
)

var (
	extraMu     sync.RWMutex
	extraTokens []string
)

// Register adds a live secret (for example a minted lease token) that Text and
// StreamRedactor must scrub. Duplicate values are ignored.
func Register(secret string) {
	secret = strings.TrimSpace(secret)
	if secret == "" {
		return
	}
	extraMu.Lock()
	defer extraMu.Unlock()
	for _, existing := range extraTokens {
		if existing == secret {
			return
		}
	}
	extraTokens = append(extraTokens, secret)
}

// Unregister removes a previously registered live secret.
func Unregister(secret string) {
	secret = strings.TrimSpace(secret)
	if secret == "" {
		return
	}
	extraMu.Lock()
	defer extraMu.Unlock()
	kept := extraTokens[:0]
	for _, existing := range extraTokens {
		if existing != secret {
			kept = append(kept, existing)
		}
	}
	extraTokens = kept
}

func registeredSecrets() []string {
	extraMu.RLock()
	defer extraMu.RUnlock()
	out := make([]string, len(extraTokens))
	copy(out, extraTokens)
	return out
}

func redactRegistered(text string) string {
	for _, secret := range registeredSecrets() {
		if secret != "" && strings.Contains(text, secret) {
			text = strings.ReplaceAll(text, secret, "[redacted]")
		}
	}
	return text
}

func hasRegistered(text string) bool {
	extraMu.RLock()
	defer extraMu.RUnlock()
	for _, secret := range extraTokens {
		if strings.Contains(text, secret) {
			return true
		}
	}
	return false
}

// StreamRedactor holds a trailing window of streamed text so secrets that span
// chunk boundaries, including multi-line PEM blocks, are redacted as whole tokens.
// A PEM block that grows past maxPEMHold is redacted at once, and the rest of it
// is dropped as it arrives until its END line.
type StreamRedactor struct {
	holdback int
	buf      strings.Builder
	inPEM    bool
}

// NewStreamRedactor returns a redactor with the default 160-byte holdback.
func NewStreamRedactor() *StreamRedactor {
	return NewStreamRedactorHoldback(defaultHoldback)
}

// NewStreamRedactorHoldback returns a redactor with a custom trailing window.
func NewStreamRedactorHoldback(holdback int) *StreamRedactor {
	if holdback <= 0 {
		holdback = defaultHoldback
	}
	return &StreamRedactor{holdback: holdback}
}

// Write appends one streamed chunk and returns the prefix that is safe to emit.
func (r *StreamRedactor) Write(chunk string) string {
	if r == nil {
		return Text(chunk)
	}
	if chunk != "" {
		r.buf.WriteString(chunk)
	}
	return r.emit(false)
}

// Flush emits every remaining safe character at end of stream.
func (r *StreamRedactor) Flush() string {
	if r == nil {
		return ""
	}
	return r.emit(true)
}

func (r *StreamRedactor) emit(flush bool) string {
	if r.inPEM && !r.dropPEM(flush) {
		return ""
	}
	raw := r.buf.String()
	if raw == "" {
		return ""
	}
	if begin := openPEM(raw); !flush && begin >= 0 && len(raw)-begin > maxPEMHold {
		r.buf.Reset()
		r.buf.WriteString(raw[begin:])
		r.inPEM = true
		r.dropPEM(false)
		return Text(raw[:begin]) + "[redacted]"
	}
	safeEnd := len(raw)
	if !flush {
		safeEnd = holdPoint(raw, r.holdback)
	}
	if safeEnd <= 0 {
		return ""
	}
	prefix := raw[:safeEnd]
	r.buf.Reset()
	r.buf.WriteString(raw[safeEnd:])
	return Text(prefix)
}

// dropPEM discards buffered PEM content and reports whether the END line was
// found. Until then it keeps only enough text to recognize a split END line.
func (r *StreamRedactor) dropPEM(flush bool) bool {
	raw := r.buf.String()
	r.buf.Reset()
	if end := pemEndPattern.FindStringIndex(raw); end != nil {
		r.inPEM = false
		r.buf.WriteString(raw[end[1]:])
		return true
	}
	if !flush {
		r.buf.WriteString(raw[maxInt(0, len(raw)-maxPEMLine):])
	}
	return false
}

// openPEM returns where the last PEM block without an END line starts, or -1.
func openPEM(raw string) int {
	begin := incompletePEMStart(raw)
	if begin < 0 || !pemBeginPattern.MatchString(raw[begin:]) {
		return -1
	}
	return begin
}

func holdPoint(raw string, holdback int) int {
	if start := incompletePEMStart(raw); start >= 0 {
		return start
	}
	if holdback < 1 {
		holdback = defaultHoldback
	}
	for _, secret := range registeredSecrets() {
		if n := len(secret); n > holdback {
			holdback = n
		}
	}
	if len(raw) <= holdback {
		return 0
	}
	cut := len(raw) - holdback
	cut = rewindPartialSecret(raw, cut)
	cut = rewindRegisteredPrefix(raw, cut)
	for cut > 0 && !utf8.RuneStart(raw[cut]) {
		cut--
	}
	// Never split a complete PEM block, or its second half would go out as text.
	for _, block := range pemBlockPattern.FindAllStringIndex(raw, -1) {
		if block[0] < cut && cut < block[1] {
			return block[0]
		}
	}
	return cut
}

func incompletePEMStart(raw string) int {
	upper := strings.ToUpper(raw)
	begin := strings.LastIndex(upper, "-----BEGIN")
	if begin < 0 {
		return -1
	}
	rest := upper[begin:]
	end := strings.Index(rest, "-----END")
	if end < 0 {
		// Text that only looks like a BEGIN line is not held once the line is
		// too long to be one.
		if len(rest) > maxPEMLine && !pemBeginPattern.MatchString(raw[begin:]) {
			return -1
		}
		return begin
	}
	after := rest[end:]
	close := strings.Index(after[8:], "-----")
	if close < 0 && len(after) <= maxPEMLine {
		return begin
	}
	return -1
}

func rewindRegisteredPrefix(raw string, cut int) int {
	if cut <= 0 {
		return cut
	}
	tail := raw[cut:]
	for _, secret := range registeredSecrets() {
		if secret == "" {
			continue
		}
		max := len(secret) - 1
		if max > len(raw) {
			max = len(raw)
		}
		for n := max; n > 0; n-- {
			prefix := secret[:n]
			if strings.HasSuffix(raw[:cut], prefix) || strings.HasPrefix(tail, prefix) || strings.Contains(raw[maxInt(0, cut-n):], prefix) {
				start := strings.LastIndex(raw[:minInt(len(raw), cut+n)], prefix)
				if start >= 0 && start < cut {
					cut = start
				}
			}
		}
	}
	return cut
}

func maxInt(a, b int) int {
	if a > b {
		return a
	}
	return b
}

func minInt(a, b int) int {
	if a < b {
		return a
	}
	return b
}

func rewindPartialSecret(raw string, cut int) int {
	if cut <= 0 || cut >= len(raw) {
		return cut
	}
	windowStart := cut - 96
	if windowStart < 0 {
		windowStart = 0
	}
	window := raw[windowStart:]
	redacted := Text(window)
	if redacted == window {
		return cut
	}
	// A secret overlaps the holdback boundary. Keep the whole overlapping
	// window so the next chunk can finish the token before emission.
	if windowStart < cut {
		return windowStart
	}
	return cut
}
