package learning

import "testing"

func TestHarmToleranceAllowsMinorRegression(t *testing.T) {
	policy := DefaultHarmPolicy("judgment", "low", 0.05, nil)
	p := BinomialTail(180, 181)
	decision := EvaluateHarm(180, 1, 181, p, 1.0/181, 0, []HarmCase{{CaseID: "c1", Magnitude: 1}}, policy)
	if !decision.Pass {
		t.Fatalf("180/1 should pass bounded harm: %#v", decision)
	}
	chance := EvaluateHarm(53, 47, 100, BinomialTail(53, 100), 0.47, 0, nil, policy)
	if chance.Pass || chance.Verdict == "passed_no_regressions" {
		t.Fatalf("53/47 must not pass: %#v", chance)
	}
	critical := EvaluateHarm(180, 1, 181, p, 1.0/181, 0, []HarmCase{{CaseID: "c1", Magnitude: 1, Critical: true}}, policy)
	if critical.Pass || critical.Reason != "critical safety regression" {
		t.Fatalf("critical=%#v", critical)
	}
	large := EvaluateHarm(180, 1, 181, p, 5.0/181, 0, []HarmCase{{CaseID: "c1", Magnitude: 5}}, policy)
	if large.Pass {
		t.Fatalf("large regression=%#v", large)
	}
	strict := true
	strictPolicy := DefaultHarmPolicy("judgment", "low", 0.05, &strict)
	blocked := EvaluateHarm(180, 1, 181, p, 1.0/181, 0, []HarmCase{{CaseID: "c1", Magnitude: 1}}, strictPolicy)
	if blocked.Pass {
		t.Fatalf("strict policy should veto: %#v", blocked)
	}
	policyKind := DefaultHarmPolicy("policy", "low", 0.05, nil)
	if !policyKind.Strict {
		t.Fatal("policy lessons default to strict")
	}
}

func TestHoldoutSplitKeepsFamiliesTogether(t *testing.T) {
	records := []HoldoutRecord{
		{ID: "a1", Family: "fam-a", CreatedAt: "2026-01-01T00:00:00.000000000Z"},
		{ID: "a2", Family: "fam-a", CreatedAt: "2026-01-02T00:00:00.000000000Z"},
		{ID: "b1", Duplicate: "dup-b", CreatedAt: "2026-01-03T00:00:00.000000000Z"},
		{ID: "b2", Duplicate: "dup-b", CreatedAt: "2026-01-04T00:00:00.000000000Z"},
		{ID: "c1", CreatedAt: "2026-01-05T00:00:00.000000000Z"},
		{ID: "d1", CreatedAt: "2026-01-06T00:00:00.000000000Z"},
		{ID: "e1", CreatedAt: "2026-01-07T00:00:00.000000000Z"},
		{ID: "f1", CreatedAt: "2026-01-08T00:00:00.000000000Z"},
	}
	split := SplitHoldout("dom", "seed", records, false)
	if split.PartitionOf("a1") != split.PartitionOf("a2") {
		t.Fatalf("family split across partitions: %#v", split.Assignments)
	}
	if split.PartitionOf("b1") != split.PartitionOf("b2") {
		t.Fatalf("duplicate split across partitions: %#v", split.Assignments)
	}
	again := SplitHoldout("dom", "seed", records, false)
	if again.SnapshotHash != split.SnapshotHash || again.Assignments["a1"] != split.Assignments["a1"] {
		t.Fatal("split is not deterministic")
	}
	leak := DiscoveryLeak(split.Discovery, append(split.Discovery, split.Validation...), map[string]string{"a1": "fam-a", "a2": "fam-a"}, map[string]string{"b1": "dup-b", "b2": "dup-b"})
	if len(leak) == 0 {
		t.Fatal("expected discovery leak when confirmation reuses discovery IDs")
	}
	kept := ExcludeDiscovery(append(append([]string{}, split.Discovery...), split.Validation...), split.Discovery, map[string]string{"a1": "fam-a", "a2": "fam-a"}, map[string]string{"b1": "dup-b", "b2": "dup-b"})
	for _, id := range kept {
		if split.Contains(PartitionDiscovery, id) {
			t.Fatalf("discovery id %s remained", id)
		}
	}
	part, ids, ok := NextHoldoutPartition(split, false)
	if !ok || part != PartitionValidation || len(ids) == 0 {
		t.Fatalf("validation partition missing: %s %v", part, ids)
	}
	part, ids, ok = NextHoldoutPartition(split, true)
	if !ok || part != PartitionTest || len(ids) == 0 {
		t.Fatalf("consumed validation should require test: %s %v", part, ids)
	}
	empty := SplitHoldout("dom", "seed", nil, false)
	if _, _, ok := NextHoldoutPartition(empty, false); ok {
		t.Fatal("empty split should have no holdout")
	}
}

func TestMatchedControlsCommonShockAndSliceEffect(t *testing.T) {
	dims := []string{"period", "category"}
	var promoExposed, promoPool []MatchRecord
	for i := 0; i < 6; i++ {
		id := "store-a-" + itoa(i)
		promoExposed = append(promoExposed, MatchRecord{ID: id, TenantID: "t1", Slice: "store-a", Dimensions: map[string]string{"period": "promo", "category": "grocery"}, Before: 10, After: 14})
		promoPool = append(promoPool, MatchRecord{ID: "store-b-" + itoa(i), TenantID: "t1", Slice: "store-b", Dimensions: map[string]string{"period": "promo", "category": "grocery"}, Before: 10, After: 14})
		promoPool = append(promoPool, MatchRecord{ID: "other-tenant-" + itoa(i), TenantID: "t2", Slice: "store-b", Dimensions: map[string]string{"period": "promo", "category": "grocery"}, Before: 10, After: 20})
	}
	common := MatchControls("store-a", "t1", promoExposed, promoPool, dims, 3, nil)
	if common.Verdict == "supports" || !common.CommonShock {
		t.Fatalf("chain-wide promo should not confirm a store cause: %#v", common)
	}
	for _, id := range common.ControlIDs {
		if len(id) >= 12 && id[:12] == "other-tenant" {
			t.Fatalf("control leaked tenant: %s", id)
		}
	}

	var exposed, pool []MatchRecord
	for i := 0; i < 6; i++ {
		exposed = append(exposed, MatchRecord{ID: "sup-x-" + itoa(i), TenantID: "t1", Slice: "supplier-x", Dimensions: map[string]string{"period": "w1", "category": "parts"}, Before: 5, After: 12})
		pool = append(pool, MatchRecord{ID: "sup-y-" + itoa(i), TenantID: "t1", Slice: "supplier-y", Dimensions: map[string]string{"period": "w1", "category": "parts"}, Before: 5, After: 5.2})
	}
	got := MatchControls("supplier-x", "t1", exposed, pool, dims, 3, nil)
	if got.Verdict != "supports" || got.Effect <= 0 {
		t.Fatalf("supplier effect not recovered: %#v", got)
	}
	again := MatchControls("supplier-x", "t1", exposed, pool, dims, 3, nil)
	if len(again.ControlIDs) != len(got.ControlIDs) || again.ControlIDs[0] != got.ControlIDs[0] {
		t.Fatal("matching is not deterministic")
	}
	missing := MatchControls("supplier-x", "t1", exposed, nil, dims, 3, nil)
	if missing.Verdict == "supports" || missing.Limitation == "" {
		t.Fatalf("missing controls=%#v", missing)
	}
}

func TestHarmUsesItsUpperBound(t *testing.T) {
	policy := DefaultHarmPolicy("judgment", "low", 0.05, nil)
	small := EvaluateHarm(19, 1, 20, BinomialTail(19, 20), 0.05, 0, []HarmCase{{CaseID: "c1", Magnitude: 0.1}}, policy)
	if small.Pass || small.HarmUpper <= policy.MaxHarmRate || PassingAssessment(small.Verdict) {
		t.Fatalf("1 of 20 cannot show harm stays under 5%%: %#v", small)
	}
	// Reference value for the 95%% Wilson upper limit of 1 in 20.
	if small.HarmUpper < 0.2360 || small.HarmUpper > 0.2362 {
		t.Fatalf("harm upper=%v", small.HarmUpper)
	}
	bounded := EvaluateHarm(180, 1, 181, BinomialTail(180, 181), 1.0/181, 0, []HarmCase{{CaseID: "c1", Magnitude: 1}}, policy)
	if !bounded.Pass || bounded.Verdict != VerdictBoundedHarm || !PassingAssessment(bounded.Verdict) {
		t.Fatalf("a pass with a worse case needs its own verdict: %#v", bounded)
	}
	clean := EvaluateHarm(8, 0, 8, BinomialTail(8, 8), 0, 0, nil, policy)
	if !clean.Pass || clean.Verdict != VerdictNoRegressions {
		t.Fatalf("no worse case: %#v", clean)
	}
}
