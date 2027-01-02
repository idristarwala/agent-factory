// Command invariantlint enforces the invariants in AGENTS.md. It is a vet tool:
//
//	go run scripts/check_deps.go
//
// docs/agents/invariants.md lists each invariant, its rule here, and the tests
// for the parts that reading one package at a time cannot show.
//
// A line that must break a rule carries this comment, on it or just above it:
//
//	//invariant:allow <rule> -- <reason>
//
// A missing reason, or a comment that allows nothing, is itself reported.
package main

import (
	"golang.org/x/tools/go/analysis"
	"golang.org/x/tools/go/analysis/unitchecker"
)

var analyzers = []*analysis.Analyzer{
	evidenceStates,
	strictWrites,
	versionWrites,
	claimLocks,
	layering,
	domainNames,
	forecastLabels,
	allowComments,
}

func main() { unitchecker.Main(analyzers...) }
