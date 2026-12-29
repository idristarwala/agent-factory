package api_test

import (
	"os"
	"path/filepath"
	"testing"
)

func TestWave3BusinessValueAndSubmissionRoutes(t *testing.T) {
	_, srv, token := startAPI(t, "wave130.db")
	scored := post(t, token, srv.URL+"/api/business-value", map[string]any{
		"dataset_id": "planted", "method": "no_action", "alert_count": 1,
		"periods": []map[string]any{{"id": "p", "demand": 5, "on_hand": 1, "available": 1, "forecast": 5}},
	})
	id, _ := scored["id"].(string)
	if id == "" {
		t.Fatalf("score %#v", scored)
	}
	got := get(t, token, srv.URL+"/api/business-value/"+id).(map[string]any)
	if got["modeled"] != true {
		t.Fatalf("got %#v", got)
	}
	out := t.TempDir()
	sub := post(t, token, srv.URL+"/api/benchmarks/submissions", map[string]any{
		"benchmark": "tsb-ad", "dataset": "tsb-ad-local", "synthetic": false, "out_dir": out,
		"tsb_ad": []map[string]any{{"series_id": "s", "timestamp": "1", "score": 0.4}},
	})
	sid, _ := sub["id"].(string)
	if sid == "" || sub["auto_submitted"] != false || sub["status"] != "local" {
		t.Fatalf("sub %#v", sub)
	}
	refreshed := post(t, token, srv.URL+"/api/benchmarks/status/refresh", map[string]any{})
	if refreshed["auto_submit"] != false {
		t.Fatalf("refresh %#v", refreshed)
	}
}

func TestWave3ChallengeIntakeHTTP(t *testing.T) {
	_, srv, token := startAPI(t, "wave130-ch.db")
	dir := t.TempDir()
	_ = os.WriteFile(filepath.Join(dir, "domain.yaml"), []byte("id: late\n"), 0o644)
	_ = os.WriteFile(filepath.Join(dir, "schema.json"), []byte(`{"type":"object"}`), 0o644)
	_ = os.WriteFile(filepath.Join(dir, "policies.yaml"), []byte("rules: []\n"), 0o644)
	_ = os.WriteFile(filepath.Join(dir, "SKILL.md"), []byte("# late\n"), 0o644)
	_ = os.WriteFile(filepath.Join(dir, "LICENSE"), []byte("MIT\n"), 0o644)
	created := post(t, token, srv.URL+"/api/challenges/packs", map[string]any{"path": dir})
	if created["status"] != "accepted" {
		t.Fatalf("intake %#v", created)
	}
}
