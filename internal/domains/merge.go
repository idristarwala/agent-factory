package domains

import (
	"encoding/json"
	"fmt"
	"strings"

	"github.com/idristarwala/agent-factory/internal/model"
)

var namedListKeys = map[string][]string{
	"checks":             {"id", "name"},
	"mcp":                {"name"},
	"specialists":        {"id", "role"},
	"triggers":           {"id"},
	"pipeline_links":     {"id", "domain_id"},
	"downstream_domains": {"id", "domain_id"},
	"sources":            {"name"},
	"examples":           {"id", "name"},
	"action_targets":     {"name"},
	"addons":             {"name", "id"},
	"offline_rules":      {"id", "name"},
	"answer_fields":      {"name"},
	"capabilities":       {"id"},
}

var replaceListKeys = map[string]bool{
	"allowed_answers": true,
	"allowed_actions": true,
	"mutating_tools":  true,
	"read_only_tools": true,
}

func mergePacks(base, child *mergedPack) *mergedPack {
	if base == nil {
		return child
	}
	if child == nil {
		return base
	}
	out := &mergedPack{
		Dir:        child.Dir,
		Raw:        mergeManifest(base.Raw, child.Raw),
		Policies:   mergeMaps(base.Policies, child.Policies),
		HashParts:  append(append([]string{}, base.HashParts...), child.HashParts...),
		Provenance: Provenance{Chain: append(append([]ProvenanceLayer{}, base.Provenance.Chain...), child.Provenance.Chain...)},
		Prompts:    map[string][]skillPart{},
	}
	schemaMode := strings.ToLower(strings.TrimSpace(asString(child.Raw["schema_mode"])))
	switch {
	case child.HasSchema && schemaMode == "merge" && base.HasSchema:
		out.Schema = mergeMaps(base.Schema, child.Schema)
		out.HasSchema = true
	case child.HasSchema:
		out.Schema = child.Schema
		out.HasSchema = true
	case base.HasSchema:
		out.Schema = base.Schema
		out.HasSchema = true
	}
	out.SkillParts, out.Skill = composeSkill(base.SkillParts, child.SkillParts, childMode(child))
	roles := map[string]bool{}
	for role := range base.Prompts {
		roles[role] = true
	}
	for role := range child.Prompts {
		roles[role] = true
	}
	for role := range roles {
		parts, _ := composeSkill(base.Prompts[role], child.Prompts[role], childMode(child))
		if len(parts) > 0 {
			out.Prompts[role] = parts
		}
	}
	applyRemovals(out.Raw)
	return out
}

func childMode(child *mergedPack) string {
	if child == nil {
		return "append"
	}
	if mode := strings.ToLower(strings.TrimSpace(asString(child.Raw["skill_mode"]))); mode != "" {
		return mode
	}
	if len(child.SkillParts) > 0 && child.SkillParts[len(child.SkillParts)-1].Mode != "" {
		return child.SkillParts[len(child.SkillParts)-1].Mode
	}
	return "append"
}

func mergeManifest(base, child map[string]any) map[string]any {
	out := cloneMap(base)
	if out == nil {
		out = map[string]any{}
	}
	if child == nil {
		return out
	}
	for key, childVal := range child {
		if key == "extends" {
			out[key] = childVal
			continue
		}
		baseVal, hasBase := out[key]
		if keys, named := namedListKeys[key]; named {
			out[key] = mergeNamedList(asList(baseVal), asList(childVal), keys)
			continue
		}
		if replaceListKeys[key] {
			out[key] = childVal
			continue
		}
		if childMap, ok := asMap(childVal); ok {
			if baseMap, ok := asMap(baseVal); ok && hasBase {
				out[key] = mergeMaps(baseMap, childMap)
				continue
			}
			out[key] = childMap
			continue
		}
		out[key] = childVal
	}
	if remove, ok := child["remove"]; ok {
		out["remove"] = mergeRemove(out["remove"], remove)
	}
	return out
}

func mergeMaps(base, child map[string]any) map[string]any {
	if base == nil && child == nil {
		return nil
	}
	out := cloneMap(base)
	if out == nil {
		out = map[string]any{}
	}
	for key, childVal := range child {
		if childMap, ok := asMap(childVal); ok {
			if baseMap, ok := asMap(out[key]); ok {
				out[key] = mergeMaps(baseMap, childMap)
				continue
			}
		}
		out[key] = childVal
	}
	return out
}

func mergeNamedList(base, child []any, keys []string) []any {
	order := []string{}
	index := map[string]any{}
	anonymous := []any{}
	add := func(item any, overlay bool) {
		m, ok := asMap(item)
		if !ok {
			anonymous = append(anonymous, item)
			return
		}
		id := namedID(m, keys)
		if id == "" {
			anonymous = append(anonymous, m)
			return
		}
		if prev, exists := index[id]; exists && overlay {
			if prevMap, ok := asMap(prev); ok {
				index[id] = mergeMaps(prevMap, m)
				return
			}
		}
		if _, exists := index[id]; !exists {
			order = append(order, id)
		}
		index[id] = m
	}
	for _, item := range base {
		add(item, false)
	}
	for _, item := range child {
		add(item, true)
	}
	out := make([]any, 0, len(order)+len(anonymous))
	for _, id := range order {
		item := index[id]
		if m, ok := asMap(item); ok && isDisabled(m) {
			continue
		}
		out = append(out, item)
	}
	out = append(out, anonymous...)
	return out
}

func namedID(m map[string]any, keys []string) string {
	for _, key := range keys {
		if v := strings.TrimSpace(asString(m[key])); v != "" {
			return v
		}
	}
	return ""
}

func isDisabled(m map[string]any) bool {
	if truthy(m["disabled"]) || truthy(m["remove"]) {
		return true
	}
	return false
}

func applyRemovals(raw map[string]any) {
	remove, ok := asMap(raw["remove"])
	if !ok {
		delete(raw, "remove")
		return
	}
	for key, val := range remove {
		ids := stringList(val)
		if len(ids) == 0 {
			continue
		}
		drop := map[string]bool{}
		for _, id := range ids {
			drop[id] = true
		}
		keys := namedListKeys[key]
		if len(keys) == 0 {
			keys = []string{"id", "name"}
		}
		var kept []any
		for _, item := range asList(raw[key]) {
			m, ok := asMap(item)
			if !ok {
				kept = append(kept, item)
				continue
			}
			if drop[namedID(m, keys)] {
				continue
			}
			kept = append(kept, item)
		}
		raw[key] = kept
	}
	delete(raw, "remove")
}

func mergeRemove(base, child any) any {
	baseMap, _ := asMap(base)
	childMap, ok := asMap(child)
	if !ok {
		return child
	}
	if baseMap == nil {
		return childMap
	}
	out := cloneMap(baseMap)
	for key, val := range childMap {
		out[key] = append(stringList(out[key]), stringList(val)...)
	}
	return out
}

func materialize(merged *mergedPack) (*Domain, error) {
	raw := cloneMap(merged.Raw)
	if raw == nil {
		raw = map[string]any{}
	}
	delete(raw, "extends")
	delete(raw, "remove")
	applyPolicyFile(raw, merged.Policies)
	encoded, err := json.Marshal(raw)
	if err != nil {
		return nil, err
	}
	var d Domain
	if err := json.Unmarshal(encoded, &d); err != nil {
		return nil, fmt.Errorf("merged domain: %w", err)
	}
	FillInvestigationDefaults(&d)
	if d.ID == "" || d.Goal == "" || d.CaseDefinition == "" {
		return nil, fmt.Errorf("domain manifest is missing id, goal, or case_definition")
	}
	if d.HMax <= 0 || d.ExpertTimeLimit <= 0 {
		return nil, fmt.Errorf("harm limit h_max and expert time T must be positive")
	}
	if err := model.CheckSpending(d.SpendingLimit, d.UnlimitedSpending); err != nil {
		return nil, err
	}
	if len(d.AllowedAnswers) == 0 && len(d.AnswerFields) == 0 && !investigationTask(d.PatternVocab.Tasks) {
		return nil, fmt.Errorf("allowed_answers or answer_fields is required")
	}
	if err := validateAnswerFields(d.AnswerFields); err != nil {
		return nil, err
	}
	if err := validateLoadedChecks(&d); err != nil {
		return nil, err
	}
	if err := validatePersonRequired(d.PersonRequired); err != nil {
		return nil, err
	}
	if err := validatePersonRequiredFields(d.PersonRequired, d.AnswerFields); err != nil {
		return nil, err
	}
	if err := validateMCPServers(d.MCP); err != nil {
		return nil, err
	}
	if err := validateWave2(&d); err != nil {
		return nil, err
	}
	if err := validateWave2Ops(&d); err != nil {
		return nil, err
	}
	if err := validatePipelineLinks(&d); err != nil {
		return nil, err
	}
	if err := validateCapabilities(d.Capabilities); err != nil {
		return nil, err
	}
	skill := strings.TrimSpace(merged.Skill)
	if skill == "" {
		return nil, fmt.Errorf("SKILL.md is required")
	}
	d.Skill = merged.Skill
	if merged.HasSchema {
		d.Schema = merged.Schema
	}
	d.RolePrompts = map[string]string{}
	for role, parts := range merged.Prompts {
		d.RolePrompts[role] = joinSkill(parts)
	}
	d.Hash = hashText(strings.Join(merged.HashParts, ":") + ":" + d.Skill)
	if d.Version == "" {
		d.Version = d.Hash[:12]
	}
	prov := merged.Provenance
	prov.SkillSections = skillSections(merged.SkillParts, "")
	for role, parts := range merged.Prompts {
		prov.RolePrompts = append(prov.RolePrompts, skillSections(parts, role)...)
	}
	d.Provenance = &prov
	d.SkillMode = asString(raw["skill_mode"])
	d.SchemaMode = asString(raw["schema_mode"])
	return &d, nil
}

func applyPolicyFile(raw map[string]any, policies map[string]any) {
	if policies == nil {
		return
	}
	if offline, ok := policies["offline_rules"].([]any); ok {
		existing := asList(raw["offline_rules"])
		raw["offline_rules"] = mergeNamedList(existing, offline, namedListKeys["offline_rules"])
	}
	if h, ok := asFloat(policies["h_max"]); ok {
		raw["h_max"] = h
	}
	if b, ok := asFloat(policies["spending_limit"]); ok {
		raw["spending_limit"] = b
	}
	if t, ok := asFloat(policies["expert_time_limit"]); ok {
		raw["expert_time_limit"] = t
	}
	if v, ok := policies["high_risk_requires_two_people"].(bool); ok {
		raw["high_risk_requires_two_people"] = v
	}
}

func asMap(v any) (map[string]any, bool) {
	switch t := v.(type) {
	case map[string]any:
		return t, true
	default:
		return nil, false
	}
}

func asList(v any) []any {
	switch t := v.(type) {
	case []any:
		return t
	case []map[string]any:
		out := make([]any, len(t))
		for i, item := range t {
			out[i] = item
		}
		return out
	default:
		return nil
	}
}

func asString(v any) string {
	switch t := v.(type) {
	case string:
		return t
	case fmt.Stringer:
		return t.String()
	default:
		if v == nil {
			return ""
		}
		return strings.TrimSpace(fmt.Sprint(v))
	}
}

func truthy(v any) bool {
	switch t := v.(type) {
	case bool:
		return t
	case string:
		return strings.EqualFold(t, "true") || t == "1"
	default:
		return false
	}
}

func stringList(v any) []string {
	switch t := v.(type) {
	case []any:
		out := make([]string, 0, len(t))
		for _, item := range t {
			if s := strings.TrimSpace(asString(item)); s != "" {
				out = append(out, s)
			}
		}
		return out
	case []string:
		return t
	case string:
		if strings.TrimSpace(t) == "" {
			return nil
		}
		return []string{strings.TrimSpace(t)}
	default:
		return nil
	}
}
