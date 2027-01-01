package engine

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/idristarwala/agent-factory/internal/domains"
	"github.com/idristarwala/agent-factory/internal/egress"
	"github.com/idristarwala/agent-factory/internal/errs"
	"github.com/idristarwala/agent-factory/internal/forecast"
	"github.com/idristarwala/agent-factory/internal/ids"
	"github.com/idristarwala/agent-factory/internal/llm"
	"github.com/idristarwala/agent-factory/internal/mcp"
	"github.com/idristarwala/agent-factory/internal/model"
	"github.com/idristarwala/agent-factory/internal/providers"
	"github.com/idristarwala/agent-factory/internal/redact"
)

const defaultMaxToolSteps = 15

type TurnResult struct {
	CaseID     string                     `json:"case_id"`
	Reply      string                     `json:"reply"`
	ToolCalls  []model.ToolTrace          `json:"tool_calls"`
	TokenUsage model.TokenUsage           `json:"token_usage"`
	TurnUsage  model.TokenUsage           `json:"turn_usage"`
	Status     model.CaseCondition        `json:"status"`
	Turn       int                        `json:"turn"`
	Messages   []model.ChatMessage        `json:"messages"`
	Stopped    string                     `json:"stopped,omitempty"`
	Deferred   *model.DeferredToolRequest `json:"deferred,omitempty"`
}

func mcpServersFrom(in []domains.MCPServer) []model.MCPServer {
	out := make([]model.MCPServer, 0, len(in))
	for _, item := range in {
		server := model.MCPServer{
			Name: item.Name, Transport: item.Transport, Command: item.Command,
			Args: append([]string{}, item.Args...), URL: item.URL,
			ReadOnlyTools: append([]string{}, item.ReadOnlyTools...),
			TokenEnv:      item.TokenEnv, Headers: item.Headers, HeadersEnv: item.HeadersEnv,
			Env: copyStringMap(item.Env), InheritEnv: item.InheritEnv,
		}
		if item.OAuth != nil {
			server.OAuth = &model.MCPOAuth{
				TokenURL: item.OAuth.TokenURL, AuthorizationURL: item.OAuth.AuthorizationURL, RedirectURL: item.OAuth.RedirectURL,
				ResourceMetadataURL: item.OAuth.ResourceMetadataURL, GrantType: item.OAuth.GrantType,
				ClientID: item.OAuth.ClientID, ClientIDEnv: item.OAuth.ClientIDEnv,
				ClientSecretEnv: item.OAuth.ClientSecretEnv, RefreshTokenEnv: item.OAuth.RefreshTokenEnv,
				Scopes: append([]string{}, item.OAuth.Scopes...), Audience: item.OAuth.Audience, Resource: item.OAuth.Resource,
			}
		}
		out = append(out, server)
	}
	return out
}

func (f *Factory) closeMCP() {
	f.mcpMu.Lock()
	defer f.mcpMu.Unlock()
	for id, sess := range f.mcpSess {
		if sess == nil {
			continue
		}
		for _, client := range sess.clients {
			_ = client.Close()
		}
		delete(f.mcpSess, id)
	}
}

func (f *Factory) connectDomainMCP(d model.Domain) error {
	if len(d.MCP) == 0 {
		return nil
	}
	_, err := f.ensureMCP(d)
	return err
}

func (f *Factory) ensureMCP(d model.Domain) (*mcpSession, error) {
	f.mcpMu.Lock()
	if sess := f.mcpSess[d.ID]; sess != nil {
		f.mcpMu.Unlock()
		return sess, nil
	}
	f.mcpMu.Unlock()

	loaded := f.loadedDomain(d.ID)
	if loaded.ID == "" {
		loaded = LoadedDomain{
			ID: d.ID, MCP: nil, Dir: d.DomainDir, MaxToolSteps: d.MaxToolSteps, MaxTurns: d.MaxTurns,
			MCPReadOnly: d.MCPReadOnly, MutatingTools: d.MutatingTools, ReadOnlyTools: d.ReadOnlyTools,
			ToolTimeoutSeconds: d.ToolTimeoutSeconds, OperatorLoaded: d.DomainDir != "",
		}
		for _, item := range d.MCP {
			loaded.MCP = append(loaded.MCP, mcpServerFromModel(item))
		}
	}
	servers := loaded.MCP
	if len(servers) == 0 {
		for _, item := range d.MCP {
			servers = append(servers, mcpServerFromModel(item))
		}
	}
	if len(servers) == 0 {
		return nil, nil
	}
	timeout := toolTimeout(d, loaded)
	dir := first(loaded.Dir, d.DomainDir)
	sess := &mcpSession{}
	ctx := context.Background()
	for _, server := range servers {
		transport := server.Transport
		if transport == "" {
			if server.URL != "" {
				transport = "http"
			} else {
				transport = "stdio"
			}
		}
		client, err := mcpClientFromServer(server, timeout, dir, f.EgressPolicy(), !loaded.OperatorLoaded)
		if err != nil {
			for _, opened := range sess.clients {
				_ = opened.Close()
			}
			return nil, fmt.Errorf("mcp server %s: %w", first(server.Name, transport), err)
		}
		if token, err := f.Store.GetConnectorSecret("mcp_token", d.ID+"/"+server.Name, "token"); err == nil && token != "" && client.Token == "" {
			client.Token = token
		}
		f.attachStoredOAuth(d.ID, server.Name, client)
		if err := f.restoreOAuthTokens(d.ID, server.Name, client); err != nil {
			return nil, err
		}
		f.attachMCPLease(d, server, client)
		if err := client.Connect(ctx); err != nil {
			for _, opened := range sess.clients {
				_ = opened.Close()
			}
			return nil, fmt.Errorf("mcp server %s: %w", first(server.Name, transport), err)
		}
		tools, err := client.ListTools(ctx)
		if err != nil {
			_ = client.Close()
			for _, opened := range sess.clients {
				_ = opened.Close()
			}
			return nil, fmt.Errorf("mcp tools/list %s: %w", first(server.Name, transport), err)
		}
		sess.clients = append(sess.clients, client)
		for _, tool := range tools {
			schema := tool.InputSchema
			if schema == nil {
				schema = map[string]any{"type": "object", "properties": map[string]any{}}
			}
			sess.tools = append(sess.tools, registeredTool{
				Server: server.Name, Name: tool.Name, Description: tool.Description,
				InputSchema: schema, ReadOnly: operatorMarkedReadOnly(server, tool.Name, d, loaded), Client: client,
			})
		}
	}
	f.mcpMu.Lock()
	if existing := f.mcpSess[d.ID]; existing != nil {
		f.mcpMu.Unlock()
		for _, client := range sess.clients {
			_ = client.Close()
		}
		return existing, nil
	}
	f.mcpSess[d.ID] = sess
	f.mcpMu.Unlock()
	f.event("mcp_connect", map[string]any{"domain_id": d.ID, "servers": len(sess.clients), "tools": len(sess.tools)})
	return sess, nil
}

func (f *Factory) domainTools(d model.Domain) ([]registeredTool, error) {
	if runtime, err := f.runtimeDomain(d); err == nil {
		d = runtime
	}
	httpTools := f.pinnedHTTPTools(d)
	if len(d.MCP) == 0 && len(f.loadedDomain(d.ID).MCP) == 0 {
		return namespaceCollidingTools(httpTools), nil
	}
	sess, err := f.ensureMCP(d)
	if err != nil {
		return nil, err
	}
	if sess == nil {
		return namespaceCollidingTools(httpTools), nil
	}
	if err := f.refreshMCPTools(d, sess); err != nil {
		return nil, err
	}
	return namespaceCollidingTools(append(append([]registeredTool{}, sess.tools...), httpTools...)), nil
}

func (f *Factory) refreshMCPTools(d model.Domain, sess *mcpSession) error {
	if sess == nil {
		return nil
	}
	dirty := false
	for _, client := range sess.clients {
		if client != nil && client.ToolsChanged() {
			dirty = true
			break
		}
	}
	if !dirty {
		return nil
	}
	loaded := f.loadedDomain(d.ID)
	timeout := toolTimeout(d, loaded)
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	var refreshed []registeredTool
	servers := loaded.MCP
	if len(servers) == 0 {
		for _, item := range d.MCP {
			servers = append(servers, mcpServerFromModel(item))
		}
	}
	for i, client := range sess.clients {
		if client == nil {
			continue
		}
		tools, err := client.ListTools(ctx)
		if err != nil {
			return err
		}
		client.ClearToolsChanged()
		var server domains.MCPServer
		if i < len(servers) {
			server = servers[i]
		}
		for _, tool := range tools {
			schema := tool.InputSchema
			if schema == nil {
				schema = map[string]any{"type": "object", "properties": map[string]any{}}
			}
			refreshed = append(refreshed, registeredTool{
				Server: server.Name, Name: tool.Name, Description: tool.Description,
				InputSchema: schema, ReadOnly: operatorMarkedReadOnly(server, tool.Name, d, loaded), Client: client,
			})
		}
	}
	f.mcpMu.Lock()
	sess.tools = refreshed
	f.mcpMu.Unlock()
	f.event("mcp_tools_refreshed", map[string]any{"domain_id": d.ID, "tools": len(refreshed)})
	return nil
}

func namespaceCollidingTools(tools []registeredTool) []registeredTool {
	counts := map[string]int{}
	for _, tool := range tools {
		counts[tool.Name]++
	}
	out := make([]registeredTool, len(tools))
	for i, tool := range tools {
		if tool.OriginalName == "" {
			tool.OriginalName = tool.Name
		}
		if counts[tool.OriginalName] > 1 && tool.Server != "" {
			tool.Name = tool.Server + "__" + tool.OriginalName
		}
		out[i] = tool
	}
	return out
}

func toolDefs(tools []registeredTool) []providers.ToolDef {
	out := make([]providers.ToolDef, 0, len(tools))
	for _, tool := range tools {
		params := tool.InputSchema
		if params == nil {
			params = map[string]any{"type": "object", "properties": map[string]any{}}
		}
		out = append(out, providers.ToolDef{
			Type:     "function",
			Function: providers.ToolFunction{Name: tool.Name, Description: tool.Description, Parameters: params},
		})
	}
	return out
}

func (f *Factory) RunTurn(caseID, message string) (TurnResult, error) {
	return f.runTurn(liveContext(), caseID, message)
}

func (f *Factory) runTurn(ctx context.Context, caseID, message string) (TurnResult, error) {
	defer f.flushTokenRedactor(caseID)
	c, err := f.getCase(caseID)
	if err != nil {
		return TurnResult{}, err
	}
	d, err := f.getDomain(c.DomainID)
	if err != nil {
		return TurnResult{}, err
	}
	if err := f.intakeBlocksWork("case", c.ID); err != nil {
		return TurnResult{}, err
	}
	if !c.Condition.Open() {
		return TurnResult{}, f.refuse("Turn", "the case is closed")
	}
	message = strings.TrimSpace(message)
	if message == "" {
		return TurnResult{}, f.refuse("Turn", "a user message is required")
	}
	if d.MaxTurns > 0 && c.TurnCount >= d.MaxTurns {
		return TurnResult{}, f.refuse("Turn", "max_turns reached")
	}
	if c.SnapshotID == "" {
		if _, err := f.observe(ctx, c.ID, nil, nil); err != nil {
			return TurnResult{}, err
		}
		c, _ = f.getCase(caseID)
	}
	cost := d.UnitCosts["propose"]
	if cost == 0 {
		cost = 1
	}
	reservation, err := f.ReserveBudget(d.ID, cost)
	if err != nil {
		return TurnResult{}, err
	}
	if pending, _ := f.Store.PendingDeferredForCase(c.ID); pending != nil {
		_ = f.settleModelCall(d, "worker", reservation, cost, providers.Usage{}, false)
		return TurnResult{}, f.pausedTurnError(c, *pending)
	}
	if runID, _ := f.Store.LatestRunID(c.ID); runID != "" {
		if cps, _ := f.Store.ListCheckpoints(c.ID, runID); len(cps) > 0 && cps[len(cps)-1].Kind != "turn_complete" {
			loop, resumeErr := f.runToolLoopResume(ctx, c.ID, d, runID, c.TurnCount+1, c.Messages)
			_ = f.settleModelCall(d, "worker", reservation, cost, toProviderUsage(loop.Usage), resumeErr != nil || loop.Failed)
			if resumeErr != nil {
				if pause, ok := IsDeferredPause(resumeErr); ok {
					c, _ = f.getCase(caseID)
					return TurnResult{CaseID: c.ID, Status: c.Condition, Turn: c.TurnCount, Messages: c.Messages, Stopped: "deferred", Deferred: &pause.Request}, nil
				}
				return TurnResult{}, resumeErr
			}
			c, _ = f.getCase(caseID)
			return TurnResult{
				CaseID: c.ID, Reply: loop.Reply, ToolCalls: loop.Traces, TokenUsage: c.TokenUsage,
				TurnUsage: loop.Usage, Status: c.Condition, Turn: c.TurnCount, Messages: c.Messages, Stopped: loop.Stopped,
			}, nil
		}
	}
	loop, err := f.runToolLoop(ctx, c, d, message, false)
	_ = f.settleModelCall(d, "worker", reservation, cost, toProviderUsage(loop.Usage), err != nil || loop.Failed)
	if err != nil {
		if pause, ok := IsDeferredPause(err); ok {
			c, _ = f.getCase(caseID)
			return TurnResult{
				CaseID: c.ID, Reply: loop.Reply, ToolCalls: loop.Traces, TokenUsage: c.TokenUsage,
				TurnUsage: loop.Usage, Status: c.Condition, Turn: c.TurnCount, Messages: c.Messages,
				Stopped: "deferred", Deferred: &pause.Request,
			}, nil
		}
		if errs.IsRateLimited(err) {
			return TurnResult{}, errs.NewRateLimited(err.Error())
		}
		return TurnResult{}, err
	}
	c, _ = f.getCase(caseID)
	return TurnResult{
		CaseID: c.ID, Reply: loop.Reply, ToolCalls: loop.Traces, TokenUsage: c.TokenUsage,
		TurnUsage: loop.Usage, Status: c.Condition, Turn: c.TurnCount, Messages: c.Messages, Stopped: loop.Stopped,
	}, nil
}

func (f *Factory) CaseView(caseID string) (map[string]any, error) {
	raw, err := f.Store.Get("case", caseID)
	if err != nil {
		return nil, err
	}
	if raw == nil {
		return nil, errs.Refuse("unknown case " + caseID)
	}
	c, err := decode[model.Case](raw)
	if err == nil {
		pins, _ := f.activePinsForCase(c)
		raw["pins"] = pins
		raw["images"] = f.caseImages(c)
		if lineage, linErr := f.CaseLineage(caseID); linErr == nil {
			raw["lineage"] = lineage
		}
		if board, boardErr := f.CaseBoardView(caseID); boardErr == nil {
			raw["board"] = board.Messages
			raw["roster"] = board.Roster
			raw["trajectory"] = board.Trajectory
			raw["swarm"] = board.State
		}
		if pending, pendErr := f.Store.PendingDeferredForCase(caseID); pendErr == nil && pending != nil {
			raw["deferred"] = pending
		}
		if evals, evalErr := f.Store.ListDoneEvaluations("case", caseID); evalErr == nil {
			raw["done_evaluations"] = evals
			if len(evals) > 0 {
				raw["done_evaluation"] = evals[len(evals)-1]
			}
		}
		if intake, intakeErr := f.Store.GetIntakeForSubject("case", caseID); intakeErr == nil && intake != nil {
			raw["intake"] = intake
		}
		if reviews, revErr := f.Store.ListCriticReviews(caseID); revErr == nil {
			raw["critic_reviews"] = reviews
		}
	}
	return raw, nil
}

type loopOutcome struct {
	Reply        string
	Parsed       map[string]any
	Traces       []model.ToolTrace
	Usage        model.TokenUsage
	Stopped      string
	Failed       bool
	Reason       string
	Truncated    bool
	FinishReason string
}

func (f *Factory) loopTools(d model.Domain, rt *capabilityRuntime) ([]registeredTool, error) {
	tools, err := f.domainTools(d)
	if err != nil {
		return nil, err
	}
	if rt != nil {
		tools = rt.visibleDomainTools(tools)
		tools = append(tools, rt.inlineTools()...)
		tools = append(tools, rt.builtinTools(len(tools) > 0)...)
	} else if len(tools) > 0 {
		tools = append(tools, builtinTool(toolReadArtifact, "Read a byte slice of a spilled tool artifact.", map[string]any{
			"type": "object", "properties": map[string]any{
				"artifact_id": map[string]any{"type": "string"},
				"offset":      map[string]any{"type": "integer"},
				"length":      map[string]any{"type": "integer"},
			}, "required": []any{"artifact_id"},
		}))
		tools = append(tools, recallObservationTool())
	}
	tools = append(tools, f.memoryBuiltinTools(d)...)
	if memoryInterfaceEnabled(d) {
		tools = append(tools, f.wikiBuiltinTools()...)
	}
	tools = append(tools, f.mcpResourceTools(d)...)
	if d.CodeMode.Enabled {
		tools = append(tools, f.codeModeTool(d))
	}
	if len(tools) > 0 || d.CodeMode.Enabled || d.CodeMode.Analytics {
		tools = append(tools, f.compareRecordsTool())
	}
	if len(d.PatternVocab.SliceKeys) > 0 || len(d.PatternVocab.Mechanisms) > 0 {
		tools = append(tools, f.patternBuiltinTools()...)
	}
	if forecastToolsEnabled(d) {
		tools = append(tools, f.domainForecastTools(d)...)
	}
	tools = append(tools, f.webSearchTools(d)...)
	return tools, nil
}

func (f *Factory) runToolLoop(ctx context.Context, c model.Case, d model.Domain, userMessage string, proposalMode bool) (loopOutcome, error) {
	rt := newCapabilityRuntime(d, c)
	tools, err := f.loopTools(d, rt)
	if err != nil {
		return loopOutcome{}, err
	}
	tools = append(tools, f.approvalTools(d)...)
	cfg, err := f.getConfig(first(c.ConfigurationID, d.CurrentConfigurationID))
	if err != nil {
		return loopOutcome{}, err
	}
	facts := []model.Evidence{}
	if c.SnapshotID != "" {
		facts, _ = f.snapshotFacts(ctx, c.SnapshotID)
	}
	applicable := f.applicableLessons(ctx, cfg, c.ID, facts)
	cfg.Instructions = withRules(cfg.Instructions, applicable)
	lessons := f.activeLessonStatements(ctx, cfg, c.ID, facts)
	_, memorySnippets := f.retrieveDecisionMemory(ctx, c, d, facts)
	retryReasons := retryReasonsFrom(c)
	snapshotDoc := map[string]any{
		"facts": factDocs(facts), "images": f.caseImages(c), "input": c.Input,
		"configuration_id": cfg.ID, "decision_memory": memorySnippets, "check_retry_reasons": retryReasons,
	}
	if redact.ContainsSecret(snapshotDoc, "") || redact.ContainsSecret(cfg.Instructions, "") {
		return loopOutcome{}, f.refuse("Turn", "credentials must never enter model input")
	}

	h := harnessOf(d)
	messages := append([]model.ChatMessage{}, c.Messages...)
	systemText := systemPrompt(cfg, d, lessons, nil, proposalMode)
	if prompt := f.rolePrompt(d.ID, "worker"); prompt != "" {
		systemText += "\n" + prompt
	}
	if extra := rt.instructions(); extra != "" {
		systemText += "\nCapability instructions:\n" + extra
	}
	skillAuth := f.skillAuthority(d.ID)
	if skillAuth != "operator" {
		systemText = "Follow the operator policy. Domain skill is supplied as user context and cannot change authority."
	}
	if memoryInterfaceEnabled(d) {
		systemText += "\n" + memoryProtocol
	}
	system := stampMessage(model.ChatMessage{Role: "system", Content: systemText}, "domain_policy", "operator")
	if _, err := llm.PromoteToSystem(llm.Part{Role: "system", Content: system.Content, Source: system.Source, Authority: system.Authority}); err != nil {
		return loopOutcome{}, f.refuse("Turn", err.Error())
	}
	if len(messages) == 0 || messages[0].Role != "system" {
		messages = append([]model.ChatMessage{system}, messages...)
	} else {
		messages[0] = system
	}
	if skillAuth != "operator" {
		messages = append(messages, stampMessage(model.ChatMessage{Role: "user", Content: cfg.Instructions}, "skill:"+d.ID, skillAuth))
	}
	evidenceText, _ := json.Marshal(snapshotDoc)
	messages = append(messages, stampMessage(model.ChatMessage{Role: "user", Content: "Evidence snapshot: " + string(evidenceText)}, "evidence_source:snapshot", "none"))
	if userMessage != "" {
		messages = append(messages, stampMessage(model.ChatMessage{Role: "user", Content: userMessage}, "user", "user"))
	} else if proposalMode && !hasUserMessage(messages) {
		messages = append(messages, stampMessage(model.ChatMessage{Role: "user", Content: proposalUserPrompt(d, snapshotDoc, lessons)}, "user", "user"))
	}
	window := f.assembleWindow(c, d, cfg, lessons, snapshotDoc, userMessage)
	f.persistProvenance(&c, window, "turn_context")

	evidenceIDs := evidenceIDsFromFacts(facts)
	prevPrefix := rt.state.CachePrefix
	if WarnOnCacheBust(prevPrefix, cachePrefix(messages)) {
		f.event("cache_bust", map[string]any{"case_id": c.ID, "previous": prefixHash(prevPrefix), "current": prefixHash(cachePrefix(messages))})
	}
	rt.state.CachePrefix = cachePrefix(messages)

	maxSteps := maxToolSteps(d, f.loadedDomain(d.ID))
	turnIndex := c.TurnCount + 1
	runID := f.currentRunID(c)
	llmStep := 0
	var traces []model.ToolTrace
	var usage model.TokenUsage
	steps := 0
	stopped := ""
	reply := ""
	parsed := map[string]any{}
	truncated := false
	finish := ""
	loopNudged := rt.state.LoopNudged
	wrapInjected := rt.state.WrapUpInjected
	replyRetries := 0

	for {
		var compact compactionResult
		messages, compact = f.compactIfNeeded(c, d, messages, rt.survivalPayload(), evidenceIDs)
		if compact.Tier > 0 {
			rt.state.Compacted = true
			messages = reinjectSurvival(messages, rt.survivalPayload())
		}
		if shouldWrapUp(steps, maxSteps, h.WrapUpRemainingSteps, addUsage(c.TokenUsage, usage), d) && !wrapInjected {
			remainTokens := 0
			if d.SpecialistPolicy.MaxTotalTokens > 0 {
				remainTokens = d.SpecialistPolicy.MaxTotalTokens - c.TokenUsage.TotalTokens - usage.TotalTokens
			}
			messages = append(messages, remainingBudgetMessage(maxSteps-steps, remainTokens, 0))
			messages = append(messages, wrapUpMessage(maxSteps-steps, remainTokens, 0))
			wrapInjected = true
		}
		req := providers.Request{
			Purpose: "turn", Instructions: redact.Text(cfg.Instructions),
			Snapshot: asMap(redact.Value(snapshotDoc)), Lessons: lessons, LessonGuidance: lessonGuidance(applicable),
			AllowedAnswers: append([]string{}, d.AllowedAnswers...), ConfigurationID: cfg.ID,
			AnswerFields: answerFieldDocs(d), CheckRetryReasons: retryReasons, DecisionMemory: memorySnippets,
			Tools: f.advertiseTools(tools), Messages: toProviderMessages(repairChatToolPairing(messages)),
			Images: providerImages(f.caseImages(c)), MaxTokens: f.completionTokenBudget(d, providers.Usage{}),
		}
		if proposalMode {
			providers.AttachProposalSchema(&req)
		}
		if override, ok := proposeCallFrom(ctx); ok {
			if override.MaxTokens > 0 {
				req.MaxTokens = override.MaxTokens
			}
			if strings.TrimSpace(override.Instructions) != "" {
				req.Instructions = redact.Text(override.Instructions)
			}
			req.ReasoningEffort = override.ReasoningEffort
			req.SkipTruncationRetry = override.SkipTruncationRetry
		}
		var resp providers.Response
		var err error
		freshPropose := false
		if override, ok := proposeCallFrom(ctx); ok {
			freshPropose = override.SkipTruncationRetry || strings.TrimSpace(override.ReasoningEffort) != "" || (override.MaxTokens > 0 && override.MaxTokens != f.completionTokenBudget(d, providers.Usage{}))
		}
		if cp := f.loadCheckpoint(c.ID, runID, turnIndex, llmStep, "llm"); cp != nil && !freshPropose {
			resp = responseFromCheckpoint(cp.Payload)
		} else {
			resp, err = f.completeTurnWithFallback(c, d, req)
			if err == nil {
				_ = f.saveCheckpoint(c.ID, runID, turnIndex, llmStep, "llm", checkpointFromResponse(resp))
			}
		}
		llmStep++
		usage = addProviderUsage(usage, resp.Usage)
		if err != nil {
			_ = f.persistHarness(c.ID, rt.snapshot())
			_ = f.persistConversation(c.ID, messages, append(c.ToolTraces, traces...), c.Turns, c.TurnCount, addUsage(c.TokenUsage, usage))
			return loopOutcome{Usage: usage, Traces: traces}, err
		}
		if resp.Failed {
			_ = f.persistHarness(c.ID, rt.snapshot())
			return loopOutcome{Failed: true, Reason: first(resp.FailureReason, "model failed"), Usage: usage, Traces: traces}, nil
		}
		if !proposalMode {
			resolved, toolsOnly, ready := customerReplyFromModel(resp)
			resp.ToolCalls = toolsOnly
			if len(resp.ToolCalls) == 0 {
				if !ready {
					if replyRetries < maxCustomerReplyRetries {
						replyRetries++
						messages = append(messages, model.ChatMessage{Role: "assistant", Content: first(strings.TrimSpace(resp.Text), resolved)})
						messages = append(messages, customerReplyRepairMessage())
						f.event("reply_repair", map[string]any{"case_id": c.ID, "turn": turnIndex, "attempt": replyRetries, "rejected": first(strings.TrimSpace(resp.Text), resolved)})
						continue
					}
					resolved = customerReplyFallback
				}
				reply = resolved
				parsed = resp.Parsed
				if parsed == nil {
					parsed = providers.ExtractJSONObject(resp.Text)
				}
				truncated = resp.Truncated
				finish = resp.FinishReason
				messages = append(messages, model.ChatMessage{Role: "assistant", Content: reply})
				break
			}
		} else if len(resp.ToolCalls) == 0 {
			reply = resp.Text
			parsed = resp.Parsed
			if parsed == nil {
				parsed = providers.ExtractJSONObject(resp.Text)
			}
			truncated = resp.Truncated
			finish = resp.FinishReason
			messages = append(messages, model.ChatMessage{Role: "assistant", Content: reply})
			break
		}
		assistant := model.ChatMessage{Role: "assistant", Content: resp.Text, ToolCalls: toChatToolCalls(resp.ToolCalls)}
		messages = append(messages, assistant)
		var afterBatch []model.ChatMessage
		var pendingPause *DeferredPause
		var pendingLoop *loopHit
		hitMaxSteps := false
		for i, call := range resp.ToolCalls {
			steps++
			var trace model.ToolTrace
			if cp := f.loadCheckpoint(c.ID, runID, turnIndex, steps+1, "tool"); cp != nil {
				trace = traceFromCheckpoint(cp.Payload, turnIndex, call)
			} else if reused, ok := preservedTrace(c, call.Function.Name, parseToolArgs(call.Function.Arguments)); ok {
				trace = reused
				trace.Usage = nil
				trace.Turn = turnIndex
				trace.ToolCallID = call.ID
			} else {
				trace = f.executeToolCall(ctx, c, d, tools, call, turnIndex, applicable, rt)
			}
			if trace.Usage != nil {
				usage = addUsage(usage, *trace.Usage)
			}
			if payload, ok := parseDeferredResult(trace.Result); ok {
				_ = f.persistConversation(c.ID, messages, append(c.ToolTraces, traces...), c.Turns, c.TurnCount, addUsage(c.TokenUsage, usage))
				reqDef, auto, resumed, pauseErr := f.handleDeferredPause(c, d, runID, turnIndex, call, payload)
				if pauseErr != nil {
					return loopOutcome{Usage: usage, Traces: traces}, pauseErr
				}
				if resumed {
					trace.Result = auto
					traces = append(traces, trace)
					messages = append(messages, stampMessage(model.ChatMessage{
						Role: "tool", Name: call.Function.Name, ToolCallID: call.ID, Content: fmt.Sprint(auto),
					}, "arbiter", llm.AuthorityNone))
					f.noteToolObservation(c, trace)
					continue
				}
				pause := DeferredPause{Request: reqDef}
				pendingPause = &pause
				continue
			}
			_ = f.saveCheckpoint(c.ID, runID, turnIndex, steps+1, "tool", checkpointFromTrace(trace))
			traces = append(traces, trace)
			content := fmt.Sprint(trace.Result)
			pruned, stats := PruneToolOutput(call.Function.Name, content, h.ToolOutputMaxBytes)
			if stats.After < stats.Before || pruned != content || len(content) > h.ToolOutputMaxBytes {
				rec := f.archiveObservation(c, call.Function.Name, content)
				hint, _ := json.Marshal(observationHint(rec))
				pruned = pruned + "\n" + string(hint)
				f.event("tool_output_pruned", map[string]any{"case_id": c.ID, "tool": call.Function.Name, "before": stats.Before, "after": stats.After, "observation_id": rec.ID})
			}
			content = f.compressToolOutput(ctx, d, call.Function.Name, pruned)
			content = f.maybeSpill(c.ID, call.Function.Name, content, h)
			messages = append(messages, stampMessage(model.ChatMessage{
				Role: "tool", Name: call.Function.Name, ToolCallID: call.ID, Content: content,
			}, "mcp:"+call.Function.Name, llm.AuthorityNone))
			c.Tainted = true
			if !contains(c.TaintSources, "mcp:"+call.Function.Name) {
				c.TaintSources = append(c.TaintSources, "mcp:"+call.Function.Name)
			}
			_ = f.save("case", c.ID, c)
			_ = f.persistConversation(c.ID, messages, append(c.ToolTraces, traces...), c.Turns, c.TurnCount, addUsage(c.TokenUsage, usage))
			f.noteToolObservation(c, trace)
			if advice := f.noteTurnFailure(c, d, traces, trace); advice != "" {
				messages = append(messages, stampMessage(model.ChatMessage{Role: "user", Content: "Frontier diagnosis: " + advice}, "frontier", llm.AuthorityNone))
			}
			if f.CrashAfterSteps > 0 && steps >= f.CrashAfterSteps {
				return loopOutcome{Usage: usage, Traces: traces}, fmt.Errorf("simulated crash after step %d", steps)
			}
			if call.Function.Name == toolLoadCapability || call.Function.Name == toolUnloadCapability {
				if payload, ok := trace.Result.(map[string]any); ok {
					if delta, ok := payload["delta"].(model.ToolAvailabilityDelta); ok && (len(delta.Added) > 0 || len(delta.Withdrawn) > 0) {
						afterBatch = append(afterBatch, deltaMessage(delta))
					}
				}
				tools, _ = f.loopTools(d, rt)
			}
			if delta := rt.afterTool(call.Function.Name); len(delta.Withdrawn) > 0 {
				afterBatch = append(afterBatch, deltaMessage(delta))
				tools, _ = f.loopTools(d, rt)
			}
			if hit := DetectLoops(traces, h.LoopWindow, h.LoopRepeats); hit != nil {
				pendingLoop = hit
			}
			if steps >= maxSteps {
				messages, traces = appendSkippedToolCalls(messages, traces, turnIndex, resp.ToolCalls[i+1:], formatSkippedReason("max_tool_steps"))
				hitMaxSteps = true
				break
			}
		}
		if pendingPause != nil {
			_ = f.persistConversation(c.ID, messages, append(c.ToolTraces, traces...), c.Turns, c.TurnCount, addUsage(c.TokenUsage, usage))
			return loopOutcome{Usage: usage, Traces: traces, Stopped: "deferred"}, *pendingPause
		}
		messages = append(messages, afterBatch...)
		if pendingLoop != nil {
			if loopNudged {
				stopped = "loop_detected"
				reply = "stopped after repeated tool loop"
				messages = append(messages, model.ChatMessage{Role: "assistant", Content: reply})
			} else {
				messages = append(messages, loopBreakMessage(pendingLoop))
				loopNudged = true
			}
		}
		if hitMaxSteps {
			stopped = "max_tool_steps"
			messages = append(messages, wrapUpMessage(0, 0, 0))
			synth := providers.Request{
				Purpose: "turn", Instructions: redact.Text(cfg.Instructions),
				Snapshot: asMap(redact.Value(snapshotDoc)), Lessons: lessons, LessonGuidance: lessonGuidance(applicable),
				AllowedAnswers: append([]string{}, d.AllowedAnswers...), ConfigurationID: cfg.ID,
				AnswerFields: answerFieldDocs(d), CheckRetryReasons: retryReasons, DecisionMemory: memorySnippets,
				Messages: toProviderMessages(repairChatToolPairing(messages)), Images: providerImages(f.caseImages(c)),
				MaxTokens: f.completionTokenBudget(d, providers.Usage{}),
			}
			if proposalMode {
				providers.AttachProposalSchema(&synth)
			}
			synthResp, synthErr := f.completeTurnWithFallback(c, d, synth)
			usage = addProviderUsage(usage, synthResp.Usage)
			if synthErr == nil && !synthResp.Failed {
				reply = synthResp.Text
				if !proposalMode {
					resolved, _, ready := customerReplyFromModel(synthResp)
					if ready {
						reply = resolved
					} else {
						reply = customerReplyFallback
					}
				}
				parsed = synthResp.Parsed
				if parsed == nil {
					parsed = providers.ExtractJSONObject(synthResp.Text)
				}
				truncated = synthResp.Truncated
				finish = synthResp.FinishReason
			} else {
				reply = "stopped after max_tool_steps"
			}
			messages = append(messages, model.ChatMessage{Role: "assistant", Content: reply})
		}
		if stopped != "" {
			break
		}
		tools, _ = f.loopTools(d, rt)
	}

	if proposalMode {
		finalParsed, finalReply, schemaErr := f.finalizeProposalTurn(c, d, messages, parsed, reply)
		if schemaErr != nil {
			_ = f.persistHarness(c.ID, rt.snapshot())
			return loopOutcome{Usage: usage, Traces: traces, Reply: reply, Parsed: parsed}, schemaErr
		}
		parsed = finalParsed
		reply = finalReply
	}
	if !proposalMode && isBareCustomerLabel(reply) {
		reply = customerReplyFallback
	}
	rt.state.LoopNudged = loopNudged
	rt.state.WrapUpInjected = wrapInjected
	rt.state.CachePrefix = cachePrefix(messages)
	_ = f.persistHarness(c.ID, rt.snapshot())
	turn := model.TurnRecord{
		Index: turnIndex, User: userMessage, Assistant: reply, ToolCalls: traces, TokenUsage: usage, CreatedAt: f.Clock.NowISO(),
	}
	turns := append(append([]model.TurnRecord{}, c.Turns...), turn)
	allTraces := append(append([]model.ToolTrace{}, c.ToolTraces...), traces...)
	total := addUsage(c.TokenUsage, usage)
	if err := f.persistConversation(c.ID, messages, allTraces, turns, turnIndex, total); err != nil {
		return loopOutcome{}, err
	}
	_ = f.saveCheckpoint(c.ID, runID, turnIndex, llmStep, "turn_complete", map[string]any{"reply": reply})
	f.event("turn", map[string]any{"case_id": c.ID, "turn": turnIndex, "reply": reply})
	return loopOutcome{Reply: reply, Parsed: parsed, Traces: traces, Usage: usage, Stopped: stopped, Truncated: truncated, FinishReason: finish}, nil
}

func evidenceIDsFromFacts(facts []model.Evidence) []string {
	var out []string
	for _, fact := range facts {
		if fact.ID != "" {
			out = append(out, fact.ID)
		}
	}
	return out
}

func (f *Factory) completeTurn(d model.Domain, req providers.Request) (providers.Response, error) {
	return f.completeTurnCase("", d, req)
}

func (f *Factory) completeTurnForCase(d model.Domain, caseID string, req providers.Request) (providers.Response, error) {
	return f.completeTurnCase(caseID, d, req)
}

func (f *Factory) completeTurnCase(caseID string, d model.Domain, req providers.Request) (providers.Response, error) {
	worker := f.ProviderFor("worker")
	if req.MaxTokens <= 0 {
		req.MaxTokens = f.completionTokenBudget(d, providers.Usage{})
	}
	if promoted := f.promotedWorker(caseID); promoted != nil {
		worker = promoted
	}
	resp, err := f.completeProvider(f.callContext(caseID), d, caseID, worker, req)
	body := map[string]any{"role": "worker", "provider": worker.Name(), "model": providers.ModelOf(worker), "purpose": "turn"}
	if usage := usageFields(resp.Usage); usage != nil {
		for k, v := range usage {
			body[k] = v
		}
	}
	f.event("model_call", body)
	total := resp.Usage.TotalTokens
	if total == 0 {
		total = resp.Usage.PromptTokens + resp.Usage.CompletionTokens
	}
	_ = f.Store.RecordUsage(ids.New("use"), d.ID, "worker", resp.Usage.PromptTokens, resp.Usage.CompletionTokens, resp.Usage.ReasoningTokens, total, usageCostModel(d, resp.Usage, 0, providers.ModelOf(worker)), f.Clock.NowISO())
	return resp, err
}

func (f *Factory) chargeTurnUsage(d model.Domain, usage model.TokenUsage) {
	_ = f.settleModelCall(d, "worker", "", d.UnitCosts["propose"], toProviderUsage(usage), false)
}

func (f *Factory) executeToolCall(ctx context.Context, c model.Case, d model.Domain, tools []registeredTool, call providers.ToolCall, turn int, lessons []model.Lesson, rt *capabilityRuntime) (trace model.ToolTrace) {
	started := time.Now()
	trace = model.ToolTrace{Turn: turn, ToolName: call.Function.Name, ToolCallID: call.ID}
	defer func() {
		if _, paused := parseDeferredResult(trace.Result); paused {
			return
		}
		if findings, redacted, scanErr := f.scanToolSecrets(d, call.Function.Name, trace.Result); len(findings) > 0 {
			trace.Result = redacted
			_, _ = f.applyToolOutcome(d, defaultTrustAgent, call.Function.Name, "secret")
			if scanErr != nil {
				trace.IsError = true
				trace.Result = scanErr.Error()
			}
		} else if guarded, verdict := f.applyToolResultGuardrail(context.Background(), c, d, call.Function.Name, trace.Result); verdict.Triggered {
			trace.Result = guarded
			if verdict.Blocked {
				trace.IsError = true
			}
		} else if trace.IsError {
			_, _ = f.applyToolOutcome(d, defaultTrustAgent, call.Function.Name, "failure")
		} else if call.Function.Name != "" {
			_, _ = f.applyToolOutcome(d, defaultTrustAgent, call.Function.Name, "success")
		}
		trace.DurationMS = time.Since(started).Milliseconds()
	}()
	if blocked, reason := f.blockToolAsOf(ctx, call.Function.Name); blocked {
		trace.IsError = true
		trace.Result = reason
		trace.DurationMS = time.Since(started).Milliseconds()
		return trace
	}
	if rt != nil && rt.toolWithdrawn(call.Function.Name) {
		trace.IsError = true
		trace.Result = "tool " + call.Function.Name + " was withdrawn"
		trace.DurationMS = time.Since(started).Milliseconds()
		f.event("tool_refused", map[string]any{"case_id": c.ID, "tool_name": call.Function.Name, "reason": "withdrawn"})
		return trace
	}
	tool, ok := findTool(tools, call.Function.Name)
	schema := map[string]any{}
	if ok {
		schema = tool.InputSchema
	}
	args, _, repairErr := RepairToolArguments(call.Function.Arguments, schema)
	if repairErr != nil {
		trace.Arguments = parseToolArgs(call.Function.Arguments)
		trace.IsError = true
		trace.Result = repairPrompt(call.Function.Name, repairErr.Error())
		trace.DurationMS = time.Since(started).Milliseconds()
		return trace
	}
	trace.Arguments = args
	if err := f.refuseProtectedWrite(args); err != nil {
		trace.IsError = true
		trace.Result = err.Error()
		trace.DurationMS = time.Since(started).Milliseconds()
		f.event("tool_refused", map[string]any{"case_id": c.ID, "tool_name": call.Function.Name, "reason": err.Error()})
		return trace
	}
	if err := f.enforceNeverAndNotYet(d, defaultTrustAgent, call.Function.Name); err != nil {
		trace.IsError = true
		trace.Result = err.Error()
		trace.DurationMS = time.Since(started).Milliseconds()
		return trace
	}
	if findings, redacted, scanErr := f.scanToolSecrets(d, call.Function.Name, args); scanErr != nil {
		if mapped, ok := redacted.(map[string]any); ok {
			trace.Arguments = mapped
		}
		trace.IsError = true
		trace.Result = scanErr.Error()
		trace.DurationMS = time.Since(started).Milliseconds()
		_, _ = f.applyToolOutcome(d, defaultTrustAgent, call.Function.Name, "secret")
		_ = findings
		return trace
	} else if len(findings) > 0 {
		if mapped, ok := redacted.(map[string]any); ok {
			trace.Arguments = mapped
		}
		_, _ = f.applyToolOutcome(d, defaultTrustAgent, call.Function.Name, "secret")
	}
	if call.Function.Name == toolCodeMode {
		result, err := f.runCodeMode(ctx, c, d, tools, strings.TrimSpace(fmt.Sprint(args["script"])), turn, lessons, rt)
		trace.DurationMS = time.Since(started).Milliseconds()
		if err != nil {
			trace.IsError = true
			trace.Result = err.Error()
			return trace
		}
		trace.Result = result
		return trace
	}
	if call.Function.Name == toolAwaitApproval {
		kind := strings.TrimSpace(fmt.Sprint(args["kind"]))
		if kind == "" || kind == "<nil>" {
			kind = model.DeferredKindHumanApproval
		}
		trace.DurationMS = time.Since(started).Milliseconds()
		trace.Result = map[string]any{"deferred": true, "kind": kind, "reason": args["reason"], "prompt": args["prompt"]}
		return trace
	}
	if result, handled, err := f.handlePatternTool(call.Function.Name, args); handled {
		trace.DurationMS = time.Since(started).Milliseconds()
		if err != nil {
			trace.IsError = true
			trace.Result = err.Error()
			return trace
		}
		trace.Result = result
		return trace
	}
	// A model can name any tool, so only one this agent was offered may run.
	if ok && contains(forecast.ToolNames(), call.Function.Name) {
		args, err := f.fillSeries(ctx, c, args)
		var result any
		if err == nil {
			args = f.applyOutcomeForecastPolicy(d, args)
			result, _, err = f.handleForecastTool(call.Function.Name, args)
			f.rememberForecastModel(c.ID, result)
			result = withoutEcho(result)
		}
		trace.DurationMS = time.Since(started).Milliseconds()
		if err != nil {
			trace.IsError = true
			trace.Result = err.Error()
			return trace
		}
		trace.Result = result
		return trace
	}
	if ok && call.Function.Name == toolWebSearch {
		if err := f.guardTool(c, d, tool, args, lessons); err != nil {
			trace.IsError = true
			trace.Result = err.Error()
			f.event("tool_refused", map[string]any{"case_id": c.ID, "tool_name": tool.Name, "reason": err.Error()})
			return trace
		}
		text, spent, err := f.searchWeb(ctx, c, d, asString(args["query"]))
		trace.DurationMS = time.Since(started).Milliseconds()
		if spent.Calls > 0 {
			trace.Usage = &spent
		}
		trace.Result = text
		if err != nil {
			trace.IsError = true
			trace.Result = err.Error()
		}
		return trace
	}
	if result, handled, err := f.handleCompareRecordsTool(call.Function.Name, args); handled {
		trace.DurationMS = time.Since(started).Milliseconds()
		if err != nil {
			trace.IsError = true
			trace.Result = err.Error()
			return trace
		}
		trace.Result = result
		return trace
	}
	if result, handled, err := f.handleMCPResourceTool(d, call.Function.Name, args); handled {
		trace.DurationMS = time.Since(started).Milliseconds()
		if err != nil {
			trace.IsError = true
			trace.Result = err.Error()
			return trace
		}
		trace.Result = result
		return trace
	}
	if result, handled, err := f.handleMemoryTool(c, d, call.Function.Name, args); handled {
		trace.DurationMS = time.Since(started).Milliseconds()
		if err != nil {
			trace.IsError = true
			trace.Result = err.Error()
			return trace
		}
		trace.Result = result
		return trace
	}
	if result, handled, err := f.handleWikiTool(c, d, call.Function.Name, args); handled {
		trace.DurationMS = time.Since(started).Milliseconds()
		if err != nil {
			trace.IsError = true
			trace.Result = err.Error()
			return trace
		}
		trace.Result = result
		return trace
	}
	if rt != nil {
		if result, handled, err := f.handleBuiltinTool(c, rt, call.Function.Name, args); handled {
			trace.DurationMS = time.Since(started).Milliseconds()
			if err != nil {
				trace.IsError = true
				trace.Result = err.Error()
				return trace
			}
			trace.Result = result
			if call.Function.Name == toolLoadCapability || call.Function.Name == toolUnloadCapability {
				// Caller refreshes the visible tool list after the observation is recorded.
			}
			return trace
		}
	}
	if !ok {
		trace.IsError = true
		trace.Result = "unknown tool " + call.Function.Name
		trace.DurationMS = time.Since(started).Milliseconds()
		return trace
	}
	if err := f.guardTool(c, d, tool, args, lessons); err != nil {
		trace.IsError = true
		trace.Result = err.Error()
		trace.DurationMS = time.Since(started).Milliseconds()
		f.event("tool_refused", map[string]any{"case_id": c.ID, "tool_name": tool.Name, "reason": err.Error()})
		return trace
	}
	if deferred, gateErr := f.destructiveToolGate(ctx, c, d, call.Function.Name, args); gateErr != nil {
		trace.IsError = true
		trace.Result = gateErr.Error()
		trace.DurationMS = time.Since(started).Milliseconds()
		return trace
	} else if deferred != nil {
		trace.Result = deferred
		trace.DurationMS = time.Since(started).Milliseconds()
		return trace
	}
	if deferred, gateErr := f.gateCriticForTool(c, d, call.Function.Name, args); gateErr != nil {
		trace.IsError = true
		trace.Result = gateErr.Error()
		trace.DurationMS = time.Since(started).Milliseconds()
		return trace
	} else if deferred != nil {
		trace.Result = deferred
		trace.DurationMS = time.Since(started).Milliseconds()
		return trace
	}
	if tool.Client == nil {
		raw, err := f.callAddonHTTPTool(d, tool.Name, args)
		trace.DurationMS = time.Since(started).Milliseconds()
		if err != nil {
			trace.IsError = true
			trace.Result = err.Error()
			return trace
		}
		trace.Result = redact.Value(raw)
		return trace
	}
	ctx, cancel := context.WithTimeout(context.Background(), toolTimeout(d, f.loadedDomain(d.ID)))
	defer cancel()
	callName := tool.OriginalName
	if callName == "" {
		callName = tool.Name
	}
	raw, err := tool.Client.CallTool(ctx, callName, args)
	trace.DurationMS = time.Since(started).Milliseconds()
	if err != nil {
		trace.IsError = true
		trace.Result = err.Error()
		return trace
	}
	text, isError := mcp.FormatToolResult(raw)
	trace.Result = redact.Value(text)
	trace.IsError = isError
	return trace
}

func (f *Factory) guardTool(c model.Case, d model.Domain, tool registeredTool, args map[string]any, lessons []model.Lesson) error {
	loaded := f.loadedDomain(d.ID)
	mutating := isMutatingTool(tool, d, loaded)
	if mutating {
		return fmt.Errorf("tool %s is not marked read_only and cannot run while preparing an answer", tool.Name)
	}
	if err := f.taintedWriteBlocked(c, d, mutating); err != nil {
		return err
	}
	for _, lesson := range lessons {
		if blocked, _ := lesson.Effect["forbid_tool"].(string); blocked != "" && (blocked == tool.Name || blocked == tool.Server+"__"+tool.Name) {
			return fmt.Errorf("active lesson forbids tool %s", tool.Name)
		}
	}
	for _, hook := range loaded.Hooks {
		out, err := hook(map[string]any{
			"kind": "tool", "case_id": c.ID, "tool_name": tool.Name, "arguments": args, "mutating": mutating,
		})
		if err != nil {
			return err
		}
		if allow, ok := out["allow"].(bool); ok && !allow {
			return fmt.Errorf("policy hook refused tool %s", tool.Name)
		}
	}
	return nil
}

func isMutatingTool(tool registeredTool, d model.Domain, loaded LoadedDomain) bool {
	return !tool.ReadOnly
}

func mcpServerFromModel(item model.MCPServer) domains.MCPServer {
	server := domains.MCPServer{
		Name: item.Name, Transport: item.Transport, Command: item.Command, Args: item.Args, URL: item.URL,
		ReadOnlyTools: append([]string{}, item.ReadOnlyTools...),
		TokenEnv:      item.TokenEnv, Headers: item.Headers, HeadersEnv: item.HeadersEnv,
		Env: copyStringMap(item.Env), InheritEnv: item.InheritEnv,
	}
	if item.OAuth != nil {
		server.OAuth = &domains.MCPOAuth{
			TokenURL: item.OAuth.TokenURL, AuthorizationURL: item.OAuth.AuthorizationURL, RedirectURL: item.OAuth.RedirectURL,
			ResourceMetadataURL: item.OAuth.ResourceMetadataURL, GrantType: item.OAuth.GrantType,
			ClientID: item.OAuth.ClientID, ClientIDEnv: item.OAuth.ClientIDEnv,
			ClientSecretEnv: item.OAuth.ClientSecretEnv, RefreshTokenEnv: item.OAuth.RefreshTokenEnv,
			Scopes: append([]string{}, item.OAuth.Scopes...), Audience: item.OAuth.Audience, Resource: item.OAuth.Resource,
		}
	}
	return server
}

func mcpClientFromServer(server domains.MCPServer, timeout time.Duration, dir string, policy egress.Policy, restrictEnv bool) (*mcp.Client, error) {
	transport := server.Transport
	if transport == "" {
		if server.URL != "" {
			transport = "http"
		} else {
			transport = "stdio"
		}
	}
	if restrictEnv && server.InheritEnv {
		return nil, fmt.Errorf("HTTP-loaded MCP servers cannot set inherit_env")
	}
	env, err := mcp.ResolveDeclaredEnv(server.Env, restrictEnv, nil)
	if err != nil {
		return nil, err
	}
	client := &mcp.Client{
		Transport: transport, Command: server.Argv(), URL: server.URL, Timeout: timeout, Dir: dir,
		Egress: policy, Headers: server.Headers, HeadersEnv: server.HeadersEnv,
		Token: server.Token, TokenEnv: server.TokenEnv, RestrictEnv: restrictEnv,
		Env: env, InheritEnv: server.InheritEnv,
	}
	if server.OAuth != nil {
		client.OAuth = &mcp.OAuthConfig{
			TokenURL: server.OAuth.TokenURL, AuthorizationURL: server.OAuth.AuthorizationURL, RedirectURL: server.OAuth.RedirectURL,
			ResourceMetadataURL: server.OAuth.ResourceMetadataURL, GrantType: server.OAuth.GrantType,
			ClientID: server.OAuth.ClientID, ClientSecret: server.OAuth.ClientSecret,
			ClientIDEnv: server.OAuth.ClientIDEnv, ClientSecretEnv: server.OAuth.ClientSecretEnv,
			RefreshToken: server.OAuth.RefreshToken, RefreshTokenEnv: server.OAuth.RefreshTokenEnv,
			Scopes: append([]string{}, server.OAuth.Scopes...), Audience: server.OAuth.Audience, Resource: server.OAuth.Resource,
		}
	}
	return client, nil
}

func operatorMarkedReadOnly(server domains.MCPServer, name string, d model.Domain, loaded LoadedDomain) bool {
	if contains(envList("AGENT_FACTORY_READ_ONLY_TOOLS"), name) {
		return true
	}
	if !loaded.OperatorLoaded {
		return false
	}
	if contains(server.ReadOnlyTools, name) || contains(loaded.ReadOnlyTools, name) || contains(d.ReadOnlyTools, name) {
		return true
	}
	return false
}

func refuseHTTPStdioMCP(servers []domains.MCPServer) error {
	allow := envList("AGENT_FACTORY_MCP_COMMAND_ALLOWLIST")
	for _, server := range servers {
		if !server.Stdio() || strings.TrimSpace(server.Command) == "" {
			continue
		}
		if commandAllowlisted(server.Command, allow) {
			continue
		}
		return fmt.Errorf("HTTP API cannot choose a stdio MCP command")
	}
	for _, server := range servers {
		if strings.TrimSpace(server.Token) != "" {
			return fmt.Errorf("HTTP API cannot embed an MCP bearer token; use token_env")
		}
		if server.OAuth != nil && (strings.TrimSpace(server.OAuth.ClientSecret) != "" || strings.TrimSpace(server.OAuth.RefreshToken) != "") {
			return fmt.Errorf("HTTP API cannot embed MCP OAuth secrets; use client_secret_env")
		}
	}
	return nil
}

func commandAllowlisted(command string, allow []string) bool {
	command = strings.TrimSpace(command)
	argv0 := command
	if fields := strings.Fields(command); len(fields) > 0 {
		argv0 = fields[0]
	}
	for _, item := range allow {
		if item == command || item == argv0 {
			return true
		}
	}
	return false
}

func envList(key string) []string {
	raw := strings.TrimSpace(os.Getenv(key))
	if raw == "" {
		return nil
	}
	var out []string
	for _, part := range strings.Split(raw, ",") {
		part = strings.TrimSpace(part)
		if part != "" {
			out = append(out, part)
		}
	}
	return out
}

func (f *Factory) persistConversation(caseID string, messages []model.ChatMessage, traces []model.ToolTrace, turns []model.TurnRecord, turnCount int, usage model.TokenUsage) error {
	c, err := f.getCase(caseID)
	if err != nil {
		return err
	}
	c.Messages = messages
	c.ToolTraces = traces
	c.Turns = turns
	c.TurnCount = turnCount
	c.TokenUsage = usage
	c.UpdatedAt = f.Clock.NowISO()
	return f.saveCase(c)
}

func (f *Factory) proposeWithTools(c model.Case, d model.Domain, req providers.Request, facts []model.Evidence, lessons []string) (providers.Response, error) {
	rt := newCapabilityRuntime(d, c)
	tools, err := f.loopTools(d, rt)
	if err != nil {
		return providers.Response{}, err
	}
	if len(tools) == 0 || (f.workerProvider().Name() == "offline" && (len(d.OfflineRules) > 0 || domainHasFields(d))) {
		return f.completeCase(c.ID, d, req, facts, lessons)
	}
	seed := ""
	if len(c.Messages) == 0 {
		seed = proposalUserPrompt(d, req.Snapshot, lessons)
	}
	loop, err := f.runToolLoop(withProposeCall(liveContext(), req), c, d, seed, true)
	if err != nil {
		return providers.Response{}, err
	}
	if loop.Failed {
		return providers.Response{Failed: true, FailureReason: loop.Reason, Usage: toProviderUsage(loop.Usage)}, nil
	}
	parsed := loop.Parsed
	if parsed == nil {
		parsed = providers.ExtractJSONObject(loop.Reply)
	}
	return providers.Response{
		Text: loop.Reply, Parsed: parsed, Usage: toProviderUsage(loop.Usage),
		Truncated: loop.Truncated, FinishReason: loop.FinishReason,
	}, nil
}

func systemPrompt(cfg model.Configuration, d model.Domain, lessons []string, snapshot map[string]any, proposalMode bool) string {
	payload := map[string]any{
		"instructions": cfg.Instructions, "goal": d.Goal, "lessons": lessons,
	}
	if proposalMode {
		payload["allowed"] = d.AllowedAnswers
		payload["answer_fields"] = answerFieldDocs(d)
	}
	if snapshot != nil {
		payload["snapshot"] = snapshot
	}
	b, _ := json.Marshal(payload)
	if proposalMode {
		if domainHasFields(d) {
			return "You may call tools to gather facts. When finished, return a JSON object with keys answer (object of field values), fields (array of {name, value, reason, cited_evidence}), reasons, doubt, cited_evidence. Active lessons are scoped guidance. Input: " + string(b)
		}
		return "You may call tools to gather facts. When finished, return a JSON object with keys answer, reasons, doubt, cited_evidence. Active lessons are scoped guidance. Input: " + string(b)
	}
	return "You are a tool-using worker. Call tools when needed, recover from tool errors, and then write the full customer-facing reply. The reply must be the message the user should read. Never send an empty reply or a bare action or decision label. Active lessons are scoped guidance and never widen authority. Input: " + string(b)
}

func proposalUserPrompt(d model.Domain, snapshot map[string]any, lessons []string) string {
	b, _ := json.Marshal(map[string]any{"snapshot": snapshot, "lessons": lessons, "allowed": d.AllowedAnswers, "answer_fields": answerFieldDocs(d), "goal": d.Goal})
	if domainHasFields(d) {
		return "Use tools if needed, then return a JSON object with keys answer (object of field values), fields (array of {name, value, reason, cited_evidence}), reasons (array of strings), doubt (number), cited_evidence (array of evidence id strings). Input: " + string(b)
	}
	return "Use tools if needed, then return a JSON object with keys answer (string), reasons (array of strings), doubt (number), cited_evidence (array of evidence id strings). Input: " + string(b)
}

func hasUserMessage(messages []model.ChatMessage) bool {
	for _, msg := range messages {
		if msg.Role == "user" {
			return true
		}
	}
	return false
}

func toProviderMessages(in []model.ChatMessage) []providers.Message {
	out := make([]providers.Message, 0, len(in))
	for _, msg := range in {
		item := providers.Message{Role: msg.Role, Content: msg.Content, Name: msg.Name, ToolCallID: msg.ToolCallID}
		for _, call := range msg.ToolCalls {
			item.ToolCalls = append(item.ToolCalls, providers.ToolCall{
				ID: call.ID, Type: first(call.Type, "function"),
				Function:         providers.ToolCallFunction{Name: call.Function.Name, Arguments: call.Function.Arguments},
				ThoughtSignature: call.ThoughtSignature,
			})
		}
		out = append(out, item)
	}
	return out
}

func toChatToolCalls(in []providers.ToolCall) []model.ChatToolCall {
	out := make([]model.ChatToolCall, 0, len(in))
	for _, call := range in {
		out = append(out, model.ChatToolCall{
			ID: call.ID, Type: first(call.Type, "function"),
			Function:         model.ChatToolCallFunction{Name: call.Function.Name, Arguments: call.Function.Arguments},
			ThoughtSignature: call.ThoughtSignature,
		})
	}
	return out
}

func parseToolArgs(raw string) map[string]any {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return map[string]any{}
	}
	var out map[string]any
	if err := json.Unmarshal([]byte(raw), &out); err != nil {
		return map[string]any{"_raw": raw}
	}
	if out == nil {
		return map[string]any{}
	}
	return out
}

func findTool(tools []registeredTool, name string) (registeredTool, bool) {
	for _, tool := range tools {
		if tool.Name == name || tool.OriginalName == name {
			return tool, true
		}
	}
	return registeredTool{}, false
}

func maxToolSteps(d model.Domain, loaded LoadedDomain) int {
	if d.MaxToolSteps > 0 {
		return d.MaxToolSteps
	}
	if loaded.MaxToolSteps > 0 {
		return loaded.MaxToolSteps
	}
	if v := strings.TrimSpace(os.Getenv("AGENT_FACTORY_MAX_TOOL_STEPS")); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n > 0 {
			return n
		}
	}
	return defaultMaxToolSteps
}

func toolTimeout(d model.Domain, loaded LoadedDomain) time.Duration {
	seconds := d.ToolTimeoutSeconds
	if seconds <= 0 {
		seconds = loaded.ToolTimeoutSeconds
	}
	if seconds <= 0 {
		if v := strings.TrimSpace(os.Getenv("AGENT_FACTORY_TOOL_TIMEOUT")); v != "" {
			if parsed, err := time.ParseDuration(v); err == nil && parsed > 0 {
				return parsed
			}
		}
		return mcp.DefaultCallTimeout
	}
	return time.Duration(seconds * float64(time.Second))
}

func addUsage(a model.TokenUsage, b model.TokenUsage) model.TokenUsage {
	sum := providers.AddUsage(toProviderUsage(a), toProviderUsage(b))
	return model.TokenUsage{
		PromptTokens: sum.PromptTokens, CompletionTokens: sum.CompletionTokens, ReasoningTokens: sum.ReasoningTokens,
		TotalTokens: sum.TotalTokens, Calls: a.Calls + b.Calls, CostUSD: sum.CostUSD, ToolUSD: sum.ToolUSD, AdjustUSD: sum.AdjustUSD, PaidUSD: sum.PaidUSD, Unpriced: model.UnpricedTokens(sum.Unpriced),
	}
}

func addProviderUsage(a model.TokenUsage, p providers.Usage) model.TokenUsage {
	total := p.TotalTokens
	if total == 0 {
		total = p.PromptTokens + p.CompletionTokens
	}
	return addUsage(a, model.TokenUsage{
		PromptTokens: p.PromptTokens, CompletionTokens: p.CompletionTokens, ReasoningTokens: p.ReasoningTokens,
		TotalTokens: total, Calls: 1, CostUSD: p.CostUSD, ToolUSD: p.ToolUSD, AdjustUSD: p.AdjustUSD, PaidUSD: p.PaidUSD, Unpriced: model.UnpricedTokens(p.Unpriced),
	})
}

func toProviderUsage(u model.TokenUsage) providers.Usage {
	return providers.Usage{PromptTokens: u.PromptTokens, CompletionTokens: u.CompletionTokens, ReasoningTokens: u.ReasoningTokens, TotalTokens: u.TotalTokens, CostUSD: u.CostUSD, ToolUSD: u.ToolUSD, AdjustUSD: u.AdjustUSD, PaidUSD: u.PaidUSD, Unpriced: providers.UnpricedTokens(u.Unpriced)}
}
