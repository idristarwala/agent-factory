package discovery

import (
	"context"
	"fmt"
	"strings"
	"testing"

	"github.com/idristarwala/agent-factory/internal/codemode"
	"github.com/idristarwala/agent-factory/internal/model"
	"github.com/idristarwala/agent-factory/internal/providers"
)

var scriptTestLimits = codemode.Limits{Timeout: discoveryScriptTimeout, Analytics: true}

func scriptRecords(region string, n int) []map[string]any {
	out := make([]map[string]any, 0, n)
	for i := 0; i < n; i++ {
		where, amount := "south", 10.0+float64(i%3)
		if i%2 == 0 {
			where, amount = region, 50.0+float64(i%3)
		}
		out = append(out, map[string]any{"id": fmt.Sprintf("r%d", i), "region": where, "amount": amount})
	}
	return out
}

// The script also receives records and tables, which used to switch call() off.
func TestDiscoveryScriptCallsSQLAndATool(t *testing.T) {
	var sent []map[string]any
	host := &fakeHost{
		tools: []Tool{{Name: "slice_drilldown", InputSchema: map[string]any{"properties": map[string]any{"records": map[string]any{}}}}},
		call: func(_ model.Domain, name string, args map[string]any) (any, error) {
			sent = args["records"].([]map[string]any)
			return map[string]any{"n": len(sent)}, nil
		},
	}
	script := `
rows = call("query_sql", {"query": "SELECT region, avg(amount) AS a, count(*) AS n FROM records GROUP BY region ORDER BY a DESC"})
seen = call("slice_drilldown", {"group_by": ["region"]})
result = [{"mechanism": "slice_difference", "slice": {"region": rows[0]["region"]}, "support": seen["n"], "effect": rows[0]["a"], "measure": "amount"}] if len(records) and len(tables) else []
`
	records := scriptRecords("north", 40)
	found, err := (&Loop{Host: host}).ExecuteDiscoveryPlan(context.Background(), DiscoveryQueryPlan{Kind: "starlark", Starlark: script, Measure: "amount", SliceKeys: []string{"region"}}, model.Domain{}, Request{}, records)
	if err != nil {
		t.Fatal(err)
	}
	if len(found) != 1 || found[0].Slice["region"] != "north" {
		t.Fatalf("found = %+v", found)
	}
}

func TestDiscoveryScriptToolsReadOnlyTheGivenRecords(t *testing.T) {
	run := func(script string, records []map[string]any, host Host) (any, error) {
		got, err := (&Loop{Host: host}).evalDiscoveryScript(context.Background(), model.Domain{}, records, script, map[string]any{"records": records}, scriptTestLimits)
		return got.Value, err
	}
	count := `result = call("query_sql", {"sql": "SELECT region FROM records WHERE region = 'north'"})`
	for region, want := range map[string]int{"north": 5, "west": 0} {
		got, err := run(count, scriptRecords(region, 10), nil)
		if err != nil {
			t.Fatal(err)
		}
		if rows, _ := got.(map[string]any)["result"].([]any); len(rows) != want {
			t.Fatalf("%s: %v", region, got)
		}
	}
	host := &fakeHost{tools: []Tool{{Name: "crm_lookup", Outside: true}, {Name: "forecast_tsfm", Remote: true}}, call: func(model.Domain, string, map[string]any) (any, error) {
		t.Fatal("a script must not reach another system")
		return nil, nil
	}}
	for _, script := range []string{
		`result = call("query_sql", {"query": "DELETE FROM records"})`,
		`result = call("query_sql", {"query": "ATTACH DATABASE '/tmp/x.db' AS x"})`,
		`result = call("query_sql", {})`,
		`result = call("crm_lookup", {})`,
		`result = call("forecast_tsfm", {})`,
		`result = [call("query_sql", {"query": "SELECT 1 FROM records"}) for i in range(40)]`,
	} {
		if got, err := run(script, scriptRecords("north", 10), host); err == nil {
			t.Fatalf("%s: got %v", script, got)
		}
	}
}

// Calling a tool and throwing the answer away does not make a fixed list of
// findings evidence.
func TestScriptThatIgnoresItsToolsIsAClaim(t *testing.T) {
	script := `
call("query_sql", {"query": "SELECT region FROM records"})
result = [{"mechanism": "slice_difference", "slice": {"region": "north"}, "effect": 40, "measure": "amount"}]
`
	found, err := (&Loop{}).ExecuteDiscoveryPlan(context.Background(), DiscoveryQueryPlan{Kind: "starlark", Starlark: script, Measure: "amount", SliceKeys: []string{"region"}}, model.Domain{}, Request{}, scriptRecords("north", 40))
	if err != nil || len(found) != 1 || found[0].QueryKind != discoveryKindClaim {
		t.Fatalf("found = %+v, %v", found, err)
	}
}

func TestPromptSaysWhatAScriptCanCall(t *testing.T) {
	with := safeDiscoveryRequest(providers.Request{Tools: []providers.ToolDef{{Type: "function"}}})
	without := safeDiscoveryRequest(providers.Request{})
	if !strings.Contains(with.Instructions, `call("query_sql"`) || strings.Contains(without.Instructions, "call(") {
		t.Fatalf("with = %s\nwithout = %s", with.Instructions, without.Instructions)
	}
}
