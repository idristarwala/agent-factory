package engine

import (
	"context"
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/idristarwala/agent-factory/internal/canonical"
	"github.com/idristarwala/agent-factory/internal/domains"
	"github.com/idristarwala/agent-factory/internal/errs"
	"github.com/idristarwala/agent-factory/internal/ids"
	"github.com/idristarwala/agent-factory/internal/learning"
	"github.com/idristarwala/agent-factory/internal/model"
	"github.com/idristarwala/agent-factory/internal/providers"
	"github.com/idristarwala/agent-factory/internal/redact"
	"github.com/idristarwala/agent-factory/internal/store"
)

const (
	defaultBuildRounds   = 3
	defaultBuildAgents   = 4
	defaultBuildTokens   = 3_000_000
	defaultBuildLimitUSD = 25.0
	buildShards          = 8
	maxStewardExamples   = 60
	maxStewardMisses     = 12
	maxStewardCauses     = 6
	// probeCases show what a case costs before the rest are tried.
	probeCases = 8
	// teamReplies is how often agents may answer each other on one case.
	teamReplies = 2
	// maxCaseTokens and maxCaseSeconds bound a team however long the case is.
	maxCaseTokens     = 2_000_000
	maxCaseSeconds    = 3600
	stalledBuildAfter = 30 * time.Minute
	// goalRate is the share of held-back answers that must be right.
	goalRate = 0.8
	// defaultMinSkill is how much lower a numeric design's error must be than
	// repeating today's value. 0.10 means at least 10% less error.
	defaultMinSkill = 0.10
	// finalTestMargin is extra room kept for the held-back test, because later
	// cases can cost more than the ones already measured.
	finalTestMargin = 1.5
	// minFinalTestCases is the smallest held-back subset that can still say
	// something about a design. The operator UI uses the same floor.
	minFinalTestCases = 6
)

// BuildSwarmInput is all the steward needs: a goal, and past cases when there are any.
type BuildSwarmInput struct {
	Goal  string
	Cases []LabeledCase
	// Rules are known up front, in plain language.
	Rules []string
	// Answers reply to questions a previous build asked.
	Answers map[string]string
	// DomainID names the new domain. The steward picks a name when it is empty.
	DomainID  string
	ActorID   string
	MaxRounds int
	MaxAgents int
	// MaxTokens is the token cap for this build. Zero uses the factory default,
	// scaled up when the spending limit is above the factory default. A negative
	// value is refused.
	MaxTokens int
	// Governance says who settles changes inside the domain: agents
	// (autonomous, the default) or a person (hybrid and human_governed).
	Governance string
	// SpendingLimit is the new domain's limit in USD, and what building it may cost.
	// Zero uses the factory default. A negative value is refused.
	SpendingLimit float64
	// webSearch is the owner's own choice, when they changed what a design set.
	webSearch *bool
	// UnlimitedSpending is an owner's choice to have no limit.
	UnlimitedSpending bool
	// MinSkill is how much lower a numeric design's error must be than repeating
	// today's value. Zero means the default of 10%. A negative value is refused.
	MinSkill float64
}

// answerRetries are the pauses before a past case that got no answer is tried again.
var answerRetries = []time.Duration{time.Second, 4 * time.Second, 15 * time.Second}

type stewardDraftDomain struct {
	ID             string
	CaseDefinition string
	Skill          string
	Answers        []string
	Agents         []model.SpecialistTemplate
	Assumptions    []string
	Questions      []string
	Change         string
	Tools          []string
}

// BuildSwarm lets the steward turn a goal into a working domain. It drafts the
// instructions and the agents, tries them on past cases, corrects its own
// mistakes, and measures the result on cases it never saw. The team is kept
// only when it beats one agent there. The new domain starts in practice mode
// with no permissions or outside actions, and no tools but those in grantsFor.
func (f *Factory) BuildSwarm(ctx context.Context, in BuildSwarmInput) (model.SwarmBuild, error) {
	run, err := f.prepareBuild(in)
	if err != nil {
		return model.SwarmBuild{}, err
	}
	return run.finish(ctx, run.create)
}

// StartSwarmBuild checks the request, then builds in the background. Read the
// returned record again to follow it.
func (f *Factory) StartSwarmBuild(in BuildSwarmInput) (model.SwarmBuild, error) {
	run, err := f.prepareBuild(in)
	if err != nil {
		return model.SwarmBuild{}, err
	}
	return run.start(run.create)
}

func (f *Factory) prepareBuild(in BuildSwarmInput) (*stewardRun, error) {
	if err := f.requireBuilder(in.ActorID, "BuildSwarm"); err != nil {
		return nil, err
	}
	in.Goal = strings.TrimSpace(in.Goal)
	if in.Goal == "" {
		return nil, f.refuse("BuildSwarm", "a goal is required")
	}
	steward := f.ProviderFor(providers.RoleSteward)
	if steward.Name() == "offline" {
		return nil, f.refuse("BuildSwarm", "the steward needs a model; connect a provider first")
	}
	for _, words := range in.Rules {
		if learning.AsksToWidenPower(words) {
			return nil, f.refuse("BuildSwarm", "a rule cannot widen access or skip safeguards")
		}
	}
	if math.IsNaN(in.MinSkill) || math.IsInf(in.MinSkill, 0) || in.MinSkill < 0 {
		return nil, f.refuse("BuildSwarm", "min skill must be a finite number that is not negative")
	}
	if in.DomainID != "" {
		if in.DomainID != slugID(in.DomainID) {
			return nil, f.refuse("BuildSwarm", "a domain id uses lowercase letters, digits, and hyphens")
		}
		if _, err := f.getDomain(in.DomainID); err == nil {
			return nil, f.refuse("BuildSwarm", "domain "+in.DomainID+" already exists")
		}
	}
	switch in.Governance {
	case "", model.GovernanceAutonomous, model.GovernanceHybrid, model.GovernanceHumanGoverned:
	default:
		return nil, f.refuse("BuildSwarm", "governance is autonomous, hybrid or human_governed")
	}
	in, err := buildDefaults(in)
	if err != nil {
		return nil, f.refuse("BuildSwarm", err.Error())
	}
	answers, fields, err := answerShape(in.Cases)
	if err != nil {
		return nil, f.refuse("BuildSwarm", err.Error())
	}
	practice, heldOut := splitPastCases(in.Cases)
	run := &stewardRun{f: f, steward: steward, in: in, practice: practice, heldOut: heldOut, unseen: hideCases(practice, nil, 0), maySpend: in.limitUSD(), answers: answers, fields: fields}
	run.build = model.SwarmBuild{
		ID: ids.New("build"), Kind: "build", Goal: in.Goal, Status: model.SwarmBuildRunning, CreatedBy: in.ActorID, CreatedAt: f.Clock.NowISO(),
		PracticeCases: len(practice), HeldOutCases: len(heldOut), Agents: []model.SpecialistTemplate{}, Rounds: []model.SwarmBuildRound{},
		SpendingLimit: in.SpendingLimit, UnlimitedSpending: in.UnlimitedSpending, MaxTokens: in.MaxTokens,
	}
	return run, nil
}

func (r *stewardRun) create(ctx context.Context) error {
	if err := r.readRules(ctx); err != nil {
		return r.keepOrFail(ctx, err)
	}
	r.design(ctx, map[string]any{})
	if r.build.Status == model.SwarmBuildNeedsAnswers {
		return nil
	}
	if r.best == nil {
		r.build.Status = model.SwarmBuildFailed
		r.build.Reason = first(r.stopWhy(ctx), first(r.build.Reason, "no design loaded: "+lastRoundError(r.build.Rounds)))
		return nil
	}
	practice := r.bestScore.all()
	if err := answered(&practice); err != nil {
		return err
	}
	if why := r.stopWhy(ctx); why != "" {
		return r.keepUntested(why)
	}
	if err := r.prepareFinalTest(); err != nil {
		return r.keepUntested(err.Error())
	}
	r.examine(ctx)
	if why := r.unfinishedTest(ctx); why != "" {
		return r.keepUntested(why)
	}
	return r.adopt()
}

// keepOrFail keeps a scored design when the build stops, and fails only when
// there is nothing scored to keep.
func (r *stewardRun) keepOrFail(ctx context.Context, err error) error {
	if r.best == nil {
		return err
	}
	practice := r.bestScore.all()
	if answered(&practice) != nil {
		return err
	}
	why := r.stopWhy(ctx)
	if why == "" {
		why = err.Error()
	}
	return r.keepUntested(why)
}

// readRules prepares the rules supplied with the goal. A rule that contradicts
// an earlier one is left for a person once the domain exists.
func (r *stewardRun) readRules(ctx context.Context) error {
	if len(r.in.Rules) == 0 {
		return nil
	}
	r.step("Reading the rules you gave")
	for _, words := range r.in.Rules {
		lesson, err := r.f.suppliedRule(ctx, model.Domain{Goal: r.in.Goal}, buildCaller(r.in.ActorID), words, r.rules)
		if err != nil {
			return err
		}
		if len(lesson.ConflictsWith) > 0 || lesson.WaitReason != "" {
			r.waiting = append(r.waiting, lesson)
			continue
		}
		r.rules = append(r.rules, lesson)
	}
	r.in.Rules = ruleStatements(r.rules)
	return nil
}

// start saves the record and does the work in the background.
func (r *stewardRun) start(work func(context.Context) error) (model.SwarmBuild, error) {
	r.step("Reading the goal and the past cases")
	if r.saveErr != nil {
		return r.build, r.saveErr
	}
	begun := r.build
	go func() { _, _ = r.finish(context.Background(), work) }()
	return begun, nil
}

func (r *stewardRun) finish(ctx context.Context, work func(context.Context) error) (model.SwarmBuild, error) {
	ctx, r.budget = withBuildBudget(withPictures(ctx), r.maySpend)
	defer r.budget.stop()
	if r.build.Kind == "improve" {
		r.budget.domain = domainBudget{
			reserve: func(amount float64) (string, error) { return r.f.ReserveBudget(r.build.DomainID, amount) },
			settle:  r.f.Store.SettleBudget,
		}
	}
	if err := work(ctx); err != nil {
		r.build.Status, r.build.Reason = model.SwarmBuildFailed, err.Error()
	}
	r.build.Step, r.build.CostUSD = "", r.budget.total()
	err := r.budget.unpaid
	if r.build.Kind == "build" {
		err = r.f.chargeBuild(r.build)
	}
	if err != nil {
		r.build.Reason += "; what it cost could not be charged to the domain: " + err.Error()
	}
	r.noteTokenLimit()
	return r.f.saveBuild(r.build)
}

// chargeBuild counts what a build cost against the domain it made. An
// improvement pays call by call instead, because its domain is in use.
func (f *Factory) chargeBuild(build model.SwarmBuild) error {
	if build.CostUSD <= 0 {
		return nil
	}
	d, err := f.getDomain(build.DomainID)
	if err != nil {
		return nil // The build failed before it made a domain.
	}
	return f.Store.RecordSpending(d.ID, build.CostUSD, d.LimitUSD())
}

// step records progress, so a person watching sees what is happening.
func (r *stewardRun) step(text string) {
	r.build.Step, r.build.UpdatedAt, r.build.CostUSD = text, r.f.Clock.NowISO(), r.budget.total()
	r.saveErr = r.f.save("swarm_build", r.build.ID, r.build)
}

// requireBuilder allows only an owner to build or change a team, because that
// defines a domain. The command line acts for the owner.
func (f *Factory) requireBuilder(actorID, op string) error {
	caller := buildCaller(actorID)
	if caller == "" {
		return nil
	}
	if person, err := f.person(caller); err != nil || !contains(person.Authorities, "owner") {
		return f.refuse(op, "only an owner can build or change a team")
	}
	return nil
}

func buildCaller(actorID string) string {
	if actorID == "local" {
		return ""
	}
	return actorID
}

// stewardRun is one build or improvement in progress.
type stewardRun struct {
	f                 *Factory
	steward           providers.Provider
	in                BuildSwarmInput
	practice, heldOut []LabeledCase
	answers           []string
	fields            []model.AnswerField
	build             model.SwarmBuild
	best              *domains.Domain
	bestDraft         stewardDraftDomain
	bestScore         practiceScore
	seen              []string
	// trial is the part of practice that every design is tried on.
	trial []LabeledCase
	// unseen marks the practice cases the steward is not shown, by position.
	unseen  []int
	saveErr error
	// maySpend is the limit in USD, and budget keeps to it. caseUSD is what one
	// past case cost.
	maySpend float64
	budget   *buildBudget
	caseUSD  float64
	// finalTest is the held-back cases the final test will use. Nil means every
	// held-back case, unless the test was skipped.
	finalTest []LabeledCase
	// finalNote records why the final test was shrunk.
	finalNote string
	// untestedWhy is set when the best design is kept without a finished final test.
	untestedWhy string
	// heldOutCompared is set when the held-back comparison finished.
	heldOutCompared bool
	// current is the design being improved.
	current swarmDesign
	// rules are on while designs are tried, exactly as they will be later.
	rules []model.Lesson
	// waiting are supplied rules a person has to look at before they go on.
	waiting []model.Lesson
	// checks are the past answers found wrong or doubtful, now and earlier.
	// asked remembers every one that was questioned, by case and answer.
	checks []model.AnswerCheck
	asked  map[string]bool
	// earlier is how many checks are from earlier runs. skipped are practice
	// cases that no design of this run is scored on any more.
	earlier int
	skipped map[string]bool
	// contradicted counts the past answers this run found wrong or doubtful,
	// among the compared cases.
	contradicted int
	compared     map[string]bool
	// scoredHeldOut is the usable held-back slice the final test scored.
	// Near is keyed by each case's index in this slice.
	scoredHeldOut []LabeledCase
	// checkTokens is what the checks used. They run side by side.
	checkTokens atomic.Int64
	// tokenStopped is set when the token cap, not the spending limit, ended design work.
	tokenStopped bool
}

// design drafts, loads, and tries designs until one gets every practice case
// right or the rounds run out. It keeps the best one.
func (r *stewardRun) design(ctx context.Context, feedback map[string]any) {
	for round := 1; round <= r.in.MaxRounds; round++ {
		if ctx.Err() != nil {
			r.build.Reason = r.stopWhy(ctx)
			return
		}
		if r.build.TotalTokens >= r.in.MaxTokens {
			r.tokenStopped = true
			r.build.Reason = r.tokenLimitReason()
			return
		}
		// A design and a study of its mistakes are two calls. Another try must
		// leave enough for the test on held-back cases.
		if r.caseUSD > 0 && r.budget.left(stewardCalls, 2) < r.testUSD()+r.caseUSD*float64(len(r.trial)) {
			r.build.Reason = "the spending limit left no room to try another design"
			return
		}
		r.step(fmt.Sprintf("Designing the agents, try %d of %d", round, r.in.MaxRounds))
		examples, _ := r.sides(r.practice, 0)
		draft, tokens, err := r.f.askSteward(ctx, r.steward, r.in, examples, r.answers, r.fields, feedback)
		r.budget.newDesign()
		r.build.TotalTokens += tokens
		record := model.SwarmBuildRound{Round: round, Change: draft.Change, Agents: []string{}}
		if err != nil {
			record.Error = err.Error()
			r.build.Rounds = append(r.build.Rounds, record)
			feedback["error"] = err.Error()
			continue
		}
		if len(draft.Questions) > 0 && len(r.in.Answers) == 0 && r.best == nil {
			r.build.Status, r.build.Questions = model.SwarmBuildNeedsAnswers, draft.Questions
			r.build.Rounds = append(r.build.Rounds, record)
			return
		}
		for _, agent := range draft.Agents {
			record.Agents = append(record.Agents, agent.ID)
		}
		def, err := r.f.stewardDomain(r.in, draft, r.answers, r.fields)
		if err == nil {
			err = r.f.tryDefinition(ctx, def)
		}
		if err != nil {
			record.Error = err.Error()
			r.build.Rounds = append(r.build.Rounds, record)
			if r.best == nil {
				feedback = map[string]any{"previous_design": draftDoc(draft)}
			}
			feedback["error"] = err.Error()
			continue
		}
		if len(r.practice) == 0 {
			r.build.Rounds = append(r.build.Rounds, record)
			r.best, r.bestDraft = def, draft
			return
		}
		score := r.tryOut(ctx, def, len(draft.Agents) > 0, r.in.MaxRounds-round+1, fmt.Sprintf("Trying design %d", round))
		if why := r.stopWhy(ctx); why != "" {
			record.Error = why
			r.build.Rounds = append(r.build.Rounds, record)
			r.build.Reason = why
			return
		}
		r.checkPractice(ctx, &score, &r.bestScore)
		all := score.all()
		record.Practice = &all
		if score.unseen.Total > 0 {
			record.Unseen = &score.unseen
		}
		better := r.best == nil || score.better(r.bestScore)
		if better {
			r.best, r.bestDraft, r.bestScore = def, draft, score
		}
		if all.Correct == all.Total || answered(&all) != nil || round == r.in.MaxRounds {
			r.build.Rounds = append(r.build.Rounds, record)
			return
		}
		record.Causes = r.studyMistakes(ctx, draft, score)
		r.build.Rounds = append(r.build.Rounds, record)
		delete(feedback, "error")
		// The next design starts from the best one so far. A change that did not
		// help is named, so the steward does not make it twice.
		if better {
			feedback = mistakeFeedback(draft, score)
			feedback["causes"] = record.Causes
			continue
		}
		tried, _ := feedback["changes_that_did_not_help"].([]map[string]any)
		feedback["changes_that_did_not_help"] = append(tried, changeThatFailed(draft, score, record.Causes))
	}
}

// tryOut measures a design on practice cases. The first design shows what a
// case costs, and every design is then tried on the same cases, as many as leave
// budget for the tries that are still to come.
func (r *stewardRun) tryOut(ctx context.Context, def *domains.Domain, team bool, tries int, doing string) practiceScore {
	if len(r.practice) == 0 {
		return practiceScore{}
	}
	answer := func(cases []LabeledCase) model.SwarmScore { return r.f.scoreDefinition(ctx, def, r.rules, cases, team) }
	if r.trial == nil {
		probe := r.practice[:min(probeCases, len(r.practice))]
		r.step(fmt.Sprintf("%s on %d past cases", doing, len(probe)))
		score := r.scorePractice(answer, probe, 0)
		if r.stopWhy(ctx) != "" {
			return score
		}
		all := score.all()
		r.caseUSD = all.CostUSD / float64(max(1, all.Total))
		r.trial = r.practice[:r.affordable(all.Tokens/max(1, all.Total), len(probe), tries)]
		if rest := r.trial[len(probe):]; len(rest) > 0 && answered(&all) == nil {
			r.step(fmt.Sprintf("%s on %d past cases", doing, len(r.trial)))
			score = score.plus(r.scorePractice(answer, rest, len(probe)))
			if r.stopWhy(ctx) != "" {
				return score
			}
		}
		return score
	}
	r.step(fmt.Sprintf("%s on %d past cases", doing, len(r.trial)))
	score := r.scorePractice(answer, r.trial, 0)
	if r.stopWhy(ctx) != "" {
		return score
	}
	r.caseUSD = math.Max(r.caseUSD, score.all().CostUSD/float64(max(1, score.all().Total)))
	return score
}

// testUSD is about what the test on held-back cases will cost: one agent and a
// team, and the current design when there is one. The safety margin covers
// cases that cost more than the ones already measured.
func (r *stewardRun) testUSD() float64 {
	return r.finalTestUSD(len(usable(r.heldOut, r.checks)))
}

func (r *stewardRun) finalTestUSD(cases int) float64 {
	designs := 2
	if r.build.Kind == "improve" {
		designs = 3
	}
	return r.caseUSD * float64(designs*cases) * finalTestMargin
}

// prepareFinalTest decides whether the held-back test can run. It uses the
// measured cost of a past case, with a safety margin. A smaller test runs only
// when enough held-back cases remain for the score to mean something.
func (r *stewardRun) prepareFinalTest() error {
	held := usable(r.heldOut, r.checks)
	r.finalTest, r.finalNote = held, ""
	if len(held) == 0 || r.caseUSD <= 0 {
		return nil
	}
	need, left := r.testUSD(), r.budget.remaining()
	if left+1e-9 >= need {
		return nil
	}
	per := need / float64(len(held))
	can := 0
	if per > 0 {
		can = int(left/per + 1e-9)
	}
	if len(held) > minFinalTestCases && can >= minFinalTestCases {
		r.finalTest = append([]LabeledCase{}, held[:can]...)
		r.finalNote = fmt.Sprintf("the final test used %d of %d held-back cases, because the remaining budget could not cover the full test", can, len(held))
		return nil
	}
	return fmt.Errorf("the final test was skipped: remaining budget $%.2f cannot cover about $%.2f for %d held-back cases", left, need, len(held))
}

func (r *stewardRun) casesForFinalTest() []LabeledCase {
	if r.finalTest != nil {
		return usable(r.finalTest, r.checks)
	}
	return usable(r.heldOut, r.checks)
}

// stopWhy is why the build cannot go on. An empty string means it can.
func (r *stewardRun) stopWhy(ctx context.Context) string {
	if err := r.budget.exceeded(); err != nil {
		return err.Error()
	}
	if err := ctx.Err(); err != nil {
		if errors.Is(err, context.DeadlineExceeded) {
			return "the build reached its time limit"
		}
		return "the build was cancelled"
	}
	return ""
}

func (r *stewardRun) tokenLimitReason() string {
	return fmt.Sprintf("the build reached its token limit of %d", r.in.MaxTokens)
}

func (r *stewardRun) noteTokenLimit() {
	if !r.tokenStopped {
		return
	}
	note := r.tokenLimitReason()
	if r.build.Reason == "" {
		r.build.Reason = note
		return
	}
	if !strings.Contains(r.build.Reason, "token limit") {
		r.build.Reason += "; " + note
	}
}

func (r *stewardRun) unfinishedTest(ctx context.Context) string {
	if why := r.stopWhy(ctx); why != "" {
		return why
	}
	if len(r.casesForFinalTest()) > 0 && r.build.Single == nil {
		return "the final test did not finish"
	}
	if err := answered(r.build.Single, r.build.Team); err != nil {
		return err.Error()
	}
	return ""
}

// keepUntested saves the best design scored so far and marks it as not finally
// tested. A half-finished held-back score is thrown away.
func (r *stewardRun) keepUntested(why string) error {
	r.untestedWhy = why
	r.discardHeldOutScores()
	r.build.Agents = append([]model.SpecialistTemplate{}, r.bestDraft.Agents...)
	r.build.Assumptions = r.bestDraft.Assumptions
	r.build.TeamRequired = len(aboutTeam(r.rules)) > 0 && len(r.bestDraft.Agents) > 0
	r.build.TeamKept = r.build.TeamRequired
	return r.adopt()
}

// affordable says how many practice cases each try can use.
func (r *stewardRun) affordable(perCase, tested, tries int) int {
	cases := len(r.practice)
	if perCase > 0 {
		cases = min(cases, tested+(r.in.MaxTokens-r.build.TotalTokens-tested*perCase*(tries-1))/(perCase*tries))
	}
	if r.caseUSD > 0 {
		money := r.budget.left(stewardCalls, 2*tries) - r.testUSD() - float64(tested*(tries-1))*r.caseUSD
		cases = min(cases, tested+int(money/(r.caseUSD*float64(tries))))
	}
	return max(tested, cases)
}

// studyMistakes asks what caused the mistakes before anyone designs a fix. A
// build goes on without the answer when the call fails.
func (r *stewardRun) studyMistakes(ctx context.Context, draft stewardDraftDomain, score practiceScore) []string {
	if r.build.TotalTokens >= r.in.MaxTokens {
		return nil
	}
	r.step("Studying the mistakes")
	wrong := map[string]bool{}
	for _, miss := range score.shown.Misses {
		wrong[miss.CaseID] = true
	}
	var right []map[string]any
	shown, _ := r.sides(r.trial, 0)
	for _, item := range shown {
		if !wrong[item.ID] && len(right) < maxStewardMisses {
			right = append(right, map[string]any{"input": caseInput(item), "answer": item.Expected})
		}
	}
	study := mistakeFeedback(draft, score)
	study["goal"], study["cases_already_right"] = r.in.Goal, right
	texts := map[string]any{"type": "array", "items": map[string]any{"type": "string"}}
	resp, tokens, err := r.f.stewardThinks(ctx, r.steward, providers.Request{
		Purpose: providers.PurposeStudyMistakes, Snapshot: asMap(redact.Value(canonicalReport(study))),
		JSONSchemaName: "agent_factory_causes", JSONSchema: map[string]any{
			"type": "object", "additionalProperties": false, "required": []any{"causes"}, "properties": map[string]any{"causes": texts},
		},
	})
	r.build.TotalTokens += tokens
	if err != nil {
		return nil
	}
	parsed := resp.Parsed
	if parsed == nil {
		parsed = providers.ExtractJSONObject(resp.Text)
	}
	causes := stringSlice(parsed["causes"])
	return causes[:min(len(causes), maxStewardCauses)]
}

func mistakeFeedback(draft stewardDraftDomain, score practiceScore) map[string]any {
	out := map[string]any{
		"previous_design": draftDoc(draft), "mistakes": trimMisses(score.shown.Misses),
		"score": score.shown.Tally() + " past cases right",
	}
	if score.unseen.Total > 0 {
		out["score_on_unseen_cases"] = score.unseen.Tally() + " right"
	}
	return out
}

func changeThatFailed(draft stewardDraftDomain, score practiceScore, causes []string) map[string]any {
	out := map[string]any{"change": draft.Change, "score": score.shown.Tally() + " past cases right", "causes": causes}
	if score.unseen.Total > 0 {
		out["score_on_unseen_cases"] = score.unseen.Tally() + " right"
	}
	return out
}

// examine measures the best design on the held-back cases, as one agent and as a team.
func (r *stewardRun) examine(ctx context.Context) {
	r.build.Agents = append([]model.SpecialistTemplate{}, r.bestDraft.Agents...)
	r.build.Assumptions = r.bestDraft.Assumptions
	// A person's rule about who checks a case decides over the score.
	r.build.TeamRequired = len(aboutTeam(r.rules)) > 0 && len(r.bestDraft.Agents) > 0
	r.build.TeamKept = r.build.TeamRequired
	heldOut := r.casesForFinalTest()
	r.scoredHeldOut = heldOut
	if len(heldOut) == 0 {
		return
	}
	r.step(fmt.Sprintf("Testing on %d past cases the steward has not seen", len(heldOut)))
	var single, team model.SwarmScore
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		single = r.f.scoreDefinition(ctx, r.best, r.rules, heldOut, false)
	}()
	if len(r.bestDraft.Agents) > 0 {
		team = r.f.scoreDefinition(ctx, r.best, r.rules, heldOut, true)
	}
	wg.Wait()
	r.build.TotalTokens += single.Tokens + team.Tokens
	if r.stopWhy(ctx) != "" {
		return
	}
	r.build.Single = &single
	if len(r.bestDraft.Agents) > 0 {
		r.build.Team = &team
	}
	before, known := map[*model.SwarmScore]model.SwarmScore{&single: single, &team: team}, len(r.checks)
	if answered(r.build.Single, r.build.Team, r.build.Previous) == nil {
		r.checkAnswers(ctx, 0, graded{heldOut, []*model.SwarmScore{r.build.Single, r.build.Team, r.build.Previous}})
	}
	if r.stopWhy(ctx) != "" || answered(r.build.Single, r.build.Team, r.build.Previous) != nil {
		return
	}
	result := r.build.Single
	if r.build.Team != nil {
		if r.build.TeamKept = r.build.TeamRequired || team.Better(single); r.build.TeamKept {
			result = r.build.Team
		}
	}
	if len(r.checks) > known {
		asGiven := before[result]
		asGiven.Misses = nil
		r.build.AsGiven = &asGiven
	}
	r.heldOutCompared = true
}

// discardHeldOutScores drops a held-back result that did not finish.
func (r *stewardRun) discardHeldOutScores() {
	r.build.Single, r.build.Team, r.build.Previous, r.build.AsGiven = nil, nil, nil, nil
	r.heldOutCompared = false
}

// answered fails a build whose agents mostly got no answer from the model,
// because such a test says nothing about the design.
func answered(scores ...*model.SwarmScore) error {
	for _, score := range scores {
		if score != nil && score.Errors*2 > score.Total {
			return fmt.Errorf("the model gave no answer on %d of %d past cases, so the design could not be tested: %s", score.Errors, score.Total, lastError(score.Misses))
		}
	}
	return nil
}

func lastError(misses []model.SwarmMiss) string {
	for i := len(misses) - 1; i >= 0; i-- {
		if misses[i].Error != "" {
			return misses[i].Error
		}
	}
	return "no reason given"
}

func (r *stewardRun) adopt() error {
	if r.untestedWhy == "" {
		if err := r.budget.exceeded(); err != nil {
			return err
		}
	}
	if err := answered(r.build.Single, r.build.Team); err != nil {
		return err
	}
	if r.build.Kind == "improve" {
		// The owner may have changed web search while this ran.
		if d, err := r.f.getDomain(r.build.DomainID); err == nil {
			best := *r.best
			if on := d.WebSearch.Enabled; r.in.webSearch != nil {
				r.in.webSearch = &on
			} else {
				// Another improvement may have been adopted since this one began.
				latest, err := r.f.domainCases(d.ID)
				if err != nil {
					return err
				}
				r.in.webSearch = latest.ownerWebSearch(d)
			}
			best.WebSearch.Enabled = r.in.allowsWebSearch(r.bestDraft)
			r.best = &best
		}
	}
	d, err := r.f.adoptDefinition(r.in, r.best, r.build)
	if err != nil {
		return err
	}
	r.build.DomainID, r.build.Status = d.ID, model.SwarmBuildReady
	if r.build.Kind == "build" {
		r.rules = append(r.rules, r.waiting...)
		r.f.ruleMu.Lock()
		for i := range r.rules {
			r.rules[i].DomainID = d.ID
			if r.rules[i], err = r.f.adoptSuppliedRule(r.rules[i]); err != nil {
				break
			}
		}
		r.f.ruleMu.Unlock()
		if err != nil {
			return err
		}
	}
	teamRules := []string{}
	for _, rule := range r.rules {
		r.build.Rules = append(r.build.Rules, r.f.ruleRef(rule))
	}
	for _, rule := range aboutTeam(r.rules) {
		// The steward did not design for a rule that waits, so it still has to.
		if rule.State == model.LessonActive {
			teamRules = append(teamRules, rule.ID)
		}
	}
	r.f.designMu.Lock()
	defer r.f.designMu.Unlock()
	if err := r.keepSettled(d.ID); err != nil {
		return err
	}
	r.build.AnswerChecks = append([]model.AnswerCheck{}, r.checks...)
	r.build.Reason = buildSummary(r.build)
	if r.untestedWhy != "" {
		r.build.Reason = untestedSummary(r.build) + ", because " + r.untestedWhy
	} else if r.finalNote != "" {
		r.build.Reason += "; " + r.finalNote
	}
	if d.WebSearch.Enabled {
		r.build.Reason += "; its agents can search the web, which was off while past cases were tried"
	}
	r.judge()
	if r.build.Previous != nil {
		r.build.Reason += "; the previous design got " + r.build.Previous.Tally()
	}
	if result := r.build.Single; result != nil {
		if r.build.TeamKept && r.build.Team != nil {
			result = r.build.Team
		}
		r.build.Reason += practiceGap(r.bestScore.all(), *result)
	}
	r.build.Reason += answersSummary(r.build)
	record := swarmDesign{DomainID: d.ID, Input: r.in, Practice: r.practice, HeldOut: r.heldOut, Unseen: r.unseen, Draft: r.bestDraft, TeamKept: r.build.TeamKept, SeenCases: r.seen, TeamRules: teamRules, Checks: r.checks, RulesCheckedAt: r.current.RulesCheckedAt, WebSearchAdopted: d.WebSearch.Enabled, OwnerWebSearch: r.in.webSearch, UpdatedAt: r.f.Clock.NowISO()}
	record.Input.Cases = nil
	if r.build.Kind == "build" {
		record.RulesCheckedAt = len(r.practice) + len(r.heldOut)
	}
	return r.f.save("swarm_design", d.ID, record)
}

func buildDefaults(in BuildSwarmInput) (BuildSwarmInput, error) {
	if in.MaxRounds <= 0 {
		in.MaxRounds = defaultBuildRounds
	}
	if in.MaxAgents <= 0 {
		in.MaxAgents = defaultBuildAgents
	}
	if in.MaxTokens < 0 {
		return in, fmt.Errorf("a token limit must be greater than zero")
	}
	if in.UnlimitedSpending {
		if err := model.CheckSpending(in.SpendingLimit, true); err != nil {
			return in, err
		}
	} else if in.SpendingLimit != 0 {
		if err := CheckBuildSpendingLimit(in.SpendingLimit); err != nil {
			return in, err
		}
	}
	if in.SpendingLimit == 0 && !in.UnlimitedSpending {
		limit, err := DefaultBuildLimitUSD()
		if err != nil {
			return in, err
		}
		in.SpendingLimit = limit
	}
	if in.MaxTokens == 0 {
		tokens, err := DefaultBuildTokens()
		if err != nil {
			return in, err
		}
		factoryLimit, err := DefaultBuildLimitUSD()
		if err != nil {
			return in, err
		}
		in.MaxTokens = scaleBuildTokens(tokens, in.SpendingLimit, factoryLimit)
	}
	if in.MinSkill == 0 {
		in.MinSkill = defaultMinSkill
	}
	if in.Governance == "" {
		in.Governance = model.GovernanceAutonomous
	}
	return in, nil
}

func (f *Factory) saveBuild(build model.SwarmBuild) (model.SwarmBuild, error) {
	build.FinishedAt = f.Clock.NowISO()
	build.UpdatedAt = build.FinishedAt
	if err := f.save("swarm_build", build.ID, build); err != nil {
		return build, err
	}
	f.event("swarm_build", map[string]any{"build_id": build.ID, "domain_id": build.DomainID, "status": build.Status, "agents": len(build.Agents), "team_kept": build.TeamKept, "reason": build.Reason})
	return build, nil
}

// ListSwarmBuilds returns the steward's builds, newest first.
func (f *Factory) ListSwarmBuilds(domainID string) ([]model.SwarmBuild, error) {
	rows, err := f.listKind("swarm_build")
	if err != nil {
		return nil, err
	}
	out := make([]model.SwarmBuild, 0, len(rows))
	for _, raw := range rows {
		build, err := decode[model.SwarmBuild](raw)
		if err != nil {
			return nil, err
		}
		if domainID == "" || build.DomainID == domainID {
			out = append(out, f.stalledBuild(build))
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].CreatedAt > out[j].CreatedAt })
	return out, nil
}

// GetSwarmBuild returns one build record.
func (f *Factory) GetSwarmBuild(id string) (model.SwarmBuild, error) {
	raw, err := f.Store.Get("swarm_build", id)
	if err != nil {
		return model.SwarmBuild{}, err
	}
	if raw == nil {
		return model.SwarmBuild{}, errs.NewNotFound("unknown build " + id)
	}
	build, err := decode[model.SwarmBuild](raw)
	return f.stalledBuild(build), err
}

// stalledBuild reports a build that stopped with its process as failed.
func (f *Factory) stalledBuild(build model.SwarmBuild) model.SwarmBuild {
	if build.Status != model.SwarmBuildRunning {
		return build
	}
	updated, err := time.Parse(time.RFC3339Nano, build.UpdatedAt)
	if err == nil && f.Clock.Now().Sub(updated) > stalledBuildAfter {
		build.Status, build.Step = model.SwarmBuildFailed, ""
		build.Reason = "the build stopped before it finished; start it again"
	}
	return build
}

func (f *Factory) askSteward(ctx context.Context, steward providers.Provider, in BuildSwarmInput, practice []LabeledCase, answers []string, fields []model.AnswerField, feedback map[string]any) (stewardDraftDomain, int, error) {
	examples := make([]map[string]any, 0, len(practice))
	for _, item := range practice {
		if len(examples) == maxStewardExamples {
			break
		}
		examples = append(examples, map[string]any{"input": caseInput(item), "answer": item.Expected})
	}
	brief := map[string]any{"goal": in.Goal, "past_cases": examples, "max_agents": in.MaxAgents, "available_tools": stewardTools(f.grantsFor(in))}
	if fields := imageFields(practice); len(fields) > 0 {
		brief["image_fields"] = fields
	}
	if len(answers) > 0 {
		brief["known_answers"] = answers
	}
	if len(fields) > 0 {
		brief["answer_fields"] = answerFieldDocs(model.Domain{AnswerFields: fields})
	}
	if len(in.Rules) > 0 {
		brief["known_rules"] = in.Rules
	}
	if len(in.Answers) > 0 {
		brief["answers_to_your_questions"] = in.Answers
	}
	for key, value := range feedback {
		brief[key] = value
	}
	req := providers.Request{
		Purpose: providers.PurposeSteward, Snapshot: asMap(redact.Value(canonicalReport(brief))),
		JSONSchema: stewardSchema(), JSONSchemaName: "agent_factory_design",
	}
	resp, tokens, err := f.stewardThinks(ctx, steward, req)
	if err != nil {
		return stewardDraftDomain{}, tokens, fmt.Errorf("the steward model call failed: %w", err)
	}
	parsed := resp.Parsed
	if parsed == nil {
		parsed = providers.ExtractJSONObject(resp.Text)
	}
	if parsed == nil && resp.Truncated {
		return stewardDraftDomain{}, tokens, fmt.Errorf("the steward's reply was cut off before the design was complete")
	}
	if resp.Failed || parsed == nil {
		return stewardDraftDomain{}, tokens, fmt.Errorf("the steward did not return a design: %s", first(resp.FailureReason, "the reply was not a JSON object"))
	}
	return parseStewardDraft(parsed, in.MaxAgents, f.grantsFor(in)), tokens, nil
}

// stewardThinks gives the steward room to reason. It works only a few times per
// build and everything the team does rests on it, so a short limit saves little
// and costs a lot: a reasoning model that runs out of room returns nothing.
func (f *Factory) stewardThinks(ctx context.Context, steward providers.Provider, req providers.Request) (providers.Response, int, error) {
	req.SkipTruncationRetry, req.Patience = true, 10*time.Minute
	tokens := 0
	ask := func(limit int, effort string) (providers.Response, error) {
		req.MaxTokens, req.ReasoningEffort = limit, effort
		resp, err := paidByBuild(ctx, steward, stewardCalls).Complete(ctx, req)
		f.recordModelCall("", "steward", steward, resp)
		tokens += resp.Usage.TotalTokens
		return resp, err
	}
	resp, err := ask(64000, "")
	if err != nil && ctx.Err() == nil {
		// Some models refuse a limit above their own.
		resp, err = ask(16000, "")
	}
	if err == nil && resp.Truncated {
		// Asking again the same way ends the same way, so ask without the reasoning.
		for _, effort := range []string{"none", "low"} {
			if resp, err = ask(24000, effort); err == nil {
				break
			}
		}
	}
	return resp, tokens, err
}

func stewardSchema() map[string]any {
	text := map[string]any{"type": "string"}
	texts := map[string]any{"type": "array", "items": text}
	return map[string]any{
		"type": "object", "additionalProperties": false,
		"required": []any{"id", "case_definition", "skill", "allowed_answers", "tools", "agents", "assumptions", "questions", "change"},
		"properties": map[string]any{
			"id": text, "case_definition": text, "skill": text, "allowed_answers": texts,
			"assumptions": texts, "questions": texts, "change": text, "tools": texts,
			"agents": map[string]any{"type": "array", "items": map[string]any{
				"type": "object", "additionalProperties": false, "required": []any{"id", "role", "prompt", "tools", "after"},
				"properties": map[string]any{"id": text, "role": text, "prompt": text, "tools": texts, "after": texts},
			}},
		},
	}
}

// parseStewardDraft keeps only what the steward may decide. Other tools than
// the grants are dropped, and model tiers, permissions, and limits are not read.
func parseStewardDraft(parsed map[string]any, maxAgents int, grants []string) stewardDraftDomain {
	draft := stewardDraftDomain{
		ID: slugID(asString(parsed["id"])), CaseDefinition: strings.TrimSpace(asString(parsed["case_definition"])),
		Skill: strings.TrimSpace(asString(parsed["skill"])), Answers: stringSlice(parsed["allowed_answers"]),
		Assumptions: stringSlice(parsed["assumptions"]), Questions: stringSlice(parsed["questions"]),
		Change: strings.TrimSpace(asString(parsed["change"])), Tools: stringSlice(parsed["tools"]),
	}
	if len(draft.Questions) > 3 {
		draft.Questions = draft.Questions[:3]
	}
	after := map[string][]string{}
	for _, raw := range anySlice(parsed["agents"]) {
		agent := asMap(raw)
		for _, name := range stringSlice(agent["after"]) {
			id := slugID(first(asString(agent["id"]), asString(agent["role"])))
			after[id] = append(after[id], slugID(name))
		}
	}
	seen := map[string]bool{}
	for _, spec := range specialistsFromParsed(map[string]any{"specialists": parsed["agents"]}) {
		id := slugID(first(spec.ID, spec.Role))
		if id == "" || seen[id] || strings.TrimSpace(spec.Prompt) == "" || len(draft.Agents) == maxAgents {
			continue
		}
		seen[id] = true
		draft.Agents = append(draft.Agents, model.SpecialistTemplate{ID: id, Role: first(spec.Role, id), Prompt: spec.Prompt, Reports: model.ReportsFinding, CreatedBy: "steward", Tools: grantable(spec.Tools, grants), After: after[id]})
		draft.Tools = append(draft.Tools, spec.Tools...)
	}
	draft.Tools = grantable(draft.Tools, grants)
	return draft
}

func draftDoc(draft stewardDraftDomain) map[string]any {
	agents := []map[string]any{}
	for _, agent := range draft.Agents {
		agents = append(agents, map[string]any{"id": agent.ID, "role": agent.Role, "prompt": agent.Prompt, "tools": agent.Tools, "after": append([]string{}, agent.After...)})
	}
	return map[string]any{"id": draft.ID, "case_definition": draft.CaseDefinition, "skill": draft.Skill, "tools": draft.Tools, "agents": agents}
}

func (f *Factory) stewardDomain(in BuildSwarmInput, draft stewardDraftDomain, answers []string, fields []model.AnswerField) (*domains.Domain, error) {
	if draft.Skill == "" {
		return nil, fmt.Errorf("the design has no skill")
	}
	if len(answers) == 0 && len(fields) == 0 {
		answers = draft.Answers
	}
	if len(answers) == 0 && len(fields) == 0 {
		return nil, fmt.Errorf("the design has no allowed_answers")
	}
	names := map[string]bool{}
	var sources []map[string]any
	for _, item := range in.Cases {
		for _, ev := range item.Evidence {
			if !names[ev.Name] {
				names[ev.Name] = true
				sources = append(sources, map[string]any{"name": ev.Name})
			}
		}
	}
	sort.Slice(sources, func(i, j int) bool { return fmt.Sprint(sources[i]["name"]) < fmt.Sprint(sources[j]["name"]) })
	optional := false
	def := &domains.Domain{
		ID: first(in.DomainID, f.freeDomainID(first(draft.ID, slugID(in.Goal)))), Version: "0.1.0", Goal: in.Goal,
		CaseDefinition: first(draft.CaseDefinition, "case"), AllowedAnswers: answers, AnswerFields: fields, Skill: draft.Skill,
		Sources: sources, Checks: []map[string]any{{"name": "format"}, {"name": "allowed"}, {"name": "citations"}},
		// The owner can decide and correct. No agent holds an authority.
		Authorities: map[string][]string{"owner": {"decide", "policy"}},
		Risk:        "low", HMax: 0.05, SpendingLimit: in.SpendingLimit, UnlimitedSpending: in.UnlimitedSpending, ExpertTimeLimit: 40,
		ExecutionMode: model.ModePractice, GovernanceMode: in.Governance, TeamMode: model.TeamSingle, Specialists: draft.Agents,
		SpecialistPolicy: model.SpecialistPolicy{
			MaxSpecialists: in.MaxAgents, MaxTotalTokens: 60000, MaxCostUSD: 2, MaxWallTimeSeconds: 180, RequireBaselineGate: &optional,
			MaxRounds: 2,
		},
	}
	def.WebSearch.Enabled = in.allowsWebSearch(draft)
	policy := &def.SpecialistPolicy
	if len(draft.Agents) > 1 {
		def.SwarmPolicy.MaxReplies = teamReplies
	}
	if len(draft.Tools) > 0 {
		if calculate := grantable(draft.Tools, stewardGrants); len(calculate) > 0 {
			def.PatternVocab.Tasks, def.PatternVocab.Tools = []string{"forecasting"}, calculate
		}
		// Every tool call is another turn that rereads the case.
		policy.MaxTotalTokens, policy.MaxTurnsPerSpecialist = 200000, 6
	}
	for _, agent := range draft.Agents {
		if len(agent.After) > 0 {
			// Agents that wait for others take longer and read more.
			policy.MaxTotalTokens, policy.MaxWallTimeSeconds = max(policy.MaxTotalTokens, 120000), 360
		}
	}
	// Every agent reads the whole case, so a long case needs higher limits.
	if need := caseRoom(in.Cases, len(draft.Agents), policy.MaxTurnsPerSpecialist); need > policy.MaxTotalTokens {
		policy.MaxWallTimeSeconds = min(policy.MaxWallTimeSeconds*float64(need)/float64(policy.MaxTotalTokens), maxCaseSeconds)
		policy.MaxTotalTokens = need
	}
	return def, domains.ValidateDefinition(def)
}

// caseRoom is how many tokens a team needs for the longest of the cases: enough
// for each agent and the coordinator to read it, think about it and reply to
// others. The limit in USD still holds.
func caseRoom(cases []LabeledCase, agents, turns int) int {
	longest := 0
	for _, item := range cases {
		longest = max(longest, len(toolResultText(caseInput(item)))+imageChars*len(item.Images))
	}
	const charsPerToken, readings = 3, 10
	return min(longest/charsPerToken*max(readings, 2*turns)*(agents+1), maxCaseTokens)
}

// tryDefinition loads the design into a throwaway factory, so a broken one
// never reaches the person's own.
func (f *Factory) tryDefinition(ctx context.Context, def *domains.Domain) error {
	_, cleanup, err := f.stewardScratch(ctx, def, false, nil)
	if err != nil {
		return err
	}
	cleanup()
	return nil
}

func (f *Factory) stewardScratch(ctx context.Context, def *domains.Domain, team bool, rules []model.Lesson) (*Factory, func(), error) {
	dir, err := os.MkdirTemp("", "af-build-*")
	if err != nil {
		return nil, nil, err
	}
	st, err := store.OpenThrowaway(filepath.Join(dir, "build.db"))
	if err != nil {
		_ = os.RemoveAll(dir)
		return nil, nil, err
	}
	scratch, err := openWith(st, f.Provider, f.Clock)
	if err != nil {
		_ = os.RemoveAll(dir)
		return nil, nil, err
	}
	cleanup := func() {
		_ = scratch.Close()
		_ = os.RemoveAll(dir)
	}
	budget, _ := ctx.Value(buildBudgetKey{}).(*buildBudget)
	scratch.build, scratch.Provider = budget, budget.charge(f.Provider, teamCalls)
	scratch.Roles = providers.RoleSet{
		Default: budget.charge(f.Roles.Default, teamCalls), Worker: budget.charge(f.Roles.Worker, teamCalls),
		Steward: budget.charge(f.Roles.Steward, teamCalls), Judge: budget.charge(f.Roles.Judge, teamCalls),
		Verifier: budget.charge(f.Roles.Verifier, teamCalls),
	}
	copied := *def
	// The steward learns from the mistakes made here, and the web may hold the answers.
	copied.WebSearch.Enabled = false
	if copied.SpendingLimit >= copied.SpecialistPolicy.MaxCostUSD {
		// The build's own budget is the limit here. The throwaway domain sets
		// aside money per case, and would refuse cases the build can still pay for.
		copied.SpendingLimit *= 2
	}
	if team {
		copied.TeamMode = model.TeamSpecialists
	}
	if _, _, err := scratch.LoadDomainDefinitionFromAPI("", &copied, nil); err != nil {
		cleanup()
		return nil, nil, err
	}
	if err := scratch.installRules(def.ID, rules); err != nil {
		cleanup()
		return nil, nil, err
	}
	return scratch, cleanup, nil
}

// scoreDefinition answers cases in throwaway factories and counts the right answers.
func (f *Factory) scoreDefinition(ctx context.Context, def *domains.Domain, rules []model.Lesson, cases []LabeledCase, team bool) model.SwarmScore {
	return f.scoreCases(ctx, def.ID, cases, team, func() (*Factory, func(), error) { return f.stewardScratch(ctx, def, team, rules) })
}

// scoreCases spreads the cases over several throwaway factories.
func (f *Factory) scoreCases(ctx context.Context, domainID string, cases []LabeledCase, team bool, open func() (*Factory, func(), error)) model.SwarmScore {
	cases = f.openImages(ctx, cases)
	shards := buildShards
	if len(cases) < shards {
		shards = len(cases)
	}
	parts := make([]model.SwarmScore, shards)
	var wg sync.WaitGroup
	for shard := 0; shard < shards; shard++ {
		var own []LabeledCase
		var keys []string
		for i := shard; i < len(cases); i += shards {
			own = append(own, cases[i])
			keys = append(keys, caseNearKey(cases[i], i))
		}
		wg.Add(1)
		go func(shard int, own []LabeledCase, keys []string) {
			defer wg.Done()
			parts[shard] = f.scoreShard(ctx, domainID, own, keys, team, open)
		}(shard, own, keys)
	}
	wg.Wait()
	return addScores(parts...)
}

func addScores(parts ...model.SwarmScore) model.SwarmScore {
	total := model.SwarmScore{}
	for _, part := range parts {
		total.Correct += part.Correct
		total.Fields += part.Fields
		total.FieldsCorrect += part.FieldsCorrect
		total.Numbers += part.Numbers
		total.NumbersExact += part.NumbersExact
		total.Closeness += part.Closeness
		total.Total += part.Total
		total.Errors += part.Errors
		total.Tokens += part.Tokens
		total.CostUSD += part.CostUSD
		total.Misses = append(total.Misses, part.Misses...)
		if len(part.Near) > 0 {
			if total.Near == nil {
				total.Near = map[string]float64{}
			}
			for id, near := range part.Near {
				total.Near[id] = near
			}
		}
	}
	return total
}

func (f *Factory) scoreShard(ctx context.Context, domainID string, cases []LabeledCase, keys []string, team bool, open func() (*Factory, func(), error)) model.SwarmScore {
	score := model.SwarmScore{Total: len(cases), Near: map[string]float64{}}
	for _, item := range cases {
		want, _ := asStructuredMap(item.Expected)
		score.Fields += len(want)
	}
	nearKey := func(i int, item LabeledCase) string {
		if i < len(keys) && keys[i] != "" {
			return keys[i]
		}
		return fmt.Sprintf("%d", i)
	}
	scratch, cleanup, err := open()
	if err != nil {
		score.Errors = len(cases)
		for i, item := range cases {
			score.Near[nearKey(i, item)] = 0
			score.Misses = append(score.Misses, model.SwarmMiss{CaseID: item.ID, Expected: item.Expected, Error: err.Error()})
		}
		return score
	}
	defer cleanup()
	d, err := scratch.getDomain(domainID)
	if err != nil {
		score.Errors = len(cases)
		for i, item := range cases {
			score.Near[nearKey(i, item)] = 0
		}
		return score
	}
	score.Numbers = len(cases) * len(numberFields(d))
	for i, item := range cases {
		prop, caseID, err := scratch.answerPastCase(ctx, d, item, fmt.Sprintf("past-%d", i))
		for try := 0; err != nil && try < len(answerRetries) && ctx.Err() == nil; try++ {
			// A dropped connection or a busy provider is not a wrong answer. A
			// refused reply gets one more chance, then counts as one.
			// After two cases without an answer the provider is down, so stop waiting.
			if (!gotNoAnswer(err) && try > 0) || score.Errors >= 2 {
				break
			}
			select {
			case <-ctx.Done():
			case <-time.After(answerRetries[try]):
			}
			prop, caseID, err = scratch.answerPastCase(ctx, d, item, fmt.Sprintf("past-%d-again-%d", i, try))
		}
		if err == nil {
			score.FieldsCorrect += matchingFields(prop.Answer, item.Expected)
			near, exact := closeness(d, prop.Answer, item.Expected)
			score.Closeness, score.NumbersExact = score.Closeness+near, score.NumbersExact+exact
			score.Near[nearKey(i, item)] = near
		} else {
			score.Near[nearKey(i, item)] = 0
		}
		if err == nil && pastAnswerMatches(d, prop.Answer, item.Expected) {
			score.Correct++
			continue
		}
		miss := model.SwarmMiss{CaseID: item.ID, Input: caseInput(item), Expected: item.Expected, Got: prop.Answer}
		if err != nil {
			miss.Error = err.Error()
			if gotNoAnswer(err) {
				score.Errors++
			}
		}
		if team && caseID != "" {
			miss.Reports = scratch.teamReports(caseID)
		}
		score.Misses = append(score.Misses, miss)
	}
	if used, err := scratch.Store.UsageTotals(""); err == nil {
		score.Tokens, score.CostUSD = int(used["total_tokens"]), used["cost"]
	}
	return score
}

func (f *Factory) answerPastCase(ctx context.Context, d model.Domain, item LabeledCase, itemID string) (model.Proposal, string, error) {
	if err := ctx.Err(); err != nil {
		return model.Proposal{}, "", err
	}
	auto := false
	c, err := f.AdmitCase(AdmitOptions{DomainID: d.ID, ItemID: itemID, AutoAdvance: &auto, Input: item.Input, Evidence: item.Evidence, Images: item.Images, Unattended: true})
	if err != nil {
		return model.Proposal{}, "", err
	}
	prop, err := f.Propose(c.ID, "")
	return prop, c.ID, err
}

func pastAnswerMatches(d model.Domain, got, want any) bool {
	if domainHasFields(d) {
		if _, structured := asStructuredMap(want); !structured && len(d.AnswerFields) == 1 {
			want = map[string]any{d.AnswerFields[0].Name: want}
		}
	}
	got, want = withoutBlanks(got), withoutBlanks(want)
	return answersEqual(got, want) || sameText(got, want)
}

// withoutBlanks drops the fields that were left blank, so a missing field and an
// empty one are the same answer.
func withoutBlanks(answer any) any {
	fields, ok := asStructuredMap(answer)
	if !ok {
		return answer
	}
	out := map[string]any{}
	for name, value := range fields {
		if !noAnswer(value) {
			out[name] = value
		}
	}
	return out
}

var spaceAroundSeparator = regexp.MustCompile(`\s*([;,:|+/=])\s*`)

// sameText ignores spacing around separators, so "a+b;c" is as right as
// "a+b; c". A space between two words still counts: "1 2" is not "12".
func sameText(got, want any) bool {
	plain := func(value any) string {
		return strings.Join(strings.Fields(spaceAroundSeparator.ReplaceAllString(fmt.Sprint(value), "$1")), " ")
	}
	return plain(got) == plain(want)
}

func matchingFields(got, want any) int {
	expected, _ := asStructuredMap(want)
	given, _ := asStructuredMap(got)
	right := 0
	for name, value := range expected {
		answer, ok := given[name]
		if given != nil && noAnswer(value) && noAnswer(answer) || ok && (answersEqual(answer, value) || sameText(answer, value)) {
			right++
		}
	}
	return right
}

func numberFields(d model.Domain) []string {
	var names []string
	for _, field := range d.AnswerFields {
		if field.Type == "number" {
			names = append(names, field.Name)
		}
	}
	return names
}

// closeness adds up how near each number came to the known one.
func closeness(d model.Domain, got, want any) (float64, int) {
	expected, structured := asStructuredMap(want)
	if !structured {
		expected = map[string]any{}
		if len(d.AnswerFields) == 1 {
			expected[d.AnswerFields[0].Name] = want
		}
	}
	given, _ := asStructuredMap(got)
	sum, exact := 0.0, 0
	for _, name := range numberFields(d) {
		answer, ok := numericValue(given[name])
		known, wanted := numericValue(expected[name])
		switch {
		case noAnswer(given[name]) && noAnswer(expected[name]) && given != nil:
			sum++
			exact++
		case !ok || !wanted || math.IsNaN(answer):
		case answer == known:
			sum++
			if answersEqual(given[name], expected[name]) || sameText(given[name], expected[name]) {
				exact++ // As matchingFields counts it.
			}
		case known != 0:
			sum += math.Max(0, 1-math.Abs(answer-known)/math.Abs(known))
		}
	}
	return sum, exact
}

func (f *Factory) teamReports(caseID string) []map[string]any {
	traces, err := f.ListSpecialistTraces(caseID, "")
	if err != nil || len(traces) == 0 {
		return nil
	}
	var out []map[string]any
	for _, run := range traces[len(traces)-1].Runs {
		report := map[string]any{"agent": first(run.Agent, run.Role), "report": runContribution(run)}
		if run.Status != "completed" {
			report["stopped"] = first(run.Detail, run.Status)
		}
		if len(run.Asks) > 0 {
			report["asks"] = run.Asks
		}
		if len(run.Answers) > 0 {
			report["answers"] = run.Answers
		}
		out = append(out, report)
	}
	return out
}

// adoptDefinition loads the design into the person's factory. A team that beat
// one agent runs; any other design runs as one agent.
func (f *Factory) adoptDefinition(in BuildSwarmInput, def *domains.Domain, build model.SwarmBuild) (model.Domain, error) {
	final := *def
	final.SpecialistPolicy.RequireBaselineGate = nil
	if build.Team != nil && !build.TeamKept {
		final.Specialists = nil
	}
	if len(final.Specialists) > 0 {
		// An unproven team waits at the baseline gate until past cases show it helps.
		final.TeamMode = model.TeamSpecialists
	} else {
		final.TeamMode = model.TeamSingle
	}
	if prev, prevErr := f.getDomain(final.ID); prevErr == nil {
		final.ExecutionMode, final.UnitCosts = prev.ExecutionMode, prev.UnitCosts
		// The owner may have changed these while the steward worked.
		final.SpendingLimit, final.UnlimitedSpending = prev.SpendingLimit, prev.UnlimitedSpending
		final.GovernanceMode = domainGovernanceMode(prev)
	}
	final.Hash = ""
	version, err := canonical.Hash(final)
	if err != nil {
		return model.Domain{}, err
	}
	final.Hash = version
	d, _, err := f.LoadDomainDefinitionFromAPI(buildCaller(in.ActorID), &final, nil)
	if err != nil {
		return d, err
	}
	if !build.TeamKept {
		if d.BaselineGate == nil {
			return d, nil
		}
		// The gate was opened for the team that this design replaces.
		d.BaselineGate, d.TeamMode = nil, model.TeamSingle
		d.TeamOverrideReason, d.TeamOverriddenBy = "", ""
		return d, f.save("domain", d.ID, d)
	}
	d.BaselineGate = &model.BaselineGate{
		Status: model.GatePassed, DomainID: d.ID, EvaluatedAt: f.Clock.NowISO(), Fingerprint: d.DomainVersion,
	}
	if build.Team != nil {
		d.BaselineGate.CaseCount = build.Team.Total
		d.BaselineGate.SingleAccuracy, d.BaselineGate.SpecialistAccuracy = build.Single.Rate(), build.Team.Rate()
		d.BaselineGate.AccuracyDelta = build.Team.Rate() - build.Single.Rate()
	}
	d.TeamMode = model.TeamSpecialists
	return d, f.save("domain", d.ID, d)
}

// judge says whether the result is good enough to rely on. The agents are kept
// either way: they start in practice mode, and corrections improve them.
func (r *stewardRun) judge() {
	result := r.build.Single
	if r.build.TeamKept && r.build.Team != nil {
		result = r.build.Team
	}
	if result == nil {
		return
	}
	why := ""
	if common, right := commonAnswer(usable(r.practice, r.checks), r.casesForFinalTest()); result.Share() < goalRate {
		why = fmt.Sprintf("the held-back answers are %.0f%% right, and the goal needs %.0f%%", math.Floor(100*result.Share()), 100*goalRate)
	} else if common != "" && result.Numbers == 0 && result.Correct <= right && result.Correct < result.Total {
		why = fmt.Sprintf("always answering %q would get %d of %d right", common, right, result.Total)
	}
	if result.Numbers > 0 {
		if skillWhy := r.beatSameAsToday(*result); why == "" {
			why = skillWhy
		}
	}
	met := why == ""
	if r.build.GoalMet = &met; !met {
		r.build.Reason = "the goal is not met yet, because " + why + ": " + r.build.Reason
	}
}

// beatSameAsToday scores repeating today's value on the held-back numeric cases
// and says why the design does not beat it. An empty reason means it does, or
// that no case had a prior value to repeat.
func (r *stewardRun) beatSameAsToday(result model.SwarmScore) string {
	d := model.Domain{AnswerFields: r.fields}
	if r.best != nil {
		d.AnswerFields = r.best.AnswerFields
		d.Scoring = r.best.Scoring
	}
	heldOut := r.casesForFinalTest()
	baseline, compared := scoreSameAsToday(d, heldOut)
	if compared == 0 {
		return ""
	}
	minSkill := r.in.MinSkill
	if minSkill == 0 {
		minSkill = defaultMinSkill
	}
	scored := r.scoredHeldOut
	if len(scored) == 0 {
		scored = heldOut
	}
	designRate := closenessOn(result, scored, comparedScored(d, scored, r.checks))
	baseRate := baseline.Rate()
	skill := skillOver(designRate, baseRate)
	r.build.Baseline = &baseline
	r.build.DesignRate, r.build.BaselineRate, r.build.Skill, r.build.MinSkill = &designRate, &baseRate, &skill, &minSkill
	if skill+1e-12 >= minSkill {
		return ""
	}
	return fmt.Sprintf("repeating today's value is %.0f%% close and the design is %.0f%% close, so the skill over that baseline is %.0f%% and the goal needs %.0f%%", math.Floor(100*baseRate), math.Floor(100*designRate), math.Floor(100*skill), 100*minSkill)
}

// commonAnswer is the most frequent answer in practice, and how many held-back
// cases it would get right. Answers with named fields have none.
func commonAnswer(practice, heldOut []LabeledCase) (string, int) {
	counts, common := map[string]int{}, ""
	for _, item := range practice {
		if _, structured := asStructuredMap(item.Expected); structured {
			return "", 0
		}
		answer := fmt.Sprint(item.Expected)
		if counts[answer]++; counts[answer] > counts[common] {
			common = answer
		}
	}
	right := 0
	for _, item := range heldOut {
		if fmt.Sprint(item.Expected) == common {
			right++
		}
	}
	return common, right
}

func untestedSummary(build model.SwarmBuild) string {
	switch {
	case build.TeamRequired:
		return "not finally tested: the team runs because a rule asks for it"
	case len(build.Agents) > 0:
		return "not finally tested: one agent answers and the team waits until a test shows that it helps"
	default:
		return "not finally tested"
	}
}

func buildSummary(build model.SwarmBuild) string {
	switch {
	case build.TeamRequired && build.Team == nil:
		return "untested: the team runs because a rule asks for it"
	case build.TeamRequired:
		return "the team runs because a rule asks for it: it got " + build.Team.Tally() + " held-back cases right, one agent got " + build.Single.Tally()
	case build.Single == nil && len(build.Agents) > 0:
		return "untested: there were too few past cases to hold any back, so one agent answers and the team waits until a test shows that it helps"
	case build.Single == nil:
		return "untested: there were too few past cases to hold any back"
	case build.TeamKept:
		return withBaseline(build, "the team got "+build.Team.Tally()+" held-back cases right, one agent got "+build.Single.Tally())
	case build.Team != nil:
		return withBaseline(build, "one agent runs: it got "+build.Single.Tally()+" held-back cases right, the team got "+build.Team.Tally())
	default:
		return withBaseline(build, "one agent got "+build.Single.Tally()+" held-back cases right")
	}
}

func withBaseline(build model.SwarmBuild, text string) string {
	if build.Baseline == nil {
		return text
	}
	base, skill := 0.0, 0.0
	if build.BaselineRate != nil {
		base = *build.BaselineRate
	}
	if build.Skill != nil {
		skill = *build.Skill
	}
	return fmt.Sprintf("%s; repeating today's value is %.1f%% close, skill %.1f%%", text, 100*base, 100*skill)
}

func trimMisses(misses []model.SwarmMiss) []model.SwarmMiss {
	if len(misses) > maxStewardMisses {
		return misses[:maxStewardMisses]
	}
	return append([]model.SwarmMiss{}, misses...)
}

func lastRoundError(rounds []model.SwarmBuildRound) string {
	for i := len(rounds) - 1; i >= 0; i-- {
		if rounds[i].Error != "" {
			return rounds[i].Error
		}
	}
	return "unknown"
}

var slugBreak = regexp.MustCompile(`[^a-z0-9]+`)

func slugID(text string) string {
	slug := strings.Trim(slugBreak.ReplaceAllString(strings.ToLower(text), "-"), "-")
	if len(slug) > 48 {
		slug = strings.Trim(slug[:48], "-")
	}
	return slug
}

func (f *Factory) freeDomainID(base string) string {
	base = first(base, "goal")
	id := base
	for n := 2; ; n++ {
		if _, err := f.getDomain(id); err != nil {
			return id
		}
		id = fmt.Sprintf("%s-%d", base, n)
	}
}

// CaseResult is one answered case and what each agent reported.
type CaseResult struct {
	CaseID     string           `json:"case_id"`
	ProposalID string           `json:"proposal_id,omitempty"`
	Answer     any              `json:"answer,omitempty"`
	Reasons    []string         `json:"reasons,omitempty"`
	Reports    []map[string]any `json:"reports,omitempty"`
	// Rules are the rules the answer followed and where each came from.
	Rules []model.RuleRef `json:"rules,omitempty"`
	Error string          `json:"error,omitempty"`
}

// RunCase admits one plain record and answers it. The answer waits for review like any other.
func (f *Factory) RunCase(domainID string, record map[string]any) (CaseResult, error) {
	d, err := f.getDomain(domainID)
	if err != nil {
		return CaseResult{}, err
	}
	auto := false
	item := f.openImages(liveContext(), []LabeledCase{withEvidence(LabeledCase{Input: record})})[0]
	c, err := f.AdmitCase(AdmitOptions{DomainID: d.ID, ItemID: ids.New("item"), AutoAdvance: &auto, Input: item.Input, Evidence: item.Evidence, Images: item.Images, Unattended: true})
	if err != nil {
		return CaseResult{}, err
	}
	out := CaseResult{CaseID: c.ID}
	prop, err := f.Propose(c.ID, "")
	if err != nil {
		return out, err
	}
	if _, err := f.Check(prop.ID, nil); err != nil {
		return out, err
	}
	out.ProposalID, out.Answer, out.Reasons, out.Reports = prop.ID, prop.Answer, prop.Reasons, f.teamReports(c.ID)
	out.Rules = prop.Rules
	return out, nil
}
