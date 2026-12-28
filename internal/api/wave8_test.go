package api_test

import (
	"net/http"
	"testing"
)

func TestWave1GovernanceHTTP(t *testing.T) {
	_, srv, token := startAPI(t, "wave8.db")
	dir := writeDomain(t)
	_ = post(t, token, srv.URL+"/api/domains/load", map[string]any{
		"path": dir,
		"people": []map[string]any{
			{"id": "owner-1", "name": "Owner", "authorities": []string{"owner", "expert"}},
		},
	})

	admit := func(item string) (string, string) {
		admitted := post(t, token, srv.URL+"/api/admit", map[string]any{
			"domain_id": "catalog-cleanup", "item_id": item, "auto_advance": false,
			"evidence": []map[string]any{
				{"name": "title", "status": "present", "value": "shoe", "source": "feed", "sensitivity": "internal"},
			},
		})
		caseID := admitted["id"].(string)
		proposed := post(t, token, srv.URL+"/api/propose", map[string]any{"case_id": caseID})
		proposalID := proposed["id"].(string)
		postAny(t, token, srv.URL+"/api/check", map[string]any{"proposal_id": proposalID})
		return caseID, proposalID
	}

	_, propA := admit("cluster-a")
	_, propB := admit("cluster-b")

	code, body := postStatus(t, token, srv.URL+"/api/v1/approvals/bulk-decide", map[string]any{
		"verdict": "accept", "reason": "no preview",
	})
	if code < 300 {
		t.Fatalf("bulk decide without preview should refuse: %d %#v", code, body)
	}

	preview := post(t, token, srv.URL+"/api/approvals/bulk-preview", map[string]any{
		"proposal_ids": []string{propA, propB},
	})
	items := preview["items"].([]any)
	if len(items) != 2 {
		t.Fatalf("preview items %#v", preview)
	}
	decideItems := []map[string]any{}
	for _, raw := range items {
		item := raw.(map[string]any)
		decideItems = append(decideItems, map[string]any{
			"proposal_id": item["proposal_id"], "expected_version": item["expected_version"],
		})
	}
	result := post(t, token, srv.URL+"/api/v1/approvals/bulk-decide", map[string]any{
		"preview_id": preview["id"], "preview_hash": preview["content_hash"],
		"verdict": "accept", "reason": "reviewed both changes", "items": decideItems,
	})
	if result["preview_id"] != preview["id"] {
		t.Fatalf("bulk decide %#v", result)
	}

	caseC, propC := admit("cluster-c")
	_ = post(t, token, srv.URL+"/api/corrections", map[string]any{
		"case_id": caseC, "proposal_id": propC, "correction": "split", "words": "These listings are different products and must stay split", "pin": true, "pin_reason": "human pin",
	})
	pins := get(t, token, srv.URL+"/api/v1/domains/catalog-cleanup/pins")
	pinRows, _ := pins.([]any)
	if len(pinRows) == 0 {
		t.Fatalf("expected pins, got %#v", pins)
	}
	pinID := pinRows[0].(map[string]any)["id"].(string)

	_, propD := admit("cluster-c")
	code, body = postStatus(t, token, srv.URL+"/api/decide", map[string]any{"proposal_id": propD, "verdict": "accept"})
	if code < 300 {
		t.Fatalf("overwrite of pin should refuse: %d %#v", code, body)
	}

	req, _ := http.NewRequest(http.MethodDelete, srv.URL+"/api/pins/"+pinID, nil)
	req.Header.Set("Authorization", "Bearer "+token)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode >= 300 {
		t.Fatalf("release pin status %d", resp.StatusCode)
	}

	set := post(t, token, srv.URL+"/api/proposal-sets", map[string]any{
		"domain_id": "catalog-cleanup", "title": "related clusters",
		"members": []map[string]any{
			{"item_id": "cluster-set-1", "evidence": []map[string]any{{"name": "title", "status": "present", "value": "a", "source": "feed", "sensitivity": "internal"}}},
			{"item_id": "cluster-set-2", "evidence": []map[string]any{{"name": "title", "status": "present", "value": "b", "source": "feed", "sensitivity": "internal"}}},
		},
	})
	setID := set["id"].(string)
	view, _ := get(t, token, srv.URL+"/api/proposal-sets/"+setID).(map[string]any)
	if view["set"] == nil || view["members"] == nil {
		t.Fatalf("set view %#v", view)
	}
	decided := post(t, token, srv.URL+"/api/proposal-sets/"+setID+"/decide", map[string]any{
		"verdict": "accept", "comment": "atomic", "expected_version": set["version"],
	})
	if decided["state"] != "accepted" {
		t.Fatalf("set decide %#v", decided)
	}
}
