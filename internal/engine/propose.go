package engine

import (
	"errors"
	"fmt"
	"math"
	"strings"

	"github.com/idristarwala/agent-factory/internal/errs"
	"github.com/idristarwala/agent-factory/internal/governance"
	"github.com/idristarwala/agent-factory/internal/ids"
	"github.com/idristarwala/agent-factory/internal/model"
	"github.com/idristarwala/agent-factory/internal/providers"
)

func (f *Factory) recordModelCall(domainID, role string, provider providers.Provider, resp providers.Response) {
	body := map[string]any{"role": role, "provider": provider.Name(), "model": providers.ModelOf(provider)}
	if usage := usageFields(resp.Usage); usage != nil {
		for k, v := range usage {
			body[k] = v
		}
	}
	f.event("model_call", body)
	total := resp.Usage.TotalTokens
	if total == 0 {
		total = resp.Usage.PromptTokens + resp.Usage.CompletionTokens
	}
	cost := 0.0
	if domainID != "" {
		if d, err := f.getDomain(domainID); err == nil {
			cost = usageCostModel(d, resp.Usage, 0, providers.ModelOf(provider))
		}
	}
	_ = f.Store.RecordUsage(ids.New("use"), domainID, role, resp.Usage.PromptTokens, resp.Usage.CompletionTokens, resp.Usage.ReasoningTokens, total, cost, f.Clock.NowISO())
}

func (f *Factory) settleModelCall(d model.Domain, role, reservation string, fallback float64, usage providers.Usage, failed bool) error {
	cost := math.Max(0, usageCostModel(d, usage, fallback, providers.ModelOf(f.ProviderFor(role)))-usage.PaidUSD)
	if failed && usage.TotalTokens == 0 && usage.PromptTokens == 0 && usage.CompletionTokens == 0 {
		cost = 0
	}
	if reservation == "" {
		if cost == 0 {
			return nil
		}
		id, err := f.ReserveBudget(d.ID, cost)
		if err != nil {
			return err
		}
		return f.Store.SettleBudget(id, &cost)
	}
	if failed && cost == 0 {
		return f.Store.ReleaseBudget(reservation)
	}
	return f.Store.SettleBudget(reservation, &cost)
}

func (f *Factory) failModelCall(c model.Case, d model.Domain, reason string) error {
	return f.failModelCallErr(c, d, reason, nil)
}

func (f *Factory) failModelCallErr(c model.Case, d model.Domain, reason string, cause error) error {
	// A provider HTTP timeout is also DeadlineExceeded. Count it unless this
	// case's bound job context is the one that ended.
	if ctx := f.callContext(c.ID); ctx.Err() != nil {
		if cause != nil {
			return cause
		}
		return ctx.Err()
	}
	c.Attempts++
	c.UpdatedAt = f.Clock.NowISO()
	if err := f.saveCase(c); err != nil {
		return err
	}
	if c.Attempts >= d.MaxAttempts {
		if _, err := f.setCondition(c, governance.NoAnswerCondition(d), reason); err != nil {
			return err
		}
		if errs.IsRateLimited(cause) {
			return errs.NewRateLimited(reason)
		}
		return modelCallFailed{f.refuse("Propose", reason), cause}
	}
	if _, err := f.setCondition(c, model.CaseWaitingForOutside, reason); err != nil {
		return err
	}
	if errs.IsRateLimited(cause) {
		return errs.NewRateLimited(reason)
	}
	return modelCallFailed{f.refuse("Propose", reason), cause}
}

// modelCallFailed is a refusal that still knows why the model call failed.
type modelCallFailed struct{ refused, cause error }

func (e modelCallFailed) Error() string { return e.refused.Error() }

func (e modelCallFailed) Unwrap() []error {
	if e.cause == nil {
		return []error{e.refused}
	}
	return []error{e.refused, e.cause}
}

// gotNoAnswer tells a provider that did not answer from an answer that was
// refused for what it said.
func gotNoAnswer(err error) bool {
	var failed *providers.ProviderError
	if errors.As(err, &failed) {
		return failed.Kind != providers.ErrInvalid
	}
	return err != nil && !errs.IsRefused(err)
}

func lessonIDs(lessons []model.Lesson) []string {
	out := make([]string, 0, len(lessons))
	for _, lesson := range lessons {
		out = append(out, lesson.ID)
	}
	return out
}

func (f *Factory) complete(d model.Domain, req providers.Request, facts []model.Evidence, lessons []string) (providers.Response, error) {
	return f.completeCase("", d, req, facts, lessons)
}

func (f *Factory) completeForCase(d model.Domain, caseID string, req providers.Request, facts []model.Evidence, lessons []string) (providers.Response, error) {
	return f.completeCase(caseID, d, req, facts, lessons)
}

func (f *Factory) completeCase(caseID string, d model.Domain, req providers.Request, facts []model.Evidence, lessons []string) (providers.Response, error) {
	worker := f.workerProvider()
	if worker.Name() == "offline" && (len(d.OfflineRules) > 0 || domainHasFields(d)) {
		cited := []any{}
		for _, fact := range facts {
			if fact.Sensitivity != model.SensitivitySecret {
				cited = append(cited, fact.ID)
			}
		}
		if domainHasFields(d) {
			input := map[string]any{}
			if req.Snapshot != nil {
				input = asMap(req.Snapshot["input"])
			}
			values, fields, reasons := f.applyOfflineFieldRules(d, facts, lessons, input)
			if len(retryReasonsFromRequest(req)) > 0 {
				values, fields, reasons = f.applyOfflineFieldRules(d, facts, lessons, input)
			}
			parsed := map[string]any{"answer": values, "fields": fieldAnswerDocs(fields), "reasons": reasons, "doubt": 0.2, "cited_evidence": cited}
			return providers.Response{Text: fmt.Sprint(parsed), Parsed: parsed}, nil
		}
		answer, reasons := applyOfflineRules(d.OfflineRules, facts, lessons, d.AllowedAnswers)
		parsed := map[string]any{"answer": answer, "reasons": reasons, "doubt": 0.2, "cited_evidence": cited}
		return providers.Response{Text: fmt.Sprint(parsed), Parsed: parsed}, nil
	}
	if req.MaxTokens <= 0 {
		req.MaxTokens = f.completionTokenBudget(d, providers.Usage{})
	}
	resp, err := f.completeProvider(f.callContext(caseID), d, caseID, worker, req)
	f.recordModelCall(d.ID, "worker", worker, resp)
	return resp, err
}

func applyOfflineRules(rules []map[string]any, facts []model.Evidence, lessons []string, allowed []string) (string, []any) {
	byName := map[string]model.Evidence{}
	for _, fact := range facts {
		byName[fact.Name] = fact
	}
	lessonText := strings.ToLower(strings.Join(lessons, " "))
	for _, rule := range rules {
		when, _ := rule["when"].(string)
		answer, _ := rule["answer"].(string)
		field, _ := rule["field"].(string)
		fact := byName[field]
		switch when {
		case "missing":
			if fact.Status != model.EvidencePresent {
				return answer, []any{"offline rule: missing " + field}
			}
		case "empty":
			if fact.Status != model.EvidencePresent || isEmpty(fact.Value) {
				return answer, []any{"offline rule: empty " + field}
			}
		}
	}
	for _, rule := range rules {
		when, _ := rule["when"].(string)
		answer, _ := rule["answer"].(string)
		needle, _ := rule["lesson"].(string)
		if when == "lesson_contains" && needle != "" && strings.Contains(lessonText, strings.ToLower(needle)) {
			return answer, []any{"offline rule: lesson contains"}
		}
	}
	for _, rule := range rules {
		when, _ := rule["when"].(string)
		answer, _ := rule["answer"].(string)
		field, _ := rule["field"].(string)
		fact := byName[field]
		switch when {
		case "missing", "empty":
			continue
		case "contains":
			needle, _ := rule["value"].(string)
			if fact.Status == model.EvidencePresent && strings.Contains(strings.ToLower(fmt.Sprint(fact.Value)), strings.ToLower(needle)) {
				return answer, []any{"offline rule: contains"}
			}
		case "contains_any":
			text := strings.ToLower(fmt.Sprint(fact.Value))
			for _, v := range stringSlice(rule["values"]) {
				if strings.Contains(text, strings.ToLower(v)) {
					return answer, []any{"offline rule: contains_any"}
				}
			}
		case "truthy":
			if fact.Status == model.EvidencePresent && truthy(fact.Value) {
				return answer, []any{"offline rule: truthy"}
			}
		case "truthy_and_lesson":
			needle, _ := rule["lesson"].(string)
			if fact.Status == model.EvidencePresent && truthy(fact.Value) && strings.Contains(lessonText, strings.ToLower(needle)) {
				return answer, []any{"offline rule: truthy and lesson"}
			}
		case "distinct_gt":
			key, _ := rule["key"].(string)
			n := int(asFloat(rule["n"]))
			if fact.Status == model.EvidencePresent && distinctCount(fact.Value, key) > n {
				return answer, []any{"offline rule: distinct"}
			}
		case "lesson_and_distinct":
			needle, _ := rule["lesson"].(string)
			key, _ := rule["key"].(string)
			if strings.Contains(lessonText, strings.ToLower(needle)) && distinctCount(fact.Value, key) > 1 {
				return answer, []any{"offline rule: lesson and distinct"}
			}
		case "default":
			return answer, []any{"offline rule: default"}
		}
	}
	if len(allowed) > 0 {
		return allowed[0], []any{"offline default"}
	}
	return "cannot_answer", []any{"no rule matched"}
}

func retryReasonsFrom(c model.Case) []string {
	if c.Metadata == nil {
		return nil
	}
	return stringSlice(c.Metadata["check_retry_reasons"])
}

func retryReasonsFromRequest(req providers.Request) []string {
	return append([]string{}, req.CheckRetryReasons...)
}

func answerFieldDocs(d model.Domain) []map[string]any {
	if len(d.AnswerFields) == 0 {
		return nil
	}
	out := make([]map[string]any, 0, len(d.AnswerFields))
	for _, field := range d.AnswerFields {
		out = append(out, map[string]any{
			"name": field.Name, "type": field.Type, "required": field.Required,
			"description": field.Description, "enum": field.Enum, "pattern": field.Pattern,
			"unordered": field.Unordered,
		})
	}
	return out
}
