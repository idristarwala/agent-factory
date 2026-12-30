package store

import (
	"context"
	"os"
	"strings"
)

const tenantEnv = "AGENT_FACTORY_TENANT_ID"

type tenantCtxKey struct{}

type tenantBinding struct {
	id    string
	bound bool
}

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

// BindRequestTenant is retained for call-site compatibility. Tenant isolation now
// comes from Store.For(ctx) and Factory.WithTenant, not goroutine identity.
func BindRequestTenant(ctx context.Context) func() {
	_ = ctx
	return func() {}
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
	return strings.TrimSpace(os.Getenv(tenantEnv))
}

func (s *Store) withTenant(query string, args []any) (string, []any) {
	tenant := s.currentTenantID()
	insertAt := tenantClauseIndex(query)
	head, tail := query[:insertAt], query[insertAt:]
	if strings.Contains(strings.ToUpper(head), " WHERE ") {
		query = head + ` AND COALESCE(tenant_id, '') = ?` + tail
	} else {
		query = head + ` WHERE COALESCE(tenant_id, '') = ?` + tail
	}
	return query, append(append([]any{}, args...), tenant)
}

func tenantClauseIndex(query string) int {
	upper := strings.ToUpper(query)
	cut := len(query)
	for _, kw := range []string{" GROUP BY ", " HAVING ", " ORDER BY ", " LIMIT ", " OFFSET ", " UNION ", " FOR UPDATE"} {
		if i := strings.Index(upper, kw); i >= 0 && i < cut {
			cut = i
		}
	}
	return cut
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
		"done_evaluations", "replication_gates", "evaluator_locks",
		"triage_runs", "intake_records",
		"tool_trust_records", "tool_tier_changes", "critic_reviews",
		"wiki_sources", "wiki_pages", "wiki_lint_results",
		"connector_secrets", "observation_archive", "model_facts",
	}
}
