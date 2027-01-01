package store

import "testing"

func TestWorkClaimSuffixPutsLimitBeforeLock(t *testing.T) {
	if got := workClaimSuffix(Postgres); got != ` LIMIT 1 FOR UPDATE SKIP LOCKED` {
		t.Fatalf("postgres claim suffix = %q", got)
	}
	if got := workClaimSuffix(SQLite); got != ` LIMIT 1` {
		t.Fatalf("sqlite claim suffix = %q", got)
	}
}
