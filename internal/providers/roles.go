package providers

import (
	"context"
	"os"
	"strings"

	"github.com/idristarwala/agent-factory/internal/redact"
)

const (
	RoleWorker   = "worker"
	RoleSteward  = "steward"
	RoleJudge    = "judge"
	RoleArbiter  = "arbiter"
	RoleVerifier = "verifier"
)

// RoleSet holds the default provider and optional per-role overrides.
type RoleSet struct {
	Default  Provider
	Worker   Provider
	Steward  Provider
	Judge    Provider
	Arbiter  Provider
	Verifier Provider
}

func (r RoleSet) For(role string) Provider {
	switch strings.ToLower(role) {
	case RoleWorker:
		if r.Worker != nil {
			return r.Worker
		}
	case RoleSteward, "interpreter":
		if r.Steward != nil {
			return r.Steward
		}
	case RoleJudge, "assessor":
		if r.Judge != nil {
			return r.Judge
		}
	case RoleArbiter:
		if r.Arbiter != nil {
			return r.Arbiter
		}
		if r.Judge != nil {
			return r.Judge
		}
	case RoleVerifier:
		if r.Verifier != nil {
			return r.Verifier
		}
	}
	if r.Default != nil {
		return r.Default
	}
	return NewOffline()
}

func BindRoles(base Provider) RoleSet {
	if base == nil {
		base = SelectFromEnv()
	}
	return RoleSet{
		Default:  base,
		Worker:   selectRole(RoleWorker, base),
		Steward:  selectRole(RoleSteward, base),
		Judge:    selectRole(RoleJudge, base),
		Arbiter:  selectArbiter(selectRole(RoleJudge, base)),
		Verifier: selectRole(RoleVerifier, base),
	}
}

// SelectNamed builds a provider for an explicit kind and model.
func SelectNamed(kind, model, baseURL, apiKey, role string) Provider {
	if kind == "" && model == "" {
		return nil
	}
	if kind == "" {
		kind = "openai-compatible"
	}
	return buildNamed(kind, model, baseURL, apiKey, role)
}

// selectArbiter returns nil when the arbiter has no settings of its own, so the
// judge route is used. A secondary setting alone keeps the judge's model and
// applies only that setting.
func selectArbiter(judge Provider) Provider {
	route := false
	for _, suffix := range []string{"PROVIDER", "MODEL", "BASE_URL", "API_KEY"} {
		if _, ok := firstStringEnv("AGENT_FACTORY_ARBITER_" + suffix); ok {
			route = true
		}
	}
	if route {
		return selectRole(RoleArbiter, judge)
	}
	secondary := false
	for _, suffix := range []string{"MAX_TOKENS", "REASONING_EFFORT", "HEADERS", "MAX_TOKENS_FIELD", "USE_MAX_COMPLETION_TOKENS"} {
		if _, ok := firstStringEnv("AGENT_FACTORY_ARBITER_" + suffix); ok {
			secondary = true
		}
	}
	if !secondary {
		return nil
	}
	if h, ok := judge.(*httpProvider); ok {
		return arbiterKeepingJudge(h)
	}
	return judge
}

// arbiterKeepingJudge copies the judge route and applies only the arbiter's
// secondary settings. The judge's headers stay unless the arbiter sets its own.
func arbiterKeepingJudge(judge *httpProvider) Provider {
	cloned := *judge
	cloned.extraHeaders = copyHeaders(judge.extraHeaders)
	if n, ok, err := firstIntEnv("AGENT_FACTORY_ARBITER_MAX_TOKENS"); err != nil {
		return &configErrorProvider{err: err}
	} else if ok {
		cloned.maxTokens = n
	}
	if v, ok := firstStringEnv("AGENT_FACTORY_ARBITER_REASONING_EFFORT"); ok {
		if err := validateReasoningEffort(v); err != nil {
			return &configErrorProvider{err: err}
		}
		cloned.reasoningEffort = v
	}
	headers, err := headersFromEnv("AGENT_FACTORY_ARBITER_HEADERS")
	if err != nil {
		return &configErrorProvider{err: err}
	}
	if len(headers) > 0 {
		cloned.extraHeaders = mergeHeaders(cloned.extraHeaders, headers)
		for _, value := range headers {
			if strings.TrimSpace(value) != "" {
				redact.Register(value)
			}
		}
	}
	field, err := maxTokensFieldFromEnv("AGENT_FACTORY_ARBITER_MAX_TOKENS_FIELD", "AGENT_FACTORY_ARBITER_USE_MAX_COMPLETION_TOKENS")
	if err != nil {
		return &configErrorProvider{err: err}
	}
	if field != "" {
		cloned.maxTokensField = field
	}
	return &cloned
}

func selectRole(role string, fallback Provider) Provider {
	upper := strings.ToUpper(role)
	providerName, hasProvider := firstStringEnv("AGENT_FACTORY_" + upper + "_PROVIDER")
	model, hasModel := firstStringEnv("AGENT_FACTORY_" + upper + "_MODEL")
	baseURL, hasBase := firstStringEnv("AGENT_FACTORY_" + upper + "_BASE_URL")
	apiKey, hasKey := firstStringEnv("AGENT_FACTORY_" + upper + "_API_KEY")
	_, hasTokens := firstStringEnv("AGENT_FACTORY_" + upper + "_MAX_TOKENS")
	_, hasEffort := firstStringEnv("AGENT_FACTORY_" + upper + "_REASONING_EFFORT")
	_, hasHeaders := firstStringEnv("AGENT_FACTORY_" + upper + "_HEADERS")
	_, hasMaxField := firstStringEnv("AGENT_FACTORY_" + upper + "_MAX_TOKENS_FIELD")
	_, hasMaxCompletion := firstStringEnv("AGENT_FACTORY_" + upper + "_USE_MAX_COMPLETION_TOKENS")
	if !hasProvider && !hasModel && !hasBase && !hasKey && !hasTokens && !hasEffort && !hasHeaders && !hasMaxField && !hasMaxCompletion {
		return fallback
	}
	kind := providerName
	if strings.EqualFold(kind, "offline") {
		return NewOffline()
	}
	if kind == "" {
		kind = inferKind(fallback)
	}
	if kind == "" || strings.EqualFold(kind, "offline") {
		if hasModel || hasBase || hasKey {
			kind = "openai-compatible"
		} else {
			return fallback
		}
	}
	return buildNamed(kind, model, baseURL, apiKey, role)
}

func inferKind(p Provider) string {
	if p == nil {
		return "offline"
	}
	name := strings.ToLower(p.Name())
	switch name {
	case "openai", "anthropic", "gemini", "xai", "openai-compatible", "offline":
		return name
	default:
		return name
	}
}

func buildNamed(kind, model, baseURL, apiKey, role string) Provider {
	kind = strings.ToLower(kind)
	opt, err := optionsForRole(role, kind)
	if err != nil {
		return &configErrorProvider{err: err}
	}
	switch kind {
	case "openai":
		customBase := strings.TrimSpace(baseURL) != ""
		if baseURL == "" {
			baseURL = env("OPENAI_BASE_URL", "https://api.openai.com/v1")
		}
		if apiKey == "" && !customBase {
			apiKey = os.Getenv("OPENAI_API_KEY")
		}
		if model == "" {
			model = env("OPENAI_MODEL", "gpt-6-luna")
		}
		return newHTTP("openai", baseURL, apiKey, model, "openai", opt)
	case "anthropic":
		customBase := strings.TrimSpace(baseURL) != ""
		if baseURL == "" {
			baseURL = env("ANTHROPIC_BASE_URL", "https://api.anthropic.com")
		}
		if apiKey == "" && !customBase {
			apiKey = os.Getenv("ANTHROPIC_API_KEY")
		}
		if model == "" {
			model = env("ANTHROPIC_MODEL", "claude-haiku-5-5")
		}
		return newHTTP("anthropic", baseURL, apiKey, model, "anthropic", opt)
	case "gemini":
		customBase := strings.TrimSpace(baseURL) != ""
		if apiKey == "" && !customBase {
			apiKey = os.Getenv("GEMINI_API_KEY")
			if apiKey == "" {
				apiKey = os.Getenv("GOOGLE_API_KEY")
			}
		}
		if baseURL == "" {
			baseURL = env("GEMINI_BASE_URL", "https://generativelanguage.googleapis.com")
		}
		if model == "" {
			model = env("GEMINI_MODEL", "gemini-3.5-flash-lite")
		}
		return newHTTP("gemini", baseURL, apiKey, model, "gemini", opt)
	case "xai", "grok":
		customBase := strings.TrimSpace(baseURL) != ""
		if baseURL == "" {
			baseURL = env("XAI_BASE_URL", "https://api.x.ai/v1")
		}
		if apiKey == "" && !customBase {
			apiKey = os.Getenv("XAI_API_KEY")
		}
		if model == "" {
			model = env("XAI_MODEL", "grok-4.3")
		}
		return newHTTP("xai", baseURL, apiKey, model, "openai", opt)
	case "openai-compatible":
		customBase := strings.TrimSpace(baseURL) != ""
		if baseURL == "" {
			baseURL = os.Getenv("OPENAI_COMPATIBLE_BASE_URL")
		}
		if apiKey == "" && !customBase {
			apiKey = os.Getenv("OPENAI_COMPATIBLE_API_KEY")
		}
		if model == "" {
			model = env("OPENAI_COMPATIBLE_MODEL", "default")
		}
		return newHTTP("openai-compatible", baseURL, apiKey, model, "openai", opt)
	default:
		return NewOffline()
	}
}

type configErrorProvider struct {
	err error
}

func (c *configErrorProvider) Name() string { return "invalid" }

func (c *configErrorProvider) Complete(_ context.Context, _ Request) (Response, error) {
	return Response{}, &ProviderError{Kind: ErrInvalid, Message: c.err.Error()}
}

// ModelNamer is implemented by providers that expose the model identifier.
type ModelNamer interface {
	Model() string
}

func ModelOf(p Provider) string {
	if p == nil {
		return ""
	}
	if m, ok := p.(ModelNamer); ok {
		return m.Model()
	}
	return p.Name()
}
