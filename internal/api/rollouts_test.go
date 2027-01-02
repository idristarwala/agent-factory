package api_test

import (
	"fmt"
	"strings"
	"testing"
)

func TestRolloutRoutes(t *testing.T) {
	_, srv, token := startAPI(t, "rollouts.db")
	_ = post(t, token, srv.URL+"/api/domains/load", map[string]any{"path": writeDomain(t)})
	if rows, _ := get(t, token, srv.URL+"/api/rollouts?domain_id=catalog-cleanup").([]any); len(rows) != 0 {
		t.Fatalf("rollouts %v", rows)
	}
	for path, want := range map[string]string{
		"/api/rollouts":                  "unknown finding",
		"/api/rollouts/rol_none/start":   "unknown rollout",
		"/api/rollouts/rol_none/observe": "unknown rollout",
		"/api/rollouts/rol_none/stop":    "unknown rollout",
	} {
		if code, _ := postStatus(t, "", srv.URL+path, map[string]any{}); code != 401 {
			t.Errorf("%s without a token: %d", path, code)
		}
		code, body := postStatus(t, token, srv.URL+path, map[string]any{"domain_id": "catalog-cleanup", "finding_id": "nope"})
		if code == 200 || !strings.Contains(strings.ToLower(fmt.Sprint(body)), want) {
			t.Errorf("%s: %d %v", path, code, body)
		}
	}
}
