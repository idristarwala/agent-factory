package main

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"
)

func TestDatabaseAddressNeverBecomesAFolder(t *testing.T) {
	for _, command := range [][]string{
		{"serve", "--no-workers", "--addr", "127.0.0.1:0"}, {"generality"}, {"learning-curve"}, {"status"},
	} {
		t.Run(command[0], func(t *testing.T) {
			dir := t.TempDir()
			t.Chdir(dir)
			// Nothing listens on port 1, so every command stops at the connection.
			t.Setenv("DATABASE_URL", "postgres://user:hunter2@127.0.0.1:1/agentfactory?connect_timeout=1")
			var stdout, stderr bytes.Buffer
			if code := run(command, &stdout, &stderr); code == 0 {
				t.Fatalf("connected to nothing: %s", stdout.String())
			}
			left, err := os.ReadDir(dir)
			if err != nil {
				t.Fatal(err)
			}
			if len(left) != 0 {
				t.Fatalf("left %s in the working directory", left[0].Name())
			}
		})
	}
}

func TestEnsureDatabaseDir(t *testing.T) {
	t.Chdir(t.TempDir())
	for dsn, want := range map[string]string{
		"plain/a.db":                "plain",
		"sqlite:prefixed/deep/a.db": "prefixed/deep",
		"query/a.db?_pragma=x(1/2)": "query",
	} {
		if err := ensureDatabaseDir(dsn); err != nil {
			t.Fatal(err)
		}
		if info, err := os.Stat(filepath.FromSlash(want)); err != nil || !info.IsDir() {
			t.Errorf("%s did not create %s: %v", dsn, want, err)
		}
	}
	for _, dsn := range []string{
		"postgres://user:pw@host:5432/db", "postgresql://user:pw@host/db", "sqlite://x/y.db",
		"file:uri/a.db", ":memory:", "sqlite::memory:", "",
	} {
		if err := ensureDatabaseDir(dsn); err != nil {
			t.Errorf("%q: %v", dsn, err)
		}
	}
	entries, err := os.ReadDir(".")
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 3 {
		t.Fatalf("unexpected folders: %v", entries)
	}
}
