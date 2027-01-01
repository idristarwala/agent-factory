package api_test

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"

	"github.com/idristarwala/agent-factory/internal/api"
	"github.com/idristarwala/agent-factory/internal/clock"
	"github.com/idristarwala/agent-factory/internal/engine"
	"github.com/idristarwala/agent-factory/internal/model"
	"github.com/idristarwala/agent-factory/internal/providers"
	"github.com/idristarwala/agent-factory/internal/source"
	"github.com/idristarwala/agent-factory/internal/target"
)

func TestHTTPPracticeModeAndSpecialistGate(t *testing.T) {
	f, err := engine.Open(filepath.Join(t.TempDir(), "wave2.db"), providers.NewOffline(), clock.NewFrozen())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = f.Close() })
	d, _, err := f.Define(engine.DefineInput{
		Goal: "Decide parcel completeness", CaseDefinition: "parcel",
		Authorities:    map[string][]string{"owner": {"decide", "act", "policy"}},
		People:         []model.Person{{ID: "owner-1", Name: "Owner", Authorities: []string{"owner"}}},
		AllowedAnswers: []string{"complete", "incomplete", "cannot_answer"},
		AllowedActions: []string{"mark_complete"}, Risk: "low", SpendingLimit: 20, HMax: 0.05, ExpertTimeLimit: 10,
		RandomReviewRate: engine.Float64Ptr(-1),
		Sources:          []map[string]any{{"name": "weight"}},
		Checks:           []map[string]any{{"name": "format"}, {"name": "allowed"}, {"name": "citations"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	src := source.NewMemory()
	src.Put("parcel-http", source.Lookup{Name: "weight", Status: model.EvidencePresent, Value: 2, Sensitivity: model.SensitivityInternal})
	f.RegisterSource(d.ID, src)
	fake := target.NewFake()
	fake.State = map[string]any{"weight": 2}
	f.RegisterTarget("fake", fake)
	token, err := f.IssueToken("owner-1")
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(api.New(f, nil).Handler())
	t.Cleanup(srv.Close)

	mode := postAuth(t, token, srv.URL+"/api/domains/"+d.ID+"/mode", map[string]any{"mode": "practice"})
	if mode["execution_mode"] != "practice" {
		t.Fatalf("mode=%#v", mode)
	}
	admitted := postAuth(t, token, srv.URL+"/api/admit", map[string]any{"domain_id": d.ID, "item_id": "parcel-http", "auto_advance": false})
	caseID := admitted["id"].(string)
	_ = postAuth(t, token, srv.URL+"/api/observe", map[string]any{"case_id": caseID})
	prop := postAuth(t, token, srv.URL+"/api/propose", map[string]any{"case_id": caseID})
	_ = postAuth(t, token, srv.URL+"/api/check", map[string]any{"proposal_id": prop["id"]})
	_ = postAuth(t, token, srv.URL+"/api/decide", map[string]any{"proposal_id": prop["id"], "verdict": "accept"})
	preview := postAuth(t, token, srv.URL+"/api/preview", map[string]any{
		"case_id": caseID, "target": "fake", "content": map[string]any{"mark": "complete"}, "reversibility": "restored_exactly",
	})
	previewID := preview["preview"].(map[string]any)["id"].(string)
	actionID := preview["action"].(map[string]any)["id"].(string)
	_ = postAuth(t, token, srv.URL+"/api/authorize", map[string]any{"preview_id": previewID})
	receipt := postAuth(t, token, srv.URL+"/api/execute", map[string]any{"action_id": actionID})
	if receipt["shadow"] != true {
		t.Fatalf("receipt=%#v", receipt)
	}
	if fake.EffectCount() != 0 {
		t.Fatalf("http practice sent %d", fake.EffectCount())
	}
	shadows := getAuth(t, token, srv.URL+"/api/shadow?domain_id="+d.ID)
	if len(shadows) == 0 {
		t.Fatal("expected shadow records")
	}
	summary := getAuthMap(t, token, srv.URL+"/api/shadow/summary?domain_id="+d.ID)
	if summary["records"].(float64) < 1 {
		t.Fatalf("summary=%#v", summary)
	}

	gate := postAuth(t, token, srv.URL+"/api/specialists/baseline", map[string]any{"domain_id": d.ID, "scores": map[string]any{"x": 1}})
	if gate["error"] == nil {
		t.Fatal("caller-supplied scores must be rejected")
	}
}

func postAuth(t *testing.T, token, url string, body map[string]any) map[string]any {
	t.Helper()
	raw, _ := json.Marshal(body)
	req, err := http.NewRequest(http.MethodPost, url, bytes.NewReader(raw))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", "application/json")
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	var out map[string]any
	_ = json.NewDecoder(res.Body).Decode(&out)
	return out
}

func getAuth(t *testing.T, token, url string) []any {
	t.Helper()
	req, _ := http.NewRequest(http.MethodGet, url, nil)
	req.Header.Set("Authorization", "Bearer "+token)
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	var out []any
	_ = json.NewDecoder(res.Body).Decode(&out)
	return out
}

func getAuthMap(t *testing.T, token, url string) map[string]any {
	t.Helper()
	req, _ := http.NewRequest(http.MethodGet, url, nil)
	req.Header.Set("Authorization", "Bearer "+token)
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	var out map[string]any
	_ = json.NewDecoder(res.Body).Decode(&out)
	return out
}
