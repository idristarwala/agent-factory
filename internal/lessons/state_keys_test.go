package lessons

import (
	"context"
	"fmt"
	"path/filepath"
	"sync"
	"testing"

	"github.com/idristarwala/agent-factory/internal/discovery"
	"github.com/idristarwala/agent-factory/internal/model"
	"github.com/idristarwala/agent-factory/internal/store"
)

// countingHost counts replays and can answer them and discovery re-runs.
type countingHost struct {
	*fakeHost
	replays int
	seen    []map[string]any
}

func (h *countingHost) ReplayPatternScores(model.Domain, []string, string) (map[string][]float64, map[string][]float64) {
	h.replays++
	base, cand := map[string][]float64{}, map[string][]float64{}
	for i := 0; i < 8; i++ {
		id := fmt.Sprint(i)
		base[id], cand[id] = []float64{0, 0, 0, 0, 0}, []float64{1, 1, 1, 1, 1}
	}
	return base, cand
}

func (h *countingHost) ReplicateDiscoveryHoldout(_ discovery.DiscoveryQueryPlan, cand discovery.Pattern, holdout []map[string]any, _ model.Domain, _ InvestigationRequest) (bool, discovery.Pattern, error) {
	h.seen = append(h.seen, holdout...)
	return true, cand, nil
}

func openKeyStore(t *testing.T) *store.Store {
	t.Helper()
	st, err := store.Open(filepath.Join(t.TempDir(), "keys.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	return st
}

func tenantService(st *store.Store, state *State, tenant string) (*Service, *countingHost) {
	host := &countingHost{fakeHost: newFakeHost(st.For(store.WithTenant(context.Background(), tenant)))}
	return NewWithState(host, state), host
}

func heldRows(owner string) ReplicationEvidence {
	return ReplicationEvidence{Slice: map[string]any{"store": "west"}, Holdout: []map[string]any{{"owner": owner}}}
}

func TestReplicationHoldoutStaysWithItsTenantAndDomain(t *testing.T) {
	st, state := openKeyStore(t), NewState()
	a, hostA := tenantService(st, state, "a")
	b, hostB := tenantService(st, state, "b")
	a.RememberReplicationHoldout("dom", "late|west", heldRows("a"))
	if _, _, err := b.RescoreDetectedPattern("dom", "late|west"); err == nil {
		t.Fatal("tenant b used tenant a's held-out data")
	}
	if _, _, err := a.RescoreDetectedPattern("other", "late|west"); err == nil {
		t.Fatal("another domain used this domain's held-out data")
	}
	b.RememberReplicationHoldout("dom", "late|west", heldRows("b"))
	for host, svc := range map[*countingHost]*Service{hostA: a, hostB: b} {
		if ok, _, err := svc.RescoreDetectedPattern("dom", "late|west"); err != nil || !ok {
			t.Fatalf("%v %v", ok, err)
		}
		if len(host.seen) != 1 || host.seen[0]["owner"] != svc.Store().CurrentTenant() {
			t.Fatalf("tenant %s saw %#v", svc.Store().CurrentTenant(), host.seen)
		}
	}
}

func TestReplicationHoldoutIsDroppedAfterTheGate(t *testing.T) {
	st, state := openKeyStore(t), NewState()
	svc, _ := tenantService(st, state, "a")
	svc.RememberReplicationHoldout("dom", "one", heldRows("a"))
	svc.RememberReplicationHoldout("dom", "one", heldRows("a"))
	for i := 0; i < 2; i++ {
		// Two discoveries can wait for the same subject. Each gate needs the data.
		gate, err := svc.RunReplicationGate("dom", "pattern", "one", 1, true)
		if err != nil || !gate.Passed {
			t.Fatalf("gate %d: %#v %v", i, gate, err)
		}
	}
	if len(state.replicationHoldout) != 0 || len(state.replicationOrder) != 0 {
		t.Fatalf("held-out data is still in memory: %d", len(state.replicationHoldout))
	}
	for i := 0; i < 3*maxReplicationHoldouts; i++ {
		svc.RememberReplicationHoldout("dom", fmt.Sprint("never-run-", i), heldRows("a"))
	}
	if len(state.replicationHoldout) != maxReplicationHoldouts || len(state.replicationOrder) != maxReplicationHoldouts {
		t.Fatalf("%d held, %d ordered", len(state.replicationHoldout), len(state.replicationOrder))
	}
	if _, _, err := svc.RescoreDetectedPattern("dom", fmt.Sprint("never-run-", 3*maxReplicationHoldouts-1)); err != nil {
		t.Fatalf("the newest was dropped: %v", err)
	}
}

func TestEachReplicationRunReplaysTheCases(t *testing.T) {
	svc, host := tenantService(openKeyStore(t), NewState(), "")
	host.domains["dom"] = model.Domain{ID: "dom", SpendingLimit: 10, Replication: model.ReplicationPolicy{N: 3, Threshold: 1, CostUSD: 0.01}}
	// The stored scores are bad, so a run that reused them could not pass.
	flat := map[string][]float64{"0": {1, 1, 1, 1, 1}}
	pattern := PatternValidation{ID: "pat-1", DomainID: "dom", Holdout: map[string]any{"confirm_ids": []string{"0"}, "baseline_scores": flat, "candidate_scores": flat}}
	if err := host.Save("pattern", pattern.ID, pattern); err != nil {
		t.Fatal(err)
	}
	gate, err := svc.RunReplicationGate("dom", "pattern", "pat-1", 1, true)
	if err != nil || !gate.Passed {
		t.Fatalf("%#v %v", gate, err)
	}
	if host.replays != 3 {
		t.Fatalf("%d replays for 3 runs", host.replays)
	}
}

func TestLearningIntervalIsPerTenantAndDomain(t *testing.T) {
	st, state := openKeyStore(t), NewState()
	a, _ := tenantService(st, state, "a")
	b, _ := tenantService(st, state, "b")
	var wg sync.WaitGroup
	due := make([]bool, 40)
	for i := range due {
		wg.Add(1)
		go func() {
			defer wg.Done()
			svc := a
			if i%2 == 1 {
				svc = b
			}
			due[i] = svc.learningDue(fmt.Sprint("dom-", i/4), false)
		}()
	}
	wg.Wait()
	n := 0
	for _, ok := range due {
		if ok {
			n++
		}
	}
	// 40 calls are 2 for each of 10 domains in 2 tenants. One of each pair runs.
	if n != 20 {
		t.Fatalf("%d of 40 were due, want 20", n)
	}
	if !a.learningDue("dom-0", true) {
		t.Fatal("new feedback must not wait for the interval")
	}
}

func TestEveryDiscoveredRuleCounts(t *testing.T) {
	rules := []model.Lesson{
		{Source: model.RuleDiscovered}, {Source: model.RuleDiscovered, About: "fact"},
		{Source: model.RuleDiscovered, State: model.LessonClosed}, {Source: "person"},
	}
	if got := discoveredRules(rules); got != 2 {
		t.Fatalf("%d", got)
	}
	if got := discoveredRules(nil); got != 1 {
		t.Fatalf("%d would make the error rate infinite", got)
	}
}
