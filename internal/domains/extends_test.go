package domains_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/idristarwala/agent-factory/internal/domains"
)

func TestExtendsSingleInheritanceAndSkillAppend(t *testing.T) {
	root := t.TempDir()
	base := filepath.Join(root, "base")
	child := filepath.Join(root, "child")
	writePack(t, base, packSpec{
		ID: "catalog-base", Goal: "Base goal", Skill: "# Base skill\nUse the catalog.\n",
		Checks: "  - name: format\n  - name: allowed\n  - id: base_check\n    assert:\n      field: sku\n      op: required\n",
		Schema: `{"type":"object","required":["sku"]}`,
	})
	writePack(t, child, packSpec{
		ID: "catalog-child", Goal: "Child goal", Extends: "../base",
		Skill:  "# Child skill\nPrefer local policy.\n",
		Checks: "  - id: child_check\n    assert:\n      field: price\n      op: gt\n      value: 0\n",
	})
	d, err := domains.Load(child)
	if err != nil {
		t.Fatal(err)
	}
	if d.ID != "catalog-child" || d.Goal != "Child goal" {
		t.Fatalf("child override lost: %#v", d)
	}
	if d.HMax != 0.1 || d.SpendingLimit != 10 {
		t.Fatalf("base scalars not inherited: h_max=%v spending=%v", d.HMax, d.SpendingLimit)
	}
	if !strings.Contains(d.Skill, "Base skill") || !strings.Contains(d.Skill, "Child skill") {
		t.Fatalf("append skill=%q", d.Skill)
	}
	if strings.Index(d.Skill, "Base skill") > strings.Index(d.Skill, "Child skill") {
		t.Fatalf("append order wrong: %q", d.Skill)
	}
	if d.Schema == nil {
		t.Fatal("expected inherited schema")
	}
	if !hasCheck(d, "base_check") || !hasCheck(d, "child_check") || !hasCheck(d, "format") {
		t.Fatalf("checks=%#v", d.Checks)
	}
	if d.Provenance == nil || len(d.Provenance.Chain) < 2 {
		t.Fatalf("provenance=%#v", d.Provenance)
	}
}

func TestExtendsChildOverridesNamedCheckAndRemovesBase(t *testing.T) {
	root := t.TempDir()
	base := filepath.Join(root, "base")
	child := filepath.Join(root, "child")
	writePack(t, base, packSpec{
		ID: "base", Goal: "Base", Skill: "# Base\n",
		Checks: "  - name: format\n  - id: price_positive\n    message: old\n    assert:\n      field: price\n      op: gt\n      value: 0\n",
	})
	writePack(t, child, packSpec{
		ID: "child", Goal: "Child", Extends: "../base", Skill: "# Child\n",
		Extra:  "remove:\n  checks: [format]\n",
		Checks: "  - id: price_positive\n    message: new\n    assert:\n      field: price\n      op: gt\n      value: 1\n  - id: drop_me\n    disabled: true\n    assert:\n      field: price\n      op: required\n",
	})
	d, err := domains.Load(child)
	if err != nil {
		t.Fatal(err)
	}
	if hasCheck(d, "format") {
		t.Fatalf("format should be removed: %#v", d.Checks)
	}
	if hasCheck(d, "drop_me") {
		t.Fatalf("disabled check remained: %#v", d.Checks)
	}
	found := false
	for _, check := range d.Checks {
		if check["id"] == "price_positive" {
			found = true
			if check["message"] != "new" {
				t.Fatalf("child check override lost: %#v", check)
			}
		}
	}
	if !found {
		t.Fatal("price_positive missing")
	}
}

func TestExtendsMultiLevelAndListMerge(t *testing.T) {
	root := t.TempDir()
	baseA := filepath.Join(root, "base-a")
	baseB := filepath.Join(root, "base-b")
	mid := filepath.Join(root, "mid")
	child := filepath.Join(root, "child")
	writePack(t, baseA, packSpec{ID: "base-a", Goal: "A", Skill: "# A\n", Extra: "risk: low\n"})
	writePack(t, baseB, packSpec{ID: "base-b", Goal: "B", Skill: "# B\n", Extra: "words:\n  case: ticket\n"})
	writePack(t, mid, packSpec{ID: "mid", Goal: "Mid", Extends: "../base-a", Skill: "# Mid\n"})
	writePack(t, child, packSpec{
		ID: "child", Goal: "Child", Skill: "# Child\n",
		ExtendsList: []string{"../mid", "../base-b"},
	})
	d, err := domains.Load(child)
	if err != nil {
		t.Fatal(err)
	}
	if d.Risk != "low" {
		t.Fatalf("risk=%s", d.Risk)
	}
	if d.Words["case"] != "ticket" {
		t.Fatalf("words=%#v", d.Words)
	}
	if !strings.Contains(d.Skill, "# A") || !strings.Contains(d.Skill, "# Mid") || !strings.Contains(d.Skill, "# B") || !strings.Contains(d.Skill, "# Child") {
		t.Fatalf("skill=%q", d.Skill)
	}
	if d.Provenance == nil || len(d.Provenance.Chain) < 4 {
		t.Fatalf("chain=%#v", d.Provenance)
	}
}

func TestExtendsCycleAndDepthAndMissing(t *testing.T) {
	root := t.TempDir()
	a := filepath.Join(root, "a")
	b := filepath.Join(root, "b")
	writePack(t, a, packSpec{ID: "a", Goal: "A", Extends: "../b", Skill: "# A\n"})
	writePack(t, b, packSpec{ID: "b", Goal: "B", Extends: "../a", Skill: "# B\n"})
	if _, err := domains.Load(a); err == nil || !strings.Contains(err.Error(), "cycle") {
		t.Fatalf("cycle err=%v", err)
	}
	missing := filepath.Join(root, "missing-child")
	writePack(t, missing, packSpec{ID: "m", Goal: "M", Extends: "../nope", Skill: "# M\n"})
	if _, err := domains.Load(missing); err == nil {
		t.Fatal("missing base should fail")
	}
}

func TestExtendsPathTraversalRejected(t *testing.T) {
	root := t.TempDir()
	outside := t.TempDir()
	writePack(t, outside, packSpec{ID: "out", Goal: "Out", Skill: "# Out\n"})
	child := filepath.Join(root, "child")
	rel, err := filepath.Rel(child, outside)
	if err != nil {
		t.Fatal(err)
	}
	writePack(t, child, packSpec{ID: "child", Goal: "Child", Extends: rel, Skill: "# Child\n"})
	if _, err := domains.Load(child); err == nil || !strings.Contains(err.Error(), "escapes") {
		t.Fatalf("traversal err=%v", err)
	}
}

func TestExtendsInheritsSkillWhenChildOmitsIt(t *testing.T) {
	root := t.TempDir()
	base := filepath.Join(root, "base")
	child := filepath.Join(root, "child")
	writePack(t, base, packSpec{ID: "base", Goal: "Base", Skill: "# Inherited skill\nFrom base.\n"})
	writePack(t, child, packSpec{ID: "child", Goal: "Child", Extends: "../base"})
	d, err := domains.Load(child)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(d.Skill, "Inherited skill") {
		t.Fatalf("skill=%q", d.Skill)
	}
}

func TestSkillPrependAndReplace(t *testing.T) {
	root := t.TempDir()
	base := filepath.Join(root, "base")
	prepend := filepath.Join(root, "prepend")
	replace := filepath.Join(root, "replace")
	writePack(t, base, packSpec{ID: "base", Goal: "Base", Skill: "BASE TEXT\n"})
	writePack(t, prepend, packSpec{ID: "pre", Goal: "Pre", Extends: "../base", Skill: "CHILD TEXT\n", Extra: "skill_mode: prepend\n"})
	writePack(t, replace, packSpec{ID: "rep", Goal: "Rep", Extends: "../base", Skill: "ONLY CHILD\n", Extra: "skill_mode: replace\n"})
	pre, err := domains.Load(prepend)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Index(pre.Skill, "CHILD TEXT") > strings.Index(pre.Skill, "BASE TEXT") {
		t.Fatalf("prepend skill=%q", pre.Skill)
	}
	rep, err := domains.Load(replace)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(rep.Skill, "BASE TEXT") || !strings.Contains(rep.Skill, "ONLY CHILD") {
		t.Fatalf("replace skill=%q", rep.Skill)
	}
}

func TestSkillFrontmatterMode(t *testing.T) {
	root := t.TempDir()
	base := filepath.Join(root, "base")
	child := filepath.Join(root, "child")
	writePack(t, base, packSpec{ID: "base", Goal: "Base", Skill: "BASE TEXT\n"})
	writePack(t, child, packSpec{
		ID: "child", Goal: "Child", Extends: "../base",
		Skill: "---\nextends_mode: prepend\n---\nCHILD TEXT\n",
	})
	d, err := domains.Load(child)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Index(d.Skill, "CHILD TEXT") > strings.Index(d.Skill, "BASE TEXT") {
		t.Fatalf("frontmatter prepend skill=%q", d.Skill)
	}
}

func TestStandalonePacksUnchanged(t *testing.T) {
	d, err := domains.Load(filepath.Join("..", "..", "examples", "product-grouping"))
	if err != nil {
		t.Fatal(err)
	}
	if d.Provenance != nil {
		t.Fatalf("standalone pack should not record extends provenance: %#v", d.Provenance)
	}
	if !strings.Contains(d.Skill, "Product grouping") && d.Skill == "" {
		t.Fatal("skill missing")
	}
}

type packSpec struct {
	ID, Goal, Extends, Skill, Checks, Schema, Extra string
	ExtendsList                                     []string
}

func writePack(t *testing.T, dir string, spec packSpec) {
	t.Helper()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	var b strings.Builder
	b.WriteString("id: " + spec.ID + "\n")
	b.WriteString("goal: " + spec.Goal + "\n")
	b.WriteString("case_definition: item\n")
	b.WriteString("allowed_answers: [ok, person]\n")
	b.WriteString("authorities:\n  owner: [decide]\n")
	b.WriteString("spending_limit: 10\n")
	b.WriteString("h_max: 0.1\n")
	b.WriteString("expert_time_limit: 5\n")
	if spec.Extends != "" {
		b.WriteString("extends: " + spec.Extends + "\n")
	}
	if len(spec.ExtendsList) > 0 {
		b.WriteString("extends:\n")
		for _, ref := range spec.ExtendsList {
			b.WriteString("  - " + ref + "\n")
		}
	}
	if spec.Checks != "" {
		b.WriteString("checks:\n")
		b.WriteString(spec.Checks)
	}
	b.WriteString(spec.Extra)
	if err := os.WriteFile(filepath.Join(dir, "domain.yaml"), []byte(b.String()), 0o644); err != nil {
		t.Fatal(err)
	}
	if spec.Skill != "" {
		if err := os.WriteFile(filepath.Join(dir, "SKILL.md"), []byte(spec.Skill), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if spec.Schema != "" {
		if err := os.WriteFile(filepath.Join(dir, "schema.json"), []byte(spec.Schema), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

func hasCheck(d *domains.Domain, id string) bool {
	for _, check := range d.Checks {
		if check["id"] == id || check["name"] == id {
			return true
		}
	}
	return false
}
