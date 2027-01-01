package api_test

import (
	"bytes"
	"encoding/json"
	"net/http"
	"testing"
)

func TestGeneralityAndLearningCurveRoutes(t *testing.T) {
	_, srv, token := startAPI(t, "wave130.db")
	req, _ := http.NewRequest(http.MethodPost, srv.URL+"/api/generality", bytes.NewReader([]byte(`{"root":"../../benchmarks/phase13/domains"}`)))
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		t.Fatalf("generality %d", resp.StatusCode)
	}
	var report map[string]any
	if err := json.NewDecoder(resp.Body).Decode(&report); err != nil {
		t.Fatal(err)
	}
	if report["formula"] == "" || report["id"] == "" {
		t.Fatalf("generality %#v", report)
	}
	req, _ = http.NewRequest(http.MethodPost, srv.URL+"/api/learning-curves", bytes.NewReader([]byte(`{"dataset":"retail-inventory","scenario":"stable","months":6,"seed":13}`)))
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", "application/json")
	resp, err = http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		t.Fatalf("learning curve %d", resp.StatusCode)
	}
	var run map[string]any
	if err := json.NewDecoder(resp.Body).Decode(&run); err != nil {
		t.Fatal(err)
	}
	if run["status"] != "completed" || run["approval_policy"] != "governed_assess" {
		t.Fatalf("run %#v", run)
	}
}
