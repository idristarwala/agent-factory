package obs

import (
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"path/filepath"
	"strings"
	"testing"
)

// casePath lists the packages that handle a case. New code there takes the
// context of the step that called it, so its spans stay in the case's trace.
var casePath = []string{
	"internal/actions", "internal/checks", "internal/codemode", "internal/decide", "internal/discovery", "internal/engine",
	"internal/governance", "internal/images", "internal/investigate", "internal/lessons", "internal/mcp", "internal/observe", "internal/runtime",
	"internal/source", "internal/steward", "internal/streams", "internal/worker", "pkg/target",
}

// freshContexts lists the places that may start from an empty context, with how
// many there are and why. A fallback for a nil ctx parameter needs no entry.
var freshContexts = map[string]struct {
	count  int
	reason string
}{
	"internal/codemode/interp.go":        {1, "runs a script with no outside calls"},
	"internal/discovery/safety.go":       {1, "cleans a text with no outside calls"},
	"internal/engine/pipelines.go":       {1, "runs a script with no outside calls"},
	"internal/observe/triage.go":         {1, "runs a script with no outside calls"},
	"internal/engine/oidc.go":            {1, "signs a person in, outside any case"},
	"internal/engine/pattern_webhook.go": {1, "lives as long as the queue, whose alerts cover many cases"},
	"internal/decide/review.go":          {1, "posts a scheduled review reminder"},
	"internal/images/images.go":          {1, "fetches a picture from a public site, which gets no trace headers"},
	"internal/mcp/client.go":             {2, "closes a session, and listens for as long as the client lives"},
	"internal/mcp/oauth.go":              {1, "reads a token outside any call"},
	"internal/runtime/specialists.go":    {1, "fallback when a caller gives no context"},
	"internal/source/source.go":          {1, "fallback when a caller gives no context"},
	"internal/source/typed_load.go":      {2, "sets up an in-memory database"},
	"internal/discovery/agent.go":        {1, "the helper without a context, used by tests"},
	"internal/source/sql.go":             {1, "the helper without a context, used by tests"},
	"pkg/target/http.go":                 {7, "the public methods that take no context, and the fallback for a nil one"},
	"pkg/target/mcp.go":                  {7, "the public methods that take no context, and the connection at start-up"},
}

func TestTheCasePathPassesItsContextOn(t *testing.T) {
	root := filepath.Join("..", "..")
	found := map[string][]string{}
	for _, dir := range casePath {
		err := filepath.WalkDir(filepath.Join(root, dir), func(path string, entry fs.DirEntry, err error) error {
			if err != nil || entry.IsDir() || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
				return err
			}
			name, err := filepath.Rel(root, path)
			if err != nil {
				return err
			}
			files := token.NewFileSet()
			file, err := parser.ParseFile(files, path, nil, 0)
			if err != nil {
				return err
			}
			for _, pos := range freshContextCalls(file) {
				key := filepath.ToSlash(name)
				found[key] = append(found[key], files.Position(pos).String())
			}
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	for name, places := range found {
		if allowed := freshContexts[name]; len(places) != allowed.count {
			t.Errorf("%s drops the caller's context in %d places and may in %d: %s. Pass ctx on, or use the engine's callContext or baseContext. If the work belongs to no case, add it to freshContexts with a reason.",
				name, len(places), allowed.count, strings.Join(places, ", "))
		}
	}
	for name := range freshContexts {
		if len(found[name]) == 0 {
			t.Errorf("freshContexts lists %s, which no longer starts an empty context", name)
		}
	}
}

// freshContextCalls finds context.Background, context.TODO and http.NewRequest,
// except where a nil ctx is given a default.
func freshContextCalls(file *ast.File) []token.Pos {
	fallback := map[ast.Node]bool{}
	var out []token.Pos
	ast.Inspect(file, func(node ast.Node) bool {
		switch n := node.(type) {
		case *ast.IfStmt:
			if cond, ok := n.Cond.(*ast.BinaryExpr); ok && cond.Op == token.EQL && isIdent(cond.X, "ctx") && isIdent(cond.Y, "nil") {
				for _, statement := range n.Body.List {
					if set, ok := statement.(*ast.AssignStmt); ok && len(set.Rhs) == 1 && isIdent(set.Lhs[0], "ctx") {
						fallback[set.Rhs[0]] = true
					}
				}
			}
		case *ast.CallExpr:
			if fallback[n] {
				return true
			}
			if call, ok := n.Fun.(*ast.SelectorExpr); ok {
				switch {
				case isIdent(call.X, "context") && (call.Sel.Name == "Background" || call.Sel.Name == "TODO"),
					isIdent(call.X, "http") && call.Sel.Name == "NewRequest":
					out = append(out, n.Pos())
				}
			}
		}
		return true
	})
	return out
}

func isIdent(expr ast.Expr, name string) bool {
	ident, ok := expr.(*ast.Ident)
	return ok && ident.Name == name
}
