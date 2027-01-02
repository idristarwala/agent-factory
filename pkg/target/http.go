package target

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/idristarwala/agent-factory/internal/egress"
	"github.com/idristarwala/agent-factory/internal/obs"
)

const readbackUnconfigured = "readback unconfigured"

// HTTP is a webhook action target. Send POSTs the approved change. Optional
// state and lookup URLs let Preview and Settle read proof from the same system.
type HTTP struct {
	N           string
	URL         string
	StateURL    string
	LookupURL   string
	UndoURL     string
	ReadbackURL string
	Token       string
	Headers     map[string]string
	HMACSecret  string
	MaxRetries  int
	Client      *http.Client
	Timeout     time.Duration
	Egress      egress.Policy
	cache       *tenantCache
}

// HTTPConfig constructs an HTTP webhook target.
type HTTPConfig struct {
	Name           string
	URL            string
	StateURL       string
	LookupURL      string
	UndoURL        string
	ReadbackURL    string
	Token          string
	Headers        map[string]string
	HMACSecret     string
	MaxRetries     int
	TimeoutSeconds float64
	// Egress overrides the default egress.FromEnv() policy. Tests that talk to
	// httptest servers should pass LoopbackForTest.
	Egress *egress.Policy
}

// NewHTTP validates the webhook URLs and returns a live HTTP target.
func NewHTTP(cfg HTTPConfig) (*HTTP, error) {
	if strings.TrimSpace(cfg.Name) == "" {
		return nil, fmt.Errorf("HTTP action target needs a name")
	}
	policy := egress.FromEnv()
	if cfg.Egress != nil {
		policy = *cfg.Egress
	}
	if err := validateEgressURL(cfg.URL, policy); err != nil {
		return nil, fmt.Errorf("HTTP action target %s: %w", cfg.Name, err)
	}
	if cfg.StateURL != "" {
		if err := validateEgressURL(cfg.StateURL, policy); err != nil {
			return nil, fmt.Errorf("HTTP action target %s state_url: %w", cfg.Name, err)
		}
	}
	if cfg.LookupURL != "" {
		if err := validateEgressURL(cfg.LookupURL, policy); err != nil {
			return nil, fmt.Errorf("HTTP action target %s lookup_url: %w", cfg.Name, err)
		}
	}
	if cfg.UndoURL != "" {
		if err := validateEgressURL(cfg.UndoURL, policy); err != nil {
			return nil, fmt.Errorf("HTTP action target %s undo_url: %w", cfg.Name, err)
		}
	}
	if cfg.ReadbackURL != "" {
		if err := validateEgressURL(cfg.ReadbackURL, policy); err != nil {
			return nil, fmt.Errorf("HTTP action target %s readback_url: %w", cfg.Name, err)
		}
	}
	timeout := 15 * time.Second
	if cfg.TimeoutSeconds > 0 {
		timeout = time.Duration(cfg.TimeoutSeconds * float64(time.Second))
	}
	retries := cfg.MaxRetries
	if retries <= 0 {
		retries = 3
	}
	return &HTTP{
		N: cfg.Name, URL: cfg.URL, StateURL: cfg.StateURL, LookupURL: cfg.LookupURL,
		UndoURL: cfg.UndoURL, ReadbackURL: cfg.ReadbackURL,
		Token: cfg.Token, Headers: cfg.Headers, HMACSecret: cfg.HMACSecret, MaxRetries: retries, Timeout: timeout,
		Client: targetHTTPClient(policy, timeout), Egress: policy, cache: newTenantCache(),
	}, nil
}

func (h *HTTP) Name() string { return h.N }

func (h *HTTP) Capabilities() Capabilities {
	lookup := h.LookupURL != ""
	return Capabilities{
		RemembersKey:        lookup,
		CanLookup:           lookup,
		ConditionalOnFacts:  true,
		LongestDelaySeconds: 5,
		SupportsUndo:        h.UndoURL != "",
	}
}

func (h *HTTP) SupportsUndo() bool { return h.UndoURL != "" }

func (h *HTTP) Verify(key string, expected map[string]any) Readback {
	return h.VerifyContext(context.Background(), key, expected)
}

func (h *HTTP) VerifyContext(ctx context.Context, key string, expected map[string]any) Readback {
	rawURL := h.ReadbackURL
	if rawURL == "" {
		rawURL = h.StateURL
	}
	if rawURL == "" {
		return Readback{State: "still_waiting", Note: readbackUnconfigured}
	}
	parsed, err := urlpkgParse(rawURL, key)
	if err != nil {
		return Readback{State: "still_waiting", Err: err.Error()}
	}
	req, err := http.NewRequestWithContext(ctxOrBackground(ctx), http.MethodGet, parsed, nil)
	if err != nil {
		return Readback{State: "still_waiting", Err: err.Error()}
	}
	h.authorize(req)
	resp, err := h.client().Do(req)
	if err != nil {
		return Readback{State: "still_waiting", Note: "readback request failed", Err: err.Error()}
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if resp.StatusCode == http.StatusAccepted || resp.StatusCode == http.StatusNotFound {
		return Readback{State: "still_waiting", Note: fmt.Sprintf("readback HTTP %d", resp.StatusCode)}
	}
	if resp.StatusCode >= 300 {
		return Readback{State: "still_waiting", Note: fmt.Sprintf("readback HTTP %d", resp.StatusCode), Err: string(raw)}
	}
	var observed map[string]any
	if err := json.Unmarshal(raw, &observed); err != nil {
		return Readback{State: "not_matched", Note: "readback is not a JSON object", Err: err.Error()}
	}
	if nested, ok := observed["state"].(map[string]any); ok {
		observed = nested
	}
	if contentMatches(observed, expected) {
		return Readback{State: "matched", Observed: observed, Note: "readback matches the delivered change"}
	}
	return Readback{State: "not_matched", Observed: observed, Note: "readback differs from the delivered change"}
}

func (h *HTTP) Undo(key string, content, prior map[string]any) SendResult {
	return h.UndoContext(context.Background(), key, content, prior)
}

func (h *HTTP) UndoContext(ctx context.Context, key string, content, prior map[string]any) SendResult {
	if h.UndoURL == "" {
		return SendResult{Applied: Bool(false), Proof: "target does not support undo"}
	}
	body, _ := json.Marshal(map[string]any{"key": key, "content": content, "prior_state": prior})
	raw, status, err := h.postJSON(ctx, h.UndoURL, key+"-undo", body)
	if err != nil {
		return SendResult{Proof: "reply lost: " + err.Error(), LostReply: true}
	}
	if status >= 500 {
		return SendResult{Proof: fmt.Sprintf("reply lost: HTTP %d", status), LostReply: true}
	}
	result := parseSendResult(raw, status)
	if result.Applied != nil && *result.Applied {
		h.cache.forgetApplied(tenantFrom(ctx), key)
	}
	return result
}

func urlpkgParse(raw, key string) (string, error) {
	parsed, err := url.Parse(raw)
	if err != nil {
		return "", err
	}
	q := parsed.Query()
	if key != "" {
		q.Set("key", key)
	}
	parsed.RawQuery = q.Encode()
	return parsed.String(), nil
}

func contentMatches(observed, expected map[string]any) bool {
	return valuesMatch(observed, expected)
}

func (h *HTTP) ReadState() (map[string]any, error) {
	return h.ReadStateContext(context.Background())
}

func (h *HTTP) ReadStateContext(ctx context.Context) (map[string]any, error) {
	if h.StateURL == "" {
		return nil, fmt.Errorf("target state URL is not configured")
	}
	req, err := http.NewRequestWithContext(ctxOrBackground(ctx), http.MethodGet, h.StateURL, nil)
	if err != nil {
		return nil, err
	}
	obs.InjectRequest(req)
	h.authorize(req)
	resp, err := h.client().Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if resp.StatusCode >= 300 {
		return nil, fmt.Errorf("target state HTTP %d", resp.StatusCode)
	}
	var state map[string]any
	if err := json.Unmarshal(raw, &state); err != nil {
		return nil, fmt.Errorf("target state is not a JSON object")
	}
	return state, nil
}

func (h *HTTP) Send(key string, content, reliedOn map[string]any) SendResult {
	return h.SendContext(context.Background(), key, content, reliedOn)
}

func (h *HTTP) SendContext(ctx context.Context, key string, content, reliedOn map[string]any) SendResult {
	if ctx == nil {
		ctx = context.Background()
	}
	ctx, span := obs.Start(ctx, "target.send")
	span.Set("target.name", h.N)
	defer span.End()
	tenant := tenantFrom(ctx)
	if prev, ok := h.cache.lookupApplied(tenant, key); ok {
		return prev
	}

	body, _ := json.Marshal(map[string]any{"key": key, "content": content, "relied_on": reliedOn})
	raw, status, err := h.postJSON(ctx, h.URL, key, body)
	if err != nil {
		return SendResult{Proof: "reply lost: " + err.Error(), LostReply: true}
	}
	if status >= 500 {
		return SendResult{Proof: fmt.Sprintf("reply lost: HTTP %d", status), LostReply: true}
	}
	result := parseSendResult(raw, status)
	if result.Applied != nil && *result.Applied {
		h.cache.rememberApplied(tenant, key, result)
	}
	return result
}

func (h *HTTP) Lookup(key string) *SendResult {
	return h.LookupContext(context.Background(), key)
}

func (h *HTTP) LookupContext(ctx context.Context, key string) *SendResult {
	tenant := tenantFrom(ctx)
	if h.LookupURL == "" {
		if prev, ok := h.cache.lookupApplied(tenant, key); ok {
			copied := prev
			return &copied
		}
		return &SendResult{Proof: "not found"}
	}
	lookup := h.LookupURL
	parsed, err := url.Parse(h.LookupURL)
	if err == nil {
		q := parsed.Query()
		q.Set("key", key)
		parsed.RawQuery = q.Encode()
		lookup = parsed.String()
	}
	req, err := http.NewRequestWithContext(ctxOrBackground(ctx), http.MethodGet, lookup, nil)
	if err != nil {
		return &SendResult{Proof: "not found"}
	}
	h.authorize(req)
	resp, err := h.client().Do(req)
	if err != nil {
		return &SendResult{Proof: "not found yet"}
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if resp.StatusCode == http.StatusNotFound {
		return &SendResult{Proof: "not found"}
	}
	if resp.StatusCode >= 300 {
		return &SendResult{Proof: "not found yet"}
	}
	result := parseSendResult(raw, resp.StatusCode)
	return &result
}

func (h *HTTP) Remembers(key string) bool {
	return h.RemembersContext(context.Background(), key)
}

func (h *HTTP) RemembersContext(ctx context.Context, key string) bool {
	if _, ok := h.cache.lookupApplied(tenantFrom(ctx), key); ok {
		return true
	}
	found := h.LookupContext(ctx, key)
	return found != nil && found.Applied != nil && *found.Applied
}

func (h *HTTP) authorize(req *http.Request) {
	if h.Token != "" {
		req.Header.Set("Authorization", "Bearer "+h.Token)
	}
	for key, value := range h.Headers {
		req.Header.Set(key, value)
	}
}

func (h *HTTP) postJSON(ctx context.Context, rawURL, idempotencyKey string, body []byte) ([]byte, int, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	attempts := h.MaxRetries
	if attempts <= 0 {
		attempts = 3
	}
	var lastErr error
	var lastRaw []byte
	var lastStatus int
	for attempt := 0; attempt <= attempts; attempt++ {
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, rawURL, bytes.NewReader(body))
		if err != nil {
			return nil, 0, err
		}
		req.Header.Set("Content-Type", "application/json")
		if idempotencyKey != "" {
			req.Header.Set("Idempotency-Key", idempotencyKey)
		}
		obs.InjectRequest(req)
		h.authorize(req)
		h.sign(req, body)
		resp, err := h.client().Do(req)
		if err != nil {
			lastErr = err
			if attempt == attempts {
				return nil, 0, err
			}
			time.Sleep(retryDelay(attempt, ""))
			continue
		}
		raw, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
		_ = resp.Body.Close()
		lastRaw, lastStatus, lastErr = raw, resp.StatusCode, nil
		if retryableStatus(resp.StatusCode) && attempt < attempts {
			time.Sleep(retryDelay(attempt, resp.Header.Get("Retry-After")))
			continue
		}
		return raw, resp.StatusCode, nil
	}
	if lastErr != nil {
		return nil, 0, lastErr
	}
	return lastRaw, lastStatus, nil
}

func (h *HTTP) sign(req *http.Request, body []byte) {
	if strings.TrimSpace(h.HMACSecret) == "" {
		return
	}
	timestamp := strconv.FormatInt(time.Now().UTC().Unix(), 10)
	mac := hmac.New(sha256.New, []byte(h.HMACSecret))
	_, _ = mac.Write([]byte(timestamp))
	_, _ = mac.Write([]byte("."))
	_, _ = mac.Write(body)
	req.Header.Set("X-AgentFactory-Timestamp", timestamp)
	req.Header.Set("X-AgentFactory-Signature", "sha256="+hex.EncodeToString(mac.Sum(nil)))
}

func retryableStatus(status int) bool {
	return status == http.StatusTooManyRequests || status == http.StatusBadGateway || status == http.StatusServiceUnavailable || status == http.StatusGatewayTimeout
}

func retryDelay(attempt int, retryAfter string) time.Duration {
	if retryAfter != "" {
		if seconds, err := strconv.Atoi(strings.TrimSpace(retryAfter)); err == nil && seconds >= 0 {
			delay := time.Duration(seconds) * time.Second
			if delay > 5*time.Second {
				return 5 * time.Second
			}
			return delay
		}
	}
	delay := time.Duration(50*(1<<attempt)) * time.Millisecond
	if delay > time.Second {
		return time.Second
	}
	return delay
}

func (h *HTTP) client() *http.Client {
	if h.Client != nil {
		return h.Client
	}
	timeout := h.Timeout
	if timeout <= 0 {
		timeout = 15 * time.Second
	}
	policy := h.Egress
	if policy.AllowHosts == nil && !policy.AllowPrivate {
		policy = egress.FromEnv()
	}
	return targetHTTPClient(policy, timeout)
}

func targetHTTPClient(policy egress.Policy, timeout time.Duration) *http.Client {
	client := policy.Client(timeout)
	client.CheckRedirect = func(req *http.Request, via []*http.Request) error {
		if err := policy.CheckRedirect(req, via); err != nil {
			return err
		}
		if len(via) > 0 && !sameTargetOrigin(via[0].URL, req.URL) {
			return fmt.Errorf("action target refused a redirect to another origin")
		}
		return nil
	}
	return client
}

func sameTargetOrigin(a, b *url.URL) bool {
	if a == nil || b == nil {
		return false
	}
	return strings.EqualFold(a.Scheme, b.Scheme) && strings.EqualFold(a.Host, b.Host)
}

func parseSendResult(raw []byte, status int) SendResult {
	var parsed struct {
		Applied *bool  `json:"applied"`
		Proof   string `json:"proof"`
	}
	if len(bytes.TrimSpace(raw)) > 0 {
		_ = json.Unmarshal(raw, &parsed)
	}
	if parsed.Applied != nil {
		proof := parsed.Proof
		if proof == "" {
			if *parsed.Applied {
				proof = "applied"
			} else {
				proof = "target refused"
			}
		}
		return SendResult{Applied: parsed.Applied, Proof: proof}
	}
	if status >= 400 {
		proof := parsed.Proof
		if proof == "" {
			proof = fmt.Sprintf("target refused: HTTP %d", status)
		}
		return SendResult{Applied: Bool(false), Proof: proof}
	}
	proof := parsed.Proof
	if proof == "" {
		proof = fmt.Sprintf("applied: HTTP %d", status)
	}
	return SendResult{Applied: Bool(true), Proof: proof}
}

func validateHTTPURL(raw string) error {
	parsed, err := url.Parse(strings.TrimSpace(raw))
	if err != nil {
		return fmt.Errorf("invalid URL")
	}
	if parsed.Scheme != "http" && parsed.Scheme != "https" {
		return fmt.Errorf("URL must use http or https")
	}
	if parsed.Host == "" {
		return fmt.Errorf("URL needs a host")
	}
	return nil
}

func validateEgressURL(raw string, policy egress.Policy) error {
	if err := validateHTTPURL(raw); err != nil {
		return err
	}
	parsed, err := url.Parse(strings.TrimSpace(raw))
	if err != nil {
		return fmt.Errorf("invalid URL")
	}
	return policy.ValidateURL(parsed)
}

func cloneMap(in map[string]any) map[string]any {
	out := map[string]any{}
	for k, v := range in {
		out[k] = v
	}
	return out
}

func ctxOrBackground(ctx context.Context) context.Context {
	if ctx == nil {
		return context.Background()
	}
	return ctx
}
