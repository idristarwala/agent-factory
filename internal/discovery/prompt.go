package discovery

import (
	"encoding/json"
	"fmt"
	"strings"

	"github.com/idristarwala/agent-factory/internal/model"
	"github.com/idristarwala/agent-factory/internal/providers"
)

const (
	// DefaultPromptTokens is how much one discovery turn may send to the model.
	DefaultPromptTokens = 24000
	minPromptTokens     = 4000

	explorePerTurn  = 4
	exploreMaxRows  = 30
	exploreMaxBytes = 3000
)

// observation is what one look at the data returned.
type observation struct {
	Turn   int
	Kind   string
	Query  string
	Rows   int
	Result any
	Error  string
}

func (o observation) view(full bool) map[string]any {
	out := map[string]any{"turn": o.Turn, "kind": o.Kind, "query": o.Query}
	if !full {
		out["query"] = clipDiscoveryText(o.Query, 160)
	}
	if o.Error != "" {
		out["error"] = clipDiscoveryText(o.Error, 300)
		return out
	}
	out["rows"] = o.Rows
	if full {
		out["result"] = o.Result
	} else if raw, err := json.Marshal(o.Result); err == nil {
		out["result_start"] = clipDiscoveryText(string(raw), 200)
	}
	return out
}

// promptView says how much of a run's history one prompt carries. Each level
// sends less than the one before it. The open and supported ideas, with their
// evidence, are in all of them. So is everything the last turn's queries returned,
// because an agent that asked for a result has to see it.
type promptView struct {
	observations int // the newest ones sent in full
	older        int // earlier ones sent as one line
	rejected     int // the newest rejected ideas sent in full
	summaries    int // earlier rejected ideas sent as one line
	scan         bool
	tables       int // 2 is everything, 1 leaves out samples, 0 is names only
	signals      int
	// clipped also shortens the last turn's results. It is the last resort.
	clipped bool
}

var promptViews = []promptView{
	{observations: 24, older: 40, rejected: 24, summaries: 60, scan: true, tables: 2, signals: 24},
	{observations: 16, older: 40, rejected: 16, summaries: 60, scan: true, tables: 2, signals: 24},
	{observations: 12, older: 30, rejected: 12, summaries: 60, tables: 2, signals: 24},
	{observations: 8, older: 20, rejected: 8, summaries: 60, tables: 2, signals: 16},
	{observations: 8, older: 20, rejected: 8, summaries: 60, tables: 1, signals: 16},
	{observations: 4, older: 12, rejected: 6, summaries: 60, tables: 1, signals: 12},
	{observations: 0, older: 8, rejected: 3, summaries: 60, tables: 1, signals: 8},
	{observations: 0, older: 4, rejected: 1, summaries: 40, tables: 0, signals: 6},
	{observations: 1, older: 4, rejected: 0, summaries: 20, tables: 0, signals: 3, clipped: true},
	{observations: 0, older: 1, rejected: 0, summaries: 20, tables: 0, signals: 3, clipped: true},
}

// fitPrompt builds the fullest request that stays within the token limit.
func fitPrompt(limit int, build func(promptView) providers.Request) (providers.Request, error) {
	if limit <= 0 {
		limit = DefaultPromptTokens
	}
	limit = max(limit, minPromptTokens)
	size := 0
	for _, view := range promptViews {
		req := safeDiscoveryRequest(build(view))
		if size = EstimatePromptTokens(req); size <= limit {
			return req, nil
		}
	}
	return providers.Request{}, fmt.Errorf("the discovery prompt needs %d tokens and the limit is %d", size, limit)
}

func ledgerView(ledger discoveryLedger, view promptView) map[string]any {
	live, settled := []map[string]any{}, []discoveryLedgerEntry{}
	for _, entry := range ledger.entries {
		switch entry.Status {
		case ledgerOpen, ledgerSupported, ledgerLead:
			live = append(live, entry.view())
		default:
			settled = append(settled, entry)
		}
	}
	out := map[string]any{"current": live}
	cut := max(0, len(settled)-view.rejected)
	recent := []map[string]any{}
	for _, entry := range settled[cut:] {
		recent = append(recent, entry.view())
	}
	out["settled"] = recent
	if cut > 0 {
		lines := []string{}
		for _, entry := range settled[max(0, cut-view.summaries):cut] {
			lines = append(lines, entry.short())
		}
		out["settled_earlier"] = map[string]any{"count": cut, "ideas": lines}
	}
	return out
}

func observationView(seen []observation, view promptView) map[string]any {
	cut := max(0, len(seen)-view.observations)
	for !view.clipped && cut > 0 && seen[cut-1].Turn == seen[len(seen)-1].Turn {
		cut--
	}
	recent, older := []map[string]any{}, []map[string]any{}
	for _, item := range seen[cut:] {
		recent = append(recent, item.view(true))
	}
	for _, item := range seen[max(0, cut-view.older):cut] {
		older = append(older, item.view(false))
	}
	return map[string]any{"recent": recent, "earlier": older, "total": len(seen)}
}

// tableViews is the data dictionary at each promptView.tables level. It is built
// once, because it reads every row.
func tableViews(tables []DiscoveryTable) [3][]map[string]any {
	full := tableMaps(tables)
	out := [3][]map[string]any{2: full}
	for i, row := range full {
		short := map[string]any{}
		for key, value := range row {
			switch key {
			case "example", "series_over_time", "column_types", "schema_warnings":
			default:
				short[key] = value
			}
		}
		out[1] = append(out[1], short)
		out[0] = append(out[0], map[string]any{"table": row["table"], "rows": row["rows"], "time_column": row["time_column"], "slice_columns": tables[i].Dims, "measures": row["measures"]})
	}
	return out
}

func discoveryPlanSchema() map[string]any {
	object := map[string]any{"type": "array", "items": map[string]any{"type": "object"}}
	return map[string]any{
		"type":                 "object",
		"additionalProperties": false,
		"properties": map[string]any{
			"kind":       map[string]any{"type": "string"},
			"starlark":   map[string]any{"type": "string"},
			"sql":        map[string]any{"type": "string"},
			"measure":    map[string]any{"type": "string"},
			"mechanism":  map[string]any{"type": "string"},
			"slice_keys": map[string]any{"type": "array", "items": map[string]any{"type": "string"}},
			"answer":     map[string]any{"type": "string"},
			"findings":   object,
			"tests":      object,
			"explore":    object,
			"hypotheses": object,
			"dropped":    object,
		},
	}
}

// discoveryMechanisms is the pack's vocabulary plus the shapes any data can have.
// It is a list of names to choose from. An agent may use a name of its own.
func discoveryMechanisms(d model.Domain) []string {
	names := append([]string{}, d.PatternVocab.Mechanisms...)
	if len(uniqueNonEmpty(names)) == 0 {
		names = append(names, sliceMechanisms...)
	}
	return uniqueNonEmpty(append(names, timeMechanisms...))
}

func discoveryLoopPrompt(req Request, keys []string, measure string, turn, turns int) string {
	return strings.TrimSpace(fmt.Sprintf(`You investigate a dataset for real patterns. This is turn %d of at most %d. The user gives a goal and data. You work out where to look.
Goal: %s

Work like an analyst. Look at the data, form an idea, test it, and use what you learn for the next idea. You get the results of every query and the reasons for every rejection on the next turn.

What you have:
- tables: every kind of row, its slice_columns with example values, and its numeric measures. All of these columns are open to you. Suggested slice_keys are %v and the suggested measure is %q, but do not stop there.
- signals: slices that stand out, strongest first. "differs_from_rest" compares a slice with other rows. "level_change_over_time" and "run_of_zeros" compare a slice with its own past. "swing_change_over_time" means the ups and downs changed around a similar or new level, as when a repeating cycle breaks. These are leads, not proof. Weak ones are usually noise.
- observations: what your earlier queries returned. "recent" holds full results. "earlier" holds only the start of each. To see one in full again, run the same query again.
- ledger: "current" holds open ideas and supported findings. "settled" holds ideas that were rejected, with the reasons, or dropped.

Return JSON with these keys. Leave out what you do not need.
- "explore": up to %d queries to look at the data, as [{"sql": "..."}] or [{"starlark": "..."}]. You see up to %d rows of each on the next turn. Group and aggregate instead of listing rows. Join tables, compare periods, break a slice down, and check other explanations.
- "hypotheses": ideas to follow up on a later turn, as [{"statement", "slice", "measure"}]. Each one stays open until you test its slice or drop it.
- "dropped": open ideas you no longer believe, as [{"id", "reason"}].
- "findings": lasting differences or changes to test now, as [{"mechanism", "slice", "measure", "statement", "compare_with", "values"}]. The engine tests each one itself.
  - statement: one or two sentences on what is wrong, where, since when, and the numbers that show it. People read this.
  - compare_with: "others" to test the slice against the other rows, or "past" to test whether the slice itself changed over time. When something started, stopped, rose, or fell at some point, use "past".
  - values: only when the measure is not a plain column, such as a rate, a ratio, a count, a gap between two dates, or anything that needs a join. Give {"sql": "..."} or {"starlark": "..."} that returns one row for each slice value and day (or record), for every slice and not only yours, with the slice's columns, the date, and the value in a column named like measure. Example: {"slice": {"region": "north"}, "measure": "fail_rate", "compare_with": "past", "values": {"sql": "SELECT region, date(ts) AS day, avg(failed) AS fail_rate FROM jobs GROUP BY 1, 2"}}. Do not group by month: a few points prove nothing, and the engine averages for you. The engine tests that value, and runs the same query again on the later data.
- "tests": events that start and stop, to test now, as [{"mechanism", "slice", "measure", "rule", "threshold", "min_run"}]. rule is "zero_run" (at least min_run zeros in a row), "threshold_cross" (at least min_run values at or above threshold), or "mean_shift" (the second half differs from the first by at least threshold).

Rules:
- slice maps column names to exact values, such as {"column": "value"}. Give every column that pins down the affected rows. If a narrow slice explains a broad one, report only the narrow one.
- mechanism says what happened. Use a name from the mechanisms list when one fits, and your own short name when none does. One series can have more than one mechanism, such as a level shift and a changed cycle.
- The engine computes p-values, and each idea you test makes the bar higher for all of them. Explore first, and test what the evidence supports. Each finding is checked again on data you cannot see. Do not report a p-value.
- Report what looks abnormal. Stores, products, and people always differ in size, so a total or an average that is merely higher or lower than the rest is not a finding. Compare rates and ratios, and compare a slice with its own past. Entries with the status "lead" and the signals are places to look, never answers. Nothing becomes a finding unless you report it.
- Name a change over time by its signals. A level change alone is a jump in level. A swing change alone is a changed cycle or spread, not a jump. When both signals are present, report both.
- For an event that ended, such as a run of zeros or a burst, use "tests", not "findings".
- There can be several separate patterns, in different tables. Do not repeat what the ledger already settled.
- "impact" on an idea is the change in profit the engine estimates from prices, costs, and margins in the tables. Spend your turns on what costs or earns the most. More sales at a lower margin can lose money, so check both.
- When nothing is left to look at, return empty lists. If the data looks like noise, that is a good answer.

SQL is one SELECT that may JOIN the named tables, or read the records union. A column whose name is a reserved word is also available under a safe alias, such as sql_table for table. Use that alias, or quote the original name.
Starlark is not Python: no imports, classes, "is", "**", f-strings, try, or list.sort (use sorted). sum, min, max, len and the stats module work. Set result to what you want to see. Globals: records, tables, table_schemas, slice_keys, group_by, measure, time_fields. Every row is in records, including a table column that names the source table. tables holds the same rows split by table name, with numbers, booleans, and dates kept as typed values.`,
		turn, turns, clipDiscoveryText(req.Question, 4000), keys, measure, explorePerTurn, exploreMaxRows))
}
