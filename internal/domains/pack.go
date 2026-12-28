package domains

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"gopkg.in/yaml.v3"
)

type packFiles struct {
	Dir       string
	Name      string
	Raw       map[string]any
	Domain    *Domain
	Skill     string
	HasSkill  bool
	SkillMode string
	Schema    map[string]any
	HasSchema bool
	Policies  map[string]any
	Prompts   map[string]string
	Hash      string
}

func readPack(dir string) (*packFiles, error) {
	raw, name, err := readManifestMap(dir)
	if err != nil {
		return nil, err
	}
	encoded, err := json.Marshal(raw)
	if err != nil {
		return nil, err
	}
	var d Domain
	if err := json.Unmarshal(encoded, &d); err != nil {
		return nil, fmt.Errorf("%s: %w", name, err)
	}
	pack := &packFiles{Dir: dir, Name: name, Raw: raw, Domain: &d, Prompts: map[string]string{}}
	if mode, ok := raw["skill_mode"].(string); ok {
		pack.SkillMode = strings.ToLower(strings.TrimSpace(mode))
	}
	skillPath := filepath.Join(dir, "SKILL.md")
	if body, err := os.ReadFile(skillPath); err == nil {
		pack.HasSkill = true
		frontMode, text := splitSkillFrontmatter(string(body))
		pack.Skill = text
		if pack.SkillMode == "" {
			pack.SkillMode = frontMode
		}
	}
	schemaPath := filepath.Join(dir, "schema.json")
	if body, err := os.ReadFile(schemaPath); err == nil {
		var schema map[string]any
		if err := json.Unmarshal(body, &schema); err != nil {
			return nil, fmt.Errorf("schema.json: %w", err)
		}
		pack.Schema = schema
		pack.HasSchema = true
	}
	if rules, err := readOptional(dir, "rules.yaml", "rules.json", "policies.yaml", "policies.json"); err == nil && rules != nil {
		pack.Policies = rules
	}
	promptsDir := filepath.Join(dir, "prompts")
	if entries, err := os.ReadDir(promptsDir); err == nil {
		for _, entry := range entries {
			if entry.IsDir() {
				continue
			}
			name := entry.Name()
			if !strings.HasSuffix(strings.ToLower(name), ".md") {
				continue
			}
			body, err := os.ReadFile(filepath.Join(promptsDir, name))
			if err != nil {
				return nil, err
			}
			role := strings.TrimSuffix(name, filepath.Ext(name))
			_, text := splitSkillFrontmatter(string(body))
			pack.Prompts[role] = text
		}
	}
	hash, err := hashDir(dir)
	if err != nil {
		return nil, err
	}
	pack.Hash = hash
	return pack, nil
}

func readManifestMap(dir string) (map[string]any, string, error) {
	for _, name := range []string{"domain.yaml", "domain.yml", "domain.json"} {
		raw, err := os.ReadFile(filepath.Join(dir, name))
		if err != nil {
			continue
		}
		var out map[string]any
		if strings.HasSuffix(name, ".json") {
			err = json.Unmarshal(raw, &out)
		} else {
			err = yaml.Unmarshal(raw, &out)
		}
		if err != nil {
			return nil, name, fmt.Errorf("%s: %w", name, err)
		}
		if out == nil {
			out = map[string]any{}
		}
		return normalizeMap(out), name, nil
	}
	return nil, "", fmt.Errorf("domain.yaml or domain.json is required in %s", dir)
}

func normalizeMap(in map[string]any) map[string]any {
	out := make(map[string]any, len(in))
	for k, v := range in {
		out[k] = normalizeValue(v)
	}
	return out
}

func normalizeValue(v any) any {
	switch t := v.(type) {
	case map[string]any:
		return normalizeMap(t)
	case map[any]any:
		m := make(map[string]any, len(t))
		for k, val := range t {
			m[fmt.Sprint(k)] = normalizeValue(val)
		}
		return m
	case []any:
		out := make([]any, len(t))
		for i, item := range t {
			out[i] = normalizeValue(item)
		}
		return out
	default:
		return v
	}
}

func packToMerged(pack *packFiles, ref string) *mergedPack {
	mode := pack.SkillMode
	if mode == "" {
		mode = "append"
	}
	merged := &mergedPack{
		Dir:       pack.Dir,
		Raw:       cloneMap(pack.Raw),
		Schema:    pack.Schema,
		HasSchema: pack.HasSchema,
		Policies:  cloneMap(pack.Policies),
		HashParts: []string{pack.Hash},
		Prompts:   map[string][]skillPart{},
	}
	if pack.HasSkill {
		merged.SkillParts = []skillPart{{Source: pack.Dir, Ref: ref, Mode: mode, Text: pack.Skill}}
		merged.Skill = pack.Skill
	}
	for role, text := range pack.Prompts {
		merged.Prompts[role] = []skillPart{{Source: pack.Dir, Ref: ref, Mode: mode, Text: text, Role: role}}
	}
	return merged
}

func cloneMap(in map[string]any) map[string]any {
	if in == nil {
		return nil
	}
	raw, _ := json.Marshal(in)
	var out map[string]any
	_ = json.Unmarshal(raw, &out)
	return out
}

func hashText(s string) string {
	sum := sha256.Sum256([]byte(s))
	return hex.EncodeToString(sum[:])
}
