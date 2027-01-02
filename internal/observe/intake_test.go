package observe_test

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/idristarwala/agent-factory/internal/clock"
	"github.com/idristarwala/agent-factory/internal/engine"
	"github.com/idristarwala/agent-factory/internal/model"
	"github.com/idristarwala/agent-factory/internal/providers"
)

func openIntakeFactory(t *testing.T, name string) *engine.Factory {
	t.Helper()
	f, err := engine.Open(filepath.Join(t.TempDir(), name), providers.NewOffline(), clock.NewFrozen())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = f.Close() })
	return f
}

func defineIntakeDomain(t *testing.T, f *engine.Factory, mode string, intake *model.IntakeConfig) model.Domain {
	t.Helper()
	d, _, err := f.Define(engine.DefineInput{
		Goal: "Group synthetic listings", Examples: []map[string]any{{"id": "set-1"}},
		Authorities:    map[string][]string{"owner": {"decide", "act", "policy"}},
		People:         []model.Person{{ID: "owner-1", Name: "Owner", Authorities: []string{"owner", "decide", "policy"}}},
		AllowedAnswers: []string{"grouped", "split"}, AllowedActions: []string{"mark"},
		CaseDefinition: "listing_set", Risk: "low", SpendingLimit: 50, HMax: 0.05,
		ExpertTimeLimit: 20, RandomReviewRate: engine.Float64Ptr(-1),
		GovernanceMode: mode, Intake: intake,
	})
	if err != nil {
		t.Fatal(err)
	}
	return d
}

func enabledIntake() *model.IntakeConfig {
	on := true
	return &model.IntakeConfig{Enabled: &on}
}

func TestIntakeModesQuestionsAndConfirmation(t *testing.T) {
	for _, mode := range []string{model.GovernanceHybrid, model.GovernanceHumanGoverned} {
		f := openIntakeFactory(t, mode+".db")
		d := defineIntakeDomain(t, f, mode, enabledIntake())
		c, err := f.AdmitCase(engine.AdmitOptions{DomainID: d.ID, ItemID: "set-1", Question: "group the red listings"})
		if err != nil {
			t.Fatal(err)
		}
		if c.IntakeStatus != model.IntakeStatusPending || c.Condition != model.CaseWaitingForPerson {
			t.Fatalf("%s case %#v", mode, c)
		}
		rec, err := f.GetIntake(c.IntakeID)
		if err != nil {
			t.Fatal(err)
		}
		if rec.Restatement == "" || len(rec.Questions) == 0 || len(rec.Questions) > 5 {
			t.Fatalf("intake %#v", rec)
		}
		if _, err := f.Propose(c.ID, ""); err == nil {
			t.Fatal("propose started before confirmation")
		}
		confirmed, err := f.ConfirmIntake(rec.ID, engine.IntakeConfirmInput{
			ActorID: "owner-1", Restatement: "Group only the red listings for the catalog team",
			Answers: map[string]string{"goal": "group red listings", "success": "every red listing shares a group"},
		})
		if err != nil {
			t.Fatal(err)
		}
		if confirmed.PlanGoal != "Group only the red listings for the catalog team" {
			t.Fatalf("corrected restatement %#v", confirmed)
		}
		got, err := f.Store.Get("case", c.ID)
		if err != nil {
			t.Fatal(err)
		}
		if got["plan_goal"] != confirmed.PlanGoal {
			t.Fatalf("planner goal %#v", got["plan_goal"])
		}
	}
}

func TestIntakeCapsQuestionsAtFive(t *testing.T) {
	f := openIntakeFactory(t, "cap.db")
	on := true
	_, _, err := f.Define(engine.DefineInput{
		Goal: "Group synthetic listings", AllowedAnswers: []string{"grouped"}, CaseDefinition: "listing_set",
		Risk: "low", SpendingLimit: 50, HMax: 0.05, ExpertTimeLimit: 20,
		Authorities:    map[string][]string{"owner": {"decide", "policy"}},
		People:         []model.Person{{ID: "owner-1", Name: "Owner", Authorities: []string{"owner"}}},
		GovernanceMode: model.GovernanceHybrid,
		Intake:         &model.IntakeConfig{Enabled: &on, Questions: []string{"q1", "q2", "q3", "q4", "q5", "q6"}},
	})
	if err == nil {
		t.Fatal("expected refusal for more than five intake questions")
	}
}

func TestAutonomousIntakeNeverPauses(t *testing.T) {
	f := openIntakeFactory(t, "auto.db")
	d := defineIntakeDomain(t, f, model.GovernanceAutonomous, enabledIntake())
	c, err := f.AdmitCase(engine.AdmitOptions{DomainID: d.ID, ItemID: "set-1"})
	if err != nil {
		t.Fatal(err)
	}
	if c.Condition == model.CaseWaitingForPerson || c.IntakeStatus == model.IntakeStatusPending {
		t.Fatalf("autonomous paused: %#v", c)
	}
	rec, err := f.GetIntake(c.IntakeID)
	if err != nil {
		t.Fatal(err)
	}
	if rec.Path != model.IntakePathSkip || rec.Status != model.IntakeStatusSkipped {
		t.Fatalf("autonomous path %#v", rec)
	}

	on := true
	standin := defineIntakeDomain(t, f, model.GovernanceAutonomous, &model.IntakeConfig{Enabled: &on, StewardStandin: true})
	c2, err := f.AdmitCase(engine.AdmitOptions{DomainID: standin.ID, ItemID: "set-2"})
	if err != nil {
		t.Fatal(err)
	}
	if c2.IntakeStatus != model.IntakeStatusStandin || c2.Condition == model.CaseWaitingForPerson {
		t.Fatalf("standin %#v", c2)
	}
}

func TestHybridIntakeStartsWithoutExplicitEnable(t *testing.T) {
	engine.SetIntakeDefaultOffForTests(false)
	t.Cleanup(func() { engine.SetIntakeDefaultOffForTests(true) })
	f := openIntakeFactory(t, "default.db")
	d := defineIntakeDomain(t, f, model.GovernanceHybrid, nil)
	c, err := f.AdmitCase(engine.AdmitOptions{DomainID: d.ID, ItemID: "set-default"})
	if err != nil {
		t.Fatal(err)
	}
	if c.IntakeStatus != model.IntakeStatusPending || c.Condition != model.CaseWaitingForPerson {
		t.Fatalf("hybrid intake should start by default: %#v", c)
	}
}

func TestIntakeDisablePerDomainAndJob(t *testing.T) {
	f := openIntakeFactory(t, "disable.db")
	off := false
	d := defineIntakeDomain(t, f, model.GovernanceHumanGoverned, &model.IntakeConfig{Enabled: &off})
	c, err := f.AdmitCase(engine.AdmitOptions{DomainID: d.ID, ItemID: "set-1"})
	if err != nil {
		t.Fatal(err)
	}
	if c.IntakeID != "" {
		t.Fatalf("disabled domain still opened intake %#v", c)
	}
	onDomain := defineIntakeDomain(t, f, model.GovernanceHybrid, enabledIntake())
	skip := false
	c2, err := f.AdmitCase(engine.AdmitOptions{DomainID: onDomain.ID, ItemID: "set-2", Intake: &skip})
	if err != nil {
		t.Fatal(err)
	}
	if c2.IntakeID != "" {
		t.Fatalf("job disable still opened intake %#v", c2)
	}
}

func TestUnattendedRunsNeverWaitForIntake(t *testing.T) {
	engine.SetIntakeDefaultOffForTests(false)
	t.Cleanup(func() { engine.SetIntakeDefaultOffForTests(true) })
	for _, mode := range []string{model.GovernanceHybrid, model.GovernanceHumanGoverned} {
		f := openIntakeFactory(t, mode+"-unattended.db")
		d := defineIntakeDomain(t, f, mode, nil)
		c, err := f.AdmitCase(engine.AdmitOptions{DomainID: d.ID, ItemID: "set-auto", Unattended: true})
		if err != nil {
			t.Fatal(err)
		}
		if c.Condition == model.CaseWaitingForPerson || c.IntakeStatus == model.IntakeStatusPending {
			t.Fatalf("%s unattended paused: %#v", mode, c)
		}
		if c.IntakeStatus != model.IntakeStatusSkipped {
			t.Fatalf("%s unattended status %#v", mode, c)
		}
		if _, err := f.Propose(c.ID, ""); err != nil && err.Error() == "clarify-first intake is waiting for confirmation" {
			t.Fatalf("%s unattended propose: %v", mode, err)
		}
		attended, err := f.AdmitCase(engine.AdmitOptions{DomainID: d.ID, ItemID: "set-human"})
		if err != nil {
			t.Fatal(err)
		}
		if attended.IntakeStatus != model.IntakeStatusPending || attended.Condition != model.CaseWaitingForPerson {
			t.Fatalf("%s attended job should wait: %#v", mode, attended)
		}
	}
}

func TestUnattendedInvestigationNeverWaits(t *testing.T) {
	engine.SetIntakeDefaultOffForTests(false)
	t.Cleanup(func() { engine.SetIntakeDefaultOffForTests(true) })
	f := openIntakeFactory(t, "invest-unattended.db")
	d := defineIntakeDomain(t, f, model.GovernanceHumanGoverned, nil)
	run, err := f.StartInvestigation(engine.InvestigationRequest{
		DomainID: d.ID, Question: "what patterns explain late deliveries?", Wait: true, Unattended: true,
		Records: []map[string]any{{"id": "r1", "late": true}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if run.IntakeStatus == model.IntakeStatusPending || run.Status == "waiting_for_intake" {
		t.Fatalf("unattended investigation paused: %#v", run)
	}
	attended, err := f.StartInvestigation(engine.InvestigationRequest{
		DomainID: d.ID, Question: "what patterns explain late deliveries?", Wait: false,
		Records: []map[string]any{{"id": "r2", "late": true}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if attended.IntakeStatus != model.IntakeStatusPending {
		t.Fatalf("attended investigation should wait: %#v", attended)
	}
}

func TestLearningCurveReplayIgnoresIntakeWait(t *testing.T) {
	engine.SetIntakeDefaultOffForTests(false)
	t.Cleanup(func() { engine.SetIntakeDefaultOffForTests(true) })
	f := openIntakeFactory(t, "curve-intake.db")
	run, err := f.RunLearningCurveReplay(engine.LearningCurveRequest{
		Dataset: "retail-inventory", Scenario: "stable", Months: 6, Seed: 13, WorkDir: "curve", OutputRoot: t.TempDir(),
	})
	if err != nil {
		t.Fatal(err)
	}
	if run.ID == "" {
		t.Fatalf("learning curve %#v", run)
	}
}

func TestLabeledEvalSkipsClarifyFirstIntake(t *testing.T) {
	engine.SetIntakeDefaultOffForTests(false)
	t.Cleanup(func() { engine.SetIntakeDefaultOffForTests(true) })
	f := openIntakeFactory(t, "eval-intake.db")
	d := defineIntakeDomain(t, f, model.GovernanceHybrid, nil)
	path := filepath.Join(t.TempDir(), "cases.jsonl")
	body := `{"id":"p1","item_id":"p1","expected":"grouped"}
`
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	run, err := f.EvaluateLabeledCases(d.ID, "", path, "offline", nil)
	if err != nil {
		t.Fatal(err)
	}
	var row map[string]any
	switch cases := run.Scorecard["cases"].(type) {
	case []map[string]any:
		if len(cases) != 1 {
			t.Fatalf("scorecard cases %#v", run.Scorecard["cases"])
		}
		row = cases[0]
	case []any:
		if len(cases) != 1 {
			t.Fatalf("scorecard cases %#v", run.Scorecard["cases"])
		}
		row, _ = cases[0].(map[string]any)
	default:
		t.Fatalf("scorecard cases %#v", run.Scorecard["cases"])
	}
	if row["error"] != nil || row["proposed"] == nil {
		t.Fatalf("labeled eval paused on intake: %#v", row)
	}
}

func TestIntakePersistsOnSQLite(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "persist.db")
	f, err := engine.Open(path, providers.NewOffline(), clock.NewFrozen())
	if err != nil {
		t.Fatal(err)
	}
	d := defineIntakeDomain(t, f, model.GovernanceHybrid, enabledIntake())
	c, err := f.AdmitCase(engine.AdmitOptions{DomainID: d.ID, ItemID: "set-1"})
	if err != nil {
		t.Fatal(err)
	}
	_ = f.Close()
	reopened, err := engine.Open(path, providers.NewOffline(), clock.NewFrozen())
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()
	rec, err := reopened.GetSubjectIntake("case", c.ID)
	if err != nil || rec == nil || rec.Status != model.IntakeStatusPending {
		t.Fatalf("reopen %#v %v", rec, err)
	}
}
