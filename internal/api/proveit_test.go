package api_test

import (
	"bytes"
	"encoding/json"
	"net/http"
	"testing"
)

func TestProveItHTTPCatalogHoldoutsAndStats(t *testing.T) {
	_, srv, token := startAPI(t, "proveit-http.db")
	req, _ := http.NewRequest(http.MethodGet, srv.URL+"/api/proveit/catalog", nil)
	req.Header.Set("Authorization", "Bearer "+token)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		t.Fatalf("catalog %d", resp.StatusCode)
	}
	var catalog map[string]any
	if err := json.NewDecoder(resp.Body).Decode(&catalog); err != nil {
		t.Fatal(err)
	}
	if catalog["domains"] == nil {
		t.Fatal("missing domains")
	}

	body, _ := json.Marshal(map[string]any{"k": 10, "n": 10})
	req, _ = http.NewRequest(http.MethodPost, srv.URL+"/api/stats/binomial", bytes.NewReader(body))
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", "application/json")
	resp, err = http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var stats map[string]any
	_ = json.NewDecoder(resp.Body).Decode(&stats)
	if stats["p_value"] == nil {
		t.Fatalf("binomial %#v", stats)
	}

	freeze, _ := json.Marshal(map[string]any{"release_id": "v1.3.0", "parts": map[string]any{"prompts": "v1"}})
	req, _ = http.NewRequest(http.MethodPost, srv.URL+"/api/proveit/holdouts", bytes.NewReader(freeze))
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", "application/json")
	resp, err = http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		t.Fatalf("freeze %d", resp.StatusCode)
	}

	deny, _ := json.Marshal(map[string]any{"action": "access", "domain_id": "pattern-discovery", "split_id": "holdout", "purpose": "tuning"})
	req, _ = http.NewRequest(http.MethodPost, srv.URL+"/api/proveit/holdouts", bytes.NewReader(deny))
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", "application/json")
	resp, err = http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode == 200 {
		t.Fatal("tuning access should be refused")
	}

	req, _ = http.NewRequest(http.MethodGet, srv.URL+"/api/proveit/scorecards", nil)
	req.Header.Set("Authorization", "Bearer "+token)
	resp, err = http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		t.Fatalf("scorecards %d", resp.StatusCode)
	}
}
