package mcp

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"github.com/idristarwala/agent-factory/internal/confine"
)

func TestStdioServerStartsOnlyWhenThePolicyAllowsIt(t *testing.T) {
	for _, tc := range []struct {
		name    string
		policy  confine.CommandPolicy
		starts  bool
		command string
	}{
		{"no policy", confine.CommandPolicy{}, true, "sh"},
		{"listed in a default-deny policy", confine.CommandPolicy{Default: "deny", Rules: []confine.CommandRule{
			{Pattern: "sh", Action: "allow"}, {Pattern: "echo", Action: "allow"},
		}}, true, "sh"},
		{"script command not listed", confine.CommandPolicy{Default: "deny", Rules: []confine.CommandRule{{Pattern: "sh", Action: "allow"}}}, false, "sh"},
		{"default ask", confine.CommandPolicy{Default: "ask"}, false, "sh"},
		{"ask rule", confine.CommandPolicy{Rules: []confine.CommandRule{{Pattern: "echo", Action: "ask"}}}, false, "sh"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			marker := filepath.Join(t.TempDir(), "started")
			var seen []confine.CommandDecision
			client := &Client{
				Transport: "stdio", Command: []string{tc.command, "-ec", "echo started > '" + marker + "'"}, CommandPolicy: tc.policy,
				OnCommandDecision: func(d confine.CommandDecision) { seen = append(seen, d) },
			}
			err := client.startStdio()
			if (err == nil) != tc.starts {
				t.Fatalf("err = %v, want started %v", err, tc.starts)
			}
			if tc.starts {
				_ = client.cmd.Wait()
				_ = client.Close()
			}
			if _, statErr := os.Stat(marker); (statErr == nil) != tc.starts {
				t.Fatalf("marker: %v, want started %v", statErr, tc.starts)
			}
			want := confine.CmdDeny
			if tc.starts {
				want = confine.CmdAllow
			}
			if len(seen) != 1 || seen[0].Action != want {
				t.Fatalf("recorded %+v, want one %s", seen, want)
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
