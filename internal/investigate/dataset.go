// Package investigate is the open-ended investigation data layer and tools.
// Dataset is the interface #860 will implement with typed multi-table ingestion.
// CurrentRecords is the records-backed implementation used until that lands.
package investigate

import (
	"fmt"
	"sort"
	"strings"
)

const (
	// DefaultTable is the single-table name used when a run supplies records
	// without named datasets. One table becomes one named table.
	DefaultTable = "records"
	// TaskName is the pattern_vocab task that marks a discovery domain.
	TaskName = "investigation"
)

// Table is one named collection of rows the investigation tools may read.
type Table struct {
	Name    string
	Columns []string
	Rows    []map[string]any
}

// Dataset is the read-only investigation data layer. Tools see only the tables
// given to the run. Held-out answers, planted truths, and label columns are
// stripped before a table is exposed.
type Dataset interface {
	Tables() []Table
	Table(name string) (Table, error)
	Query(query string, lim Limits) (QueryResult, error)
}

// Limits bound one investigation tool call.
type Limits struct {
	MaxRows   int
	MaxBytes  int
	TimeoutMS int
	MaxSteps  int
	MaxScript int
	MemoryMB  int
}

func (l Limits) withDefaults() Limits {
	if l.MaxRows <= 0 {
		l.MaxRows = 20000
	}
	if l.MaxBytes <= 0 {
		l.MaxBytes = 8 << 20
	}
	if l.TimeoutMS <= 0 {
		l.TimeoutMS = 5000
	}
	if l.MaxSteps <= 0 {
		l.MaxSteps = 250000
	}
	if l.MaxScript <= 0 {
		l.MaxScript = 8192
	}
	if l.MemoryMB <= 0 {
		l.MemoryMB = 32
	}
	return l
}

// QueryResult is one bounded SQL read. Truncation is always explicit.
type QueryResult struct {
	Rows      []map[string]any `json:"rows"`
	RowCount  int              `json:"row_count"`
	Truncated bool             `json:"truncated,omitempty"`
	Warning   string           `json:"warning,omitempty"`
}

// CurrentRecords holds named tables of records. It is the current data layer.
type CurrentRecords struct {
	tables map[string]Table
}

// OpenRecords builds a dataset from named tables. Empty names are refused.
// Label and answer columns are removed. A nil or empty map is an empty dataset.
func OpenRecords(tables map[string][]map[string]any) (*CurrentRecords, error) {
	out := &CurrentRecords{tables: map[string]Table{}}
	if len(tables) == 0 {
		return out, nil
	}
	names := make([]string, 0, len(tables))
	for name := range tables {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		clean := strings.TrimSpace(name)
		if clean == "" {
			return nil, fmt.Errorf("dataset table name is required")
		}
		if !tableNameOK(clean) {
			return nil, fmt.Errorf("dataset table name %q is refused", name)
		}
		rows, columns := scrubRows(tables[name])
		out.tables[clean] = Table{Name: clean, Columns: columns, Rows: rows}
	}
	return out, nil
}

// OpenOneTable wraps a single records slice as the default table.
func OpenOneTable(records []map[string]any) (*CurrentRecords, error) {
	return OpenRecords(map[string][]map[string]any{DefaultTable: records})
}

// Tables returns the exposed tables in name order.
func (d *CurrentRecords) Tables() []Table {
	if d == nil {
		return nil
	}
	names := make([]string, 0, len(d.tables))
	for name := range d.tables {
		names = append(names, name)
	}
	sort.Strings(names)
	out := make([]Table, 0, len(names))
	for _, name := range names {
		out = append(out, cloneTable(d.tables[name]))
	}
	return out
}

// Table returns one named table.
func (d *CurrentRecords) Table(name string) (Table, error) {
	if d == nil {
		return Table{}, fmt.Errorf("dataset is required")
	}
	table, ok := d.tables[strings.TrimSpace(name)]
	if !ok {
		return Table{}, fmt.Errorf("unknown table %q", name)
	}
	return cloneTable(table), nil
}

// Schema is the table and column list shown to agents. It never includes
// label columns, because those were stripped when the dataset opened.
func (d *CurrentRecords) Schema() []map[string]any {
	var out []map[string]any
	for _, table := range d.Tables() {
		out = append(out, map[string]any{"name": table.Name, "columns": append([]string{}, table.Columns...), "rows": len(table.Rows)})
	}
	return out
}

func cloneTable(table Table) Table {
	rows := make([]map[string]any, len(table.Rows))
	for i, row := range table.Rows {
		copied := map[string]any{}
		for key, value := range row {
			copied[key] = value
		}
		rows[i] = copied
	}
	return Table{Name: table.Name, Columns: append([]string{}, table.Columns...), Rows: rows}
}

func tableNameOK(name string) bool {
	if name == "" {
		return false
	}
	for i, r := range name {
		if r >= 'A' && r <= 'Z' || r >= 'a' && r <= 'z' || r == '_' {
			continue
		}
		if i > 0 && r >= '0' && r <= '9' {
			continue
		}
		return false
	}
	return true
}

// ForbiddenColumns are label, answer, and planted-truth fields that tools
// must never expose. Matching is case-insensitive.
var ForbiddenColumns = map[string]bool{
	"mechanism": true, "planted": true, "ground_truth": true, "gold_label": true,
	"injection": true, "failure_mode": true, "root_cause_label": true, "is_anomaly_label": true,
	"label": true, "labels": true, "answer": true, "answers": true, "holdout": true,
	"scenario": true, "scenario_name": true, "planted_truth": true, "answer_file": true,
}

func forbiddenColumn(name string) bool {
	return ForbiddenColumns[strings.ToLower(strings.TrimSpace(name))]
}

func scrubRows(rows []map[string]any) ([]map[string]any, []string) {
	seen := map[string]bool{}
	var columns []string
	out := make([]map[string]any, 0, len(rows))
	for _, row := range rows {
		clean := map[string]any{}
		for key, value := range row {
			if forbiddenColumn(key) {
				continue
			}
			clean[key] = value
			lower := strings.ToLower(key)
			if !seen[lower] {
				seen[lower] = true
				columns = append(columns, key)
			}
		}
		out = append(out, clean)
	}
	sort.Strings(columns)
	return out, columns
}

// IsInvestigationTask reports whether a domain's pattern_vocab tasks include
// investigation or discovery.
func IsInvestigationTask(tasks []string) bool {
	for _, task := range tasks {
		switch strings.ToLower(strings.TrimSpace(task)) {
		case TaskName, "discovery":
			return true
		}
	}
	return false
}
