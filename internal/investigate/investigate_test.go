package investigate

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/idristarwala/agent-factory/internal/codemode"
	"github.com/idristarwala/agent-factory/internal/economics"
	"github.com/idristarwala/agent-factory/internal/providers"
)

func sampleDataset(t *testing.T) *CurrentRecords {
	t.Helper()
	data, err := OpenRecords(map[string][]map[string]any{
		"sales": {
			{"id": "1", "store_id": "S1", "qty": 4, "period": "baseline", "label": "store-a"},
			{"id": "2", "store_id": "S2", "qty": 9, "period": "actual", "answer": "keep"},
			{"id": "3", "store_id": "S1", "qty": 5, "period": "actual"},
			{"id": "4", "store_id": "S2", "qty": 3, "period": "baseline"},
		},
		"stores": {
			{"store_id": "S1", "region": "north"},
			{"store_id": "S2", "region": "south"},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	return data
}

func TestSQLJoinsNamedTablesAndKeepsBusinessColumns(t *testing.T) {
	data := sampleDataset(t)
	got, err := data.Query(context.Background(), `SELECT sales.store_id, stores.region, sales.qty, sales.label FROM sales JOIN stores ON sales.store_id = stores.store_id ORDER BY sales.store_id`, Limits{})
	if err != nil {
		t.Fatal(err)
	}
	if got.RowCount != 4 || got.Truncated {
		t.Fatalf("join result %#v", got)
	}
	if fmt.Sprint(got.Rows[0]["region"]) != "north" {
		t.Fatalf("join rows %#v", got.Rows)
	}
	if fmt.Sprint(got.Rows[0]["label"]) != "store-a" {
		t.Fatalf("business column label was hidden: %#v", got.Rows[0])
	}
}

func TestHiddenColumnsAreNamedAndOmitted(t *testing.T) {
	data, err := OpenRecordsHidden(map[string][]map[string]any{
		"sales": {{"id": "1", "qty": 4, "gold_label": "SECRET"}},
	}, []string{"gold_label"})
	if err != nil {
		t.Fatal(err)
	}
	schema := data.Schema()
	if len(schema) != 1 {
		t.Fatalf("schema %#v", schema)
	}
	hidden, _ := schema[0]["hidden_columns"].([]string)
	if len(hidden) != 1 || hidden[0] != "gold_label" {
		t.Fatalf("hidden columns %#v", schema[0])
	}
	got, err := data.Query(context.Background(), `SELECT * FROM sales`, Limits{})
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := got.Rows[0]["gold_label"]; ok {
		t.Fatalf("hidden column was returned: %#v", got.Rows[0])
	}
	if fmt.Sprint(got.Rows[0]["qty"]) != "4" {
		t.Fatalf("visible column missing: %#v", got.Rows[0])
	}
}

func TestSQLNumbersCompareNumerically(t *testing.T) {
	rows := make([]map[string]any, 0, 12)
	for i := 0; i <= 11; i++ {
		rows = append(rows, map[string]any{"qty": i})
	}
	data, err := OpenOneTable(rows)
	if err != nil {
		t.Fatal(err)
	}
	maxed, err := data.Query(context.Background(), `SELECT MAX(qty) AS qty FROM records`, Limits{})
	if err != nil {
		t.Fatal(err)
	}
	if fmt.Sprint(maxed.Rows[0]["qty"]) != "11" {
		t.Fatalf("MAX(qty) = %#v", maxed.Rows[0]["qty"])
	}
	ordered, err := data.Query(context.Background(), `SELECT qty FROM records ORDER BY qty DESC`, Limits{MaxRows: 1})
	if err != nil {
		t.Fatal(err)
	}
	if fmt.Sprint(ordered.Rows[0]["qty"]) != "11" {
		t.Fatalf("ORDER BY qty DESC = %#v", ordered.Rows[0]["qty"])
	}
	filtered, err := data.Query(context.Background(), `SELECT qty FROM records WHERE qty > 9 ORDER BY qty`, Limits{})
	if err != nil {
		t.Fatal(err)
	}
	if filtered.RowCount != 2 {
		t.Fatalf("qty > 9 returned %#v", filtered)
	}
}

func TestSQLRefusesWritesDDLAndAttach(t *testing.T) {
	data := sampleDataset(t)
	for _, query := range []string{
		`INSERT INTO sales(id) VALUES ('x')`,
		`UPDATE sales SET qty = 0`,
		`DELETE FROM sales`,
		`DROP TABLE sales`,
		`CREATE TABLE stolen (id TEXT)`,
		`ATTACH DATABASE 'file:x' AS other`,
		`SELECT 1; DROP TABLE sales`,
	} {
		if _, err := data.Query(context.Background(), query, Limits{}); err == nil {
			t.Fatalf("query %q should have been refused", query)
		}
	}
}

func TestScriptBudgetAndNoNetwork(t *testing.T) {
	data := sampleDataset(t)
	session := &Session{Data: data, Budget: &Budget{MaxCalls: 8}, Limits: Limits{MaxSteps: 50, MaxScript: 200}}
	if _, err := session.Call(context.Background(), ToolRunScript, map[string]any{"script": "x = 0\nfor i in range(100000):\n    x = x + 1\nresult = x"}); err == nil {
		t.Fatal("a script over the step budget should fail")
	}
	if _, err := session.Call(context.Background(), ToolRunScript, map[string]any{"script": strings.Repeat("x = 1\n", 80)}); err == nil {
		t.Fatal("a script over the size budget should fail")
	}
	if _, err := session.Call(context.Background(), ToolRunScript, map[string]any{"script": "load('http', 'http')\nresult = 1"}); err == nil {
		t.Fatal("sandbox load should be refused")
	}
}

func TestEveryToolCallCountsAgainstTheBudget(t *testing.T) {
	data := sampleDataset(t)
	session := &Session{Data: data, Budget: &Budget{MaxCalls: 2}, Limits: Limits{}}
	if _, err := session.Call(context.Background(), ToolListTables, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := session.Call(context.Background(), ToolQuerySQL, map[string]any{"query": "SELECT store_id FROM sales"}); err != nil {
		t.Fatal(err)
	}
	if _, err := session.Call(context.Background(), ToolScoreAnomalies, map[string]any{"values": []any{1.0, 1.0, 1.0, 8.0}}); err == nil {
		t.Fatal("the third call should exhaust the budget")
	}
	if session.Budget.UsedCalls != 2 {
		t.Fatalf("used %d calls", session.Budget.UsedCalls)
	}
}

func TestGrantedToolsAreEnforced(t *testing.T) {
	data := sampleDataset(t)
	session := &Session{Data: data, Budget: &Budget{MaxCalls: 8}, Limits: Limits{}, Granted: []string{ToolCompareRecords}}
	if _, err := session.Call(context.Background(), ToolQuerySQL, map[string]any{"query": "SELECT store_id FROM sales"}); err == nil {
		t.Fatal("query_sql should be refused when it was not granted")
	}
	if _, err := session.Call(context.Background(), ToolRunScript, map[string]any{"script": "result = call('query_sql', {'query': 'SELECT 1'})"}); err == nil {
		t.Fatal("a script should not call a tool that was not granted")
	}
	if _, err := session.Call(context.Background(), ToolCompareRecords, map[string]any{"table": "sales", "group_by": []any{"store_id"}, "measure": "qty"}); err != nil {
		t.Fatal(err)
	}
}

func TestPromptResultCapsRowsAndMasksPersonalFields(t *testing.T) {
	rows := make([]map[string]any, 0, 80)
	for i := 0; i < 80; i++ {
		rows = append(rows, map[string]any{"id": i, "email": "person@example.com", "qty": i})
	}
	data, err := OpenOneTable(rows)
	if err != nil {
		t.Fatal(err)
	}
	session := &Session{Data: data, Budget: &Budget{MaxCalls: 4}, Limits: Limits{}}
	got, err := session.Call(context.Background(), ToolQuerySQL, map[string]any{"query": "SELECT id, email, qty FROM records"})
	if err != nil {
		t.Fatal(err)
	}
	raw, ok := got.(QueryResult)
	if !ok || raw.RowCount != 80 {
		t.Fatalf("script and tools should see every row, got %#v", got)
	}
	result, ok := PromptResult(got).(map[string]any)
	if !ok {
		t.Fatalf("result %#v", got)
	}
	shown, _ := result["rows"].([]any)
	if len(shown) != 50 {
		t.Fatalf("shown %d rows", len(shown))
	}
	if result["truncated"] != true {
		t.Fatalf("expected truncation note: %#v", result)
	}
	first, _ := shown[0].(map[string]any)
	if first["email"] != "[masked]" {
		t.Fatalf("email was not masked: %#v", first)
	}
}

func TestCancelStopsSQLAndScripts(t *testing.T) {
	data := sampleDataset(t)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := data.Query(ctx, `SELECT store_id FROM sales`, Limits{}); err == nil {
		t.Fatal("cancelled SQL should stop")
	}
	session := &Session{Data: data, Budget: &Budget{MaxCalls: 4}, Limits: Limits{}}
	if _, err := session.Call(ctx, ToolRunScript, map[string]any{"script": "result = 1"}); err == nil {
		t.Fatal("cancelled script should stop")
	}
}

func TestSQLHonorsCallerTimeout(t *testing.T) {
	data := sampleDataset(t)
	ctx, cancel := context.WithTimeout(context.Background(), time.Nanosecond)
	defer cancel()
	<-ctx.Done() // a coarse clock, as on Windows, can take longer than a short sleep
	if _, err := data.Query(ctx, `SELECT store_id FROM sales`, Limits{TimeoutMS: 5000}); err == nil {
		t.Fatal("expired context should stop SQL")
	}
}

func TestPatternAndCompareToolsRun(t *testing.T) {
	data := sampleDataset(t)
	session := &Session{Data: data, Budget: &Budget{MaxCalls: 16}, Limits: Limits{}}
	if _, err := session.Call(context.Background(), ToolCompareRecords, map[string]any{"table": "sales", "group_by": []any{"store_id"}, "measure": "qty"}); err != nil {
		t.Fatal(err)
	}
	if _, err := session.Call(context.Background(), ToolScoreAnomalies, map[string]any{"table": "sales", "column": "qty"}); err != nil {
		t.Fatal(err)
	}
	if _, err := session.Call(context.Background(), ToolDetectChangepoints, map[string]any{"values": []any{1.0, 1.0, 1.0, 1.0, 9.0, 9.0, 9.0, 9.0}}); err != nil {
		t.Fatal(err)
	}
	if _, err := session.Call(context.Background(), ToolDiscoverCausal, map[string]any{"series": map[string]any{"a": []any{1.0, 2.0, 3.0, 4.0, 5.0, 6.0}, "b": []any{1.0, 2.0, 2.5, 4.0, 5.5, 6.0}}}); err != nil {
		t.Fatal(err)
	}
	if _, err := session.Call(context.Background(), ToolLocalizeRCA, map[string]any{"table": "sales", "dimensions": []any{"store_id"}, "kpi": "qty", "period_field": "period", "baseline": "baseline", "actual": "actual"}); err != nil {
		t.Fatal(err)
	}
	got, err := session.Call(context.Background(), ToolRunScript, map[string]any{"script": "rows = call('query_sql', {'query': 'SELECT store_id FROM sales'})\nresult = rows"})
	if err != nil {
		t.Fatal(err)
	}
	if got == nil {
		t.Fatal("script returned nothing")
	}
}

func TestScriptCanRangeOverWholeRowCount(t *testing.T) {
	data, err := OpenOneTable([]map[string]any{{"qty": 1}, {"qty": 2}})
	if err != nil {
		t.Fatal(err)
	}
	session := &Session{Data: data, Budget: &Budget{MaxCalls: 4}, Limits: Limits{}}
	got, err := session.Call(context.Background(), ToolRunScript, map[string]any{
		"script": "rows = call('query_sql', {'query': 'SELECT qty FROM records'})\nn = 0\nfor i in range(rows['row_count']):\n    n = n + 1\nresult = n",
	})
	if err != nil {
		t.Fatal(err)
	}
	result, ok := got.(codemode.Result)
	if !ok || fmt.Sprint(result.Value) != "2" {
		t.Fatalf("range over row_count = %#v", got)
	}
}

func TestScriptSeesMoreThanFiftyRows(t *testing.T) {
	rows := make([]map[string]any, 0, 1000)
	for i := 0; i < 1000; i++ {
		rows = append(rows, map[string]any{"qty": i})
	}
	data, err := OpenOneTable(rows)
	if err != nil {
		t.Fatal(err)
	}
	session := &Session{Data: data, Budget: &Budget{MaxCalls: 8}, Limits: Limits{}}
	got, err := session.Call(context.Background(), ToolRunScript, map[string]any{
		"script": "rows = call('query_sql', {'query': 'SELECT qty FROM records'})\nbest = 0\nfor row in rows['rows']:\n    if row['qty'] > best:\n        best = row['qty']\nresult = best",
	})
	if err != nil {
		t.Fatal(err)
	}
	result, ok := got.(codemode.Result)
	if !ok || fmt.Sprint(result.Value) != "999" {
		t.Fatalf("script max = %#v", got)
	}
}

func TestLargeIntegerIdsStayExact(t *testing.T) {
	data, err := OpenOneTable([]map[string]any{
		{"id": int64(1234567890123456781)},
		{"id": int64(1234567890123456782)},
	})
	if err != nil {
		t.Fatal(err)
	}
	session := &Session{Data: data, Budget: &Budget{MaxCalls: 8}, Limits: Limits{}}
	got, err := session.Call(context.Background(), ToolQuerySQL, map[string]any{"query": "SELECT id FROM records ORDER BY id"})
	if err != nil {
		t.Fatal(err)
	}
	shown, ok := PromptResult(got).(map[string]any)
	if !ok {
		t.Fatalf("prompt result %#v", PromptResult(got))
	}
	rows, _ := shown["rows"].([]any)
	if len(rows) != 2 {
		t.Fatalf("rows %#v", shown)
	}
	first, _ := rows[0].(map[string]any)
	second, _ := rows[1].(map[string]any)
	if fmt.Sprint(first["id"]) != "1234567890123456781" || fmt.Sprint(second["id"]) != "1234567890123456782" {
		t.Fatalf("prompt rounded ids: %#v %#v", first["id"], second["id"])
	}
	scripted, err := session.Call(context.Background(), ToolRunScript, map[string]any{
		"script": "rows = call('query_sql', {'query': 'SELECT id FROM records ORDER BY id'})\nresult = str(rows['rows'][0]['id']) + ',' + str(rows['rows'][1]['id'])",
	})
	if err != nil {
		t.Fatal(err)
	}
	result, ok := scripted.(codemode.Result)
	if !ok || fmt.Sprint(result.Value) != "1234567890123456781,1234567890123456782" {
		t.Fatalf("script ids = %#v", scripted)
	}
}

func TestWideDigitIdsStayDistinct(t *testing.T) {
	data, err := OpenOneTable([]map[string]any{
		{"wide": "12345678901234567890"},
		{"wide": "12345678901234567891"},
	})
	if err != nil {
		t.Fatal(err)
	}
	got, err := data.Query(context.Background(), `SELECT COUNT(DISTINCT wide) AS n FROM records`, Limits{})
	if err != nil {
		t.Fatal(err)
	}
	if fmt.Sprint(got.Rows[0]["n"]) != "2" {
		t.Fatalf("wide ids were merged: %#v", got)
	}
}

func TestLeadingZeroCodesStayText(t *testing.T) {
	data, err := OpenOneTable([]map[string]any{
		{"code": "000"}, {"code": "001"}, {"code": "002"}, {"code": "1e3"}, {"code": "NaN"},
	})
	if err != nil {
		t.Fatal(err)
	}
	got, err := data.Query(context.Background(), `SELECT code FROM records WHERE code = '001'`, Limits{})
	if err != nil {
		t.Fatal(err)
	}
	if got.RowCount != 1 || fmt.Sprint(got.Rows[0]["code"]) != "001" {
		t.Fatalf("leading zero code changed: %#v", got)
	}
}

func TestHiddenColumnNamesDoNotFailTheAudit(t *testing.T) {
	data, err := OpenRecordsHidden(map[string][]map[string]any{
		"sales": {{"id": "1", "qty": 4, "secret_cause": "hidden"}},
	}, []string{"secret_cause"})
	if err != nil {
		t.Fatal(err)
	}
	session := &Session{Data: data, Budget: &Budget{MaxCalls: 8}, Limits: Limits{}, Canaries: nil}
	provider := &scriptedProvider{turns: []providers.Response{
		{ToolCalls: []providers.ToolCall{{ID: "c1", Function: providers.ToolCallFunction{Name: ToolListTables, Arguments: `{}`}}}, Usage: providers.Usage{TotalTokens: 4}},
		{Text: `{"findings":[]}`, Parsed: map[string]any{"findings": []any{}}, Usage: providers.Usage{TotalTokens: 4}},
	}}
	got, err := session.Run(context.Background(), provider, "what stands out?", []string{ToolListTables})
	if err != nil {
		t.Fatal(err)
	}
	if got.Audit != "passed" || !got.Answered || len(got.Findings) != 0 {
		t.Fatalf("hidden schema should not fail the run: %#v", got)
	}
}

func TestAnInvestigatorStopsAtItsOwnLimit(t *testing.T) {
	look := providers.Response{Usage: providers.Usage{TotalTokens: 100}, ToolCalls: []providers.ToolCall{{ID: "c", Function: providers.ToolCallFunction{Name: ToolListTables, Arguments: `{}`}}}}
	own := AgentLimits{Reached: func(tokens int, _, _ float64) string {
		if tokens >= 200 {
			return "agent_max_tokens"
		}
		return ""
	}}
	session := &Session{Data: sampleDataset(t), Budget: &Budget{MaxCalls: 8}, Own: own}
	got, err := session.Run(context.Background(), &scriptedProvider{turns: []providers.Response{look, look, look}}, "what stands out?", ToolNames())
	if err != nil {
		t.Fatal(err)
	}
	if got.Tokens != 200 || !got.Incomplete || !strings.Contains(got.Warning, "agent_max_tokens") {
		t.Fatalf("%+v", got)
	}
}

func TestUnreadableAnswerIsIncomplete(t *testing.T) {
	data := sampleDataset(t)
	session := &Session{Data: data, Budget: &Budget{MaxCalls: 8}, Limits: Limits{}}
	provider := &scriptedProvider{turns: []providers.Response{
		{Text: "nothing useful", Usage: providers.Usage{TotalTokens: 4}},
		{Text: "still nothing", Usage: providers.Usage{TotalTokens: 4}},
	}}
	got, err := session.Run(context.Background(), provider, "what stands out?", ToolNames())
	if err != nil {
		t.Fatal(err)
	}
	if !got.Incomplete {
		t.Fatalf("unreadable answer should be incomplete: %#v", got)
	}
}

func TestTranscriptAuditCatchesLeaks(t *testing.T) {
	if err := AuditTranscript([]Call{{Tool: ToolQuerySQL, Result: map[string]any{"gold_label": "x"}}}, nil, []string{"gold_label"}); err == nil {
		t.Fatal("hidden column should fail the audit")
	}
	if err := AuditTranscript([]Call{{Tool: ToolQuerySQL, Result: "see heldout/labels.jsonl"}}, nil); err == nil {
		t.Fatal("answer path should fail the audit")
	}
	if err := AuditTranscript([]Call{{Tool: ToolQuerySQL, Result: "CANARY-ANSWER-42"}}, []string{"CANARY-ANSWER-42"}); err == nil {
		t.Fatal("canary should fail the audit")
	}
	if err := AuditTranscript([]Call{{Tool: ToolQuerySQL, Result: map[string]any{"label": "store-a", "qty": 4}}}, nil); err != nil {
		t.Fatal(err)
	}
}

type scriptedProvider struct {
	turns []providers.Response
	n     int
}

func (p *scriptedProvider) Name() string  { return "scripted" }
func (p *scriptedProvider) Model() string { return "scripted" }
func (p *scriptedProvider) Complete(_ context.Context, _ providers.Request) (providers.Response, error) {
	if p.n >= len(p.turns) {
		return providers.Response{Text: `{"findings":[]}`, Parsed: map[string]any{"findings": []any{}}}, nil
	}
	resp := p.turns[p.n]
	p.n++
	return resp, nil
}

func TestInvestigationRunRecordsSQLScriptAndPatternTools(t *testing.T) {
	data := sampleDataset(t)
	session := &Session{Data: data, Budget: &Budget{MaxCalls: 16}, Limits: Limits{}}
	provider := &scriptedProvider{turns: []providers.Response{
		{ToolCalls: []providers.ToolCall{
			{ID: "c1", Function: providers.ToolCallFunction{Name: ToolQuerySQL, Arguments: `{"query":"SELECT sales.store_id, stores.region FROM sales JOIN stores ON sales.store_id = stores.store_id"}`}},
			{ID: "c2", Function: providers.ToolCallFunction{Name: ToolRunScript, Arguments: `{"script":"result = call('list_tables', {})"}`}},
			{ID: "c3", Function: providers.ToolCallFunction{Name: ToolScoreAnomalies, Arguments: `{"table":"sales","column":"qty"}`}},
		}, Usage: providers.Usage{TotalTokens: 12}},
		{Text: `{"findings":[{"statement":"joined sales to stores"}]}`, Parsed: map[string]any{"findings": []any{map[string]any{"statement": "joined sales to stores"}}}, Usage: providers.Usage{TotalTokens: 8}},
	}}
	got, err := session.Run(context.Background(), provider, "what stands out?", ToolNames())
	if err != nil {
		t.Fatal(err)
	}
	if len(got.Transcript) != 3 {
		t.Fatalf("transcript %#v", got.Transcript)
	}
	seen := map[string]bool{}
	for _, call := range got.Transcript {
		if call.Error != "" {
			t.Fatalf("tool %s failed: %s", call.Tool, call.Error)
		}
		seen[call.Tool] = true
	}
	if !seen[ToolQuerySQL] || !seen[ToolRunScript] || !seen[ToolScoreAnomalies] {
		t.Fatalf("missing tools in %#v", seen)
	}
	if got.Audit != "passed" {
		t.Fatalf("audit %s", got.Audit)
	}
	if len(got.Findings) != 1 || got.Findings[0]["verified"] != false {
		t.Fatalf("findings should stay unverified: %#v", got.Findings)
	}
}

func TestInvestigationWithoutAFinalAnswerIsIncomplete(t *testing.T) {
	data := sampleDataset(t)
	session := &Session{Data: data, Budget: &Budget{MaxCalls: 32}, Limits: Limits{}}
	turns := make([]providers.Response, maxInvestigationTurns)
	for i := range turns {
		turns[i] = providers.Response{ToolCalls: []providers.ToolCall{{
			ID: "c", Function: providers.ToolCallFunction{Name: ToolListTables, Arguments: `{}`},
		}}, Usage: providers.Usage{TotalTokens: 4}}
	}
	got, err := session.Run(context.Background(), &scriptedProvider{turns: turns}, "what stands out?", []string{ToolListTables})
	if err != nil {
		t.Fatal(err)
	}
	if !got.Incomplete || got.Warning == "" {
		t.Fatalf("expected incomplete run, got %#v", got)
	}
}

func TestOpenOneTableKeepsSingleTableInput(t *testing.T) {
	data, err := OpenOneTable([]map[string]any{{"id": "1", "qty": 3}})
	if err != nil {
		t.Fatal(err)
	}
	table, err := data.Table(DefaultTable)
	if err != nil || len(table.Rows) != 1 {
		t.Fatalf("table %#v %v", table, err)
	}
}

func TestSQLTruncationIsExplicit(t *testing.T) {
	data := sampleDataset(t)
	got, err := data.Query(context.Background(), `SELECT store_id FROM sales`, Limits{MaxRows: 1})
	if err != nil {
		t.Fatal(err)
	}
	if !got.Truncated || got.RowCount != 1 || got.Warning == "" {
		t.Fatalf("expected explicit truncation, got %#v", got)
	}
}

func TestImpactToolReadsOnlyTheTablesItMayRead(t *testing.T) {
	tables := map[string][]map[string]any{"products": {{"item_id": "A", "unit_price": 5, "unit_cost": 3}}}
	for day := range 40 {
		for store, units := range map[string]int{"S1": 20, "S2": 14} {
			tables["sales"] = append(tables["sales"], map[string]any{"store_id": store, "item_id": "A", "units": units + day%2})
		}
	}
	args := map[string]any{"table": "sales", "measure": "units", "slice": map[string]any{"store_id": "S2"}}
	call := func(hidden []string, args map[string]any) (*economics.Impact, error) {
		data, err := OpenRecordsHidden(tables, hidden)
		if err != nil {
			t.Fatal(err)
		}
		session := &Session{Data: data, Budget: &Budget{MaxCalls: 8}, Granted: []string{ToolEstimateImpact}}
		got, err := session.Call(context.Background(), ToolEstimateImpact, args)
		impact, _ := got.(*economics.Impact)
		return impact, err
	}
	got, err := call(nil, args)
	if err != nil || !got.Known() || got.Amount.Expected != -480 {
		t.Fatalf("impact = %+v, %v", got, err)
	}
	if got, err = call([]string{"unit_cost"}, args); err != nil || got.Known() || !strings.Contains(got.Reason, "unit_cost") {
		t.Fatalf("a hidden cost was used: %+v, %v", got, err)
	}
	args["rates"] = map[string]any{"unit_margin": 1}
	if got, err = call([]string{"unit_cost"}, args); err != nil || got.Amount.Expected != -240 || !strings.Contains(strings.Join(got.Inputs, ","), "given unit_margin") {
		t.Fatalf("impact = %+v, %v", got, err)
	}
	for _, bad := range []map[string]any{
		{"table": "sales"}, {"table": "sales", "measure": "units", "slice": map[string]any{"store_id": "S2"}, "rates": map[string]any{"unit_cost": "x"}},
		{"table": "sales", "measure": "units", "slice": map[string]any{"store_id": "S2"}, "columns": map[string]any{"color": "x"}}, {"table": "none", "measure": "units"},
	} {
		if _, err := call(nil, bad); err == nil {
			t.Errorf("%v was accepted", bad)
		}
	}
}

// recordingProvider keeps calling a tool until it is told to finish.
type recordingProvider struct {
	scriptedProvider
	asked []providers.Request
}

func (p *recordingProvider) Complete(_ context.Context, req providers.Request) (providers.Response, error) {
	p.asked = append(p.asked, req)
	if req.Messages[len(req.Messages)-1].Content == lastTurnNotice {
		return providers.Response{Text: `{"findings":[{"statement":"late"}]}`}, nil
	}
	return providers.Response{ToolCalls: []providers.ToolCall{{ID: "c", Function: providers.ToolCallFunction{Name: ToolListTables, Arguments: `{}`}}}}, nil
}

func TestTheLastTurnAsksForAnAnswerAndSamplingIsFixed(t *testing.T) {
	zero := 0.0
	session := &Session{Data: sampleDataset(t), Budget: &Budget{}, Temperature: &zero, Seed: 7}
	provider := &recordingProvider{}
	got, err := session.Run(context.Background(), provider, "what stands out?", []string{ToolListTables})
	if err != nil {
		t.Fatal(err)
	}
	if got.Incomplete || len(got.Findings) != 1 || got.Turns != maxInvestigationTurns {
		t.Fatalf("result %#v", got)
	}
	for _, req := range provider.asked {
		if !req.TemperatureSet || req.Temperature == nil || *req.Temperature != 0 || req.Seed != 7 {
			t.Fatalf("sampling was not fixed: %+v", req)
		}
	}
}
