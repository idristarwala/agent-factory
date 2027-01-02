package claims

func workClaimSuffix() string { return " LIMIT 1 FOR UPDATE SKIP LOCKED" }

func bad() (string, string) {
	query := `SELECT id FROM work_queue WHERE status = 'ready' ORDER BY id LIMIT 1` // want `claims work without workClaimSuffix`
	return query, "leased"
}

func good() (string, string) {
	query := `SELECT id FROM work_queue WHERE status = 'ready' ORDER BY id` + workClaimSuffix()
	return query, "leased"
}

func onlyCounts() string { return `SELECT COUNT(*) FROM work_queue WHERE status = 'ready'` }
