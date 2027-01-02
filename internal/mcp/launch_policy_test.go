package mcp

import (
	"context"
	"flag"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/idristarwala/agent-factory/internal/confine"
)

// TestLaunchHelper is the server that the launch test starts. It writes the file named after "--".
func TestLaunchHelper(t *testing.T) {
	if flag.NArg() != 1 {
		t.Skip("only runs as a child of the launch test")
	}
	if err := os.WriteFile(flag.Arg(0), nil, 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestStdioServerStartsOnlyWhenThePolicyAllowsIt(t *testing.T) {
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	self := filepath.Base(exe)
	for _, tc := range []struct {
		name   string
		policy confine.CommandPolicy
		script bool
		starts bool
	}{
		{"no policy", confine.CommandPolicy{}, false, true},
		{"listed in a default-deny policy", confine.CommandPolicy{Default: "deny", Rules: []confine.CommandRule{{Pattern: self, Action: "allow"}}}, false, true},
		{"not listed in a default-deny policy", confine.CommandPolicy{Default: "deny", Rules: []confine.CommandRule{{Pattern: "node", Action: "allow"}}}, false, false},
		{"script command not listed", confine.CommandPolicy{Default: "deny", Rules: []confine.CommandRule{{Pattern: "sh", Action: "allow"}}}, true, false},
		{"default ask", confine.CommandPolicy{Default: "ask"}, false, false},
		{"ask rule", confine.CommandPolicy{Rules: []confine.CommandRule{{Pattern: self, Action: "ask"}}}, false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			marker := filepath.Join(t.TempDir(), "started")
			command := []string{exe, "-test.run=^TestLaunchHelper$", "--", marker}
			if tc.script {
				command = []string{"sh", "-ec", "echo started > '" + marker + "'"}
			}
			var seen []confine.CommandDecision
			client := &Client{
				Transport: "stdio", Command: command, CommandPolicy: tc.policy,
				OnCommandDecision: func(d confine.CommandDecision) { seen = append(seen, d) },
			}
			err := client.startStdio()
			if (err == nil) != tc.starts {
				t.Fatalf("err = %v, want started %v", err, tc.starts)
			}
			want := confine.CmdDeny
			if tc.starts {
				want = confine.CmdAllow
				_ = client.cmd.Wait()
				_ = client.Close()
			}
			if _, statErr := os.Stat(marker); (statErr == nil) != tc.starts {
				t.Fatalf("marker: %v, want started %v", statErr, tc.starts)
			}
			if len(seen) != 1 || seen[0].Action != want {
				t.Fatalf("recorded %+v, want one %s", seen, want)
			}
			if !tc.starts && !strings.Contains(err.Error(), "command ") {
				t.Fatalf("refused for another reason: %v", err)
			}
		})
	}
}

func TestOAuthDiscoveryWithoutAClientRefusesPrivateAddresses(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
		t.Error("discovery reached a private address")
	}))
	defer srv.Close()
	ctx := context.Background()
	for _, base := range []string{srv.URL, "http://169.254.169.254", "http://10.0.0.1"} {
		if _, err := DiscoverProtectedResource(ctx, nil, base, ""); err == nil {
			t.Errorf("resource discovery at %s was allowed", base)
		}
		if _, err := DiscoverAuthServer(ctx, nil, base); err == nil {
			t.Errorf("server discovery at %s was allowed", base)
		}
	}
	cfg := &OAuthConfig{ClientID: "id"}
	if _, err := cfg.discover(ctx, nil, srv.URL); err == nil {
		t.Error("discovery without an MCP client was allowed")
	}
	if got := (*Client)(nil).httpClient().Timeout; got != DefaultCallTimeout {
		t.Errorf("timeout %s, want %s", got, DefaultCallTimeout)
	}
}
