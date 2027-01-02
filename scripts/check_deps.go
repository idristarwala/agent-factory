//go:build ignore

// Checks the invariants in AGENTS.md, including which packages may import which.
// The rules are in tools/invariantlint, and docs/agents/invariants.md lists them.
package main

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
)

func main() {
	dir, err := os.MkdirTemp("", "invariantlint")
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	tool := filepath.Join(dir, "invariantlint")
	if runtime.GOOS == "windows" {
		tool += ".exe"
	}
	err = run("go", "build", "-o", tool, "./tools/invariantlint")
	if err == nil {
		err = run("go", "vet", "-vettool="+tool, "./...")
	}
	_ = os.RemoveAll(dir)
	if err != nil {
		fmt.Fprintln(os.Stderr, "an invariant check failed; see docs/agents/invariants.md")
		os.Exit(1)
	}
	fmt.Println("invariants and package boundaries ok")
}

func run(name string, args ...string) error {
	cmd := exec.Command(name, args...)
	cmd.Stdout, cmd.Stderr = os.Stdout, os.Stderr
	return cmd.Run()
}
