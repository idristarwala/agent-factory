package runtime

import (
	"strings"
	"testing"
	"unicode/utf8"
)

func TestPruneStripsANSIAndCRLFRedraw(t *testing.T) {
	in := "\x1b[31mred\x1b[0m\nprogress 1%\rprogress 100%\nkeep\n"
	got, _ := PruneToolOutput("shell", in, 0)
	if strings.Contains(got, "\x1b") || strings.Contains(got, "progress 1%") {
		t.Fatalf("noise survived: %q", got)
	}
	if !strings.Contains(got, "progress 100%") || !strings.Contains(got, "keep") {
		t.Fatalf("final redraw lost: %q", got)
	}
}

func TestPruneHeadTailAndExemptKeys(t *testing.T) {
	var b strings.Builder
	b.WriteString("HEADLINE start\n")
	for i := 0; i < 80; i++ {
		b.WriteString("unique-middle-line-")
		b.WriteByte(byte('a' + i%26))
		b.WriteString(strings.Repeat("x", 8))
		b.WriteByte('\n')
	}
	b.WriteString("TRAILER error lives here\n")
	body := b.String()
	got, stats := PruneToolOutput("fetch", body, 200)
	if stats.After >= stats.Before {
		t.Fatalf("expected savings %#v", stats)
	}
	if !strings.Contains(got, "HEADLINE") || !strings.Contains(got, "TRAILER") || !strings.Contains(got, "omitted middle") {
		t.Fatalf("head/tail missing: %q", got)
	}
	raw := `{"error":"disk full","path":"/tmp/a","diagnostics":["e1"],"blob":"` + strings.Repeat("x", 50) + `"}`
	kept, _ := PruneToolOutput("fetch", raw, 0)
	if !strings.Contains(kept, "disk full") || !strings.Contains(kept, "/tmp/a") {
		t.Fatalf("exempt keys lost: %s", kept)
	}
}

func TestPruneLeavesExactReadToolsAndUnicode(t *testing.T) {
	in := "\x1b[31mcafé 世界\x1b[0m"
	got, _ := PruneToolOutput("read_artifact", in, 10)
	if got != in {
		t.Fatal("exact-read tools must stay unpruned")
	}
	cleaned, _ := PruneToolOutput("fetch", in, 0)
	if !utf8.ValidString(cleaned) || !strings.Contains(cleaned, "café 世界") {
		t.Fatalf("unicode damaged: %q", cleaned)
	}
	again, _ := PruneToolOutput("fetch", cleaned, 0)
	if again != cleaned {
		t.Fatal("prune should be idempotent")
	}
}

func TestPrunePreservesCRLFWhenNoBareCR(t *testing.T) {
	in := "alpha\r\nbeta\r\n"
	got, _ := PruneToolOutput("fetch", in, 0)
	if !strings.Contains(got, "alpha") || !strings.Contains(got, "beta") {
		t.Fatalf("%q", got)
	}
}
