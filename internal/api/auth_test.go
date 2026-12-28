package api_test

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/idristarwala/agent-factory/internal/model"
)

func TestUnauthenticatedReadAndWriteReturn401(t *testing.T) {
	_, srv, _ := startAPI(t, "unauth.db")
	for _, path := range []string{"/api/status", "/api/metrics", "/api/cases", "/api/lessons", "/api/auth/me"} {
		resp, err := http.Get(srv.URL + path)
		if err != nil {
			t.Fatal(err)
		}
		_ = resp.Body.Close()
		if resp.StatusCode != http.StatusUnauthorized {
			t.Fatalf("GET %s -> %d", path, resp.StatusCode)
		}
	}
	code, _ := postStatus(t, "", srv.URL+"/api/admit", map[string]any{"domain_id": "x", "item_id": "y"})
	if code != http.StatusUnauthorized {
		t.Fatalf("unauthenticated write -> %d", code)
	}
	health, err := http.Get(srv.URL + "/healthz")
	if err != nil {
		t.Fatal(err)
	}
	_ = health.Body.Close()
	if health.StatusCode != 200 {
		t.Fatalf("healthz -> %d", health.StatusCode)
	}
}

func TestSpoofedActorIDIsIgnored(t *testing.T) {
	f, srv, token := startAPI(t, "spoof.db")
	dir := writeDomain(t)
	_ = post(t, token, srv.URL+"/api/domains/load", map[string]any{
		"path": dir,
		"people": []map[string]any{
			{"id": "owner-1", "name": "Owner", "authorities": []string{"owner", "expert"}},
			{"id": "clerk-1", "name": "Clerk", "authorities": []string{"clerk"}},
		},
	})
	if err := f.RegisterPerson(model.Person{ID: "clerk-1", Name: "Clerk", Authorities: []string{"clerk"}}); err != nil {
		t.Fatal(err)
	}
	clerkToken, err := f.IssueToken("clerk-1")
	if err != nil {
		t.Fatal(err)
	}
	loaded := get(t, token, srv.URL+"/api/status")
	if loaded == nil {
		t.Fatal("owner status failed")
	}
	domainID := "catalog-cleanup"
	admitted := post(t, token, srv.URL+"/api/admit", map[string]any{"domain_id": domainID, "item_id": "spoof-1", "auto_advance": false})
	caseID := admitted["id"].(string)
	_ = post(t, token, srv.URL+"/api/observe", map[string]any{
		"case_id": caseID,
		"evidence": []map[string]any{
			{"name": "title", "status": "present", "value": "running shoe", "source": "feed", "sensitivity": "internal"},
		},
	})
	proposed := post(t, token, srv.URL+"/api/propose", map[string]any{"case_id": caseID})
	proposalID := proposed["id"].(string)
	_ = postAny(t, token, srv.URL+"/api/check", map[string]any{"proposal_id": proposalID})

	req, err := http.NewRequest(http.MethodPost, srv.URL+"/api/decide?actor_id=owner-1", bytes.NewReader(mustJSON(t, map[string]any{
		"proposal_id": proposalID, "actor_id": "owner-1", "verdict": "accept", "comment": "spoof",
	})))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+clerkToken)
	req.Header.Set("X-Actor-Id", "owner-1")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode < 300 {
		t.Fatal("clerk spoofing owner-1 should not decide")
	}
	raw, _ := f.Store.Get("proposal", proposalID)
	if raw["decision_id"] != nil && raw["decision_id"] != "" {
		t.Fatalf("spoofed decide persisted: %#v", raw)
	}

	fb := post(t, clerkToken, srv.URL+"/api/feedback", map[string]any{
		"speaker_id": "owner-1", "words": "Failed barcode and missing specs must stay unanswered",
		"domain_id": domainID,
	})
	if fb["speaker_id"] != "clerk-1" {
		t.Fatalf("speaker_id spoof succeeded: %#v", fb)
	}
}

func TestCrossOriginRequestIsForbidden(t *testing.T) {
	_, srv, token := startAPI(t, "cors.db")
	req, err := http.NewRequest(http.MethodPost, srv.URL+"/api/admit", bytes.NewReader(mustJSON(t, map[string]any{
		"domain_id": "x", "item_id": "y",
	})))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Origin", "https://evil.example")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("cross-origin -> %d", resp.StatusCode)
	}
	if got := resp.Header.Get("Access-Control-Allow-Origin"); got == "*" {
		t.Fatal("wildcard CORS is forbidden")
	}
}

func TestGuestDefineCannotGrantOwnerAndPersistsNothing(t *testing.T) {
	f, srv, token := startAPI(t, "guest-define.db")
	dir := writeDomain(t)
	_ = post(t, token, srv.URL+"/api/domains/load", map[string]any{
		"path": dir,
		"people": []map[string]any{
			{"id": "owner-1", "name": "Owner", "authorities": []string{"owner", "expert"}},
		},
	})
	if err := f.RegisterPerson(model.Person{ID: "guest-1", Name: "Guest", Authorities: []string{"guest"}}); err != nil {
		t.Fatal(err)
	}
	guestToken, err := f.IssueToken("guest-1")
	if err != nil {
		t.Fatal(err)
	}
	before, _ := f.Store.All("person")
	code, body := postStatus(t, guestToken, srv.URL+"/api/define", map[string]any{
		"Goal": "take over", "CaseDefinition": "cluster",
		"AllowedAnswers": []string{"normalize"}, "SpendingLimit": 10, "HMax": 0.1, "ExpertTimeLimit": 5,
		"Authorities": map[string]any{"owner": []string{"decide", "act", "policy"}},
		"People": []map[string]any{
			{"id": "guest-1", "name": "Guest", "authorities": []string{"owner"}},
		},
	})
	if code < 300 {
		t.Fatalf("guest define should fail, got %d %#v", code, body)
	}
	raw, err := f.Store.Get("person", "guest-1")
	if err != nil || raw == nil {
		t.Fatal("guest record missing")
	}
	auths, _ := raw["authorities"].([]any)
	for _, item := range auths {
		if item == "owner" {
			t.Fatalf("guest gained owner: %#v", raw)
		}
	}
	after, _ := f.Store.All("person")
	if len(after) != len(before) {
		t.Fatalf("person count changed %d -> %d", len(before), len(after))
	}
	domains, _ := f.Store.All("domain")
	for _, d := range domains {
		if d["goal"] == "take over" {
			t.Fatalf("refused define persisted domain %#v", d)
		}
	}

	lesson, err := f.CaptureLesson("catalog-cleanup", "Hold incomplete clusters", "owner", "", map[string]any{"kind": "all"}, model.LessonJudgment)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = f.PrepareActivation(lesson.ID, "owner-1", model.LessonJudgment)
	code, body = postStatus(t, guestToken, srv.URL+"/api/lessons/activate", map[string]any{
		"lesson_id": lesson.ID, "actor_id": "owner-1", "force": true,
	})
	if code < 300 {
		t.Fatalf("guest owner-only approval should fail, got %d %#v", code, body)
	}
}

func TestFeedbackRecordsSpeakerAuthorityAndRefusesUnknown(t *testing.T) {
	f, srv, token := startAPI(t, "speaker.db")
	dir := writeDomain(t)
	_ = post(t, token, srv.URL+"/api/domains/load", map[string]any{
		"path": dir,
		"people": []map[string]any{
			{"id": "owner-1", "name": "Owner", "authorities": []string{"owner", "expert"}},
			{"id": "clerk-1", "name": "Clerk", "authorities": []string{"clerk"}},
		},
	})
	if err := f.RegisterPerson(model.Person{ID: "clerk-1", Name: "Clerk", Authorities: []string{"clerk"}}); err != nil {
		t.Fatal(err)
	}
	clerkToken, err := f.IssueToken("clerk-1")
	if err != nil {
		t.Fatal(err)
	}
	fb := post(t, clerkToken, srv.URL+"/api/feedback", map[string]any{
		"speaker_id": "owner-1",
		"words":      "Failed barcode and missing specs must stay unanswered",
		"domain_id":  "catalog-cleanup",
	})
	if fb["speaker_id"] != "clerk-1" {
		t.Fatalf("feedback speaker=%#v", fb)
	}
	lessons, _ := f.Store.All("lesson")
	found := false
	for _, lesson := range lessons {
		if lesson["origin_feedback_id"] == fb["id"] {
			found = true
			if lesson["authority"] == "owner" {
				t.Fatalf("clerk feedback recorded owner authority: %#v", lesson)
			}
			if lesson["authority"] != "clerk" {
				t.Fatalf("expected clerk authority, got %#v", lesson)
			}
		}
	}
	if !found && fb["outcome"] != "asked" {
		t.Fatalf("expected clerk lesson or clarifying question, feedback=%#v lessons=%#v", fb, lessons)
	}

	if err := f.RegisterPerson(model.Person{ID: "mute-1", Name: "Mute", Authorities: nil}); err != nil {
		t.Fatal(err)
	}
	muteToken, err := f.IssueToken("mute-1")
	if err != nil {
		t.Fatal(err)
	}
	code, body := postStatus(t, muteToken, srv.URL+"/api/feedback", map[string]any{
		"words": "Failed barcode and missing specs must stay unanswered", "domain_id": "catalog-cleanup",
	})
	if code < 300 {
		t.Fatalf("unauthorized speaker should be refused, got %d %#v", code, body)
	}

	req, err := http.NewRequest(http.MethodPost, srv.URL+"/api/feedback", bytes.NewReader(mustJSON(t, map[string]any{
		"speaker_id": "nobody", "words": "Failed barcode and missing specs must stay unanswered", "domain_id": "catalog-cleanup",
	})))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("unknown speaker without auth -> %d", resp.StatusCode)
	}
}

func TestLoginSetsStrictSessionCookie(t *testing.T) {
	_, srv, token := startAPI(t, "login.db")
	req, err := http.NewRequest(http.MethodPost, srv.URL+"/api/auth/login", bytes.NewReader(mustJSON(t, map[string]any{"token": token})))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		body, _ := io.ReadAll(resp.Body)
		t.Fatalf("login -> %d %s", resp.StatusCode, body)
	}
	cookie := resp.Header.Get("Set-Cookie")
	if !strings.Contains(cookie, "HttpOnly") || !strings.Contains(strings.ToLower(cookie), "samesite=strict") {
		t.Fatalf("cookie=%s", cookie)
	}
	var principal map[string]any
	if err := json.NewDecoder(resp.Body).Decode(&principal); err != nil {
		t.Fatal(err)
	}
	if principal["id"] != "owner-1" {
		t.Fatalf("principal=%#v", principal)
	}

	meReq, _ := http.NewRequest(http.MethodGet, srv.URL+"/api/auth/me", nil)
	for _, c := range resp.Cookies() {
		meReq.AddCookie(c)
	}
	meResp, err := http.DefaultClient.Do(meReq)
	if err != nil {
		t.Fatal(err)
	}
	defer meResp.Body.Close()
	if meResp.StatusCode != 200 {
		t.Fatalf("me -> %d", meResp.StatusCode)
	}
}

func mustJSON(t *testing.T, body map[string]any) []byte {
	t.Helper()
	raw, err := json.Marshal(body)
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

func TestHashedTokensAreNotStoredPlaintext(t *testing.T) {
	f, _, token := startAPI(t, "hash.db")
	actor, err := f.Store.ActorByTokenHash(token)
	if err != nil {
		t.Fatal(err)
	}
	if actor != "" {
		t.Fatal("plaintext token must not be stored as the lookup key")
	}
}
