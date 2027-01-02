package lessons

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/idristarwala/agent-factory/internal/checks"
	"github.com/idristarwala/agent-factory/internal/clock"
	"github.com/idristarwala/agent-factory/internal/discovery"
	"github.com/idristarwala/agent-factory/internal/governance"
	"github.com/idristarwala/agent-factory/internal/images"
	"github.com/idristarwala/agent-factory/internal/learning"
	"github.com/idristarwala/agent-factory/internal/model"
	"github.com/idristarwala/agent-factory/internal/predicate"
	"github.com/idristarwala/agent-factory/internal/providers"
	"github.com/idristarwala/agent-factory/internal/runtime"
	"github.com/idristarwala/agent-factory/internal/steward"
	"github.com/idristarwala/agent-factory/internal/store"
	"github.com/idristarwala/agent-factory/internal/target"
)

func decode[T any](raw map[string]any) (T, error) { return store.Decode[T](raw) }

func hasAuthority(person model.Person, domain model.Domain, action string) bool {
	return governance.HasAuthority(person, domain, action)
}

func aboutTeam(rules []model.Lesson) []model.Lesson { return governance.AboutTeam(rules) }
func agentsDecide(d model.Domain) bool {
	return governance.DomainGovernanceMode(d) == model.GovernanceAutonomous
}
func domainGovernanceMode(d model.Domain) string { return governance.DomainGovernanceMode(d) }
func normalizeTrustLadder(cfg model.TrustLadderConfig) model.TrustLadderConfig {
	return governance.NormalizeTrustLadder(cfg)
}
func ruleState(lesson model.Lesson) string { return governance.RuleState(lesson) }
func ruleVerdict(fixed, broken, compared int, helpAlpha float64) string {
	return governance.RuleVerdict(fixed, broken, compared, helpAlpha)
}
func sameRule(a, b model.Lesson) bool { return governance.SameRule(a, b) }
func testsAgainst(rule model.Lesson, d model.Domain, impact model.RuleImpact) string {
	return governance.TestsAgainst(rule, d, impact)
}
func withRules(instructions string, applicable []model.Lesson) string {
	return governance.WithRules(instructions, applicable)
}

func addUsageToProvider(a, b providers.Usage) providers.Usage {
	return runtime.AddUsageToProvider(a, b)
}
func truncatedAnswer(resp providers.Response) bool { return runtime.TruncatedAnswer(resp) }
func truncationRecoveryPrompt() string             { return runtime.TruncationRecoveryPrompt() }
func reasoningObserved(provider providers.Provider, resp providers.Response) bool {
	return runtime.ReasoningObserved(provider, resp)
}
func canonicalReport(row map[string]any) map[string]any { return runtime.CanonicalReport(row) }

func hideCases(practice []steward.Case, hidden []int, from int) []int {
	return steward.HideCases(practice, hidden, from)
}
func paidByBuild(ctx context.Context, provider providers.Provider, kind string) providers.Provider {
	return steward.PaidByBuild(ctx, provider, kind)
}
func usable(cases []steward.Case, checks []model.AnswerCheck) []steward.Case {
	return steward.Usable(cases, checks)
}
func trimMisses(misses []model.SwarmMiss) []model.SwarmMiss {
	if len(misses) > maxStewardMisses {
		return misses[:maxStewardMisses]
	}
	return append([]model.SwarmMiss{}, misses...)
}

const maxStewardMisses = 12
const maxStewardExamples = 60
const ruleAlpha = 0.05
const stewardCalls = steward.StewardCalls

type InlineEvidence = steward.Evidence

type detectedPattern = discovery.Pattern
type DiscoveryQueryPlan = discovery.DiscoveryQueryPlan

func candidateQueryPlan(cand detectedPattern, keys []string) DiscoveryQueryPlan {
	return discovery.CandidateQueryPlan(cand, keys)
}
func planHasQuery(plan DiscoveryQueryPlan) bool { return discovery.PlanHasQuery(plan) }

func usageCostModel(d model.Domain, usage providers.Usage, fallback float64, modelID string) float64 {
	return governance.UsageCostModel(d, usage, fallback, modelID)
}

type InvestigationRequest struct {
	GroupBy  []string
	Measures []string
}

type PatternReviewView struct {
	ID        string
	LessonID  string
	Statement string
	Slice     string
	Status    string
	Untrusted bool
}

type destructiveProposal = governance.DestructiveProposal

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

func asFloat(v any) float64 {
	switch t := v.(type) {
	case float64:
		return t
	case float32:
		return float64(t)
	case int:
		return float64(t)
	case int64:
		return float64(t)
	default:
		return 0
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

func floatMap(v any) map[string][]float64 {
	out := map[string][]float64{}
	switch t := v.(type) {
	case map[string][]float64:
		return t
	case map[string]any:
		for id, raw := range t {
			out[id] = floatSlice(raw)
		}
	}
	return out
}

func floatSlice(v any) []float64 {
	switch t := v.(type) {
	case []float64:
		return append([]float64{}, t...)
	case []any:
		out := make([]float64, 0, len(t))
		for _, item := range t {
			out = append(out, asFloat(item))
		}
		return out
	default:
		return nil
	}
}

func first(v, fallback string) string {
	if v == "" || v == "<nil>" {
		return fallback
	}
	return v
}

func factDocs(facts []model.Evidence) []any {
	var out []any
	for _, fact := range facts {
		if fact.Sensitivity == model.SensitivitySecret {
			continue
		}
		item := map[string]any{
			"id": fact.ID, "name": fact.Name, "status": fact.Status, "value": fact.Value,
			"source": fact.Source, "observed_at": fact.ObservedAt,
		}
		if fact.Untrusted {
			item["untrusted"] = true
		}
		if fact.Truncated || fact.Warning != "" {
			item["truncated"] = fact.Truncated
			item["complete"] = fact.Complete
			item["row_count"] = fact.RowCount
			item["warning"] = fact.Warning
			item["next_cursor"] = fact.NextCursor
		}
		out = append(out, item)
	}
	return out
}

func lessonGuidance(lessons []model.Lesson) []map[string]any {
	out := make([]map[string]any, 0, len(lessons))
	for _, lesson := range lessons {
		item := map[string]any{
			"id":        lesson.ID,
			"statement": lesson.Statement,
			"scope":     lesson.Scope,
			"effect":    lesson.Effect,
		}
		if when, ok := lesson.Scope["when"]; ok && when != nil {
			item["when"] = when
		} else if lesson.Statement != "" {
			item["when"] = lesson.Statement
		}
		out = append(out, item)
	}
	return out
}

func incompleteEvidence(facts []model.Evidence) bool {
	for _, fact := range facts {
		if fact.Status == model.EvidenceFailed || fact.Status == model.EvidenceAbsent || fact.Status == model.EvidenceUnknown {
			return true
		}
	}
	return false
}

func usageFields(u providers.Usage) map[string]any {
	if u.PromptTokens == 0 && u.CompletionTokens == 0 && u.TotalTokens == 0 && u.ReasoningTokens == 0 {
		return nil
	}
	return map[string]any{
		"prompt_tokens":     u.PromptTokens,
		"completion_tokens": u.CompletionTokens,
		"reasoning_tokens":  u.ReasoningTokens,
		"total_tokens":      u.TotalTokens,
	}
}

func asString(v any) string {
	if v == nil {
		return ""
	}
	return strings.TrimSpace(fmt.Sprint(v))
}

func uniqueNonEmpty(in []string) []string {
	seen := map[string]bool{}
	var out []string
	for _, item := range in {
		item = strings.TrimSpace(item)
		if item == "" || seen[item] {
			continue
		}
		seen[item] = true
		out = append(out, item)
	}
	return out
}

func canSubmitFeedback(person model.Person) bool {
	return len(person.Authorities) > 0
}

func speakerAuthority(person model.Person) string {
	return governance.SpeakerAuthority(person)
}

func domainHasFields(d model.Domain) bool {
	return len(d.AnswerFields) > 0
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

func scalarEqual(a, b any) bool {
	if af, aok := numericValue(a); aok {
		if bf, bok := numericValue(b); bok {
			return af == bf
		}
	}
	return fmt.Sprint(a) == fmt.Sprint(b)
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

func parseFieldProposals(d model.Domain, parsed map[string]any, defaultCited []string) ([]model.FieldProposal, map[string]any, error) {
	byName := map[string]model.FieldProposal{}
	if raw, ok := parsed["fields"]; ok {
		for _, m := range fieldDocMaps(raw) {
			name := strings.TrimSpace(fmt.Sprint(m["name"]))
			if name == "" {
				continue
			}
			cited := stringSlice(m["cited_evidence"])
			if cited == nil {
				cited = append([]string{}, defaultCited...)
			}
			byName[name] = model.FieldProposal{
				Name: name, Value: m["value"], Reason: strings.TrimSpace(fmt.Sprint(zeroAny(m["reason"]))),
				CitedEvidence: cited,
			}
		}
	}
	if answerMap, ok := parsed["answer"].(map[string]any); ok {
		for name, value := range answerMap {
			if _, exists := byName[name]; exists {
				continue
			}
			byName[name] = model.FieldProposal{Name: name, Value: value, CitedEvidence: append([]string{}, defaultCited...)}
		}
	}
	out := make([]model.FieldProposal, 0, len(d.AnswerFields))
	values := map[string]any{}
	for _, spec := range d.AnswerFields {
		field, ok := byName[spec.Name]
		if !ok {
			if spec.Required {
				return nil, nil, fmt.Errorf("missing field %s", spec.Name)
			}
			continue
		}
		if err := validateFieldValue(spec, field.Value); err != nil {
			return nil, nil, err
		}
		if field.Reason == "" {
			field.Reason = "proposed " + spec.Name
		}
		out = append(out, field)
		values[spec.Name] = field.Value
	}
	for name := range byName {
		if !declaredField(d, name) {
			return nil, nil, fmt.Errorf("unknown field %s", name)
		}
	}
	return out, values, nil
}

func correctionFields(values map[string]any) []any {
	out := make([]any, 0, len(values))
	for name, value := range values {
		out = append(out, map[string]any{"name": name, "value": value, "reason": "authorized human correction"})
	}
	return out
}

func checkContext(prop model.Proposal, c model.Case, facts []model.Evidence) checks.Context {
	evidence := map[string]any{}
	for _, fact := range facts {
		if fact.Status == model.EvidencePresent && fact.Sensitivity != model.SensitivitySecret {
			evidence[fact.Name] = fact.Value
		}
	}
	input := map[string]any{}
	for k, v := range c.Input {
		input[k] = v
	}
	for k, v := range c.Metadata {
		if _, exists := input[k]; !exists {
			input[k] = v
		}
	}
	predFacts := make([]predicate.Fact, 0, len(facts))
	for _, fact := range facts {
		pf := predicate.Fact{Name: fact.Name, Status: string(fact.Status), Value: fact.Value}
		if fact.Sensitivity == model.SensitivitySecret {
			// A check may ask whether a secret is there, never what it is.
			pf.Secret, pf.Value = true, nil
		}
		predFacts = append(predFacts, pf)
	}
	return checks.Context{Answer: prop.Answer, Fields: fieldMapFromProposal(prop), Input: input, Evidence: evidence, Facts: predFacts}
}

func liveContext() context.Context {
	return context.Background()
}

func applyNumericLessonAdjustments(answer any, lessons []model.Lesson, applied []string) (any, []map[string]any) {
	appliedSet := map[string]bool{}
	for _, id := range applied {
		appliedSet[id] = true
	}
	current := answer
	var traces []map[string]any
	for _, lesson := range lessons {
		if len(appliedSet) > 0 && !appliedSet[lesson.ID] {
			continue
		}
		adjs := learning.ParseNumericAdjustments(lesson.Effect, lesson.Statement)
		if len(adjs) == 0 {
			continue
		}
		next, appliedTraces := learning.ApplyNumericAdjustments(current, adjs)
		for _, trace := range appliedTraces {
			traces = append(traces, map[string]any{
				"lesson_id": lesson.ID, "field": trace.Field, "before": trace.Before, "after": trace.After,
				"applied": trace.Applied, "reason": trace.Reason,
			})
		}
		current = next
	}
	return current, traces
}

func mergeFixedFieldEffect(current, effect any) any {
	fields, ok := effect.(map[string]any)
	if !ok {
		return mergeFieldEffect(current, effect)
	}
	fixed := map[string]any{}
	for k, v := range fields {
		if _, isAdj := learning.ParseAdjustmentWords(fmt.Sprint(v)); isAdj {
			continue
		}
		if m, isMap := v.(map[string]any); isMap {
			if _, ok := m["percent"]; ok {
				continue
			}
			if _, ok := m["multiply"]; ok {
				continue
			}
			if _, ok := m["offset"]; ok {
				continue
			}
		}
		fixed[k] = v
	}
	if len(fixed) == 0 {
		return current
	}
	return mergeFieldEffect(current, fixed)
}

func stampAfter(stamp, cutoff string) bool {
	left, lok := parseStamp(stamp)
	right, rok := parseStamp(cutoff)
	if !lok || !rok {
		return false
	}
	return left.After(right)
}

func lessonNeedsHoldout(lesson model.Lesson) bool {
	return len(lesson.DiscoveryCaseIDs) > 1 || lesson.DiscoveryRunID != "" || lesson.HoldoutSplitID != ""
}

func harmCasesFromReplay(result map[string]any) []learning.HarmCase {
	cases := harmCasesFrom(result)
	replay := asMap(result["replay_cases"])
	for i, item := range cases {
		row := asMap(replay[item.CaseID])
		if row == nil {
			continue
		}
		if mag := asFloat(row["harm_magnitude"]); mag > 0 {
			cases[i].Magnitude = mag
		} else if base, ok := meanReplayScore(row["baseline_scores"]); ok {
			if cand, ok := meanReplayScore(row["candidate_scores"]); ok {
				cases[i].Magnitude = math.Max(0, base-cand)
			}
		}
		if critical, _ := row["critical"].(bool); critical {
			cases[i].Critical = true
		}
	}
	return cases
}

// meanReplayScore averages one case's replay scores. It reports false when a
// score is missing or unreadable, so the case keeps its full harm.
func meanReplayScore(v any) (float64, bool) {
	var scores []any
	switch list := v.(type) {
	case []float64:
		for _, score := range list {
			scores = append(scores, score)
		}
	case []any:
		scores = list
	}
	sum := 0.0
	for _, raw := range scores {
		score, ok := raw.(float64)
		if !ok || math.IsNaN(score) || math.IsInf(score, 0) {
			return 0, false
		}
		sum += score
	}
	return sum / math.Max(1, float64(len(scores))), len(scores) > 0
}

func appendUnique(in []string, v string) []string {
	for _, item := range in {
		if item == v {
			return in
		}
	}
	return append(in, v)
}

func excludedMissingEvidence(items []map[string]any) []map[string]any {
	if len(items) == 0 {
		return nil
	}
	sort.Slice(items, func(i, j int) bool {
		return stringifyID(items[i]["case_id"]) < stringifyID(items[j]["case_id"])
	})
	return items
}

func caseInput(item steward.Case) map[string]any { return steward.CaseInput(item) }

func extendSplit(practice, heldOut, cases []steward.Case) ([]steward.Case, []steward.Case) {
	return steward.ExtendSplit(practice, heldOut, cases)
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

func targetSupportsUndo(tgt target.Target) bool {
	if tgt == nil {
		return false
	}
	if u, ok := tgt.(target.Undoer); ok {
		return u.SupportsUndo()
	}
	return tgt.Capabilities().SupportsUndo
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

func cloneMap(in map[string]any) map[string]any {
	if in == nil {
		return nil
	}
	out := make(map[string]any, len(in))
	for k, v := range in {
		out[k] = v
	}
	return out
}

func fieldMapFromProposal(prop model.Proposal) map[string]any {
	out := map[string]any{}
	for _, field := range prop.Fields {
		out[field.Name] = field.Value
	}
	if len(out) == 0 {
		if m, ok := prop.Answer.(map[string]any); ok {
			for k, v := range m {
				out[k] = v
			}
		}
	}
	return out
}

func declaredField(d model.Domain, name string) bool {
	for _, spec := range d.AnswerFields {
		if spec.Name == name {
			return true
		}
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

func zeroAny(v any) any {
	if v == nil {
		return ""
	}
	return v
}

func fieldDocMaps(raw any) []map[string]any {
	switch t := raw.(type) {
	case []map[string]any:
		return t
	case []any:
		out := make([]map[string]any, 0, len(t))
		for _, item := range t {
			if m, ok := item.(map[string]any); ok {
				out = append(out, m)
			}
		}
		return out
	default:
		return nil
	}
}

func mergeFieldEffect(current, effect any) any {
	base, _ := asStructuredMap(current)
	if base == nil {
		base = map[string]any{}
	} else {
		copied := map[string]any{}
		for k, v := range base {
			copied[k] = v
		}
		base = copied
	}
	switch t := effect.(type) {
	case map[string]any:
		for k, v := range t {
			base[k] = v
		}
	}
	return base
}

func parseStamp(value string) (time.Time, bool) {
	value = strings.TrimSpace(value)
	if value == "" {
		return time.Time{}, false
	}
	if t, err := time.Parse(clock.RFC3339FixedNano, value); err == nil {
		return t, true
	}
	if t, err := time.Parse(time.RFC3339Nano, value); err == nil {
		return t, true
	}
	if t, err := time.Parse(time.RFC3339, value); err == nil {
		return t, true
	}
	return time.Time{}, false
}

func harmCasesFrom(result map[string]any) []learning.HarmCase {
	var out []learning.HarmCase
	for _, id := range stringSlice(result["worse_cases"]) {
		out = append(out, learning.HarmCase{CaseID: id, Magnitude: 1})
	}
	return out
}

func stringifyID(v any) string {
	if s, ok := v.(string); ok {
		return s
	}
	return ""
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
