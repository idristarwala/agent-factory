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
	DefaultPromptTokens = 40000
	minPromptTokens     = 4000

	explorePerTurn  = 8
	exploreMaxRows  = 40
	exploreMaxBytes = 4000
	maxNotes        = 4000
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
		out["result"] = compactRows(o.Result)
	} else if raw, err := json.Marshal(o.Result); err == nil {
		out["result_start"] = clipDiscoveryText(string(raw), 200)
	}
	return out
}

// compactRows names the columns once instead of on every row.
func compactRows(result any) any {
	rows, ok := result.([]any)
	if !ok || len(rows) < 3 {
		return result
	}
	cols := []string{}
	lines := make([]any, 0, len(rows))
	for i, item := range rows {
		row, ok := item.(map[string]any)
		if !ok {
			return result
		}
		if i == 0 {
			cols = sortedColumns(row)
		}
		line := make([]any, len(cols))
		for n, col := range cols {
			value, known := row[col]
			if !known || len(row) != len(cols) {
				return result
			}
			line[n] = value
		}
		lines = append(lines, line)
	}
	return map[string]any{"columns": cols, "rows": lines}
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
	synthesis    bool
	tables       int // 2 is everything, 1 leaves out samples, 0 is names only
	// clipped also shortens the last turn's results. It is the last resort.
	clipped bool
}

var promptViews = []promptView{
	{observations: 24, older: 40, rejected: 24, summaries: 60, synthesis: true, tables: 2},
	{observations: 16, older: 40, rejected: 16, summaries: 60, synthesis: true, tables: 2},
	{observations: 12, older: 30, rejected: 12, summaries: 60, tables: 2},
	{observations: 8, older: 20, rejected: 8, summaries: 60, tables: 2},
	{observations: 8, older: 20, rejected: 8, summaries: 60, tables: 1},
	{observations: 4, older: 12, rejected: 6, summaries: 60, tables: 1},
	{observations: 0, older: 8, rejected: 3, summaries: 60, tables: 1},
	{observations: 0, older: 4, rejected: 1, summaries: 40, tables: 0},
	{observations: 1, older: 4, rejected: 0, summaries: 20, tables: 0, clipped: true},
	{observations: 0, older: 1, rejected: 0, summaries: 20, tables: 0, clipped: true},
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
		case ledgerOpen, ledgerSupported:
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

// discoveryPlanSchema lists the keys an answer may have. A model fills in whatever
// it is offered, so each part of a run is offered only what it is for.
func discoveryPlanSchema(testing, explaining bool) map[string]any {
	object := map[string]any{"type": "array", "items": map[string]any{"type": "object"}}
	keys := map[string]any{"notes": map[string]any{"type": "string"}, "explore": object, "hypotheses": object, "dropped": object}
	if testing {
		keys["findings"], keys["tests"] = object, object
	}
	if explaining {
		keys["causes"] = object
	}
	schema := map[string]any{"type": "object", "additionalProperties": false, "properties": keys}
	if !testing {
		schema["required"] = []string{"explore", "hypotheses", "notes"}
	}
	return schema
}

// discoveryMechanisms is the pack's vocabulary plus the shapes any data can have.
// It is a list of names to choose from. An agent may use a name of its own.
func discoveryMechanisms(d model.Domain, packFits bool) []string {
	names := []string{}
	if packFits {
		names = append(names, d.PatternVocab.Mechanisms...)
	}
	if len(uniqueNonEmpty(names)) == 0 {
		names = append(names, sliceMechanisms...)
	}
	return uniqueNonEmpty(append(names, timeMechanisms...))
}

func (x *exploration) instructions(turn int) string {
	switch {
	case x.explaining:
		return discoveryCausePrompt(x.req, turn, x.turnsEnd)
	case x.testing:
		return discoveryTestPrompt(x.req, x.keys, x.measure, turn, x.turns)
	}
	return discoveryLookPrompt(x.req, turn, x.turns)
}

const discoverySQLNotes = `SQL is one SELECT that may JOIN the named tables, or read the records union. A column whose name is a reserved word is also available under a safe alias, such as sql_table for table. Use that alias, or quote the original name.
Starlark is not Python: no imports, classes, "is", "**", f-strings, try, or list.sort (use sorted). sum, min, max, len and the stats, math, time, json and re modules work (math.log/exp/sqrt/pow/floor/ceil/round, time.parse_time/days_between/add_days/day_of_week/week_of_year, json.encode/decode, re.match/search/findall/sub). Set result to what you want to see. Globals: records, tables, table_schemas, time_fields. Every row is in records, including a table column that names the source table. tables holds the same rows split by table name, with numbers, booleans, and dates kept as typed values.`

// discoveryLookPrompt is for the turns in which the agent finds its own way around
// the data. It says nothing about tests, so that the agent thinks about the
// business and not about what is easy to test.
func discoveryLookPrompt(req Request, turn, turns int) string {
	return strings.TrimSpace(fmt.Sprintf(`You are an analyst with access to an organization's data. Something may be going wrong in it, or nothing. Find real problems and their causes. This is turn %d of %d, and the last third is for testing what you found.
Goal: %s

What you have:
- tables: every table with its columns, example values, and an example row.
- not_looked_at: what none of your queries has read yet: tables, columns, tables that belong together and were never joined, tables never viewed over time or by weekday, and under "split_by" the columns, also of joined tables, that no query has broken a table down by. Problems hide there. Work through it.
- observations: what your queries returned. "recent" holds full results. "earlier" holds only the start of each. To see one in full again, run the same query again.
- notes: what you wrote down last time.
- ledger: "current" holds the problems you suspect. "settled" holds what was dropped or rejected.
- track_record: how each kind of finding turned out later, when known. It proves nothing about this data.

Return one JSON object with these keys. Nothing happens on a turn without "explore", so every answer has it until you have looked everywhere.
- "explore": up to %d queries, as [{"sql": "..."}] or [{"starlark": "..."}]. You see up to %d rows of each on the next turn. Use all of them while there is something to look at.
- "hypotheses": problems you suspect, in your own words, as [{"statement", "slice", "measure"}]. statement says what goes wrong, where, and since when. slice maps the columns that pin it down to their exact values, such as {"column": "value"}. measure is the value that shows it, and it may be one that you compute.
- "dropped": suspicions that turned out wrong, as [{"id", "reason", "query"}]. query is the query you ran that settles it. It has to break the data down by the columns of the slice.
- "notes": what you know so far, with the numbers: how things work, what looks wrong, and what you checked and found normal. At most 300 words. They replace your earlier notes, and you get them back every turn, while old query results get shortened.

How to look:
- First understand how the organization works: what each table records and how one step leads to the next. Then think about what can go wrong at each step, such as things that arrive late, get lost, get done twice, cost too much, fail, or are recorded differently in two places, and compute the value that would show it. Most of these are no column: they are rates, gaps between dates, ratios, counts, or differences between two tables.
- Take each such value and break it down by every column that could matter, one at a time. Join other tables to get at their columns. Look at it over time by month, and by weekday.
- When a value stands out somewhere, even a little, narrow it down before you judge it: split that part by every other column and by weekday, and look at when it began. A large problem in a small part looks like a small one in the whole. Report the narrowest slice that holds the whole problem.
- Places, products, and people always differ somewhat, and a value that was always a little higher is normal. A weekday that is always quiet or busy, or a season, is how the work goes and not a problem. A problem is a value far outside the range of the others, or one that changed while the others did not.
- There can be several problems, in different tables. Finding one does not end the search.
- When you have looked everywhere, return an empty "explore" list.

%s`, turn, turns, clipDiscoveryText(req.Question, 4000), explorePerTurn, exploreMaxRows, discoverySQLNotes))
}

// discoveryTestPrompt is for the turns in which the agent turns what it suspects
// into tests. It can still look at more data.
func discoveryTestPrompt(req Request, keys []string, measure string, turn, turns int) string {
	return strings.TrimSpace(fmt.Sprintf(`You are an analyst with access to an organization's data. You looked around it, and now you test what you suspect. This is turn %d of %d.
Goal: %s

What you have:
- ledger: "current" holds the problems you suspect and the findings that passed. "settled" holds what was rejected, with the reasons, or dropped. Test every open problem. When a test was rejected because of how you measured it, test it again in a better way.
- track_record: how each kind of finding turned out later, when known. It proves nothing about this data.
- observations: what your queries returned. "recent" holds full results. "earlier" holds only the start of each. To see one in full again, run the same query again.
- notes: what you wrote down last time. Return "notes" to replace them.
- tables: every table with its columns. Suggested slice_keys are %v and the suggested measure is %q, but do not stop there.
- not_looked_at: what none of your queries has read yet. Keep looking there with "explore" while you test.

Return JSON with these keys. Leave out what you do not need.
- "findings": problems to test now, as [{"mechanism", "slice", "measure", "statement", "compare_with", "values"}]. The engine tests each one itself.
  - statement: one or two sentences on what is wrong, where, since when, and the numbers that show it. People read this.
  - slice: maps column names to exact values, such as {"column": "value"}. Give every column that pins down the affected rows. If a narrow slice explains a broad one, report only the narrow one, and when the ledger names a part that is worse than the whole, test that part.
  - A weekday or another part of the time can be part of the slice when the values query returns it as a column, such as {"site": "A", "weekday": "1"}.
  - compare_with: "past" to test whether the slice itself changed over time. Use it when something started, stopped, rose, or fell, suddenly or slowly. "others" to test the slice against the other rows, for something that was wrong all along.
  - values: only when the measure is not a plain column, such as a rate, a ratio, a count, a gap between two dates, or anything that needs a join. Give {"sql": "..."} or {"starlark": "..."} that returns one row for each slice value and day (or record), for every slice and not only yours, with the slice's columns, the date, and the value in a column named like measure. Example: {"slice": {"region": "north"}, "measure": "fail_rate", "compare_with": "past", "values": {"sql": "SELECT region, date(ts) AS day, avg(failed) AS fail_rate FROM jobs GROUP BY 1, 2"}}. Do not group by month: a few points prove nothing, and the engine averages for you. The engine tests that value, and runs the same query again on the later data.
  - mechanism: what happened. Use a name from the mechanisms list when one fits, and your own short name when none does.
- "tests": events that start and stop, such as a run of zeros or a burst, as [{"mechanism", "slice", "measure", "rule", "threshold", "min_run"}]. rule is "zero_run" (at least min_run zeros in a row), "threshold_cross" (at least min_run values at or above threshold), or "mean_shift" (the second half differs from the first by at least threshold).
- "explore": up to %d more queries, as [{"sql": "..."}] or [{"starlark": "..."}]. You see up to %d rows of each on the next turn.
- "hypotheses": new problems you suspect, as [{"statement", "slice", "measure"}]. Each one stays open until you test its slice or drop it.
- "dropped": open problems that turned out wrong, as [{"id", "reason", "query"}]. query is the query you ran that settles it. It has to break the data down by the columns of the slice.

Rules:
- The engine computes p-values, and each idea you test makes the bar higher for all of them. Test what the evidence supports. Each finding is checked again on data you cannot see. Do not report a p-value.
- Stores, products, and people always differ, so a total, an average, or a rate that was always somewhat higher or lower than the rest is not a finding. A weekday that is always quiet or busy, or a season, is how the work goes and not a problem.
- "regime_shift" and "trend_shift" mean the level changed. "seasonality_break" and "variance_spike" mean the ups and downs changed around a similar level. One series can have both, and then report both.
- Do not repeat what the ledger already settled.
- "impact" on an idea is the change in profit the engine estimates from prices, costs, and margins in the tables. Spend your turns on what costs or earns the most. More sales at a lower margin can lose money, so check both.
- When every problem is settled and nothing is left to look at, return empty lists. If the data looks like noise, that is a good answer.

%s`, turn, turns, clipDiscoveryText(req.Question, 4000), keys, measure, explorePerTurn, exploreMaxRows, discoverySQLNotes))
}

// discoveryCausePrompt is for the turns in which the agent explains what it found.
func discoveryCausePrompt(req Request, turn, turns int) string {
	return strings.TrimSpace(fmt.Sprintf(`You are an analyst with access to an organization's data. You found problems in it, and the engine confirmed that they are real. Now find out why each one happens. This is turn %d of %d.
Goal: %s

What you have:
- ledger: under "current", the entries with the status "supported" are your confirmed findings, each with an id. Their slice and numbers are settled. Their cause may be missing, guessed, or only a symptom.
- observations: what your queries returned. "recent" holds full results. "earlier" holds only the start of each.
- notes: what you wrote down last time. Return "notes" to replace them.
- tables: every table with its columns.
- not_looked_at: what none of your queries has read yet. A cause can be there.

How to find a cause:
- Write down two or three different explanations for each finding, and for each one what the data would show if it were true. Then run the query that tells them apart.
- Go through the other tables. What did the affected rows share that the rest did not: a supplier, a person, a machine, a product, a setting, a price, an earlier step that came late or went missing? What changed at the time the problem began? Compare the affected rows with the unaffected ones, before and after.
- Ask why once more. If a value is off because another value is off, follow that one. Two findings can have one cause.
- A part that holds the whole problem explains it better than the part you reported.

Return JSON with these keys. Leave out what you do not need.
- "explore": up to %d queries, as [{"sql": "..."}] or [{"starlark": "..."}]. You see up to %d rows of each on the next turn.
- "causes": as [{"id", "cause", "query"}]. id is the finding. cause is one or two sentences on why it happens, with the numbers. It is added to the text of the finding, which stays as it is. query is the query you ran that shows the cause, exactly as you ran it. Give a cause only when the data shows it. When nothing in the data explains a finding, leave it as it is.
- "findings": the problem the cause itself is, when it lies in another slice or another value than the finding, as [{"mechanism", "slice", "measure", "statement", "compare_with", "values"}]. The engine tests it like every other. compare_with is "past" or "others". values is {"sql": "..."} with one row for each slice value and day (or record), for every slice and not only yours, with the slice's columns, the date, and the value in a column named like measure.
- "notes": what you know so far about the causes.

When every cause is settled, return an empty "explore" list.

%s`, turn, turns, clipDiscoveryText(req.Question, 4000), explorePerTurn, exploreMaxRows, discoverySQLNotes))
}
