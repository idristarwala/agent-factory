package main

import (
	"go/ast"
	"go/token"
	"sort"
	"strings"

	"golang.org/x/tools/go/analysis"
)

var evidenceStates = &analysis.Analyzer{
	Name: "evidencestates",
	Doc:  "evidence that is unknown or failed is never treated as absent",
	Run:  runEvidenceStates,
}

const (
	present = "EvidencePresent"
	absent  = "EvidenceAbsent"
	unknown = "EvidenceUnknown"
	failed  = "EvidenceFailed"
)

func evidenceState(pass *analysis.Pass, e ast.Expr) string {
	if pkg, name := constName(pass, e); pkg == "internal/model" && strings.HasPrefix(name, "Evidence") {
		switch name {
		case present, absent, unknown, failed:
			return name
		}
	}
	return ""
}

// mixesAbsent says whether absent shares a branch with only one of the two
// states that mean "we do not know". Naming all three is a plain "no value".
func mixesAbsent(states map[string]bool) bool {
	return states[absent] && states[unknown] != states[failed]
}

func runEvidenceStates(pass *analysis.Pass) (any, error) {
	r := newReporter(pass)
	walk(pass, func(n ast.Node, stack []ast.Node) {
		switch n := n.(type) {
		case *ast.SwitchStmt:
			checkEvidenceSwitch(pass, r, n)
		case *ast.BinaryExpr:
			// Look at a whole a || b || c once, from its outermost node.
			if outer, ok := stack[max(len(stack)-2, 0)].(*ast.BinaryExpr); n.Op == token.LOR && !(ok && outer.Op == token.LOR) {
				for _, states := range comparedStates(pass, n) {
					if mixesAbsent(states) {
						r.report(n.Pos(), "this condition treats absent evidence like unknown or failed evidence")
					}
				}
			}
		case *ast.IfStmt:
			if reason := notKnownCondition(pass, n.Cond); reason != "" {
				reportAbsentIn(pass, r, n.Body, reason)
			}
		}
	})
	return nil, nil
}

func checkEvidenceSwitch(pass *analysis.Pass, r *reporter, sw *ast.SwitchStmt) {
	if sw.Tag == nil || !isNamed(pass.TypesInfo.TypeOf(sw.Tag), "internal/model", "EvidenceStatus") {
		return
	}
	seen := map[string]bool{}
	for _, stmt := range sw.Body.List {
		clause := stmt.(*ast.CaseClause)
		states := map[string]bool{}
		for _, e := range clause.List {
			if s := evidenceState(pass, e); s != "" {
				states[s], seen[s] = true, true
			}
		}
		if mixesAbsent(states) {
			r.report(clause.Pos(), "this case treats absent evidence like unknown or failed evidence")
		}
		if (states[unknown] || states[failed]) && !states[absent] {
			for _, s := range clause.Body {
				reportAbsentIn(pass, r, s, "evidence is unknown or failed")
			}
		}
	}
	var missing []string
	for _, s := range []string{present, absent, unknown, failed} {
		if !seen[s] {
			missing = append(missing, s)
		}
	}
	sort.Strings(missing)
	if len(missing) > 0 {
		r.report(sw.Pos(), "this switch over evidence states has no case for %s", strings.Join(missing, ", "))
	}
}

// comparedStates collects x == State for each x in a chain of ||.
func comparedStates(pass *analysis.Pass, e ast.Expr) map[string]map[string]bool {
	out := map[string]map[string]bool{}
	var visit func(ast.Expr)
	visit = func(e ast.Expr) {
		b, ok := ast.Unparen(e).(*ast.BinaryExpr)
		if !ok {
			return
		}
		if b.Op == token.LOR {
			visit(b.X)
			visit(b.Y)
			return
		}
		if b.Op != token.EQL {
			return
		}
		subject, state := b.X, evidenceState(pass, b.Y)
		if state == "" {
			subject, state = b.Y, evidenceState(pass, b.X)
		}
		if state == "" {
			return
		}
		key := exprText(subject)
		if out[key] == nil {
			out[key] = map[string]bool{}
		}
		out[key][state] = true
	}
	visit(e)
	return out
}

func exprText(e ast.Expr) string {
	switch e := ast.Unparen(e).(type) {
	case *ast.Ident:
		return e.Name
	case *ast.SelectorExpr:
		return exprText(e.X) + "." + e.Sel.Name
	case *ast.IndexExpr:
		return exprText(e.X) + "[" + exprText(e.Index) + "]"
	}
	return "?"
}

// notKnownCondition explains why a branch runs without knowing the answer.
func notKnownCondition(pass *analysis.Pass, cond ast.Expr) string {
	for _, states := range comparedStates(pass, cond) {
		if (states[unknown] || states[failed]) && !states[absent] {
			return "evidence is unknown or failed"
		}
	}
	if b, ok := ast.Unparen(cond).(*ast.BinaryExpr); ok && b.Op == token.NEQ {
		if id, ok := b.Y.(*ast.Ident); ok && id.Name == "nil" && pass.TypesInfo.TypeOf(b.X) != nil && pass.TypesInfo.TypeOf(b.X).String() == "error" {
			return "the lookup returned an error"
		}
	}
	return ""
}

func reportAbsentIn(pass *analysis.Pass, r *reporter, body ast.Node, reason string) {
	ast.Inspect(body, func(n ast.Node) bool {
		if e, ok := n.(ast.Expr); ok {
			if evidenceState(pass, e) == absent {
				r.report(e.Pos(), "%s here, so the result must not be absent", reason)
				return false
			}
			if call, ok := e.(*ast.CallExpr); ok && calledName(call) == "absentLookup" {
				r.report(e.Pos(), "%s here, so the result must not be absent", reason)
			}
		}
		return true
	})
}
