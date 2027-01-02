export type Json = Record<string, unknown>;

export type StreamEvent = {
  event: string;
  data: string;
};

export class AgentFactoryClient {
  constructor(
    public readonly baseUrl: string,
    public readonly token = "",
    private readonly fetchImpl: typeof fetch = fetch,
  ) {}

  private url(path: string): string {
    return this.baseUrl.replace(/\/$/, "") + path;
  }

  private async request<T>(method: string, path: string, body?: unknown, accept = "application/json"): Promise<T> {
    const headers: Record<string, string> = { Accept: accept };
    if (body !== undefined) headers["Content-Type"] = "application/json";
    if (this.token) headers.Authorization = `Bearer ${this.token}`;
    const resp = await this.fetchImpl(this.url(path), {
      method,
      headers,
      body: body === undefined ? undefined : JSON.stringify(body),
    });
    const text = await resp.text();
    if (!resp.ok) {
      throw new Error(`agent-factory ${method} ${path}: HTTP ${resp.status}: ${text}`);
    }
    if (accept.includes("text/event-stream") || accept.includes("text/plain") || accept.includes("text/html")) {
      return text as T;
    }
    return (text ? JSON.parse(text) : {}) as T;
  }

  health(): Promise<Json> {
    return this.request("GET", "/healthz");
  }

  ready(): Promise<Json> {
    return this.request("GET", "/readyz");
  }

  openapi(): Promise<Json> {
    return this.request("GET", "/api/v1/openapi.json");
  }

  status(): Promise<Json> {
    return this.request("GET", "/api/v1/status");
  }

  me(): Promise<Json> {
    return this.request("GET", "/api/v1/auth/me");
  }

  login(token: string): Promise<Json> {
    return this.request("POST", "/api/v1/auth/login", { token });
  }

  oidcStatus(): Promise<Json> {
    return this.request("GET", "/api/v1/auth/oidc");
  }

  loadDomain(body: Json): Promise<Json> {
    return this.request("POST", "/api/v1/domains/load", body);
  }

  admit(body: Json): Promise<Json> {
    return this.request("POST", "/api/v1/cases", body);
  }

  getCase(id: string): Promise<Json> {
    return this.request("GET", `/api/v1/cases/${encodeURIComponent(id)}`);
  }

  listCases(): Promise<unknown> {
    return this.request("GET", "/api/v1/cases");
  }

  decide(proposalId: string, verdict: "accept" | "reject"): Promise<Json> {
    return this.request("POST", "/api/v1/decide", { proposal_id: proposalId, verdict });
  }

  turn(caseId: string, message: string): Promise<Json> {
    return this.request("POST", `/api/v1/cases/${encodeURIComponent(caseId)}/turns`, { message });
  }

  async streamTurn(caseId: string, message: string, onChunk?: (chunk: string) => void): Promise<string> {
    const headers: Record<string, string> = { Accept: "text/event-stream", "Content-Type": "application/json" };
    if (this.token) headers.Authorization = `Bearer ${this.token}`;
    const resp = await this.fetchImpl(this.url(`/api/v1/cases/${encodeURIComponent(caseId)}/turns?stream=1`), {
      method: "POST",
      headers,
      body: JSON.stringify({ message }),
    });
    if (!resp.ok) {
      throw new Error(`agent-factory POST stream turn: HTTP ${resp.status}: ${await resp.text()}`);
    }
    if (!resp.body) {
      return await resp.text();
    }
    const reader = resp.body.getReader();
    const decoder = new TextDecoder();
    let body = "";
    while (true) {
      const chunk = await reader.read();
      if (chunk.done) {
        break;
      }
      const text = decoder.decode(chunk.value, { stream: true });
      body += text;
      onChunk?.(text);
    }
    return body;
  }

  async *iterateStreamTurn(caseId: string, message: string): AsyncIterable<StreamEvent> {
    const headers: Record<string, string> = { Accept: "text/event-stream", "Content-Type": "application/json" };
    if (this.token) headers.Authorization = `Bearer ${this.token}`;
    const resp = await this.fetchImpl(this.url(`/api/v1/cases/${encodeURIComponent(caseId)}/turns?stream=1`), {
      method: "POST",
      headers,
      body: JSON.stringify({ message }),
    });
    if (!resp.ok) {
      throw new Error(`agent-factory POST stream turn: HTTP ${resp.status}: ${await resp.text()}`);
    }
    if (!resp.body) {
      return;
    }
    const reader = resp.body.getReader();
    const decoder = new TextDecoder();
    let buffer = "";
    let event = "message";
    let data = "";
    while (true) {
      const chunk = await reader.read();
      if (chunk.done) {
        break;
      }
      buffer += decoder.decode(chunk.value, { stream: true });
      const lines = buffer.split(/\r?\n/);
      buffer = lines.pop() ?? "";
      for (const line of lines) {
        if (line.startsWith("event:")) {
          event = line.slice(6).trim();
        } else if (line.startsWith("data:")) {
          data += (data ? "\n" : "") + line.slice(5).trim();
        } else if (line === "") {
          if (data || event !== "message") {
            yield { event, data };
          }
          event = "message";
          data = "";
        }
      }
    }
    if (data) {
      yield { event, data };
    }
  }

  readStream(caseId: string, offset = "-1"): Promise<string> {
    return this.request("GET", `/api/v1/streams/cases/${encodeURIComponent(caseId)}?offset=${encodeURIComponent(offset)}`, undefined, "text/plain");
  }

  listActors(): Promise<unknown> {
    return this.request("GET", "/api/v1/actors");
  }

  upsertActor(body: Json): Promise<Json> {
    return this.request("POST", "/api/v1/actors", body);
  }

  listTokens(): Promise<unknown> {
    return this.request("GET", "/api/v1/tokens");
  }

  issueToken(body: Json): Promise<Json> {
    return this.request("POST", "/api/v1/tokens", body);
  }

  revokeToken(id: string): Promise<Json> {
    return this.request("DELETE", `/api/v1/tokens/${encodeURIComponent(id)}`);
  }

  listSessions(): Promise<unknown> {
    return this.request("GET", "/api/v1/sessions");
  }

  listStandingPermissions(): Promise<unknown> {
    return this.request("GET", "/api/v1/standing-permissions");
  }

  grantStanding(body: Json): Promise<Json> {
    return this.request("POST", "/api/v1/standing-permissions", body);
  }

  standingBudget(id: string): Promise<Json> {
    return this.request("GET", `/api/v1/standing-permissions/${encodeURIComponent(id)}/budget`);
  }

  withdrawStanding(id: string): Promise<Json> {
    return this.request("POST", `/api/v1/standing-permissions/${encodeURIComponent(id)}/withdraw`, {});
  }

  cosignAuthorization(id: string): Promise<Json> {
    return this.request("POST", `/api/v1/authorizations/${encodeURIComponent(id)}/cosign`, {});
  }

  listOverrides(): Promise<unknown> {
    return this.request("GET", "/api/v1/overrides");
  }

  cosignOverride(id: string): Promise<Json> {
    return this.request("POST", `/api/v1/overrides/${encodeURIComponent(id)}/cosign`, {});
  }

  listCheckDrafts(): Promise<unknown> {
    return this.request("GET", "/api/v1/check-drafts");
  }

  confirmCheckDraft(id: string): Promise<Json> {
    return this.request("POST", `/api/v1/check-drafts/${encodeURIComponent(id)}/confirm`, {});
  }

  backtestCheckDraft(id: string): Promise<Json> {
    return this.request("POST", `/api/v1/check-drafts/${encodeURIComponent(id)}/backtest`, {});
  }

  backtestCheck(domainId: string, check: Json): Promise<Json> {
    return this.request("POST", "/api/v1/checks/backtest", { domain_id: domainId, check });
  }

  driftAttribution(domainId: string): Promise<unknown> {
    return this.request("GET", `/api/v1/drift/attribution?domain_id=${encodeURIComponent(domainId)}`);
  }

  startMcpOauth(domainId: string, server: string, redirectUrl: string): Promise<Json> {
    return this.request("POST", "/api/v1/mcp/oauth/start", { domain_id: domainId, server, redirect_url: redirectUrl });
  }

  listMemories(domainId: string): Promise<unknown> {
    return this.request("GET", `/api/v1/memories?domain_id=${encodeURIComponent(domainId)}`);
  }

  promoteMemory(id: string): Promise<Json> {
    return this.request("POST", `/api/v1/memories/${encodeURIComponent(id)}/promote`, {});
  }

  quarantineMemory(id: string, reason: string): Promise<Json> {
    return this.request("POST", `/api/v1/memories/${encodeURIComponent(id)}/quarantine`, { reason });
  }

  listDeferred(): Promise<unknown> {
    return this.request("GET", "/api/v1/deferred");
  }

  resolveDeferred(id: string, approved: boolean): Promise<Json> {
    return this.request("POST", `/api/v1/deferred/${encodeURIComponent(id)}/resolve`, { approved });
  }

  /** The steward builds agents for a goal in the background. Follow it with getSwarmBuild. body may include min_skill for numeric goals, spending_limit (USD, greater than zero), and max_tokens (a whole number greater than zero). */
  buildSwarm(body: Json): Promise<Json> {
    return this.request("POST", "/api/v1/swarms/builds", body);
  }

  getSwarmBuild(id: string): Promise<Json> {
    return this.request("GET", `/api/v1/swarms/builds/${encodeURIComponent(id)}`);
  }

  /** What a domain has spent, and its limit in USD. */
  spending(domainId: string): Promise<Json> {
    return this.request("GET", `/api/v1/domains/${encodeURIComponent(domainId)}/spending`);
  }

  /** Give a new limit in USD, or unlimited_spending to have none. */
  setSpending(domainId: string, to: { spending_limit: number } | { unlimited_spending: true }): Promise<Json> {
    return this.request("POST", `/api/v1/domains/${encodeURIComponent(domainId)}/spending`, to);
  }

  /** Past answers the evidence contradicts, and what became of them. */
  pastAnswers(domainId: string): Promise<Json[]> {
    return this.request("GET", `/api/v1/domains/${encodeURIComponent(domainId)}/past-answers`);
  }

  /** Only "set" uses the answer. */
  settlePastAnswer(domainId: string, caseId: string, choice: "restore" | "accept" | "set", answer: unknown = null): Promise<Json> {
    return this.request("POST", `/api/v1/domains/${encodeURIComponent(domainId)}/past-answers`, { case_id: caseId, choice, answer });
  }

  /** Every rule with its source and whether it helps or harms. */
  listRules(domainId: string): Promise<Json[]> {
    return this.request("GET", `/api/v1/domains/${encodeURIComponent(domainId)}/rules`);
  }

  addRule(domainId: string, statement: string): Promise<Json> {
    return this.request("POST", `/api/v1/domains/${encodeURIComponent(domainId)}/rules`, { statement });
  }

  /** Read new feedback and look for new rules in the background. */
  learnRules(domainId: string): Promise<Json> {
    return this.request("POST", `/api/v1/domains/${encodeURIComponent(domainId)}/rules/learn`, {});
  }

  approveRule(ruleId: string, reason = ""): Promise<Json> {
    return this.request("POST", `/api/v1/rules/${encodeURIComponent(ruleId)}/approve`, { reason });
  }

  pauseRule(ruleId: string): Promise<Json> {
    return this.request("POST", `/api/v1/rules/${encodeURIComponent(ruleId)}/pause`, {});
  }

  improveSwarm(domainId: string): Promise<Json> {
    return this.request("POST", `/api/v1/domains/${encodeURIComponent(domainId)}/improve`, {});
  }

  startInvestigation(body: Json): Promise<Json> {
    return this.request("POST", "/api/v1/investigations", body);
  }

  listInvestigations(domainId = ""): Promise<unknown> {
    const suffix = domainId ? `?domain_id=${encodeURIComponent(domainId)}` : "";
    return this.request("GET", `/api/v1/investigations${suffix}`);
  }

  getInvestigation(id: string): Promise<Json> {
    return this.request("GET", `/api/v1/investigations/${encodeURIComponent(id)}`);
  }

  investigationResults(id: string): Promise<Json> {
    return this.request("GET", `/api/v1/investigations/${encodeURIComponent(id)}/results`);
  }

  cancelInvestigation(id: string): Promise<Json> {
    return this.request("POST", `/api/v1/investigations/${encodeURIComponent(id)}/cancel`, {});
  }

  investigationFindings(id: string): Promise<unknown> {
    return this.request("GET", `/api/v1/investigations/${encodeURIComponent(id)}/findings`);
  }

  postInvestigationFinding(id: string, body: Json): Promise<Json> {
    return this.request("POST", `/api/v1/investigations/${encodeURIComponent(id)}/findings`, body);
  }

  investigationHypotheses(id: string): Promise<unknown> {
    return this.request("GET", `/api/v1/investigations/${encodeURIComponent(id)}/hypotheses`);
  }

  investigationRounds(id: string): Promise<unknown> {
    return this.request("GET", `/api/v1/investigations/${encodeURIComponent(id)}/rounds`);
  }

  investigationPartitions(id: string): Promise<unknown> {
    return this.request("GET", `/api/v1/investigations/${encodeURIComponent(id)}/partitions`);
  }

  listHypotheses(domainId = "", investigationId = ""): Promise<unknown> {
    const params = new URLSearchParams();
    if (domainId) params.set("domain_id", domainId);
    if (investigationId) params.set("investigation_id", investigationId);
    const suffix = params.toString() ? `?${params.toString()}` : "";
    return this.request("GET", `/api/v1/hypotheses${suffix}`);
  }

  investigationTree(id: string): Promise<Json> {
    return this.request("GET", `/api/v1/investigations/${encodeURIComponent(id)}/tree`);
  }

  investigationTraces(id: string): Promise<unknown> {
    return this.request("GET", `/api/v1/investigations/${encodeURIComponent(id)}/traces`);
  }

  listPatternsByImpact(domainId: string): Promise<unknown> {
    return this.request("GET", `/api/v1/patterns?domain_id=${encodeURIComponent(domainId)}&sort=impact`);
  }

  listDataRequests(domainId: string): Promise<unknown> {
    return this.request("GET", `/api/v1/data-requests?domain_id=${encodeURIComponent(domainId)}`);
  }

  listExperiments(domainId: string): Promise<unknown> {
    return this.request("GET", `/api/v1/outcomes/experiments?domain_id=${encodeURIComponent(domainId)}`);
  }

  recordExperiment(body: Json): Promise<Json> {
    return this.request("POST", "/api/v1/outcomes/experiments", body);
  }

  listRollouts(domainId: string): Promise<unknown> {
    return this.request("GET", `/api/v1/rollouts?domain_id=${encodeURIComponent(domainId)}`);
  }

  proposeRollout(body: Json): Promise<Json> {
    return this.request("POST", "/api/v1/rollouts", body);
  }

  startRollout(id: string): Promise<Json> {
    return this.request("POST", `/api/v1/rollouts/${encodeURIComponent(id)}/start`, {});
  }

  observeRollout(id: string, rows: Json[]): Promise<Json> {
    return this.request("POST", `/api/v1/rollouts/${encodeURIComponent(id)}/observe`, { rows });
  }

  stopRollout(id: string, reason = ""): Promise<Json> {
    return this.request("POST", `/api/v1/rollouts/${encodeURIComponent(id)}/stop`, { reason });
  }

  recordOutcome(body: Json): Promise<Json> {
    return this.request("POST", "/api/v1/outcomes", body);
  }

  recordOutcomeBatch(outcomes: Json[]): Promise<unknown> {
    return this.request("POST", "/api/v1/outcomes/batch", { outcomes });
  }

  listOutcomes(domainId: string): Promise<unknown> {
    return this.request("GET", `/api/v1/outcomes?domain_id=${encodeURIComponent(domainId)}`);
  }

  listPredictions(domainId: string): Promise<unknown> {
    return this.request("GET", `/api/v1/predictions?domain_id=${encodeURIComponent(domainId)}`);
  }

  forecastCalibration(domainId: string): Promise<Json> {
    return this.request("GET", `/api/v1/calibration?domain_id=${encodeURIComponent(domainId)}`);
  }

  pullOutcomes(domainId: string): Promise<unknown> {
    return this.request("POST", "/api/v1/outcomes/pull", { domain_id: domainId });
  }

  runBacktest(body: Json): Promise<Json> {
    return this.request("POST", "/api/v1/backtests", body);
  }

  listBacktests(domainId: string): Promise<unknown> {
    return this.request("GET", `/api/v1/backtests?domain_id=${encodeURIComponent(domainId)}`);
  }

  getBacktest(id: string): Promise<Json> {
    return this.request("GET", `/api/v1/backtests/${encodeURIComponent(id)}`);
  }

  runRollingBacktest(domainId: string, horizon: string, cutoffs: string[]): Promise<Json> {
    return this.request("POST", "/api/v1/backtests/rolling", { domain_id: domainId, horizon, cutoffs });
  }

  reassessLessons(domainId = ""): Promise<unknown> {
    return this.request("POST", "/api/v1/lessons/reassess", { domain_id: domainId });
  }

  runGenerality(body: Json = {}): Promise<Json> {
    return this.request("POST", "/api/v1/generality", body);
  }

  listGenerality(): Promise<unknown> {
    return this.request("GET", "/api/v1/generality");
  }

  getGenerality(id: string): Promise<Json> {
    return this.request("GET", `/api/v1/generality/${encodeURIComponent(id)}`);
  }

  runLearningCurve(body: Json): Promise<Json> {
    return this.request("POST", "/api/v1/learning-curves", body);
  }

  listLearningCurves(): Promise<unknown> {
    return this.request("GET", "/api/v1/learning-curves");
  }

  getLearningCurve(id: string): Promise<Json> {
    return this.request("GET", `/api/v1/learning-curves/${encodeURIComponent(id)}`);
  }

  resumeLearningCurve(id: string): Promise<Json> {
    return this.request("POST", `/api/v1/learning-curves/${encodeURIComponent(id)}/resume`, {});
  }

  holdoutSplit(domainId: string): Promise<Json> {
    return this.request("GET", `/api/v1/domains/${encodeURIComponent(domainId)}/holdout-split`);
  }

  discoveryCases(domainId: string): Promise<unknown> {
    return this.request("GET", `/api/v1/domains/${encodeURIComponent(domainId)}/discovery-cases`);
  }

  startDiscoveryRun(domainId: string): Promise<Json> {
    return this.request("POST", "/api/v1/discovery-runs", { domain_id: domainId });
  }

  getDiscoveryRun(id: string): Promise<Json> {
    return this.request("GET", `/api/v1/discovery-runs/${encodeURIComponent(id)}`);
  }

  recordHypothesis(id: string, body: Json): Promise<Json> {
    return this.request("POST", `/api/v1/discovery-runs/${encodeURIComponent(id)}/hypotheses`, body);
  }

  closeDiscoveryRun(id: string): Promise<Json> {
    return this.request("POST", `/api/v1/discovery-runs/${encodeURIComponent(id)}/close`, {});
  }

  validatePattern(body: Json): Promise<Json> {
    return this.request("POST", "/api/v1/patterns/validate", body);
  }

  getPattern(id: string): Promise<Json> {
    return this.request("GET", `/api/v1/patterns/${encodeURIComponent(id)}`);
  }

  listPatterns(): Promise<unknown> {
    return this.request("GET", "/api/v1/patterns");
  }

  submitFinding(body: Json): Promise<Json> {
    return this.request("POST", "/api/v1/findings", body);
  }

  getFinding(id: string): Promise<Json> {
    return this.request("GET", `/api/v1/findings/${encodeURIComponent(id)}`);
  }

  listFindings(): Promise<unknown> {
    return this.request("GET", "/api/v1/findings");
  }

  reviewPattern(id: string, body: Json): Promise<Json> {
    return this.request("POST", `/api/v1/patterns/${encodeURIComponent(id)}/review`, body);
  }

  patternAudit(id: string): Promise<unknown> {
    return this.request("GET", `/api/v1/patterns/${encodeURIComponent(id)}/audit`);
  }

  monitorPatterns(): Promise<unknown> {
    return this.request("POST", "/api/v1/patterns/monitor", {});
  }

  listPatternAlerts(): Promise<unknown> {
    return this.request("GET", "/api/v1/pattern-alerts");
  }

  ackPatternAlert(id: string): Promise<Json> {
    return this.request("POST", `/api/v1/pattern-alerts/${encodeURIComponent(id)}/ack`, {});
  }

  proveitCatalog(): Promise<Json> {
    return this.request("GET", "/api/v1/proveit/catalog");
  }

  listProveItBaselines(): Promise<unknown> {
    return this.request("GET", "/api/v1/proveit/baselines");
  }

  recordProveItBaseline(body: Json): Promise<Json> {
    return this.request("POST", "/api/v1/proveit/baselines", body);
  }

  getProveItBaseline(id: string): Promise<Json> {
    return this.request("GET", `/api/v1/proveit/baselines/${encodeURIComponent(id)}`);
  }

  listProveItHoldouts(): Promise<Json> {
    return this.request("GET", "/api/v1/proveit/holdouts");
  }

  freezeProveItRelease(body: Json): Promise<Json> {
    return this.request("POST", "/api/v1/proveit/holdouts", body);
  }

  getProveItHoldout(id: string): Promise<Json> {
    return this.request("GET", `/api/v1/proveit/holdouts/${encodeURIComponent(id)}`);
  }

  getProveItFdrGate(): Promise<unknown> {
    return this.request("GET", "/api/v1/proveit/fdr-gate");
  }

  runProveItFdrGate(body: Json): Promise<Json> {
    return this.request("POST", "/api/v1/proveit/fdr-gate", body);
  }

  runProveItReleaseGate(body: Json): Promise<Json> {
    return this.request("POST", "/api/v1/proveit/release-gate", body);
  }

  proveitDiscover(body: Json): Promise<Json> {
    return this.request("POST", "/api/v1/proveit/discover", body);
  }

  listProveItScorecards(): Promise<Json> {
    return this.request("GET", "/api/v1/proveit/scorecards");
  }

  getProveItScorecard(version?: string): Promise<Json> {
    if (version) {
      return this.request("GET", `/api/v1/proveit/scorecard/${encodeURIComponent(version)}`);
    }
    return this.request("GET", "/api/v1/proveit/scorecard");
  }

  generateProveItScorecard(body: Json): Promise<Json> {
    return this.request("POST", "/api/v1/proveit/scorecard", body);
  }

  statsBinomial(k: number, n: number): Promise<Json> {
    return this.request("POST", "/api/v1/stats/binomial", { k, n });
  }

  statsAdjust(pValues: number[], method = "benjamini_hochberg"): Promise<Json> {
    return this.request("POST", "/api/v1/stats/adjust", { p_values: pValues, method });
  }

  statsSliceSearch(body: Json): Promise<Json> {
    return this.request("POST", "/api/v1/stats/slice-search", body);
  }

  scoreBusinessValue(body: Json): Promise<Json> {
    return this.request("POST", "/api/v1/business-value", body);
  }

  listBusinessValue(): Promise<unknown> {
    return this.request("GET", "/api/v1/business-value");
  }

  getBusinessValue(id: string): Promise<Json> {
    return this.request("GET", `/api/v1/business-value/${encodeURIComponent(id)}`);
  }

  preparePublicSubmission(body: Json): Promise<Json> {
    return this.request("POST", "/api/v1/benchmarks/submissions", body);
  }

  listPublicSubmissions(): Promise<unknown> {
    return this.request("GET", "/api/v1/benchmarks/submissions");
  }

  getPublicSubmission(id: string): Promise<Json> {
    return this.request("GET", `/api/v1/benchmarks/submissions/${encodeURIComponent(id)}`);
  }

  recordPublicSubmissionStatus(id: string, body: Json): Promise<Json> {
    return this.request("POST", `/api/v1/benchmarks/submissions/${encodeURIComponent(id)}/status`, body);
  }

  refreshPublicSubmissionStatus(): Promise<Json> {
    return this.request("POST", "/api/v1/benchmarks/status/refresh", {});
  }

  intakeChallengePack(body: Json): Promise<Json> {
    return this.request("POST", "/api/v1/challenges/packs", body);
  }

  listChallengePacks(): Promise<unknown> {
    return this.request("GET", "/api/v1/challenges/packs");
  }

  getChallengePack(id: string): Promise<Json> {
    return this.request("GET", `/api/v1/challenges/packs/${encodeURIComponent(id)}`);
  }

  evaluateChallengePack(id: string): Promise<Json> {
    return this.request("POST", `/api/v1/challenges/packs/${encodeURIComponent(id)}/evaluate`, {});
  }

  challengePlan(): Promise<Json> {
    return this.request("GET", "/api/v1/challenges/plan");
  }

  validateDoneCriteria(body: Json): Promise<Json> {
    return this.request("POST", "/api/v1/done-criteria/validate", body);
  }

  listDoneEvaluations(subjectKind = "", subjectId = ""): Promise<unknown> {
    const query = new URLSearchParams();
    if (subjectKind) query.set("subject_kind", subjectKind);
    if (subjectId) query.set("subject_id", subjectId);
    const suffix = query.toString() ? `?${query.toString()}` : "";
    return this.request("GET", `/api/v1/done-evaluations${suffix}`);
  }

  getDoneEvaluation(id: string): Promise<Json> {
    return this.request("GET", `/api/v1/done-evaluations/${encodeURIComponent(id)}`);
  }

  evaluateCaseDone(caseId: string): Promise<Json> {
    return this.request("POST", `/api/v1/cases/${encodeURIComponent(caseId)}/done-criteria/evaluate`, {});
  }

  listReplications(subjectKind = "", subjectId = ""): Promise<unknown> {
    const query = new URLSearchParams();
    if (subjectKind) query.set("subject_kind", subjectKind);
    if (subjectId) query.set("subject_id", subjectId);
    const suffix = query.toString() ? `?${query.toString()}` : "";
    return this.request("GET", `/api/v1/replications${suffix}`);
  }

  getReplication(id: string): Promise<Json> {
    return this.request("GET", `/api/v1/replications/${encodeURIComponent(id)}`);
  }

  listEvaluatorLocks(runKind = ""): Promise<unknown> {
    const suffix = runKind ? `?run_kind=${encodeURIComponent(runKind)}` : "";
    return this.request("GET", `/api/v1/evaluator-locks${suffix}`);
  }

  getEvaluatorLock(id: string): Promise<Json> {
    return this.request("GET", `/api/v1/evaluator-locks/${encodeURIComponent(id)}`);
  }

  runTriage(body: Json): Promise<Json> {
    return this.request("POST", "/api/v1/triage", body);
  }

  getTriageRun(id: string): Promise<Json> {
    return this.request("GET", `/api/v1/triage/${encodeURIComponent(id)}`);
  }

  listIntakes(): Promise<unknown> {
    return this.request("GET", "/api/v1/intake");
  }

  getIntake(id: string): Promise<Json> {
    return this.request("GET", `/api/v1/intake/${encodeURIComponent(id)}`);
  }

  confirmIntake(id: string, body: Json): Promise<Json> {
    return this.request("POST", `/api/v1/intake/${encodeURIComponent(id)}/confirm`, body);
  }

  listToolTrust(domainId = ""): Promise<unknown> {
    const suffix = domainId ? `?domain_id=${encodeURIComponent(domainId)}` : "";
    return this.request("GET", `/api/v1/tool-trust${suffix}`);
  }

  listCriticReviews(caseId = ""): Promise<unknown> {
    const suffix = caseId ? `?case_id=${encodeURIComponent(caseId)}` : "";
    return this.request("GET", `/api/v1/critic-reviews${suffix}`);
  }

  getCriticReview(id: string): Promise<Json> {
    return this.request("GET", `/api/v1/critic-reviews/${encodeURIComponent(id)}`);
  }

  approveCriticReview(id: string): Promise<Json> {
    return this.request("POST", `/api/v1/critic-reviews/${encodeURIComponent(id)}/approve`, {});
  }

  listWikiSources(domainId = ""): Promise<unknown> {
    const suffix = domainId ? `?domain_id=${encodeURIComponent(domainId)}` : "";
    return this.request("GET", `/api/v1/wiki/sources${suffix}`);
  }

  ingestWikiSource(body: Json): Promise<Json> {
    return this.request("POST", "/api/v1/wiki/sources", body);
  }

  getWikiSource(id: string): Promise<Json> {
    return this.request("GET", `/api/v1/wiki/sources/${encodeURIComponent(id)}`);
  }

  listWikiPages(domainId = ""): Promise<unknown> {
    const suffix = domainId ? `?domain_id=${encodeURIComponent(domainId)}` : "";
    return this.request("GET", `/api/v1/wiki/pages${suffix}`);
  }

  putWikiPage(body: Json): Promise<Json> {
    return this.request("POST", "/api/v1/wiki/pages", body);
  }

  getWikiPage(id: string): Promise<Json> {
    return this.request("GET", `/api/v1/wiki/pages/${encodeURIComponent(id)}`);
  }

  lintWikiPage(id: string): Promise<Json> {
    return this.request("POST", `/api/v1/wiki/pages/${encodeURIComponent(id)}/lint`, {});
  }

  wikiAnswer(body: Json): Promise<Json> {
    return this.request("POST", "/api/v1/wiki/answer", body);
  }

  renderReport(kind: string, data: Json): Promise<string> {
    return this.request("POST", "/api/v1/reports/render", { kind, data }, "text/html");
  }

  getFindingReport(id: string): Promise<string> {
    return this.request("GET", `/api/v1/findings/${encodeURIComponent(id)}/report`, undefined, "text/html");
  }

  getPatternReport(id: string): Promise<string> {
    return this.request("GET", `/api/v1/patterns/${encodeURIComponent(id)}/report`, undefined, "text/html");
  }

  getScorecardReport(version?: string): Promise<string> {
    if (version) {
      return this.request("GET", `/api/v1/reports/scorecard/${encodeURIComponent(version)}`, undefined, "text/html");
    }
    return this.request("GET", "/api/v1/proveit/scorecard/report", undefined, "text/html");
  }

  getEvaluationReport(id: string): Promise<string> {
    return this.request("GET", `/api/v1/evaluations/${encodeURIComponent(id)}/report`, undefined, "text/html");
  }
}
