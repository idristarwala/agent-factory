package source

import (
	"encoding/csv"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// LoadTableFile reads a dataset snapshot from JSON, JSONL, or CSV.
// The table name is the file stem. Parquet is refused until a reader is present.
func LoadTableFile(path string) (string, []map[string]any, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return "", nil, err
	}
	name := tableNameFromPath(path)
	ext := strings.ToLower(filepath.Ext(path))
	switch ext {
	case ".json":
		rows, err := parseJSONRecords(raw)
		return name, rows, err
	case ".jsonl", ".ndjson":
		rows, err := parseJSONLRecords(raw)
		return name, rows, err
	case ".csv":
		rows, err := parseCSVRecords(raw)
		return name, rows, err
	case ".parquet":
		return "", nil, fmt.Errorf("parquet snapshots are not supported")
	default:
		if rows, err := parseJSONRecords(raw); err == nil {
			return name, rows, nil
		}
		if rows, err := parseJSONLRecords(raw); err == nil {
			return name, rows, nil
		}
		return "", nil, fmt.Errorf("unsupported dataset file %s", path)
	}
}

// LoadTableFiles reads several snapshots and tags each row with its table name
// when the row does not already name a table. Files are read in the given order.
func LoadTableFiles(paths []string) ([]map[string]any, error) {
	var out []map[string]any
	for _, path := range paths {
		name, rows, err := LoadTableFile(path)
		if err != nil {
			return nil, err
		}
		for _, row := range rows {
			if tableNameOf(row) == "" && name != "" && name != "records" {
				row["table"] = name
			}
			out = append(out, row)
		}
	}
	return out, nil
}

func TableNameFromPath(path string) string {
	return tableNameFromPath(path)
}

func tableNameFromPath(path string) string {
	base := filepath.Base(path)
	ext := filepath.Ext(base)
	name := strings.TrimSuffix(base, ext)
	safe, err := safeTableName(name)
	if err != nil {
		return "records"
	}
	return safe
}

func parseJSONRecords(raw []byte) ([]map[string]any, error) {
	var rows []map[string]any
	if err := json.Unmarshal(raw, &rows); err == nil {
		return rows, nil
	}
	var one map[string]any
	if err := json.Unmarshal(raw, &one); err != nil {
		return nil, err
	}
	if nested, ok := one["rows"]; ok {
		return rowsFromAny(nested), nil
	}
	if nested, ok := one["records"]; ok {
		return rowsFromAny(nested), nil
	}
	if nested, ok := one["tables"]; ok {
		return tablesFromAny(nested), nil
	}
	return []map[string]any{one}, nil
}

func parseJSONLRecords(raw []byte) ([]map[string]any, error) {
	var out []map[string]any
	for _, line := range strings.Split(string(raw), "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		var row map[string]any
		if err := json.Unmarshal([]byte(line), &row); err != nil {
			return nil, err
		}
		out = append(out, row)
	}
	return out, nil
}

func parseCSVRecords(raw []byte) ([]map[string]any, error) {
	reader := csv.NewReader(strings.NewReader(string(raw)))
	reader.TrimLeadingSpace = true
	table, err := reader.ReadAll()
	if err != nil {
		return nil, err
	}
	if len(table) == 0 {
		return nil, nil
	}
	header := table[0]
	out := make([]map[string]any, 0, len(table)-1)
	for _, line := range table[1:] {
		row := map[string]any{}
		for i, key := range header {
			key = strings.TrimSpace(key)
			if key == "" {
				continue
			}
			if i < len(line) {
				row[key] = strings.TrimSpace(line[i])
			} else {
				row[key] = nil
			}
		}
		out = append(out, row)
	}
	return out, nil
}

func tablesFromAny(v any) []map[string]any {
	typed, ok := v.(map[string]any)
	if !ok {
		return rowsFromAny(v)
	}
	var out []map[string]any
	for name, rows := range typed {
		for _, row := range rowsFromAny(rows) {
			if tableNameOf(row) == "" {
				row["table"] = name
			}
			out = append(out, row)
		}
	}
	return out
}

func rowsFromAny(v any) []map[string]any {
	switch typed := v.(type) {
	case []map[string]any:
		return typed
	case []any:
		out := make([]map[string]any, 0, len(typed))
		for _, item := range typed {
			if row, ok := item.(map[string]any); ok {
				out = append(out, row)
			}
		}
		return out
	default:
		return nil
	}
}
