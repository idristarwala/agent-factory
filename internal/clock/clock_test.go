package clock

import (
	"testing"
	"time"
)

func TestFormatIsFixedWidthUTC(t *testing.T) {
	got := Format(time.Date(2026, 1, 2, 3, 4, 5, 6, time.UTC))
	want := "2026-01-02T03:04:05.000000006Z"
	if got != want {
		t.Fatalf("got %q want %q", got, want)
	}
	if len(got) != len(RFC3339FixedNano) {
		t.Fatalf("width %d want %d", len(got), len(RFC3339FixedNano))
	}
}

func TestParseAndCompareVariableWidth(t *testing.T) {
	early := "2026-01-01T00:00:00Z"
	late := "2026-01-01T00:00:00.1Z"
	if !Before(early, late) {
		t.Fatal("parsed comparison should order 00Z before 00.1Z")
	}
	if After(early, late) {
		t.Fatal("early is not after late")
	}
	if Compare(early, late) != -1 {
		t.Fatalf("compare=%d", Compare(early, late))
	}
	norm := Normalize(early)
	if norm != "2026-01-01T00:00:00.000000000Z" {
		t.Fatalf("normalize=%q", norm)
	}
}

func TestFrozenNowISOFixedWidth(t *testing.T) {
	f := NewFrozen()
	if got := f.NowISO(); got != "2026-01-01T00:00:00.000000000Z" {
		t.Fatalf("frozen iso=%q", got)
	}
}
