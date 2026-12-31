package mcp

import (
	"fmt"
	"os"
	"regexp"
	"runtime"
	"strings"
)

const sourceSecretEnvPrefix = "AGENT_FACTORY_SOURCE_SECRET_"

var secretRefPattern = regexp.MustCompile(`^\$\{secret:([A-Za-z_][A-Za-z0-9_]*)\}$`)
var envNamePattern = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)

// StdioAllowlist is the host environment names a stdio MCP child may inherit
// when inherit_env is unset. Names are OS-appropriate and exclude secrets.
func StdioAllowlist(goos string) []string {
	if goos == "windows" {
		return []string{
			"PATH", "PATHEXT", "SystemRoot", "WINDIR", "COMSPEC",
			"TEMP", "TMP", "USERPROFILE", "HOME", "HOMEDRIVE", "HOMEPATH",
			"USERNAME", "LANG",
		}
	}
	return []string{
		"PATH", "HOME", "TMPDIR", "TMP", "TEMP",
		"LANG", "LC_ALL", "LC_CTYPE", "USER", "LOGNAME",
	}
}

// ResolveDeclaredEnv turns domain-declared env values into KEY=value pairs.
// A value of ${secret:NAME} is replaced with the named process environment
// variable. Other values are passed through unchanged. When restrict is true,
// secret names must use AGENT_FACTORY_SOURCE_SECRET_*.
func ResolveDeclaredEnv(declared map[string]string, restrict bool, lookup func(string) (string, bool)) ([]string, error) {
	if lookup == nil {
		lookup = os.LookupEnv
	}
	if len(declared) == 0 {
		return nil, nil
	}
	out := make([]string, 0, len(declared))
	for key, value := range declared {
		name := strings.TrimSpace(key)
		if !envNamePattern.MatchString(name) {
			return nil, fmt.Errorf("mcp env name %q is invalid", key)
		}
		resolved, err := resolveDeclaredValue(name, value, restrict, lookup)
		if err != nil {
			return nil, err
		}
		out = append(out, name+"="+resolved)
	}
	return out, nil
}

func resolveDeclaredValue(key, value string, restrict bool, lookup func(string) (string, bool)) (string, error) {
	match := secretRefPattern.FindStringSubmatch(strings.TrimSpace(value))
	if match == nil {
		return value, nil
	}
	secretName := match[1]
	if restrict && !(strings.HasPrefix(secretName, sourceSecretEnvPrefix) && len(secretName) > len(sourceSecretEnvPrefix)) {
		return "", fmt.Errorf("HTTP-loaded MCP env %s must use AGENT_FACTORY_SOURCE_SECRET_*", key)
	}
	got, ok := lookup(secretName)
	if !ok {
		return "", fmt.Errorf("mcp env %s references unset secret %s", key, secretName)
	}
	return got, nil
}

func (c *Client) stdioEnviron() []string {
	var env []string
	if c != nil && c.InheritEnv {
		env = append([]string{}, os.Environ()...)
	} else {
		env = hostAllowlistEnv(runtime.GOOS, os.LookupEnv)
	}
	if c != nil {
		env = overlayEnv(env, c.Env)
		env = overlayEnv(env, c.leaseEnv())
	}
	if env == nil {
		return []string{}
	}
	return env
}

func hostAllowlistEnv(goos string, lookup func(string) (string, bool)) []string {
	if lookup == nil {
		lookup = os.LookupEnv
	}
	names := StdioAllowlist(goos)
	out := make([]string, 0, len(names))
	seen := map[string]bool{}
	for _, name := range names {
		value, ok := lookup(name)
		if !ok {
			continue
		}
		key := envKey(goos, name)
		if seen[key] {
			continue
		}
		seen[key] = true
		out = append(out, name+"="+value)
	}
	return out
}

func (c *Client) leaseEnv() []string {
	if c == nil || c.Broker == nil || strings.TrimSpace(c.LeaseToken) == "" {
		return nil
	}
	out := []string{}
	if url := strings.TrimSpace(c.Broker.URL()); url != "" {
		out = append(out, "AGENT_FACTORY_LEASE_URL="+url)
	}
	out = append(out, "AGENT_FACTORY_LEASE_TOKEN="+c.LeaseToken)
	if provider := strings.TrimSpace(c.LeaseProvider); provider != "" {
		out = append(out, "AGENT_FACTORY_LEASE_PROVIDER="+provider)
	}
	return out
}

func overlayEnv(base, extra []string) []string {
	if len(extra) == 0 {
		if base == nil {
			return []string{}
		}
		return base
	}
	index := map[string]int{}
	out := make([]string, 0, len(base)+len(extra))
	for _, pair := range base {
		name, _, _ := strings.Cut(pair, "=")
		key := envKey(runtime.GOOS, name)
		index[key] = len(out)
		out = append(out, pair)
	}
	for _, pair := range extra {
		name, _, ok := strings.Cut(pair, "=")
		if !ok || strings.TrimSpace(name) == "" {
			continue
		}
		key := envKey(runtime.GOOS, name)
		if i, exists := index[key]; exists {
			out[i] = pair
			continue
		}
		index[key] = len(out)
		out = append(out, pair)
	}
	return out
}

func envKey(goos, name string) string {
	if goos == "windows" {
		return strings.ToUpper(name)
	}
	return name
}
