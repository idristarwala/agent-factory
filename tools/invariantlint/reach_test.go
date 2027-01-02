package main

import (
	"fmt"
	"go/types"
	"sort"
	"strings"
	"testing"

	"golang.org/x/tools/go/packages"
	"golang.org/x/tools/go/ssa"
	"golang.org/x/tools/go/ssa/ssautil"
)

// callGraph answers "can this function end up in that one?" across packages.
// A call through an interface goes to every method in this module that fits, and
// a function that is only passed around counts as called. So a missing path is
// certain within this module, and a path that is found may be impossible at run time.
type callGraph struct {
	// funcs finds a function by name. Wrappers that the compiler adds can share
	// the name of the function that they wrap, so all lists every function.
	funcs map[string]*ssa.Function
	all   []*ssa.Function
	edges map[*ssa.Function][]*ssa.Function
}

func funcName(fn *ssa.Function) string {
	return strings.ReplaceAll(fn.String(), modulePath, "")
}

func loadGraph(t *testing.T, dir string, patterns ...string) *callGraph {
	t.Helper()
	cfg := &packages.Config{Mode: packages.LoadSyntax | packages.NeedModule, Dir: dir}
	pkgs, err := packages.Load(cfg, patterns...)
	if err != nil {
		t.Fatal(err)
	}
	if packages.PrintErrors(pkgs) > 0 || len(pkgs) == 0 {
		t.Fatal("packages did not load")
	}
	prog, _ := ssautil.Packages(pkgs, ssa.InstantiateGenerics)
	prog.Build()
	g := &callGraph{funcs: map[string]*ssa.Function{}, edges: map[*ssa.Function][]*ssa.Function{}}
	byName := map[string][]*ssa.Function{}
	for fn := range ssautil.AllFunctions(prog) {
		if fn.Blocks == nil {
			continue
		}
		g.all = append(g.all, fn)
		if name := funcName(fn); g.funcs[name] == nil || fn.Synthetic == "" {
			g.funcs[name] = fn
		}
		if fn.Signature.Recv() != nil {
			byName[fn.Name()] = append(byName[fn.Name()], fn)
		}
	}
	for _, fn := range g.all {
		seen := map[*ssa.Function]bool{}
		add := func(to *ssa.Function) {
			if to != nil && !seen[to] {
				seen[to] = true
				g.edges[fn] = append(g.edges[fn], to)
			}
		}
		for _, block := range fn.Blocks {
			for _, instr := range block.Instrs {
				if call, ok := instr.(ssa.CallInstruction); ok && call.Common().IsInvoke() {
					iface, _ := call.Common().Value.Type().Underlying().(*types.Interface)
					for _, method := range byName[call.Common().Method.Name()] {
						if iface != nil && types.Implements(method.Signature.Recv().Type(), iface) {
							add(method)
						}
					}
				}
				for _, operand := range instr.Operands(nil) {
					if to, ok := (*operand).(*ssa.Function); ok {
						add(to)
					}
				}
			}
		}
	}
	return g
}

// path returns the calls from one function to the first one that stop accepts.
func (g *callGraph) path(from *ssa.Function, stop func(*ssa.Function) bool) []string {
	came := map[*ssa.Function]*ssa.Function{from: nil}
	queue := []*ssa.Function{from}
	for len(queue) > 0 {
		fn := queue[0]
		queue = queue[1:]
		if fn != from && stop(fn) {
			var out []string
			for at := fn; at != nil; at = came[at] {
				out = append([]string{funcName(at)}, out...)
			}
			return out
		}
		next := append([]*ssa.Function{}, g.edges[fn]...)
		sort.Slice(next, func(i, j int) bool { return funcName(next[i]) < funcName(next[j]) })
		for _, to := range next {
			if _, ok := came[to]; !ok {
				came[to] = fn
				queue = append(queue, to)
			}
		}
	}
	return nil
}

// matching lists the named function, or every method when the name ends in ".*".
func (g *callGraph) matching(name string) []string {
	if !strings.HasSuffix(name, ".*") {
		if g.funcs[name] == nil {
			return nil
		}
		return []string{name}
	}
	var out []string
	for full, fn := range g.funcs {
		if fn.Parent() == nil && strings.HasPrefix(full, strings.TrimSuffix(name, "*")) {
			out = append(out, full)
		}
	}
	sort.Strings(out)
	return out
}

// reachRule says that no source may end up in a target.
type reachRule struct {
	name    string
	sources []string
	targets []string
	// through lists functions that stop the search, with the reason.
	through map[string]string
}

func (g *callGraph) broken(rule reachRule) ([]string, error) {
	targets := map[*ssa.Function]bool{}
	for _, name := range rule.targets {
		found := false
		for _, fn := range g.all {
			if funcName(fn) == name || strings.HasPrefix(name, "*.") && fn.Signature.Recv() != nil && fn.Name() == name[2:] {
				targets[fn], found = true, true
			}
		}
		if !found {
			return nil, fmt.Errorf("%s: no function %s; it was renamed, so update the rule", rule.name, name)
		}
	}
	cut := &callGraph{funcs: g.funcs, all: g.all, edges: map[*ssa.Function][]*ssa.Function{}}
	for fn, to := range g.edges {
		if rule.through[funcName(fn)] == "" {
			cut.edges[fn] = to
		}
	}
	var problems []string
	for _, source := range rule.sources {
		names := g.matching(source)
		if len(names) == 0 {
			return nil, fmt.Errorf("%s: no function %s; it was renamed, so update the rule", rule.name, source)
		}
		for _, name := range names {
			if path := cut.path(g.funcs[name], func(fn *ssa.Function) bool { return targets[fn] }); path != nil {
				problems = append(problems, rule.name+": "+strings.Join(path, " -> "))
			}
		}
	}
	for name := range rule.through {
		if g.funcs[name] == nil {
			return nil, fmt.Errorf("%s: no function %s; it was renamed, so update the rule", rule.name, name)
		}
	}
	return problems, nil
}

const (
	engineFactory = "(*internal/engine.Factory)."
	governanceSvc = "(*internal/governance.Service)."
	lessonsSvc    = "(*internal/lessons.Service)."
	runner        = "(*internal/runtime.Runner)."
	actionsSvc    = "(*internal/actions.Service)."
)

// Functions that give somebody or something more power. Each needs a person.
var grants = []string{
	governanceSvc + "GrantStanding", governanceSvc + "ExtendFreedom",
	engineFactory + "RegisterPerson", engineFactory + "IssueToken", engineFactory + "IssueNamedToken", engineFactory + "SetActorToken",
	engineFactory + "SetSpending", engineFactory + "SetExecutionMode",
	actionsSvc + "Authorize", actionsSvc + "Cosign",
}

func TestReach(t *testing.T) {
	g := loadGraph(t, "../..", "./internal/...", "./pkg/...")
	for _, rule := range []reachRule{
		{
			name:    "Explain reads the record and never asks a model",
			sources: []string{engineFactory + "Explain"},
			targets: []string{"*.Complete"},
		},
		{
			name:    "recovery never sends an outside action again",
			sources: []string{engineFactory + "Recover"},
			targets: []string{"*.Send", "*.SendContext"},
		},
		{
			name: "feedback, lessons, rules, and model output never widen authority",
			sources: []string{
				lessonsSvc + "*", runner + "*",
				governanceSvc + "SupplyRule", governanceSvc + "ApproveRule", governanceSvc + "SuppliedRule",
			},
			targets: grants,
			through: map[string]string{
				engineFactory + "adoptDefinition": "it registers no people, which AdoptedDesignsAddNobody below checks",
				engineFactory + "stewardScratch":  "it builds a throwaway factory in its own temporary database",
			},
		},
	} {
		problems, err := g.broken(rule)
		if err != nil {
			t.Error(err)
		}
		for _, problem := range problems {
			t.Error(problem)
		}
	}

	t.Run("AdoptedDesignsAddNobody", func(t *testing.T) {
		const load = engineFactory + "LoadDomainDefinitionFromAPI"
		calls := 0
		for _, block := range g.funcs[engineFactory+"adoptDefinition"].Blocks {
			for _, instr := range block.Instrs {
				call, ok := instr.(*ssa.Call)
				if !ok || call.Common().StaticCallee() == nil || funcName(call.Common().StaticCallee()) != load {
					continue
				}
				calls++
				args := call.Common().Args
				if people, ok := args[len(args)-1].(*ssa.Const); !ok || !people.IsNil() {
					t.Error("a design made by the steward must not bring people with it")
				}
			}
		}
		if calls != 1 {
			t.Errorf("found %d calls to %s, want 1", calls, load)
		}
	})

	// Paths that do exist. Without them, a graph with missing edges would pass.
	for _, known := range []reachRule{
		{name: "proposing asks a model", sources: []string{engineFactory + "Propose"}, targets: []string{"*.Complete"}},
		{name: "executing sends", sources: []string{engineFactory + "Execute"}, targets: []string{"*.SendContext"}},
		{name: "learning rules can adopt a new design", sources: []string{lessonsSvc + "LearnRules"}, targets: []string{engineFactory + "adoptDefinition"}},
	} {
		if problems, err := g.broken(known); err != nil || len(problems) == 0 {
			t.Errorf("%s: the call graph does not show it (%v)", known.name, err)
		}
	}
}

func TestReachFindsCallsThroughInterfacesAndValues(t *testing.T) {
	g := loadGraph(t, "testdata/reach", "./...")
	for source, want := range map[string]bool{"Direct": true, "ThroughInterface": true, "ThroughValue": true, "Clean": false} {
		problems, err := g.broken(reachRule{name: source, sources: []string{"example.com/reach." + source}, targets: []string{"*.Complete"}})
		if err != nil {
			t.Fatal(err)
		}
		if got := len(problems) > 0; got != want {
			t.Errorf("%s: found a path = %v, want %v (%v)", source, got, want, problems)
		}
	}
	if _, err := g.broken(reachRule{sources: []string{"example.com/reach.Gone"}, targets: []string{"*.Complete"}}); err == nil {
		t.Error("a rule about a missing function must fail")
	}
}
