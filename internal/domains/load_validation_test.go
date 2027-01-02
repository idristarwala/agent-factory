package domains_test

import (
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/idristarwala/agent-factory/internal/domains"
)

// loadBothWays writes the manifest once as a standalone folder and once as a
// child that extends a valid base, and loads each.
func loadBothWays(t *testing.T, extra string, files map[string]string) map[string]error {
	t.Helper()
	root := t.TempDir()
	base := filepath.Join(root, "base")
	out := map[string]error{}
	for _, name := range []string{"base", "standalone", "child"} {
		dir := filepath.Join(root, name)
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		body := ""
		switch name {
		case "standalone":
			body = extra
		case "child":
			body = "extends: ../base\n" + extra
		}
		writeDomainManifest(t, dir, body)
		if name == "base" {
			if _, err := domains.Load(base); err != nil {
				t.Fatal(err)
			}
			continue
		}
		for file, text := range files {
			if err := osWrite(filepath.Join(dir, file), text); err != nil {
				t.Fatal(err)
			}
		}
		_, out[name] = domains.Load(dir)
	}
	return out
}

func TestEveryLoadPathRunsTheSameValidation(t *testing.T) {
	cases := map[string]struct {
		extra string
		files map[string]string
		want  string
	}{
		"sources":          {extra: "sources:\n  - name: stock\n    kind: telepathy\n", want: "unknown kind"},
		"sql sort key":     {extra: "sources:\n  - {name: s, kind: sql, query: SELECT 1, dsn_env: AGENT_FACTORY_SOURCE_DSN_S, cursor_keys: [\"id) OR (1=1\"]}\n", want: "sort key"},
		"taint policy":     {extra: "taint_policy:\n  require_approval: perhaps\n", want: "bool"},
		"command policy":   {extra: "command_policy:\n  default: maybe\n", want: "command_policy"},
		"trust ladder":     {extra: "trust_ladder:\n  default_tier: always\n", want: "trust_ladder"},
		"done criteria":    {extra: "done_criteria:\n  checks:\n    - {id: a, kind: vibes}\n", want: "done-criteria"},
		"replay":           {extra: "replay:\n  workers: -1\n", want: "replay"},
		"negative h_max":   {files: map[string]string{"policies.yaml": "h_max: -1\n"}, want: "h_max"},
		"zero expert time": {files: map[string]string{"policies.yaml": "expert_time_limit: 0\n"}, want: "expert time"},
		"malformed policy": {files: map[string]string{"policies.yaml": "h_max: [\n"}, want: "policies.yaml"},
		"malformed rules":  {files: map[string]string{"rules.json": "{"}, want: "rules.json"},
		"topic name":       {extra: "swarm_policy:\n  subscriptions: [\"../events\"]\n", want: "swarm_policy.subscriptions"},
		"publish topic":    {extra: "swarm_policy:\n  publish_topics: [\"a b\"]\n", want: "swarm_policy.publish_topics"},
		"conversation":     {extra: "swarm_policy:\n  conversation:\n    max_repeats: -2\n", want: "swarm_policy.conversation"},
		"conversation usd": {extra: "swarm_policy:\n  conversation:\n    max_conversation_cost_usd: -0.5\n", want: "swarm_policy.conversation"},
		"escalation role":  {extra: "swarm_policy:\n  escalation_roles: [boss]\n", want: "swarm_policy.escalation_roles"},
		"text limit":       {files: map[string]string{"policies.yaml": "h_max: low\n"}, want: "h_max must be a number"},
		"rules then bad policy": {files: map[string]string{
			"rules.yaml": "offline_rules: []\n", "policies.yaml": "spending_limit: none\n",
		}, want: "spending_limit must be a number"},
	}
	for name, tc := range cases {
		for path, err := range loadBothWays(t, tc.extra, tc.files) {
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Errorf("%s (%s): err=%v, want %q", name, path, err, tc.want)
			}
		}
	}
}

func TestRulesAndPoliciesFilesBothApply(t *testing.T) {
	dir := t.TempDir()
	writeDomainManifest(t, dir, "")
	for file, text := range map[string]string{
		"rules.yaml":    "h_max: 0.5\noffline_rules:\n  - {id: a}\n",
		"policies.yaml": "h_max: 0.2\noffline_rules:\n  - {id: b}\n",
	} {
		if err := osWrite(filepath.Join(dir, file), text); err != nil {
			t.Fatal(err)
		}
	}
	d, err := domains.Load(dir)
	if err != nil {
		t.Fatal(err)
	}
	if d.HMax != 0.2 || len(d.OfflineRules) != 2 {
		t.Fatalf("h_max=%v offline_rules=%v", d.HMax, d.OfflineRules)
	}
}

func TestUnreadablePolicyFailsLoading(t *testing.T) {
	dir := t.TempDir()
	writeDomainManifest(t, dir, "")
	// A folder in place of the file exists but cannot be read, for any user.
	if err := os.Mkdir(filepath.Join(dir, "policies.yaml"), 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := domains.Load(dir); err == nil || !strings.Contains(err.Error(), "policies.yaml") {
		t.Fatalf("err=%v", err)
	}
}

func TestShippedDomainPacksPassValidation(t *testing.T) {
	count := 0
	for _, root := range []string{"examples", "benchmarks"} {
		err := filepath.WalkDir(filepath.Join("..", "..", root), func(path string, entry fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if entry.IsDir() || !strings.HasPrefix(entry.Name(), "domain.") {
				return nil
			}
			count++
			d, err := domains.LoadWith(filepath.Dir(path), domains.LoadOptions{})
			if err != nil {
				t.Errorf("%s: %v", path, err)
				return nil
			}
			if err := domains.ValidateDefinition(d); err != nil {
				t.Errorf("%s: %v", path, err)
			}
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	if count < 10 {
		t.Fatalf("found only %d domain packs", count)
	}
}
