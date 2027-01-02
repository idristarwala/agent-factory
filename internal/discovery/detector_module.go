package discovery

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"math"
	"regexp"
	"strings"
	"time"

	"github.com/idristarwala/agent-factory/internal/codemode"
	"github.com/idristarwala/agent-factory/internal/ids"
	"github.com/idristarwala/agent-factory/internal/model"
	"github.com/idristarwala/agent-factory/internal/source"
)

func mapsToRecords(rows []map[string]any) []Record {
	out := make([]Record, len(rows))
	for i, r := range rows {
		id := strings.TrimSpace(asString(r["id"]))
		if id == "" {
			id = fmt.Sprintf("rec-%d", i)
		}
		out[i] = Record{ID: id, Fields: r}
	}
	return out
}

func recordsToMaps(rows []Record) []map[string]any {
	out := make([]map[string]any, len(rows))
	for i, r := range rows {
		out[i] = r.Fields
	}
	return out
}

const (
	DetectorStatusActive     = "active"
	DetectorStatusRetired    = "retired"
	DetectorStatusSuperseded = "superseded"

	DetectorSplitChronological = "chronological"
	DetectorSplitEntityBlock   = "entity_block"
)

// DetectorBacktestResult captures the full validation and holdout backtest
// outcome for one candidate SQL or Starlark detector module.
type DetectorBacktestResult struct {
	Detector        model.PatternDetector `json:"detector"`
	Score           model.DetectorScore   `json:"score"`
	TrainFindings   []Pattern             `json:"train_findings,omitempty"`
	HoldoutFindings []Pattern             `json:"holdout_findings,omitempty"`
	Kept            bool                  `json:"kept"`
	Reason          string                `json:"reason,omitempty"`
}

// ValidateDetectorModule executes a candidate SQL or Starlark detector module on
// a small sample inside the read-only sandbox (not only parsing it).
func ValidateDetectorModule(ctx context.Context, det model.PatternDetector, d model.Domain, sample []map[string]any) ([]Pattern, error) {
	kind := strings.TrimSpace(det.Kind)
	if kind != "starlark" && kind != "sql" {
		return nil, fmt.Errorf("detector module kind must be starlark or sql, got %q", det.Kind)
	}
	if strings.TrimSpace(det.Mechanism) == "" {
		return nil, fmt.Errorf("detector module requires mechanism")
	}
	if strings.TrimSpace(det.Code) == "" {
		return nil, fmt.Errorf("detector module requires code")
	}
	if len(sample) > 12 {
		sample = sample[:12]
	}
	return ExecuteDetectorModule(ctx, det, d, sample)
}

// ExecuteDetectorModule runs one SQL or Starlark detector module inside the
// read-only sandbox with strict step, memory, row, and time budgets.
func ExecuteDetectorModule(ctx context.Context, det model.PatternDetector, d model.Domain, records []map[string]any) ([]Pattern, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	kind := strings.TrimSpace(det.Kind)
	measure := strings.TrimSpace(det.Metric)
	if measure == "" && len(d.PatternVocab.SliceKeys) > 0 {
		measure = d.PatternVocab.SliceKeys[0]
	}
	sliceKeys := append([]string{}, det.GroupBy...)
	if len(sliceKeys) == 0 {
		sliceKeys = append([]string{}, d.PatternVocab.SliceKeys...)
	}
	timeFields := append([]string{}, d.PatternVocab.TimeFields...)
	if len(timeFields) == 0 {
		timeFields = []string{"ts", "timestamp", "date"}
	}

	switch kind {
	case "sql":
		if err := source.ReadOnlySQL(det.Code); err != nil {
			return nil, fmt.Errorf("detector sql refused: %w", err)
		}
		schema, err := SQLSchemaFrom(records)
		if err != nil {
			return nil, err
		}
		rows, err := executeDiscoverySQLOnLoop(ctx, nil, det.Code, records, source.CatalogSQLMaxRows, schema)
		if err != nil {
			return nil, fmt.Errorf("detector sql execution failed: %w", err)
		}
		return patternsFromDetectorRows(rows, det, sliceKeys, measure), nil

	case "starlark":
		if strings.Contains(det.Code, "load(") {
			return nil, fmt.Errorf("detector starlark must not call load()")
		}
		if err := codemode.Parse(det.Code); err != nil {
			return nil, fmt.Errorf("detector starlark parse failed: %w", err)
		}
		if len(records) > source.CatalogSQLMaxRows {
			return nil, fmt.Errorf("detector starlark refuses more than %d rows", source.CatalogSQLMaxRows)
		}
		typed := starlarkReadyRecords(records)
		tables, schemaMaps, err := starlarkTables(records, timeFields)
		if err != nil {
			return nil, err
		}
		res, err := codemode.EvalPure(ctx, det.Code, map[string]any{
			"records":       typed,
			"tables":        tables,
			"table_schemas": schemaMaps,
			"slice_keys":    sliceKeys,
			"measure":       measure,
			"time_fields":   timeFields,
			"mechanism":     det.Mechanism,
		}, codemode.Limits{
			Timeout:   5 * time.Second,
			MaxSteps:  2_000_000,
			MemoryMB:  32,
			MaxRows:   source.CatalogSQLMaxRows,
			MaxScript: discoveryMaxScript,
			Analytics: true,
		})
		if err != nil {
			return nil, fmt.Errorf("detector starlark execution failed: %w", err)
		}
		raw := discoveryStarlarkValue(res.Value)
		if raw == nil {
			return nil, nil
		}
		if !usableDiscoveryResult(raw) {
			return nil, fmt.Errorf("detector starlark produced invalid result (expected list of finding dicts)")
		}
		return patternsFromDetectorRows(starlarkRowsToMaps(raw), det, sliceKeys, measure), nil

	default:
		return nil, fmt.Errorf("unsupported detector kind %q", det.Kind)
	}
}

func starlarkRowsToMaps(raw any) []map[string]any {
	switch t := raw.(type) {
	case []map[string]any:
		return t
	case []any:
		out := make([]map[string]any, 0, len(t))
		for _, item := range t {
			if m, ok := item.(map[string]any); ok {
				out = append(out, m)
			}
		}
		return out
	case map[string]any:
		return []map[string]any{t}
	default:
		return nil
	}
}

func patternsFromDetectorRows(rows []map[string]any, det model.PatternDetector, sliceKeys []string, measure string) []Pattern {
	out := make([]Pattern, 0, len(rows))
	for _, row := range rows {
		mech := strings.TrimSpace(asString(row["mechanism"]))
		if mech == "" {
			mech = det.Mechanism
		}
		sl := map[string]any{}
		if nested, ok := row["slice"].(map[string]any); ok {
			for k, v := range nested {
				if s := strings.TrimSpace(asString(v)); s != "" {
					sl[k] = s
				}
			}
		} else {
			for _, key := range sliceKeys {
				if v, ok := row[key]; ok {
					if s := strings.TrimSpace(asString(v)); s != "" {
						sl[key] = s
					}
				}
			}
		}
		m := strings.TrimSpace(asString(row["measure"]))
		if m == "" {
			m = measure
		}
		supportF, _ := asFloat(row["support"])
		effect, _ := asFloat(row["effect"])
		out = append(out, Pattern{
			Mechanism: mech,
			Slice:     sl,
			Measure:   m,
			Support:   int(supportF),
			Effect:    effect,
			Path:      "steward_detector",
		})
	}
	return out
}

var forbiddenLeakageTokens = []string{
	"ground_truth",
	"planted_case",
	"is_planted",
	"oracle_label",
	"answer_key",
	"holdout_label",
	"expected_label",
	"is_anomaly_gt",
}

// CheckDetectorLeakage rejects detectors that ignore records, hardcode answers,
// reference benchmark/oracle label columns, or embed specific record IDs.
func CheckDetectorLeakage(ctx context.Context, det model.PatternDetector, d model.Domain, records []map[string]any) error {
	lower := strings.ToLower(det.Code)
	for _, tok := range forbiddenLeakageTokens {
		if strings.Contains(lower, tok) {
			return fmt.Errorf("anti-leakage check failed: detector references forbidden label/oracle token %q", tok)
		}
	}

	// Reject detectors that hardcode specific record IDs from the dataset.
	seenIDs := map[string]bool{}
	for _, rec := range records {
		for _, idKey := range []string{"id", "case_id", "item_id", "record_id"} {
			if raw, ok := rec[idKey]; ok {
				s := strings.TrimSpace(asString(raw))
				if len(s) >= 6 && !seenIDs[s] {
					seenIDs[s] = true
					if strings.Contains(det.Code, `"`+s+`"`) || strings.Contains(det.Code, `'`+s+`'`) {
						return fmt.Errorf("anti-leakage check failed: detector embeds specific record id %q", s)
					}
				}
			}
		}
	}

	// 1. Empty-records test: a detector that emits findings with zero records ignores the data.
	emptyFound, err := ExecuteDetectorModule(ctx, det, d, []map[string]any{})
	if err == nil && len(emptyFound) > 0 {
		return fmt.Errorf("anti-leakage check failed: detector ignores records and emitted %d finding(s) on empty input", len(emptyFound))
	}

	// 2. Constant-null test: replace all numeric measures with a flat constant (1.0)
	// across the same rows; a genuine detector should not emit identical hardcoded hits.
	if len(records) >= 4 {
		origFound, origErr := ExecuteDetectorModule(ctx, det, d, records)
		if origErr == nil && len(origFound) > 0 {
			flat := make([]map[string]any, len(records))
			for i, rec := range records {
				cp := make(map[string]any, len(rec))
				for k, v := range rec {
					switch v.(type) {
					case float64, float32, int, int64:
						cp[k] = 1.0
					default:
						cp[k] = v
					}
				}
				flat[i] = cp
			}
			flatFound, flatErr := ExecuteDetectorModule(ctx, det, d, flat)
			if flatErr == nil && len(flatFound) == len(origFound) && samePatternSlices(origFound, flatFound) {
				return fmt.Errorf("anti-leakage check failed: detector emitted identical findings on flat constant null data (likely hardcoded)")
			}
		}
	}
	return nil
}

func samePatternSlices(a, b []Pattern) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i].Mechanism != b[i].Mechanism || len(a[i].Slice) != len(b[i].Slice) {
			return false
		}
		for k, v := range a[i].Slice {
			if b[i].Slice[k] != v {
				return false
			}
		}
	}
	return true
}

var sqlFromRe = regexp.MustCompile(`(?i)\bfrom\s+[a-z0-9_"` + "`" + `]+`)

// CheckDetectorFaithfulness verifies that the generated SQL or Starlark code
// actually reads the dataset, references its declared metric/slice columns, and
// implements the stated analytical mechanism.
func CheckDetectorFaithfulness(det model.PatternDetector) error {
	code := strings.TrimSpace(det.Code)
	lower := strings.ToLower(code)
	kind := strings.TrimSpace(det.Kind)

	if kind == "starlark" {
		if !strings.Contains(lower, "records") && !strings.Contains(lower, "tables") {
			return fmt.Errorf("faithfulness check failed: starlark detector must read records or tables")
		}
	} else if kind == "sql" {
		if !sqlFromRe.MatchString(code) {
			return fmt.Errorf("faithfulness check failed: sql detector must query a table with FROM")
		}
	}

	if metric := strings.TrimSpace(strings.ToLower(det.Metric)); metric != "" {
		if !strings.Contains(lower, metric) && !strings.Contains(lower, "measure") {
			return fmt.Errorf("faithfulness check failed: detector code does not reference declared metric %q", det.Metric)
		}
	}

	mech := strings.ToLower(strings.TrimSpace(det.Mechanism))
	switch {
	case strings.Contains(mech, "phantom_inventory"):
		usesBuiltin := strings.Contains(lower, "retail.phantom_inventory")
		cleaned := strings.ReplaceAll(lower, "phantom_inventory", "")
		hasStock := usesBuiltin || containsAny(cleaned, "on_hand", "inventory", "stock")
		hasSales := usesBuiltin || containsAny(cleaned, "sales", "sold", "units", "qty", "zero")
		if !hasStock || !hasSales {
			return fmt.Errorf("faithfulness check failed: phantom_inventory detector must check both inventory/on-hand stock and sales/zero runs")
		}
	case strings.Contains(mech, "zero_run"):
		if !containsAny(lower, "== 0", "<= 0", "zero", "run", "streak", "phantom_inventory") {
			return fmt.Errorf("faithfulness check failed: zero_run detector must test for zero values or runs")
		}
	case strings.Contains(mech, "regime_shift") || strings.Contains(mech, "level_shift") || strings.Contains(mech, "mean_shift") || strings.Contains(mech, "trend_shift"):
		if !containsAny(lower, "mean", "avg", "before", "after", "half", "split", "changepoint", "shift", "period", "time", "date", "ts", "window") {
			return fmt.Errorf("faithfulness check failed: %s detector must compare levels or trends across time/windows", det.Mechanism)
		}
	case strings.Contains(mech, "seasonality"):
		if !containsAny(lower, "season", "week", "day", "period", "std", "stdev", "var", "cycle", "swing", "stl", "acf") {
			return fmt.Errorf("faithfulness check failed: seasonality detector must test periodic or variance changes")
		}
	}
	return nil
}

func containsAny(haystack string, needles ...string) bool {
	for _, n := range needles {
		if strings.Contains(haystack, n) {
			return true
		}
	}
	return false
}

// BacktestDetectorModule splits records with a chronological or entity-block
// holdout (never interleaved i%10 >= 7), validates execution in the sandbox,
// runs anti-leakage and faithfulness checks, and scores train vs holdout lift.
func BacktestDetectorModule(ctx context.Context, det model.PatternDetector, d model.Domain, records []map[string]any, baselineScore float64, now string) (DetectorBacktestResult, error) {
	if len(records) < 6 {
		return DetectorBacktestResult{}, fmt.Errorf("detector backtest requires at least 6 records, got %d", len(records))
	}

	// 1. Chronological or entity-block split (never interleaved).
	split, splitKind, err := strictDetectorHoldoutSplit(records, d)
	if err != nil {
		return DetectorBacktestResult{}, err
	}
	trainRows := recordsToMaps(split.Discovery)
	holdoutRows := recordsToMaps(split.Holdout)

	// 2. Real sandbox execution dry-run on a small sample of training records.
	if _, err := ValidateDetectorModule(ctx, det, d, trainRows); err != nil {
		return DetectorBacktestResult{
			Detector: det,
			Score:    model.DetectorScore{Version: det.Version, BaselineScore: baselineScore, HoldoutSplit: splitKind, EvaluatedAt: now, Kept: false, Reason: err.Error()},
			Kept:     false,
			Reason:   err.Error(),
		}, nil
	}

	// 3. Implementation faithfulness check.
	if err := CheckDetectorFaithfulness(det); err != nil {
		return DetectorBacktestResult{
			Detector: det,
			Score:    model.DetectorScore{Version: det.Version, BaselineScore: baselineScore, HoldoutSplit: splitKind, EvaluatedAt: now, Kept: false, Reason: err.Error()},
			Kept:     false,
			Reason:   err.Error(),
		}, nil
	}

	// 4. Anti-leakage check on training records only (never touch holdout here).
	if err := CheckDetectorLeakage(ctx, det, d, trainRows); err != nil {
		return DetectorBacktestResult{
			Detector: det,
			Score:    model.DetectorScore{Version: det.Version, BaselineScore: baselineScore, HoldoutSplit: splitKind, EvaluatedAt: now, Kept: false, Reason: err.Error()},
			Kept:     false,
			Reason:   err.Error(),
		}, nil
	}

	// 5. Execute on training and holdout splits and score verified lift.
	trainFindings, err := ExecuteDetectorModule(ctx, det, d, trainRows)
	if err != nil {
		return DetectorBacktestResult{
			Detector: det,
			Score:    model.DetectorScore{Version: det.Version, BaselineScore: baselineScore, HoldoutSplit: splitKind, EvaluatedAt: now, Kept: false, Reason: err.Error()},
			Kept:     false,
			Reason:   err.Error(),
		}, nil
	}
	holdoutFindings, err := ExecuteDetectorModule(ctx, det, d, holdoutRows)
	if err != nil {
		return DetectorBacktestResult{
			Detector: det,
			Score:    model.DetectorScore{Version: det.Version, BaselineScore: baselineScore, HoldoutSplit: splitKind, EvaluatedAt: now, Kept: false, Reason: err.Error()},
			Kept:     false,
			Reason:   err.Error(),
		}, nil
	}

	measure := first(strings.TrimSpace(det.Metric), inferMeasure(Request{}, records, d.PatternVocab))
	trainScore := scoreDetectorFindings(trainFindings, trainRows, measure)
	holdoutScore := scoreDetectorFindings(holdoutFindings, holdoutRows, measure)
	lift := holdoutScore - baselineScore
	kept := holdoutScore > 0 && lift > 1e-6
	reason := "holdout lift confirmed"
	if !kept {
		reason = fmt.Sprintf("insufficient holdout lift (holdout=%.4f <= baseline=%.4f)", holdoutScore, baselineScore)
	}

	det.HoldoutSplit = splitKind
	score := model.DetectorScore{
		Version:       det.Version,
		TrainScore:    trainScore,
		HoldoutScore:  holdoutScore,
		BaselineScore: baselineScore,
		Lift:          lift,
		HoldoutSplit:  splitKind,
		EvaluatedAt:   now,
		Kept:          kept,
		Reason:        reason,
	}
	return DetectorBacktestResult{
		Detector:        det,
		Score:           score,
		TrainFindings:   trainFindings,
		HoldoutFindings: holdoutFindings,
		Kept:            kept,
		Reason:          reason,
	}, nil
}

func strictDetectorHoldoutSplit(records []map[string]any, d model.Domain) (HoldoutSplit, string, error) {
	recs := mapsToRecords(records)
	// Prefer chronological split when timestamps are present.
	for _, tf := range append(append([]string{}, d.PatternVocab.TimeFields...), "ts", "timestamp", "date", "created_at") {
		if split, ok := SplitChronologicalHoldout(recs, tf); ok && len(split.Discovery) >= 3 && len(split.Holdout) >= 2 {
			return split, DetectorSplitChronological, nil
		}
	}
	// Fall back to entity-block holdout (whole stores/SKUs/suppliers, never interleaved).
	for _, ek := range append(append([]string{}, d.PatternVocab.SliceKeys...), "store_id", "sku", "supplier_id", "entity_id") {
		if split, ok := SplitEntityHoldout(recs, ek); ok && len(split.Discovery) >= 3 && len(split.Holdout) >= 2 {
			return split, DetectorSplitEntityBlock, nil
		}
	}
	return HoldoutSplit{}, "", fmt.Errorf("detector backtest requires chronological timestamps or entity keys for leak-free holdout split")
}

// scoreDetectorFindings measures how strongly the detector's emitted findings
// are supported by real effect sizes in the given record split (0 when none or
// unsupported).
func scoreDetectorFindings(findings []Pattern, records []map[string]any, measure string) float64 {
	if len(findings) == 0 || len(records) == 0 {
		return 0
	}
	total := 0.0
	valid := 0
	for _, f := range findings {
		m := first(strings.TrimSpace(f.Measure), measure)
		in, rest := splitMeasure(f, records, m)
		if len(in) == 0 {
			continue
		}
		if len(rest) > 0 {
			inMean, restMean := mean(in), mean(rest)
			pooled := math.Sqrt((sliceVariance(in)+sliceVariance(rest))/2.0 + 1e-9)
			eff := math.Abs(inMean-restMean) / pooled
			if eff > 0.5 {
				total += math.Min(1.0, eff/3.0)
				valid++
			}
		} else if len(in) >= 2 {
			// Single-series change: compare first half vs second half.
			mid := len(in) / 2
			firstM, secondM := mean(in[:mid]), mean(in[mid:])
			sd := math.Sqrt(sliceVariance(in) + 1e-9)
			eff := math.Abs(secondM-firstM) / sd
			if eff > 0.5 {
				total += math.Min(1.0, eff/3.0)
				valid++
			}
		}
	}
	if valid == 0 {
		return 0
	}
	return total / float64(len(findings))
}

func sliceVariance(xs []float64) float64 {
	if len(xs) < 2 {
		return 0
	}
	m := mean(xs)
	sum := 0.0
	for _, x := range xs {
		d := x - m
		sum += d * d
	}
	return sum / float64(len(xs)-1)
}

func detectorCodeHash(det model.PatternDetector) string {
	norm := strings.Join(strings.Fields(strings.ToLower(det.Kind+"|"+det.Mechanism+"|"+det.Code)), " ")
	sum := sha256.Sum256([]byte(norm))
	return hex.EncodeToString(sum[:12])
}

// PromoteDetectorVersion adds a new immutable version of a steward-written
// detector to vocab. Existing versions in DetectorVersions are never mutated.
// Duplicate active detectors are refused.
func PromoteDetectorVersion(vocab *model.PatternVocab, cand model.PatternDetector, score model.DetectorScore, now string) (model.PatternDetector, error) {
	if vocab == nil {
		return model.PatternDetector{}, fmt.Errorf("pattern_vocab is required")
	}
	candHash := detectorCodeHash(cand)
	for _, active := range vocab.Detectors {
		if active.ID != "" && active.ID == cand.ID {
			continue
		}
		if active.Kind != "" && detectorCodeHash(active) == candHash {
			return model.PatternDetector{}, fmt.Errorf("duplicate detector already active as %q (v%d)", active.ID, active.Version)
		}
	}

	if strings.TrimSpace(cand.ID) == "" {
		cand.ID = ids.New("det")
	}
	maxVer := 0
	for _, v := range vocab.DetectorVersions {
		if v.ID == cand.ID && v.Version > maxVer {
			maxVer = v.Version
		}
	}
	for _, a := range vocab.Detectors {
		if a.ID == cand.ID && a.Version > maxVer {
			maxVer = a.Version
		}
	}
	nextVer := maxVer + 1
	cand.Version = nextVer
	if cand.Author == "" {
		cand.Author = "steward"
	}
	cand.Status = DetectorStatusActive
	cand.RetiredReason = ""
	cand.CreatedAt = now
	score.Version = nextVer
	cand.Scores = append(append([]model.DetectorScore{}, cand.Scores...), score)

	// Replace any existing active detector with the same ID; historical versions
	// in DetectorVersions stay immutable.
	replaced := false
	for i := range vocab.Detectors {
		if vocab.Detectors[i].ID == cand.ID {
			vocab.Detectors[i] = cand
			replaced = true
			break
		}
	}
	if !replaced {
		vocab.Detectors = append(vocab.Detectors, cand)
	}
	// Append an immutable snapshot to DetectorVersions.
	snap := cand
	snap.Scores = append([]model.DetectorScore{}, cand.Scores...)
	vocab.DetectorVersions = append(vocab.DetectorVersions, snap)
	return cand, nil
}

// RetireDetector removes an active detector from vocab.Detectors and records a
// retired entry in vocab.DetectorVersions without mutating earlier versions.
func RetireDetector(vocab *model.PatternVocab, id, reason string) error {
	if vocab == nil {
		return fmt.Errorf("pattern_vocab is required")
	}
	idx := -1
	for i, d := range vocab.Detectors {
		if d.ID == id {
			idx = i
			break
		}
	}
	if idx < 0 {
		return fmt.Errorf("active detector %q not found", id)
	}
	retired := vocab.Detectors[idx]
	vocab.Detectors = append(vocab.Detectors[:idx], vocab.Detectors[idx+1:]...)
	retired.Status = DetectorStatusRetired
	retired.RetiredReason = strings.TrimSpace(reason)
	// Record retirement as a new versioned audit entry so prior versions stay immutable.
	maxVer := retired.Version
	for _, v := range vocab.DetectorVersions {
		if v.ID == id && v.Version > maxVer {
			maxVer = v.Version
		}
	}
	retired.Version = maxVer + 1
	vocab.DetectorVersions = append(vocab.DetectorVersions, retired)
	return nil
}

// RestoreDetectorVersion restores an immutable historical version of detector id
// as the active detector, appending a new immutable version record.
func RestoreDetectorVersion(vocab *model.PatternVocab, id string, version int, now string) (model.PatternDetector, error) {
	if vocab == nil {
		return model.PatternDetector{}, fmt.Errorf("pattern_vocab is required")
	}
	var found *model.PatternDetector
	for i := range vocab.DetectorVersions {
		v := vocab.DetectorVersions[i]
		if v.ID == id && v.Version == version {
			cp := v
			cp.Scores = append([]model.DetectorScore{}, v.Scores...)
			found = &cp
			break
		}
	}
	if found == nil {
		return model.PatternDetector{}, fmt.Errorf("detector %q version %d not found", id, version)
	}
	restoreScore := model.DetectorScore{
		HoldoutSplit: found.HoldoutSplit,
		EvaluatedAt:  now,
		Kept:         true,
		Reason:       fmt.Sprintf("restored from v%d", version),
	}
	if len(found.Scores) > 0 {
		last := found.Scores[len(found.Scores)-1]
		restoreScore.TrainScore = last.TrainScore
		restoreScore.HoldoutScore = last.HoldoutScore
		restoreScore.BaselineScore = last.BaselineScore
		restoreScore.Lift = last.Lift
	}
	return PromoteDetectorVersion(vocab, *found, restoreScore, now)
}

// ReevaluateActiveDetectors backtests every active steward-written detector
// module on fresh records and retires any that lose holdout lift.
func ReevaluateActiveDetectors(ctx context.Context, vocab *model.PatternVocab, d model.Domain, records []map[string]any, baselineScore float64, now string) ([]string, error) {
	if vocab == nil {
		return nil, nil
	}
	active := append([]model.PatternDetector{}, vocab.Detectors...)
	var retired []string
	for _, det := range active {
		if det.Kind != "sql" && det.Kind != "starlark" {
			continue
		}
		res, err := BacktestDetectorModule(ctx, det, d, records, baselineScore, now)
		if err != nil {
			return retired, err
		}
		if !res.Kept {
			if err := RetireDetector(vocab, det.ID, res.Reason); err != nil {
				return retired, err
			}
			retired = append(retired, det.ID)
		}
	}
	return retired, nil
}
