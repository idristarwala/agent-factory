package steward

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
	item      Case
	suggested any
}

// graded is a set of cases and the scores of the designs that answered them.
type graded struct {
	cases  []Case
	scores []*model.SwarmScore
	// heldOut marks the cases that decide whether the goal is met and which
	// design is used. Checks of those are advice and change no answer or score.
	heldOut bool
}

// checkPractice checks the practice cases. Every score was made on all of them,
// so an earlier score stays comparable with a later one.
func (r *run) checkPractice(ctx context.Context, scores ...*PracticeScore) {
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
// evidence rules it out. The practice scores then count the answers now in use.
// Held-back answers and scores stay as they are, because the checker is the model
// that made the design. reserve is the money in USD that has to be left.
func (r *run) checkAnswers(ctx context.Context, reserve float64, groups ...graded) {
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
	affords := func(checks int) bool { return r.budget.Left(CheckCalls, checks*checksPerAnswer) > reserve }
	if len(doubts) == 0 || r.build.AnswersNote != "" || r.budget.Exceeded() != nil || !affords(1) {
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
	if r.stopWhy(ctx) != "" {
		// A check that was cut off says nothing, so a resumed build asks again.
		return
	}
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
		if slices.ContainsFunc(groups, func(group graded) bool {
			return group.heldOut && slices.ContainsFunc(group.cases, func(item Case) bool { return item.ID == check.CaseID })
		}) {
			r.advise(check)
			r.checks = append(r.checks, *check)
			continue
		}
		for _, group := range groups {
			if !slices.ContainsFunc(group.cases, func(item Case) bool { return item.ID == check.CaseID }) {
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
func (r *run) doubts(group graded) []doubt {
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
		agree := !slices.ContainsFunc(answers, func(answer any) bool { return !PastAnswerMatches(d, answer, answers[0]) })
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
func (r *run) differences(recorded, suggested any) []string {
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
func (r *run) judgeDoubt(ctx context.Context, d doubt) *model.AnswerCheck {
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
	check := model.AnswerCheck{CaseID: d.item.ID, Input: CaseInput(d.item), Recorded: d.item.Expected, Suggested: d.suggested, Status: model.AnswerCorrected}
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
		useSuggested(&check, r.host.NowISO())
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

func (r *run) askChecker(ctx context.Context, item Case, questions []map[string]any) (map[string]answerVerdict, error) {
	opened := r.host.OpenImages(ctx, []Case{item})[0]
	brief := map[string]any{"goal": r.in.Goal, "case": CaseInput(opened), "questions": questions}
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
	resp, err := PaidByBuild(ctx, r.steward, CheckCalls).Complete(ctx, req)
	r.host.RecordModelCall("", "answer-check", r.steward, resp)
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
func (r *run) apply(check model.AnswerCheck) {
	r.checks = append(r.checks, check)
	if check.LeftOut() {
		return
	}
	setAnswer(r.practice, check.CaseID, check.Answer)
}

func useSuggested(check *model.AnswerCheck, now string) {
	check.Status, check.Answer, check.DecidedBy, check.DecidedAt = model.AnswerCorrected, check.Suggested, answerChecker, now
}

// advise turns a check of a held-back answer into advice. The answer given
// stays in use.
func (r *run) advise(check *model.AnswerCheck) {
	check.HeldOut, check.Answer, check.DecidedBy, check.DecidedAt = true, check.Recorded, "", ""
	if check.Status == model.AnswerCorrected || check.Status == model.AnswerWaiting {
		check.Status = model.AnswerWaiting
		if r.in.Governance == model.GovernanceAutonomous {
			check.Status = model.AnswerSuspected
		}
	}
}

// adviseOnHeldOut puts back the held-back answers that agents changed in builds
// before such checks became advice. What a person settled stays.
func (r *run) adviseOnHeldOut() {
	r.checks = slices.Clone(r.checks)
	for i := range r.checks {
		check := &r.checks[i]
		if check.Status == model.AnswerSettled || !slices.ContainsFunc(r.heldOut, func(item Case) bool { return item.ID == check.CaseID }) {
			continue
		}
		r.advise(check)
		setAnswer(r.heldOut, check.CaseID, check.Recorded)
	}
}

// takeBack puts every past answer that this run questioned back in use. Checks
// of earlier runs stay, and so does what a person settled. A design that was
// already scored without a doubtful case cannot be scored on it again, so such a
// case stays out of the practice of this run, and all designs stay comparable.
func (r *run) takeBack(groups []graded) {
	shown, unseen := r.sides(r.trial, 0)
	groups = append(slices.Clone(groups), graded{cases: shown, scores: []*model.SwarmScore{&r.bestScore.shown}}, graded{cases: unseen, scores: []*model.SwarmScore{&r.bestScore.unseen}})
	mine := r.checks[r.earlier:]
	r.checks = slices.Clone(r.checks[:r.earlier])
	for _, check := range mine {
		if check.HeldOut {
			continue
		}
		if check.LeftOut() {
			r.skipped[check.CaseID] = true
			continue
		}
		back, done := check, map[*model.SwarmScore]bool{}
		back.Recorded, back.Answer = check.Answer, check.Recorded
		for _, group := range groups {
			if !slices.ContainsFunc(group.cases, func(item Case) bool { return item.ID == check.CaseID }) {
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
	}
}

func setAnswer(cases []Case, caseID string, answer any) bool {
	found := false
	for i := range cases {
		if cases[i].ID == caseID {
			cases[i].Expected, found = answer, true
		}
	}
	return found
}

func (r *run) checkOf(caseID string) *model.AnswerCheck { return FindCheck(r.checks, caseID) }

func FindCheck(checks []model.AnswerCheck, caseID string) *model.AnswerCheck {
	for i := range checks {
		if checks[i].CaseID == caseID {
			return &checks[i]
		}
	}
	return nil
}

// Usable drops the cases whose right answer nobody knows yet.
func Usable(cases []Case, checks []model.AnswerCheck) []Case {
	return usable(cases, checks)
}

func usable(cases []Case, checks []model.AnswerCheck) []Case {
	out := make([]Case, 0, len(cases))
	for _, item := range cases {
		if check := FindCheck(checks, item.ID); check == nil || !check.LeftOut() {
			out = append(out, item)
		}
	}
	return out
}

// regrade moves one case of a score from the past answer to the outcome of its check.
func (r *run) regrade(score *model.SwarmScore, check model.AnswerCheck, cases []Case) {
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
	score := model.SwarmScore{Total: 1, Fields: len(fields), Numbers: len(NumberFields(d))}
	if noReply {
		return score
	}
	score.FieldsCorrect = MatchingFields(got, want)
	score.Closeness, score.NumbersExact = Closeness(d, got, want)
	if PastAnswerMatches(d, got, want) {
		score.Correct = 1
	}
	return score
}

// settleWaiting uses the corrections that waited for a person, once the domain
// leaves such decisions to its agents.
func (r *run) settleWaiting() {
	if r.in.Governance != model.GovernanceAutonomous {
		return
	}
	r.checks = slices.Clone(r.checks)
	for i := range r.checks {
		check := &r.checks[i]
		if check.Status != model.AnswerWaiting || check.HeldOut {
			continue
		}
		useSuggested(check, r.host.NowISO())
		setAnswer(r.practice, check.CaseID, check.Answer)
	}
}

// keepSettled takes over what a person settled while this run was working. The
// caller holds designMu.
func (r *run) keepSettled(domainID string) error {
	saved, err := r.host.LoadDesign(domainID)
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

// saveFindings keeps what was found about past answers when the design stays,
// and which held-back cases the comparison used up.
func (r *run) saveFindings() error {
	used := r.usedHeldOut()
	if len(r.checks) == 0 && len(used) == 0 {
		return nil
	}
	_, err := r.host.ChangeDesign(r.build.DomainID, func(saved *Design) {
		for _, check := range r.checks {
			own := FindCheck(saved.Checks, check.CaseID)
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
		saved.retire(used, r.build.ID, r.host.NowISO())
	})
	return err
}

// usedHeldOut are the held-back cases an improvement was decided on. A new build
// only reports on them, so its first improvement may still use them.
func (r *run) usedHeldOut() []Case {
	if r.build.Kind != "improve" || !r.heldOutCompared || r.build.Previous == nil {
		return nil
	}
	return r.scoredHeldOut
}

// answersSummary says what became of the past answers that were questioned.
func answersSummary(build model.SwarmBuild) string {
	counts, heldOut := map[string]int{}, 0
	for _, check := range build.AnswerChecks {
		if check.HeldOut {
			heldOut++
			if check.Status != model.AnswerWaiting {
				continue
			}
		}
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
	if heldOut > 0 {
		parts = append(parts, fmt.Sprintf("held-back answers that look wrong and still count as given: %d", heldOut))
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
func (b *Builder) PastAnswers(domainID string) ([]model.AnswerCheck, error) {
	if _, err := b.host.GetDomain(domainID); err != nil {
		return nil, err
	}
	design, err := b.host.LoadDesign(domainID)
	if err != nil {
		return nil, err
	}
	return append([]model.AnswerCheck{}, design.Checks...), nil
}

// SettlePastAnswer lets a person put a past answer back, accept the agents'
// answer, or give another one. Agents do not question it again.
func (b *Builder) SettlePastAnswer(domainID, caseID, actorID, choice string, answer any) (model.AnswerCheck, error) {
	d, err := b.host.GetDomain(domainID)
	if err != nil {
		return model.AnswerCheck{}, err
	}
	if err := b.host.RequireRuleAuthority(actorID, d); err != nil {
		return model.AnswerCheck{}, err
	}
	b.host.LockDesign()
	defer b.host.UnlockDesign()
	design, err := b.host.LoadDesign(domainID)
	if err != nil {
		return model.AnswerCheck{}, err
	}
	check := FindCheck(design.Checks, caseID)
	if check == nil {
		return model.AnswerCheck{}, b.host.Refuse("PastAnswers", "no past answer of case "+caseID+" was questioned")
	}
	switch choice {
	case "restore":
		answer = check.Recorded
	case "accept":
		answer = check.Suggested
	case "set":
		if err := fitsAnswers(design, answer); err != nil {
			return model.AnswerCheck{}, b.host.Refuse("PastAnswers", err.Error())
		}
	default:
		return model.AnswerCheck{}, b.host.Refuse("PastAnswers", "choose restore, accept or set")
	}
	check.HeldOut = false
	check.Status, check.Answer, check.DecidedBy, check.DecidedAt = model.AnswerSettled, answer, first(actorID, "local"), b.host.NowISO()
	setAnswer(design.Practice, caseID, answer)
	setAnswer(design.HeldOut, caseID, answer)
	design.UpdatedAt = b.host.NowISO()
	settled := *check
	if err := b.host.Save("swarm_design", domainID, design); err != nil {
		return model.AnswerCheck{}, err
	}
	b.host.Event("past_answer_settled", map[string]any{"domain_id": domainID, "case_id": caseID, "choice": choice, "actor_id": settled.DecidedBy})
	return settled, nil
}

// fitsAnswers refuses an answer of another shape than the past ones.
func fitsAnswers(design Design, answer any) error {
	if noAnswer(answer) {
		return fmt.Errorf("give the right answer")
	}
	known := append(append([]Case{}, design.Practice...), design.HeldOut...)
	for _, check := range design.Checks {
		// An answer that agents corrected everywhere is still one people gave.
		known = append(known, Case{Expected: check.Recorded})
	}
	answers, fields, err := AnswerShape(known)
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

func isStructured(design Design) bool {
	for _, item := range append(append([]Case{}, design.Practice...), design.HeldOut...) {
		_, ok := asStructuredMap(item.Expected)
		return ok
	}
	return false
}
