package providers

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/idristarwala/agent-factory/internal/redact"
)

type Request struct {
	Instructions    string         `json:"instructions"`
	Snapshot        map[string]any `json:"snapshot"`
	Lessons         []string       `json:"lessons"`
	AllowedAnswers  []string       `json:"allowed_answers"`
	ConfigurationID string         `json:"configuration_id"`
}

type Response struct {
	Text          string         `json:"text"`
	Parsed        map[string]any `json:"parsed"`
	Truncated     bool           `json:"truncated"`
	Failed        bool           `json:"failed"`
	FailureReason string         `json:"failure_reason,omitempty"`
}

type ErrorKind string

const (
	ErrAuth     ErrorKind = "auth"
	ErrRate     ErrorKind = "rate_limit"
	ErrTimeout  ErrorKind = "timeout"
	ErrInvalid  ErrorKind = "invalid_response"
	ErrProvider ErrorKind = "provider"
)

type ProviderError struct {
	Kind    ErrorKind
	Message string
}

func (e *ProviderError) Error() string { return string(e.Kind) + ": " + e.Message }

type Provider interface {
	Name() string
	Complete(ctx context.Context, req Request) (Response, error)
}

func SelectFromEnv() Provider {
	if v := strings.TrimSpace(os.Getenv("AGENT_FACTORY_PROVIDER")); v != "" {
		return ByName(v)
	}
	switch {
	case os.Getenv("OPENAI_API_KEY") != "":
		return ByName("openai")
	case os.Getenv("ANTHROPIC_API_KEY") != "":
		return ByName("anthropic")
	case os.Getenv("GEMINI_API_KEY") != "" || os.Getenv("GOOGLE_API_KEY") != "":
		return ByName("gemini")
	case os.Getenv("XAI_API_KEY") != "":
		return ByName("xai")
	case os.Getenv("OPENAI_COMPATIBLE_BASE_URL") != "":
		return ByName("openai-compatible")
	default:
		return NewOffline()
	}
}

func ByName(name string) Provider {
	switch strings.ToLower(name) {
	case "openai":
		return NewOpenAI(env("OPENAI_BASE_URL", "https://api.openai.com/v1"), os.Getenv("OPENAI_API_KEY"), env("OPENAI_MODEL", "gpt-4o-mini"))
	case "anthropic":
		return NewAnthropic(env("ANTHROPIC_BASE_URL", "https://api.anthropic.com"), os.Getenv("ANTHROPIC_API_KEY"), env("ANTHROPIC_MODEL", "claude-3-5-haiku-latest"))
	case "gemini":
		key := os.Getenv("GEMINI_API_KEY")
		if key == "" {
			key = os.Getenv("GOOGLE_API_KEY")
		}
		return NewGemini(env("GEMINI_BASE_URL", "https://generativelanguage.googleapis.com"), key, env("GEMINI_MODEL", "gemini-2.0-flash"))
	case "xai", "grok":
		return NewOpenAICompatible("xai", env("XAI_BASE_URL", "https://api.x.ai/v1"), os.Getenv("XAI_API_KEY"), env("XAI_MODEL", "grok-2-latest"))
	case "openai-compatible":
		return NewOpenAICompatible("openai-compatible", os.Getenv("OPENAI_COMPATIBLE_BASE_URL"), os.Getenv("OPENAI_COMPATIBLE_API_KEY"), env("OPENAI_COMPATIBLE_MODEL", "default"))
	default:
		return NewOffline()
	}
}

func env(key, fallback string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return fallback
}

type Offline struct {
	Fail          bool
	Truncate      bool
	Incomplete    bool
	CiteMissing   bool
	DefaultAnswer string
	Calls         []Request
}

func NewOffline() *Offline { return &Offline{} }

func (o *Offline) Name() string { return "offline" }

func (o *Offline) Complete(_ context.Context, req Request) (Response, error) {
	safe := Request{
		Instructions:    redact.Text(req.Instructions),
		Snapshot:        asMap(redact.Value(req.Snapshot)),
		Lessons:         redactLessons(req.Lessons),
		AllowedAnswers:  append([]string{}, req.AllowedAnswers...),
		ConfigurationID: req.ConfigurationID,
	}
	o.Calls = append(o.Calls, safe)
	if o.Fail {
		return Response{Failed: true, FailureReason: "model service unavailable"}, nil
	}
	facts, _ := safe.Snapshot["facts"].([]any)
	cited := []string{}
	for _, item := range facts {
		if m, ok := item.(map[string]any); ok {
			if id, ok := m["id"].(string); ok {
				cited = append(cited, id)
			}
		}
	}
	if o.CiteMissing {
		cited = []string{"ev_does_not_exist"}
	}
	answer := o.DefaultAnswer
	if answer == "" {
		answer = hintAnswer(facts, safe.AllowedAnswers)
	}
	parsed := map[string]any{
		"answer":          answer,
		"reasons":         []any{"offline provider used the snapshot and active lessons"},
		"doubt":           0.2,
		"cited_evidence":  toAny(cited),
		"lessons_applied": toAny(safe.Lessons),
	}
	if o.Incomplete {
		parsed = map[string]any{"answer": answer}
	}
	text := fmt.Sprint(parsed)
	if o.Truncate {
		if len(text) > 12 {
			text = text[:12]
		}
		return Response{Text: text, Parsed: parsed, Truncated: true}, nil
	}
	return Response{Text: text, Parsed: parsed}, nil
}

func hintAnswer(facts []any, allowed []string) string {
	for _, item := range facts {
		m, ok := item.(map[string]any)
		if !ok {
			continue
		}
		if m["name"] == "proposed_answer" && m["status"] == "present" && m["value"] != nil {
			return fmt.Sprint(m["value"])
		}
	}
	if len(allowed) > 0 {
		return allowed[0]
	}
	return "cannot_answer"
}

func redactLessons(in []string) []string {
	out := make([]string, len(in))
	for i, s := range in {
		out[i] = redact.Text(s)
	}
	return out
}

func asMap(v any) map[string]any {
	if m, ok := v.(map[string]any); ok {
		return m
	}
	return map[string]any{}
}

func toAny(in []string) []any {
	out := make([]any, len(in))
	for i, s := range in {
		out[i] = s
	}
	return out
}

type httpProvider struct {
	name   string
	base   string
	key    string
	model  string
	client *http.Client
	kind   string
}

func NewOpenAI(base, key, model string) Provider {
	return &httpProvider{name: "openai", base: strings.TrimRight(base, "/"), key: key, model: model, client: timeoutClient(), kind: "openai"}
}

func NewOpenAICompatible(name, base, key, model string) Provider {
	return &httpProvider{name: name, base: strings.TrimRight(base, "/"), key: key, model: model, client: timeoutClient(), kind: "openai"}
}

func NewAnthropic(base, key, model string) Provider {
	return &httpProvider{name: "anthropic", base: strings.TrimRight(base, "/"), key: key, model: model, client: timeoutClient(), kind: "anthropic"}
}

func NewGemini(base, key, model string) Provider {
	return &httpProvider{name: "gemini", base: strings.TrimRight(base, "/"), key: key, model: model, client: timeoutClient(), kind: "gemini"}
}

func timeoutClient() *http.Client {
	return &http.Client{Timeout: 30 * time.Second}
}

func (p *httpProvider) Name() string { return p.name }

func (p *httpProvider) Complete(ctx context.Context, req Request) (Response, error) {
	prompt := buildPrompt(req)
	var (
		url     string
		payload any
		headers = map[string]string{"Content-Type": "application/json"}
	)
	switch p.kind {
	case "anthropic":
		url = p.base + "/v1/messages"
		payload = map[string]any{
			"model": p.model, "max_tokens": 1024,
			"messages": []map[string]string{{"role": "user", "content": prompt}},
		}
		headers["x-api-key"] = p.key
		headers["anthropic-version"] = "2023-06-01"
	case "gemini":
		url = fmt.Sprintf("%s/v1beta/models/%s:generateContent?key=%s", p.base, p.model, p.key)
		payload = map[string]any{
			"contents": []map[string]any{{"parts": []map[string]string{{"text": prompt}}}},
		}
	default:
		url = p.base + "/chat/completions"
		payload = map[string]any{
			"model":    p.model,
			"messages": []map[string]string{{"role": "user", "content": prompt}},
		}
		if p.key != "" {
			headers["Authorization"] = "Bearer " + p.key
		}
	}
	body, _ := json.Marshal(payload)
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(body))
	if err != nil {
		return Response{}, &ProviderError{Kind: ErrProvider, Message: redact.Text(err.Error())}
	}
	for k, v := range headers {
		httpReq.Header.Set(k, v)
	}
	resp, err := p.client.Do(httpReq)
	if err != nil {
		kind := ErrProvider
		if os.IsTimeout(err) || strings.Contains(err.Error(), "deadline") {
			kind = ErrTimeout
		}
		return Response{}, &ProviderError{Kind: kind, Message: redact.Text(err.Error())}
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if resp.StatusCode == 401 || resp.StatusCode == 403 {
		return Response{}, &ProviderError{Kind: ErrAuth, Message: "provider rejected credentials"}
	}
	if resp.StatusCode == 429 {
		return Response{}, &ProviderError{Kind: ErrRate, Message: "provider rate limited the request"}
	}
	if resp.StatusCode >= 400 {
		return Response{}, &ProviderError{Kind: ErrProvider, Message: fmt.Sprintf("provider status %d", resp.StatusCode)}
	}
	text, truncated, err := extractText(p.kind, raw)
	if err != nil {
		return Response{}, &ProviderError{Kind: ErrInvalid, Message: err.Error()}
	}
	parsed := parseJSONObject(text)
	return Response{Text: text, Parsed: parsed, Truncated: truncated}, nil
}

func buildPrompt(req Request) string {
	safe := redact.Value(map[string]any{
		"instructions": req.Instructions,
		"snapshot":     req.Snapshot,
		"lessons":      req.Lessons,
		"allowed":      req.AllowedAnswers,
	})
	b, _ := json.Marshal(safe)
	return "Return a JSON object with keys answer, reasons, doubt, cited_evidence. Input: " + string(b)
}

func extractText(kind string, raw []byte) (string, bool, error) {
	var doc map[string]any
	if err := json.Unmarshal(raw, &doc); err != nil {
		return "", false, fmt.Errorf("invalid provider json")
	}
	switch kind {
	case "anthropic":
		content, _ := doc["content"].([]any)
		if len(content) == 0 {
			return "", false, fmt.Errorf("empty anthropic content")
		}
		part, _ := content[0].(map[string]any)
		text, _ := part["text"].(string)
		stop, _ := doc["stop_reason"].(string)
		return text, stop == "max_tokens", nil
	case "gemini":
		cands, _ := doc["candidates"].([]any)
		if len(cands) == 0 {
			return "", false, fmt.Errorf("empty gemini candidates")
		}
		cand, _ := cands[0].(map[string]any)
		content, _ := cand["content"].(map[string]any)
		parts, _ := content["parts"].([]any)
		if len(parts) == 0 {
			return "", false, fmt.Errorf("empty gemini parts")
		}
		part, _ := parts[0].(map[string]any)
		text, _ := part["text"].(string)
		finish, _ := cand["finishReason"].(string)
		return text, finish == "MAX_TOKENS", nil
	default:
		choices, _ := doc["choices"].([]any)
		if len(choices) == 0 {
			return "", false, fmt.Errorf("empty choices")
		}
		choice, _ := choices[0].(map[string]any)
		msg, _ := choice["message"].(map[string]any)
		text, _ := msg["content"].(string)
		finish, _ := choice["finish_reason"].(string)
		return text, finish == "length", nil
	}
}

func parseJSONObject(text string) map[string]any {
	text = strings.TrimSpace(text)
	start := strings.Index(text, "{")
	end := strings.LastIndex(text, "}")
	if start < 0 || end <= start {
		return nil
	}
	var out map[string]any
	if err := json.Unmarshal([]byte(text[start:end+1]), &out); err != nil {
		return nil
	}
	return out
}
