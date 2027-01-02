package api_test

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"
)

func TestHTMLReportRenderEscapesAndServesStoredScorecard(t *testing.T) {
	_, srv, token := startAPI(t, "html-reports.db")
	body, _ := json.Marshal(map[string]any{
		"kind": "finding",
		"data": map[string]any{
			"id":        "fnd-xss",
			"statement": "<script>alert(1)</script>",
			"status":    "submitted",
			"supporting": []map[string]any{
				{"note": "<img src=x onerror=alert(1)>"},
			},
		},
	})
	req, _ := http.NewRequest(http.MethodPost, srv.URL+"/api/reports/render", bytes.NewReader(body))
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)
	html := string(raw)
	if resp.StatusCode != 200 {
		t.Fatalf("render %d %s", resp.StatusCode, html)
	}
	if !strings.Contains(resp.Header.Get("Content-Type"), "text/html") {
		t.Fatalf("content-type %s", resp.Header.Get("Content-Type"))
	}
	if strings.Contains(html, "<script>alert(1)</script>") || strings.Contains(html, "<img src=x onerror=alert(1)>") {
		t.Fatal("hostile markup was not escaped")
	}
	if !strings.Contains(html, "&lt;script&gt;alert(1)&lt;/script&gt;") {
		t.Fatal("expected escaped statement")
	}

	req, _ = http.NewRequest(http.MethodGet, srv.URL+"/api/proveit/scorecard/report", nil)
	req.Header.Set("Authorization", "Bearer "+token)
	resp, err = http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	raw, _ = io.ReadAll(resp.Body)
	if resp.StatusCode != 200 {
		t.Fatalf("scorecard report %d %s", resp.StatusCode, raw)
	}
	if !strings.Contains(string(raw), "Agent Factory scorecard report") {
		t.Fatalf("scorecard html: %s", raw)
	}
}

func TestScorecardReportRefusesTraversal(t *testing.T) {
	_, srv, token := startAPI(t, "scorecard-traversal.db")
	for _, path := range []string{
		"/api/reports/scorecard?version=/../../../../tmp",
		"/api/reports/scorecard?version=v..%2F..",
		"/api/proveit/scorecard/report?version=../../../../tmp",
		"/api/proveit/scorecard/report?version=%5C..%5Ctmp",
		"/api/reports/scorecard/..%2F..%2Ftmp",
	} {
		req, err := http.NewRequest(http.MethodGet, srv.URL+path, nil)
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Authorization", "Bearer "+token)
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		_ = resp.Body.Close()
		if resp.StatusCode != http.StatusBadRequest && resp.StatusCode != http.StatusForbidden {
			t.Errorf("%s -> %d, want a refusal", path, resp.StatusCode)
		}
	}
}
