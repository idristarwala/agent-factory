package api_test

import (
	"fmt"
	"net/http"
	"strings"
	"testing"
)

func TestSwarmBuildRoutes(t *testing.T) {
	_, srv, token := startAPI(t, "swarms.db")
	code, body := postStatus(t, token, srv.URL+"/api/swarms/builds", map[string]any{"goal": "Sort parcels"})
	if code == http.StatusOK || !strings.Contains(fmt.Sprint(body), "connect a provider") {
		t.Fatalf("a build without a model: %d %s", code, body)
	}
	code, body = postStatus(t, token, srv.URL+"/api/swarms/builds", map[string]any{"goal": "Sort parcels", "cases": []any{map[string]any{"size": 1, "verdict": "big"}}})
	if code == http.StatusOK || !strings.Contains(fmt.Sprint(body), "size, verdict") {
		t.Fatalf("the refusal does not list the columns: %d %s", code, body)
	}
	if code, _ = postStatus(t, "", srv.URL+"/api/swarms/builds", map[string]any{"goal": "Sort parcels"}); code != http.StatusUnauthorized {
		t.Fatalf("an unsigned build got %d", code)
	}
	req, _ := http.NewRequest(http.MethodGet, srv.URL+"/api/swarms/builds/build_missing", nil)
	req.Header.Set("Authorization", "Bearer "+token)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("an unknown build got %d", resp.StatusCode)
	}
}
