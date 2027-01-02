package main

import (
	"fmt"
	"go/ast"
	"go/token"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"

	"golang.org/x/tools/go/analysis"
)

var domainNames = &analysis.Analyzer{
	Name: "domainnames",
	Doc:  "the foundation in internal/ contains no names from one field of work",
	Run:  runDomainNames,
}

// domainFolders hold one folder per domain. The names of the folders with a
// domain definition are the names that must not appear in internal/.
var domainFolders = []string{"examples", "benchmarks/phase13/domains"}

// starterPackages run the shipped examples by name. They are not the foundation.
var starterPackages = map[string]bool{"internal/eval": true, "internal/quickstart": true}

// catalogFiles list the packs that a benchmark runs. They do not branch on them.
var catalogFiles = map[string]bool{"internal/engine/proveit.go": true}

// genericDomains are names of domains that are also ordinary words for what the
// foundation does.
var genericDomains = map[string]bool{"pattern-discovery": true}

var notLetters = regexp.MustCompile(`[^a-z0-9]+`)

func squash(s string) string { return notLetters.ReplaceAllString(strings.ToLower(s), "") }

var rootNames sync.Map

func readDomainNames(file string) ([]string, error) {
	dir := filepath.Dir(file)
	for {
		if _, err := os.Stat(filepath.Join(dir, "go.mod")); err == nil {
			break
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return nil, fmt.Errorf("no go.mod above %s", file)
		}
		dir = parent
	}
	if names, ok := rootNames.Load(dir); ok {
		return names.([]string), nil
	}
	var names []string
	for _, folder := range domainFolders {
		entries, err := os.ReadDir(filepath.Join(dir, folder))
		if err != nil {
			return nil, err
		}
		for _, entry := range entries {
			if !entry.IsDir() || genericDomains[entry.Name()] {
				continue
			}
			// The same file names as the domain loader.
			for _, definition := range []string{"domain.yaml", "domain.yml", "domain.json"} {
				if _, err := os.Stat(filepath.Join(dir, folder, entry.Name(), definition)); err == nil {
					names = append(names, entry.Name())
					break
				} else if !os.IsNotExist(err) {
					return nil, err
				}
			}
		}
	}
	sort.Strings(names)
	rootNames.Store(dir, names)
	return names, nil
}

func runDomainNames(pass *analysis.Pass) (any, error) {
	path := localPath(pass.Pkg)
	if !strings.HasPrefix(path, "internal/") || starterPackages[path] || strings.HasSuffix(path, ".test") || len(pass.Files) == 0 {
		return nil, nil
	}
	names, err := readDomainNames(pass.Fset.Position(pass.Files[0].Pos()).Filename)
	if err != nil {
		return nil, err
	}
	r := newReporter(pass)
	check := func(pos token.Pos, text string) {
		if catalogFiles[path+"/"+filepath.Base(pass.Fset.Position(pos).Filename)] {
			return
		}
		text = squash(text)
		for _, name := range names {
			if strings.Contains(text, squash(name)) {
				r.report(pos, "%q is the name of a domain; the foundation works for every domain", name)
			}
		}
	}
	walk(pass, func(n ast.Node, _ []ast.Node) {
		switch n := n.(type) {
		case *ast.Ident:
			check(n.Pos(), n.Name)
		case *ast.BasicLit:
			if n.Kind == token.STRING {
				check(n.Pos(), n.Value)
			}
		}
	})
	return nil, nil
}

var forecastLabels = &analysis.Analyzer{
	Name: "forecastlabels",
	Doc:  "a Go forecasting fallback is reported as go-fallback and never as the library it stands in for",
	Run:  runForecastLabels,
}

var forecastLibraries = regexp.MustCompile(`(?i)statsforecast|lightgbm|chronos|timesfm`)

func runForecastLabels(pass *analysis.Pass) (any, error) {
	if !strings.HasPrefix(localPath(pass.Pkg), "internal/") {
		return nil, nil
	}
	r := newReporter(pass)
	walk(pass, func(n ast.Node, _ []ast.Node) {
		switch n := n.(type) {
		case *ast.CompositeLit:
			fields := map[string]ast.Expr{}
			for _, element := range n.Elts {
				if kv, ok := element.(*ast.KeyValueExpr); ok {
					fields[fieldName(pass, kv.Key)] = kv.Value
				}
			}
			checkForecastLabel(pass, r, fields["engine"])
			checkForecastLabel(pass, r, fields["model"])
			if id, ok := fields["fallback"].(*ast.Ident); ok && id.Name == "true" {
				if text, known := leadingText(pass, fields["engine"]); known && text != "go-fallback" || fields["engine"] == nil {
					r.report(n.Pos(), "a fallback result must set the engine to go-fallback")
				}
				if text, known := leadingText(pass, fields["model"]); known && !strings.HasPrefix(text, "go-fallback") {
					r.report(fields["model"].Pos(), "the model of a fallback result must start with go-fallback")
				}
			}
		case *ast.AssignStmt:
			if len(n.Lhs) != len(n.Rhs) {
				return
			}
			for i, left := range n.Lhs {
				name := ""
				switch left := left.(type) {
				case *ast.SelectorExpr:
					name = fieldName(pass, left.Sel)
				case *ast.IndexExpr:
					name = fieldName(pass, left.Index)
				}
				if name == "engine" || name == "model" {
					checkForecastLabel(pass, r, n.Rhs[i])
				}
			}
		}
	})
	return nil, nil
}

// fieldName gives a struct field and a map key the same name.
func fieldName(pass *analysis.Pass, e ast.Expr) string {
	name := ""
	if id, ok := e.(*ast.Ident); ok {
		name = id.Name
	} else if text, ok := stringConst(pass, e); ok {
		name = text
	}
	return strings.TrimSuffix(squash(name), "name")
}

// leadingText is the known start of a string: "go-fallback-" + model starts with go-fallback-.
func leadingText(pass *analysis.Pass, e ast.Expr) (string, bool) {
	if e == nil {
		return "", false
	}
	if text, ok := stringConst(pass, e); ok {
		return text, true
	}
	if b, ok := ast.Unparen(e).(*ast.BinaryExpr); ok && b.Op == token.ADD {
		return leadingText(pass, b.X)
	}
	return "", false
}

func checkForecastLabel(pass *analysis.Pass, r *reporter, e ast.Expr) {
	if text, ok := leadingText(pass, e); ok && forecastLibraries.MatchString(text) {
		r.report(e.Pos(), "Go code reports a forecast as %q; only the Python sidecar or an HTTP adapter may return that name", text)
	}
}
