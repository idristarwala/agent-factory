package discovery

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/idristarwala/agent-factory/internal/codemode"
	"github.com/idristarwala/agent-factory/internal/model"
	"github.com/idristarwala/agent-factory/internal/obs"
	"github.com/idristarwala/agent-factory/internal/providers"
	"github.com/idristarwala/agent-factory/internal/source"
)

// scriptSQLTool is the name a script uses in call() to run SQL.
const scriptSQLTool = "query_sql"

// discoveryScriptTimeout is how long one script may run, with its tool calls.
const discoveryScriptTimeout = 15 * time.Second

// scriptTools connects call() in a discovery script to read-only tools. Every tool
// works on the records the script was given and on nothing else, so a script that
// runs on a holdout cannot reach the discovery rows, or the other way round.
type scriptTools struct {
	loop    *Loop
	domain  model.Domain
	records []map[string]any
	offered map[string]Tool
}

// evalDiscoveryScript runs one script with the tools it may call. The time limit
// covers the tools too.
func (l *Loop) evalDiscoveryScript(ctx context.Context, d model.Domain, records []map[string]any, script string, vars map[string]any, limits codemode.Limits) (codemode.Result, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if limits.Timeout > 0 {
		limited, cancel := context.WithTimeout(ctx, limits.Timeout)
		defer cancel()
		ctx = limited
	}
	tools := scriptTools{loop: l, domain: d, records: records, offered: map[string]Tool{}}
	names := []string{scriptSQLTool}
	for _, tool := range l.discoveryRegistryTools(d) {
		// A script can call a tool many times in a row, so it gets no tool that
		// reaches another system.
		if tool.Outside || tool.Remote || tool.Name == scriptSQLTool {
			continue
		}
		tools.offered[tool.Name] = tool
		names = append(names, tool.Name)
	}
	host := func(name string, args map[string]any) (any, error) { return tools.call(ctx, name, args) }
	return codemode.EvalGlobals(ctx, script, vars, names, host, limits)
}

func (s scriptTools) call(ctx context.Context, name string, args map[string]any) (any, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if name == scriptSQLTool {
		return s.query(ctx, args)
	}
	tool, ok := s.offered[name]
	if !ok {
		return nil, fmt.Errorf("unknown discovery tool %s", name)
	}
	if _, reads := schemaProperties(tool.InputSchema)["records"]; reads && !slices.ContainsFunc([]string{"records", "tables", "series"}, func(key string) bool { return args[key] != nil }) {
		args["records"] = s.records
	}
	return s.loop.callDiscoveryRegistryTool(ctx, s.domain, name, args)
}

func (s scriptTools) query(ctx context.Context, args map[string]any) (out any, err error) {
	query := strings.TrimSpace(first(asString(args["query"]), asString(args["sql"])))
	if query == "" {
		return nil, fmt.Errorf("query_sql needs a query")
	}
	ctx, span := obs.Start(ctx, "execute_tool "+scriptSQLTool, obs.WithAttrs("gen_ai.operation.name", "execute_tool", "gen_ai.tool.name", scriptSQLTool))
	defer func() {
		span.FailErr(err)
		span.End()
	}()
	if err := sqlLooksReadOnly(query); err != nil {
		return nil, err
	}
	if len(s.records) == 0 {
		// There are no columns to select from. An empty answer lets a script that
		// ignores its data run to the end, which is how it is found out.
		return []any{}, nil
	}
	rows, err := executeDiscoverySQLOnLoop(ctx, s.loop, query, s.records, source.CatalogSQLMaxRows, SQLSchema{})
	if err != nil {
		return nil, err
	}
	return rows, nil
}

// scriptToolsPrompt tells the agent what call() can reach.
func scriptToolsPrompt(tools []providers.ToolDef) string {
	if len(tools) == 0 {
		return ""
	}
	return fmt.Sprintf(`Inside a Starlark query, call(name, args) runs a read-only tool and returns its result. Use "query_sql" for SQL, as in rows = call("query_sql", {"query": "SELECT region, avg(amount) AS a FROM records GROUP BY region"}), or the name of a calculating tool in this request's tool list. Every call reads the same rows as the script, so leave records out of args to use all of them. A script may make %d calls and has %d seconds. Tools of an MCP server cannot be called from a script.`, codemode.DefaultMaxCallCount, int(discoveryScriptTimeout/time.Second))
}
