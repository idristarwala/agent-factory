package store

func schemaSQL(d Dialect) []string {
	body := "TEXT"
	if d == Postgres {
		body = "JSONB"
	}
	return []string{
		`CREATE TABLE IF NOT EXISTS records (
			kind TEXT NOT NULL,
			id TEXT NOT NULL,
			body ` + body + ` NOT NULL,
			tenant_id TEXT NOT NULL DEFAULT '',
			PRIMARY KEY (tenant_id, kind, id)
		)`,
		`CREATE TABLE IF NOT EXISTS events (
			seq INTEGER NOT NULL,
			at TEXT NOT NULL,
			kind TEXT NOT NULL,
			body TEXT NOT NULL,
			tenant_id TEXT NOT NULL DEFAULT '',
			PRIMARY KEY (tenant_id, seq)
		)`,
		`CREATE TABLE IF NOT EXISTS open_members (
			domain_id TEXT NOT NULL,
			case_kind TEXT NOT NULL,
			member_id TEXT NOT NULL,
			case_id TEXT NOT NULL,
			tenant_id TEXT NOT NULL DEFAULT '',
			PRIMARY KEY (tenant_id, domain_id, case_kind, member_id)
		)`,
		`CREATE TABLE IF NOT EXISTS decisions_by_proposal (
			proposal_id TEXT NOT NULL,
			decision_id TEXT NOT NULL,
			tenant_id TEXT NOT NULL DEFAULT '',
			PRIMARY KEY (tenant_id, proposal_id)
		)`,
		`CREATE TABLE IF NOT EXISTS budget (
			domain_id TEXT NOT NULL,
			spent_limit DOUBLE PRECISION NOT NULL,
			reserved DOUBLE PRECISION NOT NULL,
			committed DOUBLE PRECISION NOT NULL,
			tenant_id TEXT NOT NULL DEFAULT '',
			PRIMARY KEY (tenant_id, domain_id)
		)`,
		`CREATE TABLE IF NOT EXISTS reservations (
			id TEXT NOT NULL,
			domain_id TEXT NOT NULL,
			amount DOUBLE PRECISION NOT NULL,
			status TEXT NOT NULL,
			tenant_id TEXT NOT NULL DEFAULT '',
			PRIMARY KEY (tenant_id, id)
		)`,
		`CREATE TABLE IF NOT EXISTS idempotency (
			key TEXT NOT NULL,
			result TEXT NOT NULL,
			tenant_id TEXT NOT NULL DEFAULT '',
			PRIMARY KEY (tenant_id, key)
		)`,
		`CREATE TABLE IF NOT EXISTS personal (
			id TEXT NOT NULL,
			payload TEXT,
			removed INTEGER NOT NULL DEFAULT 0,
			tenant_id TEXT NOT NULL DEFAULT '',
			PRIMARY KEY (tenant_id, id)
		)`,
		`CREATE TABLE IF NOT EXISTS meta (
			key TEXT PRIMARY KEY,
			value TEXT NOT NULL
		)`,
		`CREATE TABLE IF NOT EXISTS work_queue (
			id TEXT NOT NULL,
			case_id TEXT NOT NULL,
			kind TEXT NOT NULL,
			status TEXT NOT NULL,
			fencing_token TEXT,
			worker_id TEXT,
			lease_until TEXT,
			attempts INTEGER NOT NULL,
			next_attempt_at TEXT,
			created_at TEXT NOT NULL,
			tenant_id TEXT NOT NULL DEFAULT '',
			PRIMARY KEY (tenant_id, id)
		)`,
		`CREATE TABLE IF NOT EXISTS schema_migrations (
			version INTEGER PRIMARY KEY,
			applied_at TEXT NOT NULL
		)`,
		`CREATE TABLE IF NOT EXISTS credentials (
			actor_id TEXT NOT NULL,
			token_hash TEXT NOT NULL,
			created_at TEXT NOT NULL,
			tenant_id TEXT NOT NULL DEFAULT '',
			PRIMARY KEY (tenant_id, actor_id)
		)`,
		`CREATE TABLE IF NOT EXISTS sessions (
			id TEXT NOT NULL,
			actor_id TEXT NOT NULL,
			token_hash TEXT NOT NULL,
			expires_at TEXT NOT NULL,
			created_at TEXT NOT NULL,
			tenant_id TEXT NOT NULL DEFAULT '',
			token_id TEXT NOT NULL DEFAULT '',
			scopes TEXT NOT NULL DEFAULT '[]',
			full_authority INTEGER NOT NULL DEFAULT 0,
			PRIMARY KEY (tenant_id, id)
		)`,
		`CREATE TABLE IF NOT EXISTS model_usage (
			id TEXT NOT NULL,
			domain_id TEXT NOT NULL,
			role TEXT NOT NULL,
			prompt_tokens INTEGER NOT NULL,
			completion_tokens INTEGER NOT NULL,
			reasoning_tokens INTEGER NOT NULL,
			total_tokens INTEGER NOT NULL,
			cost DOUBLE PRECISION NOT NULL,
			created_at TEXT NOT NULL,
			tenant_id TEXT NOT NULL DEFAULT '',
			PRIMARY KEY (tenant_id, id)
		)`,
	}
}

func schemaV5SQL() []string {
	return []string{
		`CREATE TABLE IF NOT EXISTS decision_pins (
			id TEXT NOT NULL,
			domain_id TEXT NOT NULL,
			subject_id TEXT NOT NULL,
			field TEXT NOT NULL,
			value TEXT NOT NULL,
			reason TEXT NOT NULL,
			actor_id TEXT NOT NULL,
			created_at TEXT NOT NULL,
			released_at TEXT,
			released_by TEXT,
			active INTEGER NOT NULL DEFAULT 1,
			tenant_id TEXT NOT NULL DEFAULT '',
			PRIMARY KEY (tenant_id, id)
		)`,
		`CREATE UNIQUE INDEX IF NOT EXISTS idx_decision_pins_active
			ON decision_pins (domain_id, subject_id, field) WHERE active = 1`,
		`CREATE INDEX IF NOT EXISTS idx_decision_pins_domain
			ON decision_pins (domain_id, active)`,
		`CREATE TABLE IF NOT EXISTS proposal_sets (
			id TEXT NOT NULL,
			domain_id TEXT NOT NULL,
			title TEXT NOT NULL,
			state TEXT NOT NULL,
			manifest TEXT NOT NULL,
			created_at TEXT NOT NULL,
			decided_at TEXT,
			actor_id TEXT,
			comment TEXT,
			hold_reason TEXT,
			version INTEGER NOT NULL DEFAULT 1,
			tenant_id TEXT NOT NULL DEFAULT '',
			PRIMARY KEY (tenant_id, id)
		)`,
		`CREATE INDEX IF NOT EXISTS idx_proposal_sets_domain
			ON proposal_sets (domain_id, state)`,
		`CREATE TABLE IF NOT EXISTS proposal_set_members (
			set_id TEXT NOT NULL,
			proposal_id TEXT NOT NULL,
			case_id TEXT NOT NULL,
			position INTEGER NOT NULL,
			tenant_id TEXT NOT NULL DEFAULT '',
			PRIMARY KEY (tenant_id, set_id, proposal_id)
		)`,
		`CREATE UNIQUE INDEX IF NOT EXISTS idx_proposal_set_member_proposal
			ON proposal_set_members (proposal_id)`,
		`CREATE TABLE IF NOT EXISTS bulk_previews (
			id TEXT NOT NULL,
			actor_id TEXT NOT NULL,
			content_hash TEXT NOT NULL,
			body TEXT NOT NULL,
			created_at TEXT NOT NULL,
			used INTEGER NOT NULL DEFAULT 0,
			tenant_id TEXT NOT NULL DEFAULT '',
			PRIMARY KEY (tenant_id, id)
		)`,
	}
}

func schemaV6SQL() []string {
	return []string{
		`CREATE TABLE IF NOT EXISTS eval_runs (
			id TEXT NOT NULL,
			domain_id TEXT NOT NULL,
			mode TEXT NOT NULL,
			cases_path TEXT,
			body TEXT NOT NULL,
			created_at TEXT NOT NULL,
			tenant_id TEXT NOT NULL DEFAULT '',
			PRIMARY KEY (tenant_id, id)
		)`,
		`CREATE INDEX IF NOT EXISTS idx_eval_runs_domain
			ON eval_runs (domain_id, created_at)`,
		`CREATE TABLE IF NOT EXISTS inbound_triggers (
			id TEXT NOT NULL,
			domain_id TEXT NOT NULL,
			kind TEXT NOT NULL,
			enabled INTEGER NOT NULL DEFAULT 1,
			spec TEXT NOT NULL,
			secret TEXT,
			last_run_at TEXT,
			next_run_at TEXT,
			created_at TEXT NOT NULL,
			updated_at TEXT NOT NULL,
			tenant_id TEXT NOT NULL DEFAULT '',
			PRIMARY KEY (tenant_id, id)
		)`,
		`CREATE INDEX IF NOT EXISTS idx_inbound_triggers_domain
			ON inbound_triggers (domain_id, kind, enabled)`,
		`CREATE TABLE IF NOT EXISTS trigger_runs (
			id TEXT NOT NULL,
			trigger_id TEXT NOT NULL,
			domain_id TEXT NOT NULL,
			idempotency_key TEXT NOT NULL,
			case_id TEXT,
			status TEXT NOT NULL,
			detail TEXT,
			created_at TEXT NOT NULL,
			tenant_id TEXT NOT NULL DEFAULT '',
			PRIMARY KEY (tenant_id, id)
		)`,
		`CREATE UNIQUE INDEX IF NOT EXISTS idx_trigger_runs_idem
			ON trigger_runs (trigger_id, idempotency_key)`,
		`CREATE INDEX IF NOT EXISTS idx_trigger_runs_domain
			ON trigger_runs (domain_id, created_at)`,
	}
}

func schemaV7SQL() []string {
	return []string{
		`CREATE TABLE IF NOT EXISTS case_images (
			id TEXT NOT NULL,
			case_id TEXT NOT NULL,
			proposal_id TEXT,
			body TEXT NOT NULL,
			created_at TEXT NOT NULL,
			tenant_id TEXT NOT NULL DEFAULT '',
			PRIMARY KEY (tenant_id, id)
		)`,
		`CREATE INDEX IF NOT EXISTS idx_case_images_case
			ON case_images (case_id)`,
		`CREATE TABLE IF NOT EXISTS lineage_edges (
			id TEXT NOT NULL,
			root_case_id TEXT NOT NULL,
			parent_case_id TEXT NOT NULL,
			parent_proposal_id TEXT,
			child_case_id TEXT NOT NULL,
			link_id TEXT NOT NULL,
			from_domain_id TEXT NOT NULL,
			to_domain_id TEXT NOT NULL,
			hop_depth INTEGER NOT NULL,
			trigger TEXT NOT NULL,
			shadow INTEGER NOT NULL DEFAULT 0,
			created_at TEXT NOT NULL,
			tenant_id TEXT NOT NULL DEFAULT '',
			PRIMARY KEY (tenant_id, id)
		)`,
		`CREATE UNIQUE INDEX IF NOT EXISTS idx_lineage_parent_link
			ON lineage_edges (parent_case_id, link_id)`,
		`CREATE INDEX IF NOT EXISTS idx_lineage_root
			ON lineage_edges (root_case_id, hop_depth)`,
		`CREATE INDEX IF NOT EXISTS idx_lineage_child
			ON lineage_edges (child_case_id)`,
		`CREATE TABLE IF NOT EXISTS addons (
			id TEXT NOT NULL,
			name TEXT NOT NULL,
			version TEXT NOT NULL,
			checksum TEXT NOT NULL,
			body TEXT NOT NULL,
			reviewed INTEGER NOT NULL DEFAULT 0,
			created_at TEXT NOT NULL,
			tenant_id TEXT NOT NULL DEFAULT '',
			PRIMARY KEY (tenant_id, id)
		)`,
		`CREATE UNIQUE INDEX IF NOT EXISTS idx_addons_name_version
			ON addons (name, version)`,
		`CREATE TABLE IF NOT EXISTS addon_pins (
			id TEXT NOT NULL,
			domain_id TEXT NOT NULL,
			addon_name TEXT NOT NULL,
			version TEXT NOT NULL,
			pinned_by TEXT,
			pinned_at TEXT NOT NULL,
			tenant_id TEXT NOT NULL DEFAULT '',
			PRIMARY KEY (tenant_id, id)
		)`,
		`CREATE UNIQUE INDEX IF NOT EXISTS idx_addon_pins_domain_name
			ON addon_pins (domain_id, addon_name)`,
	}
}

func schemaV9SQL() []string {
	return []string{
		`CREATE TABLE IF NOT EXISTS case_board_messages (
			id TEXT NOT NULL,
			case_id TEXT NOT NULL,
			seq INTEGER NOT NULL,
			author_id TEXT NOT NULL,
			author_role TEXT NOT NULL,
			mentions TEXT NOT NULL,
			evidence_refs TEXT NOT NULL,
			kind TEXT NOT NULL,
			body TEXT NOT NULL,
			token_usage TEXT NOT NULL,
			created_at TEXT NOT NULL,
			tenant_id TEXT NOT NULL DEFAULT '',
			PRIMARY KEY (tenant_id, id)
		)`,
		`CREATE UNIQUE INDEX IF NOT EXISTS idx_case_board_case_seq
			ON case_board_messages (case_id, seq)`,
		`CREATE INDEX IF NOT EXISTS idx_case_board_case
			ON case_board_messages (case_id)`,
	}
}

func schemaV10SQL() []string {
	return []string{
		`CREATE TABLE IF NOT EXISTS memories (
			id TEXT NOT NULL,
			domain_id TEXT NOT NULL,
			path TEXT NOT NULL,
			kind TEXT NOT NULL,
			body TEXT NOT NULL,
			trust_tier TEXT NOT NULL,
			source_case_id TEXT,
			evidence_hash TEXT,
			created_by TEXT,
			created_at TEXT NOT NULL,
			updated_at TEXT NOT NULL,
			quarantined INTEGER NOT NULL DEFAULT 0,
			archived INTEGER NOT NULL DEFAULT 0,
			recalled_count INTEGER NOT NULL DEFAULT 0,
			cited_count INTEGER NOT NULL DEFAULT 0,
			helpful_count INTEGER NOT NULL DEFAULT 0,
			harmful_count INTEGER NOT NULL DEFAULT 0,
			utility_score DOUBLE PRECISION NOT NULL DEFAULT 0,
			configuration_id TEXT,
			policy_altering INTEGER NOT NULL DEFAULT 0,
			recommended_answer TEXT,
			tenant_id TEXT NOT NULL DEFAULT '',
			PRIMARY KEY (tenant_id, id)
		)`,
		`CREATE UNIQUE INDEX IF NOT EXISTS idx_memories_domain_path
			ON memories (domain_id, path)`,
		`CREATE INDEX IF NOT EXISTS idx_memories_domain_kind
			ON memories (domain_id, kind, quarantined, archived)`,
		`CREATE TABLE IF NOT EXISTS anti_precedents (
			id TEXT NOT NULL,
			domain_id TEXT NOT NULL,
			case_id TEXT NOT NULL,
			proposal_id TEXT,
			rejected_value TEXT NOT NULL,
			rationale TEXT NOT NULL,
			actor_id TEXT,
			created_at TEXT NOT NULL,
			evidence_hash TEXT,
			tenant_id TEXT NOT NULL DEFAULT '',
			PRIMARY KEY (tenant_id, id)
		)`,
		`CREATE INDEX IF NOT EXISTS idx_anti_precedents_domain
			ON anti_precedents (domain_id, case_id)`,
		`CREATE TABLE IF NOT EXISTS memory_embeddings (
			id TEXT NOT NULL,
			domain_id TEXT NOT NULL,
			configuration_id TEXT,
			vector TEXT NOT NULL,
			created_at TEXT NOT NULL,
			tenant_id TEXT NOT NULL DEFAULT '',
			PRIMARY KEY (tenant_id, id)
		)`,
		`CREATE INDEX IF NOT EXISTS idx_memory_embeddings_domain
			ON memory_embeddings (domain_id)`,
		`CREATE TABLE IF NOT EXISTS memory_recalls (
			id TEXT NOT NULL,
			domain_id TEXT NOT NULL,
			case_id TEXT NOT NULL,
			memory_id TEXT NOT NULL,
			source TEXT NOT NULL,
			created_at TEXT NOT NULL,
			tenant_id TEXT NOT NULL DEFAULT '',
			PRIMARY KEY (tenant_id, id)
		)`,
		`CREATE INDEX IF NOT EXISTS idx_memory_recalls_case
			ON memory_recalls (case_id, memory_id)`,
		`CREATE INDEX IF NOT EXISTS idx_memory_recalls_memory
			ON memory_recalls (memory_id)`,
	}
}

func schemaV11SQL() []string {
	return []string{
		`CREATE TABLE IF NOT EXISTS api_tokens (
			id TEXT NOT NULL,
			actor_id TEXT NOT NULL,
			name TEXT NOT NULL,
			token_hash TEXT NOT NULL,
			scopes TEXT NOT NULL,
			expires_at TEXT,
			revoked_at TEXT,
			created_at TEXT NOT NULL,
			last_used_at TEXT,
			tenant_id TEXT NOT NULL DEFAULT '',
			PRIMARY KEY (tenant_id, id)
		)`,
		`CREATE INDEX IF NOT EXISTS idx_api_tokens_actor
			ON api_tokens (actor_id, revoked_at)`,
		`CREATE TABLE IF NOT EXISTS review_claims (
			case_id TEXT NOT NULL,
			claimed_by TEXT NOT NULL,
			claimed_until TEXT NOT NULL,
			claimed_at TEXT NOT NULL,
			session_id TEXT,
			renewed_at TEXT,
			tenant_id TEXT NOT NULL DEFAULT '',
			PRIMARY KEY (tenant_id, case_id)
		)`,
		`CREATE INDEX IF NOT EXISTS idx_review_claims_actor
			ON review_claims (claimed_by, claimed_until)`,
		`CREATE TABLE IF NOT EXISTS oidc_states (
			id TEXT NOT NULL,
			nonce TEXT NOT NULL,
			code_verifier TEXT NOT NULL,
			created_at TEXT NOT NULL,
			expires_at TEXT NOT NULL,
			tenant_id TEXT NOT NULL DEFAULT '',
			PRIMARY KEY (tenant_id, id)
		)`,
		`CREATE TABLE IF NOT EXISTS force_overrides (
			id TEXT NOT NULL,
			kind TEXT NOT NULL,
			subject_id TEXT NOT NULL,
			domain_id TEXT NOT NULL,
			actor_id TEXT NOT NULL,
			session_id TEXT,
			signature TEXT NOT NULL,
			reason TEXT NOT NULL,
			payload TEXT NOT NULL,
			status TEXT NOT NULL,
			second_actor_id TEXT,
			second_session_id TEXT,
			second_signature TEXT,
			created_at TEXT NOT NULL,
			settled_at TEXT,
			tenant_id TEXT NOT NULL DEFAULT '',
			PRIMARY KEY (tenant_id, id)
		)`,
		`CREATE INDEX IF NOT EXISTS idx_force_overrides_subject
			ON force_overrides (kind, subject_id, status)`,
	}
}

func schemaV12SQL() []string {
	return []string{
		`CREATE TABLE IF NOT EXISTS durable_streams (
			id TEXT NOT NULL,
			content_type TEXT NOT NULL,
			closed INTEGER NOT NULL DEFAULT 0,
			next_seq INTEGER NOT NULL DEFAULT 1,
			created_at TEXT NOT NULL,
			closed_at TEXT,
			tenant_id TEXT NOT NULL DEFAULT '',
			pruned_through BIGINT NOT NULL DEFAULT 0,
			PRIMARY KEY (tenant_id, id)
		)`,
		`CREATE TABLE IF NOT EXISTS stream_messages (
			stream_id TEXT NOT NULL,
			seq INTEGER NOT NULL,
			offset_token TEXT NOT NULL,
			body TEXT NOT NULL,
			created_at TEXT NOT NULL,
			producer_id TEXT,
			producer_epoch INTEGER,
			producer_seq INTEGER,
			tenant_id TEXT NOT NULL DEFAULT '',
			message_id TEXT NOT NULL DEFAULT '',
			board_seq INTEGER NOT NULL DEFAULT 0,
			PRIMARY KEY (tenant_id, stream_id, seq)
		)`,
		`CREATE UNIQUE INDEX IF NOT EXISTS idx_stream_messages_offset
			ON stream_messages (stream_id, offset_token)`,
		`CREATE INDEX IF NOT EXISTS idx_stream_messages_stream
			ON stream_messages (stream_id, seq)`,
		`CREATE TABLE IF NOT EXISTS stream_producers (
			stream_id TEXT NOT NULL,
			producer_id TEXT NOT NULL,
			epoch INTEGER NOT NULL,
			last_seq INTEGER NOT NULL,
			last_offset TEXT,
			closed INTEGER NOT NULL DEFAULT 0,
			tenant_id TEXT NOT NULL DEFAULT '',
			PRIMARY KEY (tenant_id, stream_id, producer_id)
		)`,
		`CREATE TABLE IF NOT EXISTS deferred_tool_requests (
			id TEXT NOT NULL,
			case_id TEXT NOT NULL,
			run_id TEXT NOT NULL,
			turn INTEGER NOT NULL,
			tool_name TEXT NOT NULL,
			tool_call_id TEXT,
			kind TEXT NOT NULL,
			status TEXT NOT NULL,
			request TEXT NOT NULL,
			result TEXT,
			created_at TEXT NOT NULL,
			resolved_at TEXT,
			resolved_by TEXT,
			tenant_id TEXT NOT NULL DEFAULT '',
			PRIMARY KEY (tenant_id, id)
		)`,
		`CREATE INDEX IF NOT EXISTS idx_deferred_tool_case
			ON deferred_tool_requests (case_id, status)`,
		`CREATE INDEX IF NOT EXISTS idx_deferred_tool_status
			ON deferred_tool_requests (status, created_at)`,
		`CREATE TABLE IF NOT EXISTS step_checkpoints (
			id TEXT NOT NULL,
			case_id TEXT NOT NULL,
			run_id TEXT NOT NULL,
			turn_index INTEGER NOT NULL,
			step INTEGER NOT NULL,
			kind TEXT NOT NULL,
			status TEXT NOT NULL,
			payload TEXT NOT NULL,
			created_at TEXT NOT NULL,
			tenant_id TEXT NOT NULL DEFAULT '',
			PRIMARY KEY (tenant_id, id)
		)`,
		`CREATE UNIQUE INDEX IF NOT EXISTS idx_step_checkpoints_unique
			ON step_checkpoints (case_id, run_id, turn_index, step, kind)`,
		`CREATE INDEX IF NOT EXISTS idx_step_checkpoints_case
			ON step_checkpoints (case_id, run_id, turn_index, step)`,
	}
}

func schemaV13SQL() []string {
	return []string{
		`CREATE TABLE IF NOT EXISTS encryption_keys (
			id TEXT PRIMARY KEY,
			wrapped_dek TEXT NOT NULL,
			kek_id TEXT NOT NULL,
			created_at TEXT NOT NULL,
			retired_at TEXT
		)`,
		`CREATE TABLE IF NOT EXISTS archive_runs (
			id TEXT NOT NULL,
			kind TEXT NOT NULL,
			destination TEXT NOT NULL,
			row_count INTEGER NOT NULL,
			created_at TEXT NOT NULL,
			tenant_id TEXT NOT NULL DEFAULT '',
			PRIMARY KEY (tenant_id, id)
		)`,
		`CREATE INDEX IF NOT EXISTS idx_archive_runs_kind
			ON archive_runs (kind, created_at)`,
		`CREATE INDEX IF NOT EXISTS idx_events_at ON events (at)`,
		`CREATE INDEX IF NOT EXISTS idx_sessions_expires ON sessions (expires_at)`,
		`CREATE INDEX IF NOT EXISTS idx_work_queue_status_created ON work_queue (status, created_at)`,
	}
}

func schemaV13DownSQL() []string {
	return []string{
		`DROP INDEX IF EXISTS idx_records_hot_created`,
		`DROP INDEX IF EXISTS idx_records_hot_case`,
		`DROP INDEX IF EXISTS idx_records_hot_state`,
		`DROP INDEX IF EXISTS idx_records_hot_domain`,
		`DROP INDEX IF EXISTS idx_records_tenant`,
		`DROP INDEX IF EXISTS idx_events_tenant`,
		`DROP INDEX IF EXISTS idx_work_queue_tenant`,
		`DROP INDEX IF EXISTS idx_work_queue_status_created`,
		`DROP INDEX IF EXISTS idx_sessions_expires`,
		`DROP INDEX IF EXISTS idx_events_at`,
		`DROP INDEX IF EXISTS idx_idempotency_created`,
		`DROP INDEX IF EXISTS idx_archive_runs_kind`,
		`DROP TABLE IF EXISTS archive_runs`,
		`DROP TABLE IF EXISTS encryption_keys`,
	}
}

func schemaV12DownSQL() []string {
	return []string{
		`DROP INDEX IF EXISTS idx_step_checkpoints_case`,
		`DROP INDEX IF EXISTS idx_step_checkpoints_unique`,
		`DROP TABLE IF EXISTS step_checkpoints`,
		`DROP INDEX IF EXISTS idx_deferred_tool_status`,
		`DROP INDEX IF EXISTS idx_deferred_tool_case`,
		`DROP TABLE IF EXISTS deferred_tool_requests`,
		`DROP TABLE IF EXISTS stream_producers`,
		`DROP INDEX IF EXISTS idx_stream_messages_stream`,
		`DROP INDEX IF EXISTS idx_stream_messages_offset`,
		`DROP TABLE IF EXISTS stream_messages`,
		`DROP TABLE IF EXISTS durable_streams`,
	}
}

func schemaV11DownSQL() []string {
	return []string{
		`DROP INDEX IF EXISTS idx_force_overrides_subject`,
		`DROP TABLE IF EXISTS force_overrides`,
		`DROP TABLE IF EXISTS oidc_states`,
		`DROP INDEX IF EXISTS idx_review_claims_actor`,
		`DROP TABLE IF EXISTS review_claims`,
		`DROP INDEX IF EXISTS idx_api_tokens_actor`,
		`DROP TABLE IF EXISTS api_tokens`,
	}
}

func schemaV10DownSQL() []string {
	return []string{
		`DROP INDEX IF EXISTS idx_memory_recalls_memory`,
		`DROP INDEX IF EXISTS idx_memory_recalls_case`,
		`DROP TABLE IF EXISTS memory_recalls`,
		`DROP INDEX IF EXISTS idx_memory_embeddings_domain`,
		`DROP TABLE IF EXISTS memory_embeddings`,
		`DROP INDEX IF EXISTS idx_anti_precedents_domain`,
		`DROP TABLE IF EXISTS anti_precedents`,
		`DROP INDEX IF EXISTS idx_memories_domain_kind`,
		`DROP INDEX IF EXISTS idx_memories_domain_path`,
		`DROP TABLE IF EXISTS memories`,
	}
}

func schemaV9DownSQL() []string {
	return []string{
		`DROP INDEX IF EXISTS idx_case_board_case`,
		`DROP INDEX IF EXISTS idx_case_board_case_seq`,
		`DROP TABLE IF EXISTS case_board_messages`,
	}
}

func schemaV7DownSQL() []string {
	return []string{
		`DROP INDEX IF EXISTS idx_addon_pins_domain_name`,
		`DROP TABLE IF EXISTS addon_pins`,
		`DROP INDEX IF EXISTS idx_addons_name_version`,
		`DROP TABLE IF EXISTS addons`,
		`DROP INDEX IF EXISTS idx_lineage_child`,
		`DROP INDEX IF EXISTS idx_lineage_root`,
		`DROP INDEX IF EXISTS idx_lineage_parent_link`,
		`DROP TABLE IF EXISTS lineage_edges`,
		`DROP INDEX IF EXISTS idx_case_images_case`,
		`DROP TABLE IF EXISTS case_images`,
	}
}

func schemaV6DownSQL() []string {
	return []string{
		`DROP INDEX IF EXISTS idx_trigger_runs_domain`,
		`DROP INDEX IF EXISTS idx_trigger_runs_idem`,
		`DROP TABLE IF EXISTS trigger_runs`,
		`DROP INDEX IF EXISTS idx_inbound_triggers_domain`,
		`DROP TABLE IF EXISTS inbound_triggers`,
		`DROP INDEX IF EXISTS idx_eval_runs_domain`,
		`DROP TABLE IF EXISTS eval_runs`,
	}
}

func schemaV5DownSQL() []string {
	return []string{
		`DROP TABLE IF EXISTS bulk_previews`,
		`DROP TABLE IF EXISTS proposal_set_members`,
		`DROP TABLE IF EXISTS proposal_sets`,
		`DROP INDEX IF EXISTS idx_decision_pins_domain`,
		`DROP INDEX IF EXISTS idx_decision_pins_active`,
		`DROP TABLE IF EXISTS decision_pins`,
	}
}

func indexSQL(d Dialect) []string {
	jsonText := func(field string) string {
		if d == Postgres {
			return `((body::jsonb)->>'` + field + `')`
		}
		return `json_extract(body, '$.` + field + `')`
	}
	return []string{
		`CREATE INDEX IF NOT EXISTS idx_records_kind_id ON records (kind, id)`,
		`CREATE INDEX IF NOT EXISTS idx_records_kind_proposal ON records (kind, ` + jsonText("proposal_id") + `)`,
		`CREATE INDEX IF NOT EXISTS idx_records_kind_case ON records (kind, ` + jsonText("case_id") + `)`,
		`CREATE INDEX IF NOT EXISTS idx_records_kind_domain ON records (kind, ` + jsonText("domain_id") + `)`,
		`CREATE INDEX IF NOT EXISTS idx_records_kind_action ON records (kind, ` + jsonText("action_id") + `)`,
		`CREATE INDEX IF NOT EXISTS idx_records_kind_state ON records (kind, ` + jsonText("state") + `)`,
		`CREATE INDEX IF NOT EXISTS idx_events_kind ON events (kind, seq)`,
		`CREATE INDEX IF NOT EXISTS idx_work_queue_claim ON work_queue (status, next_attempt_at, lease_until, created_at, id)`,
		`CREATE INDEX IF NOT EXISTS idx_work_queue_case ON work_queue (case_id, status)`,
		`CREATE INDEX IF NOT EXISTS idx_model_usage_domain ON model_usage (domain_id, created_at)`,
		`CREATE INDEX IF NOT EXISTS idx_reservations_domain ON reservations (domain_id, status)`,
	}
}
