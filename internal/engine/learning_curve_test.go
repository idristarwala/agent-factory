package engine

import (
	"math"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/idristarwala/agent-factory/internal/clock"
	"github.com/idristarwala/agent-factory/internal/model"
	"github.com/idristarwala/agent-factory/internal/providers"
)

func openCurveFactory(t *testing.T) *Factory {
	t.Helper()
	f, err := Open(filepath.Join(t.TempDir(), "curve.db"), providers.NewOffline(), clock.NewFrozen())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = f.Close() })
	return f
}

// wavySeries has a steady weekly shape, so a test knows what a good forecast is.
func wavySeries(days int) *curveData {
	data := &curveData{goal: "Forecast a steady week", first: time.Date(2024, 1, 1, 0, 0, 0, 0, time.UTC)}
	for day := 0; day < days; day++ {
		data.values = append(data.values, 100+float64(day%7)*4+math.Sin(float64(day)))
	}
	return data
}

// lowUntil forecasts last week's value, 15% too low before the given day.
func lowUntil(day int) curvePredictor {
	return func(data curveData, at int) (float64, error) {
		if at < day {
			return 0.85 * data.values[at-7], nil
		}
		return data.values[at-7], nil
	}
}

func replayCurve(t *testing.T, f *Factory, req LearningCurveRequest) model.LearningCurveRun {
	t.Helper()
	if req.WorkDir == "" {
		req.WorkDir, req.OutputRoot = "run", t.TempDir()
	}
	run, err := f.RunLearningCurveReplay(req)
	if err != nil {
		t.Fatal(err)
	}
	return run
}

func curveMAE(block map[string]any, side string) float64 {
	switch scores := block[side].(type) {
	case map[string]float64:
		return scores["mae"]
	case map[string]any:
		return asFloat(scores["mae"])
	}
	return math.NaN()
}

func TestLearningCurveLearnsARealBiasAndKeepsItOnUnseenDays(t *testing.T) {
	t.Parallel()
	f := openCurveFactory(t)
	req := LearningCurveRequest{Scenario: "recent", data: wavySeries(56 + 168), predict: lowUntil(math.MaxInt)}
	run := replayCurve(t, f, req)
	release := asMap(run.Summary["release_test"])
	if curveMAE(release, "learning") > 0.5*curveMAE(release, "frozen") {
		t.Fatalf("a steady 15%% bias should be learned: %#v %v", release, run.Events)
	}
	if asFloat(release["rows"]) != 42 || len(run.FrozenLessons) != 0 || !run.FutureMutationOK {
		t.Fatalf("run %#v", run)
	}
	// Nothing is learned in the first half, so both copies must agree there.
	for _, month := range run.Monthly[:3] {
		if curveMAE(month, "learning") != curveMAE(month, "frozen") {
			t.Fatalf("month %v changed before any lesson was checked", month["month"])
		}
	}
	// Other release-test days change only the months that hold them.
	req.MutateFuture = true
	changed := replayCurve(t, f, req)
	for i := 0; i < 4; i++ {
		if curveMAE(run.Monthly[i], "learning") != curveMAE(changed.Monthly[i], "learning") {
			t.Fatalf("month %d moved", i+1)
		}
	}
	if curveMAE(run.Monthly[5], "frozen") == curveMAE(changed.Monthly[5], "frozen") {
		t.Fatal("the release-test days did not change")
	}
}

func TestLearningCurveUsesTheNamedRealSeries(t *testing.T) {
	levels := map[string]float64{}
	for _, name := range curveDatasetNames() {
		data, err := loadCurveData(name)
		if err != nil {
			t.Fatal(err)
		}
		if len(data.values) < curveWarmupDays+6*curveMonthDays {
			t.Fatalf("%s is too short: %d days", name, len(data.values))
		}
		distinct := map[float64]bool{}
		for _, value := range data.values {
			distinct[value] = true
		}
		if len(distinct) < len(data.values)/2 {
			t.Fatalf("%s repeats itself: %d values in %d days", name, len(distinct), len(data.values))
		}
		levels[name] = curveMean(data.values)
	}
	if levels["online-retail"] < 100*levels["household-power"] {
		t.Fatalf("both names read the same series: %v", levels)
	}
	f := openCurveFactory(t)
	for _, req := range []LearningCurveRequest{{Dataset: "energy-gefcom"}, {Scenario: "fade"}, {Months: 24}} {
		if _, err := f.RunLearningCurveReplay(req); err == nil {
			t.Errorf("%+v was accepted", req)
		}
	}
}

func TestLearningCurveForecastsComeFromTheEngine(t *testing.T) {
	data, err := loadCurveData("online-retail")
	if err != nil {
		t.Fatal(err)
	}
	got := map[float64]bool{}
	for day := 200; day < 214; day++ {
		point, err := forecastCurveDay(data, day)
		if err != nil {
			t.Fatal(err)
		}
		changed, err := forecastCurveDay(mutateCurve(data, day, 5), day)
		if err != nil || changed != point {
			t.Fatalf("day %d reads its own answer: %v %v %v", day, point, changed, err)
		}
		past := data
		past.values = append([]float64{}, data.values...)
		for i := range past.values[:day] {
			past.values[i] *= 2
		}
		doubled, err := forecastCurveDay(past, day)
		// The shop is closed on Saturdays, where twice nothing is nothing.
		if err != nil || (doubled == point && point != 0) {
			t.Fatalf("day %d ignores its history: %v %v", day, doubled, err)
		}
		got[point] = true
	}
	if len(got) < 7 {
		t.Fatalf("the forecast hardly moves: %v", got)
	}
}

func TestCurveWindowsDifferInHowMuchTheLevelMoves(t *testing.T) {
	data, err := loadCurveData("household-power")
	if err != nil {
		t.Fatal(err)
	}
	move := func(scenario string) float64 {
		start, err := curveWindow(data, scenario, 168)
		if err != nil {
			t.Fatal(err)
		}
		return math.Abs(math.Log(curveMean(data.values[start+84:start+168]) / curveMean(data.values[start:start+84])))
	}
	if move("stable") > 0.02 || move("regime") < 0.2 {
		t.Fatalf("stable moves %.3f and regime %.3f", move("stable"), move("regime"))
	}
}

func TestLearningCurveHoldoutHoldsWhatHappened(t *testing.T) {
	t.Parallel()
	data := wavySeries(56 + 168)
	replay, err := planCurveReplay(LearningCurveRequest{Months: 6, Scenario: "recent", Seed: 1, data: data, predict: lowUntil(math.MaxInt)})
	if err != nil {
		t.Fatal(err)
	}
	if err := replay.open(t.TempDir(), "x"); err != nil {
		t.Fatal(err)
	}
	defer replay.close()
	settled := func() int {
		rows, err := replay.learn.factory.listKind("case")
		if err != nil {
			t.Fatal(err)
		}
		return len(rows)
	}
	outcomes := func() int {
		rows, err := replay.learn.factory.listKind("live_outcome")
		if err != nil {
			t.Fatal(err)
		}
		return len(rows)
	}
	if settled() != 0 {
		t.Fatal("the holdout has cases before the replay starts")
	}
	for day := 0; day < replay.days; day++ {
		if _, err := replay.step(day); err != nil {
			t.Fatal(err)
		}
		switch day {
		case replay.devEnd:
			if settled() != 0 || outcomes() != replay.devEnd {
				t.Fatalf("development days gave %d holdout cases and %d outcomes", settled(), outcomes())
			}
		case replay.holdEnd:
			if settled() != replay.holdEnd-replay.devEnd {
				t.Fatalf("%d holdout cases", settled())
			}
		}
	}
	rows, err := replay.learn.factory.listKind("case")
	if err != nil {
		t.Fatal(err)
	}
	checked := 0
	for _, raw := range rows {
		c, err := decode[model.Case](raw)
		if err != nil {
			t.Fatal(err)
		}
		at, err := time.Parse(time.RFC3339, c.CreatedAt)
		if err != nil {
			t.Fatal(err)
		}
		// A day is settled on the day after it.
		day := int(at.Sub(data.first).Hours()/24) - 1
		if day >= replay.start+replay.holdEnd {
			t.Fatalf("release-test day %d reached the learning copy", day)
		}
		if truth, ok := replay.learn.factory.groundTruth(c, AssessOptions{HeldOut: true}); ok && c.ID != "" && day < replay.start+replay.devEnd+28 {
			if got := asFloat(asMap(truth)["forecast"]); math.Abs(got-data.values[day]) > 1e-9 {
				t.Fatalf("day %d was settled as %v, not %v", day, got, data.values[day])
			}
			checked++
		}
	}
	if checked == 0 {
		t.Fatal("no holdout answer was checked")
	}
	events, lessons := outcomes(), curveLessonIDs(replay.learn.factory)
	if events >= replay.holdEnd || len(lessons) != 1 {
		t.Fatalf("%d outcomes and lessons %v", events, lessons)
	}
}

func TestLearningCurveExpiresALessonThatStoppedHelping(t *testing.T) {
	t.Parallel()
	// The bias ends a month into the holdout, right after the lesson is switched on.
	run := replayCurve(t, openCurveFactory(t), LearningCurveRequest{
		Scenario: "recent", Months: 11, data: wavySeries(56 + 308), predict: lowUntil(56 + 168),
	})
	if asFloat(run.Expiry["applications"]) == 0 || run.Expiry["expired_at"] == "" {
		t.Fatalf("the stale lesson was never used or never expired: %#v %v", run.Expiry, run.Events)
	}
	release := asMap(run.Summary["release_test"])
	if curveMAE(release, "learning") != curveMAE(release, "frozen") {
		t.Fatalf("an expired lesson still changes forecasts: %#v", release)
	}
}

func TestLearningCurveRefusesALessonThatDoesNotHold(t *testing.T) {
	t.Parallel()
	// Low on the first days only, so the holdout shows no bias.
	run := replayCurve(t, openCurveFactory(t), LearningCurveRequest{
		Scenario: "recent", data: wavySeries(56 + 168), predict: lowUntil(56 + 10),
	})
	if len(run.LearningLessons) != 1 || asFloat(run.Expiry["applications"]) != 0 {
		t.Fatalf("lessons %v expiry %#v", run.LearningLessons, run.Expiry)
	}
	if run.Summary["mae_delta"] != 0.0 {
		t.Fatalf("mae delta %v", run.Summary["mae_delta"])
	}
}

func TestFutureMutationCatchesAForecastThatLooksAhead(t *testing.T) {
	t.Parallel()
	for name, peek := range map[string]curvePredictor{
		"a later day": func(data curveData, day int) (float64, error) {
			return data.values[min(day+60, len(data.values)-1)], nil
		},
		"only on release-test days": func(data curveData, day int) (float64, error) {
			if day >= 56+150 {
				return data.values[day], nil
			}
			return data.values[day-7], nil
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			run := replayCurve(t, openCurveFactory(t), LearningCurveRequest{Scenario: "recent", data: wavySeries(56 + 168), predict: peek})
			if run.FutureMutationOK {
				t.Fatal("a leaking forecast passed")
			}
		})
	}
}

func TestLearningCurveResumeMatchesUninterrupted(t *testing.T) {
	t.Parallel()
	f, dir := openCurveFactory(t), t.TempDir()
	// The real forecaster and series, because a resumed run has only its stored request.
	full := replayCurve(t, f, LearningCurveRequest{Dataset: "household-power", Scenario: "regime", WorkDir: "full", OutputRoot: dir})
	part := replayCurve(t, f, LearningCurveRequest{Dataset: "household-power", Scenario: "regime", WorkDir: "part", OutputRoot: dir, StopAfter: 100})
	if part.Status != "running" || part.Step != 100 {
		t.Fatalf("partial %s at %d", part.Status, part.Step)
	}
	if _, err := f.RunLearningCurveReplay(LearningCurveRequest{ResumeID: part.ID, OutputRoot: t.TempDir()}); err == nil {
		t.Fatal("a stored directory outside the allowed root was used")
	}
	resumed := replayCurve(t, f, LearningCurveRequest{ResumeID: part.ID, WorkDir: "part", OutputRoot: dir})
	if resumed.Status != "completed" || resumed.Dataset != "household-power" || !resumed.FutureMutationOK {
		t.Fatalf("resumed %#v", resumed)
	}
	for i := range full.Monthly {
		for _, side := range []string{"learning", "frozen", "baseline"} {
			if a, b := curveMAE(full.Monthly[i], side), curveMAE(resumed.Monthly[i], side); a != b {
				t.Errorf("month %d %s: %v and %v", i+1, side, a, b)
			}
		}
	}
	for _, name := range append(append([]string{}, full.LearningLessons...), resumed.LearningLessons...) {
		if !strings.HasPrefix(name, "les_") {
			t.Errorf("lesson %q", name)
		}
	}
}

func TestGeneralityReportPersists(t *testing.T) {
	f, err := Open(filepath.Join(t.TempDir(), "gen.db"), providers.NewOffline(), clock.NewFrozen())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = f.Close() })
	report, err := f.RunGeneralityEval(GeneralityRequest{Root: filepath.Join("..", "..", "benchmarks", "phase13", "domains")})
	if err != nil {
		t.Fatal(err)
	}
	if report.Formula == "" || report.NNonRetail < 4 {
		t.Fatalf("report %#v", report)
	}
	got, err := f.GetGenerality(report.ID)
	if err != nil || got.ID != report.ID {
		t.Fatalf("get %#v %v", got, err)
	}
}
