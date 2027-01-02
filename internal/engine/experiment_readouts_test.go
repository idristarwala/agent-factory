package engine

import (
	"context"
	"fmt"
	"math"
	"strings"
	"testing"

	"github.com/idristarwala/agent-factory/internal/causal"
	"github.com/idristarwala/agent-factory/internal/store"
)

func experimentRows(lift float64) []map[string]any {
	var rows []map[string]any
	for s := 0; s < 8; s++ {
		group := "control"
		if s%2 == 0 {
			group = "treatment"
		}
		for day := 1; day <= 8; day++ {
			y := 100 + 5*float64(s) + math.Sin(float64(5*s*s*day+s+11*day))
			if day > 4 {
				y += 3 // the season lifts everyone
				if group == "treatment" {
					y += lift
				}
			}
			rows = append(rows, map[string]any{"store": fmt.Sprintf("S%d", s), "group": group, "day": fmt.Sprintf("2020-01-%02d", day), "sales": y})
		}
	}
	return rows
}

func TestAMeasuredLiftBecomesAVerifiedOutcome(t *testing.T) {
	f := swarmSealFactory(t)
	d := swarmSealDomain(t, f)
	yes := true
	in := ExperimentReadoutInput{DomainID: d.ID, Rows: experimentRows(10), HigherIsBetter: &yes, FindingType: "price", FindingClaim: "a lower price lifts sales",
		Spec: causal.ReadoutSpec{Kind: causal.MatchedPairs, Outcome: "sales", Unit: "store", Time: "day", Group: "group", Start: "2020-01-05", End: "2020-01-08"}}
	rec, err := f.RecordExperimentReadout(context.Background(), "owner-1", in)
	if err != nil {
		t.Fatal(err)
	}
	if !rec.Verified || rec.OutcomeID == "" || math.Abs(rec.Readout.Lift.Estimate-10) > 1.5 {
		t.Fatalf("readout %+v", rec)
	}
	outcomes, err := f.ListOutcomes(d.ID)
	if err != nil || len(outcomes) != 1 {
		t.Fatalf("outcomes %+v %v", outcomes, err)
	}
	got := outcomes[0]
	// The season is not credited to the treatment.
	if gain := *got.PostMetric - *got.PreMetric; math.Abs(gain-rec.Readout.Lift.Estimate) > 1e-9 || fmt.Sprint(got.VerificationIDs) != "["+rec.ID+"]" {
		t.Fatalf("outcome %+v", got)
	}
	again, err := f.RecordExperimentReadout(context.Background(), "owner-1", in)
	if err != nil || again.ID != rec.ID {
		t.Fatalf("a repeated readout: %+v %v", again, err)
	}
	no := false
	in.HigherIsBetter = &no
	if _, err := f.RecordExperimentReadout(context.Background(), "owner-1", in); err == nil {
		t.Fatal("one test was recorded as good and as bad")
	}
	in.HigherIsBetter = &yes
	// A run that stopped after the outcome was saved repeats without a second outcome.
	hidden := rec
	hidden.DomainID = "another-domain"
	if err := f.save(kindExperimentReadout, rec.ID, hidden); err != nil {
		t.Fatal(err)
	}
	if again, err = f.RecordExperimentReadout(context.Background(), "owner-1", in); err != nil || again.ID != rec.ID || again.OutcomeID != rec.OutcomeID {
		t.Fatalf("a resumed readout: %+v %v", again, err)
	}
	in.Rows = experimentRows(0)
	flat, err := f.RecordExperimentReadout(context.Background(), "owner-1", in)
	if err != nil || flat.Verified || flat.OutcomeID != "" || flat.Reason == "" {
		t.Fatalf("no lift: %+v %v", flat, err)
	}
	if outcomes, err = f.ListOutcomes(d.ID); err != nil || len(outcomes) != 1 {
		t.Fatalf("an unclear lift was learned from: %+v %v", outcomes, err)
	}
	if rows, err := f.WithTenant(store.WithTenant(nil, "tenant-b")).ListExperimentReadouts(d.ID); err != nil || len(rows) != 0 {
		t.Fatalf("another tenant sees %+v %v", rows, err)
	}
	for want, change := range map[string]func(*ExperimentReadoutInput){
		"higher_is_better":  func(in *ExperimentReadoutInput) { in.HigherIsBetter = nil },
		"not ended":         func(in *ExperimentReadoutInput) { in.EndedAt = "2999-01-01" },
		"ended_at":          func(in *ExperimentReadoutInput) { in.EndedAt = "last week" },
		"final scoring":     func(in *ExperimentReadoutInput) { in.ReservedFrom = "2020-01-08" },
		"too few":           func(in *ExperimentReadoutInput) { in.Rows = in.Rows[:16] },
		"before 2019-01-01": func(in *ExperimentReadoutInput) { in.Spec.Start = "2019-01-01" },
	} {
		bad := in
		change(&bad)
		if _, err := f.RecordExperimentReadout(context.Background(), "owner-1", bad); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%v, want %q", err, want)
		}
	}
}
