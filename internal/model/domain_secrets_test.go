package model

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestTriggerSpecJSONKeepsSecretOut(t *testing.T) {
	var spec TriggerSpec
	in := `{"id":"hook","kind":"webhook","secret":"s3cret","replay_window_seconds":60}`
	if err := json.Unmarshal([]byte(in), &spec); err != nil {
		t.Fatal(err)
	}
	if spec.Secret != "s3cret" || !spec.HasSecret || spec.ID != "hook" || spec.ReplayWindowSec != 60 {
		t.Fatalf("decoded spec = %+v", spec)
	}

	// A secret set in Go or YAML has no HasSecret flag yet.
	raw, err := json.Marshal(Domain{Triggers: []TriggerSpec{{ID: "hook", Kind: "webhook", Secret: "s3cret"}}})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(raw), "s3cret") || !strings.Contains(string(raw), `"has_secret":true`) {
		t.Fatalf("encoded domain = %s", raw)
	}

	var stored Domain
	if err := json.Unmarshal(raw, &stored); err != nil {
		t.Fatal(err)
	}
	if got := stored.Triggers[0]; got.Secret != "" || !got.HasSecret || got.ID != "hook" {
		t.Fatalf("stored spec = %+v", got)
	}
}

func TestTriggerSpecJSONWithoutSecret(t *testing.T) {
	raw, err := json.Marshal(TriggerSpec{ID: "daily", Kind: "cron"})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(raw), "secret") {
		t.Fatalf("encoded spec = %s", raw)
	}
	var spec TriggerSpec
	if err := json.Unmarshal([]byte(`{"id":5}`), &spec); err == nil {
		t.Fatal("a numeric id was accepted")
	}
}

func TestDomainPublicDropsConnectorSecretsFromACopy(t *testing.T) {
	d := Domain{
		ID:            "support",
		ActionTargets: []ActionTarget{{Name: "crm", Token: "tok", Headers: map[string]string{"X-Key": "k"}}},
		MCP:           []MCPServer{{Headers: map[string]string{"Authorization": "Bearer b"}}},
	}
	pub := d.Public()
	if pub.ID != "support" || len(pub.ActionTargets) != 1 || len(pub.MCP) != 1 {
		t.Fatalf("public domain = %+v", pub)
	}
	if a := pub.ActionTargets[0]; a.Name != "crm" || a.Token != "" || a.Headers != nil || pub.MCP[0].Headers != nil {
		t.Fatalf("public domain keeps secrets: %+v", pub)
	}
	if a := d.ActionTargets[0]; a.Token != "tok" || a.Headers["X-Key"] != "k" || d.MCP[0].Headers["Authorization"] != "Bearer b" {
		t.Fatalf("Public changed the original: %+v", d)
	}
}
