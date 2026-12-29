package store

import (
	"context"
	"os"
	"runtime"
	"strconv"
	"strings"
	"sync"
)

const tenantEnv = "AGENT_FACTORY_TENANT_ID"

type tenantCtxKey struct{}

type tenantBinding struct {
	id    string
	bound bool
}

var requestTenants sync.Map

// WithTenant stores a tenant id on ctx. An empty id still marks the context as bound.
func WithTenant(ctx context.Context, tenantID string) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	return context.WithValue(ctx, tenantCtxKey{}, tenantBinding{id: strings.TrimSpace(tenantID), bound: true})
}

// TenantFromContext returns the tenant id stored on ctx, if any.
func TenantFromContext(ctx context.Context) string {
	if ctx == nil {
		return ""
	}
	if binding, ok := ctx.Value(tenantCtxKey{}).(tenantBinding); ok {
		return binding.id
	}
	return ""
}

func tenantBound(ctx context.Context) bool {
	if ctx == nil {
		return false
	}
	binding, ok := ctx.Value(tenantCtxKey{}).(tenantBinding)
	return ok && binding.bound
}

// BindRequestTenant applies ctx tenant scoping to the current goroutine until the returned function runs.
func BindRequestTenant(ctx context.Context) func() {
	id := goroutineID()
	prev, hadPrev := requestTenants.Load(id)
	if tenantBound(ctx) {
		requestTenants.Store(id, tenantBinding{id: TenantFromContext(ctx), bound: true})
	} else {
		requestTenants.Delete(id)
	}
	return func() {
		if hadPrev {
			requestTenants.Store(id, prev)
			return
		}
		requestTenants.Delete(id)
	}
}

// For returns a store view scoped to the tenant on ctx. The view shares connections with s.
func (s *Store) For(ctx context.Context) *Store {
	if s == nil {
		return nil
	}
	if !tenantBound(ctx) {
		return s
	}
	clone := *s
	clone.tenant = TenantFromContext(ctx)
	clone.tenantBound = true
	return &clone
}

// CurrentTenant returns the active tenant id for this store view.
func (s *Store) CurrentTenant() string {
	if s == nil {
		return ""
	}
	return s.currentTenantID()
}

func (s *Store) currentTenantID() string {
	if s != nil && s.tenantBound {
		return s.tenant
	}
	if id := goroutineID(); id != 0 {
		if raw, ok := requestTenants.Load(id); ok {
			if binding, ok := raw.(tenantBinding); ok && binding.bound {
				return binding.id
			}
		}
	}
	return strings.TrimSpace(os.Getenv(tenantEnv))
}

func goroutineID() uint64 {
	var buf [64]byte
	n := runtime.Stack(buf[:], false)
	fields := strings.Fields(strings.TrimPrefix(string(buf[:n]), "goroutine "))
	if len(fields) == 0 {
		return 0
	}
	id, _ := strconv.ParseUint(fields[0], 10, 64)
	return id
}

func (s *Store) withTenant(query string, args []any) (string, []any) {
	tenant := s.currentTenantID()
	if tenant == "" {
		return query, args
	}
	upper := strings.ToUpper(query)
	if strings.Contains(upper, " WHERE ") {
		query += ` AND tenant_id = ?`
	} else {
		query += ` WHERE tenant_id = ?`
	}
	return query, append(append([]any{}, args...), tenant)
}

func tenantTables() []string {
	return []string{
		"records", "events", "open_members", "decisions_by_proposal", "budget", "reservations",
		"idempotency", "personal", "work_queue", "credentials", "sessions", "model_usage",
		"decision_pins", "proposal_sets", "proposal_set_members", "bulk_previews", "eval_runs",
		"inbound_triggers", "trigger_runs", "case_images", "lineage_edges", "addons", "addon_pins",
		"governance_state", "case_board_messages", "memories", "anti_precedents", "memory_embeddings",
		"memory_recalls", "api_tokens", "review_claims", "oidc_states", "force_overrides",
		"durable_streams", "stream_messages", "stream_producers", "deferred_tool_requests",
		"step_checkpoints", "archive_runs", "hypothesis_ledger", "investigation_findings",
		"investigation_rounds", "investigation_partitions",
		"proveit_runs", "sealed_holdout_access", "release_freezes",
		"business_value_runs", "public_submissions", "challenge_packs",
	}
}
