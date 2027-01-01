package steward

import (
	"context"
	"encoding/json"
	"os"
	"strings"
	"testing"

	"github.com/idristarwala/agent-factory/internal/model"
)

func TestResumeHelpers(t *testing.T) {
	rounds := []model.SwarmBuildRound{
		{Round: 1, Practice: &model.SwarmScore{Total: 4, Correct: 3}},
		{Round: 2, Practice: &model.SwarmScore{Total: 4, Correct: 1, Errors: 3}, Error: "no answer"},
		{Round: 3, Error: "stopped"},
	}
	kept := finishedRounds(rounds)
	if len(kept) != 1 || kept[0].Round != 1 {
		t.Fatalf("finished rounds %+v", kept)
	}
	if nextDesignRound(rounds) != 2 {
		t.Fatalf("next round %d", nextDesignRound(rounds))
	}
	if !pidAlive(os.Getpid()) {
		t.Fatal("this process should look alive")
	}
	if pidAlive(1 << 30) {
		t.Fatal("a missing process should not look alive")
	}
}

func TestResumeContinuesASavedBuild(t *testing.T) {
	host := newFakeHost(&scriptedSteward{designs: []string{fakeDesign}})
	b := New(host)
	cases := parcels()
	practice, heldOut := splitPastCases(cases)
	var draft Draft
	if err := json.Unmarshal([]byte(fakeDesign), &draft); err != nil {
		t.Fatal(err)
	}
	build := model.SwarmBuild{
		ID: "build_resume", Kind: "build", Goal: "Sort parcels", Status: model.SwarmBuildReady,
		Rounds:  []model.SwarmBuildRound{{Round: 1, Practice: &model.SwarmScore{Total: len(practice), Correct: len(practice)}}},
		CostUSD: 1, SpendingLimit: 5, CreatedAt: host.NowISO(),
	}
	if err := host.Save("swarm_build", build.ID, build); err != nil {
		t.Fatal(err)
	}
	checkpoint := buildCheckpoint{
		RulesRead: true, DesignDone: true,
		Input:    BuildSwarmInput{Goal: "Sort parcels", Cases: cases, ActorID: "local", SpendingLimit: 5, MaxRounds: 1},
		Practice: practice, HeldOut: heldOut, BestDraft: &draft, SpentUSD: 1,
		BestShown: &model.SwarmScore{Total: len(practice), Correct: len(practice)},
	}
	if err := host.Save("swarm_build_resume", build.ID, checkpoint); err != nil {
		t.Fatal(err)
	}
	got, err := b.GetSwarmBuild(build.ID)
	if err != nil || !got.CanResume {
		t.Fatalf("can resume %+v err %v", got, err)
	}
	if _, err := b.ResumeSwarmBuild(context.Background(), build.ID, "local", ResumeOptions{SpendingLimit: 1}); err == nil || !strings.Contains(err.Error(), "higher") {
		t.Fatalf("same limit: %v", err)
	}
	if err := host.Save("swarm_build_lease", build.ID, buildLease{PID: os.Getpid(), Token: "live", UpdatedAt: host.NowISO()}); err != nil {
		t.Fatal(err)
	}
	if _, err := b.ResumeSwarmBuild(context.Background(), build.ID, "local", ResumeOptions{SpendingLimit: 10}); err == nil || !strings.Contains(err.Error(), "still running") {
		t.Fatalf("live build: %v", err)
	}
	if err := host.Save("swarm_build_lease", build.ID, buildLease{}); err != nil {
		t.Fatal(err)
	}
	resumed, err := b.ResumeSwarmBuild(context.Background(), build.ID, "local", ResumeOptions{SpendingLimit: 10})
	if err != nil {
		t.Fatal(err)
	}
	if resumed.Status != model.SwarmBuildReady || resumed.Single == nil || resumed.DomainID == "" {
		t.Fatalf("%s %s domain %s", resumed.Status, resumed.Reason, resumed.DomainID)
	}
	if resumed.CostUSD < 1 {
		t.Fatalf("prior spend was dropped: %v", resumed.CostUSD)
	}
	if _, err := b.ResumeSwarmBuild(context.Background(), "missing", "local", ResumeOptions{SpendingLimit: 10}); err == nil {
		t.Fatal("missing build resumed")
	}
	if _, err := b.ResumeSwarmBuild(context.Background(), resumed.ID, "local", ResumeOptions{SpendingLimit: 20}); err == nil || !strings.Contains(err.Error(), "finished") {
		t.Fatalf("finished build: %v", err)
	}
}
