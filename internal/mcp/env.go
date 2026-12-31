package mcp

import (
	"fmt"
	"os"
	"regexp"
	"runtime"
	"sort"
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

// RestrictedChildEnvName reports whether an HTTP-loaded domain may not set
// name in mcp[].env. The check is case-insensitive and covers loader,
// executable-search, shell, and interpreter-startup variables.
func RestrictedChildEnvName(name string) bool {
	switch strings.ToUpper(strings.TrimSpace(name)) {
	case "LD_PRELOAD", "LD_LIBRARY_PATH", "LD_AUDIT",
		"DYLD_INSERT_LIBRARIES", "DYLD_LIBRARY_PATH", "DYLD_FRAMEWORK_PATH",
		"PATH", "PATHEXT", "COMSPEC",
		"NODE_OPTIONS", "PYTHONPATH", "PYTHONSTARTUP", "PYTHONHOME",
		"RUBYOPT", "PERL5OPT", "BASH_ENV", "ENV", "IFS":
		return true
	default:
		return false
	}
}

// ResolveDeclaredEnv turns domain-declared env values into KEY=value pairs.
// A value of ${secret:NAME} is replaced with the named process environment
// variable. Other values are passed through unchanged. When restrict is true,
// secret names must use AGENT_FACTORY_SOURCE_SECRET_* and dangerous child
// environment names are refused. Keys are applied in sorted order.
func ResolveDeclaredEnv(declared map[string]string, restrict bool, lookup func(string) (string, bool)) ([]string, error) {
	if lookup == nil {
		lookup = os.LookupEnv
	}
	if len(declared) == 0 {
		return nil, nil
	}
	keys := make([]string, 0, len(declared))
	for key := range declared {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	out := make([]string, 0, len(declared))
	for _, key := range keys {
		name := strings.TrimSpace(key)
		if !envNamePattern.MatchString(name) {
			return nil, fmt.Errorf("mcp env name %q is invalid", key)
		}
		if restrict && RestrictedChildEnvName(name) {
			return nil, fmt.Errorf("HTTP-loaded MCP env %s is not allowed", name)
		}
		resolved, err := resolveDeclaredValue(name, declared[key], restrict, lookup)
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
		env = dropEnvNames(append([]string{}, os.Environ()...), c.DropEnv)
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

func dropEnvNames(env, drop []string) []string {
	if len(drop) == 0 {
		return env
	}
	deny := map[string]bool{}
	for _, name := range drop {
		name = strings.TrimSpace(name)
		if name == "" {
			continue
		}
		deny[envKey(runtime.GOOS, name)] = true
	}
	out := make([]string, 0, len(env))
	for _, pair := range env {
		name, _, _ := strings.Cut(pair, "=")
		if deny[envKey(runtime.GOOS, name)] {
			continue
		}
		out = append(out, pair)
	}
	return out
}
