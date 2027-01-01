package api_test

import (
	"fmt"
	"net/http"
	"strings"
	"testing"

	"github.com/idristarwala/agent-factory/internal/model"
)

func TestSpendingRoute(t *testing.T) {
	f, srv, token := startAPI(t, "spending.db")
	domain := map[string]any{"id": "parcels", "version": "1.0.0", "goal": "Sort parcels", "case_definition": "parcel", "allowed_answers": []string{"big", "small"},
		"skill": "Sort by size.", "risk": "low", "h_max": 0.05, "expert_time_limit": 40, "authorities": map[string]any{"owner": []string{"decide", "policy"}}}
	load := func() (int, any) {
		return postStatus(t, token, srv.URL+"/api/domains/load", map[string]any{"domain": domain})
	}
	if code, body := load(); code < 400 {
		t.Fatalf("a missing limit was taken for no limit: %d %s", code, fmt.Sprint(body))
	}
	// The engine refuses it too, so no other way in can leave the limit out.
	for _, limit := range []any{nil, 0, -1} {
		define := map[string]any{"DomainID": "letters", "Goal": "Sort letters", "CaseDefinition": "letter", "AllowedAnswers": []string{"big", "small"},
			"Risk": "low", "HMax": 0.05, "ExpertTimeLimit": 40, "Skill": "Sort by size."}
		if limit != nil {
			define["SpendingLimit"] = limit
		}
		code, body := postStatus(t, token, srv.URL+"/api/define", define)
		if code < 400 || !strings.Contains(fmt.Sprint(body), "spending_limit must be positive") {
			t.Fatalf("limit %v: %d %s", limit, code, fmt.Sprint(body))
		}
		define["SpendingLimit"] = 5
		if code, body := postStatus(t, token, srv.URL+"/api/define", define); code != http.StatusOK {
			t.Fatalf("%d %s", code, fmt.Sprint(body))
		}
	}
	domain["unlimited_spending"] = true
	if code, body := load(); code != http.StatusOK {
		t.Fatalf("load %d %s", code, fmt.Sprint(body))
	}
	if spent, err := f.Spending("parcels"); err != nil || !spent.Unlimited {
		t.Fatalf("%+v err %v", spent, err)
	}
	if err := f.RegisterPerson(model.Person{ID: "policy-1", Name: "Policy", Authorities: []string{"policy", "decide"}}); err != nil {
		t.Fatal(err)
	}
	policy, err := f.IssueToken("policy-1")
	if err != nil {
		t.Fatal(err)
	}
	path := srv.URL + "/api/domains/parcels/spending"
	if code, _ := postStatus(t, policy, path, map[string]any{"spending_limit": 5}); code != http.StatusForbidden {
		t.Fatalf("someone who is not an owner got %d", code)
	}
	for _, bad := range []map[string]any{{}, {"spending_limit": -1}, {"spending_limit": 5, "unlimited_spending": true}} {
		if code, body := postStatus(t, token, path, bad); code < 400 || code >= 500 {
			t.Fatalf("%v: %d %s", bad, code, fmt.Sprint(body))
		}
	}
	if code, body := postStatus(t, token, path, map[string]any{"spending_limit": 5}); code != http.StatusOK {
		t.Fatalf("%d %s", code, fmt.Sprint(body))
	}
	if spent, err := f.Spending("parcels"); err != nil || spent.Unlimited || spent.LimitUSD != 5 {
		t.Fatalf("%+v err %v", spent, err)
	}
}
