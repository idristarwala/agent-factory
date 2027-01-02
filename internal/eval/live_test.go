package eval

import (
	"context"
	"encoding/json"
	"strings"
	"sync"
	"testing"

	"github.com/idristarwala/agent-factory/internal/providers"
)

// recorder answers every request the same way and keeps what it was shown.
type recorder struct {
	mu       sync.Mutex
	requests []providers.Request
}

func (r *recorder) Name() string { return "recorder" }

func (r *recorder) Complete(_ context.Context, req providers.Request) (providers.Response, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.requests = append(r.requests, req)
	first := "none"
	if len(req.AllowedAnswers) > 0 {
		first = req.AllowedAnswers[0]
	}
	answer := map[string]any{"answer": first, "reasons": []any{"test"}, "doubt": 0.1, "cited_evidence": []any{}}
	raw, _ := json.Marshal(answer)
	return providers.Response{Text: string(raw), Parsed: answer}, nil
}

func TestLiveComparisonHidesLabelsAndRunsTheEngine(t *testing.T) {
	data, err := Generate(7, "")
	if err != nil {
		t.Fatal(err)
	}
	rec := &recorder{}
	report, err := compareLive(rec, data, 7, "")
	if err != nil {
		t.Fatal(err)
	}
	baseline, engineCalls := 0, 0
	for _, req := range rec.requests {
		raw, err := json.Marshal(req.Snapshot)
		if err != nil {
			t.Fatal(err)
		}
		for _, key := range []string{`"truth"`, `"split"`, `"expected"`, `"family"`} {
			if strings.Contains(string(raw), key+":") {
				t.Fatalf("the model saw %s: %s", key, raw)
			}
		}
		if strings.HasPrefix(req.Instructions, "single-prompt baseline") {
			baseline++
			continue
		}
		if len(req.AllowedAnswers) == 0 {
			continue // lesson assessment, not a case
		}
		engineCalls++
		if len(req.Lessons) == 0 {
			t.Fatalf("the engine ran without its lessons: %#v", req)
		}
	}
	if baseline == 0 || engineCalls < baseline {
		t.Fatalf("%d baseline calls, %d engine calls", baseline, engineCalls)
	}
	for _, arm := range []string{"baseline", "agent_factory"} {
		support := report[arm].(map[string]any)["support"].(map[string]any)
		if support["n"] == 0 || support["accuracy"].(float64) <= 0 {
			t.Fatalf("%s scored %#v", arm, support)
		}
	}
}

func TestPlantedTooWideOutcomeComesFromEvidence(t *testing.T) {
	planted, err := RunPlanted(1, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	row := planted["too_wide"].(map[string]any)
	if row["last_outcome"] != "not_active" || row["activation_rate"] != 0.0 {
		t.Fatalf("too_wide %#v", row)
	}
}
