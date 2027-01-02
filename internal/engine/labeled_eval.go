package engine

import (
	"bufio"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/idristarwala/agent-factory/internal/ids"
	"github.com/idristarwala/agent-factory/internal/learning"
	"github.com/idristarwala/agent-factory/internal/model"
	"github.com/idristarwala/agent-factory/internal/obs"
	"github.com/idristarwala/agent-factory/internal/providers"
	"github.com/idristarwala/agent-factory/internal/source"
	"github.com/idristarwala/agent-factory/internal/steward"
	"github.com/idristarwala/agent-factory/internal/store"
)

// LabeledCase is one past case with a known ground-truth answer.
type LabeledCase = steward.Case

func LoadLabeledCases(path string) ([]LabeledCase, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	trim := strings.TrimSpace(string(raw))
	if trim == "" {
		return nil, fmt.Errorf("labeled case file is empty")
	}
	if strings.HasPrefix(trim, "[") {
		var cases []LabeledCase
		if err := json.Unmarshal(raw, &cases); err != nil {
			return nil, err
		}
		return cases, nil
	}
	if strings.HasPrefix(trim, "{") && !strings.Contains(trim, "\n") {
		var one LabeledCase
		if err := json.Unmarshal(raw, &one); err != nil {
			return nil, err
		}
		return []LabeledCase{one}, nil
	}
	var cases []LabeledCase
	scanner := bufio.NewScanner(strings.NewReader(string(raw)))
	scanner.Buffer(make([]byte, 0, 64*1024), 4*1024*1024)
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" {
			continue
		}
		var item LabeledCase
		if err := json.Unmarshal([]byte(line), &item); err != nil {
			return nil, fmt.Errorf("labeled case line: %w", err)
		}
		cases = append(cases, item)
	}
	return cases, scanner.Err()
}

func (f *Factory) EvaluateLabeledCases(domainID, actorID, casesPath, mode string, cases []LabeledCase) (run model.EvalRun, err error) {
	if actorID != "" {
		if _, err := f.requirePolicyActor(actorID, "Evaluate"); err != nil {
			// Domain authors running locally may omit a stored actor; HTTP always supplies one.
			if actorID != "local" {
				return model.EvalRun{}, err
			}
		}
	}
	d, err := f.getDomain(domainID)
	if err != nil {
		return model.EvalRun{}, err
	}
	if len(cases) == 0 && casesPath != "" {
		loaded, err := LoadLabeledCases(casesPath)
		if err != nil {
			return model.EvalRun{}, err
		}
		cases = loaded
	}
	if len(cases) == 0 {
		return model.EvalRun{}, f.refuse("Evaluate", "at least one labeled case is required")
	}
	if mode == "" {
		mode = "offline"
	}
	runID := "eval-" + domainID
	if _, lockErr := f.LockEvaluator("eval", runID, domainID, nil); lockErr != nil {
		return model.EvalRun{}, lockErr
	}
	scratch, cleanup, err := f.scratchEvalFactory(d, mode)
	if err != nil {
		return model.EvalRun{}, err
	}
	defer cleanup()
	ctx, span := obs.StartStep(obs.WithDomain(f.gradedContext(), d.ID), "eval.run", obs.WithAttrs("agent_factory.eval.mode", mode, "agent_factory.eval.cases", len(cases)))
	defer func() { endStep(span, err) }()
	scratch.traceCtx, scratch.throwaway = ctx, true
	run, err = scratch.evaluateLabeledOnFactory(d, casesPath, mode, cases)
	if err != nil {
		return model.EvalRun{}, err
	}
	lock, verifyErr := f.VerifyEvaluatorLock("eval", runID, domainID, nil)
	if verifyErr != nil {
		return model.EvalRun{}, verifyErr
	}
	if run.Scorecard == nil {
		run.Scorecard = map[string]any{}
	}
	run.Scorecard["evaluator_hash"] = lock.Hash
	run.Scorecard["trace_id"] = span.Trace()
	traceEvalRun(span, run)
	if rate, ok := run.Scorecard["exact_match_rate"].(float64); ok {
		// The cases ran once, whatever the replication policy asks of other runs.
		run.Scorecard["replication"] = map[string]any{"n": 1, "mean": rate, "worst": rate, "status": "not_run"}
	}
	if err := f.Store.PutEvalRun(run); err != nil {
		return model.EvalRun{}, err
	}
	f.event("evaluate_labeled", map[string]any{"eval_run_id": run.ID, "domain_id": d.ID, "total_cases": len(cases), "exact_match_rate": run.Scorecard["exact_match_rate"]})
	return run, nil
}

func (f *Factory) scratchEvalFactory(d model.Domain, mode string) (*Factory, func(), error) {
	dir, err := os.MkdirTemp("", "af-eval-*")
	if err != nil {
		return nil, nil, err
	}
	cleanup := func() {
		_ = os.RemoveAll(dir)
	}
	provider := f.Provider
	if mode != "live" {
		provider = providers.NewOffline()
	}
	st, err := store.OpenThrowaway(filepath.Join(dir, "eval.db"))
	if err != nil {
		cleanup()
		return nil, nil, err
	}
	scratch, err := openWith(st, provider, f.Clock)
	if err != nil {
		cleanup()
		return nil, nil, err
	}
	cleanup = func() {
		_ = scratch.Close()
		_ = os.RemoveAll(dir)
	}
	if err := scratch.save("domain", d.ID, d); err != nil {
		cleanup()
		return nil, nil, err
	}
	if d.CurrentConfigurationID != "" {
		cfg, cfgErr := f.getConfig(d.CurrentConfigurationID)
		if cfgErr != nil {
			cleanup()
			return nil, nil, cfgErr
		}
		//invariant:allow strictwrites -- copies the configuration unchanged into a scratch store
		if err := scratch.save("configuration", cfg.ID, cfg); err != nil {
			cleanup()
			return nil, nil, err
		}
		for _, lessonID := range cfg.ActiveLessonIDs {
			lesson, lesErr := f.getLesson(lessonID)
			if lesErr != nil {
				continue
			}
			_ = scratch.save("lesson", lesson.ID, lesson)
		}
	}
	lessons, _ := f.Store.Find("lesson", "domain_id", d.ID)
	for _, raw := range lessons {
		lesson, lesErr := decode[model.Lesson](raw)
		if lesErr != nil || lesson.State != model.LessonActive {
			continue
		}
		_ = scratch.save("lesson", lesson.ID, lesson)
	}
	f.mu.RLock()
	for key, person := range f.People {
		if !f.ownsMapKey(key) {
			continue
		}
		_, id := splitTenantMapKey(key)
		_ = scratch.save("person", id, person)
		scratch.People[scratch.mapKey(id)] = person
	}
	if loaded, ok := f.Domains[f.mapKey(d.ID)]; ok {
		scratch.Domains[scratch.mapKey(d.ID)] = loaded
	}
	if src, ok := f.Sources[f.mapKey(d.ID)]; ok {
		scratch.Sources[scratch.mapKey(d.ID)] = src
	}
	if src, ok := f.CustomSources[f.mapKey(d.ID)]; ok {
		scratch.CustomSources[scratch.mapKey(d.ID)] = src
	}
	if decl, ok := f.Declaratives[f.mapKey(d.ID)]; ok {
		scratch.Declaratives[scratch.mapKey(d.ID)] = decl
		scratch.borrowed = map[*source.Declarative]bool{decl: true}
	}
	f.mu.RUnlock()
	if addons, err := f.Store.ListAddons(); err == nil {
		for _, addon := range addons {
			_ = scratch.Store.PutAddon(addon)
		}
	}
	if pins, err := f.Store.ListAddonPins(d.ID); err == nil {
		for _, pin := range pins {
			_ = scratch.Store.PutAddonPin(pin)
		}
	}
	if pins, err := f.Store.ListPins(d.ID, false); err == nil {
		for _, pin := range pins {
			_ = scratch.Store.PutPin(pin)
		}
	}
	if memories, err := f.Store.ListMemories(d.ID, "", true, true); err == nil {
		for _, rec := range memories {
			_ = scratch.Store.PutMemory(rec)
		}
	}
	scratch.Roles = f.Roles
	if mode != "live" {
		scratch.Roles = providers.BindRoles(scratch.Provider)
	}
	return scratch, cleanup, nil
}

func (f *Factory) evaluateLabeledOnFactory(d model.Domain, casesPath, mode string, cases []LabeledCase) (model.EvalRun, error) {
	runID := ids.New("eval")
	startUsage := f.TokenUsage()
	started := time.Now()
	perCase := []map[string]any{}
	exact := 0
	fieldHits, fieldTotal := 0, 0
	checkPass, checkTotal := 0, 0
	tp, fp, fn, tn := 0, 0, 0, 0
	var latencyTotal float64
	auto := false
	for i, item := range cases {
		caseStart := time.Now()
		itemID := item.ItemID
		if itemID == "" {
			itemID = item.ID
		}
		if itemID == "" {
			itemID = fmt.Sprintf("eval-%d", i+1)
		}
		itemID = runID + ":" + itemID
		evidence := item.Evidence
		if len(evidence) == 0 {
			evidence = item.Observations
		}
		admitted, err := f.admitLinked(f.traceCtx, "evaluation", AdmitOptions{
			DomainID: d.ID, ItemID: itemID, AutoAdvance: &auto, Input: item.Input,
			Metadata: map[string]any{"eval_run_id": runID, "eval": true}, Evidence: evidence,
			Images: item.Images, Unattended: true,
		})
		row := map[string]any{"id": first(item.ID, itemID), "expected": item.Expected}
		if err != nil {
			row["error"] = err.Error()
			perCase = append(perCase, row)
			continue
		}
		if admitted.SnapshotID == "" {
			if _, err := f.Observe(admitted.ID, nil); err != nil {
				row["error"] = err.Error()
				perCase = append(perCase, row)
				continue
			}
		}
		prop, err := f.Propose(admitted.ID, "")
		if err != nil {
			row["error"] = err.Error()
			perCase = append(perCase, row)
			continue
		}
		checks, _ := f.Check(prop.ID, nil)
		passedChecks := 0
		for _, chk := range checks {
			checkTotal++
			if chk.Finding == model.CheckPassed {
				checkPass++
				passedChecks++
			}
		}
		score := scoreAgainstTruth(d, prop.Answer, item.Expected)
		matched := answersEqual(prop.Answer, item.Expected) || fmt.Sprint(prop.Answer) == fmt.Sprint(item.Expected)
		if matched {
			exact++
		}
		if domainHasFields(d) {
			got, _ := asStructuredMap(prop.Answer)
			want, _ := asStructuredMap(item.Expected)
			for _, field := range d.AnswerFields {
				fieldTotal++
				if learning.FieldValuesEqual(field, got[field.Name], want[field.Name]) {
					fieldHits++
				}
			}
		} else {
			fieldTotal++
			if matched {
				fieldHits++
			}
		}
		wantIntervene := labeledIntervention(item)
		gotIntervene := predictedIntervention(prop.Answer)
		switch {
		case wantIntervene && gotIntervene:
			tp++
		case !wantIntervene && gotIntervene:
			fp++
		case wantIntervene && !gotIntervene:
			fn++
		default:
			tn++
		}
		elapsed := time.Since(caseStart).Seconds()
		latencyTotal += elapsed
		row["case_id"] = admitted.ID
		row["proposal_id"] = prop.ID
		row["proposed"] = prop.Answer
		row["exact_match"] = matched
		row["score"] = score
		row["trace_id"] = admitted.TraceID
		scored := domainWithNumbers(d, cases)
		if near, _ := closeness(scored, asNumberAnswer(scored, prop.Answer), asNumberAnswer(scored, item.Expected)); len(numberFields(scored)) > 0 {
			row["closeness"] = near
		}
		row["checks_passed"] = passedChecks
		row["checks_total"] = len(checks)
		row["latency_seconds"] = elapsed
		row["cited_case_ids"] = prop.CitedCaseIDs
		f.traceCaseScore(runID, row)
		if !matched {
			row["diff"] = map[string]any{"expected": item.Expected, "proposed": prop.Answer}
		}
		perCase = append(perCase, row)
	}
	endUsage := f.TokenUsage()
	total := len(cases)
	precision, recall, fpr := 0.0, 0.0, 0.0
	if tp+fp > 0 {
		precision = float64(tp) / float64(tp+fp)
	}
	if tp+fn > 0 {
		recall = float64(tp) / float64(tp+fn)
	}
	if fp+tn > 0 {
		fpr = float64(fp) / float64(fp+tn)
	}
	exactRate, fieldRate, checkRate := 0.0, 0.0, 0.0
	if total > 0 {
		exactRate = float64(exact) / float64(total)
	}
	if fieldTotal > 0 {
		fieldRate = float64(fieldHits) / float64(fieldTotal)
	}
	if checkTotal > 0 {
		checkRate = float64(checkPass) / float64(checkTotal)
	}
	scorecard := map[string]any{
		"total_cases":            total,
		"exact_match":            exact,
		"exact_match_rate":       exactRate,
		"field_level_accuracy":   fieldRate,
		"precision_intervention": precision,
		"recall_intervention":    recall,
		"false_positive_rate":    fpr,
		"true_positives":         tp,
		"false_positives":        fp,
		"false_negatives":        fn,
		"true_negatives":         tn,
		"check_pass_rate":        checkRate,
		"latency_seconds":        time.Since(started).Seconds(),
		"mean_latency_seconds":   latencyTotal / float64(max(total, 1)),
		"token_usage": map[string]int{
			"prompt_tokens":     endUsage["prompt_tokens"] - startUsage["prompt_tokens"],
			"completion_tokens": endUsage["completion_tokens"] - startUsage["completion_tokens"],
			"total_tokens":      endUsage["total_tokens"] - startUsage["total_tokens"],
			"calls":             endUsage["calls"] - startUsage["calls"],
		},
		"cases": perCase,
		"mode":  mode,
	}
	addSameAsToday(scorecard, d, cases, perCase)
	run := model.EvalRun{ID: runID, DomainID: d.ID, Mode: mode, CasesPath: casesPath, Scorecard: scorecard, CreatedAt: f.Clock.NowISO()}
	return run, nil
}

// addSameAsToday scores repeating today's value on numeric cases and records
// the design score, the baseline score, and the skill over that baseline.
func addSameAsToday(scorecard map[string]any, d model.Domain, cases []LabeledCase, perCase []map[string]any) {
	d = domainWithNumbers(d, cases)
	if len(numberFields(d)) == 0 {
		return
	}
	baseline, compared := scoreSameAsToday(d, cases)
	if compared == 0 {
		return
	}
	want := map[int]bool{}
	for _, i := range comparedIndexes(d, cases) {
		want[i] = true
	}
	designNear, numbers := 0.0, 0.0
	fields := numberFields(d)
	for i, item := range cases {
		if i >= len(perCase) || !want[i] {
			continue
		}
		row := perCase[i]
		if answer, ok := sameAsTodayAnswer(d, item, fields); ok {
			row["same_as_today"] = answer
		}
		if near, ok := row["closeness"].(float64); ok {
			designNear += near
		}
		numbers += float64(len(fields))
	}
	designRate := 0.0
	if numbers > 0 {
		designRate = designNear / numbers
	}
	minSkill := defaultMinSkill
	if d.Scoring != nil && d.Scoring.MinSkill != nil {
		minSkill = *d.Scoring.MinSkill
	}
	skill := skillOver(designRate, baseline.Rate())
	scorecard["design_rate"] = designRate
	scorecard["baseline_rate"] = baseline.Rate()
	scorecard["baseline_cases"] = compared
	scorecard["skill"] = skill
	scorecard["min_skill"] = minSkill
	scorecard["same_as_today"] = baseline
}

func (f *Factory) ListEvalRuns(domainID string) ([]model.EvalRun, error) {
	return f.Store.ListEvalRuns(domainID)
}

func labeledIntervention(item LabeledCase) bool {
	if item.CleanControl != nil && *item.CleanControl {
		return false
	}
	if item.Intervention != nil {
		return *item.Intervention
	}
	return predictedIntervention(item.Expected)
}

func predictedIntervention(answer any) bool {
	text := strings.TrimSpace(fmt.Sprint(answer))
	return text != "" && text != "<nil>" && text != "cannot_answer"
}

func max(a, b int) int {
	if a > b {
		return a
	}
	return b
}
