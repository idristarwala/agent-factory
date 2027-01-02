package target

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"gopkg.in/yaml.v3"
)

const (
	// ConfigEnv names a YAML or JSON file that lists action targets.
	ConfigEnv = "AGENT_FACTORY_TARGETS_CONFIG"
	// HTTPTargetEnv is name=url for one webhook target.
	HTTPTargetEnv = "AGENT_FACTORY_HTTP_TARGET"
	// HTTPTargetURLEnv registers a webhook named "http".
	HTTPTargetURLEnv = "AGENT_FACTORY_HTTP_TARGET_URL"
)

// File is the on-disk action-target configuration.
type File struct {
	Targets []Spec `json:"targets" yaml:"targets"`
}

// Spec describes one configured action target.
type Spec struct {
	Name           string            `json:"name" yaml:"name"`
	Kind           string            `json:"kind" yaml:"kind"`
	URL            string            `json:"url" yaml:"url"`
	StateURL       string            `json:"state_url" yaml:"state_url"`
	LookupURL      string            `json:"lookup_url" yaml:"lookup_url"`
	UndoURL        string            `json:"undo_url" yaml:"undo_url"`
	ReadbackURL    string            `json:"readback_url" yaml:"readback_url"`
	Path           string            `json:"path" yaml:"path"`
	Token          string            `json:"token" yaml:"token"`
	Headers        map[string]string `json:"headers" yaml:"headers"`
	HMACSecret     string            `json:"hmac_secret" yaml:"hmac_secret"`
	HMACSecretEnv  string            `json:"hmac_secret_env" yaml:"hmac_secret_env"`
	MaxRetries     int               `json:"max_retries" yaml:"max_retries"`
	TimeoutSeconds float64           `json:"timeout_seconds" yaml:"timeout_seconds"`
	Transport      string            `json:"transport" yaml:"transport"`
	Command        string            `json:"command" yaml:"command"`
	Args           []string          `json:"args" yaml:"args"`
	Tool           string            `json:"tool" yaml:"tool"`
	StateTool      string            `json:"state_tool" yaml:"state_tool"`
	LookupTool     string            `json:"lookup_tool" yaml:"lookup_tool"`
	UndoTool       string            `json:"undo_tool" yaml:"undo_tool"`
}

// LoadFile reads a YAML or JSON target configuration.
func LoadFile(path string) ([]Spec, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var file File
	if strings.HasSuffix(strings.ToLower(path), ".json") {
		err = json.Unmarshal(raw, &file)
	} else {
		err = yaml.Unmarshal(raw, &file)
	}
	if err != nil {
		return nil, fmt.Errorf("action target config %s: %w", path, err)
	}
	if len(file.Targets) == 0 {
		var specs []Spec
		if strings.HasSuffix(strings.ToLower(path), ".json") {
			_ = json.Unmarshal(raw, &specs)
		} else {
			_ = yaml.Unmarshal(raw, &specs)
		}
		if len(specs) > 0 {
			return specs, nil
		}
	}
	return file.Targets, nil
}

// LoadFromEnv gathers target specs from flags already parsed by the caller,
// environment variables, and the default `.agent-factory/targets.yaml` file.
func LoadFromEnv(configPath string, httpTargets []string) ([]Spec, error) {
	var specs []Spec
	path := strings.TrimSpace(configPath)
	if path == "" {
		path = strings.TrimSpace(os.Getenv(ConfigEnv))
	}
	if path == "" {
		candidate := filepath.Join(".agent-factory", "targets.yaml")
		if _, err := os.Stat(candidate); err == nil {
			path = candidate
		}
	}
	if path != "" {
		loaded, err := LoadFile(path)
		if err != nil {
			return nil, err
		}
		specs = append(specs, loaded...)
	}
	for _, item := range httpTargets {
		spec, err := ParseHTTPFlag(item)
		if err != nil {
			return nil, err
		}
		specs = append(specs, spec)
	}
	if raw := strings.TrimSpace(os.Getenv(HTTPTargetEnv)); raw != "" {
		spec, err := ParseHTTPFlag(raw)
		if err != nil {
			return nil, err
		}
		specs = append(specs, spec)
	}
	if raw := strings.TrimSpace(os.Getenv(HTTPTargetURLEnv)); raw != "" {
		specs = append(specs, Spec{Name: "http", Kind: "http", URL: raw})
	}
	return specs, nil
}

// ParseHTTPFlag parses name=url.
func ParseHTTPFlag(raw string) (Spec, error) {
	name, url, ok := strings.Cut(strings.TrimSpace(raw), "=")
	if !ok || strings.TrimSpace(name) == "" || strings.TrimSpace(url) == "" {
		return Spec{}, fmt.Errorf("HTTP action target must be name=url")
	}
	return Spec{Name: strings.TrimSpace(name), Kind: "http", URL: strings.TrimSpace(url)}, nil
}

// Open constructs a live target from a spec with default options.
func Open(spec Spec) (Target, error) { return OpenWith(spec, Options{}) }

// OpenWith constructs a live target that uses the factory's options.
func OpenWith(spec Spec, opts Options) (Target, error) {
	kind := strings.ToLower(strings.TrimSpace(spec.Kind))
	if kind == "" {
		if spec.Tool != "" || spec.Command != "" || spec.Transport == "stdio" {
			kind = "mcp"
		} else {
			kind = "http"
		}
	}
	switch kind {
	case "http", "webhook":
		secret := spec.HMACSecret
		if secret == "" && spec.HMACSecretEnv != "" {
			secret = strings.TrimSpace(os.Getenv(spec.HMACSecretEnv))
		}
		return NewHTTP(HTTPConfig{
			Name: spec.Name, URL: spec.URL, StateURL: spec.StateURL, LookupURL: spec.LookupURL,
			UndoURL: spec.UndoURL, ReadbackURL: spec.ReadbackURL,
			Token: spec.Token, Headers: spec.Headers, HMACSecret: secret, MaxRetries: spec.MaxRetries,
			TimeoutSeconds: spec.TimeoutSeconds,
		})
	case "file", "local", "mock":
		return NewLocalFile(FileConfig{Name: spec.Name, Path: spec.Path})
	case "mcp":
		return NewMCP(MCPConfig{
			Name: spec.Name, Transport: spec.Transport, Command: spec.Command, Args: spec.Args,
			URL: spec.URL, Tool: spec.Tool, StateTool: spec.StateTool, LookupTool: spec.LookupTool,
			UndoTool: spec.UndoTool, TimeoutSeconds: spec.TimeoutSeconds, Options: opts,
		})
	default:
		return nil, fmt.Errorf("unknown action target kind %q", spec.Kind)
	}
}

// Register opens each spec and registers it with register.
func Register(specs []Spec, register func(name string, t Target)) error {
	return RegisterWith(specs, Options{}, register)
}

// RegisterWith is Register with the factory's options.
func RegisterWith(specs []Spec, opts Options, register func(name string, t Target)) error {
	for _, spec := range specs {
		if strings.TrimSpace(spec.Name) == "" {
			return fmt.Errorf("action target needs a name")
		}
		opened, err := OpenWith(spec, opts)
		if err != nil {
			return err
		}
		register(spec.Name, opened)
	}
	return nil
}
