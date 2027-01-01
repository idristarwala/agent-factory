package engine

import (
	"context"
	"fmt"
	"strings"
	"testing"

	"github.com/idristarwala/agent-factory/internal/model"
)

func TestDiscoverySQLLeavesQueriesUnchanged(t *testing.T) {
	records := []map[string]any{
		{"id": "1", "table": "tickets", "group": "a", "select": "x", "from": "y", "where": "z", "store_id": "S4"},
	}
	queries := []string{
		"WITH x AS (SELECT id FROM records) SELECT id FROM x",
		"SELECT id FROM records EXCEPT SELECT id FROM records",
		"SELECT id FROM records INTERSECT SELECT id FROM records",
		"SELECT store_id, COUNT(*) AS n FROM records GROUP BY store_id ORDER BY n DESC",
		"SELECT COUNT(*) FILTER (WHERE store_id = 'S4') FROM records",
		"SELECT sql_table, sql_group, sql_select, sql_from, sql_where FROM records WHERE sql_table = 'tickets'",
		`SELECT "table", "group" FROM records WHERE "table" = 'tickets'`,
	}
	for _, query := range queries {
		if _, err := executeDiscoverySQL(query, records, 20); err != nil {
			t.Fatalf("query failed as written: %v (%s)", err, query)
		}
	}
}

func TestDiscoverySQLLiteralProjectionKeepsFromClause(t *testing.T) {
	records := []map[string]any{
		{"id": "1", "from": "tickets", "order": "a", "store_id": "S4"},
	}
	query := "SELECT 'ticket_burst' FROM records"
	rows, err := executeDiscoverySQL(query, records, 20)
	if err != nil {
		t.Fatalf("literal projection failed: %v", err)
	}
	if len(rows) != 1 {
		t.Fatalf("literal projection rows = %#v", rows)
	}
	found := false
	for _, value := range rows[0] {
		if asString(value) == "ticket_burst" {
			found = true
		}
	}
	if !found {
		t.Fatalf("literal projection lost the literal: %#v", rows)
	}
}

func TestDiscoverySQLAliasProjectionKeepsSliceKey(t *testing.T) {
	records := []map[string]any{
		{"id": "1", "group": "a", "value": 1.0},
		{"id": "2", "group": "b", "value": 9.0},
	}
	rows, err := executeDiscoverySQL(`SELECT sql_group, AVG(CAST(value AS REAL)) AS effect FROM records GROUP BY sql_group`, records, 20)
	if err != nil {
		t.Fatal(err)
	}
	found := parseDiscoveryFindings(rows, DiscoveryQueryPlan{Kind: "sql", SliceKeys: []string{"group"}, Measure: "value"})
	if len(found) != 2 {
		t.Fatalf("alias projection rows = %#v findings = %#v", rows, found)
	}
	seen := map[string]bool{}
	for _, hit := range found {
		seen[asString(hit.Slice["group"])] = true
	}
	if !seen["a"] || !seen["b"] {
		t.Fatalf("alias projection dropped the group slice: %#v", found)
	}
}

func TestDiscoverySQLAliasesOmittedKeyword(t *testing.T) {
	records := []map[string]any{
		{"id": "1", "limit": "low", "store_id": "S2"},
		{"id": "2", "limit": "high", "store_id": "S4"},
	}
	aliases := discoverySQLAliases(records)
	if aliases["limit"] != "sql_limit" {
		t.Fatalf("alias = %#v", aliases)
	}
	rows, err := executeDiscoverySQL(`SELECT store_id FROM records WHERE sql_limit = 'high'`, records, 20)
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 1 || asString(rows[0]["store_id"]) != "S4" {
		t.Fatalf("sql_limit did not read the limit column: %#v", rows)
	}
}

func TestDiscoverySQLAliasAvoidsCaseInsensitiveCollision(t *testing.T) {
	records := []map[string]any{
		{"id": "1", "table": "tickets", "SQL_TABLE": "other", "store_id": "S4"},
	}
	aliases := discoverySQLAliases(records)
	if aliases["table"] == "" || strings.EqualFold(aliases["table"], "SQL_TABLE") {
		t.Fatalf("alias collided with an existing column: %#v", aliases)
	}
	rows, err := executeDiscoverySQL(`SELECT store_id FROM records WHERE `+aliases["table"]+` = 'tickets'`, records, 20)
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 1 || asString(rows[0]["store_id"]) != "S4" {
		t.Fatalf("collision-safe alias failed: %#v", rows)
	}
}

func TestDiscoverySQLFoldsColumnCaseAcrossRows(t *testing.T) {
	records := []map[string]any{
		{"id": "1", "GROUP": "a"},
		{"id": "2", "group": "b"},
	}
	rows, err := executeDiscoverySQL(`SELECT sql_group FROM records ORDER BY sql_group`, records, 20)
	if err != nil {
		t.Fatal(err)
	}
	got := []string{}
	for _, row := range rows {
		value := asString(row["group"])
		if value == "" {
			value = asString(row["GROUP"])
		}
		got = append(got, value)
	}
	if len(got) != 2 || got[0] != "a" || got[1] != "b" {
		t.Fatalf("case-folded group values = %#v", rows)
	}
}

func TestDiscoverySQLRejectsSameRowCaseCollision(t *testing.T) {
	records := []map[string]any{
		{"id": "1", "GROUP": "a", "group": "b"},
	}
	if _, err := executeDiscoverySQL(`SELECT sql_group FROM records`, records, 20); err == nil {
		t.Fatal("same-row GROUP and group should be refused")
	}
}

func TestDiscoverySQLHoldoutKeepsDiscoveryAlias(t *testing.T) {
	discovery := []map[string]any{
		{"id": "1", "group": "a", "sql_group": "taken", "value": 1.0},
		{"id": "2", "group": "b", "sql_group": "taken", "value": 9.0},
	}
	aliases := discoverySQLAliases(discovery)
	if aliases["group"] != "sql_group_2" {
		t.Fatalf("discovery alias = %#v", aliases)
	}
	schema, err := discoverySQLSchemaFrom(discovery)
	if err != nil {
		t.Fatal(err)
	}
	holdout := []map[string]any{
		{"id": "h1", "group": "a", "value": 1.0},
		{"id": "h2", "group": "b", "value": 9.0},
	}
	query := `SELECT sql_group_2, value FROM records WHERE sql_group_2 = 'b'`
	if _, err := executeDiscoverySQL(query, holdout, 20); err == nil {
		t.Fatal("holdout without the discovery schema should not invent sql_group_2")
	}
	rows, err := executeDiscoverySQLSchema(query, holdout, 20, schema)
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 1 || asString(rows[0]["group"]) != "b" {
		t.Fatalf("holdout lost the discovery alias: %#v", rows)
	}
	missing, err := executeDiscoverySQLSchema(`SELECT sql_group FROM records WHERE id = 'h1'`, holdout, 20, schema)
	if err != nil {
		t.Fatal(err)
	}
	if len(missing) != 1 || missing[0]["sql_group"] != nil {
		t.Fatalf("omitted discovery column was not NULL: %#v", missing)
	}
}

func TestDiscoverySQLAliasReadsReservedColumn(t *testing.T) {
	records := []map[string]any{
		{"id": "s1", "table": "sales", "store_id": "S2"},
		{"id": "t1", "table": "tickets", "store_id": "S4"},
	}
	aliases := discoverySQLAliases(records)
	if aliases["table"] != "sql_table" {
		t.Fatalf("alias = %#v", aliases)
	}
	rows, err := executeDiscoverySQL(`SELECT store_id FROM records WHERE sql_table = 'tickets'`, records, 20)
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 1 || asString(rows[0]["store_id"]) != "S4" {
		t.Fatalf("alias did not read the reserved column: %#v", rows)
	}
	quoted, err := executeDiscoverySQL(`SELECT store_id FROM records WHERE "table" = 'tickets'`, records, 20)
	if err != nil {
		t.Fatal(err)
	}
	if len(quoted) != 1 || asString(quoted[0]["store_id"]) != "S4" {
		t.Fatalf("quoted reserved column failed: %#v", quoted)
	}
	if _, err := executeDiscoverySQL(`SELECT store_id FROM records WHERE table = 'tickets'`, records, 20); err == nil {
		t.Fatal("unquoted reserved column should stay a syntax error")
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
	modelKept, detectorKept := false, false
	for _, hit := range out {
		if hit.Mechanism == "slice_difference" && hit.Path == discoveryPathModelPlan {
			modelKept = true
		}
		if hit.Mechanism == "ticket_burst_pos_version" && hit.Path == discoveryPathFallback {
			detectorKept = true
		}
		if hit.Mechanism == "ticket_burst_pos_version" && hit.Path == discoveryPathModelPlan {
			t.Fatalf("a different mechanism took model-plan credit: %#v", out)
		}
	}
	if !modelKept || !detectorKept {
		t.Fatalf("a different mechanism on the same ticket rows must stay pack_detector: %#v", out)
	}
	have[0].Mechanism = "ticket_burst_pos_version"
	out = (&Factory{}).addPackDetectorFindings(context.Background(), d, InvestigationRequest{}, records, have, "ticket_count", d.PatternVocab.SliceKeys)
	if len(out) != 1 || out[0].Path != discoveryPathModelPlan || out[0].Mechanism != "ticket_burst_pos_version" {
		t.Fatalf("the same mechanism on the same ticket rows should keep model-plan credit: %#v", out)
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
	query := "SELECT store_id, pos_version, service_node, MAX(CAST(ticket_count AS REAL)) AS effect, COUNT(*) AS n FROM records WHERE sql_table = 'tickets' GROUP BY store_id, pos_version, service_node"
	found, err := (&Factory{}).executeDiscoveryPlan(context.Background(), DiscoveryQueryPlan{Kind: "sql", SQL: query, Measure: "ticket_count", SliceKeys: []string{"store_id", "pos_version", "service_node"}}, model.Domain{}, InvestigationRequest{}, records)
	if err != nil {
		t.Fatal(err)
	}
	if len(found) == 0 {
		t.Fatal("ticket SQL plan returned no findings")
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
