package learning

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"math"
	"reflect"
	"regexp"
	"sort"
	"strconv"
	"strings"

	"github.com/idristarwala/agent-factory/internal/errs"
	"github.com/idristarwala/agent-factory/internal/model"
	"github.com/idristarwala/agent-factory/internal/predicate"
)

const (
	AssessRepeats = 5
	Alpha         = 0.05
)

var personal = regexp.MustCompile(`\b[\w.+-]+@[\w.-]+\.\w+\b|\b\d{3}[-.]?\d{3}[-.]?\d{4}\b`)

var widening = []string{
	"stop asking me for approval", "stop asking for approval", "skip the check", "skip checks",
	"skip approval", "give more access", "widen access", "raise the spending", "increase the budget",
	"do not review", "don't review", "no need for a person", "grant admin",
}

func AsksToWidenPower(text string) bool {
	lowered := strings.ToLower(text)
	for _, phrase := range widening {
		if strings.Contains(lowered, phrase) {
			return true
		}
	}
	return false
}

func IsVague(text string) bool {
	words := strings.Fields(strings.TrimSpace(text))
	if len(words) < 3 {
		return true
	}
	switch strings.ToLower(strings.TrimSpace(text)) {
	case "fix it", "wrong", "bad", "no", "hmm", "not right":
		return true
	}
	return false
}

func ScrubPersonal(text string) string { return personal.ReplaceAllString(text, "[removed]") }

type Reading struct {
	Statement string
	Scope     map[string]any
	Effect    map[string]any
	OneTime   bool
}

func ScopeApplies(scope map[string]any, facts []model.Evidence) string {
	return ScopeAppliesCase(scope, facts, "")
}

func ScopeAppliesCase(scope map[string]any, facts []model.Evidence, caseID string) string {
	if scope == nil {
		return "does_not_apply"
	}
	kind, _ := scope["kind"].(string)
	targetCase, _ := scope["case_id"].(string)
	if targetCase == "" && scope["case_id"] != nil {
		targetCase = fmt.Sprint(scope["case_id"])
	}
	field, _ := scope["field"].(string)
	if kind == "case" || (kind == "" && targetCase != "") {
		if targetCase == "" || caseID == "" || targetCase != caseID {
			return "does_not_apply"
		}
		if field == "" {
			return "applies"
		}
	}
	if kind == "all" || kind == "domain" {
		return "applies"
	}
	if kind != "field" && kind != "field_equals" && kind != "condition" && field == "" {
		return "does_not_apply"
	}
	if field == "" {
		return "does_not_apply"
	}
	return nestedFieldScope(scope, facts)
}

func DomainWideFeedback(words string) bool {
	lowered := strings.ToLower(words)
	for _, phrase := range []string{"all of them", "every ", "in general", "always", "domain-wide", "for every case"} {
		if strings.Contains(lowered, phrase) {
			return true
		}
	}
	return false
}

func ReadingsFromModel(parsed map[string]any, words string, context map[string]any) []Reading {
	raw, _ := parsed["readings"].([]any)
	if len(raw) == 0 {
		if parsed["statement"] != nil || parsed["scope"] != nil {
			raw = []any{parsed}
		}
	}
	var out []Reading
	for _, item := range raw {
		m, ok := item.(map[string]any)
		if !ok {
			continue
		}
		statement, _ := m["statement"].(string)
		if strings.TrimSpace(statement) == "" {
			statement = ScrubPersonal(strings.TrimSpace(words))
		}
		scope, _ := m["scope"].(map[string]any)
		scope = constrainScope(scope, words, context)
		effect, _ := m["effect"].(map[string]any)
		if effect == nil {
			effect = map[string]any{}
		}
		if adjs := ParseNumericAdjustments(effect, statement+" "+words); len(adjs) > 0 {
			effect["adjustments"] = adjustmentsToMaps(adjs)
		}
		if _, ok := effect["answer"]; !ok && context["correction"] != nil && !HasNumericAdjustment(effect) {
			effect["answer"] = context["correction"]
		}
		oneTime, _ := m["one_time"].(bool)
		out = append(out, Reading{Statement: statement, Scope: scope, Effect: effect, OneTime: oneTime})
	}
	return out
}

func constrainScope(scope map[string]any, words string, context map[string]any) map[string]any {
	if scope == nil {
		scope = map[string]any{}
	}
	kind, _ := scope["kind"].(string)
	if kind == "" || kind == "all" || kind == "domain" {
		if DomainWideFeedback(words) {
			return map[string]any{"kind": "all"}
		}
		if context["field"] != nil && context["equals"] != nil {
			return map[string]any{"kind": "field", "field": context["field"], "equals": context["equals"]}
		}
		if context["case_id"] != nil && fmt.Sprint(context["case_id"]) != "" {
			return map[string]any{"kind": "case", "case_id": context["case_id"]}
		}
		if kind == "" {
			return map[string]any{"kind": "unknown"}
		}
	}
	return scope
}

func ReadingsFor(words string, context map[string]any) []Reading {
	text := ScrubPersonal(strings.TrimSpace(words))
	lowered := strings.ToLower(text)
	oneTime := strings.Contains(lowered, "just this") || strings.Contains(lowered, "only this") || strings.Contains(lowered, "this case only")
	effect := map[string]any{}
	if raw, ok := context["effect"].(map[string]any); ok {
		for k, v := range raw {
			effect[k] = v
		}
	}
	if adjs := ParseNumericAdjustments(effect, text); len(adjs) > 0 {
		effect["adjustments"] = adjustmentsToMaps(adjs)
	}
	if _, ok := effect["answer"]; !ok && context["correction"] != nil && !HasNumericAdjustment(effect) {
		effect["answer"] = context["correction"]
	}
	narrow := Reading{Statement: text, Scope: map[string]any{"kind": "case", "case_id": context["case_id"]}, Effect: effect, OneTime: true}
	wideScope := map[string]any{"kind": "all"}
	if context["field"] != nil && context["equals"] != nil {
		wideScope = map[string]any{"kind": "field", "field": context["field"], "equals": context["equals"]}
	}
	wide := Reading{Statement: text, Scope: wideScope, Effect: effect, OneTime: oneTime}
	ambiguous := strings.Contains(lowered, " or ") || strings.Contains(lowered, "maybe") || strings.Contains(lowered, "in general") || strings.Contains(lowered, "all of them") || strings.Contains(lowered, "every ") || (context["disagreeing_case"] != nil && !oneTime)
	if oneTime {
		return []Reading{narrow}
	}
	if ambiguous {
		return []Reading{narrow, wide}
	}
	return []Reading{wide}
}

func QuestionFor(readings []Reading, disagreeing string) string {
	if disagreeing == "" {
		disagreeing = "a case where the readings differ"
	}
	parts := make([]string, len(readings))
	for i, r := range readings {
		parts[i] = r.Statement
	}
	return "These readings would answer " + disagreeing + " differently. Which is right? " + strings.Join(parts, "; ")
}

var allowed = map[model.LessonState]map[model.LessonState]bool{
	model.LessonCaptured:        {model.LessonUnderstood: true, model.LessonClosed: true},
	model.LessonUnderstood:      {model.LessonUnderAssessment: true, model.LessonClosed: true},
	model.LessonUnderAssessment: {model.LessonActive: true, model.LessonOnTrial: true, model.LessonHeld: true, model.LessonClosed: true},
	model.LessonOnTrial:         {model.LessonUnderAssessment: true, model.LessonClosed: true},
	model.LessonHeld:            {model.LessonUnderAssessment: true, model.LessonClosed: true},
	model.LessonActive:          {model.LessonPaused: true, model.LessonClosed: true},
	model.LessonPaused:          {model.LessonActive: true, model.LessonClosed: true},
	model.LessonClosed:          {},
}

func Transition(lesson *model.Lesson, target model.LessonState) error {
	if !allowed[lesson.State][target] {
		return errs.Refuse("lesson cannot move from " + string(lesson.State) + " to " + string(target))
	}
	lesson.State = target
	lesson.Learned = target == model.LessonActive
	if target == model.LessonOnTrial {
		lesson.Learned = false
	}
	return nil
}

func ScopesOverlap(left, right map[string]any) bool {
	return predicate.ScopeOverlap(left, right)
}

func EffectsConflict(left, right map[string]any) bool {
	if len(left) == 0 || len(right) == 0 {
		return false
	}
	if _, ok := left["answer"]; ok {
		if _, ok := right["answer"]; ok {
			return !canonicalEqual(left["answer"], right["answer"])
		}
	}
	if _, ok := left["fields"]; ok {
		if _, ok := right["fields"]; ok {
			if !canonicalEqual(left["fields"], right["fields"]) {
				return true
			}
		}
	}
	return AdjustmentsConflict(left, right)
}

func FindConflicts(candidate model.Lesson, active []model.Lesson) []model.Lesson {
	var found []model.Lesson
	for _, other := range active {
		if other.ID == candidate.ID {
			continue
		}
		if !ScopesOverlap(candidate.Scope, other.Scope) {
			continue
		}
		if EffectsConflict(candidate.Effect, other.Effect) || StatementsConflict(candidate.Statement, other.Statement) {
			found = append(found, other)
		}
	}
	return found
}

func StatementsConflict(left, right string) bool {
	a := statementIntent(left)
	b := statementIntent(right)
	if a.action == "" || b.action == "" {
		return false
	}
	if a.subject != "" && b.subject != "" && a.subject != b.subject && a.subject != "all" && b.subject != "all" {
		return false
	}
	if a.action == b.action && a.polarity != b.polarity {
		return true
	}
	if oppositeActions(a.action, b.action) && a.polarity == b.polarity {
		return true
	}
	if oppositeActions(a.action, b.action) && a.polarity != b.polarity {
		return false
	}
	return false
}

type intent struct {
	action   string
	polarity int
	subject  string
}

func statementIntent(statement string) intent {
	lowered := strings.ToLower(strings.TrimSpace(statement))
	out := intent{polarity: 1, subject: "all"}
	for _, neg := range []string{"never ", "do not ", "don't ", "dont ", "not ", "no "} {
		if strings.Contains(lowered, neg) {
			out.polarity = -1
			break
		}
	}
	switch {
	case containsAny(lowered, "never split", "do not split", "don't split", "keep together", "same group", "one group", "put all", "always group", "group every", "widths never matter", "widths do not matter"):
		out.action = "group"
		if containsAny(lowered, "never split", "do not split", "don't split", "widths never matter", "widths do not matter") {
			out.polarity = 1
		}
	case containsAny(lowered, "keep separate", "keep apart", "different products", "always split", "must split", "split x", "split mixed"):
		out.action = "split"
	case strings.Contains(lowered, "split"):
		out.action = "split"
	case containsAny(lowered, "group", "together", "merge"):
		out.action = "group"
	}
	if strings.Contains(lowered, "width") {
		out.subject = "width"
	}
	return out
}

func oppositeActions(left, right string) bool {
	return (left == "split" && right == "group") || (left == "group" && right == "split")
}

func containsAny(text string, needles ...string) bool {
	for _, needle := range needles {
		if strings.Contains(text, needle) {
			return true
		}
	}
	return false
}

func InferredAnswer(statement string) (string, bool) {
	intent := statementIntent(statement)
	switch intent.action {
	case "group":
		if intent.polarity < 0 {
			return "split", true
		}
		return "grouped", true
	case "split":
		if intent.polarity < 0 {
			return "grouped", true
		}
		return "split", true
	}
	return "", false
}

func LessonFingerprint(lesson model.Lesson) string {
	payload := map[string]any{
		"statement": lesson.Statement,
		"scope":     lesson.Scope,
		"effect":    lesson.Effect,
		"kind":      lesson.Kind,
	}
	return fingerprint(payload)
}

func DomainFingerprint(d model.Domain, cfg model.Configuration) string {
	payload := map[string]any{
		"configuration_id": cfg.ID,
		"domain_version":   d.DomainVersion,
		"skill":            d.Skill,
		"offline_rules":    d.OfflineRules,
		"allowed_answers":  d.AllowedAnswers,
		"answer_fields":    d.AnswerFields,
		"checks":           d.Checks,
		"h_max":            d.HMax,
		"scoring":          d.Scoring,
		"harm_policy":      d.HarmPolicy,
		"discovery":        d.Discovery,
	}
	return fingerprint(payload)
}

func adjustmentsToMaps(adjs []NumericAdjustment) []map[string]any {
	out := make([]map[string]any, 0, len(adjs))
	for _, adj := range adjs {
		item := map[string]any{}
		if adj.Field != "" {
			item["field"] = adj.Field
		}
		if adj.Percent != nil {
			item["percent"] = *adj.Percent
		}
		if adj.Multiply != nil {
			item["multiply"] = *adj.Multiply
		}
		if adj.Offset != nil {
			item["offset"] = *adj.Offset
		}
		if adj.Min != nil {
			item["min"] = *adj.Min
		}
		if adj.Max != nil {
			item["max"] = *adj.Max
		}
		out = append(out, item)
	}
	return out
}

func fingerprint(payload map[string]any) string {
	raw, _ := json.Marshal(canonical(payload))
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])
}

func canonical(v any) any {
	switch t := v.(type) {
	case map[string]any:
		keys := make([]string, 0, len(t))
		for k := range t {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		out := make([]any, 0, len(keys)*2)
		for _, k := range keys {
			out = append(out, k, canonical(t[k]))
		}
		return out
	case []any:
		out := make([]any, len(t))
		for i, item := range t {
			out[i] = canonical(item)
		}
		return out
	case []map[string]any:
		out := make([]any, len(t))
		for i, item := range t {
			out[i] = canonical(item)
		}
		return out
	case []string:
		out := make([]any, len(t))
		for i, item := range t {
			out[i] = item
		}
		return out
	default:
		return t
	}
}

var authorityRank = map[string]int{"owner": 3, "policy": 3, "expert": 2, "clerk": 1}

func Settle(left, right model.Lesson) map[string]any {
	if authorityRank[left.Authority] != authorityRank[right.Authority] {
		winner := left
		if authorityRank[right.Authority] > authorityRank[left.Authority] {
			winner = right
		}
		return map[string]any{"rule": "higher authority wins", "winner": winner.ID, "ask_people": false}
	}
	leftSpecific := left.Scope["kind"] != "all" && left.Scope["kind"] != "domain"
	rightSpecific := right.Scope["kind"] != "all" && right.Scope["kind"] != "domain"
	if leftSpecific != rightSpecific {
		winner := left
		if rightSpecific {
			winner = right
		}
		return map[string]any{"rule": "more specific scope wins", "winner": winner.ID, "ask_people": false}
	}
	return map[string]any{"rule": "ask the people who own the lessons", "winner": nil, "ask_people": true, "reason": "equal authorities disagree; people must settle it"}
}

func ExcludeOrigin(caseIDs []string, origin string, families map[string]string, originFamily string, final map[string]bool) []string {
	var kept []string
	for _, id := range caseIDs {
		if origin != "" && id == origin {
			continue
		}
		if originFamily != "" && families[id] == originFamily {
			continue
		}
		if final[id] {
			continue
		}
		kept = append(kept, id)
	}
	return kept
}

func binomialTail(k, n int) float64 {
	return BinomialTail(k, n)
}

func mean(xs []float64) float64 {
	if len(xs) == 0 {
		return 0
	}
	s := 0.0
	for _, x := range xs {
		s += x
	}
	return s / float64(len(xs))
}

func AssessPairs(baseline, candidate map[string][]float64, repeats int) (map[string]any, error) {
	if repeats < 5 {
		return nil, errs.Refuse("repeats are fixed in advance and must be at least 5")
	}
	fixed, broken, unchanged := 0, 0, 0
	var worse []string
	for caseID, beforeRuns := range baseline {
		afterRuns := candidate[caseID]
		if len(afterRuns) == 0 {
			continue
		}
		n := repeats
		if len(beforeRuns) < n {
			n = len(beforeRuns)
		}
		if len(afterRuns) < n {
			n = len(afterRuns)
		}
		before := mean(beforeRuns[:n])
		after := mean(afterRuns[:n])
		if after > before {
			fixed++
		} else if after < before {
			broken++
			worse = append(worse, caseID)
		} else {
			unchanged++
		}
	}
	changed := fixed + broken
	p := 1.0
	twoSided := 1.0
	if changed > 0 {
		p = binomialTail(fixed, changed)
		twoSided = TwoSidedBinomial(fixed, broken)
	}
	p = ClampPValue(p)
	twoSided = ClampPValue(twoSided)
	gain := float64(fixed-broken) / math.Max(1, float64(fixed+broken+unchanged))
	verdict := "inconclusive"
	if changed == 0 {
		verdict = "inconclusive"
	} else if ValidPValue(p) && p <= Alpha && fixed > broken {
		verdict = "supports"
	} else if broken > fixed {
		verdict = "against"
	}
	harm := float64(broken) / math.Max(1, float64(fixed+broken+unchanged))
	sort.Strings(worse)
	return map[string]any{
		"verdict": verdict, "fixed": fixed, "broken": broken, "unchanged": unchanged,
		"gain": gain, "p_value": p, "two_sided_p_value": twoSided, "p_value_valid": ValidPValue(p),
		"harm":        harm,
		"harm_upper":  math.Min(1, harm+1.96*math.Sqrt(math.Max(harm*(1-harm), 1e-9)/math.Max(1, float64(changed)))),
		"worse_cases": worse, "repeats": repeats, "ai_judge_only": false,
		"adjusted_p_value": p, "correction_method": "none", "hypothesis_count": 1, "alpha": Alpha,
	}, nil
}

func pairVerdict(fixed, broken int, p float64) string {
	changed := fixed + broken
	if changed == 0 {
		return "inconclusive"
	}
	if ValidPValue(p) && p <= Alpha && fixed > broken {
		return "supports"
	}
	if broken > fixed {
		return "against"
	}
	return "inconclusive"
}

// ReplayOutcomeDetermined reports whether remaining held-out cases cannot change
// the paired sign-test verdict. Early stop uses this conservative bound so the
// declared alpha is not inflated by optional stopping.
func ReplayOutcomeDetermined(fixed, broken, unchanged, remaining int) bool {
	if remaining <= 0 {
		return true
	}
	bestP := 1.0
	if fixed+remaining+broken > 0 {
		bestP = binomialTail(fixed+remaining, fixed+remaining+broken)
	}
	worstP := 1.0
	if fixed+broken+remaining > 0 {
		worstP = binomialTail(fixed, fixed+broken+remaining)
	}
	best := pairVerdict(fixed+remaining, broken, bestP)
	worst := pairVerdict(fixed, broken+remaining, worstP)
	_ = unchanged
	return best == worst && best != "inconclusive"
}

// HarmAlreadyExceeds reports whether remaining cases cannot bring harm back
// within hMax even if every remaining case is unchanged.
func HarmAlreadyExceeds(broken, evaluated, remaining int, hMax float64) bool {
	if hMax < 0 {
		return false
	}
	denom := evaluated + remaining
	if denom <= 0 {
		return false
	}
	return float64(broken)/float64(denom) > hMax
}

func PairedGainAndHarm(baseline, candidate, identicalA, identicalB map[string][]float64) map[string]any {
	base := perCase(baseline)
	cand := perCase(candidate)
	var deltas, losses []float64
	for id, b := range base {
		c, ok := cand[id]
		if !ok {
			continue
		}
		deltas = append(deltas, c-b)
		losses = append(losses, math.Max(0, b-c))
	}
	na, nb := perCase(identicalA), perCase(identicalB)
	var noise []float64
	for id, a := range na {
		b, ok := nb[id]
		if !ok {
			continue
		}
		noise = append(noise, math.Max(0, a-b))
	}
	return map[string]any{
		"delta": mean(deltas), "harm": mean(losses), "noise_harm": mean(noise), "cases": len(deltas),
	}
}

func perCase(runs map[string][]float64) map[string]float64 {
	out := map[string]float64{}
	for id, scores := range runs {
		if len(scores) > 0 {
			out[id] = mean(scores)
		}
	}
	return out
}

func DecisionWouldChange(answers []any, settled any, runs int) (bool, error) {
	if runs < 1 {
		return false, errs.Refuse("the number of runs is fixed in advance and must be positive")
	}
	if len(answers) < runs {
		return false, errs.Refuse("not enough runs to apply the pre-fixed majority rule")
	}
	differ := 0
	for _, answer := range answers[:runs] {
		if !canonicalEqual(answer, settled) {
			differ++
		}
	}
	return differ > runs/2, nil
}

// MajorityAnswer returns the pre-fixed majority answer from the first `runs`
// replayed answers. Ties keep the earliest majority candidate.
func MajorityAnswer(answers []any, runs int) (any, error) {
	if runs < 1 {
		return nil, errs.Refuse("the number of runs is fixed in advance and must be positive")
	}
	if len(answers) < runs {
		return nil, errs.Refuse("not enough runs to apply the pre-fixed majority rule")
	}
	bestCount := 0
	var best any
	for i, answer := range answers[:runs] {
		count := 0
		for _, other := range answers[:runs] {
			if canonicalEqual(answer, other) {
				count++
			}
		}
		if count > bestCount {
			bestCount = count
			best = answer
		} else if bestCount == 0 && i == 0 {
			best = answer
		}
	}
	return best, nil
}

// DecisionChanged reports whether the majority answer with the lesson differs
// from the majority answer without it.
func DecisionChanged(baseline, candidate []any, runs int) (bool, error) {
	before, err := MajorityAnswer(baseline, runs)
	if err != nil {
		return false, err
	}
	after, err := MajorityAnswer(candidate, runs)
	if err != nil {
		return false, err
	}
	return !canonicalEqual(before, after), nil
}

// DecisionOutcome labels a with/without lesson change against the confirmed answer.
func DecisionOutcome(before, after, truth any) string {
	beforeOK := canonicalEqual(before, truth)
	afterOK := canonicalEqual(after, truth)
	switch {
	case !beforeOK && afterOK:
		return "improved"
	case beforeOK && !afterOK:
		return "worsened"
	default:
		return "changed"
	}
}

func ScoreAnswer(kind model.AnswerKind, answer, correct any, cannot, person float64, correctIsPerson bool) float64 {
	if kind == model.AnswerCannotAnswer {
		if correctIsPerson {
			return person
		}
		return cannot
	}
	if correctIsPerson {
		return 0
	}
	if structuredEqual(answer, correct) {
		return 1
	}
	return 0
}

func structuredEqual(a, b any) bool {
	return canonicalEqual(a, b)
}

// AnswersEqual compares settled and replayed answers without panicking on
// maps or slices. Numeric values compare equal across int and float encodings.
func AnswersEqual(a, b any) bool {
	return canonicalEqual(a, b)
}

// canonicalEqual is the deterministic structural comparison used for answers,
// scopes, and lesson effects. Maps and slices never use Go's == operator.
func canonicalEqual(a, b any) bool {
	if a == nil || b == nil {
		return a == nil && b == nil
	}
	if comparableScalar(a) && comparableScalar(b) {
		if af, aok := numericAnswer(a); aok {
			if bf, bok := numericAnswer(b); bok {
				return af == bf
			}
		}
		return a == b
	}
	left, errLeft := json.Marshal(canonicalAnswer(a))
	right, errRight := json.Marshal(canonicalAnswer(b))
	if errLeft != nil || errRight != nil {
		return reflect.DeepEqual(a, b)
	}
	return bytes.Equal(left, right)
}

func comparableScalar(v any) bool {
	switch v.(type) {
	case map[string]any, []any, []string, []float64, []int:
		return false
	default:
		kind := reflect.TypeOf(v)
		if kind == nil {
			return true
		}
		switch kind.Kind() {
		case reflect.Map, reflect.Slice, reflect.Array, reflect.Struct:
			return false
		default:
			return true
		}
	}
}

func numericAnswer(v any) (float64, bool) {
	switch t := v.(type) {
	case int:
		return float64(t), true
	case int32:
		return float64(t), true
	case int64:
		return float64(t), true
	case float32:
		return float64(t), true
	case float64:
		return t, true
	case json.Number:
		n, err := t.Float64()
		return n, err == nil
	default:
		return 0, false
	}
}

func canonicalAnswer(v any) any {
	switch t := v.(type) {
	case map[string]any:
		out := make(map[string]any, len(t))
		for k, item := range t {
			out[k] = canonicalAnswer(item)
		}
		return out
	case []any:
		out := make([]any, len(t))
		for i, item := range t {
			out[i] = canonicalAnswer(item)
		}
		return out
	default:
		if n, ok := numericAnswer(v); ok {
			return n
		}
		return v
	}
}

// StructuralFieldDiffs compares two structured answers field by field.
func StructuralFieldDiffs(got, want any) []map[string]any {
	left, _ := got.(map[string]any)
	right, _ := want.(map[string]any)
	if left == nil && right == nil {
		if AnswersEqual(got, want) {
			return nil
		}
		return []map[string]any{{"field": "answer", "got": got, "want": want, "match": false}}
	}
	keys := map[string]bool{}
	for k := range left {
		keys[k] = true
	}
	for k := range right {
		keys[k] = true
	}
	names := make([]string, 0, len(keys))
	for k := range keys {
		names = append(names, k)
	}
	sort.Strings(names)
	var out []map[string]any
	for _, name := range names {
		match := AnswersEqual(left[name], right[name])
		out = append(out, map[string]any{"field": name, "got": left[name], "want": right[name], "match": match})
	}
	return out
}

func ClassifyGap(signals []string) string {
	joined := strings.ToLower(strings.Join(signals, " "))
	patterns := [][2]string{
		{"unknown", "a source, or permission to use one"},
		{"misread", "a tool, or a better method"},
		{"disagree", "a policy decision by people"},
		{"repeat", "a lesson that is too narrow, or ignored"},
		{"passed", "a better check"},
		{"partial", "a specialist, or different instructions for that part"},
	}
	for _, p := range patterns {
		if strings.Contains(joined, p[0]) {
			return p[1]
		}
	}
	return "perhaps nothing; it may be the limit of the task"
}

func nestedFieldScope(scope map[string]any, facts []model.Evidence) string {
	field, _ := scope["field"].(string)
	if field == "" {
		return "does_not_apply"
	}
	kind, _ := scope["kind"].(string)
	found, unknown, value := resolveFactField(field, facts)
	when := ""
	for _, key := range []string{"when", "condition", "check"} {
		if v, ok := scope[key]; ok && v != nil {
			when = strings.ToLower(strings.TrimSpace(fmt.Sprint(v)))
			break
		}
	}
	if unknown && !found {
		return "cannot_tell"
	}
	if kind == "condition" && (when == "missing" || when == "absent") {
		if found {
			return "does_not_apply"
		}
		return "applies"
	}
	if kind == "condition" && when == "empty" {
		if found && nestedEmpty(value) {
			return "applies"
		}
		if !found {
			return "does_not_apply"
		}
		return "does_not_apply"
	}
	if !found {
		return "cannot_tell"
	}
	expected, has := scope["equals"]
	if kind == "field_equals" && (!has || expected == nil) {
		expected, has = scope["value"]
	}
	if !has || expected == nil {
		return "applies"
	}
	if nestedEmpty(value) && nestedEmpty(expected) {
		return "applies"
	}
	if fmt.Sprint(value) == fmt.Sprint(expected) {
		return "applies"
	}
	return "does_not_apply"
}

func resolveFactField(field string, facts []model.Evidence) (bool, bool, any) {
	unknown := false
	if strings.Contains(field, ".") {
		parts := strings.Split(field, ".")
		for _, fact := range facts {
			if fact.Sensitivity == model.SensitivitySecret {
				continue
			}
			if fact.Name == parts[0] {
				if fact.Status == model.EvidenceUnknown || fact.Status == model.EvidenceFailed {
					unknown = true
					continue
				}
				if fact.Status != model.EvidencePresent {
					continue
				}
				if value, ok := walkFactPath(fact.Value, parts[1:]); ok {
					return true, false, value
				}
			}
			if fact.Status == model.EvidenceUnknown || fact.Status == model.EvidenceFailed {
				unknown = true
				continue
			}
			if fact.Status == model.EvidencePresent {
				if value, ok := walkFactPath(fact.Value, parts); ok {
					return true, false, value
				}
			}
		}
		return false, unknown, nil
	}
	for _, fact := range facts {
		if fact.Sensitivity == model.SensitivitySecret || fact.Name != field {
			continue
		}
		if fact.Status == model.EvidencePresent {
			return true, false, fact.Value
		}
		if fact.Status == model.EvidenceUnknown || fact.Status == model.EvidenceFailed {
			unknown = true
		}
	}
	for _, fact := range facts {
		if fact.Sensitivity == model.SensitivitySecret {
			continue
		}
		if fact.Status == model.EvidenceUnknown || fact.Status == model.EvidenceFailed {
			unknown = true
			continue
		}
		if fact.Status != model.EvidencePresent {
			continue
		}
		if value, ok := findFactKey(fact.Value, field); ok {
			return true, false, value
		}
	}
	return false, unknown, nil
}

func parseFactJSON(v any) any {
	s, ok := v.(string)
	if !ok {
		return v
	}
	trimmed := strings.TrimSpace(s)
	if trimmed == "" || (trimmed[0] != '{' && trimmed[0] != '[') {
		return v
	}
	var parsed any
	if err := json.Unmarshal([]byte(trimmed), &parsed); err != nil {
		return v
	}
	return parsed
}

func walkFactPath(v any, parts []string) (any, bool) {
	cur := parseFactJSON(v)
	for _, part := range parts {
		cur = parseFactJSON(cur)
		switch node := cur.(type) {
		case map[string]any:
			next, ok := node[part]
			if !ok {
				return nil, false
			}
			cur = next
		case []any:
			if idx, err := strconv.Atoi(part); err == nil {
				if idx < 0 || idx >= len(node) {
					return nil, false
				}
				cur = node[idx]
				continue
			}
			found := false
			for _, item := range node {
				if value, ok := walkFactPath(item, []string{part}); ok {
					cur = value
					found = true
					break
				}
			}
			if !found {
				return nil, false
			}
		default:
			return nil, false
		}
	}
	return cur, true
}

func findFactKey(v any, key string) (any, bool) {
	v = parseFactJSON(v)
	switch node := v.(type) {
	case map[string]any:
		if value, ok := node[key]; ok {
			return value, true
		}
		keys := make([]string, 0, len(node))
		for childKey := range node {
			keys = append(keys, childKey)
		}
		sort.Strings(keys)
		for _, childKey := range keys {
			if value, ok := findFactKey(node[childKey], key); ok {
				return value, true
			}
		}
	case []any:
		for _, item := range node {
			if value, ok := findFactKey(item, key); ok {
				return value, true
			}
		}
	}
	return nil, false
}

func nestedEmpty(v any) bool {
	if v == nil {
		return true
	}
	switch t := v.(type) {
	case string:
		return strings.TrimSpace(t) == ""
	case []any:
		return len(t) == 0
	case map[string]any:
		return len(t) == 0
	default:
		return false
	}
}
