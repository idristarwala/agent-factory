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

// ReevalOutcome classifies what live re-evaluation decided for one active detector.
type ReevalOutcome string

const (
	ReevalKeep   ReevalOutcome = "keep"
	ReevalSkip   ReevalOutcome = "skip"
	ReevalQuiet  ReevalOutcome = "quiet"
	ReevalRetire ReevalOutcome = "retire"
)

// StripHiddenColumns returns a shallow copy of records with all hidden columns removed.
func StripHiddenColumns(records []map[string]any, hidden []string) []map[string]any {
	if len(hidden) == 0 || len(records) == 0 {
		return records
	}
	drop := make(map[string]bool, len(hidden))
	for _, col := range hidden {
		col = strings.ToLower(strings.TrimSpace(col))
		if col != "" {
			drop[col] = true
		}
	}
	out := make([]map[string]any, len(records))
	for i, rec := range records {
		cp := make(map[string]any, len(rec))
		for k, v := range rec {
			if drop[strings.ToLower(strings.TrimSpace(k))] {
				continue
			}
			cp[k] = v
		}
		out[i] = cp
	}
	return out
}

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

var (
	quotedLiteralRe = regexp.MustCompile(`'([^'\\]*)'|"([^"\\]*)"`)
	numTokenRe      = regexp.MustCompile(`-?\d+(?:\.\d+)?`)
)

func extractQuotedLiterals(code string) map[string]bool {
	out := map[string]bool{}
	for _, m := range quotedLiteralRe.FindAllStringSubmatch(code, -1) {
		lit := m[1]
		if lit == "" {
			lit = m[2]
		}
		if s := strings.TrimSpace(lit); s != "" {
			out[s] = true
		}
	}
	return out
}

// extractNumericComparisonsForColumn finds numeric literals compared against col
// in SQL or Starlark (e.g. store_id = 777, store_id <> 777, store_id IN (777, 888),
// r["store_id"] == 777).
func extractNumericComparisonsForColumn(code, col string) map[string]bool {
	out := map[string]bool{}
	escaped := regexp.QuoteMeta(col)
	// Match col followed by =, ==, !=, <>, <, <=, >, >= or IN (...) or Starlark bracket/get comparison.
	cmpRe := regexp.MustCompile(`(?i)(?:\b` + escaped + `\b|['"]` + escaped + `['"]\s*[\]\)])\s*(?:==|!=|<>|<=|>=|=|<|>|\bnot\s+in\b|\bin\b)\s*(\([^)]*\)|-?\d+(?:\.\d+)?)`)
	for _, m := range cmpRe.FindAllStringSubmatch(code, -1) {
		for _, num := range numTokenRe.FindAllString(m[1], -1) {
			out[strings.TrimSpace(num)] = true
		}
	}
	return out
}

func isIDLikeColumn(col string) bool {
	c := strings.ToLower(strings.TrimSpace(col))
	if c == "" {
		return false
	}
	if c == "id" || strings.HasSuffix(c, "_id") || strings.HasSuffix(c, "_sku") || strings.HasSuffix(c, "_code") {
		return true
	}
	switch c {
	case "sku", "store", "supplier", "vendor", "warehouse", "customer", "account",
		"item", "product", "location", "entity", "merchant", "client", "order", "record":
		return true
	}
	return false
}

// CheckDetectorLeakage rejects detectors that ignore records, hardcode answers,
// reference benchmark/oracle label columns, or embed specific record/entity IDs
// (quoted or numeric, including 1-character grouping keys).
func CheckDetectorLeakage(ctx context.Context, det model.PatternDetector, d model.Domain, records []map[string]any) error {
	lower := strings.ToLower(det.Code)
	for _, tok := range forbiddenLeakageTokens {
		if strings.Contains(lower, tok) {
			return fmt.Errorf("anti-leakage check failed: detector references forbidden label/oracle token %q", tok)
		}
	}

	// Collect all slice keys, group_by columns, and ID-like columns from the dataset.
	checkedCols := map[string]bool{}
	groupingCols := map[string]bool{}
	for _, k := range d.PatternVocab.SliceKeys {
		if k = strings.TrimSpace(k); k != "" {
			checkedCols[k] = true
			groupingCols[k] = true
		}
	}
	for _, k := range det.GroupBy {
		if k = strings.TrimSpace(k); k != "" {
			checkedCols[k] = true
			groupingCols[k] = true
		}
	}
	for _, rec := range records {
		for k := range rec {
			if isIDLikeColumn(k) {
				checkedCols[k] = true
			}
		}
	}

	// Reject detectors that embed specific entity/record/slice IDs (quoted or numeric) as literals.
	literals := extractQuotedLiterals(det.Code)
	numByCol := map[string]map[string]bool{}
	for col := range checkedCols {
		if nums := extractNumericComparisonsForColumn(det.Code, col); len(nums) > 0 {
			numByCol[col] = nums
		}
	}
	for _, rec := range records {
		for col := range checkedCols {
			raw, ok := rec[col]
			if !ok {
				continue
			}
			s := strings.TrimSpace(asString(raw))
			if s == "" {
				continue
			}
			minLen := 2
			if groupingCols[col] || isIDLikeColumn(col) {
				minLen = 1
			}
			if len(s) >= minLen && literals[s] {
				return fmt.Errorf("anti-leakage check failed: detector embeds specific %s value %q", col, s)
			}
			if nums := numByCol[col]; len(nums) > 0 {
				if f, isNum := asFloat(raw); isNum {
					// Check both exact string representation and integer form (e.g. "777").
					if nums[s] || nums[fmt.Sprintf("%g", f)] || (f == math.Trunc(f) && nums[fmt.Sprintf("%.0f", f)]) {
						return fmt.Errorf("anti-leakage check failed: detector embeds numeric %s value %s", col, s)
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

// CheckDetectorFaithfulness verifies behaviorally that the SQL or Starlark
// detector actually reads the dataset and fires on data containing its stated
// mechanism while staying silent on negative control data without it. When
// trainRows is non-empty, the positive and negative test datasets are derived
// directly from the real training rows (preserving their tables, columns, and
// categories) so detectors using real column names or named tables work cleanly.
func CheckDetectorFaithfulness(ctx context.Context, det model.PatternDetector, d model.Domain, trainRows ...[]map[string]any) error {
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

	var baseRows []map[string]any
	if len(trainRows) > 0 {
		baseRows = trainRows[0]
	}
	posRows, negRows, ok := mechanismVerificationPair(det, d, baseRows)
	if !ok {
		return fmt.Errorf("faithfulness check failed: mechanism %q has no behavioral verification suite", det.Mechanism)
	}
	posFound, posErr := ExecuteDetectorModule(ctx, det, d, posRows)
	if posErr != nil {
		return fmt.Errorf("faithfulness check failed on synthetic %s data: %w", det.Mechanism, posErr)
	}
	if len(posFound) == 0 {
		return fmt.Errorf("faithfulness check failed: %s detector found nothing on synthetic %s pattern data", det.Mechanism, det.Mechanism)
	}
	negFound, negErr := ExecuteDetectorModule(ctx, det, d, negRows)
	if negErr == nil && len(negFound) > 0 {
		return fmt.Errorf("faithfulness check failed: %s detector emitted %d false-positive finding(s) on negative control data", det.Mechanism, len(negFound))
	}
	return nil
}

func cloneRows(rows []map[string]any) []map[string]any {
	out := make([]map[string]any, len(rows))
	for i, r := range rows {
		cp := make(map[string]any, len(r))
		for k, v := range r {
			cp[k] = v
		}
		out[i] = cp
	}
	return out
}

func resolveMappedColumn(rows []map[string]any, mappings map[string]string, logical string, aliases ...string) string {
	if mappings != nil {
		if mapped := strings.TrimSpace(mappings[logical]); mapped != "" {
			return mapped
		}
	}
	colSet := map[string]string{}
	for _, r := range rows {
		for k := range r {
			colSet[strings.ToLower(k)] = k
		}
	}
	for _, a := range aliases {
		if orig, ok := colSet[strings.ToLower(a)]; ok {
			return orig
		}
	}
	// Substring fallback (e.g. stock_on_hand matches "on_hand" or "stock").
	for low, orig := range colSet {
		for _, a := range aliases {
			if strings.Contains(low, strings.ToLower(a)) {
				return orig
			}
		}
	}
	if len(aliases) > 0 {
		return aliases[0]
	}
	return logical
}

func mechanismVerificationPair(det model.PatternDetector, d model.Domain, baseRows []map[string]any) (pos []map[string]any, neg []map[string]any, ok bool) {
	if len(baseRows) >= 6 {
		if p, n, built := realRowsMechanismPair(det, d, baseRows); built {
			return p, n, true
		}
	}
	return syntheticMechanismPair(det, d)
}

// realRowsMechanismPair clones the real training rows (preserving their exact
// tables, column names, and categories) and modifies only the metric and
// mechanism-relevant columns (e.g. stock/promo) to create positive and negative
// behavioral test cases.
func realRowsMechanismPair(det model.PatternDetector, d model.Domain, baseRows []map[string]any) (pos []map[string]any, neg []map[string]any, ok bool) {
	mech := strings.ToLower(strings.TrimSpace(det.Mechanism))
	metric := strings.TrimSpace(det.Metric)
	if metric == "" {
		metric = resolveMappedColumn(baseRows, d.PatternVocab.DataMappings, "sales", "sales", "units", "value", "amount")
	}
	stockCol := resolveMappedColumn(baseRows, d.PatternVocab.DataMappings, "on_hand", "on_hand", "stock_on_hand", "inventory", "stock")
	promoCol := resolveMappedColumn(baseRows, d.PatternVocab.DataMappings, "promo", "promo", "is_promo", "promotion")

	groupCol := ""
	if len(det.GroupBy) > 0 && strings.TrimSpace(det.GroupBy[0]) != "" {
		groupCol = strings.TrimSpace(det.GroupBy[0])
	} else if len(d.PatternVocab.SliceKeys) > 0 && strings.TrimSpace(d.PatternVocab.SliceKeys[0]) != "" {
		groupCol = strings.TrimSpace(d.PatternVocab.SliceKeys[0])
	}
	if groupCol == "" {
		return nil, nil, false
	}

	// Collect distinct group values in deterministic order.
	var entities []string
	seen := map[string]bool{}
	for _, r := range baseRows {
		if v, exists := r[groupCol]; exists {
			s := strings.TrimSpace(asString(v))
			if s != "" && !seen[s] {
				seen[s] = true
				entities = append(entities, s)
			}
		}
	}
	if len(entities) < 2 {
		return nil, nil, false
	}
	target := entities[0]
	ctrlHigh := entities[1]
	ctrlSpike := entities[len(entities)-1]

	// Helper to count rows per entity so we know first half vs second half.
	entityIndices := map[string][]int{}
	for i, r := range baseRows {
		s := strings.TrimSpace(asString(r[groupCol]))
		entityIndices[s] = append(entityIndices[s], i)
	}
	if len(entityIndices[target]) < 2 {
		return nil, nil, false
	}

	pos = cloneRows(baseRows)
	neg = cloneRows(baseRows)

	switch {
	case strings.Contains(mech, "phantom_inventory"):
		for _, r := range pos {
			r[metric] = 20.0
			r[stockCol] = 50.0
			if strings.TrimSpace(asString(r[groupCol])) == target {
				r[metric] = 0.0
			}
		}
		for _, r := range neg {
			r[metric] = 20.0
			r[stockCol] = 50.0
			// Control: real stockout (stock=0, sales=0) must NOT trigger phantom_inventory.
			if strings.TrimSpace(asString(r[groupCol])) == target {
				r[metric] = 0.0
				r[stockCol] = 0.0
			}
		}
		return pos, neg, true

	case strings.Contains(mech, "zero_run") || strings.Contains(mech, "stockout"):
		for _, r := range pos {
			r[metric] = 20.0
			if strings.TrimSpace(asString(r[groupCol])) == target {
				r[metric] = 0.0
				if _, has := r[stockCol]; has {
					r[stockCol] = 0.0
				}
			}
		}
		for _, r := range neg {
			r[metric] = 20.0
			if _, has := r[stockCol]; has {
				r[stockCol] = 40.0
			}
		}
		return pos, neg, true

	case strings.Contains(mech, "regime_shift") || strings.Contains(mech, "level_shift") || strings.Contains(mech, "mean_shift") || strings.Contains(mech, "trend_shift") || strings.Contains(mech, "drift") || strings.Contains(mech, "changepoint"):
		// Positive: target shifts cleanly from 20 -> 80 in second half; others stay at 20.
		for _, r := range pos {
			r[metric] = 20.0
		}
		idxs := entityIndices[target]
		mid := len(idxs) / 2
		for k := mid; k < len(idxs); k++ {
			pos[idxs[k]][metric] = 80.0
		}
		// Negative: no shift! Include one entity that is ALWAYS high (80) so plain
		// threshold detectors like `WHERE sales > 50` fire and are rejected, plus
		// one entity with a single-day spike (80 on 1 row only).
		for _, r := range neg {
			s := strings.TrimSpace(asString(r[groupCol]))
			if s == ctrlHigh {
				r[metric] = 80.0
			} else {
				r[metric] = 20.0
			}
		}
		if spikeIdxs := entityIndices[ctrlSpike]; len(spikeIdxs) >= 3 && ctrlSpike != ctrlHigh {
			neg[spikeIdxs[len(spikeIdxs)/2]][metric] = 80.0
		}
		return pos, neg, true

	case strings.Contains(mech, "promo_cannibalization") || strings.Contains(mech, "cannibalization"):
		for _, r := range pos {
			r[metric] = 20.0
			r[promoCol] = 0
		}
		idxs := entityIndices[target]
		mid := len(idxs) / 2
		for k := mid; k < len(idxs); k++ {
			pos[idxs[k]][promoCol] = 1
			pos[idxs[k]][metric] = 60.0
		}
		sibIdxs := entityIndices[ctrlHigh]
		sibMid := len(sibIdxs) / 2
		for k := sibMid; k < len(sibIdxs); k++ {
			pos[sibIdxs[k]][metric] = 6.0
		}
		for _, r := range neg {
			r[metric] = 20.0
			r[promoCol] = 0
		}
		for k := mid; k < len(idxs); k++ {
			neg[idxs[k]][promoCol] = 1
		}
		return pos, neg, true

	case strings.Contains(mech, "seasonality"):
		for _, r := range pos {
			r[metric] = 20.0
		}
		for k, idx := range entityIndices[target] {
			if k%2 == 1 {
				pos[idx][metric] = 70.0
			}
		}
		for _, r := range neg {
			r[metric] = 20.0
		}
		return pos, neg, true

	case strings.Contains(mech, "margin") || strings.Contains(mech, "price") || strings.Contains(mech, "supplier") || strings.Contains(mech, "anomaly"):
		for _, r := range pos {
			r[metric] = 20.0
		}
		idxs := entityIndices[target]
		mid := len(idxs) / 2
		for k := mid; k < len(idxs); k++ {
			pos[idxs[k]][metric] = 90.0
		}
		for _, r := range neg {
			r[metric] = 20.0
		}
		return pos, neg, true
	}
	return nil, nil, false
}

// syntheticMechanismPair builds small positive (pattern present) and negative
// (pattern absent) synthetic datasets tailored to det's mechanism and schema.
func syntheticMechanismPair(det model.PatternDetector, d model.Domain) (pos []map[string]any, neg []map[string]any, ok bool) {
	mech := strings.ToLower(strings.TrimSpace(det.Mechanism))
	metric := strings.TrimSpace(det.Metric)
	if metric == "" {
		metric = "sales"
	}
	groupCols := append([]string{}, det.GroupBy...)
	if len(groupCols) == 0 {
		groupCols = append([]string{}, d.PatternVocab.SliceKeys...)
	}
	if len(groupCols) == 0 {
		groupCols = []string{"store_id", "sku"}
	}
	timeCol := "ts"
	if len(d.PatternVocab.TimeFields) > 0 && strings.TrimSpace(d.PatternVocab.TimeFields[0]) != "" {
		timeCol = strings.TrimSpace(d.PatternVocab.TimeFields[0])
	}

	makeRow := func(day int, entity string, sales, onHand, price, margin, leadTime float64, promo int, category string) map[string]any {
		ts := fmt.Sprintf("2026-01-%02d", day)
		row := map[string]any{
			"ts":          ts,
			"date":        ts,
			"timestamp":   ts,
			"store_id":    entity,
			"sku":         "SKU_" + entity,
			"supplier_id": "SUP_" + entity,
			"category":    category,
			"sales":       sales,
			"units":       sales,
			"on_hand":     onHand,
			"inventory":   onHand,
			"stock":       onHand,
			"promo":       promo,
			"is_promo":    promo,
			"price":       price,
			"margin":      margin,
			"lead_time":   leadTime,
			"value":       sales,
			"amount":      sales,
			"status":      "active",
		}
		row[timeCol] = ts
		for i, col := range groupCols {
			if i == 0 {
				row[col] = entity
			} else if _, exists := row[col]; !exists {
				row[col] = col + "_" + entity
			}
		}
		if metric != "" {
			if _, exists := row[metric]; !exists {
				row[metric] = sales
			}
		}
		return row
	}

	switch {
	case strings.Contains(mech, "phantom_inventory"):
		for day := 1; day <= 12; day++ {
			// Positive: SYN_A has positive stock (50) with zero sales across all days.
			pos = append(pos,
				makeRow(day, "SYN_A", 0.0, 50, 10, 0.3, 3, 0, "cat1"),
				makeRow(day, "SYN_B", 20, 50, 10, 0.3, 3, 0, "cat1"),
				makeRow(day, "SYN_C", 20, 50, 10, 0.3, 3, 0, "cat1"),
			)
			// Negative: SYN_A is a real stockout (on_hand=0, sales=0), peers are steady.
			neg = append(neg,
				makeRow(day, "SYN_A", 0.0, 0.0, 10, 0.3, 3, 0, "cat1"),
				makeRow(day, "SYN_B", 20, 50, 10, 0.3, 3, 0, "cat1"),
				makeRow(day, "SYN_C", 20, 50, 10, 0.3, 3, 0, "cat1"),
			)
		}
		return pos, neg, true

	case strings.Contains(mech, "zero_run") || strings.Contains(mech, "stockout"):
		for day := 1; day <= 12; day++ {
			pos = append(pos,
				makeRow(day, "SYN_A", 0.0, 0.0, 10, 0.3, 3, 0, "cat1"),
				makeRow(day, "SYN_B", 20, 40, 10, 0.3, 3, 0, "cat1"),
				makeRow(day, "SYN_C", 20, 40, 10, 0.3, 3, 0, "cat1"),
			)
			neg = append(neg,
				makeRow(day, "SYN_A", 20, 40, 10, 0.3, 3, 0, "cat1"),
				makeRow(day, "SYN_B", 20, 40, 10, 0.3, 3, 0, "cat1"),
				makeRow(day, "SYN_C", 20, 40, 10, 0.3, 3, 0, "cat1"),
			)
		}
		return pos, neg, true

	case strings.Contains(mech, "regime_shift") || strings.Contains(mech, "level_shift") || strings.Contains(mech, "mean_shift") || strings.Contains(mech, "trend_shift") || strings.Contains(mech, "drift") || strings.Contains(mech, "changepoint"):
		for day := 1; day <= 12; day++ {
			// Positive: SYN_A shifts from 20 -> 80 in second half (strictly non-zero!).
			sPos := 20.0
			if day >= 7 {
				sPos = 80.0
			}
			rA := makeRow(day, "SYN_A", sPos, 50, 10, 0.3, 3, 0, "cat1")
			rA[metric] = sPos
			rB := makeRow(day, "SYN_B", 20, 50, 10, 0.3, 3, 0, "cat1")
			rB[metric] = 20.0
			rC := makeRow(day, "SYN_C", 20, 50, 10, 0.3, 3, 0, "cat1")
			rC[metric] = 20.0
			pos = append(pos, rA, rB, rC)

			nA := makeRow(day, "SYN_A", 20, 50, 10, 0.3, 3, 0, "cat1")
			nA[metric] = 20.0
			// Always-high control catches plain threshold detectors like `WHERE sales > 50`.
			nB := makeRow(day, "SYN_B", 80, 50, 10, 0.3, 3, 0, "cat1")
			nB[metric] = 80.0
			// Single-spike control catches one-row threshold spikes.
			spike := 20.0
			if day == 6 {
				spike = 80.0
			}
			nC := makeRow(day, "SYN_C", spike, 50, 10, 0.3, 3, 0, "cat1")
			nC[metric] = spike
			neg = append(neg, nA, nB, nC)
		}
		return pos, neg, true

	case strings.Contains(mech, "promo_cannibalization") || strings.Contains(mech, "cannibalization"):
		for day := 1; day <= 12; day++ {
			promo := 0
			sHero, sSib := 20.0, 20.0
			if day >= 7 {
				promo = 1
				sHero = 60.0
				sSib = 6.0 // drops sharply during promo, strictly non-zero
			}
			pos = append(pos,
				makeRow(day, "SYN_HERO", sHero, 80, 10, 0.3, 3, promo, "cat1"),
				makeRow(day, "SYN_SIB", sSib, 80, 10, 0.3, 3, 0, "cat1"),
				makeRow(day, "SYN_CTRL", 20, 80, 10, 0.3, 3, 0, "cat2"),
			)
			neg = append(neg,
				makeRow(day, "SYN_HERO", 20, 80, 10, 0.3, 3, promo, "cat1"),
				makeRow(day, "SYN_SIB", 20, 80, 10, 0.3, 3, 0, "cat1"),
				makeRow(day, "SYN_CTRL", 20, 80, 10, 0.3, 3, 0, "cat2"),
			)
		}
		return pos, neg, true

	case strings.Contains(mech, "seasonality"):
		for day := 1; day <= 14; day++ {
			sPos := 20.0
			if day%2 == 0 {
				sPos = 70.0
			}
			rA := makeRow(day, "SYN_A", sPos, 50, 10, 0.3, 3, 0, "cat1")
			rA[metric] = sPos
			rB := makeRow(day, "SYN_B", 20, 50, 10, 0.3, 3, 0, "cat1")
			rB[metric] = 20.0
			pos = append(pos, rA, rB)

			nA := makeRow(day, "SYN_A", 20, 50, 10, 0.3, 3, 0, "cat1")
			nA[metric] = 20.0
			nB := makeRow(day, "SYN_B", 20, 50, 10, 0.3, 3, 0, "cat1")
			nB[metric] = 20.0
			neg = append(neg, nA, nB)
		}
		return pos, neg, true

	case strings.Contains(mech, "margin") || strings.Contains(mech, "price") || strings.Contains(mech, "supplier") || strings.Contains(mech, "anomaly"):
		for day := 1; day <= 12; day++ {
			mPos, ltPos, pPos, sPos := 0.30, 3.0, 10.0, 20.0
			if day >= 7 {
				mPos, ltPos, pPos, sPos = 0.05, 18.0, 25.0, 90.0
			}
			pos = append(pos,
				makeRow(day, "SYN_A", sPos, 50, pPos, mPos, ltPos, 0, "cat1"),
				makeRow(day, "SYN_B", 20, 50, 10, 0.30, 3, 0, "cat1"),
				makeRow(day, "SYN_C", 20, 50, 10, 0.30, 3, 0, "cat1"),
			)
			neg = append(neg,
				makeRow(day, "SYN_A", 20, 50, 10, 0.30, 3, 0, "cat1"),
				makeRow(day, "SYN_B", 20, 50, 10, 0.30, 3, 0, "cat1"),
				makeRow(day, "SYN_C", 20, 50, 10, 0.30, 3, 0, "cat1"),
			)
		}
		return pos, neg, true
	}
	return nil, nil, false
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

	// 3. Behavioral implementation faithfulness check derived from real training rows.
	if err := CheckDetectorFaithfulness(ctx, det, d, trainRows); err != nil {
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

	// 5. Execute on training and holdout splits and score combined-set lift over current definition.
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
	existingFindings := currentDetectorFindings(ctx, d, holdoutRows, det.ID)
	combinedBefore := scoreCombinedFindings(existingFindings, holdoutRows, measure)
	combinedAfter := scoreCombinedFindings(append(append([]Pattern{}, existingFindings...), holdoutFindings...), holdoutRows, measure)

	trainScore := scoreDetectorFindings(trainFindings, trainRows, measure)
	holdoutScore := scoreDetectorFindings(holdoutFindings, holdoutRows, measure)
	effectiveBaseline := baselineScore
	if combinedBefore > 0 {
		effectiveBaseline = combinedBefore
	}
	lift := combinedAfter - combinedBefore
	if baselineScore > 0 && combinedBefore == 0 {
		lift = holdoutScore - baselineScore
	}
	kept := holdoutScore > 0 && lift > 1e-6 && (baselineScore <= 0 || combinedBefore > 0 || holdoutScore > baselineScore+1e-6)
	reason := "holdout lift confirmed"
	if !kept {
		if holdoutScore > 0 && len(existingFindings) > 0 && lift <= 1e-6 {
			reason = "no holdout lift beyond existing active and built-in detectors"
		} else if holdoutScore == 0 && len(holdoutFindings) > 0 {
			reason = "findings were not selective or lacked holdout effect size"
		} else {
			reason = fmt.Sprintf("insufficient holdout lift (holdout=%.4f <= baseline=%.4f)", holdoutScore, effectiveBaseline)
		}
	}

	det.HoldoutSplit = splitKind
	score := model.DetectorScore{
		Version:       det.Version,
		TrainScore:    trainScore,
		HoldoutScore:  holdoutScore,
		BaselineScore: effectiveBaseline,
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

// currentDetectorFindings runs the domain's built-in rule detectors (via
// DetectDeclared) and all active SQL/Starlark detectors (excluding excludeID)
// on holdoutRows.
func currentDetectorFindings(ctx context.Context, d model.Domain, holdoutRows []map[string]any, excludeID string) []Pattern {
	var all []Pattern
	// 1. Built-in rule detectors declared in PatternVocab.
	ruleVocab := d.PatternVocab
	ruleVocab.Detectors = nil
	for _, det := range d.PatternVocab.Detectors {
		if det.Kind == "" && strings.TrimSpace(det.Rule) != "" {
			ruleVocab.Detectors = append(ruleVocab.Detectors, det)
		}
	}
	if len(ruleVocab.Detectors) > 0 {
		all = append(all, DetectDeclared(holdoutRows, ruleVocab)...)
	}
	// 2. Active SQL/Starlark detectors (excluding excludeID).
	for _, existing := range d.PatternVocab.Detectors {
		if existing.ID != "" && existing.ID == excludeID {
			continue
		}
		if existing.Kind != "sql" && existing.Kind != "starlark" {
			continue
		}
		found, err := ExecuteDetectorModule(ctx, existing, d, holdoutRows)
		if err != nil || len(found) == 0 {
			continue
		}
		all = append(all, found...)
	}
	return all
}

// scoreCombinedFindings scores a union of findings across distinct slices,
// keeping the highest valid effect score per slice and summing across slices
// so complementary detectors on different slices add positive combined lift.
func scoreCombinedFindings(findings []Pattern, records []map[string]any, measure string) float64 {
	if len(findings) == 0 || len(records) == 0 || coversAllGroups(findings, records) {
		return 0
	}
	bestBySlice := map[string]float64{}
	for _, f := range findings {
		s := scoreSingleFinding(f, records, measure)
		if s <= 0 {
			continue
		}
		key := patternSliceKey(f)
		if s > bestBySlice[key] {
			bestBySlice[key] = s
		}
	}
	total := 0.0
	for _, s := range bestBySlice {
		total += s
	}
	return total
}

func scoreSingleFinding(f Pattern, records []map[string]any, measure string) float64 {
	m := first(strings.TrimSpace(f.Measure), measure)
	in, rest := splitMeasure(f, records, m)
	if len(in) == 0 {
		return 0
	}
	if len(rest) > 0 {
		inMean, restMean := mean(in), mean(rest)
		pooled := math.Sqrt((sliceVariance(in)+sliceVariance(rest))/2.0 + 1e-9)
		eff := math.Abs(inMean-restMean) / pooled
		if eff > 0.5 {
			return math.Min(1.0, eff/3.0)
		}
		return 0
	}
	if len(in) >= 2 {
		mid := len(in) / 2
		firstM, secondM := mean(in[:mid]), mean(in[mid:])
		sd := math.Sqrt(sliceVariance(in) + 1e-9)
		eff := math.Abs(secondM-firstM) / sd
		if eff > 0.5 {
			return math.Min(1.0, eff/3.0)
		}
	}
	return 0
}

func patternSliceKey(p Pattern) string {
	if len(p.Slice) == 0 {
		return p.Mechanism + "|*"
	}
	parts := make([]string, 0, len(p.Slice))
	for k, v := range p.Slice {
		parts = append(parts, k+"="+strings.TrimSpace(asString(v)))
	}
	// deterministic sort
	for i := 0; i < len(parts); i++ {
		for j := i + 1; j < len(parts); j++ {
			if parts[j] < parts[i] {
				parts[i], parts[j] = parts[j], parts[i]
			}
		}
	}
	return strings.Join(parts, ",")
}

func hasNovelFindings(findings []Pattern, existing map[string]bool) bool {
	if len(existing) == 0 {
		return len(findings) > 0
	}
	for _, f := range findings {
		if !existing[patternSliceKey(f)] {
			return true
		}
	}
	return false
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
// are supported by real effect sizes in the given record split (0 when none,
// unselective across all groups, or unsupported).
func scoreDetectorFindings(findings []Pattern, records []map[string]any, measure string) float64 {
	if len(findings) == 0 || len(records) == 0 {
		return 0
	}
	// Reject unselective detectors that flag every row / every distinct group.
	if coversAllGroups(findings, records) {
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

func coversAllGroups(findings []Pattern, records []map[string]any) bool {
	if len(findings) < 2 {
		return false
	}
	// Check if the union of findings matches every single record in the split.
	matched := 0
	for _, rec := range records {
		hit := false
		for _, f := range findings {
			if len(f.Slice) == 0 {
				continue
			}
			allMatch := true
			for k, want := range f.Slice {
				if strings.TrimSpace(asString(rec[k])) != strings.TrimSpace(asString(want)) {
					allMatch = false
					break
				}
			}
			if allMatch {
				hit = true
				break
			}
		}
		if hit {
			matched++
		}
	}
	return matched == len(records)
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

	cand.ID = strings.TrimSpace(cand.ID)
	if !model.ValidDetectorID(cand.ID) {
		cand.ID = model.SanitizeDetectorID(cand.ID)
		if !model.ValidDetectorID(cand.ID) {
			cand.ID = model.SanitizeDetectorID(ids.New("det"))
		}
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

// EvaluateActiveDetector classifies how one already-active detector performs
// on a new dataset without running candidate-only faithfulness checks.
//   - ReevalSkip: dataset does not match this detector's tables/columns or cannot be split.
//   - ReevalQuiet: holdout has no findings (quiet period or problem already ended).
//   - ReevalKeep: holdout findings add positive combined lift over other active/built-in detectors.
//   - ReevalRetire: holdout findings are unsupported by the data or redundant with other detectors.
func EvaluateActiveDetector(ctx context.Context, det model.PatternDetector, d model.Domain, records []map[string]any, baselineScore float64) (ReevalOutcome, string) {
	if len(records) < 6 {
		return ReevalSkip, "too few records for re-evaluation"
	}
	split, _, err := strictDetectorHoldoutSplit(records, d)
	if err != nil {
		return ReevalSkip, err.Error()
	}
	holdoutRows := recordsToMaps(split.Holdout)
	holdoutFindings, err := ExecuteDetectorModule(ctx, det, d, holdoutRows)
	if err != nil {
		// Dataset lacks this detector's table or column: skip rather than retiring.
		return ReevalSkip, err.Error()
	}
	// Quiet holdout: whatever the training split showed (e.g. a problem that ended),
	// emitting zero findings on a quiet holdout never means the detector got worse.
	if len(holdoutFindings) == 0 {
		return ReevalQuiet, "quiet holdout period"
	}
	measure := first(strings.TrimSpace(det.Metric), inferMeasure(Request{}, records, d.PatternVocab))
	holdoutScore := scoreDetectorFindings(holdoutFindings, holdoutRows, measure)
	if holdoutScore <= 0 {
		return ReevalRetire, "holdout findings are unsupported or unselective"
	}
	existingFindings := currentDetectorFindings(ctx, d, holdoutRows, det.ID)
	combinedBefore := scoreCombinedFindings(existingFindings, holdoutRows, measure)
	combinedAfter := scoreCombinedFindings(append(append([]Pattern{}, existingFindings...), holdoutFindings...), holdoutRows, measure)
	lift := combinedAfter - combinedBefore
	if lift <= 1e-6 || (baselineScore > 0 && combinedBefore == 0 && holdoutScore <= baselineScore+1e-6) {
		return ReevalRetire, "holdout findings add no lift beyond other active detectors"
	}
	return ReevalKeep, "holdout lift confirmed"
}

// ReevaluateActiveDetectors checks every active steward-written detector module
// on fresh records using EvaluateActiveDetector and retires only those that
// produce unsupported or redundant findings on the new holdout.
func ReevaluateActiveDetectors(ctx context.Context, vocab *model.PatternVocab, d model.Domain, records []map[string]any, baselineScore float64, now string, skip ...map[string]bool) ([]string, error) {
	if vocab == nil {
		return nil, nil
	}
	var skipSet map[string]bool
	if len(skip) > 0 {
		skipSet = skip[0]
	}
	active := append([]model.PatternDetector{}, vocab.Detectors...)
	var retired []string
	for _, det := range active {
		if det.Kind != "sql" && det.Kind != "starlark" {
			continue
		}
		if skipSet != nil && skipSet[det.ID] {
			continue
		}
		evalDomain := d
		evalDomain.PatternVocab = *vocab
		outcome, reason := EvaluateActiveDetector(ctx, det, evalDomain, records, baselineScore)
		if outcome != ReevalRetire {
			continue
		}
		if err := RetireDetector(vocab, det.ID, reason); err != nil {
			return retired, err
		}
		retired = append(retired, det.ID)
	}
	return retired, nil
}
