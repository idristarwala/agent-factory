package webui

import (
	"embed"
	"io/fs"
	"strings"
)

// HTML report templates live in internal/reports and ship in the same binary as these UI assets.

//go:embed all:dist
var dist embed.FS

func FS() (fs.FS, error) {
	sub, err := fs.Sub(dist, "dist")
	if err != nil {
		return nil, err
	}
	if _, err := fs.Stat(sub, "index.html"); err == nil {
		return sub, nil
	}
	if _, err := fs.Stat(sub, "placeholder.html"); err != nil {
		return nil, err
	}
	return sub, nil
}

func Ready() bool {
	raw, err := dist.ReadFile("dist/index.html")
	if err != nil {
		return false
	}
	text := string(raw)
	if len(raw) == 0 || strings.Contains(text, "UI_PLACEHOLDER") {
		return false
	}
	if strings.Contains(text, "/assets/") {
		entries, err := fs.ReadDir(dist, "dist/assets")
		if err != nil || len(entries) == 0 {
			return false
		}
	}
	return true
}
