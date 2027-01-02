package lessons

import (
	"fmt"
	"strings"
	"testing"

	"github.com/idristarwala/agent-factory/internal/checks"
	"github.com/idristarwala/agent-factory/internal/model"
)

func TestCheckContextLeavesSecretEvidenceOut(t *testing.T) {
	const secret = "s3cr3t-value"
	ctx := checkContext(model.Proposal{Answer: "yes"}, model.Case{}, []model.Evidence{
		{Name: "token", Status: model.EvidencePresent, Value: secret, Sensitivity: model.SensitivitySecret},
		{Name: "sku", Status: model.EvidencePresent, Value: "A1"},
	})
	if strings.Contains(fmt.Sprintf("%#v", ctx), secret) {
		t.Fatalf("the secret reached the checks: %#v", ctx)
	}
	got := checks.Evaluate(checks.Spec{ID: "c", Message: "bad", Assert: map[string]any{"field": "evidence.token", "op": "eq", "value": "guess"}}, ctx)
	if got.Finding != "could_not_tell" || strings.Contains(got.Detail, secret) {
		t.Fatalf("secret check: %#v", got)
	}
	got = checks.Evaluate(checks.Spec{ID: "c", Message: "bad", Assert: map[string]any{"field": "evidence.sku", "op": "eq", "value": "B2"}}, ctx)
	if got.Finding != "failed" || !strings.Contains(got.Detail, "A1") {
		t.Fatalf("other evidence: %#v", got)
	}
}
