//go:build ignore

// Command postgres_tests prints a -run pattern for the tests in one package that
// reach DATABASE_URL, directly or through helpers. The Postgres CI job uses it so
// that tests which only open SQLite are not run a second time.
// Usage: go run scripts/postgres_tests.go ./internal/engine
package main

import (
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

func main() {
	if len(os.Args) != 2 {
		fail("usage: postgres_tests <package-dir>")
	}
	names, err := postgresTests(os.Args[1])
	if err != nil {
		fail(err.Error())
	}
	if len(names) == 0 {
		fail("no test in " + os.Args[1] + " uses DATABASE_URL")
	}
	fmt.Printf("^(%s)$\n", strings.Join(names, "|"))
}

func fail(msg string) {
	fmt.Fprintln(os.Stderr, msg)
	os.Exit(1)
}

func postgresTests(dir string) ([]string, error) {
	files, err := filepath.Glob(filepath.Join(dir, "*_test.go"))
	if err != nil {
		return nil, err
	}
	uses := map[string]map[string]bool{}
	reaches := map[string]bool{}
	for _, file := range files {
		parsed, err := parser.ParseFile(token.NewFileSet(), file, nil, 0)
		if err != nil {
			return nil, err
		}
		for _, decl := range parsed.Decls {
			// Methods and same-named helpers in the external test package share
			// an entry. That can only select extra tests, never miss one.
			var names []string
			switch d := decl.(type) {
			case *ast.FuncDecl:
				names = append(names, d.Name.Name)
			case *ast.GenDecl:
				for _, spec := range d.Specs {
					if value, ok := spec.(*ast.ValueSpec); ok {
						for _, id := range value.Names {
							names = append(names, id.Name)
						}
					}
				}
			}
			for _, name := range names {
				if uses[name] == nil {
					uses[name] = map[string]bool{}
				}
				ast.Inspect(decl, func(n ast.Node) bool {
					switch node := n.(type) {
					case *ast.Ident:
						uses[name][node.Name] = true
					case *ast.BasicLit:
						if node.Kind == token.STRING && strings.Contains(node.Value, "DATABASE_URL") {
							reaches[name] = true
						}
					}
					return true
				})
			}
		}
	}
	for changed := true; changed; {
		changed = false
		for name, idents := range uses {
			if reaches[name] {
				continue
			}
			for ident := range idents {
				if reaches[ident] {
					reaches[name], changed = true, true
					break
				}
			}
		}
	}
	var names []string
	for name := range reaches {
		// A fuzz target also runs its seed inputs as an ordinary test.
		test := strings.HasPrefix(name, "Test") && name != "TestMain"
		if test || strings.HasPrefix(name, "Fuzz") {
			names = append(names, name)
		}
	}
	sort.Strings(names)
	return names, nil
}
