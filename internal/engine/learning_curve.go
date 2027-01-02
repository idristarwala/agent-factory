package engine

import (
	"context"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/idristarwala/agent-factory/internal/clock"
	"github.com/idristarwala/agent-factory/internal/ids"
	"github.com/idristarwala/agent-factory/internal/learning"
	"github.com/idristarwala/agent-factory/internal/model"
	"github.com/idristarwala/agent-factory/internal/providers"
	"github.com/idristarwala/agent-factory/internal/source"
)

const (
	LearningCurveApprovalPolicy = "governed_assess"
	learningCurveKind           = "learning_curve"
)

// LearningCurveRequest starts or resumes a chronological replay.
type LearningCurveRequest struct {
	Dataset      string `json:"dataset"`
	Scenario     string `json:"scenario"`
	Months       int    `json:"months"`
	Seed         int64  `json:"seed"`
	ResumeID     string `json:"resume_id"`
	WorkDir      string `json:"work_dir"`
	MutateFuture bool   `json:"mutate_future"`
	StopAfter    int    `json:"stop_after"`
	// OutputRoot is set by trusted callers only. WorkDir must stay inside it.
	OutputRoot string `json:"-"`

	// Tests may replace the series and the forecaster.
	data    *curveData
	predict curvePredictor
}

// curveRow is one forecast of one copy. The run is scored from these rows, so
// a resumed run scores the same as one that never stopped.
type curveRow struct {
	ID           string  `json:"id"`
	Day          int     `json:"day"`
	PredictionID string  `json:"prediction_id"`
	Raw          float64 `json:"raw"`
	Forecast     float64 `json:"forecast"`
	LessonActive bool    `json:"lesson_active"`
	Expired      bool    `json:"expired"`
}

type curveCopy struct {
	factory *Factory
	clock   *clock.Frozen
	source  *source.Memory
	domain  model.Domain
	frozen  bool
}

// curveReplay walks one copy pair through the replay days.
type curveReplay struct {
	data            curveData
	start, days     int
	devEnd, holdEnd int
	predict         curvePredictor
	learn, frozen   *curveCopy
}

// RunLearningCurveReplay walks at least six months of a real daily series on
// two isolated copies. The learning copy finds a lesson on the development
// days, checks it on the holdout days, and learns nothing from the release-test
// days. The frozen copy never learns.
func (f *Factory) RunLearningCurveReplay(req LearningCurveRequest) (model.LearningCurveRun, error) {
	var run model.LearningCurveRun
	if req.ResumeID != "" {
		existing, err := f.GetLearningCurve(req.ResumeID)
		if err != nil {
			return model.LearningCurveRun{}, err
		}
		run = existing
		if run.Status == "completed" {
			return run, nil
		}
		req.Dataset, req.Scenario, req.Months, req.Seed = run.Dataset, run.Scenario, run.Months, run.Seed
		req.MutateFuture = run.MutatedFuture
	} else {
		req.Dataset = first(strings.TrimSpace(req.Dataset), "online-retail")
		req.Scenario = first(strings.TrimSpace(req.Scenario), "stable")
		req.Months = max(req.Months, 6)
		if req.Seed == 0 {
			req.Seed = 13
		}
		run = model.LearningCurveRun{
			ID: ids.New("lcr"), Status: "running", Dataset: req.Dataset, Scenario: req.Scenario,
			Months: req.Months, Seed: req.Seed, ApprovalPolicy: LearningCurveApprovalPolicy,
			MutatedFuture: req.MutateFuture, CreatedAt: f.Clock.NowISO(),
		}
	}
	replay, err := planCurveReplay(req)
	if err != nil {
		return run, f.refuse("LearningCurve", err.Error())
	}
	// A resumed run goes back to its stored directory. It is checked again, because
	// the allowed root can be narrower now than when the run started.
	requested := first(run.WorkDir, req.WorkDir)
	if requested == filepath.Join(os.TempDir(), "af-learning-curve", run.ID) {
		requested = ""
	}
	if run.WorkDir, err = confinedOutput(req.OutputRoot, "af-learning-curve", requested, run.ID); err != nil {
		return run, err
	}
	if err := os.MkdirAll(run.WorkDir, 0o755); err != nil {
		return run, err
	}
	if err := replay.open(run.WorkDir, run.ID); err != nil {
		return run, err
	}
	defer replay.close()

	for day := run.Step; day < replay.days; day++ {
		decisions, err := replay.step(day)
		if err != nil {
			return run, err
		}
		run.Events = append(run.Events, decisions...)
		run.Step = day + 1
		run.UpdatedAt = f.Clock.NowISO()
		if err := f.save(learningCurveKind, run.ID, run); err != nil {
			return run, err
		}
		if req.StopAfter > 0 && run.Step >= req.StopAfter {
			return run, nil
		}
	}

	if err := replay.score(&run); err != nil {
		return run, err
	}
	run.FutureMutationOK, err = replay.futureStaysHidden(run.WorkDir, run.ID, req.Seed)
	if err != nil {
		return run, err
	}
	run.Status = "completed"
	run.UpdatedAt = f.Clock.NowISO()
	if err := f.save(learningCurveKind, run.ID, run); err != nil {
		return run, err
	}
	f.event("learning_curve", map[string]any{"id": run.ID, "dataset": run.Dataset, "scenario": run.Scenario})
	return run, nil
}

func planCurveReplay(req LearningCurveRequest) (*curveReplay, error) {
	r := &curveReplay{days: req.Months * curveMonthDays, predict: req.predict}
	if r.predict == nil {
		r.predict = forecastCurveDay
	}
	if req.data != nil {
		r.data = *req.data
	} else {
		data, err := loadCurveData(req.Dataset)
		if err != nil {
			return nil, err
		}
		r.data = data
	}
	start, err := curveWindow(r.data, req.Scenario, r.days)
	if err != nil {
		return nil, err
	}
	r.start = start
	r.devEnd, r.holdEnd = chronologicalCurveCuts(r.days)
	if req.MutateFuture {
		r.data = mutateCurve(r.data, r.start+r.holdEnd, req.Seed)
	}
	return r, nil
}

func (r *curveReplay) open(dir, name string) error {
	learn, err := r.openCopy(filepath.Join(dir, name+"-learning.db"), false)
	if err != nil {
		return err
	}
	frozen, err := r.openCopy(filepath.Join(dir, name+"-frozen.db"), true)
	if err != nil {
		_ = learn.factory.Close()
		return err
	}
	r.learn, r.frozen = learn, frozen
	return nil
}

func (r *curveReplay) close() {
	_ = r.learn.factory.Close()
	_ = r.frozen.factory.Close()
}

func (r *curveReplay) actual(day int) float64 { return r.data.values[r.start+day] }

func (r *curveReplay) at(day int) time.Time { return r.data.at(r.start + day) }

// step first lets the learning copy see what happened yesterday and then asks
// both copies for today's forecast.
func (r *curveReplay) step(day int) ([]map[string]any, error) {
	r.learn.clock.T, r.frozen.clock.T = r.at(day), r.at(day)
	var decisions []map[string]any
	if yesterday := day - 1; yesterday >= 0 && yesterday < r.holdEnd {
		got, err := r.learnFrom(yesterday)
		if err != nil {
			return nil, err
		}
		decisions = got
	}
	raw, err := r.predict(r.data, r.start+day)
	if err != nil {
		return nil, err
	}
	for _, copy := range []*curveCopy{r.learn, r.frozen} {
		if err := copy.forecast(day, raw); err != nil {
			return nil, err
		}
	}
	return decisions, nil
}

func (c *curveCopy) forecast(day int, raw float64) error {
	row := curveRow{ID: fmt.Sprintf("day-%04d", day), Day: day, PredictionID: ids.New("prd"), Raw: raw, Forecast: raw}
	if lessons := c.factory.activeLessons(); len(lessons) > 0 {
		adjusted, _ := applyNumericLessonAdjustments(raw, lessons, nil)
		if n, ok := learning.ParseScoreNumber(adjusted); ok {
			row.Forecast = n
		}
		row.LessonActive = true
	}
	row.Expired = lessonExpired(c)
	live := model.LivePrediction{
		ID: row.PredictionID, DomainID: c.domain.ID, CaseID: row.ID, TargetField: "forecast",
		Predicted: row.Forecast, RawPredicted: raw, CreatedAt: c.factory.Clock.NowISO(),
	}
	if err := c.factory.save("live_prediction", live.ID, live); err != nil {
		return err
	}
	return c.factory.save("curve_prediction", row.ID, row)
}

// learnFrom shows the learning copy one finished day. Development days may
// start a lesson. Holdout days only check it, so the days that suggested a
// lesson never vouch for it.
func (r *curveReplay) learnFrom(day int) ([]map[string]any, error) {
	c := r.learn
	rows, err := c.rows()
	if err != nil {
		return nil, err
	}
	if day >= len(rows) {
		return nil, fmt.Errorf("no forecast to compare with day %d", day)
	}
	row := rows[day]
	if day < r.devEnd {
		_, err := c.recordOutcome(row, r.actual(day))
		return nil, err
	}
	if err := c.settle(row, r.actual(day)); err != nil {
		return nil, err
	}
	if (day+1)%curveMonthDays != 0 && day != r.holdEnd-1 {
		return nil, nil
	}
	ctx := WithAsOf(liveContext(), c.factory.Clock.NowISO(), unknownAvailabilityExclude)
	decisions := c.factory.applyLearningCurveApproval(ctx, c.domain.ID, "owner-1")
	_, err = c.factory.MonitorConfirmedPatterns()
	return decisions, err
}

func (c *curveCopy) recordOutcome(row curveRow, actual float64) (model.LiveOutcome, error) {
	now := c.factory.Clock.NowISO()
	return c.factory.RecordOutcome("owner-1", OutcomeInput{
		DomainID: c.domain.ID, CaseID: row.ID, PredictionID: row.PredictionID, TargetField: "forecast",
		Actual: actual, ObservedAt: now, AvailableAt: now, IdempotencyKey: row.ID,
	})
}

// settle runs a holdout day through the normal case path. Until the lesson is
// switched on, what really happened becomes the accepted answer, so the lesson
// has cases to be checked on. After that the day is scored as a live outcome.
func (c *curveCopy) settle(row curveRow, actual float64) error {
	c.source.Put(row.ID, source.Lookup{Name: "forecast", Status: model.EvidencePresent, Value: row.Raw, Sensitivity: model.SensitivityInternal})
	auto := false
	cs, err := c.factory.AdmitCase(AdmitOptions{DomainID: c.domain.ID, ItemID: row.ID, AutoAdvance: &auto, Unattended: true})
	if err != nil {
		return err
	}
	if _, err := c.factory.Observe(cs.ID, nil); err != nil {
		return err
	}
	prop, err := c.factory.Propose(cs.ID, "")
	if err != nil {
		return err
	}
	if _, err := c.factory.Check(prop.ID, nil); err != nil {
		return err
	}
	if _, err := c.factory.Decide(prop.ID, "owner-1", "accept", "forecast of the day", ""); err != nil {
		return err
	}
	if row.LessonActive {
		if _, err := c.recordOutcome(row, actual); err != nil {
			return err
		}
	} else if _, err := c.factory.RecordFeedback("owner-1", "this is what the day came to", map[string]any{"domain_id": c.domain.ID}, cs.ID, prop.ID, map[string]any{"forecast": actual}); err != nil {
		return err
	}
	adjusted, ok := c.withLesson(row.Raw)
	if !ok {
		return nil
	}
	settled, err := c.factory.getCase(cs.ID)
	if err != nil {
		return err
	}
	if settled.Metadata == nil {
		settled.Metadata = map[string]any{}
	}
	settled.Metadata["pattern_support"] = "worse"
	if math.Abs(adjusted-actual) < math.Abs(row.Raw-actual) {
		settled.Metadata["pattern_support"] = "better"
	}
	return c.factory.save("case", settled.ID, settled)
}

// withLesson gives the forecast that the copy's own lesson would make, whether
// or not the lesson is switched on yet.
func (c *curveCopy) withLesson(raw float64) (float64, bool) {
	rows, _ := c.factory.listKind("lesson")
	for _, item := range rows {
		lesson, err := decode[model.Lesson](item)
		if err != nil || lesson.Provenance != "live_outcome" {
			continue
		}
		adjusted, _ := applyNumericLessonAdjustments(raw, []model.Lesson{lesson}, nil)
		return learning.ParseScoreNumber(adjusted)
	}
	return 0, false
}

func (c *curveCopy) rows() ([]curveRow, error) {
	raw, err := c.factory.listKind("curve_prediction")
	if err != nil {
		return nil, err
	}
	out := make([]curveRow, 0, len(raw))
	for _, item := range raw {
		row, err := decode[curveRow](item)
		if err != nil {
			return nil, err
		}
		out = append(out, row)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Day < out[j].Day })
	return out, nil
}

// futureStaysHidden replays the learning days a second time on a series whose
// release-test days are different. Every forecast up to the first of those days
// must come out the same. Later forecasts are checked one by one: each is made
// again with that day and everything after it changed.
func (r *curveReplay) futureStaysHidden(dir, name string, seed int64) (bool, error) {
	before, err := r.learn.rows()
	if err != nil {
		return false, err
	}
	second := *r
	second.data = mutateCurve(r.data, r.start+r.holdEnd, seed+1)
	name += "-changed-future"
	if err := second.open(dir, name); err != nil {
		return false, err
	}
	defer func() {
		second.close()
		for _, copy := range []string{"-learning.db", "-frozen.db"} {
			_ = os.Remove(filepath.Join(dir, name+copy))
		}
	}()
	for day := 0; day <= r.holdEnd; day++ {
		if _, err := second.step(day); err != nil {
			return false, err
		}
	}
	after, err := second.learn.rows()
	if err != nil {
		return false, err
	}
	if !sameForecasts(before, after) {
		return false, nil
	}
	for day := r.holdEnd + 1; day < r.days; day++ {
		raw, err := r.predict(mutateCurve(r.data, r.start+day, seed+int64(day)), r.start+day)
		if err != nil {
			return false, err
		}
		if raw != before[day].Raw {
			return false, nil
		}
	}
	return true, nil
}

// sameForecasts compares the days that both replays made.
func sameForecasts(before, after []curveRow) bool {
	if len(after) == 0 || len(after) > len(before) {
		return false
	}
	for i, row := range after {
		if row.Day != before[i].Day || row.Raw != before[i].Raw || row.Forecast != before[i].Forecast {
			return false
		}
	}
	return true
}

func (r *curveReplay) score(run *model.LearningCurveRun) error {
	learned, err := r.learn.rows()
	if err != nil {
		return err
	}
	frozen, err := r.frozen.rows()
	if err != nil {
		return err
	}
	if len(learned) != r.days || len(frozen) != r.days {
		return fmt.Errorf("the replay has %d and %d forecasts for %d days", len(learned), len(frozen), r.days)
	}
	spec := learning.ScoreSpec{Mode: learning.ScoreModeNumeric, Metric: learning.MetricMAE, Scale: 1, Quantile: 0.5}
	// The baseline repeats the same weekday of the week before.
	block := func(from, to int) map[string]any {
		var learnF, frozenF, baseF, actuals []float64
		for day := from; day < to; day++ {
			learnF = append(learnF, learned[day].Forecast)
			frozenF = append(frozenF, frozen[day].Forecast)
			baseF = append(baseF, r.data.values[r.start+day-7])
			actuals = append(actuals, r.actual(day))
		}
		l := learning.AggregateNumeric(learnF, actuals, spec)
		z := learning.AggregateNumeric(frozenF, actuals, spec)
		b := learning.AggregateNumeric(baseF, actuals, spec)
		return map[string]any{
			"learning": l, "frozen": z, "baseline": b,
			"mae_delta": l["mae"] - z["mae"], "baseline_mae_delta": l["mae"] - b["mae"],
		}
	}
	run.Monthly = nil
	for month := 1; month <= r.days/curveMonthDays; month++ {
		row := block((month-1)*curveMonthDays, month*curveMonthDays)
		row["month"] = month
		run.Monthly = append(run.Monthly, row)
	}
	run.Summary = block(0, r.days)
	run.Summary["learning_curve"] = run.Monthly
	release := block(r.holdEnd, r.days)
	release["rows"] = r.days - r.holdEnd
	run.Summary["release_test"] = release
	run.Summary["period"] = map[string]any{"from": r.at(0).Format("2006-01-02"), "to": r.at(r.days - 1).Format("2006-01-02")}
	run.Summary["sealed_holdout"] = map[string]any{
		"development_end": r.devEnd, "holdout_end": r.holdEnd,
		"release_test_rows": r.days - r.holdEnd, "release_test_scored_after_replay": true,
	}
	run.LearningLessons = curveLessonIDs(r.learn.factory)
	run.FrozenLessons = curveLessonIDs(r.frozen.factory)
	run.Expiry = r.expiry(learned)
	return nil
}

// expiry reports how the lesson aged. A use after the development days, which
// taught the lesson, counts as stale.
func (r *curveReplay) expiry(rows []curveRow) map[string]any {
	applied, helped, stale, harmful := 0, 0, 0, 0
	var expiredAt time.Time
	changedAt := r.at(r.devEnd)
	for _, row := range rows {
		if row.Expired && expiredAt.IsZero() {
			expiredAt = r.at(row.Day)
		}
		if !row.LessonActive {
			continue
		}
		applied++
		worse := math.Abs(row.Forecast-r.actual(row.Day)) > math.Abs(row.Raw-r.actual(row.Day))
		if !worse {
			helped++
		}
		if row.Day >= r.devEnd {
			stale++
			if worse {
				harmful++
			}
		}
	}
	out := map[string]any{
		"applications": applied, "helpful_applications": helped,
		"stale_applications": stale, "harmful_applications": harmful,
		"changed_at": formatTime(changedAt), "expired_at": formatTime(expiredAt),
	}
	if !expiredAt.IsZero() {
		out["delay_hours"] = expiredAt.Sub(changedAt).Hours()
	}
	return out
}

func (f *Factory) GetLearningCurve(id string) (model.LearningCurveRun, error) {
	raw, err := f.Store.Get(learningCurveKind, id)
	if err != nil {
		return model.LearningCurveRun{}, err
	}
	if raw == nil {
		return model.LearningCurveRun{}, f.refuse("LearningCurve", "unknown learning-curve run")
	}
	return decode[model.LearningCurveRun](raw)
}

func (f *Factory) ListLearningCurves() ([]model.LearningCurveRun, error) {
	rows, err := f.listKind(learningCurveKind)
	if err != nil {
		return nil, err
	}
	out := make([]model.LearningCurveRun, 0, len(rows))
	for _, raw := range rows {
		item, err := decode[model.LearningCurveRun](raw)
		if err == nil && item.ID != "" {
			out = append(out, item)
		}
	}
	return out, nil
}

func (r *curveReplay) openCopy(dsn string, frozen bool) (*curveCopy, error) {
	clk := clock.NewFrozen()
	clk.T = r.at(0)
	fac, err := Open(dsn, providers.NewOffline(), clk)
	if err != nil {
		return nil, err
	}
	out := &curveCopy{factory: fac, clock: clk, source: source.NewMemory(), frozen: frozen}
	if existing, getErr := fac.listKind("domain"); getErr == nil && len(existing) > 0 {
		d, decErr := decode[model.Domain](existing[0])
		if decErr == nil && d.ID != "" {
			out.domain = d
			return out, out.restoreSource()
		}
	}
	least := 0.0
	// Errors are scored against the usual level, which only the days before the
	// replay may set.
	scale := curveMean(r.data.values[:r.start]) + 1e-9
	scoring := &model.ScoringConfig{Mode: "numeric", Metric: "mae", Scale: &scale}
	d, _, err := fac.Define(DefineInput{
		Goal: r.data.goal, CaseDefinition: "one day",
		Authorities: map[string][]string{"owner": {"decide", "act", "policy"}},
		People:      []model.Person{{ID: "owner-1", Name: "Owner", Authorities: []string{"owner", "policy", "decide"}}},
		AnswerFields: []model.AnswerField{
			{Name: "forecast", Type: "number", Required: true, Min: &least, Scoring: scoring},
		},
		AllowedActions: []string{"record_forecast"},
		Risk:           "low", SpendingLimit: 50000, HMax: 0.2, ExpertTimeLimit: 40,
		// The case answers with the engine's forecast, which is its only fact.
		Sources:          []map[string]any{{"name": "forecast"}},
		Checks:           []map[string]any{{"name": "format"}, {"name": "allowed"}, {"name": "citations"}},
		RandomReviewRate: Float64Ptr(-1),
		Scoring:          scoring,
		PatternMonitor:   model.PatternMonitorConfig{Enabled: true, MinSamples: 3, ExpireWindows: 2, PauseOnExpire: true, LessonTTLSeconds: 0},
	})
	if err != nil {
		_ = fac.Close()
		return nil, err
	}
	out.domain = d
	return out, out.restoreSource()
}

// restoreSource gives a reopened copy the forecasts that its cases cite.
func (c *curveCopy) restoreSource() error {
	c.factory.RegisterSource(c.domain.ID, c.source)
	rows, err := c.rows()
	if err != nil {
		_ = c.factory.Close()
		return err
	}
	for _, row := range rows {
		c.source.Put(row.ID, source.Lookup{Name: "forecast", Status: model.EvidencePresent, Value: row.Raw, Sensitivity: model.SensitivityInternal})
	}
	return nil
}

func (f *Factory) applyLearningCurveApproval(ctx context.Context, domainID, actorID string) []map[string]any {
	rows, _ := f.Store.Find("lesson", "domain_id", domainID)
	var decisions []map[string]any
	for _, raw := range rows {
		lesson, err := decode[model.Lesson](raw)
		if err != nil || lesson.State == model.LessonActive || lesson.State == model.LessonClosed || lesson.State == model.LessonPaused {
			continue
		}
		if lesson.Provenance != "live_outcome" && lesson.State != model.LessonCaptured {
			continue
		}
		if lesson.State == model.LessonUnderAssessment && lesson.Evidence != nil {
			if verdict := strings.ToLower(fmt.Sprint(lesson.Evidence["verdict"])); verdict == "failed" {
				continue
			}
		}
		decision := map[string]any{"lesson_id": lesson.ID, "policy": LearningCurveApprovalPolicy, "actor": actorID, "at": f.Clock.NowISO()}
		prepared, err := f.PrepareActivation(lesson.ID, actorID, model.LessonJudgment)
		if err != nil {
			decision["result"] = "prepare_refused"
			decision["reason"] = err.Error()
			decisions = append(decisions, decision)
			continue
		}
		if prepared.Effect == nil {
			prepared.Effect = map[string]any{}
		}
		if !curveAssessmentReusable(f, prepared) {
			if _, err := f.assessLessonWithOptions(ctx, lesson.ID, nil, nil, nil, nil, AssessOptions{HeldOut: true}); err != nil {
				decision["result"] = "assess_refused"
				decision["reason"] = err.Error()
				decisions = append(decisions, decision)
				continue
			}
		}
		preview, err := f.previewActivation(ctx, lesson.ID, nil, nil, nil, nil, nil, nil)
		if err != nil {
			decision["result"] = "preview_refused"
			decision["reason"] = err.Error()
			decisions = append(decisions, decision)
			continue
		}
		changed := stringSlice(preview["changed_settled_decisions"])
		if _, err := f.ActivateLesson(lesson.ID, actorID, changed); err != nil {
			decision["result"] = "activate_refused"
			decision["reason"] = err.Error()
			decisions = append(decisions, decision)
			continue
		}
		_ = f.ensurePatternMonitor(PatternReviewView{ID: lesson.ID, DomainID: domainID, Confidence: curveSupport(f, lesson.ID)}, lesson.ID)
		decision["result"] = "activated"
		decisions = append(decisions, decision)
	}
	return decisions
}

// curveSupport is the share of held-out cases that the lesson improved, among
// those it changed.
func curveSupport(f *Factory, lessonID string) float64 {
	lesson, err := f.getLesson(lessonID)
	if err != nil {
		return 0
	}
	fixed, broken := asFloat(lesson.Evidence["fixed"]), asFloat(lesson.Evidence["broken"])
	if fixed+broken == 0 {
		return 0
	}
	return fixed / (fixed + broken)
}

func chronologicalCurveCuts(n int) (int, int) {
	if n <= 0 {
		return 0, 0
	}
	devEnd := n / 2
	holdEnd := (3 * n) / 4
	if holdEnd < devEnd {
		holdEnd = devEnd
	}
	return devEnd, holdEnd
}

func curveAssessmentReusable(f *Factory, lesson model.Lesson) bool {
	if lesson.Evidence == nil {
		return false
	}
	verdict := strings.ToLower(fmt.Sprint(lesson.Evidence["verdict"]))
	if verdict != "passed" && verdict != "passed_no_regressions" && verdict != "supports" {
		return false
	}
	d, err := f.getDomain(lesson.DomainID)
	if err != nil {
		return false
	}
	cfg, err := f.getConfig(d.CurrentConfigurationID)
	if err != nil {
		return false
	}
	return f.assessmentFresh(lesson, d, cfg) == ""
}

func curveLessonIDs(f *Factory) []string {
	rows, _ := f.listKind("lesson")
	var idsOut []string
	for _, raw := range rows {
		lesson, err := decode[model.Lesson](raw)
		if err == nil && lesson.ID != "" {
			idsOut = append(idsOut, lesson.ID+":"+string(lesson.State))
		}
	}
	sort.Strings(idsOut)
	return idsOut
}

func lessonExpired(copy *curveCopy) bool {
	rows, _ := copy.factory.listKind("pattern_monitor")
	for _, raw := range rows {
		rec, err := decode[model.PatternMonitorRecord](raw)
		if err == nil && rec.State == model.PatternExpired {
			return true
		}
	}
	return false
}

func formatTime(t time.Time) string {
	if t.IsZero() {
		return ""
	}
	return clock.Format(t)
}
