package providers

import (
	"context"
	"errors"
	"os"
	"strings"
)

// Chain tries providers in order on outage, timeout, 429, or 5xx.
type Chain struct {
	Providers []Provider
}

func (c *Chain) Name() string {
	if c == nil || len(c.Providers) == 0 || c.Providers[0] == nil {
		return "chain"
	}
	return c.Providers[0].Name()
}

func (c *Chain) Model() string {
	if c == nil || len(c.Providers) == 0 {
		return ""
	}
	return ModelOf(c.Providers[0])
}

func (c *Chain) Complete(ctx context.Context, req Request) (Response, error) {
	return c.complete(ctx, req, nil)
}

func (c *Chain) Stream(ctx context.Context, req Request, onToken TokenHandler) (Response, error) {
	return c.complete(ctx, req, onToken)
}

func (c *Chain) complete(ctx context.Context, req Request, onToken TokenHandler) (Response, error) {
	if c == nil || len(c.Providers) == 0 {
		return NewOffline().Complete(ctx, req)
	}
	var last Response
	var lastErr error
	var before Usage
	for i, p := range c.Providers {
		if p == nil {
			continue
		}
		if i > 0 {
			// The override names a model of the first provider.
			req.Model = ""
		}
		resp, err := completeMaybeStream(ctx, p, req, onToken)
		if before != (Usage{}) {
			// A provider that failed can have charged for it.
			resp.Usage = addUsage(before, resp.Usage)
		}
		before = resp.Usage
		if err == nil && !resp.Failed {
			return resp, nil
		}
		last, lastErr = resp, err
		if i == len(c.Providers)-1 || !ShouldFallback(resp, err) {
			return resp, err
		}
		ctx = WithCallReason(ctx, "fallback:"+failureType(resp, err))
	}
	return last, lastErr
}

func failureType(resp Response, err error) string {
	var failed *ProviderError
	if errors.As(err, &failed) {
		return failed.ErrorType()
	}
	if err == nil && resp.Failed {
		return "model_failed"
	}
	return "_OTHER"
}

// ShouldFallback reports whether a secondary gateway should run.
func ShouldFallback(resp Response, err error) bool {
	if err != nil {
		if pe, ok := err.(*ProviderError); ok {
			switch pe.Kind {
			case ErrRate, ErrTimeout, ErrProvider:
				return true
			}
		}
		text := strings.ToLower(err.Error())
		return strings.Contains(text, "429") || strings.Contains(text, "503") ||
			strings.Contains(text, "502") || strings.Contains(text, "timeout") ||
			strings.Contains(text, "unavailable")
	}
	if resp.Failed {
		reason := strings.ToLower(resp.FailureReason)
		return strings.Contains(reason, "unavailable") || strings.Contains(reason, "timeout") ||
			strings.Contains(reason, "429") || strings.Contains(reason, "503")
	}
	return false
}

// FallbackChainFromEnv builds the optional primary->secondary gateway chain.
// AGENT_FACTORY_FALLBACK_CHAIN is a comma-separated list of kind or kind:model.
func FallbackChainFromEnv(primary Provider) Provider {
	raw := strings.TrimSpace(os.Getenv("AGENT_FACTORY_FALLBACK_CHAIN"))
	extras := parseFallbackChain(raw)
	if secondary := FallbackFromEnv(); secondary != nil {
		extras = append(extras, secondary)
	}
	if len(extras) == 0 {
		return primary
	}
	providers := []Provider{}
	if primary != nil {
		providers = append(providers, primary)
	}
	providers = append(providers, extras...)
	if len(providers) == 1 {
		return providers[0]
	}
	return &Chain{Providers: providers}
}

func parseFallbackChain(raw string) []Provider {
	if raw == "" {
		return nil
	}
	var out []Provider
	for _, part := range strings.Split(raw, ",") {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		kind, model, _ := strings.Cut(part, ":")
		kind = strings.TrimSpace(kind)
		model = strings.TrimSpace(model)
		if p := SelectNamed(kind, model, "", "", "fallback"); p != nil {
			out = append(out, p)
		}
	}
	return out
}

// NamedFallback builds one chain hop from domain or env settings.
func NamedFallback(kind, model, baseURL, apiKey string) Provider {
	return SelectNamed(kind, model, baseURL, apiKey, "fallback")
}
