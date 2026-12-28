package source

import (
	"os"
	"strings"
)

const (
	// SourceSecretEnvPrefix is the only prefix ExpandEnv may read for HTTP/MCP secrets.
	SourceSecretEnvPrefix = "AGENT_FACTORY_SOURCE_SECRET_"
	// SourceDSNEnvPrefix is the only prefix SQL sources may use for dsn_env.
	SourceDSNEnvPrefix = "AGENT_FACTORY_SOURCE_DSN_"
)

// AllowedSecretEnv reports whether name may supply a source or MCP secret.
func AllowedSecretEnv(name string) bool {
	name = strings.TrimSpace(name)
	return strings.HasPrefix(name, SourceSecretEnvPrefix) && len(name) > len(SourceSecretEnvPrefix)
}

// AllowedDSNEnv reports whether name may supply a SQL source DSN.
func AllowedDSNEnv(name string) bool {
	name = strings.TrimSpace(name)
	if name == "DATABASE_URL" || name == "AGENT_FACTORY_DB" {
		return false
	}
	return strings.HasPrefix(name, SourceDSNEnvPrefix) && len(name) > len(SourceDSNEnvPrefix)
}

// AllowedSourceEnv reports whether ExpandEnv may read name from process env.
func AllowedSourceEnv(name string) bool {
	return AllowedSecretEnv(name) || AllowedDSNEnv(name)
}

// ExpandAllowedEnv replaces ${NAME} only when NAME is on the source secret/DSN allowlist.
// Disallowed names become empty so case input cannot smuggle process secrets.
func ExpandAllowedEnv(text string) string {
	if text == "" {
		return ""
	}
	return envPattern.ReplaceAllStringFunc(text, func(match string) string {
		parts := envPattern.FindStringSubmatch(match)
		if len(parts) < 2 {
			return ""
		}
		if !AllowedSourceEnv(parts[1]) {
			return ""
		}
		return os.Getenv(parts[1])
	})
}

// ContainsTemplate reports whether text includes a {{...}} placeholder.
func ContainsTemplate(text string) bool {
	return templatePattern.MatchString(text)
}

// EnvRefs returns ${NAME} identifiers found in text.
func EnvRefs(text string) []string {
	matches := envPattern.FindAllStringSubmatch(text, -1)
	if len(matches) == 0 {
		return nil
	}
	out := make([]string, 0, len(matches))
	seen := map[string]bool{}
	for _, parts := range matches {
		if len(parts) < 2 || seen[parts[1]] {
			continue
		}
		seen[parts[1]] = true
		out = append(out, parts[1])
	}
	return out
}
