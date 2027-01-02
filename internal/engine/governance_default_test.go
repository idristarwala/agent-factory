package engine_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/idristarwala/agent-factory/internal/clock"
	"github.com/idristarwala/agent-factory/internal/engine"
	"github.com/idristarwala/agent-factory/internal/model"
	"github.com/idristarwala/agent-factory/internal/target"
)

func packWithMode(t *testing.T, id, mode string) string {
	t.Helper()
	dir := writeGovernanceDomain(t, mode)
	path := filepath.Join(dir, "domain.yaml")
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	body := strings.NewReplacer("governance_mode: \n", "", "wave5-gov", id).Replace(string(raw))
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	return dir
}

func TestNewDomainsAreAutonomousAndSavedOnesKeepTheirMode(t *testing.T) {
	for _, dsn := range wave4Backends(t) {
		for _, tc := range []struct{ first, want string }{
			{"", model.GovernanceAutonomous},
			{model.GovernanceHybrid, model.GovernanceHybrid},
			{model.GovernanceHumanGoverned, model.GovernanceHumanGoverned},
		} {
			id := "default-mode-" + strings.ReplaceAll(tc.want+"-"+tc.first, "_", "-") + "x"
			f := openWave4(t, dsn, offline(), clock.NewFrozen())
			d, _, err := f.LoadDomain(packWithMode(t, id, tc.first), []model.Person{owner()})
			if err != nil {
				t.Fatal(err)
			}
			if d.GovernanceMode != tc.want {
				t.Fatalf("%q: new domain is %q, want %q", tc.first, d.GovernanceMode, tc.want)
			}
			if d, _, err = f.LoadDomain(packWithMode(t, id, ""), []model.Person{owner()}); err != nil {
				t.Fatal(err)
			}
			if d.GovernanceMode != tc.want {
				t.Fatalf("%q: loading it again made it %q", tc.first, d.GovernanceMode)
			}
			// A domain saved before the default changed has no mode.
			d.GovernanceMode = ""
			if err := f.Store.Put("domain", d.ID, d); err != nil {
				t.Fatal(err)
			}
			if d, _, err = f.LoadDomain(packWithMode(t, id, ""), []model.Person{owner()}); err != nil {
				t.Fatal(err)
			}
			if d.GovernanceMode != "" {
				t.Fatalf("a saved domain without a mode became %q", d.GovernanceMode)
			}
		}
	}
}

func TestMemoryFollowsTheModeOfANewDomain(t *testing.T) {
	f := openFactory(t)
	in := engine.DefineInput{
		DomainID: "memory-mode", Goal: "Remember", CaseDefinition: "item", AllowedAnswers: []string{"yes", "no"},
		Authorities: map[string][]string{"owner": {"decide", "policy"}}, People: []model.Person{owner()},
		Risk: "low", SpendingLimit: 5, HMax: 0.1, ExpertTimeLimit: 5, Memory: model.MemoryConfig{Enabled: true},
	}
	d, _, err := f.Define(in)
	if err != nil {
		t.Fatal(err)
	}
	if d.GovernanceMode != model.GovernanceAutonomous || d.Memory.GovernanceMode != model.GovernanceAutonomous {
		t.Fatalf("domain %q, memory %q", d.GovernanceMode, d.Memory.GovernanceMode)
	}
	if _, err := f.SetMemoryConfig(d.ID, owner().ID, true, model.GovernanceHumanGoverned); err != nil {
		t.Fatal(err)
	}
	if d, _, err = f.Define(in); err != nil || d.Memory.GovernanceMode != model.GovernanceHumanGoverned {
		t.Fatalf("defining it again changed the memory mode to %q: %v", d.Memory.GovernanceMode, err)
	}
}

func TestANewDomainRefusesADestructiveActionWithoutAVerdict(t *testing.T) {
	f := openFactory(t)
	d := define(t, f)
	if d.GovernanceMode != model.GovernanceAutonomous {
		t.Fatalf("mode %q", d.GovernanceMode)
	}
	attach(f, d.ID)
	fake := target.NewFake()
	fake.State = map[string]any{"weight": 2}
	f.RegisterTarget("fake", fake)
	for _, policy := range []string{"", model.DestructivePolicyArbitrate} {
		d.TrustLadder.DestructivePolicy = policy
		if err := f.Store.Put("domain", d.ID, d); err != nil {
			t.Fatal(err)
		}
		c := settleWave4Parcel(t, f, d.ID, "parcel-pay-"+policy)
		action, preview, err := f.Preview(c.ID, "fake", map[string]any{"mark": "complete", "pay": 5}, map[string]any{"weight": 2}, model.RestoredExactly, nil, "")
		if err != nil {
			t.Fatal(err)
		}
		if _, err := f.Authorize(preview.ID, owner().ID, 1, "", ""); err != nil {
			t.Fatal(err)
		}
		if _, err := f.Execute(action.ID, nil); err == nil || !strings.Contains(err.Error(), "destructive") {
			t.Fatalf("policy %q: a payment ran without a verdict: %v", policy, err)
		}
	}
}
