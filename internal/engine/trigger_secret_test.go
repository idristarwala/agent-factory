package engine

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/idristarwala/agent-factory/internal/auth"
	"github.com/idristarwala/agent-factory/internal/domains"
	"github.com/idristarwala/agent-factory/internal/model"
)

const hookSecret = "domain-declared-hmac"

func webhookDomain(t *testing.T, id string) *domains.Domain {
	t.Helper()
	raw := fmt.Sprintf(`{"id":%q,"goal":"Decide whether a parcel record is complete","case_definition":"parcel",
		"skill":"Check the parcel.","allowed_answers":["complete","incomplete","cannot_answer"],"risk":"low",
		"spending_limit":50,"h_max":10,"expert_time_limit":5,
		"authorities":{"owner":["decide","act","policy"]},
		"triggers":[{"id":"hook-%s","kind":"webhook","secret":%q,"item_id":"parcel-a"}]}`, id, id, hookSecret)
	var d domains.Domain
	if err := json.Unmarshal([]byte(raw), &d); err != nil {
		t.Fatal(err)
	}
	if d.Skill == "" {
		d.Skill = "Check the parcel."
	}
	return &d
}

func TestDomainRecordNeverHoldsTriggerSecret(t *testing.T) {
	for _, dsn := range securityBackends(t) {
		f := openSecurityFactory(t, dsn)
		id := fmt.Sprintf("hooked-%d", time.Now().UnixNano())
		d, _, err := f.LoadDomainDefinition(webhookDomain(t, id), nil)
		if err != nil {
			t.Fatal(err)
		}
		// Settings changes read the domain and write it back.
		if _, err := f.SetExecutionMode(d.ID, "owner-1", model.ModePractice); err != nil {
			t.Fatal(err)
		}
		body, err := f.Store.Get("domain", d.ID)
		if err != nil {
			t.Fatal(err)
		}
		raw, _ := json.Marshal(body)
		if strings.Contains(string(raw), hookSecret) || !strings.Contains(string(raw), `"has_secret":true`) {
			t.Fatalf("%s stored domain: %s", dsn, raw)
		}

		// The signature is still checked with the declared secret, also after
		// the domain is loaded again.
		if _, _, err := f.LoadDomainDefinition(webhookDomain(t, id), nil); err != nil {
			t.Fatal(err)
		}
		payload := []byte(`{"n":1}`)
		ts := fmt.Sprint(f.Clock.Now().Unix())
		if _, err := f.IngestWebhook(d.ID, "hook-"+id, auth.SignWebhook("wrong", ts, payload), ts, "bad", payload); err == nil {
			t.Fatalf("%s accepted a wrong signature", dsn)
		}
		run, err := f.IngestWebhook(d.ID, "hook-"+id, auth.SignWebhook(hookSecret, ts, payload), ts, "good", payload)
		if err != nil || run.CaseID == "" {
			t.Fatalf("%s webhook: %#v %v", dsn, run, err)
		}
	}
}
