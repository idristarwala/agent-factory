package obs

import (
	"strings"
	"testing"
)

func exposition(t *testing.T) string {
	t.Helper()
	var b strings.Builder
	if err := Default().WritePrometheus(&b); err != nil {
		t.Fatal(err)
	}
	return b.String()
}

func TestDiscoveryMetricsAppearInTheExposition(t *testing.T) {
	done := InvestigationStarted()
	if got := exposition(t); !strings.Contains(got, "agent_factory_investigations_active 1\n") {
		t.Fatalf("no active investigation:\n%s", got)
	}
	done("budget_exhausted", "hard_budget_cap")
	IncSandboxLimit(SandboxStarlark, SandboxMemory)
	IncSandboxLimit(SandboxSQL, SandboxTimeout)
	IncRedaction()
	IncPartitionLeaseContention()
	IncPartitionLeaseExpired()
	got := exposition(t)
	for _, want := range []string{
		"agent_factory_investigations_active 0\n",
		`agent_factory_investigations_total{status="budget_exhausted"} 1`,
		`agent_factory_investigation_duration_seconds_count{status="budget_exhausted"} 1`,
		`agent_factory_investigation_budget_exhausted_total{reason="hard_budget_cap"} 1`,
		`agent_factory_sandbox_limit_total{sandbox="starlark",limit="memory"} 1`,
		`agent_factory_sandbox_limit_total{sandbox="sql",limit="timeout"} 1`,
		"agent_factory_redactions_total 1\n",
		"agent_factory_partition_lease_contention_total 1\n",
		"agent_factory_partition_lease_expired_total 1\n",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("missing %q", want)
		}
	}
}

func TestDiscoveryMetricLabelsNeverCarryFreeText(t *testing.T) {
	InvestigationStarted()("tenant-acme", "")
	InvestigationStarted()("budget_exhausted", "jane@example.com asked for too much")
	IncSandboxLimit("select ssn from people", "planted-marker-7")
	got := exposition(t)
	for _, secret := range []string{"acme", "jane", "ssn", "planted"} {
		if strings.Contains(got, secret) {
			t.Errorf("a metric label carries %q", secret)
		}
	}
	if !strings.Contains(got, `agent_factory_sandbox_limit_total{sandbox="other",limit="other"} 1`) {
		t.Error("unknown values are not counted as other")
	}
}

func TestEmptyLabeledHistogramHasNoBlankSeries(t *testing.T) {
	var b strings.Builder
	if err := NewRegistry().WritePrometheus(&b); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(b.String(), `status=""`) {
		t.Fatal("a histogram without observations wrote a series with an empty label")
	}
}
