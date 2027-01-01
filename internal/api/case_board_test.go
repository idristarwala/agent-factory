package api_test

import (
	"bufio"
	"net/http"
	"strings"
	"testing"
	"time"
)

func TestCaseBoardHTTPAndRBAC(t *testing.T) {
	f, srv, token := startAPI(t, "board.db")
	dir := writeDomain(t)
	loaded := post(t, token, srv.URL+"/api/domains/load", map[string]any{
		"path": dir,
		"people": []map[string]any{
			{"id": "owner-1", "name": "Owner", "authorities": []string{"owner", "expert"}},
		},
	})
	domainID := loaded["domain"].(map[string]any)["id"].(string)
	admitted := post(t, token, srv.URL+"/api/cases", map[string]any{"domain_id": domainID, "item_id": "cluster-board", "auto_advance": false})
	caseID := admitted["id"].(string)

	unauth, err := http.Get(srv.URL + "/api/cases/" + caseID + "/board")
	if err != nil {
		t.Fatal(err)
	}
	_ = unauth.Body.Close()
	if unauth.StatusCode != http.StatusUnauthorized {
		t.Fatalf("unauthenticated board -> %d", unauth.StatusCode)
	}

	posted := post(t, token, srv.URL+"/api/cases/"+caseID+"/board", map[string]any{
		"kind": "steer", "body": "please check @matcher",
	})
	if posted["seq"] == nil || posted["kind"] != "steer" {
		t.Fatalf("post=%#v", posted)
	}
	view := get(t, token, srv.URL+"/api/cases/"+caseID+"/board").(map[string]any)
	messages := view["messages"].([]any)
	if len(messages) != 1 {
		t.Fatalf("messages=%#v", messages)
	}

	req, err := http.NewRequest(http.MethodGet, srv.URL+"/api/cases/"+caseID+"/board/stream", nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer "+token)
	client := &http.Client{Timeout: 2 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		t.Fatalf("stream -> %d", resp.StatusCode)
	}
	if !strings.Contains(resp.Header.Get("Content-Type"), "text/event-stream") {
		t.Fatalf("content-type=%s", resp.Header.Get("Content-Type"))
	}
	scanner := bufio.NewScanner(resp.Body)
	saw := false
	for scanner.Scan() {
		if strings.Contains(scanner.Text(), "please check @matcher") {
			saw = true
			break
		}
	}
	if !saw {
		t.Fatal("stream did not emit the posted board message")
	}
	_ = f
}

func TestCaseBoardRejectsWrongMethod(t *testing.T) {
	_, srv, token := startAPI(t, "board-method.db")
	req, err := http.NewRequest(http.MethodPut, srv.URL+"/api/cases/missing/board", nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer "+token)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusMethodNotAllowed && resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("PUT board -> %d", resp.StatusCode)
	}
}
