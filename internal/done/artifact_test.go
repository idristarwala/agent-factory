package done

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/idristarwala/agent-factory/internal/model"
)

func TestArtifactChecksStayInsideTheRoot(t *testing.T) {
	outer := t.TempDir()
	root := filepath.Join(outer, "root")
	if err := os.MkdirAll(filepath.Join(root, "sub"), 0o755); err != nil {
		t.Fatal(err)
	}
	for path, body := range map[string]string{
		filepath.Join(outer, "secret.json"): `{}`, filepath.Join(root, "ok.json"): `{}`, filepath.Join(root, "..ok.json"): `{}`,
	} {
		if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	big, err := os.Create(filepath.Join(root, "big.json"))
	if err != nil {
		t.Fatal(err)
	}
	if err := big.Truncate(maxArtifactBytes + 1); err != nil {
		t.Fatal(err)
	}
	_ = big.Close()
	for link, to := range map[string]string{
		"file-link": filepath.Join(outer, "secret.json"), "dir-link": outer, "up-link": "../secret.json", "inner-link": "ok.json",
	} {
		if err := os.Symlink(to, filepath.Join(root, link)); err != nil {
			t.Skipf("symlinks are not available: %v", err)
		}
	}
	// A relative path that exists in the working directory must not be read
	// when there is no root.
	t.Chdir(root)
	for _, tc := range []struct {
		root, path string
		want       bool
	}{
		{root, "ok.json", true},
		{root, "sub/../ok.json", true},
		{root, "..ok.json", true},
		{root, "inner-link", true},
		{"", "ok.json", false},
		{"  ", "ok.json", false},
		{root, "../secret.json", false},
		{root, filepath.Join(root, "ok.json"), false},
		{root, "file-link", false},
		{root, "up-link", false},
		{root, "dir-link/secret.json", false},
		{root, "sub", false},
		{root, "big.json", false},
		{filepath.Join(outer, "absent"), "ok.json", false},
	} {
		for _, schema := range []string{"", "json"} {
			results := Evaluate(model.DoneCriteria{Checks: []model.DoneCheck{
				{ID: "a", Kind: model.DoneCheckArtifact, Path: tc.path, Schema: schema},
			}}, Context{ArtifactRoot: tc.root})
			if results[0].Passed != tc.want {
				t.Errorf("root=%q path=%q schema=%q: %#v", tc.root, tc.path, schema, results[0])
			}
		}
	}
}
