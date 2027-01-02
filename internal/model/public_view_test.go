package model

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestPublicDomainHasNoCredentialsAndLeavesTheOriginalAlone(t *testing.T) {
	d := Domain{
		ActionTargets: []ActionTarget{{Token: "token-1", Headers: map[string]string{"X-Key": "header-1"}}},
		MCP:           []MCPServer{{Headers: map[string]string{"Authorization": "header-2"}}},
	}
	raw, err := json.Marshal(d.Public())
	if err != nil {
		t.Fatal(err)
	}
	for _, secret := range []string{"token-1", "header-1", "header-2"} {
		if strings.Contains(string(raw), secret) {
			t.Fatalf("the public domain shows %s: %s", secret, raw)
		}
	}
	if d.ActionTargets[0].Token != "token-1" || d.ActionTargets[0].Headers == nil || d.MCP[0].Headers == nil {
		t.Fatalf("the original lost its credentials: %+v", d)
	}
}

func TestTriggerSecretIsReadButNeverWritten(t *testing.T) {
	var spec TriggerSpec
	if err := json.Unmarshal([]byte(`{"id":"orders","kind":"webhook","secret":"hunter2"}`), &spec); err != nil {
		t.Fatal(err)
	}
	if spec.ID != "orders" || spec.Kind != "webhook" || spec.Secret != "hunter2" || !spec.HasSecret {
		t.Fatalf("spec=%+v", spec)
	}
	raw, err := json.Marshal(spec)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(raw), "hunter2") || !strings.Contains(string(raw), `"has_secret":true`) {
		t.Fatalf("raw=%s", raw)
	}
	var stored TriggerSpec
	if err := json.Unmarshal(raw, &stored); err != nil {
		t.Fatal(err)
	}
	if stored.Secret != "" || !stored.HasSecret {
		t.Fatalf("stored=%+v", stored)
	}
	if err := json.Unmarshal([]byte(`{"id":7}`), &spec); err == nil {
		t.Fatal("a malformed trigger was accepted")
	}
}

func TestSpendingLimits(t *testing.T) {
	for _, c := range []struct {
		limit     float64
		unlimited bool
		ok        bool
	}{{5, false, true}, {0, true, true}, {0, false, false}, {-1, false, false}, {5, true, false}, {NoLimitUSD, false, false}} {
		if err := CheckSpending(c.limit, c.unlimited); (err == nil) != c.ok {
			t.Errorf("CheckSpending(%v, %v) = %v", c.limit, c.unlimited, err)
		}
	}
	if got := (Domain{SpendingLimit: 5}).LimitUSD(); got != 5 {
		t.Errorf("limit=%v", got)
	}
	if got := (Domain{UnlimitedSpending: true}).LimitUSD(); got != NoLimitUSD {
		t.Errorf("limit=%v", got)
	}
}

func TestUnsettledAnswersAreLeftOut(t *testing.T) {
	for status, want := range map[string]bool{
		AnswerWaiting: true, AnswerUnsettled: true, AnswerCorrected: false, AnswerSettled: false, AnswerSuspected: false,
	} {
		if got := (AnswerCheck{Status: status}).LeftOut(); got != want {
			t.Errorf("%s: left out=%v", status, got)
		}
		if (AnswerCheck{Status: status, HeldOut: true}).LeftOut() {
			t.Errorf("%s: a held-back answer stopped grading", status)
		}
	}
}
