package observe_test

import (
	"fmt"
	"testing"

	"github.com/idristarwala/agent-factory/internal/engine"
	"github.com/idristarwala/agent-factory/internal/model"
)

func countRows(t *testing.T, f *engine.Factory, query string, args ...any) int {
	t.Helper()
	var n int
	if err := f.Store.DB().QueryRow(query, args...).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

func TestReopenRefusesAMemberHeldByAnotherOpenCase(t *testing.T) {
	f := openIntakeFactory(t, "reopen.db")
	d := defineIntakeDomain(t, f, model.GovernanceAutonomous, nil)
	hold := false
	first, err := f.AdmitCase(engine.AdmitOptions{DomainID: d.ID, ItemID: "shared", AutoAdvance: &hold})
	if err != nil {
		t.Fatal(err)
	}
	if err := f.Store.Put("decision", "dec-1", model.Decision{ID: "dec-1", CaseID: first.ID}); err != nil {
		t.Fatal(err)
	}
	first.Condition, first.DecisionID = model.CaseCompleted, "dec-1"
	if err := f.Store.Put("case", first.ID, first); err != nil {
		t.Fatal(err)
	}
	if _, err := f.Store.DB().Exec(`DELETE FROM open_members WHERE case_id = ?`, first.ID); err != nil {
		t.Fatal(err)
	}
	second, err := f.AdmitCase(engine.AdmitOptions{DomainID: d.ID, ItemID: "shared", AutoAdvance: &hold})
	if err != nil {
		t.Fatal(err)
	}

	got, err := f.Reopen(first.ID, "test")
	if err == nil || got.Condition != model.CaseCompleted {
		t.Fatalf("reopen took a held member: %s, %v", got.Condition, err)
	}
	stored, _ := f.Store.Get("case", first.ID)
	decision, _ := f.Store.Get("decision", "dec-1")
	if fmt.Sprint(stored["condition"]) != string(model.CaseCompleted) || decision["reopened"] == true {
		t.Fatalf("a refused reopen changed records: case %v, decision %v", stored["condition"], decision)
	}
	if n := countRows(t, f, `SELECT COUNT(*) FROM open_members WHERE member_id = 'shared' AND case_id = ?`, second.ID); n != 1 {
		t.Fatalf("the open case lost its member: %d", n)
	}
	if n := countRows(t, f, `SELECT COUNT(*) FROM work_queue`); n != 0 {
		t.Fatalf("a refused reopen queued %d work items", n)
	}

	if _, err := f.Observe(second.ID, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := f.Cancel(second.ID, "make room"); err != nil {
		t.Fatal(err)
	}
	if got, err = f.Reopen(first.ID, "test"); err != nil || got.Condition != model.CaseInProgress {
		t.Fatalf("reopen after the member was free: %s, %v", got.Condition, err)
	}
	if decision, _ = f.Store.Get("decision", "dec-1"); decision["reopened"] != true {
		t.Fatalf("the decision was not marked reopened: %v", decision)
	}
	if n := countRows(t, f, `SELECT COUNT(*) FROM work_queue WHERE case_id = ?`, first.ID); n != 1 {
		t.Fatalf("reopen queued %d work items", n)
	}
}

func TestAdmitWithARefusedImageLeavesNothingBehind(t *testing.T) {
	f := openIntakeFactory(t, "bad-image.db")
	d := defineIntakeDomain(t, f, model.GovernanceHybrid, enabledIntake())
	for name, url := range map[string]string{
		"invalid": "javascript:alert(1)", "blocked": "https://127.0.0.1/x.png",
	} {
		if _, err := f.AdmitCase(engine.AdmitOptions{DomainID: d.ID, ItemID: name, Images: []model.ImageEvidence{{URL: url, MIME: "image/png"}}}); err == nil {
			t.Fatalf("%s image was accepted", name)
		}
	}
	for _, query := range []string{
		`SELECT COUNT(*) FROM records WHERE kind = 'case'`, `SELECT COUNT(*) FROM work_queue`,
		`SELECT COUNT(*) FROM open_members`, `SELECT COUNT(*) FROM case_images`, `SELECT COUNT(*) FROM intake_records`,
	} {
		if n := countRows(t, f, query); n != 0 {
			t.Errorf("%s = %d after refused images", query, n)
		}
	}
	const pixel = "data:image/png;base64,iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAADUlEQVR42mNk+M9QDwADhgGAWjR9awAAAABJRU5ErkJggg=="
	c, err := f.AdmitCase(engine.AdmitOptions{DomainID: d.ID, ItemID: "good", Images: []model.ImageEvidence{{URL: pixel, MIME: "image/png"}}})
	if err != nil || len(c.Images) != 1 || countRows(t, f, `SELECT COUNT(*) FROM case_images WHERE case_id = ?`, c.ID) != 1 {
		t.Fatalf("good image: %d on the case, %v", len(c.Images), err)
	}
}

func TestConfirmedIntakeQueuesTheCaseUnlessItWasHeld(t *testing.T) {
	f := openIntakeFactory(t, "resume.db")
	d := defineIntakeDomain(t, f, model.GovernanceHybrid, enabledIntake())
	hold := false
	for name, tc := range map[string]struct {
		auto *bool
		want int
	}{"runs": {nil, 1}, "held": {&hold, 0}} {
		c, err := f.AdmitCase(engine.AdmitOptions{DomainID: d.ID, ItemID: name, AutoAdvance: tc.auto})
		if err != nil {
			t.Fatal(err)
		}
		if n := countRows(t, f, `SELECT COUNT(*) FROM work_queue WHERE case_id = ?`, c.ID); n != 0 {
			t.Fatalf("%s: %d work items before confirmation", name, n)
		}
		if _, err := f.ConfirmIntake(c.IntakeID, engine.IntakeConfirmInput{ActorID: "owner-1"}); err != nil {
			t.Fatal(err)
		}
		if n := countRows(t, f, `SELECT COUNT(*) FROM work_queue WHERE case_id = ? AND status = 'ready'`, c.ID); n != tc.want {
			t.Fatalf("%s: %d work items after confirmation, want %d", name, n, tc.want)
		}
	}
}
