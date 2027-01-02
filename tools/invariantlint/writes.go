package main

import (
	"fmt"
	"go/ast"
	"regexp"

	"golang.org/x/tools/go/analysis"
)

var strictWrites = &analysis.Analyzer{
	Name: "strictwrites",
	Doc:  "authorizations, send intents, config activation, decisions, and budget writes happen inside a transaction helper",
	Run:  runStrictWrites,
}

// strictKinds are the records behind a strict boundary. Saving one outside a
// transaction can undo what another worker just wrote, such as "already used".
var strictKinds = map[string]string{
	"authorization": "a single-use authorization",
	"configuration": "a configuration in force",
	"decision":      "a decision",
}

var saveNames = map[string]bool{"Save": true, "save": true, "Put": true}

var strictSQL = regexp.MustCompile(`(?i)\b(INSERT\s+INTO|UPDATE|DELETE\s+FROM)\s+(budget|reservations|decisions_by_proposal)\b`)

func runStrictWrites(pass *analysis.Pass) (any, error) {
	r := newReporter(pass)
	walk(pass, func(n ast.Node, stack []ast.Node) {
		switch n := n.(type) {
		case *ast.CallExpr:
			if !saveNames[calledName(n)] || len(n.Args) < 3 || inTx(pass, stack) {
				return
			}
			kind, ok := stringConst(pass, n.Args[0])
			if !ok {
				return
			}
			if what := strictKinds[kind]; what != "" {
				r.report(n.Pos(), "%s is saved outside a transaction; use PutTx inside Store.Tx, or a store helper", what)
			}
			if kind == "domain" && activatesConfiguration(stack) {
				r.report(n.Pos(), "a configuration is put in force outside a transaction; use Store.PutInForce or Store.ActivateConfiguration")
			}
		case *ast.BasicLit:
			if text, ok := stringConst(pass, n); ok && !inTx(pass, stack) {
				if m := strictSQL.FindStringSubmatch(text); m != nil {
					r.report(n.Pos(), "%s is written outside a transaction", m[2])
				}
			}
		case *ast.AssignStmt:
			for _, e := range n.Rhs {
				if pkg, name := constName(pass, e); pkg == "internal/model" && name == "ActionSent" && !inTx(pass, stack) {
					r.report(e.Pos(), "an action is marked as sent outside a transaction, so a crash could lose the send intent")
				}
			}
		case *ast.KeyValueExpr:
			if pkg, name := constName(pass, n.Value); pkg == "internal/model" && name == "ActionSent" && !inTx(pass, stack) {
				r.report(n.Pos(), "an action is marked as sent outside a transaction, so a crash could lose the send intent")
			}
		}
	})
	return nil, nil
}

// activatesConfiguration says whether the function around a call points a domain
// at another configuration.
func activatesConfiguration(stack []ast.Node) bool {
	found := false
	for _, n := range stack {
		fn, ok := n.(*ast.FuncDecl)
		if !ok {
			continue
		}
		ast.Inspect(fn, func(n ast.Node) bool {
			if assign, ok := n.(*ast.AssignStmt); ok {
				for _, left := range assign.Lhs {
					if sel, ok := left.(*ast.SelectorExpr); ok && sel.Sel.Name == "CurrentConfigurationID" {
						found = true
					}
				}
			}
			return !found
		})
	}
	return found
}

var versionWrites = &analysis.Analyzer{
	Name: "versionwrites",
	Doc:  "a snapshot or configuration never changes after it is made, and a proposal names one configuration",
	Run:  runVersionWrites,
}

// fixedFields are the fields that may only be set where the value is made. A
// snapshot may still be marked as used. A configuration's Instructions are left
// out because prompts are assembled in a local copy that is never saved.
var fixedFields = map[string][]string{
	"Configuration": {
		"ID", "DomainID", "Version", "Goal", "Models", "Tools", "Checks", "Team", "ActiveLessonIDs",
		"PackID", "PackVersion", "CreatedAt", "ParentID", "EvidenceStale",
	},
	"Snapshot": {"ID", "CaseID", "EvidenceIDs", "CreatedAt"},
	"Proposal": {"ID", "CaseID", "SnapshotID", "ConfigurationID"},
}

func runVersionWrites(pass *analysis.Pass) (any, error) {
	r := newReporter(pass)
	walk(pass, func(n ast.Node, stack []ast.Node) {
		switch n := n.(type) {
		case *ast.AssignStmt:
			for _, left := range n.Lhs {
				sel, ok := left.(*ast.SelectorExpr)
				if !ok {
					continue
				}
				for name, fields := range fixedFields {
					if !isNamed(pass.TypesInfo.TypeOf(sel.X), "internal/model", name) || !contains(fields, sel.Sel.Name) {
						continue
					}
					if id, ok := sel.X.(*ast.Ident); !ok || !madeHere(pass, stack, id) {
						r.report(left.Pos(), "this changes %s of a %s that already exists; versions never change, so make a new one", sel.Sel.Name, name)
					}
				}
			}
		case *ast.CompositeLit:
			if !isNamed(pass.TypesInfo.TypeOf(n), "internal/model", "Proposal") || len(n.Elts) == 0 {
				return
			}
			keys := map[string]bool{}
			for _, element := range n.Elts {
				if kv, ok := element.(*ast.KeyValueExpr); ok {
					keys[fmt.Sprint(kv.Key)] = true
				}
			}
			if keys["CaseID"] && !keys["ConfigurationID"] {
				r.report(n.Pos(), "a proposal must name the configuration that made it")
			}
		}
	})
	return nil, nil
}

// madeHere says whether the function around an assignment made the variable from
// a literal, and never loaded an existing value into it.
func madeHere(pass *analysis.Pass, stack []ast.Node, id *ast.Ident) bool {
	target := pass.TypesInfo.ObjectOf(id)
	made, loaded := false, false
	for _, n := range stack {
		fn, ok := n.(*ast.FuncDecl)
		if !ok {
			continue
		}
		ast.Inspect(fn, func(n ast.Node) bool {
			assign, ok := n.(*ast.AssignStmt)
			if !ok {
				return true
			}
			for i, left := range assign.Lhs {
				name, ok := left.(*ast.Ident)
				if !ok || pass.TypesInfo.ObjectOf(name) != target {
					continue
				}
				if len(assign.Rhs) != len(assign.Lhs) {
					loaded = true
				} else if _, ok := ast.Unparen(assign.Rhs[i]).(*ast.CompositeLit); ok {
					made = true
				} else {
					loaded = true
				}
			}
			return true
		})
	}
	return made && !loaded
}

var claimLocks = &analysis.Analyzer{
	Name: "claimlocks",
	Doc:  "choosing work from the queue uses the shared lock clause",
	Run:  runClaimLocks,
}

var queueRead = regexp.MustCompile(`(?is)\bSELECT\b.*\bFROM\s+work_queue\b.*'ready'`)

func runClaimLocks(pass *analysis.Pass) (any, error) {
	r := newReporter(pass)
	for _, file := range pass.Files {
		for _, decl := range file.Decls {
			fn, ok := decl.(*ast.FuncDecl)
			if !ok || fn.Body == nil {
				continue
			}
			var read ast.Node
			leases, locks := false, false
			ast.Inspect(fn, func(n ast.Node) bool {
				switch n := n.(type) {
				case *ast.BasicLit:
					if text, ok := stringConst(pass, n); ok {
						if queueRead.MatchString(text) {
							read = n
						}
						leases = leases || text == "leased"
					}
				case *ast.CallExpr:
					locks = locks || calledName(n) == "workClaimSuffix"
				}
				return true
			})
			if read != nil && leases && !locks {
				r.report(read.Pos(), "this claims work without workClaimSuffix, so two PostgreSQL workers can take the same item")
			}
		}
	}
	return nil, nil
}
