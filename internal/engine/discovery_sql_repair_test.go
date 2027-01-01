package engine

import (
	"context"
	"fmt"
	"strings"
	"testing"

	"github.com/idristarwala/agent-factory/internal/model"
)

func TestRepairDiscoverySQLLeavesClausesStringsAndComments(t *testing.T) {
	records := []map[string]any{
		{"table": "sales", "group": "a", "note": "pivot table", "store_id": "S1"},
	}
	query := "SELECT store_id, COUNT(*) AS n FROM records WHERE table = 'tickets' AND note = 'pivot table' AND note = 'table' GROUP BY store_id ORDER BY n DESC -- table\n/* group */"
	got := repairDiscoverySQL(query, records)
	if !strings.Contains(got, `WHERE "table" = 'tickets'`) {
		t.Fatalf("reserved column was not quoted: %s", got)
	}
	if !strings.Contains(got, `note = 'pivot table'`) || !strings.Contains(got, `note = 'table'`) {
		t.Fatalf("string literal was rewritten: %s", got)
	}
	if !strings.Contains(got, "GROUP BY store_id ORDER BY n DESC") {
		t.Fatalf("SQL clauses were rewritten: %s", got)
	}
	if !strings.Contains(got, "-- table") || !strings.Contains(got, "/* group */") {
		t.Fatalf("SQL comment was rewritten: %s", got)
	}
}

func TestRepairDiscoverySQLKeepsSelectClausesAndColumnNames(t *testing.T) {
	records := []map[string]any{{"select": "x", "from": "y", "id": "1"}}
	cte := repairDiscoverySQL("WITH x AS (SELECT id FROM records) SELECT id FROM x", records)
	if strings.Contains(cte, `"SELECT"`) || strings.Contains(cte, `"select"`) {
		t.Fatalf("CTE SELECT was quoted: %s", cte)
	}
	except := repairDiscoverySQL("SELECT id FROM records EXCEPT SELECT id FROM records", records)
	if strings.Contains(strings.ToUpper(except), `"SELECT"`) {
		t.Fatalf("EXCEPT SELECT was quoted: %s", except)
	}
	intersect := repairDiscoverySQL("SELECT id FROM records INTERSECT SELECT id FROM records", records)
	if strings.Contains(strings.ToUpper(intersect), `"SELECT"`) {
		t.Fatalf("INTERSECT SELECT was quoted: %s", intersect)
	}
	column := repairDiscoverySQL("SELECT from FROM records", records)
	if !strings.Contains(column, `SELECT "from" FROM records`) {
		t.Fatalf("from column was not quoted: %s", column)
	}
	if _, err := executeDiscoverySQL(cte, []map[string]any{{"id": "1", "select": "x"}}, 10); err != nil {
		t.Fatalf("CTE query failed: %v (%s)", err, cte)
	}
	if _, err := executeDiscoverySQL(column, []map[string]any{{"id": "1", "from": "y"}}, 10); err != nil {
		t.Fatalf("quoted from column failed: %v (%s)", err, column)
	}
	whereRecords := []map[string]any{{"id": "1", "where": "a"}}
	whereCol := repairDiscoverySQL("SELECT where FROM records", whereRecords)
	if !strings.Contains(whereCol, `SELECT "where" FROM records`) {
		t.Fatalf("where column was not quoted: %s", whereCol)
	}
	wherePred := repairDiscoverySQL("SELECT id FROM records WHERE where = 'a'", whereRecords)
	if !strings.Contains(wherePred, `WHERE "where" = 'a'`) {
		t.Fatalf("where predicate column was not quoted: %s", wherePred)
	}
	filter := repairDiscoverySQL("SELECT COUNT(*) FILTER (WHERE id = '1') FROM records", whereRecords)
	if !strings.Contains(filter, "FILTER (WHERE id = '1')") {
		t.Fatalf("FILTER WHERE was rewritten: %s", filter)
	}
	if _, err := executeDiscoverySQL(wherePred, whereRecords, 10); err != nil {
		t.Fatalf("where predicate failed: %v (%s)", err, wherePred)
	}
	if _, err := executeDiscoverySQL(filter, whereRecords, 10); err != nil {
		t.Fatalf("FILTER query failed: %v (%s)", err, filter)
	}
}

func TestSameMeasureRowsUsesRecordPositionWhenIDsRepeat(t *testing.T) {
	records := []map[string]any{
		{"id": "1", "table": "sales", "store_id": "S2", "sales_qty": 0.0},
		{"id": "1", "table": "tickets", "store_id": "S4", "sales_qty": 9.0},
	}
	sales := detectedPattern{Slice: map[string]any{"store_id": "S2"}, Measure: "sales_qty"}
	tickets := detectedPattern{Slice: map[string]any{"store_id": "S4"}, Measure: "sales_qty"}
	if sameMeasureRows(sales, tickets, records, "sales_qty") {
		t.Fatal("repeated ids made different slices look like the same rows")
	}
	if !sameMeasureRows(sales, sales, records, "sales_qty") {
		t.Fatal("the same slice should still match its own rows")
	}
}

func TestRepairDiscoverySQLKeepsUnicodeOffsets(t *testing.T) {
	records := []map[string]any{{"table": "sales", "store_id": "S1"}}
	query := "SELECT store_id FROM records WHERE note = 'İstanbul' AND table = 'sales'"
	got := repairDiscoverySQL(query, records)
	if !strings.Contains(got, "İstanbul") {
		t.Fatalf("unicode literal was damaged: %s", got)
	}
	if !strings.Contains(got, `"table" = 'sales'`) {
		t.Fatalf("reserved column after unicode was not quoted: %s", got)
	}
}

func TestOverlayKeepsModelCreditForSameTicketRows(t *testing.T) {
	records := []map[string]any{}
	for hour := 0; hour < 24; hour++ {
		count := 1.0
		if hour >= 16 && hour < 22 {
			count = 12.0
		}
		records = append(records,
			map[string]any{"id": fmt.Sprintf("t-%d", hour), "table": "tickets", "ts": fmt.Sprintf("2026-03-01T%02d:00:00Z", hour), "store_id": "S4", "pos_version": "pos-3.1", "service_node": "pos-gateway", "ticket_count": count},
			map[string]any{"id": fmt.Sprintf("s-%d", hour), "table": "sales", "ts": fmt.Sprintf("2026-03-01T%02d:00:00Z", hour), "store_id": "S2", "sales_qty": 5.0},
		)
	}
	have := []detectedPattern{{
		Mechanism: "slice_difference",
		Slice:     map[string]any{"store_id": "S4", "pos_version": "pos-3.1", "service_node": "pos-gateway"},
		Measure:   "ticket_count",
		Path:      discoveryPathModelPlan,
		PValue:    1e-6,
		Effect:    6,
	}}
	d := model.Domain{PatternVocab: model.PatternVocab{
		SliceKeys:  []string{"store_id", "pos_version", "service_node"},
		TimeFields: []string{"ts"},
		Detectors: []model.PatternDetector{{
			Mechanism: "ticket_burst_pos_version", GroupBy: []string{"store_id", "pos_version", "service_node"}, Metric: "ticket_count", Rule: "threshold_cross", Threshold: 8, MinRun: 3,
		}},
	}}
	out := (&Factory{}).addPackDetectorFindings(context.Background(), d, InvestigationRequest{}, records, have, "ticket_count", d.PatternVocab.SliceKeys)
	if len(out) != 1 || out[0].Path != discoveryPathModelPlan || out[0].Mechanism != "ticket_burst_pos_version" {
		t.Fatalf("same ticket rows should keep model-plan credit: %#v", out)
	}
}

func TestExecuteTicketSQLPlanFindsBurstSlice(t *testing.T) {
	records := []map[string]any{}
	for hour := 0; hour < 24; hour++ {
		count := 1.0
		if hour >= 16 && hour < 22 {
			count = 12.0
		}
		records = append(records,
			map[string]any{"id": fmt.Sprintf("t-%d", hour), "table": "tickets", "ts": fmt.Sprintf("2026-03-01T%02d:00:00Z", hour), "store_id": "S4", "pos_version": "pos-3.1", "service_node": "pos-gateway", "ticket_count": count},
			map[string]any{"id": fmt.Sprintf("s-%d", hour), "table": "sales", "ts": fmt.Sprintf("2026-03-01T%02d:00:00Z", hour), "store_id": "S2", "sales_qty": 5.0},
		)
	}
	query := repairDiscoverySQL("SELECT store_id, pos_version, service_node, MAX(CAST(ticket_count AS REAL)) AS effect, COUNT(*) AS n FROM records WHERE table = 'tickets' GROUP BY store_id, pos_version, service_node", records)
	found, err := (&Factory{}).executeDiscoveryPlan(context.Background(), DiscoveryQueryPlan{Kind: "sql", SQL: query, Measure: "ticket_count", SliceKeys: []string{"store_id", "pos_version", "service_node"}}, model.Domain{}, InvestigationRequest{}, records)
	if err != nil {
		t.Fatal(err)
	}
	if len(found) == 0 {
		t.Fatal("ticket SQL plan returned no findings")
	}
}

func TestRepairTicketQueryQuotesTableColumn(t *testing.T) {
	records := []map[string]any{{"table": "tickets", "store_id": "S4", "pos_version": "pos-3.1", "service_node": "pos-gateway", "ticket_count": 9.0}}
	query := "SELECT store_id, pos_version, service_node, MAX(CAST(ticket_count AS REAL)) AS effect, COUNT(*) AS n FROM records WHERE table = 'tickets' GROUP BY store_id, pos_version, service_node"
	got := repairDiscoverySQL(query, records)
	if !strings.Contains(got, `WHERE "table" = 'tickets'`) {
		t.Fatalf("ticket query was not repaired: %s", got)
	}
	if !strings.Contains(got, "GROUP BY store_id, pos_version, service_node") {
		t.Fatalf("GROUP BY was rewritten: %s", got)
	}
}

func TestExecuteDiscoverySQLBindsMissingCellsAsNull(t *testing.T) {
	records := []map[string]any{
		{"id": "s1", "table": "sales", "store_id": "S2", "sales_qty": 0.0},
		{"id": "t1", "table": "tickets", "store_id": "S4", "pos_version": "pos-3.1", "ticket_count": 9.0},
	}
	rows, err := executeDiscoverySQL(`SELECT COUNT(ticket_count) AS n FROM records`, records, 20)
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 1 || asString(rows[0]["n"]) != "1" {
		t.Fatalf("COUNT should ignore missing ticket_count, got %#v", rows)
	}
	rows, err = executeDiscoverySQL(`SELECT pos_version FROM records WHERE pos_version IS NOT NULL`, records, 20)
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 1 || asString(rows[0]["pos_version"]) != "pos-3.1" {
		t.Fatalf("IS NOT NULL matched missing cells: %#v", rows)
	}
	rows, err = executeDiscoverySQL(`SELECT pos_version, COUNT(*) AS n FROM records GROUP BY pos_version`, records, 20)
	if err != nil {
		t.Fatal(err)
	}
	for _, row := range rows {
		if asString(row["pos_version"]) == "<nil>" {
			t.Fatalf("missing pos_version became the string <nil>: %#v", rows)
		}
	}
}
