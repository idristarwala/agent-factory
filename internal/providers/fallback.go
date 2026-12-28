package providers

import (
	"os"
	"strings"
)

// FallbackFromEnv builds the optional secondary worker used after a refusal or provider error.
func FallbackFromEnv() Provider {
	providerName := strings.TrimSpace(os.Getenv("AGENT_FACTORY_FALLBACK_PROVIDER"))
	model := strings.TrimSpace(os.Getenv("AGENT_FACTORY_FALLBACK_MODEL"))
	baseURL := strings.TrimSpace(os.Getenv("AGENT_FACTORY_FALLBACK_BASE_URL"))
	apiKey := strings.TrimSpace(os.Getenv("AGENT_FACTORY_FALLBACK_API_KEY"))
	if providerName == "" && model == "" && baseURL == "" && apiKey == "" {
		return nil
	}
	kind := providerName
	if kind == "" {
		if baseURL != "" || apiKey != "" || model != "" {
			kind = "openai-compatible"
		} else {
			return nil
		}
	}
	if strings.EqualFold(kind, "offline") {
		return NewOffline()
	}
	return buildNamed(kind, model, baseURL, apiKey, "fallback")
}
