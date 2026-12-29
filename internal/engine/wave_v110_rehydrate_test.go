package engine_test

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/idristarwala/agent-factory/internal/clock"
	"github.com/idristarwala/agent-factory/internal/engine"
	"github.com/idristarwala/agent-factory/internal/model"
	"github.com/idristarwala/agent-factory/internal/store"
	"github.com/idristarwala/agent-factory/internal/target"
	_ "modernc.org/sqlite"
)

func TestRestartRehydratesSourcesMCPAddonsAndServesWork(t *testing.T) {
	runRehydrateSuite(t, filepath.Join(t.TempDir(), "rehydrate-v110.db"), false)
}

func TestPostgresRestartAndSecondWorkerRehydrate(t *testing.T) {
	dsn := strings.TrimSpace(os.Getenv("DATABASE_URL"))
	if dsn == "" {
		t.Skip("DATABASE_URL is not set")
	}
	runRehydrateSuite(t, dsn, true)
}

func runRehydrateSuite(t *testing.T, dsn string, multiNode bool) {
	t.Helper()
	httpSrc := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{"price": 12.5})
	}))
	defer httpSrc.Close()
	gqlSrc := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{"data": map[string]any{"price": 8}})
	}))
	defer gqlSrc.Close()
	mcpSrc := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet {
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		var req map[string]any
		_ = json.NewDecoder(r.Body).Decode(&req)
		if req["id"] == nil {
			w.WriteHeader(http.StatusAccepted)
			return
		}
		result := map[string]any{}
		switch req["method"] {
		case "initialize":
			result = map[string]any{"protocolVersion": "2024-11-05", "capabilities": map[string]any{"tools": map[string]any{}}, "serverInfo": map[string]any{"name": "catalog"}}
		case "tools/list":
			result = map[string]any{"tools": []map[string]any{{
				"name": "lookup", "description": "read",
				"inputSchema": map[string]any{"type": "object", "properties": map[string]any{}},
			}}}
		case "tools/call":
			result = map[string]any{"qty": 4}
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": req["id"], "result": result})
	}))
	defer mcpSrc.Close()

	sqlPath := filepath.Join(t.TempDir(), "stock.db")
	sqlDB, err := sql.Open("sqlite", sqlPath)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := sqlDB.Exec(`CREATE TABLE stock (sku TEXT, qty INTEGER); INSERT INTO stock VALUES ('A1', 7);`); err != nil {
		t.Fatal(err)
	}
	_ = sqlDB.Close()
	t.Setenv("AGENT_FACTORY_SOURCE_DSN_REHYDRATE", sqlPath)
	t.Setenv("AGENT_FACTORY_EGRESS_ALLOWLIST", "127.0.0.1,localhost")

	suffix := fmt.Sprintf("%d", time.Now().UnixNano())
	domainID := "rehydrate-" + suffix
	f, err := engine.Open(dsn, offline(), clock.NewFrozen())
	if err != nil {
		t.Fatal(err)
	}
	f.EgressAllowlist = []string{"127.0.0.1", "localhost"}

	var earlyWorker *engine.Factory
	if multiNode {
		earlyWorker, err = engine.Open(dsn, offline(), clock.NewFrozen())
		if err != nil {
			t.Fatal(err)
		}
		defer earlyWorker.Close()
		earlyWorker.EgressAllowlist = []string{"127.0.0.1", "localhost"}
	}

	dir := t.TempDir()
	manifest := fmt.Sprintf(`id: %s
goal: rehydrate
case_definition: item
allowed_answers: [complete, cannot_answer]
allowed_actions: [mark_complete]
authorities:
  owner: [decide, act, policy]
spending_limit: 20
h_max: 0.1
expert_time_limit: 5
read_only_tools: [lookup]
mcp:
  - name: catalog
    transport: http
    url: %s
    read_only_tools: [lookup]
sources:
  - name: http_price
    kind: http
    url: %s
    jsonpath: $.price
  - name: gql_price
    kind: graphql
    url: %s
    query: "{ price }"
    jsonpath: $.data.price
  - name: sql_qty
    kind: sql
    dsn_env: AGENT_FACTORY_SOURCE_DSN_REHYDRATE
    query: SELECT qty FROM stock WHERE sku = ?
    args: [A1]
  - name: mcp_qty
    kind: mcp
    server: catalog
    tool: lookup
    jsonpath: $.qty
`, domainID, mcpSrc.URL, httpSrc.URL, gqlSrc.URL)
	if err := os.WriteFile(filepath.Join(dir, "domain.yaml"), []byte(manifest), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "SKILL.md"), []byte("# Rehydrate\nPrefer complete.\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(dir, "prompts"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "prompts", "worker.md"), []byte("Prefer complete."), 0o644); err != nil {
		t.Fatal(err)
	}
	d, _, err := f.LoadDomain(dir, []model.Person{{ID: "owner-1", Name: "Owner", Authorities: []string{"owner"}}})
	if err != nil {
		t.Fatal(err)
	}
	if multiNode {
		leaseName := "scheduler-rehydrate-" + suffix
		if _, held, leaseErr := f.Store.AcquireLease(leaseName, "node-a-"+suffix, "fence-a", 2*time.Minute, f.Clock.Now()); leaseErr != nil || !held {
			t.Fatalf("scheduler lease held=%v err=%v", held, leaseErr)
		}
	}
	addon, err := f.InstallAddon("owner-1", model.AddonPackage{
		Name: "rehydrate-checks-" + suffix, Version: "1.0.0",
		Checks: []map[string]any{{"id": "answer-present", "assert": map[string]any{"field": "answer", "op": "required"}, "action": "block", "message": "need answer"}},
	}, false)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.ReviewAddon("owner-1", addon.Name, addon.Version); err != nil {
		t.Fatal(err)
	}
	if _, err := f.PinAddon("owner-1", d.ID, addon.Name, addon.Version); err != nil {
		t.Fatal(err)
	}
	if multiNode {
		late, openErr := engine.Open(dsn, offline(), clock.NewFrozen())
		if openErr != nil {
			t.Fatal(openErr)
		}
		late.EgressAllowlist = []string{"127.0.0.1", "localhost"}
		lease, leaseErr := late.Store.GetLease("scheduler-rehydrate-" + suffix)
		if leaseErr != nil || lease == nil || lease.Holder != "node-a-"+suffix {
			_ = late.Close()
			t.Fatalf("late worker disturbed scheduler lease %#v %v", lease, leaseErr)
		}
		if late.Declaratives[d.ID] == nil {
			_ = late.Close()
			t.Fatal("late worker did not rehydrate declarative sources")
		}
		_ = late.Close()
	}

	worker := f
	if multiNode {
		worker = earlyWorker
	} else {
		if err := f.Close(); err != nil {
			t.Fatal(err)
		}
		worker, err = engine.Open(dsn, offline(), clock.NewFrozen())
		if err != nil {
			t.Fatal(err)
		}
		defer worker.Close()
		worker.EgressAllowlist = []string{"127.0.0.1", "localhost"}
	}

	if worker.Domains[d.ID].RolePrompts["worker"] != "Prefer complete." && !multiNode {
		t.Fatalf("role prompts=%#v", worker.Domains[d.ID].RolePrompts)
	}

	c, err := worker.AdmitCase(engine.AdmitOptions{DomainID: d.ID, ItemID: "item-" + suffix, AutoAdvance: boolPtr(false), Input: map[string]any{"sku": "A1"}})
	if err != nil {
		t.Fatal(err)
	}
	if worker.Declaratives[d.ID] == nil {
		t.Fatal("declarative sources were not rehydrated")
	}
	if multiNode {
		lease, leaseErr := worker.Store.GetLease("scheduler-rehydrate-" + suffix)
		if leaseErr != nil || lease == nil || lease.Holder != "node-a-"+suffix {
			t.Fatalf("second worker disturbed scheduler lease %#v %v", lease, leaseErr)
		}
		_, held, leaseErr := worker.Store.AcquireLease("scheduler-rehydrate-"+suffix, "node-b-"+suffix, "fence-b", 2*time.Minute, worker.Clock.Now())
		if leaseErr != nil || held {
			t.Fatalf("second worker stole live scheduler lease held=%v err=%v", held, leaseErr)
		}
	}
	if worker.Domains[d.ID].RolePrompts["worker"] != "Prefer complete." {
		t.Fatalf("role prompts=%#v", worker.Domains[d.ID].RolePrompts)
	}
	pins, err := worker.Store.ListAddonPins(d.ID)
	if err != nil || len(pins) == 0 {
		t.Fatalf("addon pins %#v %v", pins, err)
	}
	if _, err := worker.Observe(c.ID, nil); err != nil {
		t.Fatal(err)
	}
	got, err := store.GetTyped[model.Case](worker.Store, "case", c.ID)
	if err != nil {
		t.Fatal(err)
	}
	facts, err := worker.SnapshotFacts(got.SnapshotID)
	if err != nil {
		t.Fatal(err)
	}
	present := map[string]bool{}
	for _, fact := range facts {
		if fact.Status != model.EvidencePresent {
			t.Fatalf("fact %s status=%s value=%v source=%s", fact.Name, fact.Status, fact.Value, fact.Source)
		}
		present[fact.Name] = true
	}
	for _, name := range []string{"http_price", "gql_price", "sql_qty", "mcp_qty"} {
		if !present[name] {
			t.Fatalf("missing present fact %s in %#v", name, facts)
		}
	}
	prop, err := worker.Propose(c.ID, "")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := worker.Check(prop.ID, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := worker.Decide(prop.ID, "owner-1", "accept", "", ""); err != nil {
		t.Fatal(err)
	}
	fake := target.NewFake()
	fake.State = map[string]any{"sku": "A1"}
	worker.RegisterTarget("fake", fake)
	action, preview, err := worker.Preview(c.ID, "fake", map[string]any{"mark": "complete"}, map[string]any{"sku": "A1"}, model.RestoredExactly, nil, "")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := worker.Authorize(preview.ID, "owner-1", 1, "", ""); err != nil {
		t.Fatal(err)
	}
	receipt, err := worker.Execute(action.ID, nil)
	if err != nil || receipt.Outcome != model.ReceiptConfirmed {
		t.Fatalf("execute %#v %v", receipt, err)
	}
	if multiNode {
		_ = f.Close()
	}
}

func TestStarlarkPipelineTransformAndRoute(t *testing.T) {
	f := openFactory(t)
	up := defineNamed(t, f, "pipe-up")
	down := defineNamed(t, f, "pipe-down")
	alt := defineNamed(t, f, "pipe-alt")
	attach(f, up.ID)
	attach(f, down.ID)
	attach(f, alt.ID)
	if _, err := f.SetPipelineLinks(up.ID, owner().ID, []model.PipelineLink{{
		ID: "to-down", DomainID: down.ID, When: "approved",
		FieldMap:      map[string]string{"sku": "input.sku"},
		AllowedRoutes: []string{"pipe-alt", "pipe-down"},
		Transform: `
skus = [item["sku"] for item in listings]
route = "pipe-alt" if answer == "complete" else "pipe-down"
result = {"sku": mapped.get("sku"), "skus": skus, "count": len(skus)}
`,
	}}); err != nil {
		t.Fatal(err)
	}
	c, err := f.AdmitCase(engine.AdmitOptions{
		DomainID: up.ID, ItemID: "item-star", AutoAdvance: boolPtr(false),
		Input: map[string]any{"sku": "A1", "listings": []any{map[string]any{"sku": "A1"}, map[string]any{"sku": "B2"}}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.Observe(c.ID, nil); err != nil {
		t.Fatal(err)
	}
	prop, err := f.Propose(c.ID, "")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.Check(prop.ID, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := f.Decide(prop.ID, owner().ID, "accept", "", ""); err != nil {
		t.Fatal(err)
	}
	lineage, err := f.CaseLineage(c.ID)
	if err != nil {
		t.Fatal(err)
	}
	edges, _ := lineage["edges"].([]model.LineageEdge)
	if len(edges) != 1 {
		t.Fatalf("lineage %#v", lineage)
	}
	if edges[0].ToDomainID != alt.ID {
		t.Fatalf("route=%s want %s", edges[0].ToDomainID, alt.ID)
	}
	child, err := store.GetTyped[model.Case](f.Store, "case", edges[0].ChildCaseID)
	if err != nil {
		t.Fatal(err)
	}
	switch n := child.Input["count"].(type) {
	case int:
		if n != 2 {
			t.Fatalf("child input %#v", child.Input)
		}
	case int64:
		if n != 2 {
			t.Fatalf("child input %#v", child.Input)
		}
	case float64:
		if n != 2 {
			t.Fatalf("child input %#v", child.Input)
		}
	default:
		t.Fatalf("child input %#v", child.Input)
	}
}

func TestStarlarkPipelineReturnUnwrapsDict(t *testing.T) {
	f := openFactory(t)
	up := defineNamed(t, f, "pipe-ret-up")
	down := defineNamed(t, f, "pipe-ret-down")
	attach(f, up.ID)
	attach(f, down.ID)
	if _, err := f.SetPipelineLinks(up.ID, owner().ID, []model.PipelineLink{{
		ID: "to-down", DomainID: down.ID, When: "approved",
		Transform: `
return {"sku": mapped.get("sku"), "count": len(listings)}
`,
	}}); err != nil {
		t.Fatal(err)
	}
	c, err := f.AdmitCase(engine.AdmitOptions{
		DomainID: up.ID, ItemID: "item-return", AutoAdvance: boolPtr(false),
		Input: map[string]any{"sku": "A1", "listings": []any{map[string]any{"sku": "A1"}, map[string]any{"sku": "B2"}}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.Observe(c.ID, nil); err != nil {
		t.Fatal(err)
	}
	prop, err := f.Propose(c.ID, "")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.Check(prop.ID, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := f.Decide(prop.ID, owner().ID, "accept", "", ""); err != nil {
		t.Fatal(err)
	}
	lineage, err := f.CaseLineage(c.ID)
	if err != nil {
		t.Fatal(err)
	}
	edges, _ := lineage["edges"].([]model.LineageEdge)
	if len(edges) != 1 {
		t.Fatalf("lineage %#v", lineage)
	}
	child, err := store.GetTyped[model.Case](f.Store, "case", edges[0].ChildCaseID)
	if err != nil {
		t.Fatal(err)
	}
	if child.Input["sku"] != "A1" {
		t.Fatalf("return transform input %#v", child.Input)
	}
	if _, leak := child.Input["__codemode"]; leak {
		t.Fatalf("__codemode leaked into downstream input %#v", child.Input)
	}
}

func TestStarlarkPipelineRouteOutsideAllowlistRefused(t *testing.T) {
	f := openFactory(t)
	up := defineNamed(t, f, "pipe-deny-up")
	down := defineNamed(t, f, "pipe-deny-down")
	alt := defineNamed(t, f, "pipe-deny-alt")
	attach(f, up.ID)
	attach(f, down.ID)
	attach(f, alt.ID)
	if _, err := f.SetPipelineLinks(up.ID, owner().ID, []model.PipelineLink{{
		ID: "to-down", DomainID: down.ID, When: "approved",
		AllowedRoutes: []string{"pipe-deny-down"},
		Transform:     `route = "pipe-deny-alt"` + "\n" + `result = {"sku": "A1"}`,
	}}); err != nil {
		t.Fatal(err)
	}
	got := admitProposeCheck(t, f, up.ID, "item-deny-route")
	if _, err := f.Decide(got.proposalID, owner().ID, "accept", "", ""); err != nil {
		t.Fatal(err)
	}
	lineage, err := f.CaseLineage(got.caseID)
	if err != nil {
		t.Fatal(err)
	}
	edges, _ := lineage["edges"].([]model.LineageEdge)
	if len(edges) != 0 {
		t.Fatalf("route outside allowed_routes must be refused %#v", lineage)
	}

	up2 := defineNamed(t, f, "pipe-closed-up")
	down2 := defineNamed(t, f, "pipe-closed-down")
	alt2 := defineNamed(t, f, "pipe-closed-alt")
	attach(f, up2.ID)
	attach(f, down2.ID)
	attach(f, alt2.ID)
	if _, err := f.SetPipelineLinks(up2.ID, owner().ID, []model.PipelineLink{{
		ID: "to-down", DomainID: down2.ID, When: "approved",
		Transform: `route = "pipe-closed-alt"` + "\n" + `result = {"sku": "A1"}`,
	}}); err != nil {
		t.Fatal(err)
	}
	got2 := admitProposeCheck(t, f, up2.ID, "item-closed-route")
	if _, err := f.Decide(got2.proposalID, owner().ID, "accept", "", ""); err != nil {
		t.Fatal(err)
	}
	lineage2, err := f.CaseLineage(got2.caseID)
	if err != nil {
		t.Fatal(err)
	}
	edges2, _ := lineage2["edges"].([]model.LineageEdge)
	if len(edges2) != 0 {
		t.Fatalf("dynamic route with empty allowed_routes must be refused %#v", lineage2)
	}
}

func TestStarlarkPipelineSkipAndInvalidScript(t *testing.T) {
	f := openFactory(t)
	up := defineNamed(t, f, "pipe-skip-up")
	down := defineNamed(t, f, "pipe-skip-down")
	attach(f, up.ID)
	attach(f, down.ID)
	if _, err := f.SetPipelineLinks(up.ID, owner().ID, []model.PipelineLink{{
		ID: "bad", DomainID: down.ID, Transform: "result = ",
	}}); err == nil {
		t.Fatal("invalid transform must be refused")
	}
	if _, err := f.SetPipelineLinks(up.ID, owner().ID, []model.PipelineLink{{
		ID: "skip", DomainID: down.ID, When: "approved", Transform: "skip = True\nresult = {}",
	}}); err != nil {
		t.Fatal(err)
	}
	got := admitProposeCheck(t, f, up.ID, "item-skip")
	if _, err := f.Decide(got.proposalID, owner().ID, "accept", "", ""); err != nil {
		t.Fatal(err)
	}
	lineage, err := f.CaseLineage(got.caseID)
	if err != nil {
		t.Fatal(err)
	}
	edges, _ := lineage["edges"].([]model.LineageEdge)
	if len(edges) != 0 {
		t.Fatalf("skip should not spawn %#v", lineage)
	}
}

func TestLoadDomainRejectsOversizedPipelineTransform(t *testing.T) {
	dir := t.TempDir()
	script := "result = {\"x\": \"" + strings.Repeat("a", 9000) + "\"}"
	body := fmt.Sprintf(`id: huge-transform
goal: x
case_definition: item
allowed_answers: [ok]
authorities:
  owner: [decide, policy]
spending_limit: 10
h_max: 0.1
expert_time_limit: 5
pipeline_links:
  - id: to-x
    domain_id: other
    transform: %q
`, script)
	if err := os.WriteFile(filepath.Join(dir, "domain.yaml"), []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "SKILL.md"), []byte("# x\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	f := openFactory(t)
	if _, _, err := f.LoadDomain(dir, []model.Person{owner()}); err == nil {
		t.Fatal("oversized transform must be refused")
	}
}
