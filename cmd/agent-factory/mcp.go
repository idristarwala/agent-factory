package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/idristarwala/agent-factory/internal/engine"
	"github.com/idristarwala/agent-factory/pkg/target"
)

const mcpUsage = `usage: agent-factory mcp <oauth|tools|approve|undo> [flags]

  oauth --domain ID [--server NAME] [--redirect URL] [--timeout 5m]
  tools --domain ID | --target NAME
  approve (--domain ID --server NAME | --target NAME) --digest SHA256
  undo --domain ID --server NAME --tool NAME [--reason TEXT]
`

func runMCP(args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 || isHelp(args[0]) {
		fmt.Fprint(stderr, mcpUsage)
		return 2
	}
	switch args[0] {
	case "oauth":
		return runMCPOAuth(args[1:], stdout, stderr)
	case "tools", "approve":
		return runMCPTools(args[0], args[1:], stdout, stderr)
	case "undo":
		return runMCPUndo(args[1:], stdout, stderr)
	}
	fmt.Fprint(stderr, mcpUsage)
	return 2
}

func runMCPOAuth(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("mcp oauth", flag.ContinueOnError)
	fs.SetOutput(stderr)
	domainID := fs.String("domain", "", "domain id")
	server := fs.String("server", "", "MCP server name")
	redirect := fs.String("redirect", "http://127.0.0.1:8766/oauth/callback", "loopback OAuth redirect URL")
	timeout := fs.Duration("timeout", 5*time.Minute, "how long to wait for the browser sign-in")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if strings.TrimSpace(*domainID) == "" {
		fmt.Fprint(stderr, mcpUsage)
		return 2
	}
	f, code := openFactory(stderr)
	if f == nil {
		return code
	}
	defer f.Close()
	if err := signInMCP(f, *domainID, *server, *redirect, *timeout, stdout); err != nil {
		fmt.Fprintln(stderr, err)
		return 1
	}
	return 0
}

// signInMCP runs the whole browser sign-in in this process, because the PKCE
// verifier exists only in memory.
func signInMCP(f *engine.Factory, domainID, server, redirect string, timeout time.Duration, stdout io.Writer) error {
	callback, err := listenOAuthCallback(redirect)
	if err != nil {
		return err
	}
	defer callback.Close()
	started, err := f.StartMCPOAuth(domainID, server, callback.URL)
	if err != nil {
		return err
	}
	state, _ := started["state"].(string)
	fmt.Fprintf(stdout, "Open this URL to authorize MCP access:\n%s\n", started["authorization_url"])
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	done, err := callback.Wait(ctx, state, func(code string) error {
		_, err := f.FinishMCPOAuth(state, code)
		return err
	})
	if err != nil {
		return err
	}
	if !done {
		return fmt.Errorf("no sign-in arrived within %s", timeout)
	}
	fmt.Fprintln(stdout, "Signed in. The token is stored.")
	return nil
}

// oauthCallback is the loopback page the authorization server returns to.
type oauthCallback struct {
	URL      string
	path     string
	listener net.Listener
}

func listenOAuthCallback(redirect string) (*oauthCallback, error) {
	parsed, err := url.Parse(redirect)
	if err != nil {
		return nil, fmt.Errorf("--redirect is not a URL: %w", err)
	}
	host := parsed.Hostname()
	if ip := net.ParseIP(host); parsed.Scheme != "http" || parsed.Port() == "" || (host != "localhost" && (ip == nil || !ip.IsLoopback())) {
		return nil, errors.New("--redirect must be a loopback URL with a port, such as http://127.0.0.1:8766/oauth/callback")
	}
	listener, err := net.Listen("tcp", parsed.Host)
	if err != nil {
		return nil, fmt.Errorf("cannot listen for the sign-in: %w", err)
	}
	if parsed.Port() == "0" {
		_, port, _ := net.SplitHostPort(listener.Addr().String())
		parsed.Host = net.JoinHostPort(host, port)
	}
	if parsed.Path == "" {
		parsed.Path = "/"
	}
	return &oauthCallback{URL: parsed.String(), path: parsed.Path, listener: listener}, nil
}

func (c *oauthCallback) Close() { _ = c.listener.Close() }

// Wait serves the callback until finish has run once or ctx ends. A request
// with another state is refused and does not end the wait.
func (c *oauthCallback) Wait(ctx context.Context, state string, finish func(code string) error) (bool, error) {
	result := make(chan error, 1)
	claimed := make(chan struct{}, 1)
	srv := &http.Server{ReadHeaderTimeout: 5 * time.Second, Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		q := r.URL.Query()
		if r.Method != http.MethodGet || r.URL.Path != c.path {
			http.NotFound(w, r)
			return
		}
		if state == "" || q.Get("state") != state {
			http.Error(w, "This sign-in does not match the one in progress.", http.StatusBadRequest)
			return
		}
		select {
		case claimed <- struct{}{}:
		default:
			http.Error(w, "This sign-in was already used.", http.StatusConflict)
			return
		}
		var err error
		if reason := q.Get("error"); reason != "" {
			err = fmt.Errorf("the authorization server refused the sign-in: %q", reason)
		} else {
			err = finish(q.Get("code"))
		}
		if err != nil {
			http.Error(w, "Sign-in failed. See the terminal.", http.StatusBadGateway)
		} else {
			fmt.Fprintln(w, "Signed in. You can close this page.")
		}
		result <- err
	})}
	go func() { _ = srv.Serve(c.listener) }()
	defer func() {
		// Lets the browser receive its page before the process exits.
		stop, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		_ = srv.Shutdown(stop)
	}()
	select {
	case err := <-result:
		return err == nil, err
	case <-ctx.Done():
		return false, nil
	}
}

func runMCPTools(command string, args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("mcp "+command, flag.ContinueOnError)
	fs.SetOutput(stderr)
	domainID := fs.String("domain", "", "domain id")
	server := fs.String("server", "", "MCP server name")
	targetName := fs.String("target", "", "MCP action target name")
	digest := fs.String("digest", "", "digest that mcp tools printed for the reviewed tools")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	approve := command == "approve"
	if (*domainID == "") == (*targetName == "") || approve && (*digest == "" || *domainID != "" && *server == "") {
		fmt.Fprint(stderr, mcpUsage)
		return 2
	}
	f, code := openFactory(stderr)
	if f == nil {
		return code
	}
	defer f.Close()
	view, err := mcpTools(f, approve, *domainID, *server, *targetName, *digest)
	if err != nil {
		fmt.Fprintln(stderr, err)
		return 1
	}
	enc := json.NewEncoder(stdout)
	enc.SetIndent("", "  ")
	_ = enc.Encode(view)
	return 0
}

func runMCPUndo(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("mcp undo", flag.ContinueOnError)
	fs.SetOutput(stderr)
	domainID := fs.String("domain", "", "domain id")
	server := fs.String("server", "", "MCP server name")
	tool := fs.String("tool", "", "tool whose approval by an agent is taken back")
	reason := fs.String("reason", "", "why")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if *domainID == "" || *server == "" || *tool == "" {
		fmt.Fprint(stderr, mcpUsage)
		return 2
	}
	f, code := openFactory(stderr)
	if f == nil {
		return code
	}
	defer f.Close()
	actor, err := f.LocalOwner()
	if err == nil {
		err = f.UndoMCPTool(actor, *domainID, *server, *tool, *reason)
	}
	if err != nil {
		fmt.Fprintln(stderr, err)
		return 1
	}
	fmt.Fprintf(stdout, "%s: the earlier version is the approved one again\n", *tool)
	return 0
}

func mcpTools(f *engine.Factory, approve bool, domainID, server, targetName, digest string) (any, error) {
	actor, err := f.LocalOwner()
	if err != nil {
		return nil, err
	}
	if targetName == "" {
		if approve {
			if err := f.ApproveMCPTools(actor, domainID, server, digest); err != nil {
				return nil, err
			}
		}
		return f.MCPTools(domainID)
	}
	if err := openConfiguredTarget(f, targetName); err != nil {
		return nil, err
	}
	if approve {
		if err := f.ApproveTargetTools(actor, targetName, digest); err != nil {
			return nil, err
		}
	}
	return f.TargetTools(targetName)
}

// openConfiguredTarget opens one target from the targets file, as serve does.
// Targets from a domain pack are open already.
func openConfiguredTarget(f *engine.Factory, name string) error {
	specs, err := target.LoadFromEnv("", nil)
	if err != nil {
		return err
	}
	for _, spec := range specs {
		if spec.Name == name {
			return target.RegisterWith([]target.Spec{spec}, f.TargetOptions(), f.RegisterTarget)
		}
	}
	return nil
}
