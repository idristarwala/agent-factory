package api_test

import (
	"bufio"
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/idristarwala/agent-factory/internal/api"
	"github.com/idristarwala/agent-factory/internal/clock"
	"github.com/idristarwala/agent-factory/internal/engine"
	"github.com/idristarwala/agent-factory/internal/model"
	"github.com/idristarwala/agent-factory/internal/providers"
)

func TestTurnsSSEStreamsTokens(t *testing.T) {
	offline := providers.NewOffline()
	offline.DefaultAnswer = "complete"
	f, err := engine.Open(filepath.Join(t.TempDir(), "turns.db"), offline, clock.NewFrozen())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = f.Close() })
	if err := f.RegisterPerson(model.Person{ID: "owner-1", Name: "Owner", Authorities: []string{"owner"}}); err != nil {
		t.Fatal(err)
	}
	d, _, err := f.Define(engine.DefineInput{
		Goal: "g", CaseDefinition: "item", AllowedAnswers: []string{"complete"},
		Authorities:   map[string][]string{"owner": {"decide", "act", "policy"}},
		People:        []model.Person{{ID: "owner-1", Name: "Owner", Authorities: []string{"owner"}}},
		SpendingLimit: 20, HMax: 0.1, ExpertTimeLimit: 10, RandomReviewRate: engine.Float64Ptr(-1),
	})
	if err != nil {
		t.Fatal(err)
	}
	c, err := f.Admit(d.ID, "item-1", nil, "")
	if err != nil {
		t.Fatal(err)
	}
	srv := api.New(f, nil)
	token, err := f.IssueToken("owner-1")
	if err != nil {
		t.Fatal(err)
	}
	body, _ := json.Marshal(map[string]any{"message": "hello"})
	req := httptest.NewRequest(http.MethodPost, "/api/cases/"+c.ID+"/turns?stream=1", bytes.NewReader(body))
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "text/event-stream")
	rec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, req)
	if rec.Code != 200 {
		t.Fatalf("status=%d body=%s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Header().Get("Content-Type"), "text/event-stream") {
		t.Fatalf("content-type=%s", rec.Header().Get("Content-Type"))
	}
	scanner := bufio.NewScanner(strings.NewReader(rec.Body.String()))
	sawDone := false
	for scanner.Scan() {
		if strings.HasPrefix(scanner.Text(), "event: done") {
			sawDone = true
		}
	}
	if !sawDone {
		t.Fatalf("missing done event: %s", rec.Body.String())
	}
}
