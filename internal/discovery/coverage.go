package discovery

import (
	"fmt"
	"regexp"
	"sort"
	"strings"
)

const (
	coverageMinKeys = 5
	coverageMaxList = 12
)

var (
	readsTime    = regexp.MustCompile(`(?i)strftime|substr|date\(|julianday|order by|group by|\[:|sorted`)
	readsWeekday = regexp.MustCompile(`(?i)%w|%u|weekday|dow\b|day_of_week`)
)

// coverage knows what the data holds and which of it the agent's queries have
// read. It tells the agent what is still unseen. It never says what is in there.
type coverage struct {
	tables []coveredTable
	links  []tableLink
}

type coveredTable struct {
	name    string
	time    string
	columns map[string]bool
	// splits are the columns this table can be broken down by: its own, and those of
	// the tables it can be joined with. Each is set once a query has done it.
	splits map[string]bool
	// seen, overTime, and byWeekday are set by the queries that did it.
	seen, overTime, byWeekday bool
}

// tableLink is two tables that share a column which is a key in one of them.
type tableLink struct {
	a, b, column string
	seen         bool
}

func newCoverage(tables []DiscoveryTable) *coverage {
	c := &coverage{}
	keys := make([]map[string]bool, len(tables))
	columns := make([]map[string]bool, len(tables))
	for i, table := range tables {
		name := table.Name
		if asString(table.Rows[0]["table"]) == "" {
			name = ""
		}
		entry := coveredTable{name: name, time: table.Time, columns: map[string]bool{}, splits: map[string]bool{}}
		for _, col := range append(append([]string{}, table.Dims...), table.Measures...) {
			entry.columns[col] = false
		}
		c.tables = append(c.tables, entry)
		keys[i], columns[i] = map[string]bool{}, map[string]bool{}
		values := map[string]map[string]bool{}
		for _, rec := range table.Rows {
			for col, value := range rec {
				if col == "id" || col == "table" || col == table.Time || value == nil {
					continue
				}
				if values[col] == nil {
					values[col] = map[string]bool{}
				}
				values[col][asString(value)] = true
			}
		}
		for col, seen := range values {
			columns[i][col] = true
			keys[i][col] = len(seen) >= coverageMinKeys && len(seen)*2 > len(table.Rows)
		}
	}
	for i := range tables {
		for j := i + 1; j < len(tables); j++ {
			if c.tables[i].name == "" || c.tables[j].name == "" {
				continue
			}
			for _, col := range sortedFlags(columns[i]) {
				if columns[j][col] && (keys[i][col] || keys[j][col]) && !measureOf(tables[i], col) {
					c.links = append(c.links, tableLink{a: c.tables[i].name, b: c.tables[j].name, column: col})
					break
				}
			}
		}
	}
	for i := range tables {
		if c.tables[i].time == "" {
			continue
		}
		for _, j := range c.reach(i) {
			for _, dim := range tables[j].Dims {
				if !keys[j][dim] {
					c.tables[i].splits[dim] = false
				}
			}
		}
	}
	return c
}

// reach lists a table and the ones it can be joined with in at most two steps.
func (c *coverage) reach(from int) []int {
	at := map[string]int{}
	for i, table := range c.tables {
		at[table.name] = i
	}
	out, seen := []int{from}, map[int]bool{from: true}
	for start, step := 0, 0; step < 2; step++ {
		end := len(out)
		for _, i := range out[start:end] {
			for _, link := range c.links {
				next := -1
				if link.a == c.tables[i].name {
					next = at[link.b]
				} else if link.b == c.tables[i].name {
					next = at[link.a]
				}
				if next >= 0 && !seen[next] {
					seen[next] = true
					out = append(out, next)
				}
			}
		}
		start = end
	}
	return out
}

func measureOf(table DiscoveryTable, col string) bool {
	for _, measure := range table.Measures {
		if measure == col {
			return true
		}
	}
	return false
}

// read marks what one query that ran has looked at.
func (c *coverage) read(query string) {
	words := map[string]bool{}
	for _, word := range strings.FieldsFunc(strings.ToLower(query), func(r rune) bool {
		return !(r == '_' || r >= '0' && r <= '9' || r >= 'a' && r <= 'z' || r > 127)
	}) {
		words[word] = true
	}
	names := func(name string) bool {
		return name == "" || words[strings.ToLower(name)] || strings.Contains(strings.ToLower(query), strings.ToLower(name))
	}
	for i := range c.tables {
		table := &c.tables[i]
		own := names(table.name)
		for col := range table.columns {
			// records holds the rows of every table, so a column names the table.
			own = own || words["records"] && words[strings.ToLower(col)]
		}
		if !own {
			continue
		}
		table.seen = true
		for col := range table.columns {
			if words[strings.ToLower(col)] {
				table.columns[col] = true
			}
		}
		for col := range table.splits {
			if words[strings.ToLower(col)] {
				table.splits[col] = true
			}
		}
		if table.time != "" && words[strings.ToLower(table.time)] {
			table.overTime = table.overTime || readsTime.MatchString(query)
			table.byWeekday = table.byWeekday || readsWeekday.MatchString(query)
		}
	}
	for i := range c.links {
		link := &c.links[i]
		link.seen = link.seen || names(link.a) && names(link.b)
	}
}

// tested marks the tables a tested finding was measured on.
func (c *coverage) tested(hit Pattern) {
	if _, query := hit.EvidenceQuery(); query != "" {
		c.read(query)
		return
	}
	for i := range c.tables {
		if _, ok := c.tables[i].columns[hit.Measure]; ok {
			c.tables[i].seen, c.tables[i].columns[hit.Measure] = true, true
		}
	}
}

// unseen lists what no query has read yet. It is nil when nothing is left.
func (c *coverage) unseen() map[string]any {
	if c == nil {
		return nil
	}
	out := map[string]any{}
	columns, splits, tables, overTime, weekday := map[string]any{}, map[string]any{}, []string{}, []string{}, []string{}
	for _, table := range c.tables {
		name := first(table.name, "records")
		if !table.seen {
			tables = append(tables, name)
			continue
		}
		left := []string{}
		for col, seen := range table.columns {
			if _, split := table.splits[col]; !seen && !split {
				left = append(left, col)
			}
		}
		if never := unset(table.splits); len(never) > 0 {
			splits[name] = never
		}
		if sort.Strings(left); len(left) > 0 {
			columns[name] = left
		}
		if table.time != "" && !table.overTime {
			overTime = append(overTime, name)
		}
		if table.time != "" && !table.byWeekday {
			weekday = append(weekday, name)
		}
	}
	links := []string{}
	for _, link := range c.links {
		if !link.seen && len(links) < coverageMaxList {
			links = append(links, fmt.Sprintf("%s with %s by %s", link.a, link.b, link.column))
		}
	}
	for key, list := range map[string][]string{"tables": tables, "over_time": overTime, "by_weekday": weekday, "joined": links} {
		if len(list) > 0 {
			out[key] = list
		}
	}
	if len(columns) > 0 {
		out["columns"] = columns
	}
	if len(splits) > 0 {
		out["split_by"] = splits
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

// gaps is the part of unseen that is large enough to keep a run going: a table
// that was never read, or two related tables that were never put together.
func (c *coverage) gaps() []string {
	if c == nil {
		return nil
	}
	out := []string{}
	for _, table := range c.tables {
		if !table.seen {
			out = append(out, "the table "+first(table.name, "records"))
		}
	}
	for _, link := range c.links {
		if !link.seen {
			out = append(out, fmt.Sprintf("%s joined with %s by %s", link.a, link.b, link.column))
		}
	}
	return out
}

func unset(flags map[string]bool) []string {
	var out []string
	for name, on := range flags {
		if !on {
			out = append(out, name)
		}
	}
	sort.Strings(out)
	return out
}
