package steward

import (
	"context"
	"strings"
	"testing"

	"fmt"

	"github.com/idristarwala/agent-factory/internal/model"
	"github.com/idristarwala/agent-factory/internal/providers"
)

func TestBuildKeepsATeamThatBeatsOneAgent(t *testing.T) {
	host := newFakeHost(&scriptedSteward{designs: []string{fakeDesign}})
	build, err := New(host).BuildSwarm(context.Background(), BuildSwarmInput{Goal: "Sort parcels", Cases: parcels()})
	if err != nil {
		t.Fatal(err)
	}
	if build.Status != model.SwarmBuildReady || !build.TeamKept {
		t.Fatalf("status %s team %v reason %s", build.Status, build.TeamKept, build.Reason)
	}
	if build.DomainID == "" || build.HeldOutCases == 0 {
		t.Fatalf("build %+v", build)
	}
	listed, err := New(host).ListSwarmBuilds(build.DomainID)
	if err != nil || len(listed) != 1 || listed[0].ID != build.ID {
		t.Fatalf("listed %+v err %v", listed, err)
	}
	got, err := New(host).GetSwarmBuild(build.ID)
	if err != nil || got.ID != build.ID {
		t.Fatalf("got %+v err %v", got, err)
	}
}

func TestBuildRefusalsStayOnTheHost(t *testing.T) {
	host := newFakeHost(&scriptedSteward{designs: []string{fakeDesign}})
	b := New(host)
	if _, err := b.BuildSwarm(context.Background(), BuildSwarmInput{Goal: "  "}); err == nil || !strings.Contains(err.Error(), "goal") {
		t.Fatalf("empty goal: %v", err)
	}
	host.provider = offlineProvider{}
	if _, err := b.BuildSwarm(context.Background(), BuildSwarmInput{Goal: "Sort parcels", Cases: parcels()}); err == nil || !strings.Contains(err.Error(), "model") {
		t.Fatalf("offline steward: %v", err)
	}
	host.provider = &scriptedSteward{designs: []string{fakeDesign}}
	if _, err := b.BuildSwarm(context.Background(), BuildSwarmInput{Goal: "Sort parcels", Cases: parcels(), ActorID: "guest"}); err == nil || !strings.Contains(err.Error(), "owner") {
		t.Fatalf("guest build: %v", err)
	}
}

func TestBuildAsksWhenTheStewardHasQuestions(t *testing.T) {
	ask := strings.Replace(fakeDesign, `"questions":[]`, `"questions":["How heavy is big?"]`, 1)
	host := newFakeHost(&scriptedSteward{designs: []string{ask}})
	build, err := New(host).BuildSwarm(context.Background(), BuildSwarmInput{Goal: "Sort parcels"})
	if err != nil {
		t.Fatal(err)
	}
	if build.Status != model.SwarmBuildNeedsAnswers || len(build.Questions) != 1 {
		t.Fatalf("status %s questions %v", build.Status, build.Questions)
	}
}

func TestABrokenDesignIsTriedAgain(t *testing.T) {
	host := newFakeHost(&scriptedSteward{designs: []string{`{"id":"x","skill":""}`, fakeDesign}})
	build, err := New(host).BuildSwarm(context.Background(), BuildSwarmInput{Goal: "Sort parcels", Cases: parcels()})
	if err != nil {
		t.Fatal(err)
	}
	if build.Status != model.SwarmBuildReady || len(build.Rounds) < 2 {
		t.Fatalf("status %s rounds %d reason %s", build.Status, len(build.Rounds), build.Reason)
	}
}

func TestNumericBuildReportsTheBaseline(t *testing.T) {
	var cases []Case
	for i := 0; i < 18; i++ {
		cases = append(cases, Case{ID: fmt.Sprintf("n%d", i), Input: map[string]any{"history": "100, 100"}, Expected: 104.0})
	}
	design := `{"id":"forecast","case_definition":"week","skill":"Repeat the last value.","allowed_answers":[],"tools":[],"agents":[{"id":"reader","role":"reader","prompt":"Read history.","tools":[],"after":[]}],"assumptions":[],"questions":[],"change":""}`
	host := newFakeHost(&scriptedSteward{designs: []string{design}})
	build, err := New(host).BuildSwarm(context.Background(), BuildSwarmInput{Goal: "Forecast demand", Cases: cases})
	if err != nil {
		t.Fatal(err)
	}
	if build.Status != model.SwarmBuildReady {
		t.Fatalf("status %s reason %s", build.Status, build.Reason)
	}
}

func TestABuildStopsWhenTokensHaveNoReportedCost(t *testing.T) {
	host := newFakeHost(&scriptedSteward{designs: []string{fakeDesign}})
	host.callUSD = 1
	build, err := New(host).BuildSwarm(context.Background(), BuildSwarmInput{Goal: "Sort parcels", Cases: parcels(), SpendingLimit: 0.5})
	if err != nil {
		t.Fatal(err)
	}
	if build.Status == model.SwarmBuildReady && build.Single != nil {
		t.Fatalf("a token-only call passed the spending limit: %s %s", build.Status, build.Reason)
	}
	if build.CostUSD < 1 {
		t.Fatalf("the token call was priced at %v", build.CostUSD)
	}
}

func TestRuleAdoptionHoldsTheRuleLock(t *testing.T) {
	host := newFakeHost(&scriptedSteward{designs: []string{fakeDesign}})
	build, err := New(host).BuildSwarm(context.Background(), BuildSwarmInput{Goal: "Sort parcels", Cases: parcels(), Rules: []string{"keep-size", "keep-weight"}})
	if err != nil {
		t.Fatal(err)
	}
	if build.Status != model.SwarmBuildReady {
		t.Fatalf("status %s reason %s", build.Status, build.Reason)
	}
	want := []string{"lock", "adopt:keep-size", "adopt:keep-weight", "unlock"}
	if strings.Join(host.ruleLog, ",") != strings.Join(want, ",") {
		t.Fatalf("rule lock %v", host.ruleLog)
	}

	host = newFakeHost(&scriptedSteward{designs: []string{fakeDesign}})
	host.adoptErr = fmt.Errorf("rule store failed")
	build, err = New(host).BuildSwarm(context.Background(), BuildSwarmInput{Goal: "Sort parcels", Cases: parcels(), Rules: []string{"keep-size"}})
	if err == nil && build.Status == model.SwarmBuildReady {
		t.Fatal("a failed rule adoption was kept")
	}
	want = []string{"lock", "adopt:keep-size", "unlock"}
	if strings.Join(host.ruleLog, ",") != strings.Join(want, ",") {
		t.Fatalf("failed adoption lock %v", host.ruleLog)
	}
}

func TestImproveNeedsASavedDesign(t *testing.T) {
	host := newFakeHost(&scriptedSteward{designs: []string{fakeDesign, fakeDesign}})
	b := New(host)
	built, err := b.BuildSwarm(context.Background(), BuildSwarmInput{Goal: "Sort parcels", Cases: parcels()})
	if err != nil {
		t.Fatal(err)
	}
	improved, err := b.ImproveSwarm(context.Background(), built.DomainID, "")
	if err != nil {
		t.Fatal(err)
	}
	if improved.Kind != "improve" {
		t.Fatalf("kind %s status %s reason %s", improved.Kind, improved.Status, improved.Reason)
	}
}

func TestPastAnswersCanBeSettled(t *testing.T) {
	host := newFakeHost(&scriptedSteward{designs: []string{fakeDesign}})
	b := New(host)
	built, err := b.BuildSwarm(context.Background(), BuildSwarmInput{Goal: "Sort parcels", Cases: parcels()})
	if err != nil {
		t.Fatal(err)
	}
	design, err := host.LoadDesign(built.DomainID)
	if err != nil {
		t.Fatal(err)
	}
	design.Checks = []model.AnswerCheck{{CaseID: design.Practice[0].ID, Status: model.AnswerWaiting, Recorded: design.Practice[0].Expected, Suggested: "big"}}
	if err := host.Save("swarm_design", built.DomainID, design); err != nil {
		t.Fatal(err)
	}
	checks, err := b.PastAnswers(built.DomainID)
	if err != nil || len(checks) != 1 {
		t.Fatalf("checks %+v err %v", checks, err)
	}
	settled, err := b.SettlePastAnswer(built.DomainID, design.Practice[0].ID, "", "restore", nil)
	if err != nil || settled.Status != model.AnswerSettled {
		t.Fatalf("settled %+v err %v", settled, err)
	}
}

type offlineProvider struct{}

func (offlineProvider) Name() string { return "offline" }
func (offlineProvider) Complete(context.Context, providers.Request) (providers.Response, error) {
	return providers.Response{}, nil
}

func TestStewardSchemaStrictRequired(t *testing.T) {
	var check func(path string, node map[string]any)
	check = func(path string, node map[string]any) {
		if node["type"] == "object" {
			props, _ := node["properties"].(map[string]any)
			reqSlice, _ := node["required"].([]any)
			req := map[string]bool{}
			for _, item := range reqSlice {
				if s, ok := item.(string); ok {
					req[s] = true
				}
			}
			for key, child := range props {
				if !req[key] {
					t.Errorf("%s: property %q missing from required (strict mode requires all properties)", path, key)
				}
				if m, ok := child.(map[string]any); ok {
					check(path+"."+key, m)
				}
			}
		}
		if items, ok := node["items"].(map[string]any); ok {
			check(path+"[]", items)
		}
	}
	check("root", stewardSchema())
}
