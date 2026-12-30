package engine_test

import (
	"database/sql"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/idristarwala/agent-factory/internal/auth"
	"github.com/idristarwala/agent-factory/internal/clock"
	"github.com/idristarwala/agent-factory/internal/engine"
	"github.com/idristarwala/agent-factory/internal/model"
	_ "github.com/jackc/pgx/v5/stdlib"
)

func TestBootstrapTokenSurvivesRepeatedRestartsWithTwoOwners(t *testing.T) {
	t.Run("sqlite", func(t *testing.T) {
		runBootstrapRestartSuite(t, filepath.Join(t.TempDir(), "bootstrap-restart.db"))
	})
	dsn := strings.TrimSpace(os.Getenv("DATABASE_URL"))
	if dsn == "" {
		t.Run("postgres", func(t *testing.T) {
			t.Skip("DATABASE_URL is not set")
		})
		return
	}
	t.Run("postgres", func(t *testing.T) {
		runBootstrapRestartSuite(t, isolatedPostgresDSN(t, dsn))
	})
}

func isolatedPostgresDSN(t *testing.T, base string) string {
	t.Helper()
	parsed, err := url.Parse(base)
	if err != nil {
		t.Fatal(err)
	}
	admin, err := sql.Open("pgx", base)
	if err != nil {
		t.Fatal(err)
	}
	defer admin.Close()
	name := fmt.Sprintf("bootstrap_restart_%d", time.Now().UnixNano())
	if _, err := admin.Exec(`CREATE DATABASE ` + name); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		drop, err := sql.Open("pgx", base)
		if err != nil {
			return
		}
		defer drop.Close()
		_, _ = drop.Exec(`SELECT pg_terminate_backend(pid) FROM pg_stat_activity WHERE datname = $1 AND pid <> pg_backend_pid()`, name)
		_, _ = drop.Exec(`DROP DATABASE IF EXISTS ` + name)
	})
	parsed.Path = "/" + name
	return parsed.String()
}

func runBootstrapRestartSuite(t *testing.T, dsn string) {
	t.Helper()
	token := "fixed-bootstrap-token-two-owners"
	t.Setenv(auth.BootstrapEnv, token)

	f := openBootstrapFactory(t, dsn)
	got, issued, err := f.BootstrapAuth()
	if err != nil {
		t.Fatal(err)
	}
	if issued || got != token {
		t.Fatalf("issued=%v token=%q", issued, got)
	}
	first, err := f.AuthenticateToken(token)
	if err != nil {
		t.Fatal(err)
	}
	if first.ID == "" {
		t.Fatal("bootstrap token has no owner")
	}
	secondID := "owner-2"
	if first.ID == secondID {
		secondID = "owner-3"
	}
	if err := f.RegisterPerson(model.Person{ID: secondID, Name: "Second Owner", Authorities: []string{"owner"}}); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}

	const restarts = 20
	for i := 0; i < restarts; i++ {
		restarted := openBootstrapFactory(t, dsn)
		got, issued, err := restarted.BootstrapAuth()
		if err != nil {
			_ = restarted.Close()
			t.Fatalf("restart %d: %v", i+1, err)
		}
		if issued || got != token {
			_ = restarted.Close()
			t.Fatalf("restart %d issued=%v token=%q", i+1, issued, got)
		}
		person, err := restarted.AuthenticateToken(token)
		if err != nil {
			_ = restarted.Close()
			t.Fatalf("restart %d authenticate: %v", i+1, err)
		}
		if person.ID != first.ID {
			_ = restarted.Close()
			t.Fatalf("restart %d token owner=%s want %s", i+1, person.ID, first.ID)
		}
		if err := restarted.Close(); err != nil {
			t.Fatalf("restart %d close: %v", i+1, err)
		}
	}
}

func openBootstrapFactory(t *testing.T, dsn string) *engine.Factory {
	t.Helper()
	f, err := engine.Open(dsn, offline(), clock.NewFrozen())
	if err != nil {
		t.Fatal(err)
	}
	return f
}
