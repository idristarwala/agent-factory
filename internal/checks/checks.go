// Package checks evaluates declarative exact checks from domain config.
// Checks are deterministic and never call a model.
package checks

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"

	"github.com/idristarwala/agent-factory/internal/predicate"
)

const (
	ActionBlock = "block"
	ActionRetry = "retry"
	MaxRetries  = 5
	MaxPattern  = 256
)

// Spec is one custom exact check declared in domain YAML/JSON.
type Spec struct {
	ID          string
	Name        string
	Description string
	Message     string
	Action      string
	MaxRetries  int
	When        map[string]any
	Assert      map[string]any
}

// Context is the deterministic input a check may read.
type Context struct {
	Answer   any
	Fields   map[string]any
	Input    map[string]any
	Evidence map[string]any
	Facts    []predicate.Fact
}

// Result is the outcome of one custom check.
type Result struct {
	ID      string
	Finding string
	Detail  string
	Action  string
	Retry   bool
}

func Builtin(name string) bool {
	switch name {
	case "format", "allowed", "citations", "case_citations":
		return true
	default:
		return false
	}
}

func CheckName(raw map[string]any) string {
	if id, _ := raw["id"].(string); strings.TrimSpace(id) != "" {
		return strings.TrimSpace(id)
	}
	if name, _ := raw["name"].(string); strings.TrimSpace(name) != "" {
		return strings.TrimSpace(name)
	}
	return ""
}

func IsCustom(raw map[string]any) bool {
	if raw == nil {
		return false
	}
	name := CheckName(raw)
	if name == "" || Builtin(name) {
		if _, ok := raw["assert"]; ok {
			return true
		}
		if _, ok := raw["op"]; ok {
			return true
		}
		return false
	}
	if Builtin(name) {
		return false
	}
	_, hasAssert := raw["assert"]
	_, hasOp := raw["op"]
	_, hasID := raw["id"]
	return hasAssert || hasOp || hasID
}

func Parse(raw map[string]any) (Spec, error) {
	spec := Spec{
		ID:          CheckName(raw),
		Name:        CheckName(raw),
		Description: strings.TrimSpace(fmt.Sprint(zero(raw["description"]))),
		Message:     strings.TrimSpace(fmt.Sprint(zero(raw["message"]))),
		Action:      ActionBlock,
		MaxRetries:  1,
	}
	if spec.ID == "" {
		return Spec{}, fmt.Errorf("custom check needs an id")
	}
	if Builtin(spec.ID) {
		return Spec{}, fmt.Errorf("custom check id %q is reserved", spec.ID)
	}
	action := strings.ToLower(strings.TrimSpace(firstString(raw["action"], raw["severity"])))
	switch action {
	case "", ActionBlock:
		spec.Action = ActionBlock
	case ActionRetry:
		spec.Action = ActionRetry
	default:
		return Spec{}, fmt.Errorf("check %s: action must be block or retry", spec.ID)
	}
	if n, ok := asInt(raw["max_retries"]); ok {
		spec.MaxRetries = n
	}
	if spec.MaxRetries < 0 {
		return Spec{}, fmt.Errorf("check %s: max_retries must be >= 0", spec.ID)
	}
	if spec.MaxRetries > MaxRetries {
		spec.MaxRetries = MaxRetries
	}
	if when, ok := raw["when"].(map[string]any); ok {
		spec.When = when
		if err := validatePredicate(spec.ID, when); err != nil {
			return Spec{}, err
		}
	}
	assert, _ := raw["assert"].(map[string]any)
	if assert == nil {
		assert = predicateFromFlat(raw)
	}
	if assert == nil {
		return Spec{}, fmt.Errorf("check %s: assert is required", spec.ID)
	}
	spec.Assert = assert
	if err := validatePredicate(spec.ID, assert); err != nil {
		return Spec{}, err
	}
	if spec.Message == "" {
		spec.Message = spec.Description
	}
	if spec.Message == "" {
		spec.Message = spec.ID + " failed"
	}
	return spec, nil
}

func ValidateAll(rawChecks []map[string]any) error {
	seen := map[string]bool{}
	for _, raw := range rawChecks {
		if !IsCustom(raw) {
			continue
		}
		spec, err := Parse(raw)
		if err != nil {
			return err
		}
		if seen[spec.ID] {
			return fmt.Errorf("duplicate check id %q", spec.ID)
		}
		seen[spec.ID] = true
	}
	return nil
}

func Find(rawChecks []map[string]any, name string) (Spec, bool) {
	for _, raw := range rawChecks {
		if CheckName(raw) != name || !IsCustom(raw) {
			continue
		}
		spec, err := Parse(raw)
		if err != nil {
			return Spec{}, false
		}
		return spec, true
	}
	return Spec{}, false
}

// WhenMatches reports whether a declarative when-clause applies to this answer.
// A missing clause matches. An unknown result does not match.
func WhenMatches(when map[string]any, ctx Context) bool {
	ok, unknown := WhenResult(when, ctx)
	return ok && !unknown
}

// WhenResult evaluates a when-clause. unknown is true when the clause cannot
// be decided from the answer.
func WhenResult(when map[string]any, ctx Context) (ok bool, unknown bool) {
	if len(when) == 0 {
		return true, false
	}
	got := evalAlgebra(when, predicate.Context{
		Answer: ctx.Answer, Fields: ctx.Fields, Proposal: ctx.Fields,
		Input: ctx.Input, Evidence: ctx.Evidence, Facts: ctx.Facts, Compat: true,
	})
	return got.OK, got.Unknown
}

func Evaluate(spec Spec, ctx Context) Result {
	predCtx := predicate.Context{
		Answer: ctx.Answer, Fields: ctx.Fields, Proposal: ctx.Fields,
		Input: ctx.Input, Evidence: ctx.Evidence, Facts: ctx.Facts, Compat: true,
	}
	if spec.When != nil {
		got := evalAlgebra(spec.When, predCtx)
		if got.Unknown {
			return Result{ID: spec.ID, Finding: "could_not_tell", Detail: firstNonEmpty(got.Detail, "when condition is unknown"), Action: spec.Action}
		}
		if !got.OK {
			return Result{ID: spec.ID, Finding: "passed", Detail: "when condition did not apply: " + got.Detail, Action: spec.Action}
		}
	}
	got := evalAlgebra(spec.Assert, predCtx)
	if got.Unknown {
		return Result{ID: spec.ID, Finding: "could_not_tell", Detail: firstNonEmpty(got.Detail, spec.Message, "check could not tell"), Action: spec.Action}
	}
	if got.OK {
		return Result{ID: spec.ID, Finding: "passed", Detail: firstNonEmpty(spec.Description, "passed"), Action: spec.Action}
	}
	msg := spec.Message
	if got.Detail != "" {
		msg = spec.Message + ": " + got.Detail
	}
	return Result{ID: spec.ID, Finding: "failed", Detail: msg, Action: spec.Action, Retry: spec.Action == ActionRetry}
}

func evalAlgebra(raw map[string]any, ctx predicate.Context) predicate.Result {
	expr, err := predicate.Parse(raw)
	if err != nil {
		ok, detail := evalPredicate(raw, Context{Answer: ctx.Answer, Fields: ctx.Fields, Input: ctx.Input, Evidence: ctx.Evidence, Facts: ctx.Facts})
		return predicate.Result{OK: ok, Detail: detail}
	}
	return predicate.Eval(expr, ctx)
}

func predicateFromFlat(raw map[string]any) map[string]any {
	if _, ok := raw["op"]; !ok {
		return nil
	}
	out := map[string]any{}
	for _, key := range []string{"field", "op", "value", "left", "right", "min", "max", "pattern", "values", "source"} {
		if v, ok := raw[key]; ok {
			out[key] = v
		}
	}
	return out
}

func validatePredicate(id string, pred map[string]any) error {
	if pred == nil {
		return fmt.Errorf("check %s: predicate is required", id)
	}
	if _, err := predicate.Parse(pred); err == nil {
		return nil
	}
	op := strings.ToLower(strings.TrimSpace(fmt.Sprint(zero(pred["op"]))))
	if op == "" {
		return fmt.Errorf("check %s: op is required", id)
	}
	switch op {
	case "required", "nonempty", "eq", "neq", "gt", "gte", "lt", "lte", "between", "pattern", "regex", "in", "enum",
		"within", "approx", "date_within", "before", "after", "missing", "absent", "present", "empty":
	default:
		return fmt.Errorf("check %s: unknown op %q", id, op)
	}
	if op == "pattern" || op == "regex" {
		pattern := strings.TrimSpace(fmt.Sprint(zero(first(pred["pattern"], pred["value"]))))
		if pattern == "" {
			return fmt.Errorf("check %s: pattern is required", id)
		}
		if len(pattern) > MaxPattern {
			return fmt.Errorf("check %s: pattern is too long", id)
		}
		if _, err := regexp.Compile(pattern); err != nil {
			return fmt.Errorf("check %s: invalid pattern: %w", id, err)
		}
	}
	if op == "between" {
		if _, ok := asFloat(pred["min"]); !ok {
			if _, ok := asFloat(pred["value"]); !ok {
				return fmt.Errorf("check %s: between needs min and max", id)
			}
		}
	}
	field := strings.TrimSpace(fmt.Sprint(zero(first(pred["field"], pred["left"]))))
	if field == "" && op != "eq" && op != "neq" {
		if strings.TrimSpace(fmt.Sprint(zero(pred["right"]))) == "" {
			return fmt.Errorf("check %s: field is required", id)
		}
	}
	return nil
}

func evalPredicate(pred map[string]any, ctx Context) (bool, string) {
	op := strings.ToLower(strings.TrimSpace(fmt.Sprint(zero(pred["op"]))))
	leftPath := strings.TrimSpace(fmt.Sprint(zero(first(pred["field"], pred["left"]))))
	left, leftOK := lookup(ctx, leftPath, fmt.Sprint(zero(pred["source"])))
	switch op {
	case "required", "nonempty":
		if !leftOK || empty(left) {
			return false, leftPath + " is required"
		}
		return true, leftPath + " is present"
	case "eq", "neq":
		right, rightOK := rightValue(pred, ctx)
		if !leftOK {
			return false, leftPath + " is missing"
		}
		equal := valuesEqual(left, right)
		if op == "eq" {
			if !rightOK && pred["value"] == nil && pred["right"] == nil {
				return false, "eq needs a value or right field"
			}
			if equal {
				return true, leftPath + " equals expected value"
			}
			return false, fmt.Sprintf("%s is %v, expected %v", leftPath, left, right)
		}
		if equal {
			return false, fmt.Sprintf("%s must not equal %v", leftPath, right)
		}
		return true, leftPath + " differs"
	case "gt", "gte", "lt", "lte":
		if !leftOK {
			return false, leftPath + " is missing"
		}
		lv, lok := asFloat(left)
		right, _ := rightValue(pred, ctx)
		rv, rok := asFloat(right)
		if !lok || !rok {
			return false, leftPath + " is not numeric"
		}
		switch op {
		case "gt":
			if lv > rv {
				return true, fmt.Sprintf("%s > %v", leftPath, rv)
			}
			return false, fmt.Sprintf("%s is %v, must be > %v", leftPath, lv, rv)
		case "gte":
			if lv >= rv {
				return true, fmt.Sprintf("%s >= %v", leftPath, rv)
			}
			return false, fmt.Sprintf("%s is %v, must be >= %v", leftPath, lv, rv)
		case "lt":
			if lv < rv {
				return true, fmt.Sprintf("%s < %v", leftPath, rv)
			}
			return false, fmt.Sprintf("%s is %v, must be < %v", leftPath, lv, rv)
		default:
			if lv <= rv {
				return true, fmt.Sprintf("%s <= %v", leftPath, rv)
			}
			return false, fmt.Sprintf("%s is %v, must be <= %v", leftPath, lv, rv)
		}
	case "between":
		if !leftOK {
			return false, leftPath + " is missing"
		}
		lv, lok := asFloat(left)
		min, minOK := asFloat(pred["min"])
		max, maxOK := asFloat(pred["max"])
		if !minOK || !maxOK {
			if vals, ok := pred["value"].([]any); ok && len(vals) == 2 {
				min, minOK = asFloat(vals[0])
				max, maxOK = asFloat(vals[1])
			}
		}
		if !lok || !minOK || !maxOK {
			return false, leftPath + " is not numeric"
		}
		if lv >= min && lv <= max {
			return true, fmt.Sprintf("%s is between %v and %v", leftPath, min, max)
		}
		return false, fmt.Sprintf("%s is %v, must be between %v and %v", leftPath, lv, min, max)
	case "pattern", "regex":
		if !leftOK {
			return false, leftPath + " is missing"
		}
		pattern := strings.TrimSpace(fmt.Sprint(zero(first(pred["pattern"], pred["value"]))))
		re, err := regexp.Compile(pattern)
		if err != nil {
			return false, "invalid pattern"
		}
		text := fmt.Sprint(left)
		if re.MatchString(text) {
			return true, leftPath + " matches pattern"
		}
		return false, fmt.Sprintf("%s does not match %s", leftPath, pattern)
	case "in", "enum":
		if !leftOK {
			return false, leftPath + " is missing"
		}
		values := stringList(first(pred["values"], pred["value"], pred["enum"]))
		got := fmt.Sprint(left)
		for _, item := range values {
			if item == got {
				return true, leftPath + " is in the allowed set"
			}
		}
		return false, fmt.Sprintf("%s is %s, not in the allowed set", leftPath, got)
	default:
		return false, "unknown op"
	}
}

func rightValue(pred map[string]any, ctx Context) (any, bool) {
	if right := strings.TrimSpace(fmt.Sprint(zero(pred["right"]))); right != "" {
		return lookup(ctx, right, "")
	}
	if v, ok := pred["value"]; ok {
		return v, true
	}
	return nil, false
}

func lookup(ctx Context, path, source string) (any, bool) {
	path = strings.TrimSpace(path)
	if path == "" {
		return ctx.Answer, ctx.Answer != nil
	}
	if path == "answer" {
		return ctx.Answer, ctx.Answer != nil
	}
	source = strings.ToLower(strings.TrimSpace(source))
	trimmed := path
	switch {
	case strings.HasPrefix(path, "fields."):
		source = "fields"
		trimmed = strings.TrimPrefix(path, "fields.")
	case strings.HasPrefix(path, "input."):
		source = "input"
		trimmed = strings.TrimPrefix(path, "input.")
	case strings.HasPrefix(path, "evidence."):
		source = "evidence"
		trimmed = strings.TrimPrefix(path, "evidence.")
	case strings.HasPrefix(path, "answer."):
		source = "fields"
		trimmed = strings.TrimPrefix(path, "answer.")
	}
	switch source {
	case "fields":
		return mapLookup(ctx.Fields, trimmed)
	case "input":
		return mapLookup(ctx.Input, trimmed)
	case "evidence":
		return mapLookup(ctx.Evidence, trimmed)
	case "answer":
		if m, ok := ctx.Answer.(map[string]any); ok {
			return mapLookup(m, trimmed)
		}
		return ctx.Answer, ctx.Answer != nil
	}
	if v, ok := mapLookup(ctx.Fields, trimmed); ok {
		return v, true
	}
	if m, ok := ctx.Answer.(map[string]any); ok {
		if v, found := mapLookup(m, trimmed); found {
			return v, true
		}
	}
	if v, ok := mapLookup(ctx.Input, trimmed); ok {
		return v, true
	}
	if v, ok := mapLookup(ctx.Evidence, trimmed); ok {
		return v, true
	}
	if trimmed == path && ctx.Answer != nil && path == "answer" {
		return ctx.Answer, true
	}
	return nil, false
}

func mapLookup(m map[string]any, path string) (any, bool) {
	if m == nil || path == "" {
		return nil, false
	}
	if v, ok := m[path]; ok {
		return v, true
	}
	parts := strings.Split(path, ".")
	var current any = m
	for _, part := range parts {
		as, ok := current.(map[string]any)
		if !ok {
			return nil, false
		}
		current, ok = as[part]
		if !ok {
			return nil, false
		}
	}
	return current, true
}

func valuesEqual(a, b any) bool {
	if af, aok := asFloat(a); aok {
		if bf, bok := asFloat(b); bok {
			return af == bf
		}
	}
	return fmt.Sprint(a) == fmt.Sprint(b)
}

func empty(v any) bool {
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

func asFloat(v any) (float64, bool) {
	switch t := v.(type) {
	case float64:
		return t, true
	case float32:
		return float64(t), true
	case int:
		return float64(t), true
	case int64:
		return float64(t), true
	case jsonNumber:
		f, err := t.Float64()
		return f, err == nil
	case string:
		f, err := strconv.ParseFloat(strings.TrimSpace(t), 64)
		return f, err == nil
	default:
		return 0, false
	}
}

type jsonNumber interface {
	Float64() (float64, error)
}

func asInt(v any) (int, bool) {
	f, ok := asFloat(v)
	if !ok {
		return 0, false
	}
	return int(f), true
}

func stringList(v any) []string {
	switch t := v.(type) {
	case []string:
		return t
	case []any:
		out := make([]string, 0, len(t))
		for _, item := range t {
			out = append(out, fmt.Sprint(item))
		}
		return out
	case string:
		if t == "" {
			return nil
		}
		return []string{t}
	default:
		return nil
	}
}

func first(values ...any) any {
	for _, v := range values {
		if v != nil && fmt.Sprint(v) != "" && fmt.Sprint(v) != "<nil>" {
			return v
		}
	}
	return nil
}

func firstString(values ...any) string {
	for _, v := range values {
		s := strings.TrimSpace(fmt.Sprint(zero(v)))
		if s != "" {
			return s
		}
	}
	return ""
}

func firstNonEmpty(values ...string) string {
	for _, v := range values {
		if strings.TrimSpace(v) != "" {
			return v
		}
	}
	return ""
}

func zero(v any) any {
	if v == nil {
		return ""
	}
	return v
}
