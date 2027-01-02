package api_test

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"

	"github.com/idristarwala/agent-factory/internal/model"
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
	for _, limit := range []any{0, -4} {
		code, body = postStatus(t, token, srv.URL+"/api/swarms/builds", map[string]any{"goal": "Sort parcels", "spending_limit": limit})
		if code == http.StatusOK || !strings.Contains(fmt.Sprint(body), "greater than zero") {
			t.Fatalf("spending_limit %v: %d %s", limit, code, body)
		}
	}
	code, body = postStatus(t, token, srv.URL+"/api/swarms/builds", map[string]any{"goal": "Sort parcels", "spending_limit": 40})
	if code == http.StatusOK || !strings.Contains(fmt.Sprint(body), "connect a provider") {
		t.Fatalf("a positive spending_limit should reach the steward: %d %s", code, body)
	}
	for _, tokens := range []any{0, -4} {
		code, body = postStatus(t, token, srv.URL+"/api/swarms/builds", map[string]any{"goal": "Sort parcels", "max_tokens": tokens})
		if code == http.StatusOK || !strings.Contains(fmt.Sprint(body), "greater than zero") {
			t.Fatalf("max_tokens %v: %d %s", tokens, code, body)
		}
	}
	code, body = postStatus(t, token, srv.URL+"/api/swarms/builds", map[string]any{"goal": "Sort parcels", "max_tokens": 4000000})
	if code == http.StatusOK || !strings.Contains(fmt.Sprint(body), "connect a provider") {
		t.Fatalf("a positive max_tokens should reach the steward: %d %s", code, body)
	}
	for limits, want := range map[string]string{`{"agents":99}`: "team limit agents", `{"model_tiers":["gpt-9"]}`: "not known", `{"agents":6}`: "connect a provider"} {
		code, body = postStatus(t, token, srv.URL+"/api/swarms/builds", map[string]any{"goal": "Sort parcels", "cases": []any{map[string]any{"size": 1, "answer": "big"}}, "team_limits": json.RawMessage(limits)})
		if code == http.StatusOK || !strings.Contains(fmt.Sprint(body), want) {
			t.Fatalf("team_limits %s: %d %s", limits, code, body)
		}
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

func TestOnlyAnOwnerReachesTheSteward(t *testing.T) {
	f, srv, owner := startAPI(t, "swarm-actors.db")
	tokens := map[string]string{"owner": owner}
	for _, authority := range []string{"policy", "expert"} {
		id := authority + "-1"
		if err := f.RegisterPerson(model.Person{ID: id, Name: id, Authorities: []string{authority}}); err != nil {
			t.Fatal(err)
		}
		token, err := f.IssueToken(id)
		if err != nil {
			t.Fatal(err)
		}
		tokens[authority] = token
	}
	for _, path := range []string{"/api/swarms/builds", "/api/domains/parcels/improve"} {
		for authority, token := range tokens {
			code, body := postStatus(t, token, srv.URL+path, map[string]any{"goal": "Sort parcels"})
			// This server has no model, so an owner gets past the check and stops there.
			reached := strings.Contains(fmt.Sprint(body), "connect a provider")
			if code == http.StatusOK || reached != (authority == "owner") {
				t.Fatalf("%s POST %s -> %d %v", authority, path, code, body)
			}
		}
	}
}
