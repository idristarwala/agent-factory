// Package agentfactory is a typed Go client for the Agent Factory HTTP API.
package agentfactory

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// Client calls the Agent Factory API.
type Client struct {
	BaseURL    string
	Token      string
	HTTPClient *http.Client
}

// New returns a client for baseURL.
func New(baseURL, token string) *Client {
	return &Client{
		BaseURL:    strings.TrimRight(baseURL, "/"),
		Token:      token,
		HTTPClient: &http.Client{Timeout: 30 * time.Second},
	}
}

func (c *Client) http() *http.Client {
	if c.HTTPClient != nil {
		return c.HTTPClient
	}
	return http.DefaultClient
}

func (c *Client) url(path string) (string, error) {
	if strings.HasPrefix(path, "http://") || strings.HasPrefix(path, "https://") {
		base, err := url.Parse(c.BaseURL)
		if err != nil {
			return "", err
		}
		abs, err := url.Parse(path)
		if err != nil {
			return "", err
		}
		if !strings.EqualFold(base.Scheme, abs.Scheme) || !strings.EqualFold(base.Host, abs.Host) {
			return "", fmt.Errorf("refusing off-origin path")
		}
		return path, nil
	}
	if !strings.HasPrefix(path, "/") {
		path = "/" + path
	}
	return c.BaseURL + path, nil
}

func (c *Client) do(method, path string, body any, out any) error {
	raw, _, err := c.doRaw(method, path, body, "application/json")
	if err != nil {
		return err
	}
	if out == nil || len(raw) == 0 {
		return nil
	}
	return json.Unmarshal(raw, out)
}

func (c *Client) doRaw(method, path string, body any, accept string) ([]byte, http.Header, error) {
	var reader io.Reader
	if body != nil {
		raw, err := json.Marshal(body)
		if err != nil {
			return nil, nil, err
		}
		reader = bytes.NewReader(raw)
	}
	target, err := c.url(path)
	if err != nil {
		return nil, nil, err
	}
	req, err := http.NewRequest(method, target, reader)
	if err != nil {
		return nil, nil, err
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if accept != "" {
		req.Header.Set("Accept", accept)
	}
	if c.Token != "" {
		req.Header.Set("Authorization", "Bearer "+c.Token)
	}
	resp, err := c.http().Do(req)
	if err != nil {
		return nil, nil, err
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, nil, err
	}
	if resp.StatusCode >= 300 {
		return nil, resp.Header, fmt.Errorf("agent-factory %s %s: HTTP %d: %s", method, path, resp.StatusCode, strings.TrimSpace(string(raw)))
	}
	return raw, resp.Header, nil
}

func (c *Client) get(path string, out any) error {
	return c.do(http.MethodGet, path, nil, out)
}

func (c *Client) post(path string, body any, out any) error {
	return c.do(http.MethodPost, path, body, out)
}

func (c *Client) delete(path string, out any) error {
	return c.do(http.MethodDelete, path, nil, out)
}

// Health is GET /healthz.
func (c *Client) Health() (map[string]any, error) {
	var out map[string]any
	err := c.get("/healthz", &out)
	return out, err
}

// Ready is GET /readyz.
func (c *Client) Ready() (map[string]any, error) {
	var out map[string]any
	err := c.get("/readyz", &out)
	return out, err
}

// OpenAPI is GET /api/v1/openapi.json.
func (c *Client) OpenAPI() (map[string]any, error) {
	var out map[string]any
	err := c.get("/api/v1/openapi.json", &out)
	return out, err
}

// Status is GET /api/v1/status.
func (c *Client) Status() (map[string]any, error) {
	var out map[string]any
	err := c.get("/api/v1/status", &out)
	return out, err
}

// Me is GET /api/v1/auth/me.
func (c *Client) Me() (map[string]any, error) {
	var out map[string]any
	err := c.get("/api/v1/auth/me", &out)
	return out, err
}

// Login is POST /api/v1/auth/login.
func (c *Client) Login(token string) (map[string]any, error) {
	var out map[string]any
	err := c.post("/api/v1/auth/login", map[string]any{"token": token}, &out)
	return out, err
}

// OIDCStatus is GET /api/v1/auth/oidc.
func (c *Client) OIDCStatus() (map[string]any, error) {
	var out map[string]any
	err := c.get("/api/v1/auth/oidc", &out)
	return out, err
}

// LoadDomain is POST /api/v1/domains/load.
func (c *Client) LoadDomain(body map[string]any) (map[string]any, error) {
	var out map[string]any
	err := c.post("/api/v1/domains/load", body, &out)
	return out, err
}

// Admit is POST /api/v1/cases.
func (c *Client) Admit(body map[string]any) (map[string]any, error) {
	var out map[string]any
	err := c.post("/api/v1/cases", body, &out)
	return out, err
}

// GetCase is GET /api/v1/cases/{id}.
func (c *Client) GetCase(id string) (map[string]any, error) {
	var out map[string]any
	err := c.get("/api/v1/cases/"+url.PathEscape(id), &out)
	return out, err
}

// ListCases is GET /api/v1/cases.
func (c *Client) ListCases() (any, error) {
	var out any
	err := c.get("/api/v1/cases", &out)
	return out, err
}

// Decide is POST /api/v1/decide.
func (c *Client) Decide(proposalID, verdict string) (map[string]any, error) {
	var out map[string]any
	err := c.post("/api/v1/decide", map[string]any{"proposal_id": proposalID, "verdict": verdict}, &out)
	return out, err
}

// Turn is POST /api/v1/cases/{id}/turns.
func (c *Client) Turn(caseID, message string) (map[string]any, error) {
	var out map[string]any
	err := c.post("/api/v1/cases/"+url.PathEscape(caseID)+"/turns", map[string]any{"message": message}, &out)
	return out, err
}

// StreamTurn is POST /api/v1/cases/{id}/turns?stream=1 and returns the SSE body.
func (c *Client) StreamTurn(caseID, message string) (string, error) {
	return c.StreamTurnFunc(caseID, message, nil)
}

// StreamTurnFunc streams SSE chunks to onChunk as they arrive and also returns the full body.
func (c *Client) StreamTurnFunc(caseID, message string, onChunk func(string)) (string, error) {
	payload, err := json.Marshal(map[string]any{"message": message})
	if err != nil {
		return "", err
	}
	req, err := http.NewRequest(http.MethodPost, c.BaseURL+"/api/v1/cases/"+url.PathEscape(caseID)+"/turns?stream=1", bytes.NewReader(payload))
	if err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "text/event-stream")
	if c.Token != "" {
		req.Header.Set("Authorization", "Bearer "+c.Token)
	}
	resp, err := c.http().Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 300 {
		raw, _ := io.ReadAll(resp.Body)
		return "", fmt.Errorf("agent-factory POST stream turn: HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(raw)))
	}
	var body strings.Builder
	buf := make([]byte, 1024)
	for {
		n, readErr := resp.Body.Read(buf)
		if n > 0 {
			chunk := string(buf[:n])
			body.WriteString(chunk)
			if onChunk != nil {
				onChunk(chunk)
			}
		}
		if readErr == io.EOF {
			break
		}
		if readErr != nil {
			return body.String(), readErr
		}
	}
	return body.String(), nil
}

// StreamEvent is one SSE frame from a streamed turn.
type StreamEvent struct {
	Event string
	Data  string
}

// StreamTurnEvents yields SSE events as chunks arrive. Cancel ctx to stop reading.
func (c *Client) StreamTurnEvents(ctx context.Context, caseID, message string) (<-chan StreamEvent, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	payload, err := json.Marshal(map[string]any{"message": message})
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.BaseURL+"/api/v1/cases/"+url.PathEscape(caseID)+"/turns?stream=1", bytes.NewReader(payload))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "text/event-stream")
	if c.Token != "" {
		req.Header.Set("Authorization", "Bearer "+c.Token)
	}
	resp, err := c.http().Do(req)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode >= 300 {
		raw, _ := io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		return nil, fmt.Errorf("agent-factory POST stream turn: HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(raw)))
	}
	out := make(chan StreamEvent)
	go func() {
		defer close(out)
		defer resp.Body.Close()
		reader := bufio.NewReader(resp.Body)
		event := StreamEvent{Event: "message"}
		for {
			line, readErr := reader.ReadString('\n')
			if len(line) > 0 {
				trim := strings.TrimRight(line, "\r\n")
				switch {
				case strings.HasPrefix(trim, "event:"):
					event.Event = strings.TrimSpace(strings.TrimPrefix(trim, "event:"))
				case strings.HasPrefix(trim, "data:"):
					if event.Data != "" {
						event.Data += "\n"
					}
					event.Data += strings.TrimSpace(strings.TrimPrefix(trim, "data:"))
				case trim == "":
					if event.Data != "" || event.Event != "message" {
						select {
						case <-ctx.Done():
							return
						case out <- event:
						}
					}
					event = StreamEvent{Event: "message"}
				}
			}
			if readErr != nil {
				if event.Data != "" {
					select {
					case <-ctx.Done():
					case out <- event:
					}
				}
				return
			}
		}
	}()
	return out, nil
}

// ReadStream is GET /api/v1/streams/cases/{id}.
func (c *Client) ReadStream(caseID, offset string) (string, error) {
	path := "/api/v1/streams/cases/" + url.PathEscape(caseID)
	if offset != "" {
		path += "?offset=" + url.QueryEscape(offset)
	}
	raw, _, err := c.doRaw(http.MethodGet, path, nil, "application/json")
	return string(raw), err
}

// ListActors is GET /api/v1/actors.
func (c *Client) ListActors() (any, error) {
	var out any
	err := c.get("/api/v1/actors", &out)
	return out, err
}

// UpsertActor is POST /api/v1/actors.
func (c *Client) UpsertActor(body map[string]any) (map[string]any, error) {
	var out map[string]any
	err := c.post("/api/v1/actors", body, &out)
	return out, err
}

// ListTokens is GET /api/v1/tokens.
func (c *Client) ListTokens() (any, error) {
	var out any
	err := c.get("/api/v1/tokens", &out)
	return out, err
}

// IssueToken is POST /api/v1/tokens.
func (c *Client) IssueToken(body map[string]any) (map[string]any, error) {
	var out map[string]any
	err := c.post("/api/v1/tokens", body, &out)
	return out, err
}

// RevokeToken is DELETE /api/v1/tokens/{id}.
func (c *Client) RevokeToken(id string) (map[string]any, error) {
	var out map[string]any
	err := c.delete("/api/v1/tokens/"+url.PathEscape(id), &out)
	return out, err
}

// ListSessions is GET /api/v1/sessions.
func (c *Client) ListSessions() (any, error) {
	var out any
	err := c.get("/api/v1/sessions", &out)
	return out, err
}

// RevokeSession is DELETE /api/v1/sessions/{id}.
func (c *Client) RevokeSession(id string) (map[string]any, error) {
	var out map[string]any
	err := c.delete("/api/v1/sessions/"+url.PathEscape(id), &out)
	return out, err
}

// ListStandingPermissions is GET /api/v1/standing-permissions.
func (c *Client) ListStandingPermissions() (any, error) {
	var out any
	err := c.get("/api/v1/standing-permissions", &out)
	return out, err
}

// GrantStanding is POST /api/v1/standing-permissions.
func (c *Client) GrantStanding(body map[string]any) (map[string]any, error) {
	var out map[string]any
	err := c.post("/api/v1/standing-permissions", body, &out)
	return out, err
}

// StandingBudget is GET /api/v1/standing-permissions/{id}/budget.
func (c *Client) StandingBudget(id string) (map[string]any, error) {
	var out map[string]any
	err := c.get("/api/v1/standing-permissions/"+url.PathEscape(id)+"/budget", &out)
	return out, err
}

// WithdrawStanding is POST /api/v1/standing-permissions/{id}/withdraw.
func (c *Client) WithdrawStanding(id string) (map[string]any, error) {
	var out map[string]any
	err := c.post("/api/v1/standing-permissions/"+url.PathEscape(id)+"/withdraw", map[string]any{}, &out)
	return out, err
}

// CosignAuthorization is POST /api/v1/authorizations/{id}/cosign.
func (c *Client) CosignAuthorization(id string) (map[string]any, error) {
	var out map[string]any
	err := c.post("/api/v1/authorizations/"+url.PathEscape(id)+"/cosign", map[string]any{}, &out)
	return out, err
}

// ListOverrides is GET /api/v1/overrides.
func (c *Client) ListOverrides() (any, error) {
	var out any
	err := c.get("/api/v1/overrides", &out)
	return out, err
}

// CosignOverride is POST /api/v1/overrides/{id}/cosign.
func (c *Client) CosignOverride(id string) (map[string]any, error) {
	var out map[string]any
	err := c.post("/api/v1/overrides/"+url.PathEscape(id)+"/cosign", map[string]any{}, &out)
	return out, err
}

// ListCheckDrafts is GET /api/v1/check-drafts.
func (c *Client) ListCheckDrafts() (any, error) {
	var out any
	err := c.get("/api/v1/check-drafts", &out)
	return out, err
}

// ConfirmCheckDraft is POST /api/v1/check-drafts/{id}/confirm.
func (c *Client) ConfirmCheckDraft(id string) (map[string]any, error) {
	var out map[string]any
	err := c.post("/api/v1/check-drafts/"+url.PathEscape(id)+"/confirm", map[string]any{}, &out)
	return out, err
}

// BacktestCheckDraft is POST /api/v1/check-drafts/{id}/backtest.
func (c *Client) BacktestCheckDraft(id string) (map[string]any, error) {
	var out map[string]any
	err := c.post("/api/v1/check-drafts/"+url.PathEscape(id)+"/backtest", map[string]any{}, &out)
	return out, err
}

// BacktestCheck is POST /api/v1/checks/backtest.
func (c *Client) BacktestCheck(domainID string, check map[string]any) (map[string]any, error) {
	var out map[string]any
	err := c.post("/api/v1/checks/backtest", map[string]any{"domain_id": domainID, "check": check}, &out)
	return out, err
}

// DriftAttribution is GET /api/v1/drift/attribution?domain_id=.
func (c *Client) DriftAttribution(domainID string) (any, error) {
	var out any
	err := c.get("/api/v1/drift/attribution?domain_id="+url.QueryEscape(domainID), &out)
	return out, err
}

// StartMCPOAuth is POST /api/v1/mcp/oauth/start.
func (c *Client) StartMCPOAuth(domainID, server, redirectURL string) (map[string]any, error) {
	var out map[string]any
	err := c.post("/api/v1/mcp/oauth/start", map[string]any{"domain_id": domainID, "server": server, "redirect_url": redirectURL}, &out)
	return out, err
}

// ListMemories is GET /api/v1/memories?domain_id=.
func (c *Client) ListMemories(domainID string) (any, error) {
	var out any
	err := c.get("/api/v1/memories?domain_id="+url.QueryEscape(domainID), &out)
	return out, err
}

// PromoteMemory is POST /api/v1/memories/{id}/promote.
func (c *Client) PromoteMemory(id string) (map[string]any, error) {
	var out map[string]any
	err := c.post("/api/v1/memories/"+url.PathEscape(id)+"/promote", map[string]any{}, &out)
	return out, err
}

// QuarantineMemory is POST /api/v1/memories/{id}/quarantine.
func (c *Client) QuarantineMemory(id, reason string) (map[string]any, error) {
	var out map[string]any
	err := c.post("/api/v1/memories/"+url.PathEscape(id)+"/quarantine", map[string]any{"reason": reason}, &out)
	return out, err
}

// ListDeferred is GET /api/v1/deferred.
func (c *Client) ListDeferred() (any, error) {
	var out any
	err := c.get("/api/v1/deferred", &out)
	return out, err
}

// ResolveDeferred is POST /api/v1/deferred/{id}/resolve.
func (c *Client) ResolveDeferred(id string, approved bool) (map[string]any, error) {
	var out map[string]any
	err := c.post("/api/v1/deferred/"+url.PathEscape(id)+"/resolve", map[string]any{"approved": approved}, &out)
	return out, err
}

// StartInvestigation is POST /api/v1/investigations.
func (c *Client) StartInvestigation(body map[string]any) (map[string]any, error) {
	var out map[string]any
	err := c.post("/api/v1/investigations", body, &out)
	return out, err
}

// BuildSwarm is POST /api/v1/swarms/builds. The steward works in the background.
// body may include min_skill for numeric goals, spending_limit (USD, greater than zero), and max_tokens (a whole number greater than zero). Omitted spending uses the factory default. Omitted tokens use the factory default, scaled up when the spending limit is above that default.
func (c *Client) BuildSwarm(body map[string]any) (map[string]any, error) {
	var out map[string]any
	err := c.post("/api/v1/swarms/builds", body, &out)
	return out, err
}

// GetSwarmBuild is GET /api/v1/swarms/builds/{id}.
func (c *Client) GetSwarmBuild(id string) (map[string]any, error) {
	var out map[string]any
	err := c.get("/api/v1/swarms/builds/"+url.PathEscape(id), &out)
	return out, err
}

// Spending is GET /api/v1/domains/{id}/spending.
func (c *Client) Spending(domainID string) (map[string]any, error) {
	var out map[string]any
	err := c.get("/api/v1/domains/"+url.PathEscape(domainID)+"/spending", &out)
	return out, err
}

// SetSpending is POST /api/v1/domains/{id}/spending. A limit is in USD, and with
// unlimited it must be zero.
func (c *Client) SetSpending(domainID string, limit float64, unlimited bool) (map[string]any, error) {
	var out map[string]any
	err := c.post("/api/v1/domains/"+url.PathEscape(domainID)+"/spending", map[string]any{"spending_limit": limit, "unlimited_spending": unlimited}, &out)
	return out, err
}

// PastAnswers is GET /api/v1/domains/{id}/past-answers.
func (c *Client) PastAnswers(domainID string) ([]map[string]any, error) {
	var out []map[string]any
	err := c.get("/api/v1/domains/"+url.PathEscape(domainID)+"/past-answers", &out)
	return out, err
}

// SettlePastAnswer is POST /api/v1/domains/{id}/past-answers. The choice is
// "restore", "accept" or "set", and answer is only used by "set".
func (c *Client) SettlePastAnswer(domainID, caseID, choice string, answer any) (map[string]any, error) {
	var out map[string]any
	err := c.post("/api/v1/domains/"+url.PathEscape(domainID)+"/past-answers", map[string]any{"case_id": caseID, "choice": choice, "answer": answer}, &out)
	return out, err
}

// ListRules is GET /api/v1/domains/{id}/rules.
func (c *Client) ListRules(domainID string) ([]map[string]any, error) {
	var out []map[string]any
	err := c.get("/api/v1/domains/"+url.PathEscape(domainID)+"/rules", &out)
	return out, err
}

// AddRule is POST /api/v1/domains/{id}/rules.
func (c *Client) AddRule(domainID, statement string) (map[string]any, error) {
	var out map[string]any
	err := c.post("/api/v1/domains/"+url.PathEscape(domainID)+"/rules", map[string]any{"statement": statement}, &out)
	return out, err
}

// LearnRules is POST /api/v1/domains/{id}/rules/learn. It works in the background.
func (c *Client) LearnRules(domainID string) (map[string]any, error) {
	var out map[string]any
	err := c.post("/api/v1/domains/"+url.PathEscape(domainID)+"/rules/learn", map[string]any{}, &out)
	return out, err
}

// ApproveRule is POST /api/v1/rules/{id}/approve.
func (c *Client) ApproveRule(ruleID, reason string) (map[string]any, error) {
	var out map[string]any
	err := c.post("/api/v1/rules/"+url.PathEscape(ruleID)+"/approve", map[string]any{"reason": reason}, &out)
	return out, err
}

// PauseRule is POST /api/v1/rules/{id}/pause.
func (c *Client) PauseRule(ruleID string) (map[string]any, error) {
	var out map[string]any
	err := c.post("/api/v1/rules/"+url.PathEscape(ruleID)+"/pause", map[string]any{}, &out)
	return out, err
}

// ImproveSwarm is POST /api/v1/domains/{id}/improve.
func (c *Client) ImproveSwarm(domainID string) (map[string]any, error) {
	var out map[string]any
	err := c.post("/api/v1/domains/"+url.PathEscape(domainID)+"/improve", map[string]any{}, &out)
	return out, err
}

// ListInvestigations is GET /api/v1/investigations.
func (c *Client) ListInvestigations(domainID string) (any, error) {
	var out any
	path := "/api/v1/investigations"
	if domainID != "" {
		path += "?domain_id=" + url.QueryEscape(domainID)
	}
	err := c.get(path, &out)
	return out, err
}

// GetInvestigation is GET /api/v1/investigations/{id}.
func (c *Client) GetInvestigation(id string) (map[string]any, error) {
	var out map[string]any
	err := c.get("/api/v1/investigations/"+url.PathEscape(id), &out)
	return out, err
}

// InvestigationResults is GET /api/v1/investigations/{id}/results.
func (c *Client) InvestigationResults(id string) (map[string]any, error) {
	var out map[string]any
	err := c.get("/api/v1/investigations/"+url.PathEscape(id)+"/results", &out)
	return out, err
}

// CancelInvestigation is POST /api/v1/investigations/{id}/cancel.
func (c *Client) CancelInvestigation(id string) (map[string]any, error) {
	var out map[string]any
	err := c.post("/api/v1/investigations/"+url.PathEscape(id)+"/cancel", map[string]any{}, &out)
	return out, err
}

// InvestigationFindings is GET /api/v1/investigations/{id}/findings.
func (c *Client) InvestigationFindings(id string) (any, error) {
	var out any
	err := c.get("/api/v1/investigations/"+url.PathEscape(id)+"/findings", &out)
	return out, err
}

// PostInvestigationFinding is POST /api/v1/investigations/{id}/findings.
func (c *Client) PostInvestigationFinding(id string, body map[string]any) (map[string]any, error) {
	var out map[string]any
	err := c.post("/api/v1/investigations/"+url.PathEscape(id)+"/findings", body, &out)
	return out, err
}

// InvestigationHypotheses is GET /api/v1/investigations/{id}/hypotheses.
func (c *Client) InvestigationHypotheses(id string) (any, error) {
	var out any
	err := c.get("/api/v1/investigations/"+url.PathEscape(id)+"/hypotheses", &out)
	return out, err
}

// InvestigationRounds is GET /api/v1/investigations/{id}/rounds.
func (c *Client) InvestigationRounds(id string) (any, error) {
	var out any
	err := c.get("/api/v1/investigations/"+url.PathEscape(id)+"/rounds", &out)
	return out, err
}

// InvestigationPartitions is GET /api/v1/investigations/{id}/partitions.
func (c *Client) InvestigationPartitions(id string) (any, error) {
	var out any
	err := c.get("/api/v1/investigations/"+url.PathEscape(id)+"/partitions", &out)
	return out, err
}

// ListHypotheses is GET /api/v1/hypotheses.
func (c *Client) ListHypotheses(domainID, investigationID string) (any, error) {
	var out any
	path := "/api/v1/hypotheses"
	q := url.Values{}
	if domainID != "" {
		q.Set("domain_id", domainID)
	}
	if investigationID != "" {
		q.Set("investigation_id", investigationID)
	}
	if encoded := q.Encode(); encoded != "" {
		path += "?" + encoded
	}
	err := c.get(path, &out)
	return out, err
}

// InvestigationTree is GET /api/v1/investigations/{id}/tree: every idea with its debate and cost.
func (c *Client) InvestigationTree(id string) (map[string]any, error) {
	var out map[string]any
	err := c.get("/api/v1/investigations/"+url.PathEscape(id)+"/tree", &out)
	return out, err
}

// InvestigationTraces is GET /api/v1/investigations/{id}/traces.
func (c *Client) InvestigationTraces(id string) (any, error) {
	var out any
	err := c.get("/api/v1/investigations/"+url.PathEscape(id)+"/traces", &out)
	return out, err
}

// ListPatternsByImpact is GET /api/v1/patterns?sort=impact: what matters most in money comes first.
func (c *Client) ListPatternsByImpact(domainID string) (any, error) {
	var out any
	err := c.get("/api/v1/patterns?domain_id="+url.QueryEscape(domainID)+"&sort=impact", &out)
	return out, err
}

// ListDataRequests is GET /api/v1/data-requests?domain_id=.
func (c *Client) ListDataRequests(domainID string) (any, error) {
	var out any
	err := c.get("/api/v1/data-requests?domain_id="+url.QueryEscape(domainID), &out)
	return out, err
}

// ListExperiments is GET /api/v1/outcomes/experiments?domain_id=.
func (c *Client) ListExperiments(domainID string) (any, error) {
	var out any
	err := c.get("/api/v1/outcomes/experiments?domain_id="+url.QueryEscape(domainID), &out)
	return out, err
}

// RecordExperiment is POST /api/v1/outcomes/experiments. It measures a finished test from its rows.
func (c *Client) RecordExperiment(body map[string]any) (map[string]any, error) {
	var out map[string]any
	err := c.post("/api/v1/outcomes/experiments", body, &out)
	return out, err
}

// ListRollouts is GET /api/v1/rollouts?domain_id=.
func (c *Client) ListRollouts(domainID string) (any, error) {
	var out any
	err := c.get("/api/v1/rollouts?domain_id="+url.QueryEscape(domainID), &out)
	return out, err
}

// ProposeRollout is POST /api/v1/rollouts.
func (c *Client) ProposeRollout(body map[string]any) (map[string]any, error) {
	var out map[string]any
	err := c.post("/api/v1/rollouts", body, &out)
	return out, err
}

// StartRollout is POST /api/v1/rollouts/{id}/start. It counts as the approval of the caller.
func (c *Client) StartRollout(id string) (map[string]any, error) {
	var out map[string]any
	err := c.post("/api/v1/rollouts/"+url.PathEscape(id)+"/start", map[string]any{}, &out)
	return out, err
}

// ObserveRollout is POST /api/v1/rollouts/{id}/observe.
func (c *Client) ObserveRollout(id string, rows []map[string]any) (map[string]any, error) {
	var out map[string]any
	err := c.post("/api/v1/rollouts/"+url.PathEscape(id)+"/observe", map[string]any{"rows": rows}, &out)
	return out, err
}

// StopRollout is POST /api/v1/rollouts/{id}/stop. It undoes what was sent.
func (c *Client) StopRollout(id, reason string) (map[string]any, error) {
	var out map[string]any
	err := c.post("/api/v1/rollouts/"+url.PathEscape(id)+"/stop", map[string]any{"reason": reason}, &out)
	return out, err
}

// RecordOutcome is POST /api/v1/outcomes.
func (c *Client) RecordOutcome(body map[string]any) (map[string]any, error) {
	var out map[string]any
	err := c.post("/api/v1/outcomes", body, &out)
	return out, err
}

// RecordOutcomeBatch is POST /api/v1/outcomes/batch.
func (c *Client) RecordOutcomeBatch(outcomes []map[string]any) (any, error) {
	var out any
	err := c.post("/api/v1/outcomes/batch", map[string]any{"outcomes": outcomes}, &out)
	return out, err
}

// ListOutcomes is GET /api/v1/outcomes?domain_id=.
func (c *Client) ListOutcomes(domainID string) (any, error) {
	var out any
	err := c.get("/api/v1/outcomes?domain_id="+url.QueryEscape(domainID), &out)
	return out, err
}

// ListPredictions is GET /api/v1/predictions?domain_id=.
func (c *Client) ListPredictions(domainID string) (any, error) {
	var out any
	err := c.get("/api/v1/predictions?domain_id="+url.QueryEscape(domainID), &out)
	return out, err
}

// ForecastCalibration is GET /api/v1/calibration?domain_id=.
func (c *Client) ForecastCalibration(domainID string) (map[string]any, error) {
	var out map[string]any
	err := c.get("/api/v1/calibration?domain_id="+url.QueryEscape(domainID), &out)
	return out, err
}

// PullOutcomes is POST /api/v1/outcomes/pull.
func (c *Client) PullOutcomes(domainID string) (any, error) {
	var out any
	err := c.post("/api/v1/outcomes/pull", map[string]any{"domain_id": domainID}, &out)
	return out, err
}

// RunBacktest is POST /api/v1/backtests.
func (c *Client) RunBacktest(body map[string]any) (map[string]any, error) {
	var out map[string]any
	err := c.post("/api/v1/backtests", body, &out)
	return out, err
}

// ListBacktests is GET /api/v1/backtests?domain_id=.
func (c *Client) ListBacktests(domainID string) (any, error) {
	var out any
	err := c.get("/api/v1/backtests?domain_id="+url.QueryEscape(domainID), &out)
	return out, err
}

// GetBacktest is GET /api/v1/backtests/{id}.
func (c *Client) GetBacktest(id string) (map[string]any, error) {
	var out map[string]any
	err := c.get("/api/v1/backtests/"+url.PathEscape(id), &out)
	return out, err
}

// RunRollingBacktest is POST /api/v1/backtests/rolling.
func (c *Client) RunRollingBacktest(domainID, horizon string, cutoffs []string) (map[string]any, error) {
	var out map[string]any
	err := c.post("/api/v1/backtests/rolling", map[string]any{"domain_id": domainID, "horizon": horizon, "cutoffs": cutoffs}, &out)
	return out, err
}

// ReassessLessons is POST /api/v1/lessons/reassess.
func (c *Client) ReassessLessons(domainID string) (any, error) {
	var out any
	err := c.post("/api/v1/lessons/reassess", map[string]any{"domain_id": domainID}, &out)
	return out, err
}

// RunGenerality is POST /api/v1/generality.
func (c *Client) RunGenerality(body map[string]any) (map[string]any, error) {
	var out map[string]any
	if body == nil {
		body = map[string]any{}
	}
	err := c.post("/api/v1/generality", body, &out)
	return out, err
}

// ListGenerality is GET /api/v1/generality.
func (c *Client) ListGenerality() (any, error) {
	var out any
	err := c.get("/api/v1/generality", &out)
	return out, err
}

// GetGenerality is GET /api/v1/generality/{id}.
func (c *Client) GetGenerality(id string) (map[string]any, error) {
	var out map[string]any
	err := c.get("/api/v1/generality/"+url.PathEscape(id), &out)
	return out, err
}

// RunLearningCurve is POST /api/v1/learning-curves.
func (c *Client) RunLearningCurve(body map[string]any) (map[string]any, error) {
	var out map[string]any
	err := c.post("/api/v1/learning-curves", body, &out)
	return out, err
}

// ListLearningCurves is GET /api/v1/learning-curves.
func (c *Client) ListLearningCurves() (any, error) {
	var out any
	err := c.get("/api/v1/learning-curves", &out)
	return out, err
}

// GetLearningCurve is GET /api/v1/learning-curves/{id}.
func (c *Client) GetLearningCurve(id string) (map[string]any, error) {
	var out map[string]any
	err := c.get("/api/v1/learning-curves/"+url.PathEscape(id), &out)
	return out, err
}

// ResumeLearningCurve is POST /api/v1/learning-curves/{id}/resume.
func (c *Client) ResumeLearningCurve(id string) (map[string]any, error) {
	var out map[string]any
	err := c.post("/api/v1/learning-curves/"+url.PathEscape(id)+"/resume", map[string]any{}, &out)
	return out, err
}

// HoldoutSplit is GET /api/v1/domains/{id}/holdout-split.
func (c *Client) HoldoutSplit(domainID string) (map[string]any, error) {
	var out map[string]any
	err := c.get("/api/v1/domains/"+url.PathEscape(domainID)+"/holdout-split", &out)
	return out, err
}

// DiscoveryCases is GET /api/v1/domains/{id}/discovery-cases.
func (c *Client) DiscoveryCases(domainID string) (any, error) {
	var out any
	err := c.get("/api/v1/domains/"+url.PathEscape(domainID)+"/discovery-cases", &out)
	return out, err
}

// StartDiscoveryRun is POST /api/v1/discovery-runs.
func (c *Client) StartDiscoveryRun(domainID string) (map[string]any, error) {
	var out map[string]any
	err := c.post("/api/v1/discovery-runs", map[string]any{"domain_id": domainID}, &out)
	return out, err
}

// GetDiscoveryRun is GET /api/v1/discovery-runs/{id}.
func (c *Client) GetDiscoveryRun(id string) (map[string]any, error) {
	var out map[string]any
	err := c.get("/api/v1/discovery-runs/"+url.PathEscape(id), &out)
	return out, err
}

// RecordHypothesis is POST /api/v1/discovery-runs/{id}/hypotheses.
func (c *Client) RecordHypothesis(id string, body map[string]any) (map[string]any, error) {
	var out map[string]any
	err := c.post("/api/v1/discovery-runs/"+url.PathEscape(id)+"/hypotheses", body, &out)
	return out, err
}

// CloseDiscoveryRun is POST /api/v1/discovery-runs/{id}/close.
func (c *Client) CloseDiscoveryRun(id string) (map[string]any, error) {
	var out map[string]any
	err := c.post("/api/v1/discovery-runs/"+url.PathEscape(id)+"/close", map[string]any{}, &out)
	return out, err
}

// ValidatePattern is POST /api/v1/patterns/validate.
func (c *Client) ValidatePattern(body map[string]any) (map[string]any, error) {
	var out map[string]any
	err := c.post("/api/v1/patterns/validate", body, &out)
	return out, err
}

// GetPattern is GET /api/v1/patterns/{id}.
func (c *Client) GetPattern(id string) (map[string]any, error) {
	var out map[string]any
	err := c.get("/api/v1/patterns/"+url.PathEscape(id), &out)
	return out, err
}

// ListPatterns is GET /api/v1/patterns.
func (c *Client) ListPatterns() (any, error) {
	var out any
	err := c.get("/api/v1/patterns", &out)
	return out, err
}

// SubmitFinding is POST /api/v1/findings.
func (c *Client) SubmitFinding(body map[string]any) (map[string]any, error) {
	var out map[string]any
	err := c.post("/api/v1/findings", body, &out)
	return out, err
}

// GetFinding is GET /api/v1/findings/{id}.
func (c *Client) GetFinding(id string) (map[string]any, error) {
	var out map[string]any
	err := c.get("/api/v1/findings/"+url.PathEscape(id), &out)
	return out, err
}

// ListFindings is GET /api/v1/findings.
func (c *Client) ListFindings() (any, error) {
	var out any
	err := c.get("/api/v1/findings", &out)
	return out, err
}

// ReviewPattern is POST /api/v1/patterns/{id}/review.
func (c *Client) ReviewPattern(id string, body map[string]any) (map[string]any, error) {
	var out map[string]any
	err := c.post("/api/v1/patterns/"+url.PathEscape(id)+"/review", body, &out)
	return out, err
}

// PatternAudit is GET /api/v1/patterns/{id}/audit.
func (c *Client) PatternAudit(id string) (any, error) {
	var out any
	err := c.get("/api/v1/patterns/"+url.PathEscape(id)+"/audit", &out)
	return out, err
}

// MonitorPatterns is POST /api/v1/patterns/monitor.
func (c *Client) MonitorPatterns() (any, error) {
	var out any
	err := c.post("/api/v1/patterns/monitor", map[string]any{}, &out)
	return out, err
}

// ListPatternAlerts is GET /api/v1/pattern-alerts.
func (c *Client) ListPatternAlerts() (any, error) {
	var out any
	err := c.get("/api/v1/pattern-alerts", &out)
	return out, err
}

// AckPatternAlert is POST /api/v1/pattern-alerts/{id}/ack.
func (c *Client) AckPatternAlert(id string) (map[string]any, error) {
	var out map[string]any
	err := c.post("/api/v1/pattern-alerts/"+url.PathEscape(id)+"/ack", map[string]any{}, &out)
	return out, err
}

// ProveItCatalog is GET /api/v1/proveit/catalog.
func (c *Client) ProveItCatalog() (map[string]any, error) {
	var out map[string]any
	err := c.get("/api/v1/proveit/catalog", &out)
	return out, err
}

// ListProveItBaselines is GET /api/v1/proveit/baselines.
func (c *Client) ListProveItBaselines() (any, error) {
	var out any
	err := c.get("/api/v1/proveit/baselines", &out)
	return out, err
}

// RecordProveItBaseline is POST /api/v1/proveit/baselines.
func (c *Client) RecordProveItBaseline(body map[string]any) (map[string]any, error) {
	var out map[string]any
	err := c.post("/api/v1/proveit/baselines", body, &out)
	return out, err
}

// GetProveItBaseline is GET /api/v1/proveit/baselines/{id}.
func (c *Client) GetProveItBaseline(id string) (map[string]any, error) {
	var out map[string]any
	err := c.get("/api/v1/proveit/baselines/"+url.PathEscape(id), &out)
	return out, err
}

// ListProveItHoldouts is GET /api/v1/proveit/holdouts.
func (c *Client) ListProveItHoldouts() (map[string]any, error) {
	var out map[string]any
	err := c.get("/api/v1/proveit/holdouts", &out)
	return out, err
}

// FreezeProveItRelease is POST /api/v1/proveit/holdouts.
func (c *Client) FreezeProveItRelease(body map[string]any) (map[string]any, error) {
	var out map[string]any
	err := c.post("/api/v1/proveit/holdouts", body, &out)
	return out, err
}

// GetProveItHoldout is GET /api/v1/proveit/holdouts/{id}.
func (c *Client) GetProveItHoldout(id string) (map[string]any, error) {
	var out map[string]any
	err := c.get("/api/v1/proveit/holdouts/"+url.PathEscape(id), &out)
	return out, err
}

// GetProveItFDRGate is GET /api/v1/proveit/fdr-gate.
func (c *Client) GetProveItFDRGate() (any, error) {
	var out any
	err := c.get("/api/v1/proveit/fdr-gate", &out)
	return out, err
}

// RunProveItFDRGate is POST /api/v1/proveit/fdr-gate.
func (c *Client) RunProveItFDRGate(body map[string]any) (map[string]any, error) {
	var out map[string]any
	err := c.post("/api/v1/proveit/fdr-gate", body, &out)
	return out, err
}

// RunProveItReleaseGate is POST /api/v1/proveit/release-gate.
func (c *Client) RunProveItReleaseGate(body map[string]any) (map[string]any, error) {
	var out map[string]any
	err := c.post("/api/v1/proveit/release-gate", body, &out)
	return out, err
}

// ProveItDiscover is POST /api/v1/proveit/discover.
func (c *Client) ProveItDiscover(body map[string]any) (map[string]any, error) {
	var out map[string]any
	err := c.post("/api/v1/proveit/discover", body, &out)
	return out, err
}

// ListProveItScorecards is GET /api/v1/proveit/scorecards.
func (c *Client) ListProveItScorecards() (map[string]any, error) {
	var out map[string]any
	err := c.get("/api/v1/proveit/scorecards", &out)
	return out, err
}

// GetProveItScorecard is GET /api/v1/proveit/scorecard.
func (c *Client) GetProveItScorecard() (map[string]any, error) {
	var out map[string]any
	err := c.get("/api/v1/proveit/scorecard", &out)
	return out, err
}

// GetProveItScorecardVersion is GET /api/v1/proveit/scorecard/{version}.
func (c *Client) GetProveItScorecardVersion(version string) (map[string]any, error) {
	var out map[string]any
	err := c.get("/api/v1/proveit/scorecard/"+url.PathEscape(version), &out)
	return out, err
}

// GenerateProveItScorecard is POST /api/v1/proveit/scorecard.
func (c *Client) GenerateProveItScorecard(body map[string]any) (map[string]any, error) {
	var out map[string]any
	err := c.post("/api/v1/proveit/scorecard", body, &out)
	return out, err
}

// StatsBinomial is POST /api/v1/stats/binomial.
func (c *Client) StatsBinomial(k, n int) (map[string]any, error) {
	var out map[string]any
	err := c.post("/api/v1/stats/binomial", map[string]any{"k": k, "n": n}, &out)
	return out, err
}

// StatsAdjust is POST /api/v1/stats/adjust.
func (c *Client) StatsAdjust(pValues []float64, method string) (map[string]any, error) {
	var out map[string]any
	err := c.post("/api/v1/stats/adjust", map[string]any{"p_values": pValues, "method": method}, &out)
	return out, err
}

// StatsSliceSearch is POST /api/v1/stats/slice-search.
func (c *Client) StatsSliceSearch(body map[string]any) (map[string]any, error) {
	var out map[string]any
	err := c.post("/api/v1/stats/slice-search", body, &out)
	return out, err
}

// ScoreBusinessValue is POST /api/v1/business-value.
func (c *Client) ScoreBusinessValue(body map[string]any) (map[string]any, error) {
	var out map[string]any
	err := c.post("/api/v1/business-value", body, &out)
	return out, err
}

// ListBusinessValue is GET /api/v1/business-value.
func (c *Client) ListBusinessValue() (any, error) {
	var out any
	err := c.get("/api/v1/business-value", &out)
	return out, err
}

// GetBusinessValue is GET /api/v1/business-value/{id}.
func (c *Client) GetBusinessValue(id string) (map[string]any, error) {
	var out map[string]any
	err := c.get("/api/v1/business-value/"+url.PathEscape(id), &out)
	return out, err
}

// PreparePublicSubmission is POST /api/v1/benchmarks/submissions.
func (c *Client) PreparePublicSubmission(body map[string]any) (map[string]any, error) {
	var out map[string]any
	err := c.post("/api/v1/benchmarks/submissions", body, &out)
	return out, err
}

// ListPublicSubmissions is GET /api/v1/benchmarks/submissions.
func (c *Client) ListPublicSubmissions() (any, error) {
	var out any
	err := c.get("/api/v1/benchmarks/submissions", &out)
	return out, err
}

// GetPublicSubmission is GET /api/v1/benchmarks/submissions/{id}.
func (c *Client) GetPublicSubmission(id string) (map[string]any, error) {
	var out map[string]any
	err := c.get("/api/v1/benchmarks/submissions/"+url.PathEscape(id), &out)
	return out, err
}

// RecordPublicSubmissionStatus is POST /api/v1/benchmarks/submissions/{id}/status.
func (c *Client) RecordPublicSubmissionStatus(id string, body map[string]any) (map[string]any, error) {
	var out map[string]any
	err := c.post("/api/v1/benchmarks/submissions/"+url.PathEscape(id)+"/status", body, &out)
	return out, err
}

// RefreshPublicSubmissionStatus is POST /api/v1/benchmarks/status/refresh.
func (c *Client) RefreshPublicSubmissionStatus() (map[string]any, error) {
	var out map[string]any
	err := c.post("/api/v1/benchmarks/status/refresh", map[string]any{}, &out)
	return out, err
}

// IntakeChallengePack is POST /api/v1/challenges/packs.
func (c *Client) IntakeChallengePack(body map[string]any) (map[string]any, error) {
	var out map[string]any
	err := c.post("/api/v1/challenges/packs", body, &out)
	return out, err
}

// ListChallengePacks is GET /api/v1/challenges/packs.
func (c *Client) ListChallengePacks() (any, error) {
	var out any
	err := c.get("/api/v1/challenges/packs", &out)
	return out, err
}

// GetChallengePack is GET /api/v1/challenges/packs/{id}.
func (c *Client) GetChallengePack(id string) (map[string]any, error) {
	var out map[string]any
	err := c.get("/api/v1/challenges/packs/"+url.PathEscape(id), &out)
	return out, err
}

// EvaluateChallengePack is POST /api/v1/challenges/packs/{id}/evaluate.
func (c *Client) EvaluateChallengePack(id string) (map[string]any, error) {
	var out map[string]any
	err := c.post("/api/v1/challenges/packs/"+url.PathEscape(id)+"/evaluate", map[string]any{}, &out)
	return out, err
}

// ValidateDoneCriteria is POST /api/v1/done-criteria/validate.
func (c *Client) ValidateDoneCriteria(body map[string]any) (map[string]any, error) {
	var out map[string]any
	err := c.post("/api/v1/done-criteria/validate", body, &out)
	return out, err
}

// ListDoneEvaluations is GET /api/v1/done-evaluations.
func (c *Client) ListDoneEvaluations(subjectKind, subjectID string) ([]map[string]any, error) {
	var out []map[string]any
	path := "/api/v1/done-evaluations"
	query := url.Values{}
	if subjectKind != "" {
		query.Set("subject_kind", subjectKind)
	}
	if subjectID != "" {
		query.Set("subject_id", subjectID)
	}
	if encoded := query.Encode(); encoded != "" {
		path += "?" + encoded
	}
	err := c.get(path, &out)
	return out, err
}

// GetDoneEvaluation is GET /api/v1/done-evaluations/{id}.
func (c *Client) GetDoneEvaluation(id string) (map[string]any, error) {
	var out map[string]any
	err := c.get("/api/v1/done-evaluations/"+url.PathEscape(id), &out)
	return out, err
}

// EvaluateCaseDone is POST /api/v1/cases/{id}/done-criteria/evaluate.
func (c *Client) EvaluateCaseDone(caseID string) (map[string]any, error) {
	var out map[string]any
	err := c.post("/api/v1/cases/"+url.PathEscape(caseID)+"/done-criteria/evaluate", map[string]any{}, &out)
	return out, err
}

// ListReplications is GET /api/v1/replications.
func (c *Client) ListReplications(subjectKind, subjectID string) ([]map[string]any, error) {
	var out []map[string]any
	path := "/api/v1/replications"
	query := url.Values{}
	if subjectKind != "" {
		query.Set("subject_kind", subjectKind)
	}
	if subjectID != "" {
		query.Set("subject_id", subjectID)
	}
	if encoded := query.Encode(); encoded != "" {
		path += "?" + encoded
	}
	err := c.get(path, &out)
	return out, err
}

// GetReplication is GET /api/v1/replications/{id}.
func (c *Client) GetReplication(id string) (map[string]any, error) {
	var out map[string]any
	err := c.get("/api/v1/replications/"+url.PathEscape(id), &out)
	return out, err
}

// ListEvaluatorLocks is GET /api/v1/evaluator-locks.
func (c *Client) ListEvaluatorLocks(runKind string) ([]map[string]any, error) {
	var out []map[string]any
	path := "/api/v1/evaluator-locks"
	if runKind != "" {
		path += "?run_kind=" + url.QueryEscape(runKind)
	}
	err := c.get(path, &out)
	return out, err
}

// GetEvaluatorLock is GET /api/v1/evaluator-locks/{id}.
func (c *Client) GetEvaluatorLock(id string) (map[string]any, error) {
	var out map[string]any
	err := c.get("/api/v1/evaluator-locks/"+url.PathEscape(id), &out)
	return out, err
}

// ListToolTrust is GET /api/v1/tool-trust.
func (c *Client) ListToolTrust(domainID string) ([]map[string]any, error) {
	var out []map[string]any
	path := "/api/v1/tool-trust"
	if domainID != "" {
		path += "?domain_id=" + url.QueryEscape(domainID)
	}
	err := c.get(path, &out)
	return out, err
}

// ListCriticReviews is GET /api/v1/critic-reviews.
func (c *Client) ListCriticReviews(caseID string) ([]map[string]any, error) {
	var out []map[string]any
	path := "/api/v1/critic-reviews"
	if caseID != "" {
		path += "?case_id=" + url.QueryEscape(caseID)
	}
	err := c.get(path, &out)
	return out, err
}

// ListWikiSources is GET /api/v1/wiki/sources.
func (c *Client) ListWikiSources(domainID string) ([]map[string]any, error) {
	var out []map[string]any
	path := "/api/v1/wiki/sources"
	if domainID != "" {
		path += "?domain_id=" + url.QueryEscape(domainID)
	}
	err := c.get(path, &out)
	return out, err
}

// IngestWikiSource is POST /api/v1/wiki/sources.
func (c *Client) IngestWikiSource(body map[string]any) (map[string]any, error) {
	var out map[string]any
	err := c.post("/api/v1/wiki/sources", body, &out)
	return out, err
}

// GetWikiSource is GET /api/v1/wiki/sources/{id}.
func (c *Client) GetWikiSource(id string) (map[string]any, error) {
	var out map[string]any
	err := c.get("/api/v1/wiki/sources/"+url.PathEscape(id), &out)
	return out, err
}

// ListWikiPages is GET /api/v1/wiki/pages.
func (c *Client) ListWikiPages(domainID string) ([]map[string]any, error) {
	var out []map[string]any
	path := "/api/v1/wiki/pages"
	if domainID != "" {
		path += "?domain_id=" + url.QueryEscape(domainID)
	}
	err := c.get(path, &out)
	return out, err
}

// RunTriage is POST /api/v1/triage.
func (c *Client) RunTriage(body map[string]any) (map[string]any, error) {
	var out map[string]any
	err := c.post("/api/v1/triage", body, &out)
	return out, err
}

// GetTriageRun is GET /api/v1/triage/{id}.
func (c *Client) GetTriageRun(id string) (map[string]any, error) {
	var out map[string]any
	err := c.get("/api/v1/triage/"+url.PathEscape(id), &out)
	return out, err
}

// ListIntakes is GET /api/v1/intake.
func (c *Client) ListIntakes() ([]map[string]any, error) {
	var out []map[string]any
	err := c.get("/api/v1/intake", &out)
	return out, err
}

// GetIntake is GET /api/v1/intake/{id}.
func (c *Client) GetIntake(id string) (map[string]any, error) {
	var out map[string]any
	err := c.get("/api/v1/intake/"+url.PathEscape(id), &out)
	return out, err
}

// ConfirmIntake is POST /api/v1/intake/{id}/confirm.
func (c *Client) ConfirmIntake(id string, body map[string]any) (map[string]any, error) {
	var out map[string]any
	err := c.post("/api/v1/intake/"+url.PathEscape(id)+"/confirm", body, &out)
	return out, err
}

// GetCriticReview is GET /api/v1/critic-reviews/{id}.
func (c *Client) GetCriticReview(id string) (map[string]any, error) {
	var out map[string]any
	err := c.get("/api/v1/critic-reviews/"+url.PathEscape(id), &out)
	return out, err
}

// ApproveCriticReview is POST /api/v1/critic-reviews/{id}/approve.
func (c *Client) ApproveCriticReview(id string) (map[string]any, error) {
	var out map[string]any
	err := c.post("/api/v1/critic-reviews/"+url.PathEscape(id)+"/approve", map[string]any{}, &out)
	return out, err
}

// PutWikiPage is POST /api/v1/wiki/pages.
func (c *Client) PutWikiPage(body map[string]any) (map[string]any, error) {
	var out map[string]any
	err := c.post("/api/v1/wiki/pages", body, &out)
	return out, err
}

// GetWikiPage is GET /api/v1/wiki/pages/{id}.
func (c *Client) GetWikiPage(id string) (map[string]any, error) {
	var out map[string]any
	err := c.get("/api/v1/wiki/pages/"+url.PathEscape(id), &out)
	return out, err
}

// LintWikiPage is POST /api/v1/wiki/pages/{id}/lint.
func (c *Client) LintWikiPage(id string) (map[string]any, error) {
	var out map[string]any
	err := c.post("/api/v1/wiki/pages/"+url.PathEscape(id)+"/lint", map[string]any{}, &out)
	return out, err
}

// WikiAnswer is POST /api/v1/wiki/answer.
func (c *Client) WikiAnswer(body map[string]any) (map[string]any, error) {
	var out map[string]any
	err := c.post("/api/v1/wiki/answer", body, &out)
	return out, err
}

// ChallengePlan is GET /api/v1/challenges/plan.
func (c *Client) ChallengePlan() (map[string]any, error) {
	var out map[string]any
	err := c.get("/api/v1/challenges/plan", &out)
	return out, err
}

// RenderReport is POST /api/v1/reports/render and returns self-contained HTML.
func (c *Client) RenderReport(kind string, data map[string]any) (string, error) {
	raw, _, err := c.doRaw(http.MethodPost, "/api/v1/reports/render", map[string]any{"kind": kind, "data": data}, "text/html")
	return string(raw), err
}

// GetFindingReport is GET /api/v1/findings/{id}/report.
func (c *Client) GetFindingReport(id string) (string, error) {
	raw, _, err := c.doRaw(http.MethodGet, "/api/v1/findings/"+url.PathEscape(id)+"/report", nil, "text/html")
	return string(raw), err
}

// GetPatternReport is GET /api/v1/patterns/{id}/report.
func (c *Client) GetPatternReport(id string) (string, error) {
	raw, _, err := c.doRaw(http.MethodGet, "/api/v1/patterns/"+url.PathEscape(id)+"/report", nil, "text/html")
	return string(raw), err
}

// GetScorecardReport is GET /api/v1/proveit/scorecard/report.
func (c *Client) GetScorecardReport(version string) (string, error) {
	path := "/api/v1/proveit/scorecard/report"
	if strings.TrimSpace(version) != "" && version != "latest" {
		path = "/api/v1/reports/scorecard/" + url.PathEscape(version)
	}
	raw, _, err := c.doRaw(http.MethodGet, path, nil, "text/html")
	return string(raw), err
}

// GetEvaluationReport is GET /api/v1/evaluations/{id}/report.
func (c *Client) GetEvaluationReport(id string) (string, error) {
	raw, _, err := c.doRaw(http.MethodGet, "/api/v1/evaluations/"+url.PathEscape(id)+"/report", nil, "text/html")
	return string(raw), err
}

// MetricsText is GET /metrics.
func (c *Client) MetricsText() (string, error) {
	target, err := c.url("/metrics")
	if err != nil {
		return "", err
	}
	req, err := http.NewRequest(http.MethodGet, target, nil)
	if err != nil {
		return "", err
	}
	if c.Token != "" {
		req.Header.Set("Authorization", "Bearer "+c.Token)
	}
	resp, err := c.http().Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		return "", err
	}
	if resp.StatusCode >= 300 {
		return "", fmt.Errorf("metrics HTTP %d", resp.StatusCode)
	}
	return string(raw), nil
}
