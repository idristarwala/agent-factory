package store_test

import (
	"context"
	"path/filepath"
	"testing"

	"github.com/idristarwala/agent-factory/internal/model"
	"github.com/idristarwala/agent-factory/internal/store"
)

func TestDiscoveryMemoryAndTracesRoundTripBothBackends(t *testing.T) {
	for _, dsn := range backends(t) {
		st, err := store.Open(dsn)
		if err != nil {
			t.Fatal(err)
		}
		suffix := filepath.Base(dsn) + "-" + t.Name()
		validated := model.DiscoveryMemoryEntry{
			ID: "dmem-validated-" + suffix, DomainID: "dom-disc", Kind: "validated",
			Fingerprint: "fp-sales", Scope: "", Statement: "holiday spike on sales_qty",
			Slice: map[string]any{"store": "s1"}, Mechanism: "seasonal", Measure: "sales_qty",
			InvestigationID: "inv-1", EvidenceHash: "hash-1", Verified: true, Source: "code",
			CreatedAt: "2026-01-01T00:00:00.000000000Z",
		}
		failed := model.DiscoveryMemoryEntry{
			ID: "dmem-failed-" + suffix, DomainID: "dom-disc", Kind: "failed",
			Fingerprint: "fp-cost", Scope: "", Statement: "cost dip was not confirmed",
			Mechanism: "anomaly", Measure: "cost", Verified: false, Source: "code",
			CreatedAt: "2026-01-01T00:00:01.000000000Z",
		}
		scoped := model.DiscoveryMemoryEntry{
			ID: "dmem-clean-" + suffix, DomainID: "dom-disc", Kind: "validated",
			Fingerprint: "fp-sales", Scope: "clean:bench", Statement: "sealed run memory",
			Mechanism: "seasonal", Measure: "sales_qty", Verified: true, Source: "code",
			CreatedAt: "2026-01-01T00:00:02.000000000Z",
		}
		for _, entry := range []model.DiscoveryMemoryEntry{validated, failed, scoped} {
			if err := st.PutDiscoveryMemory(entry); err != nil {
				t.Fatalf("%s put memory: %v", dsn, err)
			}
		}
		got, err := st.GetDiscoveryMemory(validated.ID)
		if err != nil || got.Measure != "sales_qty" || got.Statement != validated.Statement {
			t.Fatalf("%s get memory: %#v %v", dsn, got, err)
		}
		if _, err := st.GetDiscoveryMemory("missing-" + suffix); err == nil {
			t.Fatalf("%s missing memory should fail", dsn)
		}
		all, err := st.ListDiscoveryMemory("dom-disc", "", "")
		if err != nil || len(all) < 2 {
			t.Fatalf("%s list all memory: %#v %v", dsn, all, err)
		}
		onlyFailed, err := st.ListDiscoveryMemory("dom-disc", "failed", "")
		if err != nil || len(onlyFailed) != 1 || onlyFailed[0].Fingerprint != "fp-cost" {
			t.Fatalf("%s list failed memory: %#v %v", dsn, onlyFailed, err)
		}
		clean, err := st.ListDiscoveryMemory("dom-disc", "", "clean:bench")
		if err != nil || len(clean) != 1 || clean[0].Statement != "sealed run memory" {
			t.Fatalf("%s scoped memory: %#v %v", dsn, clean, err)
		}
		replacement := validated
		replacement.ID = "dmem-validated-2-" + suffix
		replacement.Statement = "confirmed holiday spike"
		replacement.CreatedAt = "2026-01-01T00:00:03.000000000Z"
		if err := st.PutDiscoveryMemory(replacement); err != nil {
			t.Fatal(err)
		}
		replaced, err := st.GetDiscoveryMemory(replacement.ID)
		if err != nil || replaced.Statement != "confirmed holiday spike" {
			t.Fatalf("%s replace memory: %#v %v", dsn, replaced, err)
		}
		if err := st.DeleteDiscoveryMemory("dom-disc", "", "failed", "fp-cost"); err != nil {
			t.Fatal(err)
		}
		left, err := st.ListDiscoveryMemory("dom-disc", "failed", "")
		if err != nil || len(left) != 0 {
			t.Fatalf("%s deleted failed memory still listed: %#v %v", dsn, left, err)
		}

		trace := model.DiscoveryHypothesisTrace{
			ID: "dtr-1-" + suffix, DomainID: "dom-disc", InvestigationID: "inv-1-" + suffix,
			Hypothesis: "sales_qty dropped in store s1", Mechanism: "stockout", Measure: "sales_qty",
			Slice: map[string]any{"store": "s1"}, Turn: 1, Partition: "p0",
			CostUSD: 0.02, Tokens: 40, LatencyMS: 12, Queries: []string{"select 1"},
			Verdict: "supported", CreatedAt: "2026-01-01T00:00:04.000000000Z",
		}
		if err := st.PutDiscoveryTrace(trace); err != nil {
			t.Fatal(err)
		}
		trace.Verdict = "confirmed"
		if err := st.PutDiscoveryTrace(trace); err != nil {
			t.Fatal(err)
		}
		traces, err := st.ListDiscoveryTraces(trace.InvestigationID)
		if err != nil || len(traces) != 1 || traces[0].Verdict != "confirmed" || traces[0].Tokens != 40 {
			t.Fatalf("%s traces: %#v %v", dsn, traces, err)
		}
		empty, err := st.ListDiscoveryTraces("missing-" + suffix)
		if err != nil || len(empty) != 0 {
			t.Fatalf("%s empty traces: %#v %v", dsn, empty, err)
		}
		_ = st.Close()
	}
}

func TestDiscoveryMemoryIsTenantScoped(t *testing.T) {
	for _, dsn := range backends(t) {
		st, err := store.Open(dsn)
		if err != nil {
			t.Fatal(err)
		}
		suffix := filepath.Base(dsn) + "-" + t.Name()
		a := st.For(store.WithTenant(context.Background(), "tenant-a"))
		b := st.For(store.WithTenant(context.Background(), "tenant-b"))
		entry := model.DiscoveryMemoryEntry{
			ID: "dmem-tenant-" + suffix, DomainID: "dom-disc", Kind: "validated",
			Fingerprint: "fp-tenant", Statement: "tenant a finding", Mechanism: "seasonal",
			Measure: "sales_qty", Verified: true, Source: "code",
			CreatedAt: "2026-01-01T00:00:00.000000000Z",
		}
		if err := a.PutDiscoveryMemory(entry); err != nil {
			t.Fatal(err)
		}
		got, err := a.GetDiscoveryMemory(entry.ID)
		if err != nil || got.Statement != "tenant a finding" {
			t.Fatalf("%s tenant a memory: %#v %v", dsn, got, err)
		}
		if _, err := b.GetDiscoveryMemory(entry.ID); err == nil {
			t.Fatalf("%s tenant b read tenant a memory", dsn)
		}
		listed, err := b.ListDiscoveryMemory("dom-disc", "", "")
		if err != nil || len(listed) != 0 {
			t.Fatalf("%s tenant b listed tenant a memory: %#v %v", dsn, listed, err)
		}
		trace := model.DiscoveryHypothesisTrace{
			ID: "dtr-tenant-" + suffix, DomainID: "dom-disc", InvestigationID: "inv-tenant-" + suffix,
			Hypothesis: "tenant a hypothesis", Verdict: "supported",
			CreatedAt: "2026-01-01T00:00:01.000000000Z",
		}
		if err := a.PutDiscoveryTrace(trace); err != nil {
			t.Fatal(err)
		}
		other, err := b.ListDiscoveryTraces(trace.InvestigationID)
		if err != nil || len(other) != 0 {
			t.Fatalf("%s tenant b listed tenant a traces: %#v %v", dsn, other, err)
		}
		_ = st.Close()
	}
}

func TestDiscoveryMemorySchemaRollsBackAndRemigrates(t *testing.T) {
	for _, dsn := range backends(t) {
		st, err := store.Open(dsn)
		if err != nil {
			t.Fatal(err)
		}
		if err := st.Rollback(26); err != nil {
			t.Fatalf("%s rollback to 26: %v", dsn, err)
		}
		version, err := st.SchemaVersion()
		if err != nil || version != "26" {
			t.Fatalf("%s after rollback %s %v", dsn, version, err)
		}
		if err := st.Migrate(); err != nil {
			t.Fatalf("%s remigrate: %v", dsn, err)
		}
		version, err = st.SchemaVersion()
		if err != nil || version != store.CurrentSchemaVersion {
			t.Fatalf("%s after remigrate %s %v", dsn, version, err)
		}
		entry := model.DiscoveryMemoryEntry{
			ID: "dmem-remigrate-" + filepath.Base(dsn) + "-" + t.Name(), DomainID: "dom-disc",
			Kind: "quirk", Fingerprint: "fp-quirk", Statement: "known holiday spike",
			Mechanism: "seasonal", Measure: "sales_qty", Verified: true, Source: "code",
			CreatedAt: "2026-01-01T00:00:00.000000000Z",
		}
		if err := st.PutDiscoveryMemory(entry); err != nil {
			t.Fatalf("%s put after remigrate: %v", dsn, err)
		}
		_ = st.Close()
	}
}
