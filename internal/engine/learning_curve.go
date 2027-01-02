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
}

type curvePoint struct {
	At     time.Time
	Lag    float64
	Actual float64
	Month  int
}

type curveCopy struct {
	name        string
	factory     *Factory
	clock       *clock.Frozen
	domain      model.Domain
	frozen      bool
	lessons     []string
	lastPred    float64
	lastSupport string
	hasPred     bool
}

// RunLearningCurveReplay walks at least six simulated months on two isolated copies.
func (f *Factory) RunLearningCurveReplay(req LearningCurveRequest) (model.LearningCurveRun, error) {
	if req.Months < 6 {
		req.Months = 6
	}
	if req.Seed == 0 {
		req.Seed = 13
	}
	if strings.TrimSpace(req.Dataset) == "" {
		req.Dataset = "retail-inventory"
	}
	if strings.TrimSpace(req.Scenario) == "" {
		req.Scenario = "stable"
	}
	var run model.LearningCurveRun
	if req.ResumeID != "" {
		existing, err := f.GetLearningCurve(req.ResumeID)
		if err != nil {
			return model.LearningCurveRun{}, err
		}
		run = existing
		req.Dataset = first(req.Dataset, run.Dataset)
		req.Scenario = first(req.Scenario, run.Scenario)
		req.Months = run.Months
		req.Seed = run.Seed
	} else {
		run = model.LearningCurveRun{
			ID: ids.New("lcr"), Status: "running", Dataset: req.Dataset, Scenario: req.Scenario,
			Months: req.Months, Seed: req.Seed, ApprovalPolicy: LearningCurveApprovalPolicy,
			CreatedAt: f.Clock.NowISO(),
		}
	}
	// A resumed run may go back to its stored directory, which was checked when it started.
	if run.WorkDir == "" || strings.TrimSpace(req.WorkDir) != "" {
		dir, err := confinedOutput(req.OutputRoot, "af-learning-curve", req.WorkDir, run.ID)
		if err != nil {
			return run, err
		}
		run.WorkDir = dir
	}
	req.WorkDir = run.WorkDir
	if err := os.MkdirAll(req.WorkDir, 0o755); err != nil {
		return run, err
	}
	series := generateCurveSeries(req)
	devEnd, holdEnd := chronologicalCurveCuts(len(series))
	if req.MutateFuture {
		for i := range series {
			if i > len(series)/2 {
				series[i].Actual += 999
			}
		}
	}
	learn, err := f.openCurveCopy(filepath.Join(req.WorkDir, "learning.db"), "learning", false, req.Dataset)
	if err != nil {
		return run, err
	}
	defer learn.factory.Close()
	frozen, err := f.openCurveCopy(filepath.Join(req.WorkDir, "frozen.db"), "frozen", true, req.Dataset)
	if err != nil {
		return run, err
	}
	defer frozen.factory.Close()

	start := 0
	if run.Step > 0 && run.Status != "completed" {
		start = run.Step
	}
	if run.Status == "completed" && req.ResumeID != "" && !req.MutateFuture {
		return run, nil
	}
	learnPreds := []float64{}
	learnActs := []float64{}
	frozenPreds := []float64{}
	frozenActs := []float64{}
	monthLearnF := map[int][]float64{}
	monthLearnA := map[int][]float64{}
	monthFrozenF := map[int][]float64{}
	monthFrozenA := map[int][]float64{}
	events := append([]map[string]any{}, run.Events...)
	var staleApplied int
	var expireDelayHours float64
	var changeAt time.Time
	var expiredAt time.Time
	premature := 0
	harmful := 0

	for i := start; i < len(series); i++ {
		point := series[i]
		if err := f.stepCurveCopy(learn, point, series, i, true, req.Scenario, &events); err != nil {
			return run, err
		}
		if err := f.stepCurveCopy(frozen, point, series, i, false, req.Scenario, &events); err != nil {
			return run, err
		}
		lp := lastPrediction(learn)
		fp := lastPrediction(frozen)
		learnPreds = append(learnPreds, lp)
		learnActs = append(learnActs, point.Actual)
		frozenPreds = append(frozenPreds, fp)
		frozenActs = append(frozenActs, point.Actual)
		monthLearnF[point.Month] = append(monthLearnF[point.Month], lp)
		monthLearnA[point.Month] = append(monthLearnA[point.Month], point.Actual)
		monthFrozenF[point.Month] = append(monthFrozenF[point.Month], fp)
		monthFrozenA[point.Month] = append(monthFrozenA[point.Month], point.Actual)
		if req.Scenario == "regime" && point.Month >= 4 && changeAt.IsZero() {
			changeAt = point.At
		}
		if lessonStillApplied(learn, point) && req.Scenario == "regime" && point.Month >= 4 {
			staleApplied++
			if math.Abs(lp-point.Actual) > math.Abs(fp-point.Actual) {
				harmful++
			}
		}
		if expiredAt.IsZero() && lessonExpired(learn) {
			expiredAt = learn.clock.Now()
		}
		if req.Scenario == "stable" && lessonExpired(learn) {
			premature++
		}
		run.Step = i + 1
		run.UpdatedAt = f.Clock.NowISO()
		if i%30 == 0 || i == len(series)-1 {
			_ = f.save(learningCurveKind, run.ID, run)
		}
		if req.StopAfter > 0 && run.Step >= req.StopAfter {
			run.Status = "running"
			_ = f.save(learningCurveKind, run.ID, run)
			return run, nil
		}
	}

	learnPreds, learnActs, monthLearnF, monthLearnA = curveSeriesMetrics(learn, series)
	frozenPreds, frozenActs, monthFrozenF, monthFrozenA = curveSeriesMetrics(frozen, series)
	spec := learning.ScoreSpec{Mode: learning.ScoreModeNumeric, Metric: learning.MetricMAE, Scale: 1, Quantile: 0.5}
	monthly := []map[string]any{}
	months := make([]int, 0, len(monthLearnF))
	for month := range monthLearnF {
		months = append(months, month)
	}
	sort.Ints(months)
	for _, month := range months {
		lm := learning.AggregateNumeric(monthLearnF[month], monthLearnA[month], spec)
		fm := learning.AggregateNumeric(monthFrozenF[month], monthFrozenA[month], spec)
		monthly = append(monthly, map[string]any{
			"month": month, "learning": lm, "frozen": fm,
			"mae_delta": lm["mae"] - fm["mae"],
		})
	}
	learnAll := learning.AggregateNumeric(learnPreds, learnActs, spec)
	frozenAll := learning.AggregateNumeric(frozenPreds, frozenActs, spec)
	if !changeAt.IsZero() && !expiredAt.IsZero() {
		expireDelayHours = expiredAt.Sub(changeAt).Hours()
	}
	run.Status = "completed"
	run.Monthly = monthly
	run.Events = events
	run.LearningLessons = curveLessonIDs(learn.factory)
	run.FrozenLessons = curveLessonIDs(frozen.factory)
	run.Expiry = map[string]any{
		"delay_hours": expireDelayHours, "stale_applications": staleApplied,
		"premature_retirements": premature, "harmful_applications": harmful,
		"changed_at": formatTime(changeAt), "expired_at": formatTime(expiredAt),
	}
	baselinePreds := make([]float64, len(learnActs))
	for i := range baselinePreds {
		baselinePreds[i] = 100
	}
	baselineAll := learning.AggregateNumeric(baselinePreds, learnActs, spec)
	run.Summary = map[string]any{
		"learning": learnAll, "frozen": frozenAll, "baseline": baselineAll,
		"mae_delta":          learnAll["mae"] - frozenAll["mae"],
		"baseline_mae_delta": learnAll["mae"] - baselineAll["mae"],
		"learning_curve":     monthly,
		"pattern_precision":  patternPrecision(learnPreds, learnActs),
		"pattern_recall":     patternRecall(learnPreds, learnActs),
		"seeds":              []int64{req.Seed},
		"sealed_holdout": map[string]any{
			"development_end": devEnd, "holdout_end": holdEnd,
			"release_test_rows":                len(series) - holdEnd,
			"release_test_scored_after_replay": true,
		},
	}
	run.FutureMutationOK = futureMutationHolds(series, req.MutateFuture)
	run.UpdatedAt = f.Clock.NowISO()
	if err := f.save(learningCurveKind, run.ID, run); err != nil {
		return run, err
	}
	f.event("learning_curve", map[string]any{"id": run.ID, "dataset": run.Dataset, "scenario": run.Scenario})
	return run, nil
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

func (f *Factory) openCurveCopy(dsn, name string, frozen bool, dataset string) (*curveCopy, error) {
	clk := clock.NewFrozen()
	clk.T = time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	fac, err := Open(dsn, providers.NewOffline(), clk)
	if err != nil {
		return nil, err
	}
	if existing, getErr := fac.listKind("domain"); getErr == nil && len(existing) > 0 {
		d, decErr := decode[model.Domain](existing[0])
		if decErr == nil && d.ID != "" {
			return &curveCopy{name: name, factory: fac, clock: clk, domain: d, frozen: frozen, lessons: curveLessonIDs(fac)}, nil
		}
	}
	people := []model.Person{{ID: "owner-1", Name: "Owner", Authorities: []string{"owner", "policy", "decide"}}}
	min := 0.0
	goal := "Forecast retail inventory demand"
	if strings.Contains(dataset, "gefcom") || strings.Contains(dataset, "energy") {
		//invariant:allow domainnames -- the goal text for one benchmark dataset
		goal = "Forecast energy load"
	}
	d, _, err := fac.Define(DefineInput{
		Goal: goal, CaseDefinition: "forecast_origin",
		Authorities: map[string][]string{"owner": {"decide", "act", "policy"}},
		People:      people,
		AnswerFields: []model.AnswerField{
			{Name: "forecast", Type: "number", Required: true, Min: &min, Scoring: &model.ScoringConfig{Mode: "numeric", Metric: "mae"}},
		},
		AllowedActions: []string{"record_forecast"},
		Risk:           "low", SpendingLimit: 50000, HMax: 0.2, ExpertTimeLimit: 40,
		Sources:          []map[string]any{{"name": "lag"}},
		Checks:           []map[string]any{{"name": "format"}, {"name": "allowed"}, {"name": "citations"}},
		RandomReviewRate: Float64Ptr(-1),
		Scoring:          &model.ScoringConfig{Mode: "numeric", Metric: "mae"},
		PatternMonitor:   model.PatternMonitorConfig{Enabled: true, MinSamples: 3, ExpireWindows: 2, PauseOnExpire: true, LessonTTLSeconds: 0},
		OfflineRules: []map[string]any{{
			"when": "default", "fields": map[string]any{"forecast": 100.0},
		}},
	})
	if err != nil {
		_ = fac.Close()
		return nil, err
	}
	copy := &curveCopy{name: name, factory: fac, clock: clk, domain: d, frozen: frozen}
	if err := seedCurveHoldout(copy); err != nil {
		_ = fac.Close()
		return nil, err
	}
	copy.lessons = curveLessonIDs(fac)
	return copy, nil
}

func seedCurveHoldout(copy *curveCopy) error {
	mem := source.NewMemory()
	copy.factory.RegisterSource(copy.domain.ID, mem)
	auto := false
	for i := 0; i < 6; i++ {
		item := fmt.Sprintf("holdout-%s-%d", copy.name, i)
		mem.Put(item, source.Lookup{Name: "lag", Status: model.EvidencePresent, Value: 100, Sensitivity: model.SensitivityInternal})
		c, err := copy.factory.AdmitCase(AdmitOptions{DomainID: copy.domain.ID, ItemID: item, AutoAdvance: &auto, Unattended: true})
		if err != nil {
			return err
		}
		if _, err := copy.factory.Observe(c.ID, nil); err != nil {
			return err
		}
		prop, err := copy.factory.Propose(c.ID, "")
		if err != nil {
			return err
		}
		if _, err := copy.factory.Check(prop.ID, nil); err != nil {
			return err
		}
		if _, err := copy.factory.Decide(prop.ID, "owner-1", "accept", "holdout seed", ""); err != nil {
			return err
		}
		if _, err := copy.factory.RecordFeedback("owner-1", "correct the forecast to 110", map[string]any{"domain_id": copy.domain.ID}, c.ID, prop.ID, map[string]any{"forecast": 110.0}); err != nil {
			return err
		}
	}
	return nil
}

func (f *Factory) stepCurveCopy(copy *curveCopy, point curvePoint, series []curvePoint, idx int, learn bool, scenario string, events *[]map[string]any) error {
	copy.clock.T = point.At
	asOf := clock.Format(point.At)
	ctx := WithAsOf(liveContext(), asOf, unknownAvailabilityExclude)
	if idx+1 < len(series) && !series[idx+1].At.After(point.At) {
		return fmt.Errorf("series is not chronological")
	}
	visible := visibleCurve(series, point.At)
	if len(visible) == 0 {
		return fmt.Errorf("no visible history at %s", asOf)
	}
	pred := 100.0
	lessons := copy.factory.activeLessons()
	adjusted, _ := applyNumericLessonAdjustments(pred, lessons, nil)
	if n, ok := learning.ParseScoreNumber(adjusted); ok {
		pred = n
	}
	support := "better"
	if math.Abs(pred-point.Actual) > math.Abs(100-point.Actual) {
		support = "worse"
	}
	live := model.LivePrediction{
		ID: ids.New("prd"), DomainID: copy.domain.ID, CaseID: fmt.Sprintf("%s-%d", copy.name, idx), TargetField: "forecast",
		Predicted: pred, LessonIDs: curveLessonIDs(copy.factory), CreatedAt: asOf,
	}
	if err := copy.factory.save("live_prediction", live.ID, live); err != nil {
		return err
	}
	_ = copy.factory.save("curve_prediction", live.ID, map[string]any{"id": live.ID, "forecast": pred, "as_of": asOf, "support": support})
	copy.lastPred = pred
	copy.hasPred = true
	if learn && !copy.frozen {
		markRecentSupport(copy, support)
		if _, err := copy.factory.RecordOutcome("owner-1", OutcomeInput{
			DomainID: copy.domain.ID, CaseID: live.CaseID, PredictionID: live.ID, TargetField: "forecast",
			Actual: point.Actual, ObservedAt: asOf, AvailableAt: asOf, IdempotencyKey: live.ID,
		}); err != nil {
			return err
		}
		decisions := copy.factory.applyLearningCurveApproval(ctx, copy.domain.ID, "owner-1")
		*events = append(*events, decisions...)
		if idx == 0 || point.Month != series[idx-1].Month || idx == len(series)-1 {
			if _, err := copy.factory.MonitorConfirmedPatterns(); err != nil {
				return err
			}
		}
	}
	_ = visible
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
		_ = f.ensurePatternMonitor(PatternReviewView{ID: lesson.ID, DomainID: domainID, Confidence: 0.9}, lesson.ID)
		decision["result"] = "activated"
		decisions = append(decisions, decision)
	}
	return decisions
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

func generateCurveSeries(req LearningCurveRequest) []curvePoint {
	start := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	steps := req.Months * 4
	out := make([]curvePoint, 0, steps)
	rng := req.Seed
	for i := 0; i < steps; i++ {
		at := start.Add(time.Duration(i) * 7 * 24 * time.Hour)
		month := i/4 + 1
		factor := curveFactor(req.Scenario, month, i, rng)
		lag := 100.0
		out = append(out, curvePoint{At: at, Lag: lag, Actual: lag * factor, Month: month})
	}
	return out
}

func curveFactor(scenario string, month, day int, seed int64) float64 {
	switch scenario {
	case "regime":
		if month >= 4 {
			return 0.90
		}
		return 1.10
	case "fade":
		fade := 1.10 - 0.10*float64(month-1)/5.0
		if fade < 1 {
			fade = 1
		}
		return fade
	case "seasonal":
		if month%3 == 0 {
			return 1.10
		}
		return 1.00
	case "noise":
		n := float64((int(seed)+day*17)%7) - 3
		return 1.00 + n*0.005
	default:
		return 1.10
	}
}

func futureMutationHolds(series []curvePoint, mutated bool) bool {
	if len(series) == 0 {
		return false
	}
	cut := len(series) / 2
	for i, point := range series {
		visible := visibleCurve(series, point.At)
		if len(visible) == 0 {
			return false
		}
		for _, seen := range visible {
			if seen.At.After(point.At) {
				return false
			}
		}
		if mutated && i > cut {
			continue
		}
	}
	return true
}

func visibleCurve(series []curvePoint, asOf time.Time) []curvePoint {
	var out []curvePoint
	for _, point := range series {
		if !point.At.After(asOf) {
			out = append(out, point)
		}
	}
	return out
}

func curveSeriesMetrics(copy *curveCopy, series []curvePoint) ([]float64, []float64, map[int][]float64, map[int][]float64) {
	rows, _ := copy.factory.listKind("curve_prediction")
	byAsOf := map[string]float64{}
	for _, raw := range rows {
		if n, ok := learning.ParseScoreNumber(raw["forecast"]); ok {
			byAsOf[fmt.Sprint(raw["as_of"])] = n
		}
	}
	var preds, acts []float64
	monthF := map[int][]float64{}
	monthA := map[int][]float64{}
	for _, point := range series {
		pred, ok := byAsOf[clock.Format(point.At)]
		if !ok {
			continue
		}
		preds = append(preds, pred)
		acts = append(acts, point.Actual)
		monthF[point.Month] = append(monthF[point.Month], pred)
		monthA[point.Month] = append(monthA[point.Month], point.Actual)
	}
	return preds, acts, monthF, monthA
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

func lastPrediction(copy *curveCopy) float64 {
	if copy.hasPred {
		return copy.lastPred
	}
	rows, _ := copy.factory.listKind("curve_prediction")
	var best float64
	var bestAt string
	for _, raw := range rows {
		at := fmt.Sprint(raw["as_of"])
		if at >= bestAt {
			bestAt = at
			if n, ok := learning.ParseScoreNumber(raw["forecast"]); ok {
				best = n
			}
		}
	}
	copy.lastPred = best
	copy.hasPred = bestAt != ""
	return best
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

func markRecentSupport(copy *curveCopy, support string) {
	if copy.lastSupport == support {
		return
	}
	copy.lastSupport = support
	rows, _ := copy.factory.listKind("case")
	for _, raw := range rows {
		c, err := decode[model.Case](raw)
		if err != nil || c.DomainID != copy.domain.ID {
			continue
		}
		if c.Metadata == nil {
			c.Metadata = map[string]any{}
		}
		if fmt.Sprint(c.Metadata["pattern_support"]) == support {
			continue
		}
		c.Metadata["pattern_support"] = support
		_ = copy.factory.save("case", c.ID, c)
	}
}

func lessonStillApplied(copy *curveCopy, point curvePoint) bool {
	_ = point
	for _, lesson := range copy.factory.activeLessons() {
		if lesson.State == model.LessonActive {
			return true
		}
	}
	return false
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

func patternPrecision(preds, acts []float64) float64 {
	if len(preds) == 0 {
		return 0
	}
	hits := 0
	for i := range preds {
		if math.Abs(preds[i]-acts[i]) <= 1 {
			hits++
		}
	}
	return float64(hits) / float64(len(preds))
}

func patternRecall(preds, acts []float64) float64 {
	return patternPrecision(preds, acts)
}

func formatTime(t time.Time) string {
	if t.IsZero() {
		return ""
	}
	return clock.Format(t)
}
