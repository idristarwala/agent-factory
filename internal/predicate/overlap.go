package predicate

import (
	"fmt"
	"strings"
)

const maxDNFClauses = 512

// Overlap reports whether two predicates can both hold for some assignment.
// If disjointness cannot be proved, Overlap returns true so collisions stay visible.
func Overlap(left, right Expr) bool {
	if left.Op == "true" || right.Op == "true" || left.Op == "" || right.Op == "" {
		return true
	}
	leftDNF, leftCapped := dnf(left)
	rightDNF, rightCapped := dnf(right)
	if leftCapped || rightCapped {
		return true
	}
	for _, a := range leftDNF {
		for _, b := range rightDNF {
			if conjunctionSAT(append(append([]Expr{}, a...), b...)) {
				return true
			}
		}
	}
	return false
}

// ScopeOverlap converts legacy or composed scopes and tests satisfiability.
func ScopeOverlap(left, right map[string]any) bool {
	if left == nil || right == nil {
		return true
	}
	lk, _ := left["kind"].(string)
	rk, _ := right["kind"].(string)
	if lk == "all" || lk == "domain" || rk == "all" || rk == "domain" {
		return true
	}
	if (lk == "case" || rk == "case") && !composed(left) && !composed(right) {
		if lk == "case" && rk == "case" {
			return fmt.Sprint(left["case_id"]) == fmt.Sprint(right["case_id"])
		}
		return true
	}
	lexpr, lerr := Parse(left)
	rexpr, rerr := Parse(right)
	if lerr != nil || rerr != nil {
		return legacyOverlap(left, right)
	}
	return Overlap(lexpr, rexpr)
}

func composed(scope map[string]any) bool {
	if scope == nil {
		return false
	}
	for _, key := range []string{"all", "any", "not", "every", "some", "count", "distinct", "op"} {
		if _, ok := scope[key]; ok {
			return true
		}
	}
	return false
}

func legacyOverlap(left, right map[string]any) bool {
	lk, _ := left["kind"].(string)
	rk, _ := right["kind"].(string)
	if lk == "all" || lk == "domain" || rk == "all" || rk == "domain" {
		return true
	}
	if lk == "case" || rk == "case" {
		return fmt.Sprint(left["case_id"]) == fmt.Sprint(right["case_id"])
	}
	if fmt.Sprint(left["field"]) != fmt.Sprint(right["field"]) {
		// One record can match both, because they constrain different fields.
		return true
	}
	return (fmt.Sprint(left["equals"]) == fmt.Sprint(right["equals"]) || left["equals"] == nil || right["equals"] == nil)
}

func dnf(expr Expr) ([][]Expr, bool) {
	switch expr.Op {
	case "true":
		return [][]Expr{{}}, false
	case "all":
		out := [][]Expr{{}}
		for _, child := range expr.All {
			next := [][]Expr{}
			childDNF, capped := dnf(child)
			if capped {
				return nil, true
			}
			for _, prefix := range out {
				for _, piece := range childDNF {
					next = append(next, append(append([]Expr{}, prefix...), piece...))
					if len(next) > maxDNFClauses {
						return nil, true
					}
				}
			}
			out = next
		}
		return out, false
	case "any":
		var out [][]Expr
		for _, child := range expr.Any {
			childDNF, capped := dnf(child)
			if capped {
				return nil, true
			}
			out = append(out, childDNF...)
			if len(out) > maxDNFClauses {
				return nil, true
			}
		}
		if len(out) == 0 {
			return [][]Expr{{}}, false
		}
		return out, false
	case "not":
		if expr.Not == nil {
			return [][]Expr{{}}, false
		}
		inner, capped := dnf(*expr.Not)
		if capped {
			return nil, true
		}
		return negateDNF(inner)
	default:
		return [][]Expr{{expr}}, false
	}
}

func negateDNF(in [][]Expr) ([][]Expr, bool) {
	// ¬(A ∨ B) = ¬A ∧ ¬B. ¬(p ∧ q) = ¬p ∨ ¬q.
	if len(in) == 0 {
		return [][]Expr{{}}, false
	}
	out := [][]Expr{{}}
	for _, conj := range in {
		var negated [][]Expr
		if len(conj) == 0 {
			negated = [][]Expr{{Expr{Op: "false"}}}
		}
		for _, lit := range conj {
			negated = append(negated, []Expr{negateLit(lit)})
		}
		next := [][]Expr{}
		for _, prefix := range out {
			for _, piece := range negated {
				next = append(next, append(append([]Expr{}, prefix...), piece...))
				if len(next) > maxDNFClauses {
					return nil, true
				}
			}
		}
		out = next
	}
	return out, false
}

func negateLit(expr Expr) Expr {
	switch expr.Op {
	case "eq":
		return Expr{Op: "neq", Field: expr.Field, Value: expr.Value, Right: expr.Right, Tolerance: expr.Tolerance}
	case "neq":
		return Expr{Op: "eq", Field: expr.Field, Value: expr.Value, Right: expr.Right, Tolerance: expr.Tolerance}
	case "gt":
		return Expr{Op: "lte", Field: expr.Field, Value: expr.Value}
	case "gte":
		return Expr{Op: "lt", Field: expr.Field, Value: expr.Value}
	case "lt":
		return Expr{Op: "gte", Field: expr.Field, Value: expr.Value}
	case "lte":
		return Expr{Op: "gt", Field: expr.Field, Value: expr.Value}
	case "present", "required", "nonempty":
		return Expr{Op: "missing", Field: expr.Field}
	case "missing", "absent":
		return Expr{Op: "present", Field: expr.Field}
	default:
		return Expr{Op: "not", Not: &expr}
	}
}

func canonField(field string) string {
	field = strings.TrimSpace(field)
	if field == "" {
		return field
	}
	if ns, rest := splitNS(field); ns != "" {
		if rest == "" {
			return ns
		}
		return ns + "." + rest
	}
	return "evidence." + field
}

func conjunctionSAT(lits []Expr) bool {
	eq := map[string]string{}
	neq := map[string]map[string]bool{}
	present := map[string]bool{}
	missing := map[string]bool{}
	lower := map[string]bound{}
	upper := map[string]bound{}
	inset := map[string]map[string]bool{}
	for _, lit := range lits {
		if lit.Op == "false" {
			return false
		}
		if lit.Op == "not" || lit.Op == "every" || lit.Op == "some" || lit.Op == "count" || lit.Op == "distinct" || lit.Op == "pattern" || lit.Op == "regex" {
			continue
		}
		if lit.Right != "" {
			// Field-to-field comparisons stay potentially satisfiable.
			continue
		}
		field := canonField(lit.Field)
		if field == "" {
			continue
		}
		switch lit.Op {
		case "eq":
			if tol, ok := asFloat(lit.Tolerance); ok && tol > 0 {
				if n, nok := asFloat(lit.Value); nok {
					lower[field] = tighterLower(lower[field], bound{n: n - tol, set: true})
					upper[field] = tighterUpper(upper[field], bound{n: n + tol, set: true})
					present[field] = true
					break
				}
			}
			val := fmt.Sprint(lit.Value)
			if prev, ok := eq[field]; ok && prev != val {
				return false
			}
			if neq[field][val] {
				return false
			}
			if allowed, ok := inset[field]; ok && !allowed[val] {
				return false
			}
			eq[field] = val
			present[field] = true
		case "neq":
			val := fmt.Sprint(lit.Value)
			if prev, ok := eq[field]; ok && prev == val {
				return false
			}
			if neq[field] == nil {
				neq[field] = map[string]bool{}
			}
			neq[field][val] = true
		case "present", "required", "nonempty":
			if missing[field] {
				return false
			}
			present[field] = true
		case "missing", "absent":
			if present[field] {
				return false
			}
			missing[field] = true
		case "gt", "gte", "lt", "lte":
			n, ok := asFloat(lit.Value)
			if !ok {
				continue
			}
			switch lit.Op {
			case "gt":
				lower[field] = tighterLower(lower[field], bound{n: n, strict: true, set: true})
			case "gte":
				lower[field] = tighterLower(lower[field], bound{n: n, set: true})
			case "lt":
				upper[field] = tighterUpper(upper[field], bound{n: n, strict: true, set: true})
			case "lte":
				upper[field] = tighterUpper(upper[field], bound{n: n, set: true})
			}
		case "in", "enum":
			if len(lit.Values) == 0 {
				return false
			}
			next := map[string]bool{}
			for _, item := range lit.Values {
				next[fmt.Sprint(item)] = true
			}
			if prev, ok := inset[field]; ok {
				inter := map[string]bool{}
				for val := range prev {
					if next[val] {
						inter[val] = true
					}
				}
				if len(inter) == 0 {
					return false
				}
				inset[field] = inter
			} else {
				inset[field] = next
			}
			if eqv, ok := eq[field]; ok && !inset[field][eqv] {
				return false
			}
			present[field] = true
		}
		if missing[field] && present[field] {
			return false
		}
		if lo, hi := lower[field], upper[field]; lo.set && hi.set {
			if lo.n > hi.n || (lo.n == hi.n && (lo.strict || hi.strict)) {
				return false
			}
		}
		if val, ok := eq[field]; ok {
			if n, nok := asFloat(val); nok {
				if lo := lower[field]; lo.set && (n < lo.n || (n == lo.n && lo.strict)) {
					return false
				}
				if hi := upper[field]; hi.set && (n > hi.n || (n == hi.n && hi.strict)) {
					return false
				}
			}
		}
	}
	return true
}

type bound struct {
	n      float64
	strict bool
	set    bool
}

func tighterLower(cur, next bound) bound {
	if !cur.set {
		return next
	}
	if next.n > cur.n || (next.n == cur.n && next.strict) {
		return next
	}
	return cur
}

func tighterUpper(cur, next bound) bound {
	if !cur.set {
		return next
	}
	if next.n < cur.n || (next.n == cur.n && next.strict) {
		return next
	}
	return cur
}

// Namespace reports the strict namespace of a field path.
func Namespace(path string) string {
	ns, _ := splitNS(strings.TrimSpace(path))
	return ns
}
