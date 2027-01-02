package engine

import (
	"context"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/idristarwala/agent-factory/internal/clock"
	"github.com/idristarwala/agent-factory/internal/codemode"
	"github.com/idristarwala/agent-factory/internal/model"
	"github.com/idristarwala/agent-factory/internal/obs"
	"github.com/idristarwala/agent-factory/internal/providers"
	"github.com/idristarwala/agent-factory/internal/redact"
)

func metricValue(t *testing.T, series string) float64 {
	t.Helper()
	var b strings.Builder
	if err := obs.Default().WritePrometheus(&b); err != nil {
		t.Fatal(err)
	}
	for _, line := range strings.Split(b.String(), "\n") {
		if value, ok := strings.CutPrefix(line, series+" "); ok {
			n, err := strconv.ParseFloat(value, 64)
			if err != nil {
				t.Fatal(err)
			}
			return n
		}
	}
	return 0
}

// The registry is shared by the process, so these checks compare before and after
// and accept more than one, in case another test runs beside this one.
func TestDiscoveryWorkIsCounted(t *testing.T) {
	f, err := Open(t.TempDir()+"/metrics.db", providers.NewOffline(), clock.NewFrozen())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = f.Close() })
	d := defineWave1(t, f)
	intake := false
	rose := func(series string, act func()) {
		t.Helper()
		before := metricValue(t, series)
		act()
		if after := metricValue(t, series); after <= before {
			t.Errorf("%s stayed at %v", series, after)
		}
	}

	rose(`agent_factory_investigations_total{status="completed"}`, func() {
		run, err := f.StartInvestigation(InvestigationRequest{DomainID: d.ID, Question: "why", Wait: true, Intake: &intake, Measures: []string{"cost"}, GroupBy: []string{"site"},
			Records: []map[string]any{{"id": "a", "site": "x", "cost": 1}, {"id": "b", "site": "y", "cost": 2}}})
		if err != nil || run.Status != model.InvestigationCompleted {
			t.Fatalf("%+v, %v", run, err)
		}
	})
	rose(`agent_factory_sandbox_limit_total{sandbox="starlark",limit="memory"}`, func() {
		_, _ = codemode.EvalPure(context.Background(), "result = 1", map[string]any{"rows": strings.Repeat("x", 2<<20)}, codemode.Limits{MemoryMB: 1})
	})
	rose(`agent_factory_sandbox_limit_total{sandbox="starlark",limit="steps"}`, func() {
		_, _ = codemode.EvalPure(context.Background(), "n = 0\nwhile True:\n    n += 1", nil, codemode.Limits{MaxSteps: 1000})
	})
	rose(`agent_factory_sandbox_limit_total{sandbox="starlark",limit="timeout"}`, func() {
		_, _ = codemode.EvalPure(context.Background(), "n = 0\nwhile True:\n    n += 1", nil, codemode.Limits{MaxSteps: 5000000, Timeout: time.Millisecond})
	})
	rose("agent_factory_redactions_total", func() { redact.Text("password=hunter2") })

	now := time.Now().UTC()
	if err := f.Store.PutPartition(model.InvestigationPartition{ID: "p1", InvestigationID: "inv", PartitionKey: "k", Status: "pending"}); err != nil {
		t.Fatal(err)
	}
	claim := func(holder string, at time.Time, want bool) {
		t.Helper()
		if _, held, err := f.Store.ClaimPartition("inv", "k", holder, "fence-"+holder, time.Minute, at); err != nil || held != want {
			t.Fatalf("%s: held %v, %v", holder, held, err)
		}
	}
	claim("one", now, true)
	rose("agent_factory_partition_lease_contention_total", func() { claim("two", now, false) })
	rose("agent_factory_partition_lease_expired_total", func() { claim("two", now.Add(time.Hour), true) })
}
