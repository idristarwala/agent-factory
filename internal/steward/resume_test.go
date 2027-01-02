package steward

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/idristarwala/agent-factory/internal/model"
)

var errRenew = errString("database busy")

type errString string

func (e errString) Error() string { return string(e) }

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
	now := time.Date(2027, 1, 1, 0, 0, 30, 0, time.UTC)
	if !leaseUnexpired(now.Add(5*time.Second).Format(time.RFC3339), now) {
		t.Fatal("an unexpired lease should still look live")
	}
	if leaseUnexpired(now.Add(-time.Second).Format(time.RFC3339), now) {
		t.Fatal("an expired lease should not look live")
	}
	if leaseUnexpired("", now) {
		t.Fatal("a lease with no expiry should not look live")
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
	if err := host.Save("swarm_build_lease", build.ID, buildLease{Token: "live", ExpiresAt: host.Now().Add(buildLeaseTTL).Format(time.RFC3339)}); err != nil {
		t.Fatal(err)
	}
	if _, err := b.ResumeSwarmBuild(context.Background(), build.ID, "local", ResumeOptions{SpendingLimit: 10}); err == nil || !strings.Contains(err.Error(), "still running") {
		t.Fatalf("live build: %v", err)
	}
	// A crash leaves the owner token behind. Resume waits only until expires_at.
	if err := host.Save("swarm_build_lease", build.ID, buildLease{Token: "crashed", ExpiresAt: "2020-01-01T00:00:00Z"}); err != nil {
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

func TestHeartbeatKeepsTryingAfterARenewError(t *testing.T) {
	host := newFakeHost(&scriptedSteward{designs: []string{fakeDesign}})
	held, err := host.ClaimBuildLease("build_beat", "owner", buildLeaseTTL)
	if err != nil || !held {
		t.Fatalf("claim %v %v", held, err)
	}
	host.renewErr = errRenew
	r := &run{host: host, build: model.SwarmBuild{ID: "build_beat"}}
	stop := make(chan struct{})
	done := make(chan struct{})
	go func() {
		r.beatLease(stop, "owner")
		close(done)
	}()
	time.Sleep(2500 * time.Millisecond)
	select {
	case <-done:
		t.Fatal("a renew error stopped the heartbeat")
	default:
	}
	host.mu.Lock()
	host.renewErr = nil
	host.mu.Unlock()
	time.Sleep(2500 * time.Millisecond)
	close(stop)
	<-done
	host.mu.Lock()
	saved := host.leaseLocked("build_beat")
	host.mu.Unlock()
	if saved.Token != "owner" || !leaseUnexpired(saved.ExpiresAt, host.Now()) {
		t.Fatalf("the lease was not renewed after the database recovered: %+v", saved)
	}
}

func TestLostLeaseCancelsTheBuild(t *testing.T) {
	host := newFakeHost(&scriptedSteward{designs: []string{fakeDesign}})
	if _, err := host.ClaimBuildLease("build_lost", "owner", buildLeaseTTL); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	r := &run{host: host, build: model.SwarmBuild{ID: "build_lost"}, leaseCancel: cancel}
	if err := host.Save("swarm_build_lease", "build_lost", buildLease{Token: "other", ExpiresAt: host.Now().Add(buildLeaseTTL).Format(time.RFC3339)}); err != nil {
		t.Fatal(err)
	}
	stop := make(chan struct{})
	done := make(chan struct{})
	go func() {
		r.beatLease(stop, "owner")
		close(done)
	}()
	select {
	case <-ctx.Done():
	case <-time.After(4 * time.Second):
		close(stop)
		t.Fatal("losing the lease did not cancel the build")
	}
	<-done
}

func TestAResumedBuildKeepsItsSplit(t *testing.T) {
	host := newFakeHost(&scriptedSteward{designs: []string{fakeDesign}})
	b := New(host)
	var cases []Case
	for i := range 36 {
		cases = append(cases, Case{
			ID: fmt.Sprint("c", i), Input: map[string]any{"weight": i}, Expected: []string{"small", "large"}[i%2],
			Metadata: map[string]any{"store": fmt.Sprint("s", i%6), "sold_on": fmt.Sprintf("2026-02-%02d", i%28+1)},
		})
	}
	in := BuildSwarmInput{Goal: "Sort parcels", Cases: cases, ActorID: "local", SpendingLimit: 5, TimeField: "sold_on", SplitBy: "store"}
	first, err := b.prepareBuild(in)
	if err != nil || len(first.aside) == 0 {
		t.Fatalf("%d set aside, err %v", len(first.aside), err)
	}
	if err := host.Save("swarm_build", first.build.ID, first.build); err != nil {
		t.Fatal(err)
	}
	first.saveCheckpoint()
	again := func() *run {
		t.Helper()
		run, err := b.prepareResume(first.build.ID, "local", ResumeOptions{SpendingLimit: 10})
		if err != nil {
			t.Fatal(err)
		}
		return run
	}
	check := func(name string, got *run) {
		t.Helper()
		ids := func(list []Case) (out []string) {
			for _, c := range list {
				out = append(out, c.ID)
			}
			return out
		}
		for side, pair := range map[string][2][]Case{"practice": {first.practice, got.practice}, "held out": {first.heldOut, got.heldOut}, "aside": {first.aside, got.aside}} {
			if !slices.Equal(ids(pair[0]), ids(pair[1])) {
				t.Errorf("%s: %s was %v, now %v", name, side, ids(pair[0]), ids(pair[1]))
			}
		}
		if !slices.Equal(first.unseen, got.unseen) {
			t.Errorf("%s: unseen was %v, now %v", name, first.unseen, got.unseen)
		}
	}
	check("saved split", again())
	// A checkpoint without a split works it out by the same rule.
	if err := host.Save("swarm_build_resume", first.build.ID, buildCheckpoint{Input: first.in}); err != nil {
		t.Fatal(err)
	}
	check("no saved split", again())
}

// slowRenewHost holds every renewal until the test lets it go.
type slowRenewHost struct {
	*fakeHost
	started, finish chan struct{}
}

func (h slowRenewHost) RenewBuildLease(id, token string, ttl time.Duration) (bool, error) {
	close(h.started)
	<-h.finish
	return h.fakeHost.RenewBuildLease(id, token, ttl)
}

func TestReleasingABuildWaitsForItsRenewal(t *testing.T) {
	h := slowRenewHost{fakeHost: newFakeHost(nil), started: make(chan struct{}), finish: make(chan struct{})}
	r := &run{host: h, build: model.SwarmBuild{ID: "build-slow-renewal"}}
	if err := r.claimBuild(); err != nil {
		t.Fatal(err)
	}
	<-h.started
	released := make(chan struct{})
	go func() {
		r.releaseBuild()
		close(released)
	}()
	select {
	case <-released:
		t.Fatal("the build was released while a renewal was still running")
	case <-time.After(100 * time.Millisecond):
	}
	close(h.finish)
	<-released
	if lease := h.leaseLocked(r.build.ID); lease.Token != "" {
		t.Fatalf("the lease is still held: %+v", lease)
	}
}
