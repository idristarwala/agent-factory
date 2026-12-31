package engine

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/idristarwala/agent-factory/internal/model"
	"github.com/idristarwala/agent-factory/internal/providers"
	"github.com/idristarwala/agent-factory/internal/redact"
)

const (
	// checksPerAnswer is how often one disagreement is judged. The options swap
	// places in between, so a habit of picking the first one cannot decide.
	checksPerAnswer = 2
	// maxAnswerChecks is how many past answers one build may question.
	maxAnswerChecks = 40
	// answerChecker decides on corrections. The agents that gave the other
	// answer have no say in it.
	answerChecker = "agent:answer-check"
)

// doubt is a past answer that the agents answered differently.
type doubt struct {
	item      LabeledCase
	suggested any
}

// graded is a set of cases and the scores of the designs that answered them.
type graded struct {
	cases  []LabeledCase
	scores []*model.SwarmScore
}

// checkPractice checks the practice cases. Every score was made on all of them,
// so an earlier score stays comparable with a later one.
func (r *stewardRun) checkPractice(ctx context.Context, scores ...*practiceScore) {
	shown, unseen := r.sides(r.trial, 0)
	learned, hidden := graded{cases: shown}, graded{cases: unseen}
	for _, score := range scores {
		if score.all().Total == 0 {
			continue
		}
		if all := score.all(); answered(&all) != nil {
			return
		}
		learned.scores, hidden.scores = append(learned.scores, &score.shown), append(hidden.scores, &score.unseen)
	}
	// Another try and the final test come first.
	r.checkAnswers(ctx, r.testUSD()+r.caseUSD*float64(len(r.trial)), learned, hidden)
}

// checkAnswers looks at the cases where the agents disagree with the past
// answer. Being wrong is never enough: a past answer is only questioned when a
// separate check, which is not told who gave which answer, finds that the
// evidence rules it out. The scores then count the answers now in use. reserve
// is the money in USD that has to be left.
func (r *stewardRun) checkAnswers(ctx context.Context, reserve float64, groups ...graded) {
	if r.asked == nil {
		r.asked, r.compared, r.skipped = map[string]bool{}, map[string]bool{}, map[string]bool{}
	}
	var doubts []doubt
	for _, group := range groups {
		doubts = append(doubts, r.doubts(group)...)
		for _, item := range group.cases {
			r.compared[item.ID] = true
		}
	}
	doubts = doubts[:min(len(doubts), max(0, maxAnswerChecks-len(r.asked)))]
	affords := func(checks int) bool { return r.budget.left(checkCalls, checks*checksPerAnswer) > reserve }
	if len(doubts) == 0 || r.build.AnswersNote != "" || r.budget.exceeded() != nil || !affords(1) {
		return
	}
	r.step(fmt.Sprintf("Checking %d past answers the agents disagree with", len(doubts)))
	// The first check shows the price of the others.
	found := make([]*model.AnswerCheck, len(doubts))
	found[0] = r.judgeDoubt(ctx, doubts[0])
	last := len(doubts)
	for last > 1 && !affords(last-1) {
		last--
	}
	var wg sync.WaitGroup
	slots := make(chan struct{}, 8)
	for i := 1; i < last; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			slots <- struct{}{}
			defer func() { <-slots }()
			found[i] = r.judgeDoubt(ctx, doubts[i])
		}()
	}
	wg.Wait()
	r.build.TotalTokens += int(r.checkTokens.Swap(0))
	for i, check := range found[:last] {
		r.asked[doubtKey(doubts[i])] = true
		if check != nil {
			r.contradicted++
		}
	}
	if r.contradicted*2 > len(r.compared) {
		r.build.AnswersNote = fmt.Sprintf("the evidence seems to contradict %d of %d past answers, so the goal and the past answers may not mean the same thing; they were used as given", r.contradicted, len(r.compared))
		r.takeBack(groups)
		return
	}
	for _, check := range found {
		if check == nil {
			continue
		}
		for _, group := range groups {
			if !slices.ContainsFunc(group.cases, func(item LabeledCase) bool { return item.ID == check.CaseID }) {
				continue
			}
			for _, score := range group.scores {
				r.regrade(score, *check, group.cases)
			}
		}
		r.apply(*check)
	}
}

// doubts lists the cases in which every answer that differs from the past one
// is the same.
func (r *stewardRun) doubts(group graded) []doubt {
	d := model.Domain{AnswerFields: r.fields}
	got := map[string][]any{}
	for _, score := range group.scores {
		if score == nil {
			continue
		}
		for _, miss := range score.Misses {
			if miss.Error == "" && !noAnswer(miss.Got) && fmt.Sprint(miss.Got) != "cannot_answer" {
				got[miss.CaseID] = append(got[miss.CaseID], miss.Got)
			}
		}
	}
	var out []doubt
	for _, item := range group.cases {
		answers := got[item.ID]
		// People decided the settled cases, so agents do not question those.
		if len(answers) == 0 || contains(r.seen, item.ID) || r.checkOf(item.ID) != nil {
			continue
		}
		agree := !slices.ContainsFunc(answers, func(answer any) bool { return !pastAnswerMatches(d, answer, answers[0]) })
		if next := (doubt{item, answers[0]}); agree && len(r.differences(item.Expected, answers[0])) > 0 && !r.asked[doubtKey(next)] {
			out = append(out, next)
		}
	}
	return out
}

func doubtKey(d doubt) string {
	raw, _ := json.Marshal(d.suggested)
	return d.item.ID + "\n" + string(raw)
}

// differences names the parts of two answers that differ. Numbers are left out:
// an estimate that is off says nothing about the past answer.
func (r *stewardRun) differences(recorded, suggested any) []string {
	want, wantFields := asStructuredMap(recorded)
	given, givenFields := asStructuredMap(suggested)
	if len(r.fields) == 0 {
		return []string{"answer"}
	}
	if !wantFields && len(r.fields) == 1 {
		want = map[string]any{r.fields[0].Name: recorded}
	}
	if !givenFields {
		return nil
	}
	var out []string
	for _, field := range r.fields {
		was, now := want[field.Name], given[field.Name]
		if field.Type == "number" || noAnswer(now) || fmt.Sprint(now) == "cannot_answer" || answersEqual(was, now) || sameText(was, now) {
			continue
		}
		out = append(out, field.Name)
	}
	return out
}

func part(answer any, name string) any {
	if fields, ok := asStructuredMap(answer); ok {
		return fields[name]
	}
	return answer
}

// judgeDoubt asks twice which answer the evidence supports. It returns nothing
// when the past answer stands.
func (r *stewardRun) judgeDoubt(ctx context.Context, d doubt) *model.AnswerCheck {
	names := r.differences(d.item.Expected, d.suggested)
	against, reasons := map[string]int{}, map[string]string{}
	for turn := range checksPerAnswer {
		// Nothing in the request says which option is the past answer.
		pastFirst := (len(d.item.ID)+turn)%2 == 0
		questions := make([]map[string]any, 0, len(names))
		for _, name := range names {
			options := []any{part(d.suggested, name), part(d.item.Expected, name)}
			if pastFirst {
				slices.Reverse(options)
			}
			questions = append(questions, map[string]any{"field": name, "option_1": options[0], "option_2": options[1]})
		}
		verdicts, err := r.askChecker(ctx, d.item, questions)
		if err != nil {
			return nil
		}
		suggested := "option_2"
		if !pastFirst {
			suggested = "option_1"
		}
		for _, name := range names {
			if verdicts[name].fits == suggested && strings.TrimSpace(verdicts[name].reason) != "" {
				against[name]++
				reasons[name] = verdicts[name].reason
			}
		}
		if len(against) == 0 {
			return nil
		}
	}
	check := model.AnswerCheck{CaseID: d.item.ID, Input: caseInput(d.item), Recorded: d.item.Expected, Suggested: d.suggested, Status: model.AnswerCorrected}
	corrected := d.item.Expected
	var why []string
	for _, name := range names {
		if against[name] == 0 {
			continue
		}
		if against[name] < checksPerAnswer {
			check.Status = model.AnswerUnsettled
		}
		why = append(why, reasons[name])
		corrected = withPart(corrected, name, part(d.suggested, name))
	}
	check.Reason, check.Suggested = strings.Join(why, " "), corrected
	if check.Status == model.AnswerCorrected && r.in.Governance != model.GovernanceAutonomous {
		check.Status = model.AnswerWaiting
	}
	if check.Status == model.AnswerCorrected {
		check.Answer, check.DecidedBy, check.DecidedAt = corrected, answerChecker, r.f.Clock.NowISO()
	}
	return &check
}

// withPart changes one field and leaves the past answer itself untouched.
func withPart(answer any, name string, value any) any {
	fields, ok := asStructuredMap(answer)
	if !ok {
		return value
	}
	out := make(map[string]any, len(fields)+1)
	for key, old := range fields {
		out[key] = old
	}
	out[name] = value
	return out
}

type answerVerdict struct{ fits, reason string }

func (r *stewardRun) askChecker(ctx context.Context, item LabeledCase, questions []map[string]any) (map[string]answerVerdict, error) {
	opened := r.f.openImages(ctx, []LabeledCase{item})[0]
	brief := map[string]any{"goal": r.in.Goal, "case": caseInput(opened), "questions": questions}
	if len(r.in.Rules) > 0 {
		brief["known_rules"] = r.in.Rules
	}
	text := map[string]any{"type": "string"}
	req := providers.Request{
		Purpose: providers.PurposeCheckAnswer, Snapshot: asMap(redact.Value(canonicalReport(brief))), Images: providerImages(opened.Images),
		MaxTokens: 16000, SkipTruncationRetry: true, Patience: 5 * time.Minute, JSONSchemaName: "agent_factory_answer_check", JSONSchema: map[string]any{
			"type": "object", "additionalProperties": false, "required": []any{"verdicts"}, "properties": map[string]any{
				"verdicts": map[string]any{"type": "array", "items": map[string]any{
					"type": "object", "additionalProperties": false, "required": []any{"field", "reason", "fits"},
					"properties": map[string]any{"field": text, "reason": text, "fits": map[string]any{"type": "string", "enum": []any{"option_1", "option_2", "both", "unclear"}}},
				}},
			},
		},
	}
	resp, err := paidByBuild(ctx, r.steward, checkCalls).Complete(ctx, req)
	r.f.recordModelCall("", "answer-check", r.steward, resp)
	r.checkTokens.Add(int64(resp.Usage.TotalTokens))
	if err != nil {
		return nil, err
	}
	parsed := resp.Parsed
	if parsed == nil {
		parsed = providers.ExtractJSONObject(resp.Text)
	}
	out := map[string]answerVerdict{}
	for _, row := range anySlice(parsed["verdicts"]) {
		verdict := asMap(row)
		out[asString(verdict["field"])] = answerVerdict{fits: asString(verdict["fits"]), reason: asString(verdict["reason"])}
	}
	return out, nil
}

// apply keeps a check and puts the corrected answer in use.
func (r *stewardRun) apply(check model.AnswerCheck) {
	r.checks = append(r.checks, check)
	if check.LeftOut() {
		return
	}
	setAnswer(r.practice, check.CaseID, check.Answer)
	setAnswer(r.heldOut, check.CaseID, check.Answer)
}

// takeBack puts every past answer that this run questioned back in use. Checks
// of earlier runs stay, and so does what a person settled. A design that was
// already scored without a doubtful case cannot be scored on it again, so such a
// case stays out of the practice of this run, and all designs stay comparable.
func (r *stewardRun) takeBack(groups []graded) {
	shown, unseen := r.sides(r.trial, 0)
	groups = append(slices.Clone(groups), graded{shown, []*model.SwarmScore{&r.bestScore.shown}}, graded{unseen, []*model.SwarmScore{&r.bestScore.unseen}})
	mine := r.checks[r.earlier:]
	r.checks = slices.Clone(r.checks[:r.earlier])
	for _, check := range mine {
		if check.LeftOut() {
			r.skipped[check.CaseID] = true
			continue
		}
		back, done := check, map[*model.SwarmScore]bool{}
		back.Recorded, back.Answer = check.Answer, check.Recorded
		for _, group := range groups {
			if !slices.ContainsFunc(group.cases, func(item LabeledCase) bool { return item.ID == check.CaseID }) {
				continue
			}
			for _, score := range group.scores {
				if score != nil && score.Total > 0 && !done[score] {
					done[score] = true
					r.regrade(score, back, group.cases)
				}
			}
		}
		setAnswer(r.practice, check.CaseID, check.Recorded)
		setAnswer(r.heldOut, check.CaseID, check.Recorded)
	}
}

func setAnswer(cases []LabeledCase, caseID string, answer any) bool {
	found := false
	for i := range cases {
		if cases[i].ID == caseID {
			cases[i].Expected, found = answer, true
		}
	}
	return found
}

func (r *stewardRun) checkOf(caseID string) *model.AnswerCheck { return findCheck(r.checks, caseID) }

func findCheck(checks []model.AnswerCheck, caseID string) *model.AnswerCheck {
	for i := range checks {
		if checks[i].CaseID == caseID {
			return &checks[i]
		}
	}
	return nil
}

// usable drops the cases whose right answer nobody knows yet.
func usable(cases []LabeledCase, checks []model.AnswerCheck) []LabeledCase {
	out := make([]LabeledCase, 0, len(cases))
	for _, item := range cases {
		if check := findCheck(checks, item.ID); check == nil || !check.LeftOut() {
			out = append(out, item)
		}
	}
	return out
}

// regrade moves one case of a score from the past answer to the outcome of its check.
func (r *stewardRun) regrade(score *model.SwarmScore, check model.AnswerCheck, cases []LabeledCase) {
	if score == nil {
		return
	}
	d := model.Domain{AnswerFields: r.fields}
	got, at := check.Recorded, slices.IndexFunc(score.Misses, func(miss model.SwarmMiss) bool { return miss.CaseID == check.CaseID })
	missed := model.SwarmMiss{CaseID: check.CaseID, Input: check.Input, Got: got}
	if at >= 0 {
		missed = score.Misses[at]
		got = missed.Got
		score.Misses = slices.Delete(slices.Clone(score.Misses), at, at+1)
	}
	noReply := missed.Error != ""
	before := gradeAnswer(d, got, check.Recorded, noReply)
	score.Total, score.Correct = score.Total-1, score.Correct-before.Correct
	score.Fields, score.FieldsCorrect = score.Fields-before.Fields, score.FieldsCorrect-before.FieldsCorrect
	score.Numbers, score.NumbersExact, score.Closeness = score.Numbers-before.Numbers, score.NumbersExact-before.NumbersExact, score.Closeness-before.Closeness
	if check.LeftOut() {
		if noReply && score.Errors > 0 {
			score.Errors--
		}
		if score.Near != nil {
			if key, ok := nearKeyIn(cases, check.CaseID); ok {
				delete(score.Near, key)
			}
		}
		return
	}
	after := gradeAnswer(d, got, check.Answer, noReply)
	if score.Near != nil {
		if key, ok := nearKeyIn(cases, check.CaseID); ok {
			score.Near[key] = after.Closeness
		}
	}
	score.Total, score.Correct = score.Total+1, score.Correct+after.Correct
	score.Fields, score.FieldsCorrect = score.Fields+after.Fields, score.FieldsCorrect+after.FieldsCorrect
	score.Numbers, score.NumbersExact, score.Closeness = score.Numbers+after.Numbers, score.NumbersExact+after.NumbersExact, score.Closeness+after.Closeness
	if after.Correct == 0 {
		missed.Expected = check.Answer
		score.Misses = append(score.Misses, missed)
	}
}

// gradeAnswer scores one answer against the known one.
func gradeAnswer(d model.Domain, got, want any, noReply bool) model.SwarmScore {
	fields, _ := asStructuredMap(want)
	score := model.SwarmScore{Total: 1, Fields: len(fields), Numbers: len(numberFields(d))}
	if noReply {
		return score
	}
	score.FieldsCorrect = matchingFields(got, want)
	score.Closeness, score.NumbersExact = closeness(d, got, want)
	if pastAnswerMatches(d, got, want) {
		score.Correct = 1
	}
	return score
}

// settleWaiting uses the corrections that waited for a person, once the domain
// leaves such decisions to its agents.
func (r *stewardRun) settleWaiting() {
	if r.in.Governance != model.GovernanceAutonomous {
		return
	}
	r.checks = slices.Clone(r.checks)
	for i := range r.checks {
		check := &r.checks[i]
		if check.Status != model.AnswerWaiting {
			continue
		}
		check.Status, check.Answer, check.DecidedBy, check.DecidedAt = model.AnswerCorrected, check.Suggested, answerChecker, r.f.Clock.NowISO()
		setAnswer(r.practice, check.CaseID, check.Answer)
		setAnswer(r.heldOut, check.CaseID, check.Answer)
	}
}

// keepSettled takes over what a person settled while this run was working. The
// caller holds designMu.
func (r *stewardRun) keepSettled(domainID string) error {
	saved, err := r.f.loadDesign(domainID)
	if err != nil {
		return err
	}
	for _, check := range saved.Checks {
		if check.Status != model.AnswerSettled {
			continue
		}
		if own := r.checkOf(check.CaseID); own != nil {
			*own = check
		} else {
			// Another run questioned it.
			r.checks = append(r.checks, check)
		}
		setAnswer(r.practice, check.CaseID, check.Answer)
		setAnswer(r.heldOut, check.CaseID, check.Answer)
	}
	return nil
}

// saveChecks keeps what was found about past answers when the design stays.
func (r *stewardRun) saveChecks() error {
	if len(r.checks) == 0 {
		return nil
	}
	_, err := r.f.changeDesign(r.build.DomainID, func(saved *swarmDesign) {
		for _, check := range r.checks {
			own := findCheck(saved.Checks, check.CaseID)
			switch {
			case own == nil:
				saved.Checks = append(saved.Checks, check)
			case own.Status == model.AnswerSettled:
				continue
			default:
				*own = check
			}
			if !check.LeftOut() {
				setAnswer(saved.Practice, check.CaseID, check.Answer)
				setAnswer(saved.HeldOut, check.CaseID, check.Answer)
			}
		}
	})
	return err
}

// answersSummary says what became of the past answers that were questioned.
func answersSummary(build model.SwarmBuild) string {
	counts := map[string]int{}
	for _, check := range build.AnswerChecks {
		counts[check.Status]++
	}
	var parts []string
	for _, line := range []struct{ status, text string }{
		{model.AnswerCorrected, "past answers corrected because the evidence contradicts them: %d"},
		{model.AnswerWaiting, "past answers that the evidence contradicts and a person has to settle: %d"},
		{model.AnswerUnsettled, "past answers left out because the checks disagreed: %d"},
	} {
		if counts[line.status] > 0 {
			parts = append(parts, fmt.Sprintf(line.text, counts[line.status]))
		}
	}
	if build.AsGiven != nil {
		parts = append(parts, "against the held-back answers as given it got "+build.AsGiven.Tally())
	}
	if build.AnswersNote != "" {
		parts = append(parts, build.AnswersNote)
	}
	if len(parts) == 0 {
		return ""
	}
	return "; " + strings.Join(parts, "; ")
}

// PastAnswers lists the past answers of a domain that were questioned.
func (f *Factory) PastAnswers(domainID string) ([]model.AnswerCheck, error) {
	if _, err := f.getDomain(domainID); err != nil {
		return nil, err
	}
	design, err := f.loadDesign(domainID)
	if err != nil {
		return nil, err
	}
	return append([]model.AnswerCheck{}, design.Checks...), nil
}

// SettlePastAnswer lets a person put a past answer back, accept the agents'
// answer, or give another one. Agents do not question it again.
func (f *Factory) SettlePastAnswer(domainID, caseID, actorID, choice string, answer any) (model.AnswerCheck, error) {
	d, err := f.getDomain(domainID)
	if err != nil {
		return model.AnswerCheck{}, err
	}
	if err := f.requireRuleAuthority(actorID, d); err != nil {
		return model.AnswerCheck{}, err
	}
	f.designMu.Lock()
	defer f.designMu.Unlock()
	design, err := f.loadDesign(domainID)
	if err != nil {
		return model.AnswerCheck{}, err
	}
	check := findCheck(design.Checks, caseID)
	if check == nil {
		return model.AnswerCheck{}, f.refuse("PastAnswers", "no past answer of case "+caseID+" was questioned")
	}
	switch choice {
	case "restore":
		answer = check.Recorded
	case "accept":
		answer = check.Suggested
	case "set":
		if err := fitsAnswers(design, answer); err != nil {
			return model.AnswerCheck{}, f.refuse("PastAnswers", err.Error())
		}
	default:
		return model.AnswerCheck{}, f.refuse("PastAnswers", "choose restore, accept or set")
	}
	check.Status, check.Answer, check.DecidedBy, check.DecidedAt = model.AnswerSettled, answer, first(actorID, "local"), f.Clock.NowISO()
	setAnswer(design.Practice, caseID, answer)
	setAnswer(design.HeldOut, caseID, answer)
	design.UpdatedAt = f.Clock.NowISO()
	settled := *check
	if err := f.save("swarm_design", domainID, design); err != nil {
		return model.AnswerCheck{}, err
	}
	f.event("past_answer_settled", map[string]any{"domain_id": domainID, "case_id": caseID, "choice": choice, "actor_id": settled.DecidedBy})
	return settled, nil
}

// fitsAnswers refuses an answer of another shape than the past ones.
func fitsAnswers(design swarmDesign, answer any) error {
	if noAnswer(answer) {
		return fmt.Errorf("give the right answer")
	}
	known := append(append([]LabeledCase{}, design.Practice...), design.HeldOut...)
	for _, check := range design.Checks {
		// An answer that agents corrected everywhere is still one people gave.
		known = append(known, LabeledCase{Expected: check.Recorded})
	}
	answers, fields, err := answerShape(known)
	if err != nil {
		return err
	}
	if len(answers) > 0 && !contains(answers, fmt.Sprint(answer)) {
		return fmt.Errorf("the answer must be one of %s", strings.Join(answers, ", "))
	}
	given, structured := asStructuredMap(answer)
	if structured != (len(fields) > 0 && len(answers) == 0 && isStructured(design)) {
		return fmt.Errorf("the answer needs the same fields as the past answers")
	}
	for _, field := range fields {
		value := answer
		if structured {
			value = given[field.Name]
		}
		if err := validateFieldValue(field, value); err != nil {
			return err
		}
	}
	for name := range given {
		if !declaredField(model.Domain{AnswerFields: fields}, name) {
			return fmt.Errorf("the past answers have no field %s", name)
		}
	}
	return nil
}

func isStructured(design swarmDesign) bool {
	for _, item := range append(append([]LabeledCase{}, design.Practice...), design.HeldOut...) {
		_, ok := asStructuredMap(item.Expected)
		return ok
	}
	return false
}
