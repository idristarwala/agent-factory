package engine

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/idristarwala/agent-factory/internal/investigate"
	"github.com/idristarwala/agent-factory/internal/model"
	"github.com/idristarwala/agent-factory/internal/store"
)

func TestDomainCatalogListsDeclaredSourcesWithoutAccessDetails(t *testing.T) {
	c := domainCatalog{domain: model.Domain{ID: "d", Sources: []map[string]any{
		{"name": "orders", "kind": "sql", "dsn_env": "ORDERS_DSN", "query": "SELECT private FROM orders", "description": "Orders by day", "schema": map[string]any{"properties": map[string]any{"store_id": map[string]any{"type": "string"}, "day": map[string]any{"type": "string"}}}},
		{"name": "weather", "kind": "http", "url": "https://weather.internal/v1?key=abc", "headers": map[string]any{"Authorization": "Bearer abc"}},
		{"kind": "http"},
	}}}
	got, err := c.Sources()
	if err != nil {
		t.Fatal(err)
	}
	raw, _ := json.Marshal(got)
	if len(got) != 2 || fmt.Sprint(got[0].Columns) != "[day store_id]" {
		t.Fatalf("sources %s", raw)
	}
	for _, leak := range []string{"ORDERS_DSN", "SELECT", "weather.internal", "Bearer", "abc"} {
		if strings.Contains(string(raw), leak) {
			t.Fatalf("the catalog shows %s: %s", leak, raw)
		}
	}
}

func TestDataRequestsAreRecordedOnceForTheirTenantAndDomain(t *testing.T) {
	f := swarmSealFactory(t)
	d := swarmSealDomain(t, f)
	c := domainCatalog{f: f, domain: d, investigationID: "inv-1"}
	ask := investigate.DataRequest{Hypothesis: "late trucks empty the shelves", Needed: "arrival times", Decides: "stockouts follow late arrivals", Source: "deliveries"}
	first, err := c.RequestData(ask)
	if err != nil {
		t.Fatal(err)
	}
	if first.ID == "" || first.Status != "open" || first.HypothesisID == "" || first.DomainID != d.ID || first.InvestigationID != "inv-1" {
		t.Fatalf("request %+v", first)
	}
	again, err := c.RequestData(ask)
	if err != nil || again.ID != first.ID {
		t.Fatalf("a repeated request: %+v %v", again, err)
	}
	hypotheses, err := f.ListHypotheses(d.ID, "inv-1")
	if err != nil || len(hypotheses) != 1 || hypotheses[0].ID != first.HypothesisID {
		t.Fatalf("hypotheses %+v %v", hypotheses, err)
	}
	linked := ask
	linked.Needed, linked.HypothesisID = "driver rosters", first.HypothesisID
	if got, err := c.RequestData(linked); err != nil || got.HypothesisID != first.HypothesisID {
		t.Fatalf("linked request %+v %v", got, err)
	}
	linked.Needed, linked.HypothesisID = "fuel logs", "hyp-unknown"
	if _, err := c.RequestData(linked); err == nil {
		t.Fatal("a request named a hypothesis that does not exist")
	}
	if rows, err := f.ListDataRequests(d.ID, "inv-1"); err != nil || len(rows) != 2 {
		t.Fatalf("requests %+v %v", rows, err)
	}
	if rows, err := f.ListDataRequests(d.ID, "inv-2"); err != nil || len(rows) != 0 {
		t.Fatalf("another investigation sees %+v %v", rows, err)
	}
	if rows, err := f.WithTenant(store.WithTenant(nil, "tenant-b")).ListDataRequests(d.ID, ""); err != nil || len(rows) != 0 {
		t.Fatalf("another tenant sees %+v %v", rows, err)
	}
	for i := 2; i < maxDataRequests; i++ {
		ask.Needed = fmt.Sprintf("extract %d", i)
		if _, err := c.RequestData(ask); err != nil {
			t.Fatal(err)
		}
	}
	ask.Needed = "one more"
	if _, err := c.RequestData(ask); err == nil {
		t.Fatal("requests have no limit")
	}
}
