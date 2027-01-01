package steward

import (
	"context"
	"os"
	"sync"
	"syscall"
	"time"

	"github.com/idristarwala/agent-factory/internal/ids"
	"github.com/idristarwala/agent-factory/internal/model"
)

// liveBuilds holds the claim of a build running in this process.
var liveBuilds sync.Map

// buildCheckpoint is the private progress a stopped build keeps.
// It is stored apart from the public build record.
type buildCheckpoint struct {
	Done         bool                `json:"done,omitempty"`
	RulesRead    bool                `json:"rules_read,omitempty"`
	DesignDone   bool                `json:"design_done,omitempty"`
	Input        BuildSwarmInput     `json:"input"`
	Practice     []Case              `json:"practice,omitempty"`
	HeldOut      []Case              `json:"held_out,omitempty"`
	Trial        []Case              `json:"trial,omitempty"`
	Unseen       []int               `json:"unseen,omitempty"`
	BestDraft    *Draft              `json:"best_draft,omitempty"`
	BestShown    *model.SwarmScore   `json:"best_shown,omitempty"`
	BestUnseen   *model.SwarmScore   `json:"best_unseen,omitempty"`
	Feedback     map[string]any      `json:"feedback,omitempty"`
	Rules        []model.Lesson      `json:"rules,omitempty"`
	Waiting      []model.Lesson      `json:"waiting,omitempty"`
	Checks       []model.AnswerCheck `json:"checks,omitempty"`
	Asked        map[string]bool     `json:"asked,omitempty"`
	Skipped      map[string]bool     `json:"skipped,omitempty"`
	Compared     map[string]bool     `json:"compared,omitempty"`
	Contradicted int                 `json:"contradicted,omitempty"`
	CaseUSD      float64             `json:"case_usd,omitempty"`
	SpentUSD     float64             `json:"spent_usd,omitempty"`
	ChargedUSD   float64             `json:"charged_usd,omitempty"`
	NextRound    int                 `json:"next_round,omitempty"`
}

type buildLease struct {
	PID       int    `json:"pid"`
	Token     string `json:"token"`
	UpdatedAt string `json:"updated_at"`
}

// ResumeOptions are the flags a resumed build may still change.
type ResumeOptions struct {
	SpendingLimit float64
	MaxTokens     int
	Answers       map[string]string
}

// ResumeSwarmBuild continues a build that stopped before its final test.
// The new spending limit must be higher than what the build already spent,
// and that prior spend counts toward the new limit.
func (b *Builder) ResumeSwarmBuild(ctx context.Context, id, actorID string, opt ResumeOptions) (model.SwarmBuild, error) {
	run, err := b.prepareResume(id, actorID, opt)
	if err != nil {
		return model.SwarmBuild{}, err
	}
	return run.finish(ctx, run.create)
}

func (b *Builder) prepareResume(id, actorID string, opt ResumeOptions) (*run, error) {
	if err := b.host.RequireBuilder(actorID, "BuildSwarm"); err != nil {
		return nil, err
	}
	raw, err := b.host.Get("swarm_build", id)
	if err != nil {
		return nil, err
	}
	if raw == nil {
		return nil, b.host.Refuse("BuildSwarm", "unknown build "+id)
	}
	build, err := decode[model.SwarmBuild](raw)
	if err != nil {
		return nil, err
	}
	if build.Kind != "" && build.Kind != "build" {
		return nil, b.host.Refuse("BuildSwarm", "only a build can be resumed")
	}
	if build.Status == model.SwarmBuildReady && build.Single != nil {
		return nil, b.host.Refuse("BuildSwarm", "build "+id+" already finished")
	}
	if b.buildIsLive(id) {
		return nil, b.host.Refuse("BuildSwarm", "build "+id+" is still running")
	}
	checkpoint, err := b.loadCheckpoint(id)
	if err != nil {
		return nil, err
	}
	if checkpoint == nil || checkpoint.Done {
		return nil, b.host.Refuse("BuildSwarm", "build "+id+" has no saved progress to resume")
	}
	spent := build.CostUSD
	if checkpoint.SpentUSD > spent {
		spent = checkpoint.SpentUSD
	}
	if opt.SpendingLimit <= spent {
		return nil, b.host.Refuse("BuildSwarm", "the new spending limit must be higher than what this build already spent")
	}
	if err := CheckBuildSpendingLimit(opt.SpendingLimit); err != nil {
		return nil, b.host.Refuse("BuildSwarm", err.Error())
	}
	in := checkpoint.Input
	in.ActorID = actorID
	in.SpendingLimit = opt.SpendingLimit
	in.UnlimitedSpending = false
	if opt.MaxTokens > 0 {
		in.MaxTokens = opt.MaxTokens
	}
	if len(opt.Answers) > 0 {
		in.Answers = opt.Answers
	}
	if build.DomainID != "" {
		in.DomainID = build.DomainID
	}
	in, err = buildDefaults(in)
	if err != nil {
		return nil, b.host.Refuse("BuildSwarm", err.Error())
	}
	answers, fields, err := AnswerShape(in.Cases)
	if err != nil {
		return nil, b.host.Refuse("BuildSwarm", err.Error())
	}
	practice, heldOut := checkpoint.Practice, checkpoint.HeldOut
	if len(practice) == 0 && len(heldOut) == 0 {
		practice, heldOut = splitPastCases(in.Cases)
	}
	steward := b.host.StewardProvider()
	if steward.Name() == "offline" {
		return nil, b.host.Refuse("BuildSwarm", "the steward needs a model; connect a provider first")
	}
	build.Rounds = finishedRounds(build.Rounds)
	if unansweredBest(checkpoint) {
		// A practice score with mostly missing answers is not a finished design.
		checkpoint.DesignDone = false
		checkpoint.BestDraft = nil
		checkpoint.BestShown = nil
		checkpoint.BestUnseen = nil
	}
	build.Status = model.SwarmBuildRunning
	build.Reason = ""
	build.Step = ""
	build.FinishedAt = ""
	build.SpendingLimit = opt.SpendingLimit
	build.Single, build.Team = nil, nil
	build.CanResume = true
	run := &run{
		host: b.host, steward: steward, in: in, practice: practice, heldOut: heldOut,
		unseen: checkpoint.Unseen, maySpend: in.limitUSD(), answers: answers, fields: fields,
		build: build, trial: checkpoint.Trial, caseUSD: checkpoint.CaseUSD, feedback: checkpoint.Feedback,
		priorSpent: spent, charged: checkpoint.ChargedUSD, resuming: true,
		nextRound: nextDesignRound(build.Rounds), rulesRead: checkpoint.RulesRead, designDone: checkpoint.DesignDone,
		rules: checkpoint.Rules, waiting: checkpoint.Waiting, checks: checkpoint.Checks,
		asked: checkpoint.Asked, skipped: checkpoint.Skipped, compared: checkpoint.Compared,
		contradicted: checkpoint.Contradicted,
	}
	if run.unseen == nil {
		run.unseen = HideCases(practice, nil, 0)
	}
	if checkpoint.BestDraft != nil {
		def, err := b.host.StewardDomain(in, *checkpoint.BestDraft, answers, fields)
		if err != nil {
			return nil, err
		}
		run.best, run.bestDraft = def, *checkpoint.BestDraft
		if checkpoint.BestShown != nil {
			run.bestScore.shown = *checkpoint.BestShown
		}
		if checkpoint.BestUnseen != nil {
			run.bestScore.unseen = *checkpoint.BestUnseen
		}
	}
	if build.DomainID != "" {
		if d, err := b.host.GetDomain(build.DomainID); err == nil {
			d.SpendingLimit = opt.SpendingLimit
			d.UnlimitedSpending = false
			if err := b.host.Save("domain", d.ID, d); err != nil {
				return nil, err
			}
		}
	}
	return run, nil
}

func (r *run) saveCheckpoint() {
	if r == nil || r.build.Kind == "improve" || r.build.ID == "" {
		return
	}
	done := r.build.Status == model.SwarmBuildReady && r.build.Single != nil
	checkpoint := buildCheckpoint{
		Done: done, RulesRead: r.rulesRead, DesignDone: r.designDone,
		Input: r.in, Practice: r.practice, HeldOut: r.heldOut, Trial: r.trial,
		Unseen: append([]int{}, r.unseen...), Feedback: r.feedback,
		Rules: r.rules, Waiting: r.waiting, Checks: r.checks,
		Asked: r.asked, Skipped: r.skipped, Compared: r.compared, Contradicted: r.contradicted,
		CaseUSD: r.caseUSD, NextRound: r.nextRound, ChargedUSD: r.charged,
	}
	if r.budget != nil {
		checkpoint.SpentUSD = r.budget.Total()
	} else {
		checkpoint.SpentUSD = r.build.CostUSD
	}
	if r.best != nil {
		draft := r.bestDraft
		checkpoint.BestDraft = &draft
		shown, unseen := r.bestScore.shown, r.bestScore.unseen
		checkpoint.BestShown, checkpoint.BestUnseen = &shown, &unseen
	}
	if done {
		checkpoint = buildCheckpoint{Done: true, ChargedUSD: r.charged, SpentUSD: checkpoint.SpentUSD}
	}
	_ = r.host.Save("swarm_build_resume", r.build.ID, checkpoint)
	r.build.CanResume = !done
}

func (b *Builder) loadCheckpoint(id string) (*buildCheckpoint, error) {
	raw, err := b.host.Get("swarm_build_resume", id)
	if err != nil || raw == nil {
		return nil, err
	}
	checkpoint, err := decode[buildCheckpoint](raw)
	if err != nil {
		return nil, err
	}
	return &checkpoint, nil
}

func (b *Builder) withResumeFlag(build model.SwarmBuild) model.SwarmBuild {
	checkpoint, err := b.loadCheckpoint(build.ID)
	build.CanResume = err == nil && checkpoint != nil && !checkpoint.Done && !(build.Status == model.SwarmBuildReady && build.Single != nil)
	return build
}

func (r *run) claimBuild() error {
	if r.build.ID == "" {
		return nil
	}
	if _, running := liveBuilds.Load(r.build.ID); running || r.hostBuildLive() {
		return r.host.Refuse("BuildSwarm", "build "+r.build.ID+" is still running")
	}
	token := ids.New("lease")
	if _, loaded := liveBuilds.LoadOrStore(r.build.ID, token); loaded {
		return r.host.Refuse("BuildSwarm", "build "+r.build.ID+" is still running")
	}
	lease := buildLease{PID: os.Getpid(), Token: token, UpdatedAt: r.host.NowISO()}
	if err := r.host.Save("swarm_build_lease", r.build.ID, lease); err != nil {
		liveBuilds.Delete(r.build.ID)
		return err
	}
	raw, err := r.host.Get("swarm_build_lease", r.build.ID)
	if err != nil {
		liveBuilds.Delete(r.build.ID)
		return err
	}
	saved, err := decode[buildLease](raw)
	if err != nil {
		return err
	}
	if saved.Token != token {
		liveBuilds.Delete(r.build.ID)
		return r.host.Refuse("BuildSwarm", "build "+r.build.ID+" is still running")
	}
	stop := make(chan struct{})
	r.leaseMu.Lock()
	r.leaseToken = token
	r.leaseStop = stop
	r.leaseMu.Unlock()
	go r.beatLease(stop, token)
	return nil
}

func (r *run) beatLease(stop <-chan struct{}, token string) {
	tick := time.NewTicker(2 * time.Second)
	defer tick.Stop()
	for {
		select {
		case <-stop:
			return
		case <-tick.C:
			_ = r.host.Save("swarm_build_lease", r.build.ID, buildLease{PID: os.Getpid(), Token: token, UpdatedAt: r.host.NowISO()})
		}
	}
}

func (r *run) releaseBuild() {
	r.leaseMu.Lock()
	stop := r.leaseStop
	token := r.leaseToken
	r.leaseStop = nil
	r.leaseToken = ""
	r.leaseMu.Unlock()
	if stop != nil {
		close(stop)
	}
	if r.build.ID == "" || token == "" {
		return
	}
	raw, err := r.host.Get("swarm_build_lease", r.build.ID)
	if err != nil || raw == nil {
		liveBuilds.Delete(r.build.ID)
		return
	}
	saved, err := decode[buildLease](raw)
	if err != nil || saved.Token != token {
		return
	}
	_ = r.host.Save("swarm_build_lease", r.build.ID, buildLease{})
	liveBuilds.Delete(r.build.ID)
}

func (r *run) hostBuildLive() bool {
	return (&Builder{host: r.host}).buildIsLive(r.build.ID)
}

func (b *Builder) buildIsLive(id string) bool {
	raw, err := b.host.Get("swarm_build_lease", id)
	if err != nil || raw == nil {
		return false
	}
	lease, err := decode[buildLease](raw)
	if err != nil || lease.PID <= 0 || lease.Token == "" {
		return false
	}
	return pidAlive(lease.PID)
}

func pidAlive(pid int) bool {
	proc, err := os.FindProcess(pid)
	if err != nil {
		return false
	}
	return proc.Signal(syscall.Signal(0)) == nil
}

func finishedRounds(rounds []model.SwarmBuildRound) []model.SwarmBuildRound {
	out := make([]model.SwarmBuildRound, 0, len(rounds))
	for _, round := range rounds {
		if round.Practice == nil || answered(round.Practice) != nil {
			continue
		}
		out = append(out, round)
	}
	return out
}

func nextDesignRound(rounds []model.SwarmBuildRound) int {
	next := 1
	for _, round := range rounds {
		if round.Practice != nil && answered(round.Practice) == nil && round.Round >= next {
			next = round.Round + 1
		}
	}
	return next
}

func unansweredBest(checkpoint *buildCheckpoint) bool {
	if checkpoint == nil {
		return false
	}
	return answered(checkpoint.BestShown) != nil || answered(checkpoint.BestUnseen) != nil
}
