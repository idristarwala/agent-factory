package main

import (
	"go/ast"
	"go/constant"
	"go/token"
	"go/types"
	"regexp"
	"strings"

	"golang.org/x/tools/go/analysis"
	"golang.org/x/tools/go/ast/inspector"
)

const modulePath = "github.com/idristarwala/agent-factory/"

var allowPattern = regexp.MustCompile(`^//invariant:allow (\w+)(?: -- (.*))?$`)

// reporter drops findings in tests and findings that a comment allows.
type reporter struct {
	pass    *analysis.Pass
	allowed map[string]map[int]bool
}

func newReporter(pass *analysis.Pass) *reporter {
	r := &reporter{pass: pass, allowed: map[string]map[int]bool{}}
	for _, file := range pass.Files {
		for _, group := range file.Comments {
			for _, comment := range group.List {
				if m := allowPattern.FindStringSubmatch(comment.Text); m != nil && m[1] == pass.Analyzer.Name {
					at := pass.Fset.Position(comment.Pos())
					if r.allowed[at.Filename] == nil {
						r.allowed[at.Filename] = map[int]bool{}
					}
					r.allowed[at.Filename][at.Line] = true
				}
			}
		}
	}
	return r
}

func (r *reporter) report(pos token.Pos, format string, args ...any) {
	at := r.pass.Fset.Position(pos)
	lines := r.allowed[at.Filename]
	if strings.HasSuffix(at.Filename, "_test.go") || lines[at.Line] || lines[at.Line-1] {
		return
	}
	r.pass.Reportf(pos, format, args...)
}

// localPath is the package path inside this module, such as internal/store.
func localPath(pkg *types.Package) string {
	if pkg == nil {
		return ""
	}
	// Vet names a package that is compiled with its tests "path [path.test]".
	path, _, _ := strings.Cut(pkg.Path(), " ")
	return strings.TrimPrefix(path, modulePath)
}

// walk visits every node together with the nodes around it, outermost first.
func walk(pass *analysis.Pass, visit func(n ast.Node, stack []ast.Node)) {
	inspector.New(pass.Files).WithStack(nil, func(n ast.Node, push bool, stack []ast.Node) bool {
		if push {
			visit(n, stack)
		}
		return true
	})
}

func stringConst(pass *analysis.Pass, e ast.Expr) (string, bool) {
	tv, ok := pass.TypesInfo.Types[e]
	if !ok || tv.Value == nil || tv.Value.Kind() != constant.String {
		return "", false
	}
	return constant.StringVal(tv.Value), true
}

// constName is the name of the constant that e refers to, and its package.
func constName(pass *analysis.Pass, e ast.Expr) (pkg, name string) {
	var id *ast.Ident
	switch e := ast.Unparen(e).(type) {
	case *ast.Ident:
		id = e
	case *ast.SelectorExpr:
		id = e.Sel
	default:
		return "", ""
	}
	if c, ok := pass.TypesInfo.Uses[id].(*types.Const); ok {
		return localPath(c.Pkg()), c.Name()
	}
	return "", ""
}

func isNamed(t types.Type, pkg, name string) bool {
	if p, ok := t.(*types.Pointer); ok {
		t = p.Elem()
	}
	named, ok := types.Unalias(t).(*types.Named)
	return ok && named.Obj().Name() == name && named.Obj().Pkg() != nil && localPath(named.Obj().Pkg()) == pkg
}

// inTx says whether the code runs inside a transaction helper: a function around
// it receives the transaction.
func inTx(pass *analysis.Pass, stack []ast.Node) bool {
	for _, n := range stack {
		var ft *ast.FuncType
		switch n := n.(type) {
		case *ast.FuncLit:
			ft = n.Type
		case *ast.FuncDecl:
			ft = n.Type
		default:
			continue
		}
		for _, field := range ft.Params.List {
			if t := pass.TypesInfo.TypeOf(field.Type); t != nil && isNamed(t, "database/sql", "Tx") {
				return true
			}
		}
	}
	return false
}

func calledName(call *ast.CallExpr) string {
	switch f := ast.Unparen(call.Fun).(type) {
	case *ast.Ident:
		return f.Name
	case *ast.SelectorExpr:
		return f.Sel.Name
	}
	return ""
}

var allowComments = &analysis.Analyzer{
	Name: "allowcomments",
	Doc:  "every invariant:allow comment names a rule and gives a reason",
	Run: func(pass *analysis.Pass) (any, error) {
		names := map[string]bool{}
		for _, name := range ruleNames {
			names[name] = true
		}
		for _, file := range pass.Files {
			for _, group := range file.Comments {
				for _, comment := range group.List {
					if !strings.HasPrefix(comment.Text, "//invariant:") {
						continue
					}
					m := allowPattern.FindStringSubmatch(comment.Text)
					switch {
					case m == nil:
						pass.Reportf(comment.Pos(), "write //invariant:allow <rule> -- <reason>")
					case !names[m[1]]:
						pass.Reportf(comment.Pos(), "no invariant rule is called %s", m[1])
					case strings.TrimSpace(m[2]) == "":
						pass.Reportf(comment.Pos(), "this exception needs a reason after --")
					}
				}
			}
		}
		return nil, nil
	},
}

// ruleNames is separate from analyzers because allowComments is one of them.
var ruleNames = []string{"evidencestates", "strictwrites", "versionwrites", "claimlocks", "layering", "domainnames", "forecastlabels"}
