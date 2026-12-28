package store

func schemaSQL(d Dialect) []string {
	auto := "INTEGER PRIMARY KEY AUTOINCREMENT"
	if d == Postgres {
		auto = "BIGSERIAL PRIMARY KEY"
	}
	return []string{
		`CREATE TABLE IF NOT EXISTS records (
			kind TEXT NOT NULL,
			id TEXT NOT NULL,
			body TEXT NOT NULL,
			PRIMARY KEY (kind, id)
		)`,
		`CREATE TABLE IF NOT EXISTS events (
			seq ` + auto + `,
			at TEXT NOT NULL,
			kind TEXT NOT NULL,
			body TEXT NOT NULL
		)`,
		`CREATE TABLE IF NOT EXISTS open_members (
			domain_id TEXT NOT NULL,
			case_kind TEXT NOT NULL,
			member_id TEXT NOT NULL,
			case_id TEXT NOT NULL,
			PRIMARY KEY (domain_id, case_kind, member_id)
		)`,
		`CREATE TABLE IF NOT EXISTS decisions_by_proposal (
			proposal_id TEXT PRIMARY KEY,
			decision_id TEXT NOT NULL
		)`,
		`CREATE TABLE IF NOT EXISTS budget (
			domain_id TEXT PRIMARY KEY,
			spent_limit DOUBLE PRECISION NOT NULL,
			reserved DOUBLE PRECISION NOT NULL,
			committed DOUBLE PRECISION NOT NULL
		)`,
		`CREATE TABLE IF NOT EXISTS reservations (
			id TEXT PRIMARY KEY,
			domain_id TEXT NOT NULL,
			amount DOUBLE PRECISION NOT NULL,
			status TEXT NOT NULL
		)`,
		`CREATE TABLE IF NOT EXISTS idempotency (
			key TEXT PRIMARY KEY,
			result TEXT NOT NULL
		)`,
		`CREATE TABLE IF NOT EXISTS personal (
			id TEXT PRIMARY KEY,
			payload TEXT,
			removed INTEGER NOT NULL DEFAULT 0
		)`,
		`CREATE TABLE IF NOT EXISTS meta (
			key TEXT PRIMARY KEY,
			value TEXT NOT NULL
		)`,
		`CREATE TABLE IF NOT EXISTS work_queue (
			id TEXT PRIMARY KEY,
			case_id TEXT NOT NULL,
			kind TEXT NOT NULL,
			status TEXT NOT NULL,
			fencing_token TEXT,
			worker_id TEXT,
			lease_until TEXT,
			attempts INTEGER NOT NULL,
			next_attempt_at TEXT,
			created_at TEXT NOT NULL
		)`,
		`CREATE TABLE IF NOT EXISTS schema_migrations (
			version INTEGER PRIMARY KEY,
			applied_at TEXT NOT NULL
		)`,
		`CREATE TABLE IF NOT EXISTS credentials (
			actor_id TEXT PRIMARY KEY,
			token_hash TEXT NOT NULL UNIQUE,
			created_at TEXT NOT NULL
		)`,
		`CREATE TABLE IF NOT EXISTS sessions (
			id TEXT PRIMARY KEY,
			actor_id TEXT NOT NULL,
			token_hash TEXT NOT NULL,
			expires_at TEXT NOT NULL,
			created_at TEXT NOT NULL
		)`,
		`CREATE TABLE IF NOT EXISTS model_usage (
			id TEXT PRIMARY KEY,
			domain_id TEXT NOT NULL,
			role TEXT NOT NULL,
			prompt_tokens INTEGER NOT NULL,
			completion_tokens INTEGER NOT NULL,
			reasoning_tokens INTEGER NOT NULL,
			total_tokens INTEGER NOT NULL,
			cost DOUBLE PRECISION NOT NULL,
			created_at TEXT NOT NULL
		)`,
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
