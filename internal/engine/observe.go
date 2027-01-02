package engine

import (
	"context"
	"fmt"
	"time"

	"github.com/idristarwala/agent-factory/internal/obs"
	"github.com/idristarwala/agent-factory/internal/store"
)

// ReadyReport is the deep readiness payload.
type ReadyReport struct {
	OK            bool              `json:"ok"`
	Database      string            `json:"database"`
	SchemaVersion string            `json:"schema_version"`
	MCP           string            `json:"mcp"`
	MCPServers    map[string]string `json:"mcp_servers,omitempty"`
	Error         string            `json:"error,omitempty"`
}

// Ready checks DB connectivity, schema version, and MCP health.
func (f *Factory) Ready(ctx context.Context) ReadyReport {
	if ctx == nil {
		ctx = context.Background()
	}
	report := ReadyReport{OK: true, Database: "ok", MCP: "ok", MCPServers: map[string]string{}}
	if f == nil || f.Store == nil {
		return ReadyReport{OK: false, Database: "missing", Error: "factory is not open"}
	}
	if err := f.Store.Ping(ctx); err != nil {
		report.OK = false
		report.Database = "failed"
		report.Error = err.Error()
		return report
	}
	version, err := f.Store.SchemaVersion()
	if err != nil {
		report.OK = false
		report.SchemaVersion = "unknown"
		report.Error = err.Error()
		return report
	}
	report.SchemaVersion = version
	if version != store.CurrentSchemaVersion {
		report.OK = false
		report.Error = fmt.Sprintf("schema_version %s, want %s", version, store.CurrentSchemaVersion)
		return report
	}
	mcpStatus, servers := f.mcpHealth(ctx)
	report.MCP = mcpStatus
	report.MCPServers = servers
	if mcpStatus == "failed" {
		report.OK = false
		if report.Error == "" {
			report.Error = "mcp health check failed"
		}
	}
	f.refreshRuntimeMetrics()
	return report
}

func (f *Factory) mcpHealth(ctx context.Context) (string, map[string]string) {
	servers := map[string]string{}
	f.mcpMu.Lock()
	sessions := make([]*mcpSession, 0, len(f.mcpSess))
	ids := make([]string, 0, len(f.mcpSess))
	for key, sess := range f.mcpSess {
		if !f.ownsMapKey(key) {
			continue
		}
		_, id := splitTenantMapKey(key)
		ids = append(ids, id)
		sessions = append(sessions, sess)
	}
	f.mcpMu.Unlock()
	if len(sessions) == 0 {
		return "ok", servers
	}
	status := "ok"
	for i, sess := range sessions {
		domainID := ids[i]
		if sess == nil {
			servers[domainID] = "missing"
			status = "failed"
			continue
		}
		for _, client := range sess.clients {
			if client == nil {
				servers[domainID] = "missing"
				status = "failed"
				continue
			}
			if err := client.Ping(ctx); err != nil {
				servers[domainID] = err.Error()
				status = "failed"
				continue
			}
			if servers[domainID] == "" {
				servers[domainID] = "ok"
			}
		}
	}
	return status, servers
}

// RefreshRuntimeMetrics updates scrape-time gauges from the store.
func (f *Factory) RefreshRuntimeMetrics() {
	f.refreshRuntimeMetrics()
}

func (f *Factory) refreshRuntimeMetrics() {
	if f == nil || f.Store == nil {
		return
	}
	now := time.Now().UTC()
	if f.Clock != nil {
		now = f.Clock.Now()
	}
	if depth, age, err := f.Store.WorkQueueStats(now); err == nil {
		obs.SetQueueDepth(float64(depth))
		obs.SetLeaseAge(age.Seconds())
	}
	if counts, total, err := f.Store.CountActiveLessons(); err == nil {
		obs.SetActiveLessons("all", float64(total))
		for domainID, n := range counts {
			obs.SetActiveLessons(domainID, float64(n))
		}
	}
	if rows, err := f.Store.UsageByDomainRole(); err == nil {
		for _, row := range rows {
			obs.SetTokens(row.DomainID, row.Role, row.TotalTokens)
		}
	}
}
