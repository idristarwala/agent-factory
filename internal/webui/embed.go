package webui

import (
	"embed"
	"io/fs"
)

// HTML report templates live in internal/reports and ship in the same binary as these UI assets.

//go:embed all:dist
var dist embed.FS

func FS() (fs.FS, error) {
	sub, err := fs.Sub(dist, "dist")
	if err != nil {
		return nil, err
	}
	if _, err := fs.Stat(sub, "index.html"); err != nil {
		return nil, err
	}
	return sub, nil
}

func Ready() bool {
	raw, err := dist.ReadFile("dist/index.html")
	if err != nil {
		return false
	}
	return len(raw) > 0 && !contains(string(raw), "UI_PLACEHOLDER")
}

func contains(s, needle string) bool {
	return len(s) >= len(needle) && (s == needle || index(s, needle) >= 0)
}

func index(s, needle string) int {
	for i := 0; i+len(needle) <= len(s); i++ {
		if s[i:i+len(needle)] == needle {
			return i
		}
	}
	return -1
}
