package providers

import (
	"fmt"
	"os"
	"strconv"
	"strings"
	"time"
)

const (
	DefaultMaxTokens = 4096
	DefaultTimeout   = 90 * time.Second
	DefaultRetries   = 3
	errorBodyLimit   = 512
)

// Options control one HTTP provider instance.
type Options struct {
	MaxTokens       int
	ReasoningEffort string
	Timeout         time.Duration
	Retries         int
}

func defaultOptions() Options {
	return Options{MaxTokens: DefaultMaxTokens, Timeout: DefaultTimeout, Retries: DefaultRetries}
}

// ValidateEnv rejects invalid provider configuration before a process starts work.
func ValidateEnv() error {
	_, err := loadGlobalOptions()
	return err
}

func loadGlobalOptions() (Options, error) {
	opt := defaultOptions()
	if n, ok, err := firstIntEnv("AGENT_FACTORY_MAX_TOKENS"); err != nil {
		return opt, err
	} else if ok {
		opt.MaxTokens = n
	}
	if v, ok := firstStringEnv("AGENT_FACTORY_REASONING_EFFORT"); ok {
		if err := validateReasoningEffort(v); err != nil {
			return opt, err
		}
		opt.ReasoningEffort = v
	}
	if d, ok, err := firstDurationEnv("AGENT_FACTORY_HTTP_TIMEOUT"); err != nil {
		return opt, err
	} else if ok {
		opt.Timeout = d
	}
	if n, ok, err := firstIntEnv("AGENT_FACTORY_HTTP_RETRIES"); err != nil {
		return opt, err
	} else if ok {
		if n < 0 {
			return opt, fmt.Errorf("AGENT_FACTORY_HTTP_RETRIES must be zero or positive")
		}
		opt.Retries = n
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
	}
	if v, ok := firstStringEnv("AGENT_FACTORY_" + role + "_REASONING_EFFORT"); ok {
		if err := validateReasoningEffort(v); err != nil {
			return opt, err
		}
		opt.ReasoningEffort = v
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
