package domains_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/idristarwala/agent-factory/internal/domains"
)

func TestADomainFileChoosesNoSpendingLimit(t *testing.T) {
	root := t.TempDir()
	base, child := filepath.Join(root, "base"), filepath.Join(root, "child")
	writePack(t, base, packSpec{ID: "base", Goal: "Base", Skill: "# Base\n"})
	for _, extends := range []string{"", "../base"} {
		for spending, accepted := range map[string]bool{
			"spending_limit: 0\nunlimited_spending: true\n":  true,
			"spending_limit: 10\nunlimited_spending: true\n": false,
			"spending_limit: 0\n":                            false,
		} {
			writePack(t, child, packSpec{ID: "child", Goal: "Child", Extends: extends, Skill: "# Child\n"})
			file := filepath.Join(child, "domain.yaml")
			text, err := os.ReadFile(file)
			if err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(file, []byte(strings.Replace(string(text), "spending_limit: 10\n", spending, 1)), 0o600); err != nil {
				t.Fatal(err)
			}
			d, err := domains.Load(child)
			if (err == nil) != accepted || (accepted && !d.UnlimitedSpending) {
				t.Errorf("extends %q with %q: err %v", extends, spending, err)
			}
		}
	}
}
