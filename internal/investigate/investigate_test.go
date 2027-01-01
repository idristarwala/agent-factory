package investigate

import (
	"context"
	"fmt"
	"strings"
	"testing"

	"github.com/idristarwala/agent-factory/internal/providers"
)

func sampleDataset(t *testing.T) *CurrentRecords {
	t.Helper()
	data, err := OpenRecords(map[string][]map[string]any{
		"sales": {
			{"id": "1", "store_id": "S1", "qty": 4, "period": "baseline", "label": "SECRET_LABEL"},
			{"id": "2", "store_id": "S2", "qty": 9, "period": "actual", "answer": "hidden"},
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

func TestSQLJoinsNamedTablesAndHidesLabels(t *testing.T) {
	data := sampleDataset(t)
	got, err := data.Query(`SELECT sales.store_id, stores.region, sales.qty FROM sales JOIN stores ON sales.store_id = stores.store_id ORDER BY sales.store_id`, Limits{})
	if err != nil {
		t.Fatal(err)
	}
	if got.RowCount != 4 || got.Truncated {
		t.Fatalf("join result %#v", got)
	}
	if fmt.Sprint(got.Rows[0]["region"]) != "north" {
		t.Fatalf("join rows %#v", got.Rows)
	}
	for _, table := range data.Tables() {
		for _, col := range table.Columns {
			if forbiddenColumn(col) {
				t.Fatalf("label column %s was exposed", col)
			}
		}
		for _, row := range table.Rows {
			if _, ok := row["label"]; ok {
				t.Fatal("label value was exposed")
			}
			if _, ok := row["answer"]; ok {
				t.Fatal("answer value was exposed")
			}
		}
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
		if _, err := data.Query(query, Limits{}); err == nil {
			t.Fatalf("query %q should have been refused", query)
		}
	}
}

func TestScriptBudgetAndNoNetwork(t *testing.T) {
	data := sampleDataset(t)
	session := &Session{Data: data, Budget: &Budget{MaxCalls: 8}, Limits: Limits{MaxSteps: 50, MaxScript: 200}}
	if _, err := session.Call(ToolRunScript, map[string]any{"script": "x = 0\nfor i in range(100000):\n    x = x + 1\nresult = x"}); err == nil {
		t.Fatal("a script over the step budget should fail")
	}
	if _, err := session.Call(ToolRunScript, map[string]any{"script": strings.Repeat("x = 1\n", 80)}); err == nil {
		t.Fatal("a script over the size budget should fail")
	}
	if _, err := session.Call(ToolRunScript, map[string]any{"script": "load('http', 'http')\nresult = 1"}); err == nil {
		t.Fatal("sandbox load should be refused")
	}
}

func TestEveryToolCallCountsAgainstTheBudget(t *testing.T) {
	data := sampleDataset(t)
	session := &Session{Data: data, Budget: &Budget{MaxCalls: 2}, Limits: Limits{}}
	if _, err := session.Call(ToolListTables, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := session.Call(ToolQuerySQL, map[string]any{"query": "SELECT store_id FROM sales"}); err != nil {
		t.Fatal(err)
	}
	if _, err := session.Call(ToolScoreAnomalies, map[string]any{"values": []any{1.0, 1.0, 1.0, 8.0}}); err == nil {
		t.Fatal("the third call should exhaust the budget")
	}
	if session.Budget.UsedCalls != 2 {
		t.Fatalf("used %d calls", session.Budget.UsedCalls)
	}
}

func TestPatternAndCompareToolsRun(t *testing.T) {
	data := sampleDataset(t)
	session := &Session{Data: data, Budget: &Budget{MaxCalls: 16}, Limits: Limits{}}
	if _, err := session.Call(ToolCompareRecords, map[string]any{"table": "sales", "group_by": []any{"store_id"}, "measure": "qty"}); err != nil {
		t.Fatal(err)
	}
	if _, err := session.Call(ToolScoreAnomalies, map[string]any{"table": "sales", "column": "qty"}); err != nil {
		t.Fatal(err)
	}
	if _, err := session.Call(ToolDetectChangepoints, map[string]any{"values": []any{1.0, 1.0, 1.0, 1.0, 9.0, 9.0, 9.0, 9.0}}); err != nil {
		t.Fatal(err)
	}
	if _, err := session.Call(ToolDiscoverCausal, map[string]any{"series": map[string]any{"a": []any{1.0, 2.0, 3.0, 4.0, 5.0, 6.0}, "b": []any{1.0, 2.0, 2.5, 4.0, 5.5, 6.0}}}); err != nil {
		t.Fatal(err)
	}
	if _, err := session.Call(ToolLocalizeRCA, map[string]any{"table": "sales", "dimensions": []any{"store_id"}, "kpi": "qty", "period_field": "period", "baseline": "baseline", "actual": "actual"}); err != nil {
		t.Fatal(err)
	}
	got, err := session.Call(ToolRunScript, map[string]any{"script": "rows = call('query_sql', {'query': 'SELECT store_id FROM sales'})\nresult = rows"})
	if err != nil {
		t.Fatal(err)
	}
	if got == nil {
		t.Fatal("script returned nothing")
	}
}

func TestTranscriptAuditCatchesLeaks(t *testing.T) {
	if err := AuditTranscript([]Call{{Tool: ToolQuerySQL, Result: map[string]any{"label": "x"}}}, nil); err == nil {
		t.Fatal("label column should fail the audit")
	}
	if err := AuditTranscript([]Call{{Tool: ToolQuerySQL, Result: "see heldout/labels.jsonl"}}, nil); err == nil {
		t.Fatal("answer path should fail the audit")
	}
	if err := AuditTranscript([]Call{{Tool: ToolQuerySQL, Result: "CANARY-ANSWER-42"}}, []string{"CANARY-ANSWER-42"}); err == nil {
		t.Fatal("canary should fail the audit")
	}
	if err := AuditTranscript([]Call{{Tool: ToolQuerySQL, Result: map[string]any{"qty": 4}}}, nil); err != nil {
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
	got, err := data.Query(`SELECT store_id FROM sales`, Limits{MaxRows: 1})
	if err != nil {
		t.Fatal(err)
	}
	if !got.Truncated || got.RowCount != 1 || got.Warning == "" {
		t.Fatalf("expected explicit truncation, got %#v", got)
	}
}
