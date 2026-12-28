package engine

import (
	"context"
	"fmt"
	"net/http"
	"sync"
	"time"

	"github.com/idristarwala/agent-factory/internal/model"
	"github.com/idristarwala/agent-factory/internal/obs"
	"github.com/idristarwala/agent-factory/internal/store"
)

type claimNote struct {
	WorkID string
	At     time.Time
}

var (
	claimMu sync.Mutex
	claims  = map[string]claimNote{}
	workMu  sync.Mutex
	workCtx = map[string]context.Context{}
)

// BindWorkContext stores the worker/request context for a case.
func (f *Factory) BindWorkContext(caseID string, ctx context.Context) {
	if caseID == "" || ctx == nil {
		return
	}
	workMu.Lock()
	workCtx[caseID] = ctx
	workMu.Unlock()
}

// UnbindWorkContext drops a stored case context.
func (f *Factory) UnbindWorkContext(caseID string) {
	workMu.Lock()
	delete(workCtx, caseID)
	workMu.Unlock()
}

func (f *Factory) callContext(caseID string) context.Context {
	workMu.Lock()
	ctx := workCtx[caseID]
	workMu.Unlock()
	if ctx == nil {
		ctx = context.Background()
	}
	if caseID != "" {
		ctx = obs.WithCaseID(ctx, caseID)
	}
	return ctx
}

// CaseTraceContext rebuilds a worker context from stored case metadata.
func (f *Factory) CaseTraceContext(caseID string) (context.Context, error) {
	ctx := obs.WithCaseID(context.Background(), caseID)
	c, err := f.getCase(caseID)
	if err != nil {
		return ctx, err
	}
	if c.Metadata != nil {
		if tp, ok := c.Metadata["traceparent"].(string); ok && tp != "" {
			header := http.Header{}
			header.Set("traceparent", tp)
			ctx = obs.Extract(ctx, header)
		}
		if rid, ok := c.Metadata["request_id"].(string); ok && rid != "" {
			ctx = obs.WithRequestID(ctx, rid)
		}
	}
	return ctx, nil
}

// StampTrace copies the current W3C traceparent onto case metadata.
func StampTrace(ctx context.Context, metadata map[string]any) map[string]any {
	if metadata == nil {
		metadata = map[string]any{}
	}
	span := obs.SpanFrom(ctx)
	if span != nil && span.TraceID != "" {
		metadata["traceparent"] = obs.FormatTraceparent(span.TraceID, span.SpanID)
		if id := obs.RequestID(ctx); id != "" {
			metadata["request_id"] = id
		}
	}
	return metadata
}

// NoteClaim records a work-queue claim for claim-to-proposal latency.
func (f *Factory) NoteClaim(caseID, workID string) {
	if caseID == "" {
		return
	}
	claimMu.Lock()
	claims[caseID] = claimNote{WorkID: workID, At: time.Now()}
	claimMu.Unlock()
}

func (f *Factory) observeProposal(caseID string) {
	claimMu.Lock()
	note, ok := claims[caseID]
	if ok {
		delete(claims, caseID)
	}
	claimMu.Unlock()
	if ok && !note.At.IsZero() {
		obs.ObserveClaimToProposal(time.Since(note.At))
	}
}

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
	for id, sess := range f.mcpSess {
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
	lessons, err := f.Store.List("lesson", 0, 0)
	if err == nil {
		counts := map[string]int{}
		total := 0
		for _, raw := range lessons {
			if fmt.Sprint(raw["state"]) != string(model.LessonActive) {
				continue
			}
			domainID := fmt.Sprint(raw["domain_id"])
			counts[domainID]++
			total++
		}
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
