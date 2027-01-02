// Package predicate is the deterministic expression algebra shared by exact
// checks and lesson scopes. Evaluation never calls a model.
package predicate

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"
)

const MaxPattern = 256

// Expr is one node in the composable predicate algebra.
type Expr struct {
	Op        string
	Field     string
	Left      string
	Right     string
	Value     any
	Values    []any
	Min       any
	Max       any
	Pattern   string
	Tolerance any
	All       []Expr
	Any       []Expr
	Not       *Expr
	Quant     *Quant
	Raw       map[string]any
}

// Quant is a collection quantifier over listings[] or case members.
type Quant struct {
	Kind  string
	In    string
	Key   string
	As    string
	Pred  *Expr
	Op    string
	Value any
}

// Context is the namespaced input a predicate may read.
type Context struct {
	Answer    any
	Fields    map[string]any
	Proposal  map[string]any
	Input     map[string]any
	Evidence  map[string]any
	Facts     []Fact
	Members   []map[string]any
	Listings  []any
	Records   []map[string]any
	Record    map[string]any
	Peer      map[string]any
	CaseID    string
	Compat    bool
	ScopeMode bool
	Unknown   bool
}

// Fact is one evidence record used by scope evaluation.
type Fact struct {
	Name    string
	Status  string
	Value   any
	Removed bool
	Secret  bool
}

// Result is a three-way evaluation used by scopes.
type Result struct {
	OK      bool
	Unknown bool
	Detail  string
}

func Parse(raw map[string]any) (Expr, error) {
	if raw == nil {
		return Expr{}, fmt.Errorf("predicate is required")
	}
	expr := Expr{Raw: raw}
	if items, ok := listOfMaps(raw["all"]); ok {
		for _, item := range items {
			child, err := Parse(item)
			if err != nil {
				return Expr{}, err
			}
			expr.All = append(expr.All, child)
		}
		expr.Op = "all"
		return expr, nil
	}
	if items, ok := listOfMaps(raw["any"]); ok {
		for _, item := range items {
			child, err := Parse(item)
			if err != nil {
				return Expr{}, err
			}
			expr.Any = append(expr.Any, child)
		}
		expr.Op = "any"
		return expr, nil
	}
	if nested, ok := raw["not"].(map[string]any); ok {
		child, err := Parse(nested)
		if err != nil {
			return Expr{}, err
		}
		expr.Not = &child
		expr.Op = "not"
		return expr, nil
	}
	for _, kind := range []string{"every", "some", "count", "distinct"} {
		if nested, ok := raw[kind].(map[string]any); ok {
			quant, err := parseQuant(kind, nested)
			if err != nil {
				return Expr{}, err
			}
			expr.Quant = quant
			expr.Op = kind
			return expr, nil
		}
	}
	if kind, _ := raw["kind"].(string); kind != "" {
		return parseScope(raw)
	}
	return parseLeaf(raw)
}

func parseQuant(kind string, raw map[string]any) (*Quant, error) {
	q := &Quant{
		Kind:  kind,
		In:    strings.TrimSpace(fmt.Sprint(zero(first(raw["in"], raw["field"], raw["collection"])))),
		Key:   strings.TrimSpace(fmt.Sprint(zero(raw["key"]))),
		As:    strings.TrimSpace(fmt.Sprint(zero(raw["as"]))),
		Op:    strings.ToLower(strings.TrimSpace(fmt.Sprint(zero(raw["op"])))),
		Value: first(raw["value"], raw["n"]),
	}
	if q.In == "" {
		q.In = "listings"
	}
	if nested, ok := raw["assert"].(map[string]any); ok {
		child, err := Parse(nested)
		if err != nil {
			return nil, err
		}
		q.Pred = &child
	} else if nested, ok := raw["when"].(map[string]any); ok {
		child, err := Parse(nested)
		if err != nil {
			return nil, err
		}
		q.Pred = &child
	}
	if (kind == "every" || kind == "some") && q.Pred == nil {
		return nil, fmt.Errorf("%s needs an assert predicate", kind)
	}
	if (kind == "count" || kind == "distinct") && q.Op == "" {
		q.Op = "gt"
	}
	return q, nil
}

func parseLeaf(raw map[string]any) (Expr, error) {
	op := strings.ToLower(strings.TrimSpace(fmt.Sprint(zero(raw["op"]))))
	if op == "" {
		return Expr{}, fmt.Errorf("op is required")
	}
	switch op {
	case "required", "nonempty", "eq", "neq", "gt", "gte", "lt", "lte", "between", "pattern", "regex", "in", "enum",
		"within", "approx", "date_within", "before", "after", "missing", "absent", "present", "empty",
		"diff", "ratio":
	default:
		return Expr{}, fmt.Errorf("unknown op %q", op)
	}
	expr := Expr{
		Op:        op,
		Field:     strings.TrimSpace(fmt.Sprint(zero(first(raw["field"], raw["left"])))),
		Left:      strings.TrimSpace(fmt.Sprint(zero(raw["left"]))),
		Right:     strings.TrimSpace(fmt.Sprint(zero(raw["right"]))),
		Value:     raw["value"],
		Min:       raw["min"],
		Max:       raw["max"],
		Pattern:   strings.TrimSpace(fmt.Sprint(zero(first(raw["pattern"], raw["value"])))),
		Tolerance: first(raw["tolerance"], raw["tol"]),
		Raw:       raw,
	}
	expr.Values = anyList(first(raw["values"], raw["enum"], raw["value"]))
	if op == "pattern" || op == "regex" {
		if expr.Pattern == "" {
			return Expr{}, fmt.Errorf("pattern is required")
		}
		if len(expr.Pattern) > MaxPattern {
			return Expr{}, fmt.Errorf("pattern is too long")
		}
		if _, err := regexp.Compile(expr.Pattern); err != nil {
			return Expr{}, fmt.Errorf("invalid pattern: %w", err)
		}
	}
	if expr.Field == "" && op != "eq" && op != "neq" && expr.Right == "" {
		if _, hasValue := raw["value"]; !hasValue && op != "within" && op != "approx" {
			return Expr{}, fmt.Errorf("field is required")
		}
	}
	return expr, nil
}

func parseScope(raw map[string]any) (Expr, error) {
	kind, _ := raw["kind"].(string)
	field, _ := raw["field"].(string)
	target, _ := raw["case_id"].(string)
	if target == "" && raw["case_id"] != nil {
		target = fmt.Sprint(raw["case_id"])
	}
	switch kind {
	case "all", "domain":
		return Expr{Op: "true", Raw: raw}, nil
	case "case":
		parts := []Expr{{Op: "eq", Field: "case.id", Value: target, Raw: raw}}
		if field != "" {
			parts = append(parts, Expr{Op: "required", Field: field, Raw: raw})
		}
		if len(parts) == 1 {
			return parts[0], nil
		}
		return Expr{Op: "all", All: parts, Raw: raw}, nil
	case "field", "field_equals":
		if field == "" {
			return Expr{}, fmt.Errorf("field is required")
		}
		if equals, ok := raw["equals"]; ok && equals != nil {
			return Expr{Op: "eq", Field: field, Value: equals, Raw: raw}, nil
		}
		if kind == "field_equals" {
			if value, ok := raw["value"]; ok {
				return Expr{Op: "eq", Field: field, Value: value, Raw: raw}, nil
			}
			return Expr{}, fmt.Errorf("field_equals needs equals")
		}
		return Expr{Op: "present", Field: field, Raw: raw}, nil
	case "condition":
		when := strings.ToLower(strings.TrimSpace(fmt.Sprint(zero(first(raw["when"], raw["condition"], raw["check"])))))
		if field == "" {
			return Expr{}, fmt.Errorf("field is required")
		}
		switch when {
		case "missing", "absent":
			return Expr{Op: "missing", Field: field, Raw: raw}, nil
		case "empty":
			return Expr{Op: "empty", Field: field, Raw: raw}, nil
		case "present", "nonempty":
			return Expr{Op: "nonempty", Field: field, Raw: raw}, nil
		default:
			return Expr{Op: "present", Field: field, Raw: raw}, nil
		}
	default:
		if field != "" {
			if equals, ok := raw["equals"]; ok && equals != nil {
				return Expr{Op: "eq", Field: field, Value: equals, Raw: raw}, nil
			}
			return Expr{Op: "present", Field: field, Raw: raw}, nil
		}
		return Expr{}, fmt.Errorf("unknown scope kind %q", kind)
	}
}

func Eval(expr Expr, ctx Context) Result {
	switch expr.Op {
	case "true":
		return Result{OK: true, Detail: "true"}
	case "all":
		unknown := false
		for _, child := range expr.All {
			got := Eval(child, ctx)
			if got.Unknown {
				unknown = true
				continue
			}
			if !got.OK {
				return got
			}
		}
		if unknown {
			return Result{Unknown: true, Detail: "all has unknown child"}
		}
		return Result{OK: true, Detail: "all matched"}
	case "any":
		unknown := false
		for _, child := range expr.Any {
			got := Eval(child, ctx)
			if got.OK {
				return got
			}
			if got.Unknown {
				unknown = true
			}
		}
		if unknown {
			return Result{Unknown: true, Detail: "any has unknown child"}
		}
		return Result{Detail: "any matched none"}
	case "not":
		if expr.Not == nil {
			return Result{Detail: "not is empty"}
		}
		got := Eval(*expr.Not, ctx)
		if got.Unknown {
			return got
		}
		return Result{OK: !got.OK, Detail: "not " + got.Detail}
	case "every", "some", "count", "distinct":
		return evalQuant(expr, ctx)
	default:
		return evalLeaf(expr, ctx)
	}
}

func evalQuant(expr Expr, ctx Context) Result {
	q := expr.Quant
	if q == nil {
		return Result{Detail: "missing quantifier"}
	}
	items, unknown := collection(ctx, q.In)
	if unknown {
		return Result{Unknown: true, Detail: q.In + " is unknown"}
	}
	switch q.Kind {
	case "every":
		if len(items) == 0 {
			return Result{OK: true, Detail: "every over empty collection"}
		}
		for i, item := range items {
			childCtx := itemContext(ctx, q.As, item)
			got := Eval(*q.Pred, childCtx)
			if got.Unknown {
				return got
			}
			if !got.OK {
				return Result{Detail: fmt.Sprintf("every failed at %d: %s", i, got.Detail)}
			}
		}
		return Result{OK: true, Detail: "every matched"}
	case "some":
		unknown := false
		for _, item := range items {
			got := Eval(*q.Pred, itemContext(ctx, q.As, item))
			if got.OK {
				return Result{OK: true, Detail: "some matched"}
			}
			if got.Unknown {
				unknown = true
			}
		}
		if unknown {
			return Result{Unknown: true, Detail: "some is unknown"}
		}
		return Result{Detail: "some matched none"}
	case "count":
		return compareNumber(float64(len(items)), q.Op, q.Value, "count")
	case "distinct":
		seen := map[string]bool{}
		for _, item := range items {
			key := fmt.Sprint(item)
			if q.Key != "" {
				if m, ok := item.(map[string]any); ok {
					key = fmt.Sprint(m[q.Key])
				}
			}
			seen[key] = true
		}
		return compareNumber(float64(len(seen)), q.Op, q.Value, "distinct")
	default:
		return Result{Detail: "unknown quantifier"}
	}
}

func evalLeaf(expr Expr, ctx Context) Result {
	path := firstNonEmpty(expr.Field, expr.Left)
	left, found, unknown := lookup(ctx, path)
	if unknown {
		if secretPresent(ctx, path) {
			switch expr.Op {
			case "required", "present":
				return Result{OK: true, Detail: path + " is present"}
			case "missing", "absent":
				return Result{Detail: path + " is present"}
			}
			return Result{Unknown: true, Detail: path + " is secret and cannot be read"}
		}
		return Result{Unknown: true, Detail: expr.Field + " is unknown"}
	}
	if expr.Right != "" {
		// A value that cannot be read must not count as a different value.
		if _, _, unknown := lookup(ctx, expr.Right); unknown {
			return Result{Unknown: true, Detail: expr.Right + " is unknown"}
		}
	}
	switch expr.Op {
	case "required", "present":
		if !found {
			if expr.Op == "present" {
				return Result{Unknown: true, Detail: expr.Field + " is missing"}
			}
			return Result{Detail: expr.Field + " is required"}
		}
		if expr.Op == "required" && empty(left) {
			return Result{Detail: expr.Field + " is required"}
		}
		return Result{OK: true, Detail: expr.Field + " is present"}
	case "nonempty":
		if !found {
			return Result{Unknown: true, Detail: expr.Field + " is missing"}
		}
		if empty(left) {
			return Result{Detail: expr.Field + " is empty"}
		}
		return Result{OK: true, Detail: expr.Field + " is nonempty"}
	case "missing", "absent":
		if unknown {
			return Result{Unknown: true, Detail: expr.Field + " is unknown"}
		}
		if found {
			return Result{Detail: expr.Field + " is present"}
		}
		return Result{OK: true, Detail: expr.Field + " is missing"}
	case "empty":
		if !found {
			return Result{Detail: expr.Field + " is missing"}
		}
		if empty(left) {
			return Result{OK: true, Detail: expr.Field + " is empty"}
		}
		return Result{Detail: expr.Field + " is not empty"}
	case "eq", "neq":
		right, rightOK := rightValue(expr, ctx)
		if !found {
			return Result{Detail: expr.Field + " is missing"}
		}
		equal := valuesEqual(left, right, expr.Tolerance)
		if expr.Op == "eq" {
			if !rightOK && expr.Value == nil && expr.Right == "" {
				return Result{Detail: "eq needs a value or right field"}
			}
			if equal {
				return Result{OK: true, Detail: expr.Field + " equals expected value"}
			}
			return Result{Detail: fmt.Sprintf("%s is %v, expected %v", expr.Field, left, right)}
		}
		if equal {
			return Result{Detail: fmt.Sprintf("%s must not equal %v", expr.Field, right)}
		}
		return Result{OK: true, Detail: expr.Field + " differs"}
	case "gt", "gte", "lt", "lte":
		if !found {
			return Result{Detail: expr.Field + " is missing"}
		}
		right, _ := rightValue(expr, ctx)
		lv, lok := asFloat(left)
		rv, rok := asFloat(right)
		if !lok || !rok {
			return Result{Detail: expr.Field + " is not numeric"}
		}
		return compareFloat(lv, expr.Op, rv, expr.Field)
	case "between":
		if !found {
			return Result{Detail: expr.Field + " is missing"}
		}
		lv, lok := asFloat(left)
		min, minOK := asFloat(expr.Min)
		max, maxOK := asFloat(expr.Max)
		if !minOK || !maxOK {
			if vals, ok := expr.Value.([]any); ok && len(vals) == 2 {
				min, minOK = asFloat(vals[0])
				max, maxOK = asFloat(vals[1])
			}
		}
		if !lok || !minOK || !maxOK {
			return Result{Detail: expr.Field + " is not numeric"}
		}
		if lv >= min && lv <= max {
			return Result{OK: true, Detail: fmt.Sprintf("%s is between %v and %v", expr.Field, min, max)}
		}
		return Result{Detail: fmt.Sprintf("%s is %v, must be between %v and %v", expr.Field, lv, min, max)}
	case "within", "approx":
		if !found {
			return Result{Detail: expr.Field + " is missing"}
		}
		right, _ := rightValue(expr, ctx)
		lv, lok := asFloat(left)
		rv, rok := asFloat(right)
		tol, tok := asFloat(expr.Tolerance)
		if !tok {
			tol = 0
		}
		if !lok || !rok {
			return Result{Detail: expr.Field + " is not numeric"}
		}
		diff := lv - rv
		if diff < 0 {
			diff = -diff
		}
		if diff <= tol {
			return Result{OK: true, Detail: expr.Field + " is within tolerance"}
		}
		return Result{Detail: fmt.Sprintf("%s is %v, expected %v ± %v", expr.Field, lv, rv, tol)}
	case "diff", "ratio":
		if !found {
			return Result{Detail: expr.Field + " is missing"}
		}
		right, rightOK := rightValue(expr, ctx)
		if !rightOK {
			return Result{Detail: expr.Op + " needs a right field or value"}
		}
		lv, lok := asFloat(left)
		rv, rok := asFloat(right)
		if !lok || !rok {
			return Result{Detail: expr.Field + " is not numeric"}
		}
		var got float64
		if expr.Op == "diff" {
			got = lv - rv
		} else {
			if rv == 0 {
				return Result{Detail: expr.Op + " refuses division by zero"}
			}
			got = lv / rv
		}
		cmp := ""
		if expr.Raw != nil {
			cmp = strings.ToLower(strings.TrimSpace(fmt.Sprint(zero(expr.Raw["compare"]))))
		}
		if cmp == "" {
			cmp = "eq"
		}
		want, wok := asFloat(expr.Value)
		if !wok {
			want, wok = asFloat(expr.Min)
		}
		if !wok {
			return Result{Detail: expr.Op + " needs a numeric value"}
		}
		if tol, tok := asFloat(expr.Tolerance); tok && tol > 0 && (cmp == "eq" || cmp == "neq") {
			diff := got - want
			if diff < 0 {
				diff = -diff
			}
			equal := diff <= tol
			if cmp == "eq" {
				if equal {
					return Result{OK: true, Detail: expr.Op + " is within tolerance"}
				}
				return Result{Detail: fmt.Sprintf("%s %s is %v, expected %v ± %v", expr.Field, expr.Op, got, want, tol)}
			}
			if equal {
				return Result{Detail: fmt.Sprintf("%s %s must not equal %v", expr.Field, expr.Op, want)}
			}
			return Result{OK: true, Detail: expr.Op + " differs"}
		}
		return compareFloat(got, cmp, want, expr.Field+" "+expr.Op)
	case "before", "after", "date_within":
		if !found {
			return Result{Detail: expr.Field + " is missing"}
		}
		right, _ := rightValue(expr, ctx)
		lt, lok := asTime(left)
		rt, rok := asTime(right)
		if !lok || !rok {
			return Result{Detail: expr.Field + " is not a date"}
		}
		switch expr.Op {
		case "before":
			if lt.Before(rt) {
				return Result{OK: true, Detail: expr.Field + " is before"}
			}
			return Result{Detail: expr.Field + " is not before"}
		case "after":
			if lt.After(rt) {
				return Result{OK: true, Detail: expr.Field + " is after"}
			}
			return Result{Detail: expr.Field + " is not after"}
		default:
			tol := parseDuration(expr.Tolerance)
			diff := lt.Sub(rt)
			if diff < 0 {
				diff = -diff
			}
			if diff <= tol {
				return Result{OK: true, Detail: expr.Field + " is within date tolerance"}
			}
			return Result{Detail: expr.Field + " is outside date tolerance"}
		}
	case "pattern", "regex":
		if !found {
			return Result{Detail: expr.Field + " is missing"}
		}
		re, err := regexp.Compile(expr.Pattern)
		if err != nil {
			return Result{Detail: "invalid pattern"}
		}
		if re.MatchString(fmt.Sprint(left)) {
			return Result{OK: true, Detail: expr.Field + " matches pattern"}
		}
		return Result{Detail: fmt.Sprintf("%s does not match %s", expr.Field, expr.Pattern)}
	case "in", "enum":
		if !found {
			return Result{Detail: expr.Field + " is missing"}
		}
		got := fmt.Sprint(left)
		for _, item := range expr.Values {
			if fmt.Sprint(item) == got {
				return Result{OK: true, Detail: expr.Field + " is in the allowed set"}
			}
		}
		return Result{Detail: fmt.Sprintf("%s is %s, not in the allowed set", expr.Field, got)}
	default:
		return Result{Detail: "unknown op"}
	}
}

func compareNumber(got float64, op string, value any, label string) Result {
	want, ok := asFloat(value)
	if !ok {
		return Result{Detail: label + " needs a numeric value"}
	}
	if op == "" {
		op = "gt"
	}
	return compareFloat(got, op, want, label)
}

func compareFloat(lv float64, op string, rv float64, label string) Result {
	switch op {
	case "gt":
		if lv > rv {
			return Result{OK: true, Detail: fmt.Sprintf("%s > %v", label, rv)}
		}
	case "gte":
		if lv >= rv {
			return Result{OK: true, Detail: fmt.Sprintf("%s >= %v", label, rv)}
		}
	case "lt":
		if lv < rv {
			return Result{OK: true, Detail: fmt.Sprintf("%s < %v", label, rv)}
		}
	case "lte":
		if lv <= rv {
			return Result{OK: true, Detail: fmt.Sprintf("%s <= %v", label, rv)}
		}
	case "eq":
		if lv == rv {
			return Result{OK: true, Detail: fmt.Sprintf("%s == %v", label, rv)}
		}
	case "neq":
		if lv != rv {
			return Result{OK: true, Detail: fmt.Sprintf("%s != %v", label, rv)}
		}
	}
	return Result{Detail: fmt.Sprintf("%s is %v, must be %s %v", label, lv, op, rv)}
}

func rightValue(expr Expr, ctx Context) (any, bool) {
	if expr.Right != "" {
		v, ok, _ := lookup(ctx, expr.Right)
		return v, ok
	}
	if expr.Value != nil {
		return expr.Value, true
	}
	if expr.Raw != nil {
		if v, ok := expr.Raw["value"]; ok {
			return v, true
		}
	}
	return nil, false
}

func lookup(ctx Context, path string) (any, bool, bool) {
	path = strings.TrimSpace(path)
	if path == "" || path == "answer" {
		return ctx.Answer, ctx.Answer != nil, false
	}
	if path == "case.id" || path == "case_id" {
		return ctx.CaseID, ctx.CaseID != "", false
	}
	if path == "record" {
		return ctx.Record, ctx.Record != nil, false
	}
	if path == "peer" || path == "other" {
		return ctx.Peer, ctx.Peer != nil, false
	}
	ns, trimmed := splitNS(path)
	switch ns {
	case "proposal", "fields", "answer":
		if v, ok := mapLookup(proposalMap(ctx), trimmed); ok {
			return v, true, false
		}
		if trimmed == "" {
			return ctx.Answer, ctx.Answer != nil, false
		}
		if ns == "answer" {
			if answer, ok := ctx.Answer.(map[string]any); ok {
				v, found := mapLookup(answer, trimmed)
				return v, found, false
			}
		}
		return nil, false, false
	case "input":
		v, ok := mapLookup(ctx.Input, trimmed)
		return v, ok, false
	case "evidence":
		return lookupEvidence(ctx, trimmed)
	case "record":
		v, ok := mapLookup(ctx.Record, trimmed)
		return v, ok, false
	case "peer", "other":
		v, ok := mapLookup(ctx.Peer, trimmed)
		return v, ok, false
	}
	if !ctx.Compat {
		if v, ok := mapLookup(proposalMap(ctx), path); ok {
			return v, true, false
		}
		if v, ok := mapLookup(ctx.Input, path); ok {
			return v, true, false
		}
		return lookupEvidence(ctx, path)
	}
	if v, ok := mapLookup(ctx.Fields, path); ok {
		return v, true, false
	}
	if m, ok := ctx.Answer.(map[string]any); ok {
		if v, found := mapLookup(m, path); found {
			return v, true, false
		}
	}
	if v, ok := mapLookup(ctx.Input, path); ok {
		return v, true, false
	}
	return lookupEvidence(ctx, path)
}

// secretFact finds a secret fact that holds path. A secret that is absent has
// no value to protect.
func secretFact(ctx Context, path string) (Fact, bool) {
	for _, fact := range ctx.Facts {
		if fact.Secret && !fact.Removed && fact.Status != "absent" &&
			(path == fact.Name || strings.HasPrefix(path, fact.Name+".")) {
			return fact, true
		}
	}
	return Fact{}, false
}

// secretPresent reports whether path names a whole secret fact that is present.
func secretPresent(ctx Context, path string) bool {
	path = strings.TrimPrefix(strings.TrimSpace(path), "evidence.")
	fact, ok := secretFact(ctx, path)
	return ok && fact.Name == path && fact.Status == "present"
}

// lookupEvidence reads one evidence value. A secret value reads as unknown in a
// check. A scope goes on as if the secret were not there.
func lookupEvidence(ctx Context, path string) (any, bool, bool) {
	if _, ok := secretFact(ctx, path); ok {
		return nil, false, !ctx.ScopeMode
	}
	if v, ok := mapLookup(ctx.Evidence, path); ok {
		return v, true, false
	}
	unknown := false
	parts := strings.Split(path, ".")
	for _, fact := range ctx.Facts {
		if fact.Secret || fact.Removed {
			continue
		}
		if fact.Name != path && fact.Name != parts[0] {
			continue
		}
		if fact.Status == "unknown" || fact.Status == "failed" {
			unknown = true
			continue
		}
		if fact.Status != "present" {
			continue
		}
		if fact.Name == path {
			return fact.Value, true, false
		}
		if v, ok := walk(fact.Value, parts[1:]); ok {
			return v, true, false
		}
	}
	if unknown {
		return nil, false, true
	}
	return nil, false, false
}

func splitNS(path string) (string, string) {
	for _, ns := range []string{"evidence.", "input.", "proposal.", "fields.", "answer.", "metadata.", "record.", "peer.", "other."} {
		if strings.HasPrefix(path, ns) {
			return strings.TrimSuffix(ns, "."), strings.TrimPrefix(path, ns)
		}
	}
	return "", path
}

func proposalMap(ctx Context) map[string]any {
	if len(ctx.Proposal) > 0 {
		return ctx.Proposal
	}
	return ctx.Fields
}

func collection(ctx Context, path string) ([]any, bool) {
	path = strings.TrimSpace(path)
	if path == "" || path == "listings" || path == "listings[]" {
		if len(ctx.Listings) > 0 {
			return ctx.Listings, false
		}
	}
	if path == "members" || path == "members[]" {
		out := make([]any, 0, len(ctx.Members))
		for _, item := range ctx.Members {
			out = append(out, item)
		}
		return out, false
	}
	if path == "records" || path == "records[]" {
		out := make([]any, 0, len(ctx.Records))
		for _, item := range ctx.Records {
			out = append(out, item)
		}
		return out, false
	}
	v, ok, unknown := lookup(ctx, strings.TrimSuffix(path, "[]"))
	if unknown {
		return nil, true
	}
	if !ok {
		return nil, false
	}
	switch t := v.(type) {
	case []any:
		return t, false
	case []map[string]any:
		out := make([]any, len(t))
		for i, item := range t {
			out[i] = item
		}
		return out, false
	default:
		return []any{v}, false
	}
}

func itemContext(ctx Context, as string, item any) Context {
	out := ctx
	fields := cloneMap(proposalMap(ctx))
	if as == "" {
		as = "item"
	}
	fields[as] = item
	if m, ok := item.(map[string]any); ok {
		for k, v := range m {
			fields[as+"."+k] = v
			if _, exists := fields[k]; !exists {
				fields[k] = v
			}
		}
	}
	out.Fields = fields
	out.Proposal = fields
	out.Compat = true
	return out
}

func valuesEqual(a, b, tolerance any) bool {
	if af, aok := asFloat(a); aok {
		if bf, bok := asFloat(b); bok {
			if tol, tok := asFloat(tolerance); tok && tol > 0 {
				diff := af - bf
				if diff < 0 {
					diff = -diff
				}
				return diff <= tol
			}
			return af == bf
		}
	}
	if empty(a) && empty(b) {
		return true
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
	case string:
		f, err := strconv.ParseFloat(strings.TrimSpace(t), 64)
		return f, err == nil
	default:
		return 0, false
	}
}

func asTime(v any) (time.Time, bool) {
	switch t := v.(type) {
	case time.Time:
		return t, true
	case string:
		for _, layout := range []string{time.RFC3339Nano, time.RFC3339, "2006-01-02", "2006-01-02T15:04:05Z"} {
			if parsed, err := time.Parse(layout, strings.TrimSpace(t)); err == nil {
				return parsed, true
			}
		}
	}
	return time.Time{}, false
}

func parseDuration(v any) time.Duration {
	if v == nil {
		return 0
	}
	if d, ok := v.(time.Duration); ok {
		return d
	}
	if f, ok := asFloat(v); ok {
		return time.Duration(f * float64(time.Second))
	}
	if s, ok := v.(string); ok {
		if d, err := time.ParseDuration(s); err == nil {
			return d
		}
	}
	return 0
}

func mapLookup(m map[string]any, path string) (any, bool) {
	if m == nil || path == "" {
		return nil, false
	}
	if v, ok := m[path]; ok {
		return v, true
	}
	v, ok := walk(m, strings.Split(path, "."))
	return v, ok
}

func walk(v any, parts []string) (any, bool) {
	cur := v
	for _, part := range parts {
		switch node := cur.(type) {
		case map[string]any:
			next, ok := node[part]
			if !ok {
				return nil, false
			}
			cur = next
		case []any:
			idx, err := strconv.Atoi(part)
			if err != nil || idx < 0 || idx >= len(node) {
				return nil, false
			}
			cur = node[idx]
		default:
			return nil, false
		}
	}
	return cur, true
}

func cloneMap(in map[string]any) map[string]any {
	out := map[string]any{}
	for k, v := range in {
		out[k] = v
	}
	return out
}

func listOfMaps(v any) ([]map[string]any, bool) {
	switch t := v.(type) {
	case []map[string]any:
		return t, true
	case []any:
		out := make([]map[string]any, 0, len(t))
		for _, item := range t {
			m, ok := item.(map[string]any)
			if !ok {
				return nil, false
			}
			out = append(out, m)
		}
		return out, true
	default:
		return nil, false
	}
}

func anyList(v any) []any {
	switch t := v.(type) {
	case []any:
		return t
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

func first(values ...any) any {
	for _, v := range values {
		if v != nil && fmt.Sprint(v) != "" && fmt.Sprint(v) != "<nil>" {
			return v
		}
	}
	return nil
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
