package main

import (
	"strings"
	"testing"

	"golang.org/x/tools/go/analysis"
	"golang.org/x/tools/go/analysis/analysistest"
)

// Each fixture holds code that breaks the rule, marked with the expected
// message, and code that does not.
func TestRules(t *testing.T) {
	for _, tc := range []struct {
		rule     *analysis.Analyzer
		packages []string
	}{
		{evidenceStates, []string{"internal/evidence"}},
		{strictWrites, []string{"internal/writes"}},
		{versionWrites, []string{"internal/versions", "internal/allow"}},
		{claimLocks, []string{"internal/claims"}},
		{forecastLabels, []string{"internal/labels"}},
		{domainNames, []string{"internal/names"}},
		{layering, []string{modulePath + "internal/store", modulePath + "internal/api", modulePath + "internal/unlisted"}},
		{allowComments, []string{"internal/comments"}},
	} {
		t.Run(tc.rule.Name, func(t *testing.T) {
			analysistest.Run(t, analysistest.TestData(), tc.rule, tc.packages...)
		})
	}
}

func TestRuleNamesMatchAnalyzers(t *testing.T) {
	names := map[string]bool{allowComments.Name: true}
	for _, name := range ruleNames {
		names[name] = true
	}
	for _, a := range analyzers {
		if !names[a.Name] {
			t.Errorf("%s is not in ruleNames, so its exceptions would be refused", a.Name)
		}
		delete(names, a.Name)
	}
	if len(names) > 0 {
		t.Errorf("ruleNames lists %v, which are not analyzers", names)
	}
}

// The table may grow, but not in a way that turns the layers upside down.
func TestLayeringTable(t *testing.T) {
	mayImportEngine := map[string]bool{"api": true, "worker": true, "domaintest": true, "eval": true, "quickstart": true}
	above := []string{"actions", "decide", "discovery", "governance", "lessons", "observe", "runtime", "steward", "engine", "api"}
	for name, list := range allowedImports {
		for _, imported := range strings.Fields(list) {
			if imported == "api" {
				t.Errorf("%s imports api; nothing may", name)
			}
			if imported == "engine" && !mayImportEngine[name] {
				t.Errorf("%s imports engine", name)
			}
			if name == "store" && contains(above, imported) {
				t.Errorf("store imports %s, which is above it", imported)
			}
			if _, ok := allowedImports[imported]; !ok && imported != "pkg/target" && imported != "examples" {
				t.Errorf("%s may import %s, which the table does not list", name, imported)
			}
		}
	}
}
