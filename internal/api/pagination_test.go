package api_test

import (
	"encoding/json"
	"net/http"
	"testing"
)

func TestListEndpointsPaginateAndKeepDefaultArray(t *testing.T) {
	_, srv, token := startAPI(t, "wave4-page.db")
	dir := writeDomain(t)
	_ = post(t, token, srv.URL+"/api/domains/load", map[string]any{
		"path": dir,
		"people": []map[string]any{
			{"id": "owner-1", "name": "Owner", "authorities": []string{"owner", "expert"}},
		},
	})
	for i := 0; i < 3; i++ {
		_ = post(t, token, srv.URL+"/api/admit", map[string]any{
			"domain_id": "catalog-cleanup", "item_id": "cluster-page-" + string(rune('a'+i)), "auto_advance": false,
		})
	}
	all := get(t, token, srv.URL+"/api/cases")
	rows, ok := all.([]any)
	if !ok || len(rows) < 3 {
		t.Fatalf("default list should stay an array: %#v", all)
	}
	paged := get(t, token, srv.URL+"/api/cases?limit=1")
	obj, ok := paged.(map[string]any)
	if !ok {
		t.Fatalf("paginated list should be an object: %#v", paged)
	}
	items, _ := obj["items"].([]any)
	if len(items) != 1 || obj["next_cursor"] == "" || obj["total"].(float64) < 3 {
		t.Fatalf("pagination payload %#v", obj)
	}
	next := get(t, token, srv.URL+"/api/cases?limit=1&cursor="+obj["next_cursor"].(string))
	nextObj := next.(map[string]any)
	nextItems := nextObj["items"].([]any)
	if len(nextItems) != 1 {
		t.Fatalf("cursor page %#v", nextObj)
	}
	if fmtID(items[0]) == fmtID(nextItems[0]) {
		t.Fatal("cursor returned the same item")
	}
}

func fmtID(v any) string {
	row, _ := v.(map[string]any)
	if row == nil {
		b, _ := json.Marshal(v)
		return string(b)
	}
	if id, ok := row["id"].(string); ok {
		return id
	}
	return ""
}

func TestPaginationRequiresAuth(t *testing.T) {
	_, srv, _ := startAPI(t, "wave4-page-auth.db")
	resp, err := http.Get(srv.URL + "/api/cases?limit=1")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("status=%d", resp.StatusCode)
	}
}
