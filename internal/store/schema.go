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
	}
}
