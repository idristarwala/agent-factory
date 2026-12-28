package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"strings"

	"github.com/idristarwala/agent-factory/internal/domains"
)

func runDomain(args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 || isHelp(args[0]) {
		fmt.Fprint(stdout, `usage: agent-factory domain resolve <dir> [--json]

  resolve    print the effective merged manifest, SKILL.md, checks, tools, and extends provenance
`)
		if len(args) == 0 {
			return 2
		}
		return 0
	}
	switch args[0] {
	case "resolve":
		return runDomainResolve(args[1:], stdout, stderr)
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
