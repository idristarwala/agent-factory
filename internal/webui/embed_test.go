package webui

import (
	"strings"
	"testing"
)

func TestFSIncludesIndex(t *testing.T) {
	fsys, err := FS()
	if err != nil {
		t.Fatal(err)
	}
	raw, err := fsys.Open("index.html")
	if err != nil {
		t.Fatal(err)
	}
	raw.Close()
}

func TestReadyMatchesPlaceholderMarker(t *testing.T) {
	raw, err := dist.ReadFile("dist/index.html")
	if err != nil {
		t.Fatal(err)
	}
	placeholder := strings.Contains(string(raw), "UI_PLACEHOLDER")
	if Ready() == placeholder {
		t.Fatalf("Ready()=%v placeholder=%v", Ready(), placeholder)
	}
}
