package engine_test

import (
	"context"
	"encoding/json"
	"math"
	"strings"
	"testing"
	"time"

	"github.com/idristarwala/agent-factory/internal/engine"
	"github.com/idristarwala/agent-factory/internal/model"
	"github.com/idristarwala/agent-factory/internal/providers"
)

func TestResumeContinuesAStoppedBuildWithoutRepeatingFinishedRounds(t *testing.T) {
	m := &swarmModel{designs: []string{goodDesign, goodDesign}, soloLimit: 90, teamLimit: 50, slow: 40 * time.Millisecond}
	f := stewardFactory(t, m)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan model.SwarmBuild, 1)
	go func() {
		build, err := f.BuildSwarm(ctx, engine.BuildSwarmInput{Goal: "Sort parcels", Cases: parcels(t), MaxRounds: 2, SpendingLimit: 20})
		if err != nil {
			t.Errorf("build: %v", err)
		}
		done <- build
	}()
	deadline := time.Now().Add(30 * time.Second)
	var stopped model.SwarmBuild
	for time.Now().Before(deadline) {
		builds, err := f.ListSwarmBuilds("")
		if err != nil {
			t.Fatal(err)
		}
		if len(builds) > 0 {
			for _, round := range builds[0].Rounds {
				if round.Practice != nil {
					cancel()
					stopped = <-done
					goto stoppedReady
				}
			}
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatal("the first round never finished")
stoppedReady:
	if len(stopped.Rounds) == 0 || stopped.Rounds[0].Practice == nil {
		t.Fatalf("stopped build has no finished round: %+v", stopped.Rounds)
	}
	if !stopped.CanResume {
		t.Fatal("stopped build saved no progress to resume")
	}
	raw, err := json.Marshal(stopped)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(raw), `"resume"`) || strings.Contains(string(raw), `"held_out":`) {
		t.Fatalf("public build record exposed saved cases: %s", raw)
	}
	first := *stopped.Rounds[0].Practice
	spent := stopped.CostUSD
	designsBefore := len(m.briefs)
	if _, err := f.ResumeSwarmBuild(context.Background(), stopped.ID, "local", spent); err == nil || !strings.Contains(err.Error(), "higher") {
		t.Fatalf("resume with the same limit: %v", err)
	}
	resumed, err := f.ResumeSwarmBuild(context.Background(), stopped.ID, "local", spent+20)
	if err != nil {
		t.Fatal(err)
	}
	if len(resumed.Rounds) == 0 || resumed.Rounds[0].Practice == nil {
		t.Fatalf("resume lost the finished round: %+v", resumed.Rounds)
	}
	if resumed.Rounds[0].Round != 1 || resumed.Rounds[0].Practice.Correct != first.Correct || resumed.Rounds[0].Practice.Total != first.Total {
		t.Fatalf("finished round changed: before %+v after %+v", first, resumed.Rounds[0].Practice)
	}
	ones := 0
	for _, round := range resumed.Rounds {
		if round.Round == 1 {
			ones++
		}
	}
	if ones != 1 {
		t.Fatalf("round 1 was repeated: %+v", resumed.Rounds)
	}
	if resumed.CostUSD+1e-9 < spent {
		t.Fatalf("resume dropped prior spend: before %v after %v", spent, resumed.CostUSD)
	}
	if resumed.SpendingLimit != spent+20 {
		t.Fatalf("limit %v", resumed.SpendingLimit)
	}
	// The resumed run may design the unfinished round, but it must not pay for round 1 again.
	if len(m.briefs) < designsBefore {
		t.Fatalf("design calls went backwards")
	}
	if resumed.CostUSD <= spent+1e-9 {
		t.Fatalf("resume did not continue spending: before %v after %v (%s)", spent, resumed.CostUSD, resumed.Reason)
	}
	if resumed.Status != model.SwarmBuildReady && resumed.Status != model.SwarmBuildFailed {
		t.Fatalf("resume left status %s: %s", resumed.Status, resumed.Reason)
	}
	t.Logf("stopped %s spent %v rounds %d; resumed %s spent %v rounds %d designs %d->%d: %s", stopped.Status, spent, len(stopped.Rounds), resumed.Status, resumed.CostUSD, len(resumed.Rounds), designsBefore, len(m.briefs), resumed.Reason)
}

func waitForBuild(t *testing.T, f *engine.Factory, match func(model.SwarmBuild) bool) model.SwarmBuild {
	t.Helper()
	deadline := time.Now().Add(30 * time.Second)
	for time.Now().Before(deadline) {
		builds, err := f.ListSwarmBuilds("")
		if err != nil {
			t.Fatal(err)
		}
		if len(builds) > 0 && match(builds[0]) {
			return builds[0]
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatal("the build never reached the expected step")
	return model.SwarmBuild{}
}

func parcelDomains(t *testing.T, f *engine.Factory) int {
	t.Helper()
	rows, err := f.ListDomains()
	if err != nil {
		t.Fatal(err)
	}
	n := 0
	for _, row := range rows {
		if strings.HasPrefix(row.ID, "sort-parcels") {
			n++
		}
	}
	return n
}

func TestResumeAfterTheFinalTestStartsDoesNotDesignAgain(t *testing.T) {
	answerSeen, answerHold := armHold()
	m := &swarmModel{designs: []string{goodDesign, goodDesign, goodDesign}, soloLimit: 50, teamLimit: 50, slow: 30 * time.Millisecond, answerSeen: answerSeen, answerHold: answerHold, holdAfterAnswers: 1 << 30}
	f := stewardFactory(t, m)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan model.SwarmBuild, 1)
	go func() {
		build, err := f.BuildSwarm(ctx, engine.BuildSwarmInput{Goal: "Sort parcels", DomainID: "sort-parcels", Cases: parcels(t), MaxRounds: 3, SpendingLimit: 20})
		if err != nil {
			t.Errorf("build: %v", err)
		}
		done <- build
	}()
	waitForBuild(t, f, func(build model.SwarmBuild) bool {
		return len(build.Rounds) > 0 && build.Rounds[0].Practice != nil
	})
	m.mu.Lock()
	m.holdAfterAnswers = m.answerCalls
	m.mu.Unlock()
	select {
	case <-answerSeen:
	case <-time.After(30 * time.Second):
		t.Fatal("the final test never started")
	}
	if _, err := f.ResumeSwarmBuild(context.Background(), waitForBuild(t, f, func(model.SwarmBuild) bool { return true }).ID, "local", 40); err == nil || !strings.Contains(err.Error(), "still running") {
		t.Fatalf("resume of a live build: %v", err)
	}
	cancel()
	close(answerHold)
	stopped := <-done
	designs := len(m.briefs)
	limit := stopped.CostUSD + 20
	for i := 0; i < 3; i++ {
		ctx, cancel := context.WithCancel(context.Background())
		done := make(chan model.SwarmBuild, 1)
		answerSeen, answerHold = armHold()
		m.mu.Lock()
		m.answerSeen, m.answerHold = answerSeen, answerHold
		m.holdAfterAnswers = 0
		m.answerCalls = 0
		m.mu.Unlock()
		go func(limit float64) {
			build, err := f.ResumeSwarmBuild(ctx, stopped.ID, "local", limit)
			if err != nil {
				t.Errorf("resume %d: %v", i+1, err)
			}
			done <- build
		}(limit)
		select {
		case <-answerSeen:
		case <-time.After(30 * time.Second):
			t.Fatal("the resumed final test never started")
		}
		cancel()
		close(answerHold)
		stopped = <-done
		limit = stopped.CostUSD + 20
		if len(m.briefs) != designs {
			t.Fatalf("resume %d designed again: %d -> %d", i+1, designs, len(m.briefs))
		}
		if parcelDomains(t, f) != 1 {
			t.Fatalf("resume %d left %d parcel domains", i+1, parcelDomains(t, f))
		}
		budget, err := f.BudgetSnapshot(stopped.DomainID)
		if err != nil {
			t.Fatal(err)
		}
		if math.Abs(budget["committed"]-stopped.CostUSD) > 1e-6 {
			t.Fatalf("resume %d charged %v for build cost %v", i+1, budget["committed"], stopped.CostUSD)
		}
	}
	finished, err := f.ResumeSwarmBuild(context.Background(), stopped.ID, "local", stopped.CostUSD+20)
	if err != nil {
		t.Fatal(err)
	}
	if len(m.briefs) != designs {
		t.Fatalf("the finishing resume designed again: %d -> %d", designs, len(m.briefs))
	}
	if finished.Status != model.SwarmBuildReady || finished.Single == nil {
		t.Fatalf("%s: %s", finished.Status, finished.Reason)
	}
	if parcelDomains(t, f) != 1 || finished.DomainID != "sort-parcels" {
		t.Fatalf("domains %d id %s", parcelDomains(t, f), finished.DomainID)
	}
	budget, err := f.BudgetSnapshot(finished.DomainID)
	if err != nil || math.Abs(budget["committed"]-finished.CostUSD) > 1e-6 {
		t.Fatalf("finished charge %v cost %v err %v", budget["committed"], finished.CostUSD, err)
	}
}

func TestResumeKeepsARoundSavedBeforeTheMistakeStudy(t *testing.T) {
	wrong := strings.Replace(goodDesign, "Parcels of 50 or more are big.", "Parcels are big from 80 up.", 1)
	studySeen, studyHold := armHold()
	m := &swarmModel{designs: []string{wrong, goodDesign}, soloLimit: 50, teamLimit: 50, studySeen: studySeen, studyHold: studyHold}
	f := stewardFactory(t, m)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan model.SwarmBuild, 1)
	go func() {
		build, err := f.BuildSwarm(ctx, engine.BuildSwarmInput{Goal: "Sort parcels", Cases: parcels(t), MaxRounds: 2, SpendingLimit: 20})
		if err != nil {
			t.Errorf("build: %v", err)
		}
		done <- build
	}()
	select {
	case <-studySeen:
	case <-time.After(30 * time.Second):
		t.Fatal("the mistake study never started")
	}
	cancel()
	close(studyHold)
	stopped := <-done
	if len(stopped.Rounds) == 0 || stopped.Rounds[0].Practice == nil {
		t.Fatalf("the scored round was not saved before the study: %+v", stopped.Rounds)
	}
	first := *stopped.Rounds[0].Practice
	designs := len(m.briefs)
	resumed, err := f.ResumeSwarmBuild(context.Background(), stopped.ID, "local", stopped.CostUSD+20)
	if err != nil {
		t.Fatal(err)
	}
	if len(resumed.Rounds) == 0 || resumed.Rounds[0].Practice == nil || resumed.Rounds[0].Practice.Correct != first.Correct || resumed.Rounds[0].Practice.Total != first.Total {
		t.Fatalf("resume lost the scored round: %+v", resumed.Rounds)
	}
	ones := 0
	for _, round := range resumed.Rounds {
		if round.Round == 1 {
			ones++
		}
	}
	if ones != 1 {
		t.Fatalf("round 1 was paid for again: %+v", resumed.Rounds)
	}
	if len(m.briefs) < designs {
		t.Fatal("design calls went backwards")
	}
}

func TestResumeRetriesAPracticeRoundThatGotNoAnswers(t *testing.T) {
	engine.AnswerWithoutWaiting(t)
	m := &swarmModel{designs: []string{goodDesign, goodDesign}, soloLimit: 50, teamLimit: 50, model: "test-model-resume-blank"}
	f := stewardFactory(t, m)
	m.mu.Lock()
	m.down = true
	m.mu.Unlock()
	stopped, err := f.BuildSwarm(context.Background(), engine.BuildSwarmInput{Goal: "Sort parcels", Cases: parcels(t), MaxRounds: 1, SpendingLimit: 20})
	if err != nil {
		t.Fatal(err)
	}
	if stopped.Status != model.SwarmBuildFailed || !strings.Contains(stopped.Reason, "gave no answer") {
		t.Fatalf("stopped %s: %s", stopped.Status, stopped.Reason)
	}
	if !stopped.CanResume {
		t.Fatal("a build that got no answers saved no progress to resume")
	}
	m.mu.Lock()
	m.down = false
	m.mu.Unlock()
	// The breaker doubles its wait after a failed trial, so a fixed sleep can
	// resume while the breaker is still open. Wait until a call is allowed.
	breaker := providers.DefaultBreaker("openai:test-model-resume-blank")
	deadline := time.Now().Add(30 * time.Second)
	for {
		stats := breaker.Stats()
		if stats.State == providers.BreakerClosed {
			break
		}
		if !stats.OpenedAt.IsZero() && time.Since(stats.OpenedAt) >= stats.Cooldown {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("breaker stayed open: %+v", stats)
		}
		time.Sleep(50 * time.Millisecond)
	}
	resumed, err := f.ResumeSwarmBuild(context.Background(), stopped.ID, "local", stopped.CostUSD+20)
	if err != nil {
		t.Fatal(err)
	}
	if resumed.Status != model.SwarmBuildReady || resumed.Single == nil {
		t.Fatalf("resume kept the blank practice score: %s %s", resumed.Status, resumed.Reason)
	}
	if resumed.ID != stopped.ID {
		t.Fatalf("resume started another build: %s", resumed.ID)
	}
}

func TestResumeKeepsSuppliedRulesAndCorrectedAnswers(t *testing.T) {
	checkSeen, checkHold := armHold()
	m := &swarmModel{
		designs: []string{goodDesign}, soloLimit: 50, teamLimit: 50, slow: 20 * time.Millisecond,
		check: sizeCheck, checkSeen: checkSeen, checkHold: checkHold,
		readRule: func(string) string {
			return reading("Parcels are big from 50 up.", "answers", "none")
		},
	}
	f := stewardFactory(t, m)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan model.SwarmBuild, 1)
	go func() {
		build, err := f.BuildSwarm(ctx, engine.BuildSwarmInput{
			Goal: "Sort parcels", Cases: mislabeled(t), Rules: []string{"Parcels are big from 50 up."},
			MaxRounds: 1, SpendingLimit: 20,
		})
		if err != nil {
			t.Errorf("build: %v", err)
		}
		done <- build
	}()
	select {
	case <-checkSeen:
	case <-time.After(30 * time.Second):
		t.Fatal("the answer check never started")
	}
	cancel()
	close(checkHold)
	stopped := <-done
	resumed, err := f.ResumeSwarmBuild(context.Background(), stopped.ID, "local", stopped.CostUSD+20)
	if err != nil {
		t.Fatal(err)
	}
	if resumed.Status != model.SwarmBuildReady {
		t.Fatalf("%s: %s", resumed.Status, resumed.Reason)
	}
	rules, err := f.ListRules(resumed.DomainID)
	if err != nil || len(rules) != 1 {
		t.Fatalf("rules %+v: %v", rules, err)
	}
	if len(resumed.AnswerChecks) == 0 {
		t.Fatal("resume lost the corrected past answers")
	}
}
