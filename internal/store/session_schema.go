package store

func (s *Store) applySchemaV27() error {
	for _, column := range []struct {
		name string
		ddl  string
	}{
		{"token_id", `ALTER TABLE sessions ADD COLUMN token_id TEXT NOT NULL DEFAULT ''`},
		{"scopes", `ALTER TABLE sessions ADD COLUMN scopes TEXT NOT NULL DEFAULT '[]'`},
		{"full_authority", `ALTER TABLE sessions ADD COLUMN full_authority INTEGER NOT NULL DEFAULT 0`},
	} {
		has, err := s.hasColumn("sessions", column.name)
		if err != nil {
			return err
		}
		if has {
			continue
		}
		if err := s.execAll([]string{column.ddl}); err != nil {
			return err
		}
	}
	// Sessions minted before this version have no token binding. Drop them so
	// the next request signs in again instead of inheriting full authority.
	return s.execAll([]string{`DELETE FROM sessions`})
}

func (s *Store) MigrateDownV27() error {
	for _, column := range []string{"full_authority", "scopes", "token_id"} {
		has, err := s.hasColumn("sessions", column)
		if err != nil {
			return err
		}
		if !has {
			continue
		}
		if err := s.execAll([]string{`ALTER TABLE sessions DROP COLUMN ` + column}); err != nil {
			return err
		}
	}
	return nil
}
