package ids_test

import (
	"strings"
	"testing"

	"github.com/idristarwala/agent-factory/internal/ids"
)

func TestNewUsesPrefixAndHex(t *testing.T) {
	got := ids.New("case")
	if !strings.HasPrefix(got, "case_") {
		t.Fatalf("id=%s", got)
	}
	if ids.New("case") == got {
		t.Fatal("ids should be unique")
	}
}
