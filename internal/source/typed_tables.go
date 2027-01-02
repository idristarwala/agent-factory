package source

import (
	"fmt"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode"
)

const (
	TypeInteger   = "INTEGER"
	TypeReal      = "REAL"
	TypeText      = "TEXT"
	TypeBoolean   = "BOOLEAN"
	TypeTimestamp = "TIMESTAMP"
	TypeDate      = "DATE"
)

// ColumnSchema is one inferred column. Warnings record a fallback to TEXT.
type ColumnSchema struct {
	Name    string `json:"name"`
	Type    string `json:"type"`
	Warning string `json:"warning,omitempty"`
}

// TableSchema is the recorded layout of one named table, including the
// timestamp column and entity keys when they can be identified from the data.
type TableSchema struct {
	Name              string         `json:"name"`
	Columns           []ColumnSchema `json:"columns"`
	RowCount          int            `json:"row_count"`
	TimestampColumn   string         `json:"timestamp_column,omitempty"`
	TimestampKnown    bool           `json:"timestamp_known"`
	TimestampWarning  string         `json:"timestamp_warning,omitempty"`
	EntityKeys        []string       `json:"entity_keys,omitempty"`
	EntityKeysKnown   bool           `json:"entity_keys_known"`
	EntityKeysWarning string         `json:"entity_keys_warning,omitempty"`
	Warnings          []string       `json:"warnings,omitempty"`
}

// CatalogSchema is every named table inferred from one dataset.
type CatalogSchema struct {
	Tables   []TableSchema `json:"tables"`
	Warnings []string      `json:"warnings,omitempty"`
}

// NamedTables splits records into tables. A row's table column names its table.
// Rows with no table name become one table called records. Row order inside a
// table is the order the rows arrived.
func NamedTables(records []map[string]any) (map[string][]map[string]any, []string, error) {
	if err := refuseCaseCollisions(records); err != nil {
		return nil, nil, err
	}
	order := []string{}
	groups := map[string][]map[string]any{}
	for _, rec := range records {
		name := tableNameOf(rec)
		if name == "" {
			name = "records"
		}
		safe, err := safeTableName(name)
		if err != nil {
			return nil, nil, err
		}
		if _, ok := groups[safe]; !ok {
			order = append(order, safe)
		}
		groups[safe] = append(groups[safe], rec)
	}
	if len(groups) == 0 {
		groups["records"] = nil
		order = []string{"records"}
	}
	return groups, order, nil
}

func tableNameOf(rec map[string]any) string {
	if rec == nil {
		return ""
	}
	for key, value := range rec {
		if strings.EqualFold(key, "table") {
			name := strings.TrimSpace(fmt.Sprint(value))
			if name == "" || name == "<nil>" {
				return ""
			}
			return name
		}
	}
	return ""
}

func safeTableName(name string) (string, error) {
	name = strings.TrimSpace(name)
	if name == "" {
		return "records", nil
	}
	var b strings.Builder
	for i, r := range name {
		if unicode.IsLetter(r) || r == '_' || (i > 0 && unicode.IsDigit(r)) {
			b.WriteRune(r)
			continue
		}
		if r == '-' || r == ' ' || r == '.' {
			b.WriteByte('_')
			continue
		}
		return "", fmt.Errorf("table name %q is not a safe SQL identifier", name)
	}
	out := b.String()
	if out == "" {
		return "", fmt.Errorf("table name %q is not a safe SQL identifier", name)
	}
	return out, nil
}

func refuseCaseCollisions(records []map[string]any) error {
	for _, rec := range records {
		seen := map[string]string{}
		for key := range rec {
			folded := strings.ToLower(key)
			if prev, ok := seen[folded]; ok && prev != key {
				return fmt.Errorf("record has two spellings of %q", folded)
			}
			seen[folded] = key
		}
	}
	return nil
}

// InferCatalog reads types, the primary timestamp, and entity keys from the data.
func InferCatalog(records []map[string]any, timeFields []string) (CatalogSchema, error) {
	groups, order, err := NamedTables(records)
	if err != nil {
		return CatalogSchema{}, err
	}
	out := CatalogSchema{}
	for _, name := range order {
		schema := InferTable(name, groups[name], timeFields)
		out.Tables = append(out.Tables, schema)
		out.Warnings = append(out.Warnings, schema.Warnings...)
	}
	return out, nil
}

// InferTable infers one table. Mixed or unreadable values fall back to TEXT.
func InferTable(name string, rows []map[string]any, timeFields []string) TableSchema {
	schema := TableSchema{Name: name, RowCount: len(rows)}
	columns := columnOrder(rows)
	for _, col := range columns {
		inferred := inferColumn(col, rows)
		schema.Columns = append(schema.Columns, inferred)
		if inferred.Warning != "" {
			schema.Warnings = append(schema.Warnings, inferred.Warning)
		}
	}
	schema.TimestampColumn, schema.TimestampKnown, schema.TimestampWarning = identifyTimestamp(schema, timeFields)
	if schema.TimestampWarning != "" {
		schema.Warnings = append(schema.Warnings, schema.TimestampWarning)
	}
	schema.EntityKeys, schema.EntityKeysKnown, schema.EntityKeysWarning = identifyEntityKeys(schema)
	if schema.EntityKeysWarning != "" {
		schema.Warnings = append(schema.Warnings, schema.EntityKeysWarning)
	}
	return schema
}

func columnOrder(rows []map[string]any) []string {
	seen := map[string]string{}
	for _, rec := range rows {
		for key := range rec {
			folded := strings.ToLower(key)
			if _, ok := seen[folded]; !ok {
				seen[folded] = key
			}
		}
	}
	names := make([]string, 0, len(seen))
	for _, name := range seen {
		names = append(names, name)
	}
	sort.Slice(names, func(i, j int) bool {
		if strings.EqualFold(names[i], "id") {
			return true
		}
		if strings.EqualFold(names[j], "id") {
			return false
		}
		return strings.ToLower(names[i]) < strings.ToLower(names[j])
	})
	return names
}

func inferColumn(name string, rows []map[string]any) ColumnSchema {
	col := ColumnSchema{Name: name, Type: TypeText}
	var saw, sawNull bool
	kinds := map[string]int{}
	for _, rec := range rows {
		value, ok := lookupFold(rec, name)
		if !ok || value == nil || fmt.Sprint(value) == "" || fmt.Sprint(value) == "<nil>" {
			sawNull = true
			continue
		}
		saw = true
		kinds[classifyValue(value)]++
	}
	if !saw {
		if sawNull {
			col.Warning = fmt.Sprintf("column %s has no typed values; stored as TEXT", name)
		}
		return col
	}
	switch {
	case onlyKinds(kinds, "boolean"):
		col.Type = TypeText
		if allNativeBools(name, rows) {
			col.Type = TypeBoolean
		}
	case onlyKinds(kinds, "integer"):
		col.Type = TypeInteger
	case onlyKinds(kinds, "integer", "real"):
		col.Type = TypeReal
	case onlyKinds(kinds, "date"):
		col.Type = TypeDate
	case onlyKinds(kinds, "date", "timestamp"):
		col.Type = TypeTimestamp
	case onlyKinds(kinds, "timestamp"):
		col.Type = TypeTimestamp
	case onlyKinds(kinds, "text"):
		col.Type = TypeText
	default:
		col.Type = TypeText
		col.Warning = fmt.Sprintf("column %s mixed types; stored as TEXT", name)
	}
	return col
}

func onlyKinds(kinds map[string]int, allowed ...string) bool {
	ok := map[string]bool{}
	for _, name := range allowed {
		ok[name] = true
	}
	for kind, n := range kinds {
		if n > 0 && !ok[kind] {
			return false
		}
	}
	return len(kinds) > 0
}

func classifyValue(value any) string {
	switch typed := value.(type) {
	case bool:
		return "boolean"
	case int, int8, int16, int32, int64, uint, uint8, uint16, uint32, uint64:
		return "integer"
	case float32:
		if float32(int64(typed)) == typed {
			return "integer"
		}
		return "real"
	case float64:
		if typed == float64(int64(typed)) {
			return "integer"
		}
		return "real"
	case jsonNumber:
		return classifyString(typed.String())
	default:
		return classifyString(strings.TrimSpace(fmt.Sprint(value)))
	}
}

type jsonNumber interface {
	String() string
}

func allNativeBools(name string, rows []map[string]any) bool {
	for _, rec := range rows {
		value, ok := lookupFold(rec, name)
		if !ok || value == nil || fmt.Sprint(value) == "" || fmt.Sprint(value) == "<nil>" {
			continue
		}
		if _, isBool := value.(bool); !isBool {
			return false
		}
	}
	return true
}

func classifyString(text string) string {
	if text == "" {
		return "text"
	}
	lower := strings.ToLower(text)
	if lower == "true" || lower == "false" {
		return "boolean"
	}
	if n, err := strconv.ParseInt(text, 10, 64); err == nil && strconv.FormatInt(n, 10) == text {
		return "integer"
	}
	if integerDigits(text) {
		return "text"
	}
	if n, err := strconv.ParseFloat(text, 64); err == nil && floatRoundTrip(text, n) {
		return "real"
	}
	if _, kind, ok := parseTime(text); ok {
		return kind
	}
	return "text"
}

func floatRoundTrip(text string, n float64) bool {
	if !plainDecimal(text) {
		return false
	}
	parsed, err := strconv.ParseFloat(text, 64)
	return err == nil && parsed == n
}

func integerDigits(text string) bool {
	if text == "" {
		return false
	}
	if text[0] == '-' {
		text = text[1:]
	}
	if text == "" {
		return false
	}
	for _, r := range text {
		if r < '0' || r > '9' {
			return false
		}
	}
	return true
}

func plainDecimal(text string) bool {
	if text == "" || strings.ContainsAny(text, "eE") {
		return false
	}
	if text[0] == '-' {
		text = text[1:]
	}
	if text == "" {
		return false
	}
	parts := strings.Split(text, ".")
	if len(parts) > 2 || parts[0] == "" {
		return false
	}
	for _, part := range parts {
		for _, r := range part {
			if r < '0' || r > '9' {
				return false
			}
		}
	}
	if len(parts[0]) > 1 && parts[0][0] == '0' {
		return false
	}
	return true
}

func parseTime(text string) (time.Time, string, bool) {
	layouts := []struct {
		layout string
		kind   string
	}{
		{time.RFC3339Nano, "timestamp"},
		{time.RFC3339, "timestamp"},
		{"2006-01-02T15:04:05", "timestamp"},
		{"2006-01-02 15:04:05", "timestamp"},
		{"2006-01-02", "date"},
	}
	for _, item := range layouts {
		if ts, err := time.Parse(item.layout, text); err == nil {
			return ts, item.kind, true
		}
	}
	return time.Time{}, "", false
}

func identifyTimestamp(schema TableSchema, timeFields []string) (string, bool, string) {
	preferred := append([]string{}, timeFields...)
	preferred = append(preferred, "ts", "timestamp", "datetime", "date", "time")
	byFold := map[string]ColumnSchema{}
	for _, col := range schema.Columns {
		byFold[strings.ToLower(col.Name)] = col
	}
	for _, field := range preferred {
		col, ok := byFold[strings.ToLower(strings.TrimSpace(field))]
		if !ok {
			continue
		}
		if col.Type == TypeTimestamp || col.Type == TypeDate || looksTimeName(col.Name) {
			return col.Name, true, ""
		}
	}
	for _, col := range schema.Columns {
		if col.Type == TypeTimestamp || col.Type == TypeDate {
			return col.Name, true, ""
		}
	}
	for _, col := range schema.Columns {
		if looksTimeName(col.Name) {
			return col.Name, true, ""
		}
	}
	return "", false, fmt.Sprintf("table %s has no timestamp column", schema.Name)
}

func looksTimeName(name string) bool {
	folded := strings.ToLower(name)
	switch folded {
	case "ts", "timestamp", "datetime", "date", "time":
		return true
	}
	return strings.HasSuffix(folded, "_at") || strings.HasSuffix(folded, "_date") || strings.HasSuffix(folded, "_ts") || strings.HasSuffix(folded, "_time")
}

func identifyEntityKeys(schema TableSchema) ([]string, bool, string) {
	keys := []string{}
	for _, col := range schema.Columns {
		if looksEntityKey(col.Name) {
			keys = append(keys, col.Name)
		}
	}
	if len(keys) == 0 {
		return nil, false, fmt.Sprintf("table %s has no entity keys", schema.Name)
	}
	return keys, true, ""
}

func looksEntityKey(name string) bool {
	folded := strings.ToLower(name)
	return folded == "id" || strings.HasSuffix(folded, "_id")
}

func lookupFold(rec map[string]any, name string) (any, bool) {
	if rec == nil {
		return nil, false
	}
	if value, ok := rec[name]; ok {
		return value, true
	}
	for key, value := range rec {
		if strings.EqualFold(key, name) {
			return value, true
		}
	}
	return nil, false
}

// ConvertTypedValue turns one cell into the inferred SQL type. A value that
// cannot convert is stored as text by the caller after a warning.
func ConvertTypedValue(value any, typ string) (any, bool) {
	if value == nil {
		return nil, true
	}
	text := strings.TrimSpace(fmt.Sprint(value))
	if text == "" || text == "<nil>" {
		return nil, true
	}
	switch typ {
	case TypeBoolean:
		switch v := value.(type) {
		case bool:
			if v {
				return int64(1), true
			}
			return int64(0), true
		}
		switch strings.ToLower(text) {
		case "true", "1":
			return int64(1), true
		case "false", "0":
			return int64(0), true
		}
		return nil, false
	case TypeInteger:
		switch v := value.(type) {
		case int:
			return int64(v), true
		case int64:
			return v, true
		case float64:
			if v == float64(int64(v)) {
				return int64(v), true
			}
		}
		n, err := strconv.ParseInt(text, 10, 64)
		if err != nil {
			f, ferr := strconv.ParseFloat(text, 64)
			if ferr != nil || f != float64(int64(f)) {
				return nil, false
			}
			return int64(f), true
		}
		return n, true
	case TypeReal:
		switch v := value.(type) {
		case float64:
			return v, true
		case float32:
			return float64(v), true
		case int:
			return float64(v), true
		case int64:
			return float64(v), true
		}
		n, err := strconv.ParseFloat(text, 64)
		if err != nil {
			return nil, false
		}
		return n, true
	case TypeDate, TypeTimestamp:
		if _, _, ok := parseTime(text); !ok {
			return nil, false
		}
		return text, true
	default:
		return text, true
	}
}

// SchemaByName finds one table in a catalog.
func (c CatalogSchema) SchemaByName(name string) (TableSchema, bool) {
	for _, table := range c.Tables {
		if strings.EqualFold(table.Name, name) {
			return table, true
		}
	}
	return TableSchema{}, false
}
