package engine_test

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/idristarwala/agent-factory/internal/engine"
	"github.com/idristarwala/agent-factory/internal/model"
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
	if stopped.Resume == nil {
		t.Fatal("stopped build saved no progress to resume")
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
