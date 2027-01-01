//go:build ignore

package main

import (
	"fmt"
	"os"
	"os/exec"
	"strings"
)

// Layering: api may import engine; engine must not import api; store must not import engine or api.
var forbidden = map[string][]string{
	"github.com/idristarwala/agent-factory/internal/store":      {"internal/engine", "internal/api"},
	"github.com/idristarwala/agent-factory/internal/engine":     {"internal/api"},
	"github.com/idristarwala/agent-factory/internal/confine":    {"internal/engine", "internal/api", "internal/store"},
	"github.com/idristarwala/agent-factory/internal/discovery":  {"internal/engine", "internal/api"},
	"github.com/idristarwala/agent-factory/internal/governance": {"internal/engine", "internal/api"},
	"github.com/idristarwala/agent-factory/internal/runtime":    {"internal/engine", "internal/api"},
	"github.com/idristarwala/agent-factory/internal/lessons":    {"internal/engine", "internal/api"},
	"github.com/idristarwala/agent-factory/internal/observe":    {"internal/engine", "internal/api"},
	"github.com/idristarwala/agent-factory/internal/decide":     {"internal/engine", "internal/api"},
	"github.com/idristarwala/agent-factory/internal/actions":    {"internal/engine", "internal/api"},
	"github.com/idristarwala/agent-factory/internal/steward":    {"internal/engine", "internal/api"},
	"github.com/idristarwala/agent-factory/internal/scorecard":  {"internal/engine", "internal/api"},
}

func main() {
	failed := false
	for pkg, banned := range forbidden {
		out, err := exec.Command("go", "list", "-f", "{{join .Imports \"\\n\"}}", pkg).Output()
		if err != nil {
			fmt.Fprintf(os.Stderr, "go list %s: %v\n", pkg, err)
			os.Exit(1)
		}
		imports := string(out)
		for _, bad := range banned {
			if strings.Contains(imports, "github.com/idristarwala/agent-factory/"+bad) {
				fmt.Fprintf(os.Stderr, "%s must not import %s\n", pkg, bad)
				failed = true
			}
		}
	}
	if failed {
		os.Exit(1)
	}
	fmt.Println("package boundaries ok")
}
