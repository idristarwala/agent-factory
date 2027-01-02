package investigate

import (
	"context"
	"fmt"
	"sort"
	"strings"

	"github.com/idristarwala/agent-factory/internal/answerkey"
	"github.com/idristarwala/agent-factory/internal/source"
)

// The tools that say which data exists, and record which data is missing.
const (
	ToolListSources   = "list_sources"
	ToolSchemaCatalog = "schema_catalog"
	ToolRequestData   = "request_data"
	ToolProposeChange = "propose_change"
)

var catalogToolNames = []string{ToolListSources, ToolSchemaCatalog, ToolRequestData, ToolProposeChange}

// SourceInfo is one place data can come from. Loaded means that this run can read
// its rows. It never carries an address, a query, or a credential.
type SourceInfo struct {
	Name        string `json:"name"`
	Kind        string `json:"kind"`
	Description string `json:"description,omitempty"`
	Loaded      bool   `json:"loaded"`
	Rows        int    `json:"rows,omitempty"`
	// Columns are declared by the domain. They are not read from the source.
	Columns []string `json:"columns,omitempty"`
}

// DataRequest says which data would settle a hypothesis, and why what is there
// does not. It is a record for a person or another system to act on.
type DataRequest struct {
	ID              string   `json:"id,omitempty"`
	DomainID        string   `json:"domain_id,omitempty"`
	InvestigationID string   `json:"investigation_id,omitempty"`
	Hypothesis      string   `json:"hypothesis"`
	HypothesisID    string   `json:"hypothesis_id,omitempty"`
	Needed          string   `json:"needed"`
	Source          string   `json:"source,omitempty"`
	Columns         []string `json:"columns,omitempty"`
	Grain           string   `json:"grain,omitempty"`
	TimeRange       string   `json:"time_range,omitempty"`
	// Decides says what the data would show if the hypothesis is right.
	Decides   string `json:"decides"`
	Status    string `json:"status,omitempty"`
	CreatedAt string `json:"created_at,omitempty"`
}

// Catalog is what the host knows beyond the tables of the run. It has no way to
// read rows, so an agent cannot fetch data through it.
type Catalog interface {
	Sources() ([]SourceInfo, error)
	RequestData(DataRequest) (DataRequest, error)
}

// Proposer is a Catalog that also takes proposals for a change. A proposal changes
// nothing by itself: the host checks it, and its own gates decide what is sent.
type Proposer interface {
	ProposeChange(ctx context.Context, proposal map[string]any, history []map[string]any) (any, error)
}

func catalogTools() []Tool {
	text, number, yes := map[string]any{"type": "string"}, map[string]any{"type": "number"}, map[string]any{"type": "boolean"}
	texts, free := map[string]any{"type": "array", "items": text}, map[string]any{"type": "object"}
	metric := map[string]any{"column": text, "higher_is_better": yes}
	return []Tool{
		{ToolListSources, "List the data sources this domain may use: the tables of this run, and connected sources that are not loaded.", object(nil, map[string]any{})},
		{ToolSchemaCatalog, "Show the columns of the loaded tables with their types, keys, time column, and the columns that join them. Pass source for one of them.", object(nil, map[string]any{"source": text})},
		{ToolRequestData, "Record that a hypothesis cannot be settled with the data at hand, and which data would settle it. This does not fetch anything. Keep working with what there is.", object([]any{"hypothesis", "needed", "decides"}, map[string]any{
			"hypothesis": text, "hypothesis_id": text, "needed": text, "source": text, "columns": map[string]any{"type": "array", "items": text}, "grain": text, "time_range": text, "decides": text,
		})},
		{ToolProposeChange, "Propose a change that would fix a verified finding. Without finding_id it lists the verified findings and the systems that can take a change. Give the history of the measured column from a table or a query, and a reason to expect a gain: a price or stock simulation with its costs, a treatment with its dose, or an experiment_id. The factory works the reason out again, refuses a change that sells more but loses profit, tries it on a few units first, and undoes it when it does not help. Nothing is sent by this call.", object(nil, map[string]any{
			"finding_id": text, "name": text, "target": text, "content": free, "units_field": text, "units": texts, "scope": free,
			"policy_effects": map[string]any{"type": "array", "items": object([]any{"conflict_group", "direction"}, map[string]any{"conflict_group": text, "direction": text, "parameter": text})},
			"measure": object([]any{"column", "higher_is_better", "unit", "time", "periods", "min_effect_percent"}, map[string]any{
				"column": text, "higher_is_better": yes, "unit": text, "time": text, "periods": map[string]any{"type": "integer"}, "min_effect_percent": number,
				"guards": map[string]any{"type": "array", "items": object([]any{"column", "higher_is_better"}, metric)},
			}),
			"table": text, "query": text, "source": text, "simulation": free, "treatment": free, "dose": number, "experiment_id": text, "metric_worth_usd": number, "fixed_cost_usd": number, "cost_per_unit_usd": number,
		})},
	}
}

// Sealed reports whether a source looks like it holds answers: labels, held-out
// rows, planted truths, or canaries. Such a source is never listed.
func Sealed(name string) bool {
	if answerkey.Key(name) {
		return true
	}
	for _, word := range strings.FieldsFunc(strings.ToLower(name), func(r rune) bool { return (r < 'a' || r > 'z') && (r < '0' || r > '9') }) {
		switch word {
		case "label", "labels", "truth", "gold", "oracle", "answer", "answers", "truths", "holdout", "holdouts", "heldout", "canary", "canaries", "sealed", "planted", "grader", "graders", "scoring", "oracles":
			return true
		}
	}
	return false
}

func (s *Session) sources() ([]SourceInfo, error) {
	out, seen := []SourceInfo{}, map[string]bool{}
	for _, table := range s.Data.Tables() {
		if s.sealed(table.Name) {
			continue
		}
		out, seen[table.Name] = append(out, SourceInfo{Name: table.Name, Kind: "table", Loaded: true, Rows: len(table.Rows)}), true
	}
	if s.Catalog != nil {
		more, err := s.Catalog.Sources()
		if err != nil {
			return nil, err
		}
		for _, info := range more {
			if seen[info.Name] || s.sealed(info.Name) {
				continue
			}
			seen[info.Name] = true
			info.Loaded, info.Rows, info.Columns = false, 0, s.open(info.Columns)
			out = append(out, info)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out, nil
}

// sealed also covers the canaries and hidden columns of this run.
func (s *Session) sealed(name string) bool { return Sealed(name) || s.canary(name) }

func (s *Session) canary(name string) bool {
	for _, canary := range s.Canaries {
		if canary != "" && strings.Contains(name, canary) {
			return true
		}
	}
	return false
}

func (s *Session) open(columns []string) []string {
	hidden := map[string]bool{}
	for _, name := range s.Data.HiddenColumns() {
		hidden[strings.ToLower(name)] = true
	}
	var out []string
	for _, name := range columns {
		if !hidden[strings.ToLower(name)] && !answerkey.Key(name) && !s.canary(name) {
			out = append(out, name)
		}
	}
	return out
}

type catalogTable struct {
	source.TableSchema
	// Joins names the other tables that share a key with this one.
	Joins map[string][]string `json:"joins,omitempty"`
	// Withheld counts columns that may hold answers, so that their absence shows.
	Withheld int `json:"withheld_columns,omitempty"`
}

func (s *Session) schemaCatalog(args map[string]any) (any, error) {
	want := cleanText(args["source"])
	sources, err := s.sources()
	if err != nil {
		return nil, err
	}
	tables := []catalogTable{}
	for _, info := range sources {
		if !info.Loaded {
			if info.Name == want {
				return map[string]any{"source": info, "note": "this source is connected but not loaded, so its rows cannot be read in this run; use request_data to ask for it"}, nil
			}
			continue
		}
		table, err := s.Data.Table(info.Name)
		if err != nil {
			return nil, err
		}
		schema := source.InferTable(info.Name, table.Rows, nil)
		kept := schema.Columns[:0]
		for _, col := range schema.Columns {
			if len(s.open([]string{col.Name})) == 1 {
				kept = append(kept, col)
			}
		}
		withheld := len(schema.Columns) - len(kept)
		schema.Columns, schema.EntityKeys = kept, s.open(schema.EntityKeys)
		if withheld > 0 {
			// A warning can quote the name of a withheld column.
			schema.Warnings = nil
		}
		tables = append(tables, catalogTable{TableSchema: schema, Joins: map[string][]string{}, Withheld: withheld})
	}
	for i := range tables {
		for j := range tables {
			if shared := sharedKeys(tables[i], tables[j]); i != j && len(shared) > 0 {
				tables[i].Joins[tables[j].Name] = shared
			}
		}
	}
	if want == "" {
		return map[string]any{"tables": tables}, nil
	}
	for _, t := range tables {
		if t.Name == want {
			return t, nil
		}
	}
	return nil, fmt.Errorf("unknown source %q: see %s", want, ToolListSources)
}

// sharedKeys are the columns with one name in both tables that identify something
// in at least one of them.
func sharedKeys(a, b catalogTable) []string {
	key := map[string]bool{}
	for _, name := range append(append([]string{}, a.EntityKeys...), b.EntityKeys...) {
		key[name] = true
	}
	has := map[string]bool{}
	for _, col := range b.Columns {
		has[col.Name] = true
	}
	var out []string
	for _, col := range a.Columns {
		if has[col.Name] && (key[col.Name] || strings.HasSuffix(strings.ToLower(col.Name), "_id")) {
			out = append(out, col.Name)
		}
	}
	return out
}

const maxRequestText = 1000

func (s *Session) proposeChange(ctx context.Context, args map[string]any, lim Limits) (any, error) {
	host, ok := s.Catalog.(Proposer)
	if !ok {
		return nil, fmt.Errorf("this run has nowhere to send a proposal")
	}
	var history []map[string]any
	if cleanText(args["finding_id"]) != "" {
		var err error
		if history, err = s.inputRows(ctx, args, lim); err != nil {
			return nil, err
		}
	}
	proposal := map[string]any{}
	for k, v := range args {
		if k != "table" && k != "query" && k != "history" && k != "domain_id" {
			proposal[k] = v
		}
	}
	return host.ProposeChange(ctx, proposal, history)
}

func (s *Session) requestData(args map[string]any) (any, error) {
	if s.Catalog == nil {
		return nil, fmt.Errorf("this run has nowhere to record a data request")
	}
	// The rest of a DataRequest is for the host to fill in.
	var in struct {
		Hypothesis   string   `json:"hypothesis"`
		HypothesisID string   `json:"hypothesis_id"`
		Needed       string   `json:"needed"`
		Source       string   `json:"source"`
		Columns      []string `json:"columns"`
		Grain        string   `json:"grain"`
		TimeRange    string   `json:"time_range"`
		Decides      string   `json:"decides"`
	}
	if err := decodeArgs(args, &in); err != nil {
		return nil, err
	}
	req := DataRequest{Hypothesis: strings.TrimSpace(in.Hypothesis), HypothesisID: strings.TrimSpace(in.HypothesisID), Needed: strings.TrimSpace(in.Needed), Source: strings.TrimSpace(in.Source), Columns: in.Columns, Grain: in.Grain, TimeRange: in.TimeRange, Decides: strings.TrimSpace(in.Decides)}
	if req.Hypothesis == "" || req.Needed == "" || req.Decides == "" {
		return nil, fmt.Errorf("hypothesis, needed, and decides are required")
	}
	if len(req.Hypothesis)+len(req.Needed)+len(req.Decides)+len(req.Grain)+len(req.TimeRange)+len(strings.Join(req.Columns, ",")) > maxRequestText*3 {
		return nil, fmt.Errorf("the request is too long: keep each part to a few sentences")
	}
	if s.sealed(req.Source) || len(s.open(req.Columns)) != len(req.Columns) {
		return nil, fmt.Errorf("answers, labels, and held-out data cannot be requested")
	}
	got, err := s.Catalog.RequestData(req)
	if err != nil {
		return nil, err
	}
	return map[string]any{"request": got, "fetched": false, "note": "recorded; no data was fetched, so go on with the tables of this run"}, nil
}
