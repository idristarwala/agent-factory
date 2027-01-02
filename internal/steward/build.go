package steward

import (
	"context"
	"errors"
	"fmt"
	"math"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/idristarwala/agent-factory/internal/domains"
	"github.com/idristarwala/agent-factory/internal/errs"
	"github.com/idristarwala/agent-factory/internal/ids"
	"github.com/idristarwala/agent-factory/internal/learning"
	"github.com/idristarwala/agent-factory/internal/model"
	"github.com/idristarwala/agent-factory/internal/obs"
	"github.com/idristarwala/agent-factory/internal/providers"
	"github.com/idristarwala/agent-factory/internal/redact"
)

const (
	defaultBuildRounds = 3
	defaultBuildAgents = 4
	buildShards        = 8
	maxStewardExamples = 60
	maxStewardMisses   = 12
	maxStewardCauses   = 6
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
	Cases []Case
	// Rules are known up front, in plain language.
	Rules []string
	// Answers reply to questions a previous build asked.
	Answers map[string]string
	// DomainID names the new domain. The steward picks a name when it is empty.
	// In an investigation build it may name a loaded investigation pack. The
	// steward then designs agents for that pack and may give them its read-only MCP
	// tools. The pack keeps its goal, SKILL.md, limits, and governance.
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
	// TimeField names the field that says when a past case happened. Without it
	// the usual names, such as timestamp and date, are tried.
	TimeField string
	// SplitBy names a field, such as store_id, whose values may not be both in
	// practice and among the held-back cases.
	SplitBy string
	// Mode is "investigation" when the steward designs a discovery swarm from
	// a goal and datasets, without labeled cases.
	Mode string
	// Datasets are the named tables an investigation build may read.
	Datasets map[string][]map[string]any
	// Records is a single unnamed table. It becomes the table "records".
	Records []map[string]any
}

// Investigation reports whether this build designs an investigation swarm.
func (in BuildSwarmInput) Investigation() bool {
	return strings.EqualFold(strings.TrimSpace(in.Mode), "investigation") || (len(in.Cases) == 0 && (len(in.Datasets) > 0 || len(in.Records) > 0))
}

// answerRetries are the pauses before a past case that got no answer is tried again.
var answerRetries = []time.Duration{time.Second, 4 * time.Second, 15 * time.Second}

type Draft struct {
	ID             string
	CaseDefinition string
	Skill          string
	Answers        []string
	Agents         []model.SpecialistTemplate
	Assumptions    []string
	Questions      []string
	Change         string
	Tools          []string
	Detectors      []model.PatternDetector
	MaxToolSteps   int
	Permissions    []string
}

// BuildSwarm lets the steward turn a goal into a working domain. It drafts the
// instructions and the agents, tries them on past cases, corrects its own
// mistakes, and measures the result on cases it never saw. The team is kept
// only when it beats one agent there. The new domain starts in practice mode
// with no permissions or outside actions, and no tools but those in grantsFor.
func (b *Builder) BuildSwarm(ctx context.Context, in BuildSwarmInput) (model.SwarmBuild, error) {
	run, err := b.prepareBuild(in)
	if err != nil {
		return model.SwarmBuild{}, err
	}
	if in.Investigation() {
		return run.finish(ctx, run.createInvestigation)
	}
	return run.finish(ctx, run.create)
}

// StartSwarmBuild checks the request, then builds in the background. Read the
// returned record again to follow it.
func (b *Builder) StartSwarmBuild(in BuildSwarmInput) (model.SwarmBuild, error) {
	run, err := b.prepareBuild(in)
	if err != nil {
		return model.SwarmBuild{}, err
	}
	if in.Investigation() {
		return run.start(run.createInvestigation)
	}
	return run.start(run.create)
}

func (b *Builder) prepareBuild(in BuildSwarmInput) (*run, error) {
	if err := b.host.RequireBuilder(in.ActorID, "BuildSwarm"); err != nil {
		return nil, err
	}
	in.Goal = strings.TrimSpace(in.Goal)
	if in.Goal == "" {
		return nil, b.host.Refuse("BuildSwarm", "a goal is required")
	}
	steward := b.host.StewardProvider()
	if steward.Name() == "offline" {
		return nil, b.host.Refuse("BuildSwarm", "the steward needs a model; connect a provider first")
	}
	for _, words := range in.Rules {
		if learning.AsksToWidenPower(words) {
			return nil, b.host.Refuse("BuildSwarm", "a rule cannot widen access or skip safeguards")
		}
	}
	if math.IsNaN(in.MinSkill) || math.IsInf(in.MinSkill, 0) || in.MinSkill < 0 {
		return nil, b.host.Refuse("BuildSwarm", "min skill must be a finite number that is not negative")
	}
	var pack *model.Domain
	if in.DomainID != "" {
		if in.DomainID != SlugID(in.DomainID) {
			return nil, b.host.Refuse("BuildSwarm", "a domain id uses lowercase letters, digits, and hyphens")
		}
		if d, err := b.host.GetDomain(in.DomainID); err == nil {
			if why := cannotStaff(d, in); why != "" {
				return nil, b.host.Refuse("BuildSwarm", why)
			}
			pack = &d
		}
	}
	switch in.Governance {
	case "", model.GovernanceAutonomous, model.GovernanceHybrid, model.GovernanceHumanGoverned:
	default:
		return nil, b.host.Refuse("BuildSwarm", "governance is autonomous, hybrid or human_governed")
	}
	in, err := buildDefaults(in)
	if err != nil {
		return nil, b.host.Refuse("BuildSwarm", err.Error())
	}
	if in.Investigation() && len(in.Datasets) == 0 && len(in.Records) == 0 {
		return nil, b.host.Refuse("BuildSwarm", "an investigation build needs datasets")
	}
	answers, fields, err := AnswerShape(in.Cases)
	if err != nil {
		return nil, b.host.Refuse("BuildSwarm", err.Error())
	}
	rule := in.splitRule()
	if err := rule.check(in.Cases); err != nil {
		return nil, b.host.Refuse("BuildSwarm", err.Error())
	}
	sides := split{}.add(in.Cases, rule)
	practice, heldOut := sides.practice, sides.heldOut
	run := &run{host: b.host, steward: steward, in: in, pack: pack, practice: practice, heldOut: heldOut, aside: sides.aside, unseen: hideCases(practice, nil, 0, rule), maySpend: in.limitUSD(), answers: answers, fields: fields}
	run.build = model.SwarmBuild{
		ID: ids.New("build"), Kind: "build", Goal: in.Goal, Status: model.SwarmBuildRunning, CreatedBy: in.ActorID, CreatedAt: b.host.NowISO(),
		PracticeCases: len(practice), HeldOutCases: len(heldOut), Agents: []model.SpecialistTemplate{}, Rounds: []model.SwarmBuildRound{},
		SpendingLimit: in.SpendingLimit, UnlimitedSpending: in.UnlimitedSpending, MaxTokens: in.MaxTokens,
	}
	return run, nil
}

func (r *run) create(ctx context.Context) error {
	if !r.rulesRead {
		if err := r.readRules(ctx); err != nil {
			return r.keepOrFail(ctx, err)
		}
		r.rulesRead = true
		r.saveCheckpoint()
	}
	feedback := r.feedback
	if feedback == nil {
		feedback = map[string]any{}
	}
	if !r.designDone {
		r.design(ctx, feedback)
	}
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
func (r *run) keepOrFail(ctx context.Context, err error) error {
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
func (r *run) readRules(ctx context.Context) error {
	if len(r.in.Rules) == 0 {
		return nil
	}
	r.step("Reading the rules you gave")
	for _, words := range r.in.Rules {
		lesson, err := r.host.SuppliedRule(ctx, model.Domain{Goal: r.in.Goal}, buildCaller(r.in.ActorID), words, r.rules)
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
func (r *run) start(work func(context.Context) error) (model.SwarmBuild, error) {
	if err := r.claimBuild(); err != nil {
		return r.build, err
	}
	r.step("Reading the goal and the past cases")
	if r.saveErr != nil {
		r.releaseBuild()
		return r.build, r.saveErr
	}
	begun := r.build
	go func() { _, _ = r.finish(r.host.TraceContext(), work) }()
	return begun, nil
}

func (r *run) finish(ctx context.Context, work func(context.Context) error) (model.SwarmBuild, error) {
	ctx, span := r.startTrace(ctx)
	defer func() { r.endTrace(span) }()
	if r.leaseToken == "" {
		if err := r.claimBuild(); err != nil {
			return r.build, err
		}
	}
	defer r.releaseBuild()
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	r.leaseMu.Lock()
	r.leaseCancel = cancel
	r.leaseMu.Unlock()
	ctx, r.budget = WithBudget(r.host.WithPictures(ctx), r.maySpend, r.host.CallCost)
	if r.priorSpent > 0 {
		r.budget.SetSpent(r.priorSpent)
	}
	defer r.budget.Stop()
	if r.build.Kind == "improve" {
		r.budget.SetDomain(DomainBudget{
			Reserve: func(amount float64) (string, error) { return r.host.ReserveBudget(r.build.DomainID, amount) },
			Settle:  r.host.SettleBudget,
		})
	}
	if err := work(ctx); err != nil {
		r.build.Status, r.build.Reason = model.SwarmBuildFailed, err.Error()
	}
	r.build.Step, r.build.CostUSD = "", r.budget.Total()
	err := r.budget.Unpaid()
	if r.build.Kind == "build" {
		err = r.chargeBuild()
	}
	r.saveCheckpoint()
	if r.build.Status == model.SwarmBuildReady && r.build.Single != nil {
		r.build.CanResume = false
	}
	if err != nil {
		r.build.Reason += "; what it cost could not be charged to the domain: " + err.Error()
	}
	r.noteTokenLimit()
	return r.saveBuild(r.build)
}

// chargeBuild counts what a build cost against the domain it made. An
// improvement pays call by call instead, because its domain is in use.
func (r *run) chargeBuild() error {
	delta := r.build.CostUSD - r.charged
	if delta <= 0 {
		return nil
	}
	d, err := r.host.GetDomain(r.build.DomainID)
	if err != nil {
		return nil // The build failed before it made a domain.
	}
	if err := r.host.RecordSpending(d.ID, delta, d.LimitUSD()); err != nil {
		return err
	}
	r.charged = r.build.CostUSD
	return nil
}

// step records progress, so a person watching sees what is happening.
func (r *run) step(text string) {
	r.build.Step, r.build.UpdatedAt = text, r.host.NowISO()
	if r.budget != nil {
		r.build.CostUSD = r.budget.Total()
	}
	r.saveCheckpoint()
	r.saveErr = r.host.Save("swarm_build", r.build.ID, r.build)
}

// run is one build or improvement in progress.
type run struct {
	host    Host
	steward providers.Provider
	in      BuildSwarmInput
	// pack is the loaded investigation pack this build designs agents for, if any.
	pack              *model.Domain
	practice, heldOut []Case
	// aside are past cases that would leak on either side.
	aside     []Case
	answers   []string
	fields    []model.AnswerField
	build     model.SwarmBuild
	best      *domains.Domain
	bestDraft Draft
	bestScore PracticeScore
	seen      []string
	// trial is the part of practice that every design is tried on.
	trial []Case
	// unseen marks the practice cases the steward is not shown, by position.
	unseen  []int
	saveErr error
	// maySpend is the limit in USD, and budget keeps to it. caseUSD is what one
	// past case cost.
	maySpend float64
	budget   *Budget
	caseUSD  float64
	// finalTest is the held-back cases the final test will use. Nil means every
	// held-back case, unless the test was skipped.
	finalTest []Case
	// finalNote records why the final test was shrunk.
	finalNote string
	// untestedWhy is set when the best design is kept without a finished final test.
	untestedWhy string
	// heldOutCompared is set when the held-back comparison finished.
	heldOutCompared bool
	// current is the design being improved.
	current Design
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
	scoredHeldOut []Case
	// checkTokens is what the checks used. They run side by side.
	checkTokens atomic.Int64
	// nextRound is the design round a resumed build starts at.
	nextRound int
	// priorSpent is money this build already spent before it was resumed.
	priorSpent float64
	// charged is build cost already recorded on the domain.
	charged float64
	// feedback is what the next design is told about the last one.
	feedback map[string]any
	// resuming is set when this run continues a saved build.
	resuming bool
	// rulesRead is set once the supplied rules have been read.
	rulesRead bool
	// designDone is set once designing has finished and the final test may start.
	designDone bool
	// leaseToken is this run's claim on the build.
	leaseMu     sync.Mutex
	leaseToken  string
	leaseStop   chan struct{}
	leaseDone   chan struct{}
	leaseCancel context.CancelFunc
	// tokenStopped is set when the token cap, not the spending limit, ended design work.
	tokenStopped bool
	// rounds traces the tries, one span each.
	rounds obs.Series
}

// design drafts, loads, and tries designs until one gets every practice case
// right or the rounds run out. It keeps the best one.
func (r *run) design(ctx context.Context, feedback map[string]any) {
	defer r.endRound()
	r.tryDesigns(ctx, feedback)
}

func (r *run) tryDesigns(ctx context.Context, feedback map[string]any) {
	start := 1
	if r.nextRound > 1 {
		start = r.nextRound
	}
	if start > r.in.MaxRounds {
		r.designDone = true
		return
	}
	for round := start; round <= r.in.MaxRounds; round++ {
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
		if r.caseUSD > 0 && r.budget.Left(StewardCalls, 2) < r.testUSD()+r.caseUSD*float64(len(r.trial)) {
			r.build.Reason = "the spending limit left no room to try another design"
			return
		}
		r.step(fmt.Sprintf("Designing the agents, try %d of %d", round, r.in.MaxRounds))
		ctx := r.startRound(ctx, round)
		examples, _ := r.sides(r.practice, 0)
		draft, tokens, err := r.askSteward(ctx, r.steward, r.in, examples, r.answers, r.fields, feedback)
		r.budget.NewDesign()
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
		def, rejectedDetectors, err := r.host.StewardDomain(ctx, r.in, draft, r.answers, r.fields)
		if len(rejectedDetectors) > 0 {
			feedback["rejected_detectors"] = rejectedDetectors
		} else {
			delete(feedback, "rejected_detectors")
		}
		if err == nil {
			err = r.host.TryDefinition(ctx, def)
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
			r.designDone = true
			r.saveCheckpoint()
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
		if err := answered(&all); err != nil {
			// Most cases got no answer, so this try is not a finished round.
			// A later resume tries the same round again.
			record.Error = err.Error()
			r.build.Rounds = append(r.build.Rounds, record)
			r.build.Reason = err.Error()
			r.nextRound = round
			r.feedback = feedback
			r.saveCheckpoint()
			return
		}
		record.Practice = &all
		if score.unseen.Total > 0 {
			record.Unseen = &score.unseen
		}
		better := r.best == nil || score.better(r.bestScore)
		if better {
			r.best, r.bestDraft, r.bestScore = def, draft, score
		}
		if all.Correct == all.Total || round == r.in.MaxRounds {
			r.build.Rounds = append(r.build.Rounds, record)
			r.nextRound = round + 1
			r.feedback = feedback
			r.designDone = true
			r.saveCheckpoint()
			return
		}
		// Save the scored round before the study call. A kill during that call
		// must not make the resume pay for the same practice cases again.
		r.build.Rounds = append(r.build.Rounds, record)
		r.nextRound = round + 1
		// Keep this round's mistakes even if the study call is killed.
		if better {
			r.feedback = mistakeFeedback(draft, score)
		} else {
			r.feedback = feedback
		}
		r.saveCheckpoint()
		_ = r.host.Save("swarm_build", r.build.ID, r.build)
		record.Causes = r.studyMistakes(ctx, draft, score)
		r.build.Rounds[len(r.build.Rounds)-1].Causes = record.Causes
		delete(feedback, "error")
		// The next design starts from the best one so far. A change that did not
		// help is named, so the steward does not make it twice.
		if better {
			feedback = mistakeFeedback(draft, score)
			feedback["causes"] = record.Causes
		} else {
			tried, _ := feedback["changes_that_did_not_help"].([]map[string]any)
			feedback["changes_that_did_not_help"] = append(tried, changeThatFailed(draft, score, record.Causes))
		}
		r.nextRound = round + 1
		r.feedback = feedback
		r.saveCheckpoint()
	}
}

// tryOut measures a design on practice cases. The first design shows what a
// case costs, and every design is then tried on the same cases, as many as leave
// budget for the tries that are still to come.
func (r *run) tryOut(ctx context.Context, def *domains.Domain, team bool, tries int, doing string) PracticeScore {
	if len(r.practice) == 0 {
		return PracticeScore{}
	}
	answer := func(cases []Case) model.SwarmScore { return r.host.ScoreDefinition(ctx, def, r.rules, cases, team) }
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
func (r *run) testUSD() float64 {
	return r.finalTestUSD(len(usable(r.heldOut, r.checks)))
}

func (r *run) finalTestUSD(cases int) float64 {
	designs := 2
	if r.build.Kind == "improve" {
		designs = 3
	}
	return r.caseUSD * float64(designs*cases) * finalTestMargin
}

// prepareFinalTest decides whether the held-back test can run. It uses the
// measured cost of a past case, with a safety margin. A smaller test runs only
// when enough held-back cases remain for the score to mean something.
func (r *run) prepareFinalTest() error {
	held := usable(r.heldOut, r.checks)
	r.finalTest, r.finalNote = held, ""
	if len(held) == 0 || r.caseUSD <= 0 {
		return nil
	}
	need, left := r.testUSD(), r.budget.Remaining()
	if left+1e-9 >= need {
		return nil
	}
	per := need / float64(len(held))
	can := 0
	if per > 0 {
		can = int(left/per + 1e-9)
	}
	if len(held) > minFinalTestCases && can >= minFinalTestCases {
		r.finalTest = append([]Case{}, held[:can]...)
		r.finalNote = fmt.Sprintf("the final test used %d of %d held-back cases, because the remaining budget could not cover the full test", can, len(held))
		return nil
	}
	return fmt.Errorf("the final test was skipped: remaining budget $%.2f cannot cover about $%.2f for %d held-back cases", left, need, len(held))
}

func (r *run) casesForFinalTest() []Case {
	if r.finalTest != nil {
		return usable(r.finalTest, r.checks)
	}
	return usable(r.heldOut, r.checks)
}

// stopWhy is why the build cannot go on. An empty string means it can.
func (r *run) stopWhy(ctx context.Context) string {
	if err := r.budget.Exceeded(); err != nil {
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

func (r *run) tokenLimitReason() string {
	return fmt.Sprintf("the build reached its token limit of %d", r.in.MaxTokens)
}

func (r *run) noteTokenLimit() {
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

func (r *run) unfinishedTest(ctx context.Context) string {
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
func (r *run) keepUntested(why string) error {
	r.untestedWhy = why
	r.discardHeldOutScores()
	r.build.Agents = append([]model.SpecialistTemplate{}, r.bestDraft.Agents...)
	r.build.Assumptions = r.bestDraft.Assumptions
	r.build.TeamRequired = len(aboutTeam(r.rules)) > 0 && len(r.bestDraft.Agents) > 0
	r.build.TeamKept = r.build.TeamRequired
	return r.adopt()
}

// affordable says how many practice cases each try can use.
func (r *run) affordable(perCase, tested, tries int) int {
	cases := len(r.practice)
	if perCase > 0 {
		cases = min(cases, tested+(r.in.MaxTokens-r.build.TotalTokens-tested*perCase*(tries-1))/(perCase*tries))
	}
	if r.caseUSD > 0 {
		money := r.budget.Left(StewardCalls, 2*tries) - r.testUSD() - float64(tested*(tries-1))*r.caseUSD
		cases = min(cases, tested+int(money/(r.caseUSD*float64(tries))))
	}
	return max(tested, cases)
}

// studyMistakes asks what caused the mistakes before anyone designs a fix. A
// build goes on without the answer when the call fails.
func (r *run) studyMistakes(ctx context.Context, draft Draft, score PracticeScore) []string {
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
			right = append(right, map[string]any{"input": CaseInput(item), "answer": item.Expected})
		}
	}
	study := mistakeFeedback(draft, score)
	study["goal"], study["cases_already_right"] = r.in.Goal, right
	texts := map[string]any{"type": "array", "items": map[string]any{"type": "string"}}
	resp, tokens, err := r.stewardThinks(ctx, r.steward, providers.Request{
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

func mistakeFeedback(draft Draft, score PracticeScore) map[string]any {
	out := map[string]any{
		"previous_design": draftDoc(draft), "mistakes": trimMisses(score.shown.Misses),
		"score": score.shown.Tally() + " past cases right",
	}
	if score.unseen.Total > 0 {
		out["score_on_unseen_cases"] = score.unseen.Tally() + " right"
	}
	return out
}

func changeThatFailed(draft Draft, score PracticeScore, causes []string) map[string]any {
	out := map[string]any{"change": draft.Change, "score": score.shown.Tally() + " past cases right", "causes": causes}
	if score.unseen.Total > 0 {
		out["score_on_unseen_cases"] = score.unseen.Tally() + " right"
	}
	return out
}

// examine measures the best design on the held-back cases, as one agent and as a team.
func (r *run) finalExam(ctx context.Context) {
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
		single = r.host.ScoreDefinition(ctx, r.best, r.rules, heldOut, false)
	}()
	if len(r.bestDraft.Agents) > 0 {
		team = r.host.ScoreDefinition(ctx, r.best, r.rules, heldOut, true)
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
	if answered(r.build.Single, r.build.Team, r.build.Previous) == nil {
		r.checkAnswers(ctx, 0, graded{cases: heldOut, scores: []*model.SwarmScore{r.build.Single, r.build.Team, r.build.Previous}, heldOut: true})
	}
	if r.stopWhy(ctx) != "" || answered(r.build.Single, r.build.Team, r.build.Previous) != nil {
		return
	}
	if r.build.Team != nil {
		r.build.TeamKept = r.build.TeamRequired || team.Better(single)
	}
	r.heldOutCompared = true
}

// discardHeldOutScores drops a held-back result that did not finish.
func (r *run) discardHeldOutScores() {
	r.build.Single, r.build.Team, r.build.Previous = nil, nil, nil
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

func (r *run) adopt() error {
	if r.untestedWhy == "" {
		if err := r.budget.Exceeded(); err != nil {
			return err
		}
	}
	if err := answered(r.build.Single, r.build.Team); err != nil {
		return err
	}
	if r.build.Kind == "improve" {
		// The owner may have changed web search while this ran.
		if d, err := r.host.GetDomain(r.build.DomainID); err == nil {
			best := *r.best
			if on := d.WebSearch.Enabled; r.in.webSearch != nil {
				r.in.webSearch = &on
			} else {
				// Another improvement may have been adopted since this one began.
				latest, err := r.host.DomainCases(d.ID)
				if err != nil {
					return err
				}
				r.in.webSearch = latest.ownerWebSearch(d)
			}
			best.WebSearch.Enabled = r.in.allowsWebSearch(r.bestDraft)
			r.best = &best
		}
	}
	d, err := r.host.AdoptDefinition(r.in, r.best, r.build)
	if err != nil {
		return err
	}
	r.build.DomainID, r.build.Status = d.ID, model.SwarmBuildReady
	if r.build.Kind == "build" {
		r.rules = append(r.rules, r.waiting...)
		r.waiting = nil
		r.host.LockRules()
		for i := range r.rules {
			r.rules[i].DomainID = d.ID
			if r.rules[i], err = r.host.AdoptSuppliedRule(r.rules[i]); err != nil {
				break
			}
		}
		r.host.UnlockRules()
		if err != nil {
			return err
		}
	}
	teamRules := []string{}
	r.build.Rules = nil
	for _, rule := range r.rules {
		r.build.Rules = append(r.build.Rules, r.host.RuleRef(rule))
	}
	for _, rule := range aboutTeam(r.rules) {
		// The steward did not design for a rule that waits, so it still has to.
		if rule.State == model.LessonActive {
			teamRules = append(teamRules, rule.ID)
		}
	}
	r.host.LockDesign()
	defer r.host.UnlockDesign()
	if err := r.keepSettled(d.ID); err != nil {
		return err
	}
	r.build.AnswerChecks = append([]model.AnswerCheck{}, r.checks...)
	// The summary names the baseline, which judging works out.
	unmet := r.judge()
	r.build.Reason = buildSummary(r.build)
	if r.untestedWhy != "" {
		r.build.Reason = untestedSummary(r.build) + ", because " + r.untestedWhy
	} else if r.finalNote != "" {
		r.build.Reason += "; " + r.finalNote
	}
	if d.WebSearch.Enabled {
		r.build.Reason += "; its agents can search the web, which was off while past cases were tried"
	}
	if len(r.aside) > 0 {
		r.build.Reason += fmt.Sprintf("; %d past cases were set aside, because on either side they would give answers away", len(r.aside))
	}
	if unmet != "" {
		r.build.Reason = "the goal is not met yet, because " + unmet + ": " + r.build.Reason
	}
	if r.build.Previous != nil {
		r.build.Reason += "; the previous design got " + r.build.Previous.Tally()
	}
	if result := r.build.Single; result != nil {
		if r.build.TeamKept && r.build.Team != nil {
			result = r.build.Team
		}
		r.build.Reason += PracticeGap(r.bestScore.all(), *result)
	}
	r.build.Reason += answersSummary(r.build)
	record := Design{DomainID: d.ID, Input: r.in, Practice: r.practice, HeldOut: r.heldOut, Aside: r.aside, Retired: r.current.Retired, HoldoutUses: r.current.HoldoutUses, Unseen: r.unseen, Draft: r.bestDraft, TeamKept: r.build.TeamKept, SeenCases: r.seen, TeamRules: teamRules, Checks: r.checks, RulesCheckedAt: r.current.RulesCheckedAt, WebSearchAdopted: d.WebSearch.Enabled, OwnerWebSearch: r.in.webSearch, UpdatedAt: r.host.NowISO()}
	record.Input.Cases = nil
	if r.build.Kind == "build" {
		record.RulesCheckedAt = len(r.practice) + len(r.heldOut)
	}
	record.retire(r.usedHeldOut(), r.build.ID, r.host.NowISO())
	return r.host.Save("swarm_design", d.ID, record)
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

func (r *run) saveBuild(build model.SwarmBuild) (model.SwarmBuild, error) {
	build.FinishedAt = r.host.NowISO()
	build.UpdatedAt = build.FinishedAt
	if err := r.host.Save("swarm_build", build.ID, build); err != nil {
		return build, err
	}
	r.host.Event("swarm_build", map[string]any{"build_id": build.ID, "domain_id": build.DomainID, "status": build.Status, "agents": len(build.Agents), "team_kept": build.TeamKept, "reason": build.Reason})
	return build, nil
}

// ListSwarmBuilds returns the steward's builds, newest first.
func (b *Builder) ListSwarmBuilds(domainID string) ([]model.SwarmBuild, error) {
	rows, err := b.host.ListKind("swarm_build")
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
			out = append(out, b.withResumeFlag(b.stalledBuild(build)))
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].CreatedAt > out[j].CreatedAt })
	return out, nil
}

// GetSwarmBuild returns one build record.
func (b *Builder) GetSwarmBuild(id string) (model.SwarmBuild, error) {
	raw, err := b.host.Get("swarm_build", id)
	if err != nil {
		return model.SwarmBuild{}, err
	}
	if raw == nil {
		return model.SwarmBuild{}, errs.NewNotFound("unknown build " + id)
	}
	build, err := decode[model.SwarmBuild](raw)
	return b.withResumeFlag(b.stalledBuild(build)), err
}

// stalledBuild reports a build that stopped with its process as failed.
func (b *Builder) stalledBuild(build model.SwarmBuild) model.SwarmBuild {
	if build.Status != model.SwarmBuildRunning {
		return build
	}
	updated, err := time.Parse(time.RFC3339Nano, build.UpdatedAt)
	if err == nil && b.host.Now().Sub(updated) > stalledBuildAfter {
		build.Status, build.Step = model.SwarmBuildFailed, ""
		build.Reason = "the build stopped before it finished; start it again"
	}
	return build
}

func (r *run) askSteward(ctx context.Context, steward providers.Provider, in BuildSwarmInput, practice []Case, answers []string, fields []model.AnswerField, feedback map[string]any) (Draft, int, error) {
	examples := make([]map[string]any, 0, len(practice))
	for _, item := range practice {
		if len(examples) == maxStewardExamples {
			break
		}
		examples = append(examples, map[string]any{"input": CaseInput(item), "answer": item.Expected})
	}
	grants := r.host.GrantsFor(in)
	tools := r.host.StewardTools(grants)
	brief := map[string]any{"goal": in.Goal, "past_cases": examples, "max_agents": in.MaxAgents}
	if r.pack != nil {
		packTools, err := r.host.PackTools(ctx, *r.pack)
		if err != nil {
			return Draft{}, 0, fmt.Errorf("the MCP tools of %s could not be read: %w", r.pack.ID, err)
		}
		tools = append(tools, packTools...)
		for _, tool := range packTools {
			grants = append(grants, asString(tool["name"]))
		}
		brief["domain_pack"] = map[string]any{"id": r.pack.ID, "goal": r.pack.Goal, "guidance": r.pack.Skill}
	}
	brief["available_tools"] = tools
	if in.Investigation() {
		brief["mode"] = "investigation"
		brief["datasets"] = datasetBrief(in)
	}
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
	resp, tokens, err := r.stewardThinks(ctx, steward, req)
	if err != nil {
		return Draft{}, tokens, fmt.Errorf("the steward model call failed: %w", err)
	}
	parsed := resp.Parsed
	if parsed == nil {
		parsed = providers.ExtractJSONObject(resp.Text)
	}
	if parsed == nil && resp.Truncated {
		return Draft{}, tokens, fmt.Errorf("the steward's reply was cut off before the design was complete")
	}
	if resp.Failed || parsed == nil {
		return Draft{}, tokens, fmt.Errorf("the steward did not return a design: %s", first(resp.FailureReason, "the reply was not a JSON object"))
	}
	draft, err := parseStewardDraft(parsed, in.MaxAgents, grants)
	return draft, tokens, err
}

// stewardThinks gives the steward room to reason. It works only a few times per
// build and everything the team does rests on it, so a short limit saves little
// and costs a lot: a reasoning model that runs out of room returns nothing.
func (r *run) stewardThinks(ctx context.Context, steward providers.Provider, req providers.Request) (providers.Response, int, error) {
	req.SkipTruncationRetry, req.Patience = true, 10*time.Minute
	tokens := 0
	ask := func(limit int, effort string) (providers.Response, error) {
		req.MaxTokens, req.ReasoningEffort = limit, effort
		resp, err := PaidByBuild(ctx, steward, StewardCalls).Complete(ctx, req)
		r.host.RecordModelCall("", "steward", steward, resp)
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
	detector := map[string]any{
		"type":                 "object",
		"additionalProperties": false,
		"required":             []any{"id", "kind", "mechanism", "metric", "group_by", "code"},
		"properties": map[string]any{
			"id":        text,
			"kind":      map[string]any{"type": "string", "enum": []any{"sql", "starlark"}},
			"mechanism": text,
			"metric":    text,
			"group_by":  texts,
			"code":      text,
		},
	}
	return map[string]any{
		"type": "object", "additionalProperties": false,
		"required": []any{"id", "case_definition", "skill", "allowed_answers", "tools", "agents", "assumptions", "questions", "change"},
		"properties": map[string]any{
			"id": text, "case_definition": text, "skill": text, "allowed_answers": texts,
			"assumptions": texts, "questions": texts, "change": text, "tools": texts,
			"detectors": map[string]any{"type": "array", "items": detector},
			"agents": map[string]any{"type": "array", "items": map[string]any{
				"type": "object", "additionalProperties": false, "required": []any{"id", "role", "prompt", "tools", "after"},
				"properties": map[string]any{"id": text, "role": text, "prompt": text, "tools": texts, "after": texts},
			}},
		},
	}
}

// parseStewardDraft keeps only what the steward may decide. A tool the steward
// may not grant is refused. Declared permissions and limits are honored only
// inside policy: agents never receive authorities, and limits cannot exceed
// the factory caps.
func parseStewardDraft(parsed map[string]any, maxAgents int, grants []string) (Draft, error) {
	draft := Draft{
		ID: SlugID(asString(parsed["id"])), CaseDefinition: strings.TrimSpace(asString(parsed["case_definition"])),
		Skill: strings.TrimSpace(asString(parsed["skill"])), Answers: stringSlice(parsed["allowed_answers"]),
		Assumptions: stringSlice(parsed["assumptions"]), Questions: stringSlice(parsed["questions"]),
		Change: strings.TrimSpace(asString(parsed["change"])), Tools: stringSlice(parsed["tools"]),
	}
	if err := refuseWidenedPower(parsed); err != nil {
		return Draft{}, err
	}
	draft.MaxToolSteps = boundedToolSteps(parsed["max_tool_steps"])
	draft.Permissions = stringSlice(parsed["permissions"])
	draft.Detectors = parseDraftDetectors(parsed["detectors"])
	if len(draft.Questions) > 3 {
		draft.Questions = draft.Questions[:3]
	}
	after := map[string][]string{}
	for _, raw := range anySlice(parsed["agents"]) {
		agent := asMap(raw)
		for _, name := range stringSlice(agent["after"]) {
			id := SlugID(first(asString(agent["id"]), asString(agent["role"])))
			after[id] = append(after[id], SlugID(name))
		}
	}
	seen := map[string]bool{}
	for _, spec := range specialistsFromParsed(map[string]any{"specialists": parsed["agents"]}) {
		id := SlugID(first(spec.ID, spec.Role))
		if id == "" || seen[id] || strings.TrimSpace(spec.Prompt) == "" || len(draft.Agents) == maxAgents {
			continue
		}
		seen[id] = true
		kept, err := requireGranted(spec.Tools, grants)
		if err != nil {
			return Draft{}, err
		}
		if err := honorAgentLimits(spec); err != nil {
			return Draft{}, err
		}
		draft.Agents = append(draft.Agents, model.SpecialistTemplate{ID: id, Role: first(spec.Role, id), Prompt: spec.Prompt, Reports: model.ReportsFinding, CreatedBy: "steward", Tools: kept, After: after[id], ModelTier: spec.ModelTier})
		draft.Tools = append(draft.Tools, spec.Tools...)
	}
	kept, err := requireGranted(draft.Tools, grants)
	if err != nil {
		return Draft{}, err
	}
	draft.Tools = kept
	return draft, nil
}

func requireGranted(names, grants []string) ([]string, error) {
	var out []string
	for _, name := range names {
		name = strings.TrimSpace(name)
		if name == "" {
			continue
		}
		if !contains(grants, name) {
			return nil, fmt.Errorf("the steward may not grant tool %q", name)
		}
		if !contains(out, name) {
			out = append(out, name)
		}
	}
	return out, nil
}

func refuseWidenedPower(parsed map[string]any) error {
	for _, key := range []string{"authorities", "permissions", "allowed_actions"} {
		for _, name := range stringSlice(parsed[key]) {
			switch strings.ToLower(strings.TrimSpace(name)) {
			case "act", "decide", "policy", "owner", "execute":
				return fmt.Errorf("the steward may not grant %s", name)
			}
		}
	}
	if raw, ok := parsed["authorities"].(map[string]any); ok && len(raw) > 0 {
		return fmt.Errorf("the steward may not grant authorities")
	}
	return nil
}

func honorAgentLimits(spec model.SpecialistTemplate) error {
	switch strings.ToLower(strings.TrimSpace(spec.ModelTier)) {
	case "", "worker", "steward", "arbiter", "critic":
		return nil
	default:
		return fmt.Errorf("model tier %q is not allowed", spec.ModelTier)
	}
}

func boundedToolSteps(value any) int {
	n := 0
	switch v := value.(type) {
	case float64:
		n = int(v)
	case int:
		n = v
	}
	if n <= 0 {
		return 0
	}
	if n > 15 {
		return 15
	}
	return n
}

func datasetBrief(in BuildSwarmInput) []map[string]any {
	tables := in.Datasets
	if len(tables) == 0 && len(in.Records) > 0 {
		tables = map[string][]map[string]any{"records": in.Records}
	}
	var out []map[string]any
	for name, rows := range tables {
		cols := map[string]bool{}
		for _, row := range rows {
			for key := range row {
				cols[key] = true
			}
		}
		var names []string
		for key := range cols {
			names = append(names, key)
		}
		sort.Strings(names)
		out = append(out, map[string]any{"name": name, "columns": names, "rows": len(rows)})
	}
	sort.Slice(out, func(i, j int) bool { return fmt.Sprint(out[i]["name"]) < fmt.Sprint(out[j]["name"]) })
	return out
}

func draftDoc(draft Draft) map[string]any {
	agents := []map[string]any{}
	for _, agent := range draft.Agents {
		agents = append(agents, map[string]any{"id": agent.ID, "role": agent.Role, "prompt": agent.Prompt, "tools": agent.Tools, "after": append([]string{}, agent.After...)})
	}
	out := map[string]any{"id": draft.ID, "case_definition": draft.CaseDefinition, "skill": draft.Skill, "tools": draft.Tools, "agents": agents}
	if len(draft.Detectors) > 0 {
		out["detectors"] = draft.Detectors
	}
	return out
}

const maxStewardDetectorIDLen = 55

func sanitizeDetectorID(raw string) string {
	raw = strings.ToLower(strings.TrimSpace(raw))
	var b strings.Builder
	prevSep := false
	for i := 0; i < len(raw); i++ {
		c := raw[i]
		alnum := (c >= 'a' && c <= 'z') || (c >= '0' && c <= '9')
		if alnum {
			b.WriteByte(c)
			prevSep = false
		} else if (c == '_' || c == '-' || c == ' ' || c == '.') && b.Len() > 0 && !prevSep {
			b.WriteByte('_')
			prevSep = true
		}
		if b.Len() >= maxStewardDetectorIDLen {
			break
		}
	}
	return strings.Trim(b.String(), "_-")
}

func parseDraftDetectors(raw any) []model.PatternDetector {
	var maps []map[string]any
	switch typed := raw.(type) {
	case []map[string]any:
		maps = typed
	default:
		for _, item := range anySlice(raw) {
			if m, ok := item.(map[string]any); ok {
				maps = append(maps, m)
			}
		}
	}
	if len(maps) == 0 {
		return nil
	}
	seenIDs := map[string]int{}
	out := make([]model.PatternDetector, 0, len(maps))
	for i, m := range maps {
		kind := strings.ToLower(strings.TrimSpace(asString(m["kind"])))
		mech := strings.TrimSpace(asString(m["mechanism"]))
		code := strings.TrimSpace(asString(m["code"]))
		if (kind != "sql" && kind != "starlark") || mech == "" || code == "" {
			continue
		}
		baseID := sanitizeDetectorID(first(asString(m["id"]), mech))
		if baseID == "" {
			baseID = fmt.Sprintf("detector_%d", i+1)
		}
		id := baseID
		if n := seenIDs[baseID]; n > 0 {
			suffix := fmt.Sprintf("_%d", n+1)
			trim := baseID
			if len(trim)+len(suffix) > maxStewardDetectorIDLen {
				trim = strings.TrimRight(trim[:maxStewardDetectorIDLen-len(suffix)], "_-")
			}
			id = trim + suffix
		}
		seenIDs[baseID]++
		out = append(out, model.PatternDetector{
			ID:        id,
			Kind:      kind,
			Mechanism: mech,
			Code:      code,
			Metric:    strings.TrimSpace(asString(m["metric"])),
			GroupBy:   stringSlice(m["group_by"]),
			Author:    "steward",
		})
	}
	return out
}

// judge says whether the result is good enough to rely on. The agents are kept
// either way: they start in practice mode, and corrections improve them. It
// returns why the goal is not met, or nothing.
func (r *run) judge() string {
	result := r.build.Single
	if r.build.TeamKept && r.build.Team != nil {
		result = r.build.Team
	}
	if result == nil {
		return ""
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
	r.build.GoalMet = &met
	return why
}

// beatSameAsToday scores repeating today's value on the held-back numeric cases
// and says why the design does not beat it. An empty reason means it does, or
// that no case had a prior value to repeat.
func (r *run) beatSameAsToday(result model.SwarmScore) string {
	d := model.Domain{AnswerFields: r.fields}
	if r.best != nil {
		d.AnswerFields = r.best.AnswerFields
		d.Scoring = r.best.Scoring
	}
	heldOut := r.casesForFinalTest()
	baseline, compared := ScoreSameAsToday(d, heldOut)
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
	skill := SkillOver(designRate, baseRate)
	r.build.Baseline = &baseline
	r.build.DesignRate, r.build.BaselineRate, r.build.Skill, r.build.MinSkill = &designRate, &baseRate, &skill, &minSkill
	if skill+1e-12 >= minSkill {
		return ""
	}
	return fmt.Sprintf("repeating today's value is %.0f%% close and the design is %.0f%% close, so the skill over that baseline is %.0f%% and the goal needs %.0f%%", math.Floor(100*baseRate), math.Floor(100*designRate), math.Floor(100*skill), 100*minSkill)
}

// commonAnswer is the most frequent answer in practice, and how many held-back
// cases it would get right. Answers with named fields have none.
func commonAnswer(practice, heldOut []Case) (string, int) {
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
