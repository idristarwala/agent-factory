package api_test

import (
	"fmt"
	"net/http"
	"testing"

	"github.com/idristarwala/agent-factory/internal/model"
)

func TestDetectorRoutesListRetireRestoreAndPolicyAuth(t *testing.T) {
	f, srv, token := startAPI(t, "detectors.db")

	// Unauthenticated requests are rejected.
	if code, _ := postStatus(t, "", srv.URL+"/api/domains/missing/detectors/d1/retire", map[string]any{"reason": "stale"}); code != http.StatusUnauthorized {
		t.Fatalf("unsigned retire got %d", code)
	}

	domain := map[string]any{
		"id": "det-api", "version": "1.0.0", "goal": "Detect zero runs",
		"case_definition": "dataset", "allowed_answers": []string{"yes", "no"},
		"skill": "Detect zero runs.", "risk": "low", "h_max": 0.05,
		"spending_limit": 5, "expert_time_limit": 40,
		"authorities": map[string]any{"owner": []string{"decide", "policy"}},
		"pattern_vocab": map[string]any{
			"slice_keys": []string{"store_id"},
			"detectors": []map[string]any{
				{
					"id": "det_zero", "version": 1, "kind": "sql",
					"mechanism": "zero_run", "metric": "sales", "status": "active",
					"code": "SELECT store_id, COUNT(*) AS support FROM records WHERE sales <= 0.5 GROUP BY store_id",
				},
			},
			"detector_versions": []map[string]any{
				{
					"id": "det_zero", "version": 1, "kind": "sql",
					"mechanism": "zero_run", "metric": "sales", "status": "active",
					"code": "SELECT store_id, COUNT(*) AS support FROM records WHERE sales <= 0.5 GROUP BY store_id",
				},
			},
		},
	}
	if code, body := postStatus(t, token, srv.URL+"/api/domains/load", map[string]any{"domain": domain}); code != http.StatusOK {
		t.Fatalf("load %d %s", code, fmt.Sprint(body))
	}

	// Policy check: an expert without policy authority cannot retire or restore.
	if err := f.RegisterPerson(model.Person{ID: "expert-det", Name: "Expert", Authorities: []string{"expert"}}); err != nil {
		t.Fatal(err)
	}
	expert, err := f.IssueToken("expert-det")
	if err != nil {
		t.Fatal(err)
	}
	if code, body := postStatus(t, expert, srv.URL+"/api/domains/det-api/detectors/det_zero/retire", map[string]any{"reason": "no auth"}); code != http.StatusForbidden {
		t.Fatalf("expected 403 for expert retire, got %d %s", code, fmt.Sprint(body))
	}
	if code, body := postStatus(t, expert, srv.URL+"/api/domains/det-api/detectors/det_zero/restore", map[string]any{"version": 1}); code != http.StatusForbidden {
		t.Fatalf("expected 403 for expert restore, got %d %s", code, fmt.Sprint(body))
	}

	// Retire as owner.
	if code, body := postStatus(t, token, srv.URL+"/api/domains/det-api/detectors/det_zero/retire", map[string]any{"reason": "lost lift"}); code != http.StatusOK {
		t.Fatalf("retire failed: %d %s", code, fmt.Sprint(body))
	}
	active, versions, err := f.ListDetectors("det-api")
	if err != nil || len(active) != 0 || len(versions) != 2 {
		t.Fatalf("after retire expected 0 active / 2 versions, got active=%d versions=%d err=%v", len(active), len(versions), err)
	}

	// Restore v1 as owner.
	if code, body := postStatus(t, token, srv.URL+"/api/domains/det-api/detectors/det_zero/restore", map[string]any{"version": 1}); code != http.StatusOK {
		t.Fatalf("restore failed: %d %s", code, fmt.Sprint(body))
	}
	active, versions, err = f.ListDetectors("det-api")
	if err != nil || len(active) != 1 || active[0].ID != "det_zero" || len(versions) != 3 {
		t.Fatalf("after restore expected 1 active / 3 versions, got active=%+v versions=%d err=%v", active, len(versions), err)
	}
}
