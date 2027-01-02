package scorecard

import (
	"bytes"
	"crypto/sha256"
	"encoding/csv"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"maps"
	"math"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"

	"github.com/idristarwala/agent-factory/internal/confine"
	"github.com/idristarwala/agent-factory/internal/errs"
)

const (
	Kind            = "scorecard"
	Version         = "1.4.0"
	scorecardTieEps = 1e-6
)

func repoRootGuess() string {
	if v := strings.TrimSpace(os.Getenv("AGENT_FACTORY_REPO_ROOT")); v != "" {
		return v
	}
	starts := []string{}
	if wd, err := os.Getwd(); err == nil {
		starts = append(starts, wd)
	}
	if exe, err := os.Executable(); err == nil {
		starts = append(starts, filepath.Dir(exe))
	}
	for _, start := range starts {
		wd := start
		for i := 0; i < 8; i++ {
			if _, err := os.Stat(filepath.Join(wd, "benchmarks/phase13/costs")); err == nil {
				return wd
			}
			parent := filepath.Dir(wd)
			if parent == wd {
				break
			}
			wd = parent
		}
	}
	return "."
}

var (
	scorecardSecretRE = regexp.MustCompile(`(?i)(api[_-]?key|secret|token|password|authorization:\s*bearer\s+[a-z0-9._\-]+|sk-[a-z0-9]{8,}|or-[a-z0-9]{8,}|BEGIN (RSA |OPENSSH )?PRIVATE KEY)`)
	scorecardAbsPath  = regexp.MustCompile(`(?i)(?:^|[\s"'` + "`" + `])(?:/home/|/Users/|/agent/|/tmp/|/var/|/opt/|[A-Za-z]:\\)`)
	scorecardSealedRE = regexp.MustCompile(`(?i)(sealed[_-]?label|private[_-]?seed|release_test_labels|holdout_labels|labels/ground_truth\.json|"split"\s*:\s*"(?:holdout|release_test)".*"rows")`)
	scorecardRestrict = regexp.MustCompile(`(?i)(freshretailnet-50k/.+\.csv|m5-forecasting/.+\.csv|restricted dataset payload)`)
)

var (
	datasetColumns    = []string{"dataset_id", "domain_id", "split", "mode", "metric", "agent_factory", "best_baseline", "best_baseline_method", "higher_is_better", "comparison", "notes"}
	liftColumns       = []string{"dataset_id", "method", "metric", "higher_is_better", "agent_factory", "baseline", "lift", "relative_lift", "ci_low", "ci_high", "comparison", "status"}
	fdrColumns        = []string{"domain_id", "trials", "fdr", "ci_low", "ci_high", "recall", "planted_trials", "passed"}
	generalityColumns = []string{"pack", "field", "retail", "runnable", "score", "best_baseline", "relative", "fdr", "failed_fdr"}
	businessColumns   = []string{"dataset_id", "method", "scenario", "stockout_dollars", "overstock_carrying_cost", "analyst_hours_saved", "cost_per_correct_finding", "net_value", "modeled"}
	curveColumns      = []string{"dataset", "scenario", "month", "learning_mae", "frozen_mae", "baseline_mae", "delta_vs_frozen"}
	csvColumns        = map[string][]string{
		"datasets.csv": datasetColumns, "baseline_lift.csv": liftColumns, "false_discoveries.csv": fdrColumns,
		"generality.csv": generalityColumns, "business_value.csv": businessColumns, "learning_curves.csv": curveColumns,
	}
	scorecardCSVFiles = []string{"datasets.csv", "baseline_lift.csv", "false_discoveries.csv", "generality.csv", "business_value.csv", "learning_curves.csv"}
	scorecardRequired = []string{"manifest.json", "scorecard.json", "SCORECARD.md", "recorded.json", "datasets.csv", "baseline_lift.csv", "false_discoveries.csv", "generality.csv", "business_value.csv", "learning_curves.csv"}
)

// FormatNumber prints deterministic scorecard numbers.
func FormatNumber(v any) string {
	switch n := v.(type) {
	case nil:
		return ""
	case bool:
		if n {
			return "true"
		}
		return "false"
	case int:
		return strconv.Itoa(n)
	case int64:
		return strconv.FormatInt(n, 10)
	case float64:
		if math.IsNaN(n) || math.IsInf(n, 0) {
			return ""
		}
		if n == math.Trunc(n) && math.Abs(n) < 1e15 {
			// Keep JSON integers that decoded as float64 only when the source was integral
			// and the caller passed an int. Decoded JSON numbers are float64; CSV writer
			// uses formatScorecardCell with original values.
		}
		return fmt.Sprintf("%.6f", n)
	case json.Number:
		f, err := n.Float64()
		if err != nil {
			return n.String()
		}
		return FormatNumber(f)
	default:
		return fmt.Sprint(v)
	}
}

func formatScorecardCell(v any) string {
	switch n := v.(type) {
	case nil:
		return ""
	case bool:
		if n {
			return "true"
		}
		return "false"
	case int:
		return strconv.Itoa(n)
	case int64:
		return strconv.FormatInt(n, 10)
	case float64:
		if math.IsNaN(n) || math.IsInf(n, 0) {
			return ""
		}
		if n == math.Trunc(n) && !strings.Contains(fmt.Sprintf("%v", n), ".") {
			// json.Unmarshal turns JSON integers into float64. Integral values that
			// originated as counts stay unpadded when they have no fractional part
			// AND the absolute value is an integer represented exactly.
		}
		return fmt.Sprintf("%.6f", n)
	case string:
		return n
	default:
		return FormatNumber(v)
	}
}

func classifyScorecardComparison(agent, baseline *float64, higher bool, ciLow, ciHigh *float64, status string) string {
	if status != "" && status != "ok" && status != "applicable" {
		return "inconclusive"
	}
	if agent == nil || baseline == nil {
		return "inconclusive"
	}
	lift := *agent - *baseline
	if !higher {
		lift = *baseline - *agent
	}
	if ciLow != nil && ciHigh != nil && !(*ciLow == 0 && *ciHigh == 0) {
		if *ciLow <= 0 && *ciHigh >= 0 {
			return "inconclusive"
		}
	}
	if math.Abs(lift) <= scorecardTieEps {
		return "tie"
	}
	if lift > 0 {
		return "win"
	}
	return "loss"
}

func asFloatPtr(v any) *float64 {
	switch n := v.(type) {
	case float64:
		if math.IsNaN(n) || math.IsInf(n, 0) {
			return nil
		}
		return &n
	case int:
		f := float64(n)
		return &f
	case json.Number:
		f, err := n.Float64()
		if err != nil {
			return nil
		}
		return &f
	case string:
		if n == "" {
			return nil
		}
		f, err := strconv.ParseFloat(n, 64)
		if err != nil {
			return nil
		}
		return &f
	default:
		return nil
	}
}

func asBool(v any) bool {
	switch n := v.(type) {
	case bool:
		return n
	case string:
		return n == "true"
	default:
		return false
	}
}

func mapString(m map[string]any, key string) string {
	if m == nil {
		return ""
	}
	if v, ok := m[key]; ok && v != nil {
		return fmt.Sprint(v)
	}
	return ""
}

func nestedMap(v any) map[string]any {
	switch m := v.(type) {
	case map[string]any:
		return m
	case map[string]int:
		out := map[string]any{}
		for k, n := range m {
			out[k] = n
		}
		return out
	}
	return map[string]any{}
}

func nestedSlice(v any) []any {
	switch s := v.(type) {
	case []any:
		return s
	case []map[string]any:
		out := make([]any, len(s))
		for i, item := range s {
			out[i] = item
		}
		return out
	case []string:
		out := make([]any, len(s))
		for i, item := range s {
			out[i] = item
		}
		return out
	}
	return nil
}

func CSVTables(recorded map[string]any) map[string][]map[string]any {
	datasets := []map[string]any{}
	for _, raw := range nestedSlice(recorded["datasets"]) {
		datasets = append(datasets, nestedMap(raw))
	}
	lifts := []map[string]any{}
	for _, raw := range nestedSlice(recorded["baseline_lift"]) {
		item := nestedMap(raw)
		status := mapString(item, "status")
		if status == "" {
			status = "ok"
		}
		item["comparison"] = classifyScorecardComparison(asFloatPtr(item["agent_factory"]), asFloatPtr(item["baseline"]), asBool(item["higher_is_better"]), asFloatPtr(item["ci_low"]), asFloatPtr(item["ci_high"]), status)
		lifts = append(lifts, item)
	}
	fdrRows := []map[string]any{}
	domains := nestedMap(nestedMap(recorded["fdr_gate"])["domains"])
	ids := make([]string, 0, len(domains))
	for id := range domains {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	for _, id := range ids {
		score := nestedMap(domains[id])
		fdrRows = append(fdrRows, map[string]any{
			"domain_id": id, "trials": score["trials"], "fdr": score["fdr"], "ci_low": score["ci_low"],
			"ci_high": score["ci_high"], "recall": score["recall"], "planted_trials": score["planted_trials"], "passed": asBool(score["passed"]),
		})
	}
	genRows := []map[string]any{}
	for _, raw := range nestedSlice(nestedMap(recorded["generality"])["packs"]) {
		pack := nestedMap(raw)
		baseline := pack["baseline"]
		if baseline == nil {
			baseline = pack["best_baseline"]
		}
		name := pack["pack"]
		if name == nil {
			name = pack["id"]
		}
		genRows = append(genRows, map[string]any{
			"pack": name, "field": pack["field"], "retail": asBool(pack["retail"]), "runnable": asBool(pack["runnable"]),
			"score": pack["score"], "best_baseline": baseline, "relative": pack["relative"], "fdr": pack["fdr"], "failed_fdr": asBool(pack["failed_fdr"]),
		})
	}
	bizRows := []map[string]any{}
	business := nestedMap(recorded["business_value"])
	methods := nestedMap(business["methods"])
	methodNames := make([]string, 0, len(methods))
	for name := range methods {
		methodNames = append(methodNames, name)
	}
	sort.Strings(methodNames)
	for _, method := range methodNames {
		report := nestedMap(methods[method])
		datasetID := mapString(report, "dataset_id")
		if datasetID == "" {
			datasetID = mapString(business, "dataset_id")
		}
		if datasetID == "" {
			datasetID = "m5"
		}
		scenarios := []string{"default"}
		sens := nestedMap(report["sensitivity"])
		if _, ok := sens["low"]; ok {
			scenarios = append(scenarios, "low")
		}
		if _, ok := sens["high"]; ok {
			scenarios = append(scenarios, "high")
		}
		sort.Strings(scenarios)
		for _, scenario := range scenarios {
			measures := nestedMap(report["default"])
			if scenario != "default" {
				measures = nestedMap(sens[scenario])
			} else if len(measures) == 0 {
				measures = report
			}
			bizRows = append(bizRows, map[string]any{
				"dataset_id": datasetID, "method": method, "scenario": scenario,
				"stockout_dollars": measures["stockout_dollars"], "overstock_carrying_cost": measures["overstock_carrying_cost"],
				"analyst_hours_saved": measures["analyst_hours_saved"], "cost_per_correct_finding": measures["cost_per_correct_finding"],
				"net_value": measures["net_value"], "modeled": true,
			})
		}
	}
	curveRows := []map[string]any{}
	for _, raw := range nestedSlice(recorded["learning_curves"]) {
		curve := nestedMap(raw)
		monthly := nestedSlice(curve["monthly"])
		if len(monthly) == 0 {
			monthly = nestedSlice(nestedMap(curve["summary"])["learning_curve"])
		}
		for _, pointRaw := range monthly {
			point := nestedMap(pointRaw)
			learning := nestedMap(point["learning"])
			frozen := nestedMap(point["frozen"])
			baseline := nestedMap(point["baseline"])
			learnMAE := learning["mae"]
			if learnMAE == nil {
				learnMAE = point["learning_mae"]
			}
			frozenMAE := frozen["mae"]
			if frozenMAE == nil {
				frozenMAE = point["frozen_mae"]
			}
			baseMAE := baseline["mae"]
			if baseMAE == nil {
				baseMAE = point["baseline_mae"]
			}
			var delta any
			if lf, ff := asFloatPtr(learnMAE), asFloatPtr(frozenMAE); lf != nil && ff != nil {
				delta = *lf - *ff
			}
			curveRows = append(curveRows, map[string]any{
				"dataset": curve["dataset"], "scenario": curve["scenario"], "month": point["month"],
				"learning_mae": learnMAE, "frozen_mae": frozenMAE, "baseline_mae": baseMAE, "delta_vs_frozen": delta,
			})
		}
	}
	sortMaps(datasets, "dataset_id", "domain_id", "metric")
	sortMaps(lifts, "dataset_id", "method", "metric")
	sortMaps(fdrRows, "domain_id")
	sortMaps(genRows, "pack")
	sortMaps(bizRows, "dataset_id", "method", "scenario")
	sortMaps(curveRows, "dataset", "scenario", "month")
	return map[string][]map[string]any{
		"datasets.csv": datasets, "baseline_lift.csv": lifts, "false_discoveries.csv": fdrRows,
		"generality.csv": genRows, "business_value.csv": bizRows, "learning_curves.csv": curveRows,
	}
}

func sortMaps(rows []map[string]any, keys ...string) {
	sort.Slice(rows, func(i, j int) bool {
		for _, key := range keys {
			a, b := fmt.Sprint(rows[i][key]), fmt.Sprint(rows[j][key])
			if a != b {
				return a < b
			}
		}
		return false
	})
}

func WriteCSV(columns []string, rows []map[string]any) string {
	var buf bytes.Buffer
	w := csv.NewWriter(&buf)
	_ = w.Write(columns)
	for _, row := range rows {
		rec := make([]string, len(columns))
		for i, col := range columns {
			rec[i] = formatScorecardCell(normalizeCSVValue(col, row[col]))
		}
		_ = w.Write(rec)
	}
	w.Flush()
	return buf.String()
}

func normalizeCSVValue(col string, v any) any {
	switch col {
	case "trials", "planted_trials", "month":
		if f := asFloatPtr(v); f != nil && *f == math.Trunc(*f) {
			return int(*f)
		}
	}
	return v
}

func tallyComparisons(rows []map[string]any) map[string]int {
	out := map[string]int{"win": 0, "tie": 0, "loss": 0, "inconclusive": 0}
	for _, row := range rows {
		key := mapString(row, "comparison")
		if _, ok := out[key]; !ok {
			key = "inconclusive"
		}
		out[key]++
	}
	return out
}

// notRunVersions did not run Agent Factory at all. invalidResultsVersions ran it
// for part of their results only. All were published before runs were sealed.
var (
	notRunVersions         = map[string]bool{"1.3.0": true, "1.3.1": true, "1.3.2": true}
	invalidResultsVersions = map[string]bool{"1.3.3": true, "1.4.0": true, "1.7.0": true, "1.7.1": true, "1.7.2": true, "1.8.0": true, "1.9.0": true}
)

const invalidResultsNotice = "> **Invalid results:** The forecast, false discovery, generality, and learning curve sections of the v1.3.3 to v1.9.0 Prove It scorecards are not valid measurements. The forecast rows repeated the last value and did not run the forecasting engine. Every domain was scored on the same rows. Generality did not run Agent Factory. The learning curves used made-up constant data. The corrected results are in `benchmarks/proveit/scorecards/v1.9.0-corrected`."

// RenderMarkdown writes the scorecard page. Keep equal to render_markdown in
// benchmarks/proveit/scorecard.py.
func RenderMarkdown(scorecard map[string]any, tables map[string][]map[string]any) string {
	summary := nestedMap(scorecard["summary"])
	offline := nestedMap(summary["offline_comparisons"])
	gates := nestedMap(scorecard["gates"])
	var b strings.Builder
	version := strings.TrimPrefix(mapString(scorecard, "version"), "v")
	fmt.Fprintf(&b, "# Prove It scorecard v%s\n\n", mapString(scorecard, "version"))
	if notRunVersions[version] {
		b.WriteString("> **Disclaimer:** The published v1.3.0, v1.3.1, and v1.3.2 Prove It scorecards did not execute Agent Factory. Offline fixture results recorded a hardcoded Agent Factory MAE of 0.4. Those artifacts remain superseded. The v1.3.3 scorecard is generated by a pipeline that invokes the `agent-factory` binary.\n\n")
	}
	integrity := nestedMap(scorecard["integrity"])
	if invalidResultsVersions[version] && len(integrity) == 0 {
		b.WriteString(invalidResultsNotice + "\n\n")
	}
	b.WriteString("This scorecard is generated from recorded run output. Offline fixture results and live results stay in separate sections. Modeled retail dollars are estimates, not measured production savings.\n\n")
	fmt.Fprintf(&b, "- Mode: `%s`\n", mapString(scorecard, "mode"))
	fmt.Fprintf(&b, "- Release: `%s`\n", mapString(scorecard, "version"))
	b.WriteString("- Latest stable link: `benchmarks/PROVEIT_SCORECARD.md`\n")
	b.WriteString("- Methodology: `benchmarks/proveit/METHODOLOGY.md`\n")
	fmt.Fprintf(&b, "- FDR gate passed: `%s`\n", formatScorecardCell(asBool(gates["fdr_passed"])))
	fmt.Fprintf(&b, "- Publication complete: `%s`\n", formatScorecardCell(asBool(scorecard["complete"])))
	if hash := mapString(scorecard, "evaluator_hash"); hash != "" {
		fmt.Fprintf(&b, "- Evaluator hash: `%s`\n", hash)
	}
	if scorecard["replication"] != nil {
		rep := nestedMap(scorecard["replication"])
		fmt.Fprintf(&b, "- Replication N: `%s`\n", formatScorecardCell(normalizeCSVValue("trials", rep["n"])))
		if metrics := nestedSlice(rep["metrics"]); len(metrics) > 0 {
			b.WriteString("\n## Replication (worst of N)\n\n| Dataset | Metric | N | Mean | Worst |\n| --- | --- | --- | --- | --- |\n")
			for _, raw := range metrics {
				row := nestedMap(raw)
				fmt.Fprintf(&b, "| %s | %s | %s | %s | %s |\n", mapString(row, "dataset_id"), mapString(row, "metric"), formatScorecardCell(normalizeCSVValue("trials", row["n"])), formatScorecardCell(row["mean"]), formatScorecardCell(row["worst"]))
			}
			b.WriteString("\n")
		} else {
			b.WriteString("\n")
		}
	} else {
		b.WriteString("\n")
	}
	b.WriteString("## Offline comparisons against baselines\n\n| Result | Count |\n| --- | --- |\n")
	fmt.Fprintf(&b, "| Wins | %s |\n| Ties | %s |\n| Losses | %s |\n| Inconclusive | %s |\n\n", formatScorecardCell(normalizeCSVValue("trials", offline["win"])), formatScorecardCell(normalizeCSVValue("trials", offline["tie"])), formatScorecardCell(normalizeCSVValue("trials", offline["loss"])), formatScorecardCell(normalizeCSVValue("trials", offline["inconclusive"])))
	b.WriteString("## Per-dataset results\n\n| Dataset | Metric | Agent Factory | Best baseline | Comparison |\n| --- | --- | --- | --- | --- |\n")
	for _, row := range tables["datasets.csv"] {
		fmt.Fprintf(&b, "| %s | %s | %s | %s (%s) | %s |\n", mapString(row, "dataset_id"), mapString(row, "metric"), formatScorecardCell(row["agent_factory"]), formatScorecardCell(row["best_baseline"]), mapString(row, "best_baseline_method"), mapString(row, "comparison"))
	}
	b.WriteString("\n## Baseline lift\n\n| Dataset | Method | Metric | Lift | Comparison |\n| --- | --- | --- | --- | --- |\n")
	for _, row := range tables["baseline_lift.csv"] {
		fmt.Fprintf(&b, "| %s | %s | %s | %s | %s |\n", mapString(row, "dataset_id"), mapString(row, "method"), mapString(row, "metric"), formatScorecardCell(row["lift"]), mapString(row, "comparison"))
	}
	b.WriteString("\n## False discoveries\n\n| Domain | Trials | FDR | Recall | Passed |\n| --- | --- | --- | --- | --- |\n")
	for _, row := range tables["false_discoveries.csv"] {
		fmt.Fprintf(&b, "| %s | %s | %s | %s | %s |\n", mapString(row, "domain_id"), formatScorecardCell(normalizeCSVValue("trials", row["trials"])), formatScorecardCell(row["fdr"]), formatScorecardCell(row["recall"]), formatScorecardCell(row["passed"]))
	}
	gen := nestedMap(scorecard["generality"])
	b.WriteString("\n## Cross-field generality\n\n")
	fmt.Fprintf(&b, "- Index: `%s`\n- Worst domain: `%s`\n- Runnable non-retail packs: `%s/%s`\n\n", formatScorecardCell(gen["generality_index"]), formatScorecardCell(gen["worst_domain"]), formatScorecardCell(normalizeCSVValue("trials", gen["runnable"])), formatScorecardCell(normalizeCSVValue("trials", gen["n_non_retail"])))
	b.WriteString("| Pack | Field | Runnable | Score | Relative | FDR |\n| --- | --- | --- | --- | --- | --- |\n")
	for _, row := range tables["generality.csv"] {
		fmt.Fprintf(&b, "| %s | %s | %s | %s | %s | %s |\n", mapString(row, "pack"), mapString(row, "field"), formatScorecardCell(row["runnable"]), formatScorecardCell(row["score"]), formatScorecardCell(row["relative"]), formatScorecardCell(row["fdr"]))
	}
	b.WriteString("\n## Retail business value\n\nFigures below are modeled from versioned cost files.\n\n| Method | Scenario | Stockout dollars | Overstock cost | Net value |\n| --- | --- | --- | --- | --- |\n")
	for _, row := range tables["business_value.csv"] {
		if mapString(row, "scenario") != "default" {
			continue
		}
		fmt.Fprintf(&b, "| %s | %s | %s | %s | %s |\n", mapString(row, "method"), mapString(row, "scenario"), formatScorecardCell(row["stockout_dollars"]), formatScorecardCell(row["overstock_carrying_cost"]), formatScorecardCell(row["net_value"]))
	}
	b.WriteString("\n## Learning curves\n\n| Dataset | Scenario | Month | Learning MAE | Frozen MAE | Delta vs frozen |\n| --- | --- | --- | --- | --- | --- |\n")
	for _, row := range tables["learning_curves.csv"] {
		fmt.Fprintf(&b, "| %s | %s | %s | %s | %s | %s |\n", mapString(row, "dataset"), mapString(row, "scenario"), formatScorecardCell(normalizeCSVValue("month", row["month"])), formatScorecardCell(row["learning_mae"]), formatScorecardCell(row["frozen_mae"]), formatScorecardCell(row["delta_vs_frozen"]))
	}
	if len(integrity) > 0 {
		b.WriteString("\n## Sealed runs\n\nAnswers, the repository, and the network were out of reach. Every input, model call, and output was then checked for leaked answers.\n\n| Part | Runs | Isolated | Audit passed |\n| --- | --- | --- | --- |\n")
		for _, name := range slices.Sorted(maps.Keys(integrity)) {
			audit := nestedMap(integrity[name])
			fmt.Fprintf(&b, "| %s | %s | %s | %s |\n", name, formatScorecardCell(normalizeCSVValue("trials", audit["runs"])), formatScorecardCell(asBool(audit["isolated"])), formatScorecardCell(asBool(audit["passed"])))
		}
	}
	b.WriteString("\n## Prior releases\n\nPrior published scorecards used different protocols. They are historical references, not paired offline comparisons.\n\n| Release | Protocol | Headline |\n| --- | --- | --- |\n")
	for _, raw := range nestedSlice(scorecard["prior_releases"]) {
		row := nestedMap(raw)
		fmt.Fprintf(&b, "| %s | %s | %s |\n", mapString(row, "version"), mapString(row, "protocol"), mapString(row, "headline"))
	}
	live := nestedMap(scorecard["live"])
	notes := mapString(live, "notes")
	if notes == "" {
		notes = "Live sweeps are manual, cost-capped, and excluded from pull-request CI."
	}
	status := mapString(live, "status")
	if status == "" {
		status = "not_run"
	}
	fmt.Fprintf(&b, "\n## Live results\n\n- Status: `%s`\n- Notes: %s\n\n", status, notes)
	b.WriteString("## Limitations\n\n- Offline fixtures show the mechanism. They do not prove production savings.\n- Sealed holdout rows, labels, and private seeds stay outside this artifact.\n- Restricted datasets are referenced by license and checksum only.\n- Where Agent Factory loses, ties, or the interval is inconclusive, this scorecard says so.\n")
	return b.String()
}

func defaultPriorReleases() []map[string]any {
	return []map[string]any{
		{"version": "0.9.0", "protocol": "historical_live", "headline": "phases 1-5 and 7-12: 4851/5360 = 90.5%; phase 6 tau-bench Retail: 78/80 = 97.5%"},
		{"version": "1.1.0", "protocol": "offline_fixture", "headline": "in-tree fixture exact-match 1.000 on four starter packs"},
	}
}

// Build aggregates recorded results into the published scorecard object.
func Build(recorded map[string]any, version string) (map[string]any, map[string][]map[string]any) {
	if version == "" {
		version = Version
	}
	tables := CSVTables(recorded)
	missing := []string{}
	for _, raw := range nestedSlice(recorded["missing_datasets"]) {
		missing = append(missing, fmt.Sprint(raw))
	}
	fdrPassed := asBool(nestedMap(recorded["fdr_gate"])["passed"])
	holdoutsComplete := true
	if v, ok := recorded["holdouts_complete"]; ok {
		holdoutsComplete = asBool(v)
	}
	mode := mapString(recorded, "mode")
	if mode == "" {
		mode = "offline"
	}
	prior := recorded["prior_releases"]
	if prior == nil {
		prior = defaultPriorReleases()
	}
	live := recorded["live"]
	if live == nil {
		live = map[string]any{"status": "not_run", "notes": "Live sweeps are manual, require PHASE13_SPEND_CAP_USD, and are excluded from pull-request CI."}
	}
	totals := map[string]any{}
	for name, rows := range tables {
		totals[name] = len(rows)
	}
	scorecard := map[string]any{
		"schema":   "proveit-scorecard-v1",
		"version":  version,
		"mode":     mode,
		"complete": len(missing) == 0 && len(tables["datasets.csv"]) > 0 && len(tables["false_discoveries.csv"]) > 0,
		"summary": map[string]any{
			"offline_comparisons": tallyComparisons(tables["baseline_lift.csv"]),
			"n_datasets":          len(tables["datasets.csv"]),
			"n_lift_rows":         len(tables["baseline_lift.csv"]),
			"pooled_fdr":          nestedMap(recorded["fdr_gate"])["pooled_fdr"],
			"pooled_recall":       nestedMap(recorded["fdr_gate"])["pooled_recall"],
		},
		"gates": map[string]any{
			"fdr_passed":        fdrPassed,
			"fdr_max":           0.05,
			"holdouts_complete": holdoutsComplete,
			"missing_datasets":  missing,
		},
		"generality": map[string]any{
			"generality_index": nestedMap(recorded["generality"])["generality_index"],
			"worst_domain":     nestedMap(recorded["generality"])["worst_domain"],
			"runnable":         nestedMap(recorded["generality"])["runnable"],
			"n_non_retail":     nestedMap(recorded["generality"])["n_non_retail"],
			"formula":          nestedMap(recorded["generality"])["formula"],
		},
		"prior_releases": prior,
		"live":           live,
		"csv_totals":     totals,
		"limitations":    []string{"offline fixtures are not production measurements", "sealed labels are omitted", "restricted datasets are not redistributed"},
	}
	// A summary without its runs is a claim nobody can check, so only runs count.
	if replication := replicationFromRuns(nestedSlice(recorded["replication_runs"])); replication != nil {
		scorecard["replication"] = replication
	}
	if hash := mapString(recorded, "evaluator_hash"); hash != "" {
		scorecard["evaluator_hash"] = hash
	}
	if integrity := nestedMap(recorded["integrity"]); len(integrity) > 0 {
		scorecard["integrity"] = integrity
	}
	return scorecard, tables
}

// integrityErrors says why the recorded runs may not be published. Scorecards
// from before sealed runs are exempt. Keep equal to integrity_errors in
// benchmarks/proveit/scorecard.py.
func integrityErrors(recorded map[string]any, version string) []string {
	version = strings.TrimPrefix(version, "v")
	integrity := nestedMap(recorded["integrity"])
	if len(integrity) == 0 && (notRunVersions[version] || invalidResultsVersions[version]) {
		return nil
	}
	parts := map[string]any{}
	for _, name := range []string{"false_discoveries", "forecast", "generality"} {
		parts[name] = integrity[name]
	}
	live := nestedMap(recorded["live"])
	if status := mapString(live, "status"); status != "" && status != "not_run" {
		parts["live"] = live["integrity"]
	}
	var out []string
	for _, name := range slices.Sorted(maps.Keys(parts)) {
		audit := nestedMap(parts[name])
		reason := ""
		switch runs := asFloatPtr(audit["runs"]); {
		case len(audit) == 0:
			reason = "the result has no seal and audit record"
		case !asBool(audit["isolated"]):
			reason = "the run was not isolated from the answers and the network"
		case !asBool(audit["passed"]) || len(nestedSlice(audit["findings"])) > 0:
			reason = "the audit found a leak"
		case runs == nil || *runs <= 0:
			reason = "the audit saw no runs"
		}
		if reason != "" {
			out = append(out, "sealed run "+name+": "+reason)
		}
	}
	for _, raw := range nestedSlice(recorded["learning_curves"]) {
		if curve := nestedMap(raw); !asBool(curve["future_mutation_ok"]) {
			out = append(out, fmt.Sprintf("learning curve %s/%s: changing the future changed earlier forecasts", mapString(curve, "dataset"), mapString(curve, "scenario")))
		}
	}
	return out
}

// replicationFromRuns summarizes recorded repeated runs. It returns nil when no
// metric was measured more than once, because one run replicates nothing.
func replicationFromRuns(runs []any) map[string]any {
	metrics := []map[string]any{}
	fewest := 0
	for _, raw := range runs {
		run := nestedMap(raw)
		sum, worst, n := 0.0, 0.0, 0
		for _, value := range nestedSlice(run["scores"]) {
			score := asFloatPtr(value)
			if score == nil {
				continue
			}
			if n == 0 || (asBool(run["higher_is_better"]) == (*score < worst) && *score != worst) {
				worst = *score
			}
			sum += *score
			n++
		}
		if n < 2 {
			continue
		}
		if fewest == 0 || n < fewest {
			fewest = n
		}
		metrics = append(metrics, map[string]any{
			"dataset_id": run["dataset_id"], "metric": run["metric"],
			"n": n, "mean": sum / float64(n), "worst": worst,
		})
	}
	if len(metrics) == 0 {
		return nil
	}
	return map[string]any{"n": fewest, "metrics": metrics}
}

// scorecardDir finds the directory of a published version. The version is one
// path segment, and the directory must stay under the scorecards root even when
// it is a symbolic link.
func scorecardDir(version string) (string, error) {
	version = strings.TrimSpace(version)
	if version == "" || version == "latest" {
		version = Version
	}
	version = strings.TrimPrefix(version, "v")
	if err := confine.SafeSegment(version); err != nil {
		return "", errs.Refuse("scorecard version is invalid")
	}
	if v := strings.TrimSpace(os.Getenv("AGENT_FACTORY_PROVEIT_SCORECARD")); v != "" {
		return v, nil
	}
	root := filepath.Join(repoRootGuess(), "benchmarks", "proveit", "scorecards")
	dir := filepath.Join(root, "v"+version)
	if _, err := os.Lstat(dir); err != nil {
		return dir, nil // nothing to read, so the caller reports it as missing
	}
	if _, err := confine.Path(root, "v"+version); err != nil {
		return "", err
	}
	return dir, nil
}

func ScanPublication(root string) []string {
	var errors []string
	_ = filepath.Walk(root, func(path string, info os.FileInfo, err error) error {
		if err != nil || info == nil || info.IsDir() {
			return nil
		}
		raw, readErr := os.ReadFile(path)
		if readErr != nil {
			return nil
		}
		text := strings.ReplaceAll(string(raw), "\r\n", "\n")
		rel, _ := filepath.Rel(root, path)
		rel = filepath.ToSlash(rel)
		if scorecardSecretRE.MatchString(text) {
			errors = append(errors, rel+" contains a secret-like value")
		}
		if scorecardAbsPath.MatchString(text) {
			errors = append(errors, rel+" contains an absolute path")
		}
		if scorecardSealedRE.MatchString(text) {
			errors = append(errors, rel+" contains sealed-holdout data")
		}
		if scorecardRestrict.MatchString(text) {
			errors = append(errors, rel+" contains a restricted dataset payload")
		}
		if strings.Contains(text, "\\") && (strings.HasSuffix(path, ".json") || strings.HasSuffix(path, ".csv") || strings.HasSuffix(path, ".md")) {
			errors = append(errors, rel+" contains a Windows path separator")
		}
		return nil
	})
	sort.Strings(errors)
	return errors
}

func readNormalized(path string) (string, error) {
	raw, err := os.ReadFile(path)
	return strings.ReplaceAll(string(raw), "\r\n", "\n"), err
}

// Verify fails closed on missing, inconsistent, or leaking artifacts.
func Verify(dir, expectedCommit string, requireGates bool) []string {
	var errors []string
	if dir == "" {
		found, err := scorecardDir("")
		if err != nil {
			return []string{err.Error()}
		}
		dir = found
	}
	for _, name := range scorecardRequired {
		if _, err := os.Stat(filepath.Join(dir, name)); err != nil {
			errors = append(errors, "missing "+name)
		}
	}
	if len(errors) > 0 {
		return errors
	}
	manifest := readJSONFile(filepath.Join(dir, "manifest.json"))
	scorecard := readJSONFile(filepath.Join(dir, "scorecard.json"))
	recorded := readJSONFile(filepath.Join(dir, "recorded.json"))
	rebuilt, tables := Build(recorded, mapString(manifest, "version"))
	errors = append(errors, scorecardDifferences(rebuilt, scorecard)...)
	if !asBool(rebuilt["complete"]) {
		errors = append(errors, "scorecard is incomplete")
	}
	missing := nestedSlice(recorded["missing_datasets"])
	if len(missing) > 0 {
		parts := make([]string, 0, len(missing))
		for _, item := range missing {
			parts = append(parts, fmt.Sprint(item))
		}
		errors = append(errors, "missing datasets: "+strings.Join(parts, ", "))
	}
	if requireGates && !asBool(nestedMap(rebuilt["gates"])["fdr_passed"]) {
		errors = append(errors, "blocking FDR gate failed")
	}
	if requireGates && !asBool(nestedMap(rebuilt["gates"])["holdouts_complete"]) {
		errors = append(errors, "sealed holdout results are incomplete")
	}
	if requireGates {
		errors = append(errors, integrityErrors(recorded, mapString(manifest, "version"))...)
	}
	for _, name := range scorecardCSVFiles {
		published, err := readCSVFile(filepath.Join(dir, name))
		if err != nil {
			errors = append(errors, name+" unreadable")
			continue
		}
		if len(published) != len(tables[name]) {
			errors = append(errors, fmt.Sprintf("%s row count %d != recorded %d", name, len(published), len(tables[name])))
		}
		text, err := readNormalized(filepath.Join(dir, name))
		if err != nil {
			errors = append(errors, name+" unreadable")
			continue
		}
		if len(published) == len(tables[name]) && text != WriteCSV(csvColumns[name], tables[name]) {
			errors = append(errors, name+" values do not match recorded results")
		}
		sum := sha256.Sum256([]byte(text))
		switch want := mapString(nestedMap(manifest["csv_sha256"]), name); want {
		case hex.EncodeToString(sum[:]):
		case "":
			errors = append(errors, name+" has no checksum in the manifest")
		default:
			errors = append(errors, name+" checksum does not match manifest")
		}
	}
	markdown, _ := os.ReadFile(filepath.Join(dir, "SCORECARD.md"))
	if strings.ReplaceAll(string(markdown), "\r\n", "\n") != RenderMarkdown(rebuilt, tables) {
		errors = append(errors, "SCORECARD.md is inconsistent with recorded results")
	}
	if expectedCommit != "" && mapString(manifest, "commit") != expectedCommit {
		errors = append(errors, fmt.Sprintf("manifest commit %s does not match %s", mapString(manifest, "commit"), expectedCommit))
	}
	errors = append(errors, ScanPublication(dir)...)
	return errors
}

// scorecardDifferences lists the top-level scorecard.json fields that differ
// from the values rebuilt from recorded.json.
func scorecardDifferences(rebuilt, published map[string]any) []string {
	raw, err := json.Marshal(rebuilt)
	if err != nil {
		return []string{"scorecard.json cannot be rebuilt: " + err.Error()}
	}
	want := map[string]any{}
	if err := json.Unmarshal(raw, &want); err != nil {
		return []string{"scorecard.json cannot be rebuilt: " + err.Error()}
	}
	var out []string
	for key, value := range want {
		if !reflect.DeepEqual(value, published[key]) {
			out = append(out, "scorecard.json "+key+" is inconsistent with recorded results")
		}
	}
	for key := range published {
		if _, ok := want[key]; !ok {
			out = append(out, "scorecard.json "+key+" is not in recorded results")
		}
	}
	sort.Strings(out)
	return out
}

func readJSONFile(path string) map[string]any {
	raw, err := os.ReadFile(path)
	if err != nil {
		return map[string]any{}
	}
	var out map[string]any
	if err := json.Unmarshal(raw, &out); err != nil {
		return map[string]any{}
	}
	return out
}

func readCSVFile(path string) ([]map[string]string, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	rows, err := csv.NewReader(f).ReadAll()
	if err != nil {
		return nil, err
	}
	if len(rows) == 0 {
		return nil, nil
	}
	header := rows[0]
	out := make([]map[string]string, 0, len(rows)-1)
	for _, rec := range rows[1:] {
		item := map[string]string{}
		for i, key := range header {
			if i < len(rec) {
				item[key] = rec[i]
			}
		}
		out = append(out, item)
	}
	return out, nil
}

// Load reads a published scorecard directory.
func Load(version string) (map[string]any, error) {
	dir, err := scorecardDir(version)
	if err != nil {
		return nil, err
	}
	if _, err := os.Stat(filepath.Join(dir, "scorecard.json")); err != nil {
		return nil, errs.NewNotFound("proveit scorecard " + version)
	}
	scorecard := readJSONFile(filepath.Join(dir, "scorecard.json"))
	markdown, _ := os.ReadFile(filepath.Join(dir, "SCORECARD.md"))
	manifest := readJSONFile(filepath.Join(dir, "manifest.json"))
	return map[string]any{
		"version":   mapString(scorecard, "version"),
		"dir":       filepath.ToSlash(filepath.Join("benchmarks", "proveit", "scorecards", "v"+strings.TrimPrefix(mapString(scorecard, "version"), "v"))),
		"scorecard": scorecard,
		"manifest":  manifest,
		"markdown":  string(markdown),
		"errors":    Verify(dir, "", true),
	}, nil
}

// List lists published scorecard versions.
func List() []map[string]any {
	root := filepath.Join(repoRootGuess(), "benchmarks", "proveit", "scorecards")
	entries, err := os.ReadDir(root)
	if err != nil {
		return []map[string]any{}
	}
	var out []map[string]any
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		version := strings.TrimPrefix(entry.Name(), "v")
		out = append(out, map[string]any{"version": version, "dir": filepath.ToSlash(filepath.Join("benchmarks", "proveit", "scorecards", entry.Name()))})
	}
	sort.Slice(out, func(i, j int) bool { return fmt.Sprint(out[i]["version"]) < fmt.Sprint(out[j]["version"]) })
	return out
}

// WriteArtifacts writes the published scorecard files into outDir.
func WriteArtifacts(outDir, version, commit string, recorded, card map[string]any, tables map[string][]map[string]any, markdown string) error {
	if err := os.MkdirAll(outDir, 0o755); err != nil {
		return err
	}
	csvHash := map[string]any{}
	for _, name := range scorecardCSVFiles {
		text := WriteCSV(csvColumns[name], tables[name])
		if err := os.WriteFile(filepath.Join(outDir, name), []byte(text), 0o644); err != nil {
			return err
		}
		sum := sha256.Sum256([]byte(text))
		csvHash[name] = hex.EncodeToString(sum[:])
	}
	if err := os.WriteFile(filepath.Join(outDir, "SCORECARD.md"), []byte(markdown), 0o644); err != nil {
		return err
	}
	raw, _ := json.MarshalIndent(card, "", "  ")
	if err := os.WriteFile(filepath.Join(outDir, "scorecard.json"), append(raw, '\n'), 0o644); err != nil {
		return err
	}
	rec, _ := json.MarshalIndent(recorded, "", "  ")
	if err := os.WriteFile(filepath.Join(outDir, "recorded.json"), append(rec, '\n'), 0o644); err != nil {
		return err
	}
	manifest := map[string]any{"schema": "proveit-manifest-v1", "version": version, "commit": commit, "mode": card["mode"], "csv_sha256": csvHash}
	man, _ := json.MarshalIndent(manifest, "", "  ")
	return os.WriteFile(filepath.Join(outDir, "manifest.json"), append(man, '\n'), 0o644)
}

// WriteGolden is used by tests to compare deterministic CSV and Markdown.
func WriteGolden(recorded map[string]any, version string) (map[string]string, string) {
	scorecard, tables := Build(recorded, version)
	out := map[string]string{}
	for _, name := range scorecardCSVFiles {
		out[name] = WriteCSV(csvColumns[name], tables[name])
	}
	return out, RenderMarkdown(scorecard, tables)
}
