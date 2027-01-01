package providers

import (
	"encoding/json"
	"fmt"
	"net/textproto"
	"os"
	"strconv"
	"strings"
	"time"
)

const (
	DefaultMaxTokens      = 8192
	ReasoningMaxTokens    = 16384
	MaxTokensCap          = 16384
	ReasoningMaxTokensCap = 32768
	DefaultTimeout        = 90 * time.Second
	DefaultReadTimeout    = 180 * time.Second
	DefaultRetries        = 6
	errorBodyLimit        = 512
)

// Options control one HTTP provider instance.
type Options struct {
	MaxTokens           int
	MaxTokensConfigured bool
	ReasoningEffort     string
	Timeout             time.Duration
	ReadTimeout         time.Duration
	Retries             int
	ExtraHeaders        map[string]string
	MaxTokensField      string
}

func defaultOptions() Options {
	return Options{MaxTokens: DefaultMaxTokens, Timeout: DefaultTimeout, ReadTimeout: DefaultReadTimeout, Retries: DefaultRetries}
}

// DefaultCompletionTokens returns the completion budget for a model when the
// operator has not set an explicit max_tokens value.
func DefaultCompletionTokens(model, reasoningEffort string) int {
	if IsReasoningModel(model) || strings.TrimSpace(reasoningEffort) != "" {
		return ReasoningMaxTokens
	}
	return DefaultMaxTokens
}

// IsReasoningModel reports whether a model id is known to spend completion
// tokens on hidden reasoning before emitting the answer.
func IsReasoningModel(model string) bool {
	n := strings.ToLower(strings.TrimSpace(model))
	if n == "" {
		return false
	}
	if ofFamily(n, "o1", "o3", "o4", "gpt-5", "gpt-6", "claude-haiku-5", "claude-sonnet-5", "claude-opus-5", "claude-fable-5", "claude-mythos-5", "grok-4.3", "grok-4.5", "grok-4.6", "grok-4.7", "grok-5") {
		return true
	}
	// Flash-Lite models think little or not at all unless they are asked to.
	if ofFamily(n, "gemini-2.5-pro", "gemini-2.5-flash", "gemini-3", "gemini-4") && !strings.Contains(n, "flash-lite") {
		return true
	}
	return strings.Contains(n, "reason") ||
		strings.Contains(n, "thinking") ||
		strings.Contains(n, "deepseek-r") ||
		strings.Contains(n, "qwq")
}

// ofFamily reports whether a model id, with or without a gateway's prefix, is
// one of these families or a version of one, such as gpt-6 for openai/gpt-6.1-sol.
func ofFamily(model string, families ...string) bool {
	id := strings.ToLower(strings.TrimSpace(model))
	id = id[strings.LastIndex(id, "/")+1:]
	for _, family := range families {
		if rest, ok := strings.CutPrefix(id, family); ok && (rest == "" || strings.ContainsRune("-.:", rune(rest[0]))) {
			return true
		}
	}
	return false
}

// EscalateMaxTokens doubles the completion budget for one truncation retry,
// capped at 16384, or 32768 when reasoning tokens or a reasoning model are in play.
func EscalateMaxTokens(current int, reasoning bool) int {
	if current <= 0 {
		current = DefaultMaxTokens
		if reasoning {
			current = ReasoningMaxTokens
		}
	}
	cap := MaxTokensCap
	if reasoning {
		cap = ReasoningMaxTokensCap
	}
	next := current * 2
	if next > cap {
		next = cap
	}
	if next < current {
		return current
	}
	return next
}

// ValidateEnv rejects invalid provider configuration before a process starts work.
func ValidateEnv() error {
	if _, err := loadGlobalOptions(); err != nil {
		return err
	}
	for _, kind := range []string{"openai", "anthropic", "gemini", "xai", "openai-compatible"} {
		if _, err := optionsFor(kind); err != nil {
			return err
		}
	}
	for _, role := range []string{"WORKER", "STEWARD", "JUDGE", "VERIFIER"} {
		if _, err := headersFromEnv("AGENT_FACTORY_" + role + "_HEADERS"); err != nil {
			return err
		}
		if _, err := maxTokensFieldFromEnv("AGENT_FACTORY_"+role+"_MAX_TOKENS_FIELD", "AGENT_FACTORY_"+role+"_USE_MAX_COMPLETION_TOKENS"); err != nil {
			return err
		}
	}
	return nil
}

func loadGlobalOptions() (Options, error) {
	opt := defaultOptions()
	if n, ok, err := firstIntEnv("AGENT_FACTORY_MAX_TOKENS"); err != nil {
		return opt, err
	} else if ok {
		opt.MaxTokens = n
		opt.MaxTokensConfigured = true
	}
	if v, ok := firstStringEnv("AGENT_FACTORY_REASONING_EFFORT"); ok {
		if err := validateReasoningEffort(v); err != nil {
			return opt, err
		}
		opt.ReasoningEffort = v
	}
	timeoutSet := false
	if d, ok, err := firstDurationEnv("AGENT_FACTORY_HTTP_TIMEOUT"); err != nil {
		return opt, err
	} else if ok {
		opt.Timeout = d
		opt.ReadTimeout = d
		timeoutSet = true
	}
	if d, ok, err := firstDurationEnv("AGENT_FACTORY_HTTP_READ_TIMEOUT"); err != nil {
		return opt, err
	} else if ok {
		opt.ReadTimeout = d
	} else if !timeoutSet && opt.ReadTimeout < opt.Timeout {
		opt.ReadTimeout = opt.Timeout
	}
	if n, ok, err := firstIntEnv("AGENT_FACTORY_HTTP_RETRIES"); err != nil {
		return opt, err
	} else if ok {
		if n < 0 {
			return opt, fmt.Errorf("AGENT_FACTORY_HTTP_RETRIES must be zero or positive")
		}
		opt.Retries = n
	}
	if headers, err := headersFromEnv("AGENT_FACTORY_PROVIDER_HEADERS"); err != nil {
		return opt, err
	} else if len(headers) > 0 {
		opt.ExtraHeaders = headers
	}
	if field, err := maxTokensFieldFromEnv("AGENT_FACTORY_MAX_TOKENS_FIELD", "AGENT_FACTORY_USE_MAX_COMPLETION_TOKENS"); err != nil {
		return opt, err
	} else if field != "" {
		opt.MaxTokensField = field
	}
	return opt, nil
}

func optionsFor(kind string) (Options, error) {
	opt, err := loadGlobalOptions()
	if err != nil {
		return opt, err
	}
	prefix := providerEnvPrefix(kind)
	if prefix != "" {
		if n, ok, err := firstIntEnv(prefix + "_MAX_TOKENS"); err != nil {
			return opt, err
		} else if ok {
			opt.MaxTokens = n
			opt.MaxTokensConfigured = true
		}
		if v, ok := firstStringEnv(prefix + "_REASONING_EFFORT"); ok {
			if err := validateReasoningEffort(v); err != nil {
				return opt, err
			}
			opt.ReasoningEffort = v
		}
		timeoutKeys := []string{prefix + "_TIMEOUT", prefix + "_HTTP_TIMEOUT"}
		if prefix == "OPENAI_COMPATIBLE" {
			timeoutKeys = append([]string{"OPENAI_COMPATIBLE_TIMEOUT"}, timeoutKeys...)
		}
		if d, ok, err := firstDurationEnv(timeoutKeys...); err != nil {
			return opt, err
		} else if ok {
			opt.Timeout = d
			if opt.ReadTimeout < d {
				opt.ReadTimeout = d
			}
		}
		readKeys := []string{prefix + "_READ_TIMEOUT", prefix + "_HTTP_READ_TIMEOUT"}
		if d, ok, err := firstDurationEnv(readKeys...); err != nil {
			return opt, err
		} else if ok {
			opt.ReadTimeout = d
		}
		if headers, err := headersFromEnv(prefix + "_HEADERS"); err != nil {
			return opt, err
		} else if len(headers) > 0 {
			opt.ExtraHeaders = mergeHeaders(opt.ExtraHeaders, headers)
		}
		if field, err := maxTokensFieldFromEnv(prefix+"_MAX_TOKENS_FIELD", prefix+"_USE_MAX_COMPLETION_TOKENS"); err != nil {
			return opt, err
		} else if field != "" {
			opt.MaxTokensField = field
		}
	}
	return opt, nil
}

func optionsForRole(role, kind string) (Options, error) {
	opt, err := optionsFor(kind)
	if err != nil {
		return opt, err
	}
	role = strings.ToUpper(strings.TrimSpace(role))
	if role == "" {
		return opt, nil
	}
	if n, ok, err := firstIntEnv("AGENT_FACTORY_" + role + "_MAX_TOKENS"); err != nil {
		return opt, err
	} else if ok {
		opt.MaxTokens = n
		opt.MaxTokensConfigured = true
	}
	if v, ok := firstStringEnv("AGENT_FACTORY_" + role + "_REASONING_EFFORT"); ok {
		if err := validateReasoningEffort(v); err != nil {
			return opt, err
		}
		opt.ReasoningEffort = v
	}
	if headers, err := headersFromEnv("AGENT_FACTORY_" + role + "_HEADERS"); err != nil {
		return opt, err
	} else if len(headers) > 0 {
		opt.ExtraHeaders = mergeHeaders(opt.ExtraHeaders, headers)
	}
	if field, err := maxTokensFieldFromEnv("AGENT_FACTORY_"+role+"_MAX_TOKENS_FIELD", "AGENT_FACTORY_"+role+"_USE_MAX_COMPLETION_TOKENS"); err != nil {
		return opt, err
	} else if field != "" {
		opt.MaxTokensField = field
	}
	return opt, nil
}

func providerEnvPrefix(kind string) string {
	switch strings.ToLower(kind) {
	case "openai":
		return "OPENAI"
	case "anthropic":
		return "ANTHROPIC"
	case "gemini":
		return "GEMINI"
	case "xai", "grok":
		return "XAI"
	case "openai-compatible":
		return "OPENAI_COMPATIBLE"
	default:
		return ""
	}
}

func firstIntEnv(keys ...string) (int, bool, error) {
	for _, key := range keys {
		raw := strings.TrimSpace(os.Getenv(key))
		if raw == "" {
			continue
		}
		n, err := strconv.Atoi(raw)
		if err != nil {
			return 0, false, fmt.Errorf("%s must be a positive integer, got %q", key, raw)
		}
		if n <= 0 {
			return 0, false, fmt.Errorf("%s must be a positive integer, got %d", key, n)
		}
		return n, true, nil
	}
	return 0, false, nil
}

func firstStringEnv(keys ...string) (string, bool) {
	for _, key := range keys {
		if v := strings.TrimSpace(os.Getenv(key)); v != "" {
			return v, true
		}
	}
	return "", false
}

func firstDurationEnv(keys ...string) (time.Duration, bool, error) {
	for _, key := range keys {
		raw := strings.TrimSpace(os.Getenv(key))
		if raw == "" {
			continue
		}
		d, err := parseTimeout(raw)
		if err != nil {
			return 0, false, fmt.Errorf("%s: %w", key, err)
		}
		return d, true, nil
	}
	return 0, false, nil
}

func parseTimeout(raw string) (time.Duration, error) {
	if n, err := strconv.Atoi(raw); err == nil {
		if n <= 0 {
			return 0, fmt.Errorf("timeout must be positive, got %d", n)
		}
		return time.Duration(n) * time.Second, nil
	}
	d, err := time.ParseDuration(raw)
	if err != nil {
		return 0, fmt.Errorf("timeout must be a duration such as 90s or 2m, or a positive number of seconds, got %q", raw)
	}
	if d <= 0 {
		return 0, fmt.Errorf("timeout must be positive, got %s", raw)
	}
	return d, nil
}

func validateReasoningEffort(v string) error {
	switch strings.ToLower(strings.TrimSpace(v)) {
	case "low", "medium", "high", "minimal", "none", "xhigh":
		return nil
	default:
		return fmt.Errorf("reasoning effort must be one of low, medium, high, minimal, none, xhigh; got %q", v)
	}
}

func mergeHeaders(base, extra map[string]string) map[string]string {
	if len(base) == 0 && len(extra) == 0 {
		return nil
	}
	out := make(map[string]string, len(base)+len(extra))
	for k, v := range base {
		out[k] = v
	}
	for k, v := range extra {
		out[k] = v
	}
	return out
}

func headersFromEnv(key string) (map[string]string, error) {
	raw := strings.TrimSpace(os.Getenv(key))
	if raw == "" {
		return nil, nil
	}
	headers, err := parseHeaderSettings(raw)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", key, err)
	}
	return headers, nil
}

func parseHeaderSettings(raw string) (map[string]string, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil, nil
	}
	out := map[string]string{}
	if strings.HasPrefix(raw, "{") {
		var decoded map[string]any
		if err := json.Unmarshal([]byte(raw), &decoded); err != nil {
			return nil, fmt.Errorf("headers must be a JSON object or Name: Value pairs")
		}
		for name, value := range decoded {
			text, ok := value.(string)
			if !ok {
				return nil, fmt.Errorf("header %q must be a string", name)
			}
			if err := putHeader(out, name, text); err != nil {
				return nil, err
			}
		}
		return out, nil
	}
	normalized := strings.ReplaceAll(raw, "\r\n", "\n")
	normalized = strings.ReplaceAll(normalized, "\r", "\n")
	parts := strings.FieldsFunc(normalized, func(r rune) bool {
		return r == '\n' || r == ','
	})
	for _, part := range parts {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		name, value, ok := strings.Cut(part, ":")
		if !ok {
			return nil, fmt.Errorf("header %q must use Name: Value", part)
		}
		if err := putHeader(out, name, value); err != nil {
			return nil, err
		}
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("headers must be a JSON object or Name: Value pairs")
	}
	return out, nil
}

func putHeader(out map[string]string, name, value string) error {
	name = strings.TrimSpace(name)
	value = strings.TrimSpace(value)
	if name == "" {
		return fmt.Errorf("header name is required")
	}
	if !validHeaderName(name) {
		return fmt.Errorf("invalid header name %q", name)
	}
	if strings.ContainsAny(value, "\r\n") {
		return fmt.Errorf("header %q contains a newline", name)
	}
	switch strings.ToLower(name) {
	case "host", "content-length", "transfer-encoding", "connection":
		return fmt.Errorf("header %q cannot be set", name)
	}
	out[httpCanonicalHeader(name)] = value
	return nil
}

func validHeaderName(name string) bool {
	if name == "" {
		return false
	}
	for i := 0; i < len(name); i++ {
		c := name[i]
		if (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') {
			continue
		}
		switch c {
		case '!', '#', '$', '%', '&', '\'', '*', '+', '-', '.', '^', '_', '`', '|', '~':
			continue
		default:
			return false
		}
	}
	return true
}

func httpCanonicalHeader(name string) string {
	return textproto.CanonicalMIMEHeaderKey(name)
}

func maxTokensFieldFromEnv(fieldKey, flagKey string) (string, error) {
	if v, ok := firstStringEnv(fieldKey); ok {
		switch strings.ToLower(v) {
		case "max_tokens":
			return "max_tokens", nil
		case "max_completion_tokens":
			return "max_completion_tokens", nil
		default:
			return "", fmt.Errorf("%s must be max_tokens or max_completion_tokens, got %q", fieldKey, v)
		}
	}
	if v, ok := firstStringEnv(flagKey); ok {
		switch strings.ToLower(v) {
		case "1", "true", "yes", "on":
			return "max_completion_tokens", nil
		case "0", "false", "no", "off":
			return "max_tokens", nil
		default:
			return "", fmt.Errorf("%s must be a boolean, got %q", flagKey, v)
		}
	}
	return "", nil
}

func ProviderConfigured() bool {
	if strings.TrimSpace(os.Getenv("AGENT_FACTORY_PROVIDER")) != "" {
		return true
	}
	return os.Getenv("OPENAI_API_KEY") != "" ||
		os.Getenv("ANTHROPIC_API_KEY") != "" ||
		os.Getenv("GEMINI_API_KEY") != "" ||
		os.Getenv("GOOGLE_API_KEY") != "" ||
		os.Getenv("XAI_API_KEY") != "" ||
		os.Getenv("OPENAI_COMPATIBLE_BASE_URL") != ""
}
