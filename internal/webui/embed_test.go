package webui

import (
	"io/fs"
	"strings"
	"testing"
)

func TestFSIncludesPlaceholderOrIndex(t *testing.T) {
	fsys, err := FS()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := fs.Stat(fsys, "index.html"); err == nil {
		return
	}
	raw, err := fs.ReadFile(fsys, "placeholder.html")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(raw), "UI_PLACEHOLDER") {
		t.Fatal("placeholder.html is missing the UI_PLACEHOLDER marker")
	}
}

func TestReadyRequiresBuiltIndexAndAssets(t *testing.T) {
	raw, err := dist.ReadFile("dist/index.html")
	if err != nil {
		if Ready() {
			t.Fatal("Ready() is true without a built index.html")
		}
		return
	}
	placeholder := strings.Contains(string(raw), "UI_PLACEHOLDER")
	if Ready() == placeholder {
		t.Fatalf("Ready()=%v placeholder=%v", Ready(), placeholder)
	}
	if Ready() && strings.Contains(string(raw), "/assets/") {
		entries, err := fs.ReadDir(dist, "dist/assets")
		if err != nil || len(entries) == 0 {
			t.Fatal("Ready() is true but hashed assets are missing")
		}
	}
}
