package confine_test

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/idristarwala/agent-factory/internal/confine"
	"github.com/idristarwala/agent-factory/internal/errs"
)

func TestPathRequiresRootAndBlocksEscape(t *testing.T) {
	if _, err := confine.Path("", "/tmp/domain"); err == nil {
		t.Fatal("unset root must refuse host paths")
	}
	root := t.TempDir()
	inside := filepath.Join(root, "domain")
	if err := os.Mkdir(inside, 0o755); err != nil {
		t.Fatal(err)
	}
	got, err := confine.Path(root, inside)
	if err != nil || got == "" {
		t.Fatalf("inside path: %s %v", got, err)
	}
	_, err = confine.Path(root, filepath.Join(root, "..", "outside"))
	if err == nil {
		t.Fatal("expected escape refusal")
	}
	if _, ok := err.(*errs.Forbidden); !ok {
		t.Fatalf("escape should be typed forbidden, got %T %v", err, err)
	}
}
