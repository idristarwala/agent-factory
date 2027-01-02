package steward

import (
	"encoding/json"
	"fmt"
	"math"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"unicode"

	"github.com/idristarwala/agent-factory/internal/canonical"
	"github.com/idristarwala/agent-factory/internal/images"
	"github.com/idristarwala/agent-factory/internal/learning"
	"github.com/idristarwala/agent-factory/internal/model"
	"github.com/idristarwala/agent-factory/internal/providers"
)

func domainHasFields(d model.Domain) bool {
	return len(d.AnswerFields) > 0
}

func declaredField(d model.Domain, name string) bool {
	for _, spec := range d.AnswerFields {
		if spec.Name == name {
			return true
		}
	}
	return false
}

func emptyValue(v any) bool {
	if v == nil {
		return true
	}
	if s, ok := v.(string); ok {
		return strings.TrimSpace(s) == ""
	}
	return false
}

func validateFieldValue(spec model.AnswerField, value any) error {
	if spec.Required && emptyValue(value) {
		return fmt.Errorf("field %s is required", spec.Name)
	}
	if emptyValue(value) && !spec.Required {
		return nil
	}
	switch strings.ToLower(strings.TrimSpace(spec.Type)) {
	case "number":
		n, ok := numericValue(value)
		if !ok {
			return fmt.Errorf("field %s must be a number", spec.Name)
		}
		if spec.Min != nil && n < *spec.Min {
			return fmt.Errorf("field %s is below min", spec.Name)
		}
		if spec.Max != nil && n > *spec.Max {
			return fmt.Errorf("field %s is above max", spec.Name)
		}
	case "boolean":
		if _, ok := value.(bool); !ok {
			text := strings.ToLower(fmt.Sprint(value))
			if text != "true" && text != "false" {
				return fmt.Errorf("field %s must be a boolean", spec.Name)
			}
		}
	case "enum":
		got := fmt.Sprint(value)
		if !contains(spec.Enum, got) {
			return fmt.Errorf("field %s is not in the allowed set", spec.Name)
		}
	case "list", "array":
		if _, ok := value.([]any); !ok {
			if _, ok := value.([]string); !ok {
				return fmt.Errorf("field %s must be a list", spec.Name)
			}
		}
	}
	if len(spec.Enum) > 0 && spec.Type != "enum" {
		got := fmt.Sprint(value)
		if !contains(spec.Enum, got) {
			return fmt.Errorf("field %s is not in the allowed set", spec.Name)
		}
	}
	if spec.Pattern != "" {
		re, err := regexp.Compile(spec.Pattern)
		if err != nil {
			return fmt.Errorf("field %s has an invalid pattern", spec.Name)
		}
		if !re.MatchString(fmt.Sprint(value)) {
			return fmt.Errorf("field %s does not match the required pattern", spec.Name)
		}
	}
	return nil
}

func numericValue(v any) (float64, bool) {
	switch t := v.(type) {
	case float64:
		return t, true
	case float32:
		return float64(t), true
	case int:
		return float64(t), true
	case int64:
		return float64(t), true
	case json.Number:
		f, err := t.Float64()
		return f, err == nil
	default:
		var f float64
		_, err := fmt.Sscan(fmt.Sprint(v), &f)
		return f, err == nil
	}
}

func answersEqual(a, b any) bool {
	return learning.AnswersEqual(a, b)
}

func asStructuredMap(v any) (map[string]any, bool) {
	switch t := v.(type) {
	case map[string]any:
		return t, true
	default:
		return nil, false
	}
}

func contains(list []string, item string) bool {
	for _, s := range list {
		if s == item {
			return true
		}
	}
	return false
}

func stringSlice(v any) []string {
	switch t := v.(type) {
	case []string:
		return t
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

func asMap(v any) map[string]any {
	if m, ok := v.(map[string]any); ok {
		return m
	}
	return map[string]any{}
}

func anySlice(v any) []any {
	switch t := v.(type) {
	case []any:
		return append([]any{}, t...)
	case []string:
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
	if v == nil {
		return ""
	}
	return strings.TrimSpace(fmt.Sprint(v))
}

func first(v, fallback string) string {
	if v == "" {
		return fallback
	}
	return v
}

func sortedKeys(row map[string]any) []string {
	keys := make([]string, 0, len(row))
	for key := range row {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	return keys
}

func sortedAnyKeys(in map[string][]any) []string {
	keys := make([]string, 0, len(in))
	for key := range in {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	return keys
}

// CaseInput is the short form of a case's evidence. Anything other than present
// evidence says so, because a failed or unknown read is not a missing value.
func CaseInput(item Case) map[string]any {
	out := map[string]any{}
	for _, ev := range item.Evidence {
		if ev.Status == "" || ev.Status == model.EvidencePresent {
			out[ev.Name] = ev.Value
			continue
		}
		state := map[string]any{"evidence_status": ev.Status}
		if ev.Value != nil {
			state["value"] = ev.Value
		}
		out[ev.Name] = state
	}
	if len(out) == 0 {
		return item.Input
	}
	return out
}

func inputKey(item Case) string {
	input := CaseInput(item)
	key, _ := canonical.Hash(input)
	for _, img := range item.Images {
		if _, ok := input[img.Name]; ok {
			continue
		}
		link, _ := canonical.Hash(img.URL)
		key += link
	}
	return key
}

// splitPastCases keeps about a third of the cases away from the steward.
func splitPastCases(cases []Case) (practice, heldOut []Case) {
	return ExtendSplit(nil, nil, cases)
}

// ExtendSplit adds cases to an earlier split under the default rule.
func ExtendSplit(practice, heldOut, cases []Case) ([]Case, []Case) {
	out := split{practice: practice, heldOut: heldOut}.add(cases, SplitRule{})
	return out.practice, out.heldOut
}

// minCasesToHoldBack is how many past cases it takes before any is held back.
const minCasesToHoldBack = 6

func wantHeldOut(total int) int {
	if total < minCasesToHoldBack {
		return 0
	}
	return total / 3
}

// splitByInput is the split for cases without times or entities. Repeated inputs
// share a side, the order of the hashed inputs decides the rest, and a case that
// has a side keeps it. want is how many inputs to hold back, or -1 for a third.
func splitByInput(practice, heldOut, cases []Case, want int) ([]Case, []Case) {
	practice, heldOut = append([]Case{}, practice...), append([]Case{}, heldOut...)
	onPractice, onHeldOut := map[string]bool{}, map[string]bool{}
	seen, distinct := map[string]bool{}, map[string]bool{}
	for _, item := range heldOut {
		onHeldOut[inputKey(item)] = true
		distinct[fmt.Sprint(item.Expected)] = true
	}
	for _, item := range practice {
		onPractice[inputKey(item)] = true
		seen[fmt.Sprint(item.Expected)], distinct[fmt.Sprint(item.Expected)] = true, true
	}
	fresh := map[string][]Case{}
	for _, item := range cases {
		switch key := inputKey(item); {
		case onHeldOut[key]:
			heldOut = append(heldOut, item)
		case onPractice[key]:
			practice = append(practice, item)
			seen[fmt.Sprint(item.Expected)] = true
		default:
			fresh[key] = append(fresh[key], item)
		}
	}
	keys := make([]string, 0, len(fresh))
	for key, group := range fresh {
		keys = append(keys, key)
		distinct[fmt.Sprint(group[0].Expected)] = true
	}
	sort.Strings(keys)
	total := len(onPractice) + len(onHeldOut) + len(keys)
	if want < 0 {
		want = wantHeldOut(total)
	}
	open, held := len(distinct)*2 > total, len(onHeldOut)
	for _, key := range keys {
		answer := fmt.Sprint(fresh[key][0].Expected)
		if !open && !seen[answer] || held >= want {
			seen[answer] = true
			practice = append(practice, fresh[key]...)
			continue
		}
		held++
		heldOut = append(heldOut, fresh[key]...)
	}
	return practice, heldOut
}

func noAnswer(value any) bool {
	text, isText := value.(string)
	return value == nil || isText && strings.TrimSpace(text) == ""
}

// AnswerShape works out what an answer looks like from the answers people gave.
func AnswerShape(cases []Case) ([]string, []model.AnswerField, error) {
	if len(cases) == 0 {
		return nil, nil, nil
	}
	if _, structured := asStructuredMap(cases[0].Expected); structured {
		values := map[string][]any{}
		for _, item := range cases {
			answer, ok := asStructuredMap(item.Expected)
			if !ok {
				return nil, nil, fmt.Errorf("past cases mix single answers with answers that have named fields")
			}
			for key, value := range answer {
				values[key] = append(values[key], value)
			}
		}
		var fields []model.AnswerField
		for _, name := range sortedAnyKeys(values) {
			fields = append(fields, fieldShape(name, values[name], len(cases)))
		}
		return nil, fields, nil
	}
	seen := map[string]bool{}
	var answers []string
	var values []any
	for _, item := range cases {
		values = append(values, item.Expected)
		text := fmt.Sprint(item.Expected)
		if !seen[text] {
			seen[text] = true
			answers = append(answers, text)
		}
	}
	sort.Strings(answers)
	if len(answers) <= 25 && (len(answers) <= 5 || len(answers)*2 <= len(cases)) {
		return answers, nil, nil
	}
	return nil, []model.AnswerField{fieldShape("answer", values, len(cases))}, nil
}

func fieldShape(name string, values []any, cases int) model.AnswerField {
	values = slices.DeleteFunc(slices.Clone(values), noAnswer)
	field := model.AnswerField{Name: name, Type: "string", Required: len(values) == cases}
	numbers, bools := 0, 0
	distinct := map[string]bool{}
	for _, value := range values {
		switch value.(type) {
		case float64, int:
			numbers++
		case bool:
			bools++
		}
		distinct[fmt.Sprint(value)] = true
	}
	switch {
	case len(values) == 0:
	case numbers == len(values):
		field.Type = "number"
	case bools == len(values):
		field.Type = "boolean"
	case len(distinct) <= 25 && len(distinct)*2 <= len(values):
		field.Type = "enum"
		for value := range distinct {
			field.Enum = append(field.Enum, value)
		}
		sort.Strings(field.Enum)
	}
	return field
}

func ruleStatements(rules []model.Lesson) []string {
	var out []string
	for _, rule := range rules {
		out = append(out, rule.Statement)
	}
	return out
}

func aboutTeam(rules []model.Lesson) []model.Lesson {
	var out []model.Lesson
	for _, rule := range rules {
		if rule.About == model.RuleAboutTeam {
			out = append(out, rule)
		}
	}
	return out
}

func newTeamRules(active []model.Lesson, met []string) []model.Lesson {
	var out []model.Lesson
	for _, rule := range aboutTeam(active) {
		if !contains(met, rule.ID) {
			out = append(out, rule)
		}
	}
	return out
}

func domainGovernanceMode(d model.Domain) string {
	if mode := strings.TrimSpace(d.GovernanceMode); mode != "" {
		return mode
	}
	if mode := strings.TrimSpace(d.Memory.GovernanceMode); mode != "" {
		return mode
	}
	return model.GovernanceHybrid
}

func answerFieldDocs(d model.Domain) []map[string]any {
	if len(d.AnswerFields) == 0 {
		return nil
	}
	out := make([]map[string]any, 0, len(d.AnswerFields))
	for _, field := range d.AnswerFields {
		out = append(out, map[string]any{
			"name": field.Name, "type": field.Type, "required": field.Required,
			"description": field.Description, "enum": field.Enum, "pattern": field.Pattern,
			"unordered": field.Unordered,
		})
	}
	return out
}

func canonicalReport(row map[string]any) map[string]any {
	raw, err := canonical.JSON(row)
	if err != nil {
		return row
	}
	var out map[string]any
	if err := json.Unmarshal(raw, &out); err != nil {
		return row
	}
	return out
}

func specialistsFromParsed(parsed map[string]any) []model.SpecialistTemplate {
	raw, ok := parsed["specialists"]
	if !ok {
		return nil
	}
	var out []model.SpecialistTemplate
	for _, item := range anySlice(raw) {
		m, ok := item.(map[string]any)
		if !ok {
			continue
		}
		spec := model.SpecialistTemplate{
			ID: asString(m["id"]), Role: asString(m["role"]), Prompt: asString(m["prompt"]),
			Tools: stringSlice(m["tools"]), ModelTier: asString(m["model_tier"]), Permissions: loweredNames(m["permissions"]), Limits: limitsFromParsed(m["limits"]),
		}
		if spec.ID == "" {
			spec.ID = spec.Role
		}
		if spec.Role == "" {
			spec.Role = spec.ID
		}
		if spec.ID == "" {
			continue
		}
		out = append(out, spec)
	}
	return out
}

func loweredNames(raw any) []string {
	var out []string
	for _, name := range stringSlice(raw) {
		if name = strings.ToLower(strings.TrimSpace(name)); name != "" && !contains(out, name) {
			out = append(out, name)
		}
	}
	return out
}

// limitsFromParsed reads an agent's own limits. It returns nothing when the design
// left them all at zero.
func limitsFromParsed(raw any) *model.SpecialistLimits {
	m, ok := raw.(map[string]any)
	if !ok {
		return nil
	}
	number := func(key string) float64 {
		v, _ := m[key].(float64)
		if n, ok := m[key].(int); ok {
			v = float64(n)
		}
		return v
	}
	// A whole number far outside any limit would not survive the conversion.
	whole := func(key string) int { return int(math.Max(-1, math.Min(number(key), math.MaxInt32))) }
	out := model.SpecialistLimits{
		MaxTurns: whole("max_turns"), MaxTokens: whole("max_tokens"), MaxCostUSD: number("max_cost_usd"), MaxWallTimeSeconds: number("max_wall_time_seconds"),
	}
	if out == (model.SpecialistLimits{}) {
		return nil
	}
	return &out
}

func grantable(names, grants []string) []string {
	var out []string
	for _, name := range names {
		if contains(grants, name) && !contains(out, name) {
			out = append(out, name)
		}
	}
	return out
}

func seriesNumbers(value any) (any, error) {
	text, ok := value.(string)
	if !ok {
		return value, nil
	}
	var parsed []any
	if json.Unmarshal([]byte(text), &parsed) == nil {
		return parsed, nil
	}
	for i, part := range strings.FieldsFunc(text, func(r rune) bool { return r == ',' || r == ';' || r == '|' || unicode.IsSpace(r) }) {
		number, err := strconv.ParseFloat(part, 64)
		if err != nil || math.IsNaN(number) || math.IsInf(number, 0) {
			return nil, fmt.Errorf("item %d is not a number", i+1)
		}
		parsed = append(parsed, number)
	}
	if len(parsed) == 0 {
		return nil, fmt.Errorf("it is empty")
	}
	return parsed, nil
}

func imageFields(cases []Case) []string {
	seen := map[string]any{}
	for _, item := range cases {
		for _, img := range item.Images {
			seen[first(img.Name, "image")] = true
		}
	}
	return sortedKeys(seen)
}

func providerImages(list []model.ImageEvidence) []providers.ImagePart {
	out := make([]providers.ImagePart, 0, len(list))
	for _, img := range list {
		if !images.SafeRenderURL(img.URL) {
			continue
		}
		out = append(out, providers.ImagePart{
			URL: img.URL, MIME: img.MIME, Alt: first(first(img.Alt, img.Caption), first(img.Name, img.ID)),
		})
	}
	return out
}

const toolWebSearch = "web_search"

func decode[T any](raw map[string]any) (T, error) {
	var zero T
	b, err := json.Marshal(raw)
	if err != nil {
		return zero, err
	}
	var out T
	err = json.Unmarshal(b, &out)
	return out, err
}

func (in BuildSwarmInput) limitUSD() float64 {
	return model.Domain{SpendingLimit: in.SpendingLimit, UnlimitedSpending: in.UnlimitedSpending}.LimitUSD()
}

// SetWebSearch records the owner's own choice about web search.
func (in *BuildSwarmInput) SetWebSearch(on *bool) { in.webSearch = on }

// WebSearch is the owner's own choice, or nil when the steward decides.
func (in BuildSwarmInput) WebSearch() *bool { return in.webSearch }

func buildCaller(actorID string) string {
	if actorID == "local" {
		return ""
	}
	return actorID
}

var slugBreak = regexp.MustCompile(`[^a-z0-9]+`)

func SlugID(text string) string {
	slug := strings.Trim(slugBreak.ReplaceAllString(strings.ToLower(text), "-"), "-")
	if len(slug) > 48 {
		slug = strings.Trim(slug[:48], "-")
	}
	return slug
}
