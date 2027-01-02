package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"strconv"
	"strings"

	"github.com/idristarwala/agent-factory/internal/domains"
	"github.com/idristarwala/agent-factory/internal/domaintest"
	"github.com/idristarwala/agent-factory/internal/governance"
	"github.com/idristarwala/agent-factory/internal/model"
	"github.com/idristarwala/agent-factory/internal/providers"
	"github.com/idristarwala/agent-factory/internal/store"
)

func runDomain(args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 || isHelp(args[0]) {
		fmt.Fprint(stdout, `usage: agent-factory domain resolve <dir> [--json]
       agent-factory domain test <dir> [--json] [--min-exact-match N] [--min-check-pass N] [--require-eval]
       agent-factory domain waits <id>

  resolve    print the effective merged manifest, SKILL.md, checks, tools, and extends provenance
  test       validate manifest, SKILL.md, schema, offline_rules, and eval-cases.jsonl
  waits      list what can wait for a person in a loaded domain, and how to avoid it
`)
		if len(args) == 0 {
			return 2
		}
		return 0
	}
	switch args[0] {
	case "resolve":
		return runDomainResolve(args[1:], stdout, stderr)
	case "test":
		return runDomainTest(args[1:], stdout, stderr)
	case "waits":
		return runDomainWaits(args[1:], stdout, stderr)
	default:
		fmt.Fprintf(stderr, "unknown domain command %s\n", args[0])
		return 2
	}
}

func runDomainResolve(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("domain resolve", flag.ContinueOnError)
	fs.SetOutput(stderr)
	asJSON := fs.Bool("json", false, "print the resolved pack as JSON")
	var dir string
	var flagArgs []string
	for _, arg := range args {
		if arg == "--json" || arg == "-json" {
			flagArgs = append(flagArgs, arg)
			continue
		}
		if strings.HasPrefix(arg, "-") {
			flagArgs = append(flagArgs, arg)
			continue
		}
		if dir == "" {
			dir = arg
			continue
		}
		fmt.Fprintln(stderr, "usage: agent-factory domain resolve <dir> [--json]")
		return 2
	}
	if err := fs.Parse(flagArgs); err != nil {
		return 2
	}
	if dir == "" {
		fmt.Fprintln(stderr, "usage: agent-factory domain resolve <dir> [--json]")
		return 2
	}
	resolved, err := domains.Resolve(dir)
	if err != nil {
		fmt.Fprintln(stderr, err)
		return 1
	}
	if *asJSON {
		enc := json.NewEncoder(stdout)
		enc.SetIndent("", "  ")
		_ = enc.Encode(resolved)
		return 0
	}
	d := resolved.Domain
	fmt.Fprintf(stdout, "id: %s\n", d.ID)
	fmt.Fprintf(stdout, "goal: %s\n", d.Goal)
	fmt.Fprintf(stdout, "version: %s\n", d.Version)
	fmt.Fprintf(stdout, "hash: %s\n", d.Hash)
	if len(d.Extends) > 0 {
		fmt.Fprintf(stdout, "extends: %s\n", strings.Join(d.Extends, ", "))
	}
	fmt.Fprintln(stdout, "provenance:")
	for _, layer := range resolved.Provenance.Chain {
		fmt.Fprintf(stdout, "  - depth=%d id=%s ref=%s dir=%s", layer.Depth, layer.ID, layer.Ref, layer.Dir)
		if layer.Commit != "" {
			fmt.Fprintf(stdout, " commit=%s", layer.Commit)
		}
		if layer.Digest != "" {
			fmt.Fprintf(stdout, " digest=%s", layer.Digest)
		}
		fmt.Fprintln(stdout)
	}
	fmt.Fprintln(stdout, "checks:")
	for _, check := range d.Checks {
		name := fmt.Sprint(check["id"])
		if name == "" || name == "<nil>" {
			name = fmt.Sprint(check["name"])
		}
		fmt.Fprintf(stdout, "  - %s\n", name)
	}
	fmt.Fprintln(stdout, "mcp:")
	if len(d.MCP) == 0 {
		fmt.Fprintln(stdout, "  (none)")
	}
	for _, server := range d.MCP {
		fmt.Fprintf(stdout, "  - %s\n", server.Name)
	}
	fmt.Fprintln(stdout, "skill:")
	fmt.Fprint(stdout, resolved.Skill)
	if !strings.HasSuffix(resolved.Skill, "\n") {
		fmt.Fprintln(stdout)
	}
	return 0
}

// flagTakesValue reports whether arg needs the next argument as its value.
func flagTakesValue(fs *flag.FlagSet, arg string) bool {
	if strings.Contains(arg, "=") {
		return false
	}
	known := fs.Lookup(strings.TrimLeft(arg, "-"))
	if known == nil {
		return false
	}
	boolean, ok := known.Value.(interface{ IsBoolFlag() bool })
	return !ok || !boolean.IsBoolFlag()
}

func runDomainTest(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("domain test", flag.ContinueOnError)
	fs.SetOutput(stderr)
	asJSON := fs.Bool("json", false, "print the report as JSON")
	minExact := fs.Float64("min-exact-match", 0, "minimum exact-match rate")
	minCheck := fs.Float64("min-check-pass", 0, "minimum check pass rate")
	requireEval := fs.Bool("require-eval", false, "fail when eval-cases.jsonl is missing")
	var dir string
	var flagArgs []string
	for i := 0; i < len(args); i++ {
		arg := args[i]
		if strings.HasPrefix(arg, "-") {
			flagArgs = append(flagArgs, arg)
			if flagTakesValue(fs, arg) && i+1 < len(args) {
				flagArgs = append(flagArgs, args[i+1])
				i++
			}
			continue
		}
		if dir == "" {
			dir = arg
			continue
		}
		fmt.Fprintln(stderr, "usage: agent-factory domain test <dir>")
		return 2
	}
	if err := fs.Parse(flagArgs); err != nil {
		return 2
	}
	if dir == "" {
		fmt.Fprintln(stderr, "usage: agent-factory domain test <dir>")
		return 2
	}
	report, err := domaintest.Run(dir, domaintest.Options{
		MinExactMatch: *minExact, MinCheckPass: *minCheck, RequireEval: *requireEval,
	})
	if *asJSON {
		enc := json.NewEncoder(stdout)
		enc.SetIndent("", "  ")
		_ = enc.Encode(report)
	} else {
		fmt.Fprintf(stdout, "domain: %s\n", report.DomainID)
		fmt.Fprintf(stdout, "ok: %s\n", strconv.FormatBool(report.OK && err == nil))
		fmt.Fprintf(stdout, "checks: %s\n", strings.Join(report.Checks, ", "))
		if report.EvalCases > 0 {
			fmt.Fprintf(stdout, "exact_match_rate: %.3f\n", report.ExactMatchRate)
			fmt.Fprintf(stdout, "check_pass_rate: %.3f\n", report.CheckPassRate)
		}
		for _, failure := range report.Failures {
			fmt.Fprintln(stdout, failure)
		}
	}
	if err != nil {
		fmt.Fprintln(stderr, err)
		return 1
	}
	return 0
}

func runDomainWaits(args []string, stdout, stderr io.Writer) int {
	if len(args) != 1 || strings.HasPrefix(args[0], "-") {
		fmt.Fprintln(stderr, "usage: agent-factory domain waits <id>")
		return 2
	}
	f, code := openFactory(stderr)
	if f == nil {
		return code
	}
	defer f.Close()
	d, err := store.GetTyped[model.Domain](f.Store, "domain", args[0])
	if err != nil {
		fmt.Fprintln(stderr, err)
		return 1
	}
	if d.ID == "" {
		fmt.Fprintf(stderr, "unknown domain %s\n", args[0])
		return 1
	}
	enc := json.NewEncoder(stdout)
	enc.SetIndent("", "  ")
	_ = enc.Encode(map[string]any{
		"domain_id": d.ID, "governance_mode": governance.DomainGovernanceMode(d),
		"waits": governance.HumanWaits(d, f.ProviderFor(providers.RoleJudge).Name() != "offline", f.ArbiterReady(d)),
	})
	return 0
}
