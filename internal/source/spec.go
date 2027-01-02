package source

import (
	"fmt"
	"strings"
)

const (
	KindHTTP        = "http"
	KindREST        = "rest"
	KindGraphQL     = "graphql"
	KindSQL         = "sql"
	KindMCP         = "mcp"
	KindMCPResource = "mcp_resource"
	KindMCPPrompt   = "mcp_prompt"
)

// Spec is one declarative evidence source from domain.yaml.
type Spec struct {
	Name           string
	Kind           string
	URL            string
	Method         string
	Headers        map[string]string
	JSONPath       string
	TTLSeconds     float64
	TimeoutSeconds float64
	Query          string
	Variables      map[string]any
	DSNEnv         string
	Args           []string
	Server         string
	Tool           string
	URI            string
	Prompt         string
	Arguments      map[string]any
	Skip           bool
	Schema         map[string]any
	PageSize       int
	MaxRows        int
	MaxBytes       int
	CursorKeys     []string
	OrderBy        []string
	Cursor         string
	Aggregate      bool
}

func ParseSpec(raw map[string]any) (Spec, error) {
	if raw == nil {
		return Spec{}, fmt.Errorf("source is required")
	}
	spec := Spec{
		Name:           strings.TrimSpace(fmt.Sprint(zero(raw["name"]))),
		Kind:           strings.ToLower(strings.TrimSpace(fmt.Sprint(zero(raw["kind"])))),
		URL:            strings.TrimSpace(fmt.Sprint(zero(raw["url"]))),
		Method:         strings.ToUpper(strings.TrimSpace(fmt.Sprint(zero(raw["method"])))),
		JSONPath:       strings.TrimSpace(firstString(raw["jsonpath"], raw["json_path"], raw["path"])),
		Query:          strings.TrimSpace(fmt.Sprint(zero(raw["query"]))),
		DSNEnv:         strings.TrimSpace(firstString(raw["dsn_env"], raw["dsnEnv"])),
		Server:         strings.TrimSpace(firstString(raw["server"], raw["mcp"])),
		Tool:           strings.TrimSpace(fmt.Sprint(zero(raw["tool"]))),
		URI:            strings.TrimSpace(firstString(raw["uri"], raw["resource"])),
		Prompt:         strings.TrimSpace(firstString(raw["prompt"], raw["prompt_name"])),
		Headers:        stringMap(raw["headers"]),
		Variables:      anyMap(raw["variables"]),
		Arguments:      anyMap(raw["arguments"]),
		Args:           stringList(raw["args"]),
		TTLSeconds:     asFloat(raw["ttl_seconds"], raw["ttl"]),
		TimeoutSeconds: asFloat(raw["timeout_seconds"], raw["timeout"]),
		Schema:         anyMap(raw["schema"]),
		PageSize:       asInt(raw["page_size"], raw["pageSize"]),
		MaxRows:        asInt(raw["max_rows"], raw["maxRows"]),
		MaxBytes:       asInt(raw["max_bytes"], raw["maxBytes"]),
		CursorKeys:     stringList(firstNonNil(raw["cursor_keys"], raw["cursorKeys"])),
		OrderBy:        stringList(firstNonNil(raw["order_by"], raw["orderBy"])),
		Cursor:         strings.TrimSpace(fmt.Sprint(zero(raw["cursor"]))),
	}
	if agg, ok := raw["aggregate"].(bool); ok {
		spec.Aggregate = agg
	}
	if skip, ok := raw["skip"].(bool); ok {
		spec.Skip = skip
	}
	if spec.Name == "" {
		return Spec{}, fmt.Errorf("source needs a name")
	}
	if spec.Kind == KindREST {
		spec.Kind = KindHTTP
	}
	if spec.Kind == "" {
		return spec, nil
	}
	switch spec.Kind {
	case KindHTTP, KindGraphQL:
		if spec.URL == "" {
			return Spec{}, fmt.Errorf("source %s: url is required", spec.Name)
		}
		if spec.Kind == KindGraphQL && spec.Query == "" {
			return Spec{}, fmt.Errorf("source %s: graphql query is required", spec.Name)
		}
		if spec.Method == "" {
			if spec.Kind == KindGraphQL {
				spec.Method = "POST"
			} else {
				spec.Method = "GET"
			}
		}
	case KindSQL:
		if spec.Query == "" {
			return Spec{}, fmt.Errorf("source %s: query is required", spec.Name)
		}
		if spec.DSNEnv == "" {
			return Spec{}, fmt.Errorf("source %s: dsn_env is required", spec.Name)
		}
		if !AllowedDSNEnv(spec.DSNEnv) {
			return Spec{}, fmt.Errorf("source %s: dsn_env must use %s* (not DATABASE_URL or AGENT_FACTORY_DB)", spec.Name, SourceDSNEnvPrefix)
		}
		if err := ReadOnlySQL(spec.Query); err != nil {
			return Spec{}, fmt.Errorf("source %s: %w", spec.Name, err)
		}
		if _, err := sqlOrdering(SQLReadOptions{OrderBy: spec.OrderBy, CursorKeys: spec.CursorKeys}); err != nil {
			return Spec{}, fmt.Errorf("source %s: %w", spec.Name, err)
		}
		if strings.TrimSpace(fmt.Sprint(zero(raw["dsn"]))) != "" {
			return Spec{}, fmt.Errorf("source %s: inline dsn is refused; use dsn_env", spec.Name)
		}
	case KindMCP:
		if spec.Server == "" || spec.Tool == "" {
			return Spec{}, fmt.Errorf("source %s: mcp server and tool are required", spec.Name)
		}
	case KindMCPResource:
		if spec.Server == "" || spec.URI == "" {
			return Spec{}, fmt.Errorf("source %s: mcp_resource server and uri are required", spec.Name)
		}
	case KindMCPPrompt:
		if spec.Server == "" || spec.Prompt == "" {
			return Spec{}, fmt.Errorf("source %s: mcp_prompt server and prompt are required", spec.Name)
		}
	default:
		return Spec{}, fmt.Errorf("source %s: unknown kind %q", spec.Name, spec.Kind)
	}
	return spec, nil
}

func ParseAll(raw []map[string]any) ([]Spec, error) {
	out := make([]Spec, 0, len(raw))
	seen := map[string]bool{}
	for _, item := range raw {
		spec, err := ParseSpec(item)
		if err != nil {
			return nil, err
		}
		if seen[spec.Name] {
			return nil, fmt.Errorf("duplicate source name %q", spec.Name)
		}
		seen[spec.Name] = true
		out = append(out, spec)
	}
	return out, nil
}

func HasConnectors(raw []map[string]any) bool {
	for _, item := range raw {
		spec, err := ParseSpec(item)
		if err == nil && spec.Kind != "" && !spec.Skip {
			return true
		}
	}
	return false
}

func (s Spec) Connector() bool {
	return s.Kind != "" && !s.Skip
}

func zero(v any) any {
	if v == nil {
		return ""
	}
	return v
}

func firstString(values ...any) string {
	for _, v := range values {
		s := strings.TrimSpace(fmt.Sprint(zero(v)))
		if s != "" && s != "<nil>" {
			return s
		}
	}
	return ""
}

func stringMap(v any) map[string]string {
	switch t := v.(type) {
	case map[string]string:
		out := map[string]string{}
		for k, val := range t {
			out[k] = val
		}
		return out
	case map[string]any:
		out := map[string]string{}
		for k, val := range t {
			out[k] = fmt.Sprint(val)
		}
		return out
	default:
		return nil
	}
}

func anyMap(v any) map[string]any {
	if m, ok := v.(map[string]any); ok {
		return m
	}
	return nil
}

func stringList(v any) []string {
	switch t := v.(type) {
	case []string:
		return append([]string{}, t...)
	case []any:
		out := make([]string, 0, len(t))
		for _, item := range t {
			out = append(out, fmt.Sprint(item))
		}
		return out
	default:
		return nil
	}
}

func firstNonNil(values ...any) any {
	for _, v := range values {
		if v != nil {
			return v
		}
	}
	return nil
}

func asInt(values ...any) int {
	for _, v := range values {
		switch t := v.(type) {
		case int:
			return t
		case int64:
			return int(t)
		case float64:
			return int(t)
		case float32:
			return int(t)
		}
	}
	return 0
}

func asFloat(values ...any) float64 {
	for _, v := range values {
		switch t := v.(type) {
		case float64:
			return t
		case float32:
			return float64(t)
		case int:
			return float64(t)
		case int64:
			return float64(t)
		}
	}
	return 0
}
