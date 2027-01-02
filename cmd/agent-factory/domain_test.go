package main

import (
	"bytes"
	"encoding/json"
	"path/filepath"
	"testing"
)

func TestDomainTestFlagsDoNotSwallowTheDirectory(t *testing.T) {
	dir := filepath.Join("..", "..", "examples", "product-grouping")
	for _, args := range [][]string{
		{"--json", "--require-eval", dir},
		{"--require-eval", "--json", dir},
		{"--min-exact-match", "0.5", "--json", dir},
		{dir, "--json"},
	} {
		var out, errOut bytes.Buffer
		if code := runDomainTest(args, &out, &errOut); code != 0 {
			t.Errorf("%v exited %d: %s", args, code, errOut.String())
			continue
		}
		var report struct {
			Dir string `json:"dir"`
		}
		if err := json.Unmarshal(out.Bytes(), &report); err != nil || report.Dir != dir {
			t.Errorf("%v tested %q: %v", args, report.Dir, err)
		}
	}
}
