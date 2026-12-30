package engine_test

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/idristarwala/agent-factory/internal/auth"
	"github.com/idristarwala/agent-factory/internal/clock"
	"github.com/idristarwala/agent-factory/internal/engine"
	"github.com/idristarwala/agent-factory/internal/model"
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
		t.Setenv("AGENT_FACTORY_TENANT_ID", fmt.Sprintf("bootstrap-restart-%d", os.Getpid()))
		runBootstrapRestartSuite(t, dsn)
	})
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
