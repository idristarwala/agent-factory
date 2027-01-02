package agentfactory

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
)

type recordedRequest struct {
	method string
	path   string
	body   map[string]any
}

func TestClientMethodsHitExpectedEndpoints(t *testing.T) {
	var mu sync.Mutex
	var last recordedRequest
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		body := map[string]any{}
		if len(raw) > 0 {
			_ = json.Unmarshal(raw, &body)
		}
		mu.Lock()
		last = recordedRequest{method: r.Method, path: r.URL.RequestURI(), body: body}
		mu.Unlock()
		if strings.Contains(r.Header.Get("Accept"), "text/html") || strings.HasSuffix(r.URL.Path, "/report") || r.URL.Path == "/metrics" || strings.Contains(r.URL.Path, "/streams/") || r.URL.Query().Get("stream") == "1" {
			w.Header().Set("Content-Type", "text/plain")
			_, _ = io.WriteString(w, "ok")
			return
		}
		if sliceResponse(r) {
			_ = json.NewEncoder(w).Encode([]map[string]any{})
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "id": "x"})
	}))
	defer srv.Close()

	c := New(srv.URL, "tok")
	c.HTTPClient = srv.Client()

	cases := []struct {
		name     string
		call     func() error
		method   string
		path     string
		bodyKeys []string
	}{
		{"Health", func() error { _, err := c.Health(); return err }, http.MethodGet, "/healthz", nil},
		{"Ready", func() error { _, err := c.Ready(); return err }, http.MethodGet, "/readyz", nil},
		{"OpenAPI", func() error { _, err := c.OpenAPI(); return err }, http.MethodGet, "/api/v1/openapi.json", nil},
		{"Status", func() error { _, err := c.Status(); return err }, http.MethodGet, "/api/v1/status", nil},
		{"Me", func() error { _, err := c.Me(); return err }, http.MethodGet, "/api/v1/auth/me", nil},
		{"Login", func() error { _, err := c.Login("tok"); return err }, http.MethodPost, "/api/v1/auth/login", []string{"token"}},
		{"OIDCStatus", func() error { _, err := c.OIDCStatus(); return err }, http.MethodGet, "/api/v1/auth/oidc", nil},
		{"LoadDomain", func() error { _, err := c.LoadDomain(map[string]any{"path": "examples/product-grouping"}); return err }, http.MethodPost, "/api/v1/domains/load", []string{"path"}},
		{"Admit", func() error { _, err := c.Admit(map[string]any{"domain_id": "d", "item_id": "i"}); return err }, http.MethodPost, "/api/v1/cases", []string{"domain_id", "item_id"}},
		{"GetCase", func() error { _, err := c.GetCase("case-1"); return err }, http.MethodGet, "/api/v1/cases/case-1", nil},
		{"ListCases", func() error { _, err := c.ListCases(); return err }, http.MethodGet, "/api/v1/cases", nil},
		{"Decide", func() error { _, err := c.Decide("p1", "accept"); return err }, http.MethodPost, "/api/v1/decide", []string{"proposal_id", "verdict"}},
		{"Turn", func() error { _, err := c.Turn("case-1", "hi"); return err }, http.MethodPost, "/api/v1/cases/case-1/turns", []string{"message"}},
		{"StreamTurn", func() error { _, err := c.StreamTurn("case-1", "hi"); return err }, http.MethodPost, "/api/v1/cases/case-1/turns?stream=1", []string{"message"}},
		{"ReadStream", func() error { _, err := c.ReadStream("case-1", "-1"); return err }, http.MethodGet, "/api/v1/streams/cases/case-1?offset=-1", nil},
		{"ListActors", func() error { _, err := c.ListActors(); return err }, http.MethodGet, "/api/v1/actors", nil},
		{"UpsertActor", func() error { _, err := c.UpsertActor(map[string]any{"id": "a1"}); return err }, http.MethodPost, "/api/v1/actors", []string{"id"}},
		{"ListTokens", func() error { _, err := c.ListTokens(); return err }, http.MethodGet, "/api/v1/tokens", nil},
		{"IssueToken", func() error { _, err := c.IssueToken(map[string]any{"actor_id": "a1"}); return err }, http.MethodPost, "/api/v1/tokens", []string{"actor_id"}},
		{"RevokeToken", func() error { _, err := c.RevokeToken("t1"); return err }, http.MethodDelete, "/api/v1/tokens/t1", nil},
		{"ListSessions", func() error { _, err := c.ListSessions(); return err }, http.MethodGet, "/api/v1/sessions", nil},
		{"RevokeSession", func() error { _, err := c.RevokeSession("s1"); return err }, http.MethodDelete, "/api/v1/sessions/s1", nil},
		{"ListStandingPermissions", func() error { _, err := c.ListStandingPermissions(); return err }, http.MethodGet, "/api/v1/standing-permissions", nil},
		{"GrantStanding", func() error { _, err := c.GrantStanding(map[string]any{"id": "st"}); return err }, http.MethodPost, "/api/v1/standing-permissions", []string{"id"}},
		{"StandingBudget", func() error { _, err := c.StandingBudget("st"); return err }, http.MethodGet, "/api/v1/standing-permissions/st/budget", nil},
		{"WithdrawStanding", func() error { _, err := c.WithdrawStanding("st"); return err }, http.MethodPost, "/api/v1/standing-permissions/st/withdraw", nil},
		{"CosignAuthorization", func() error { _, err := c.CosignAuthorization("a1"); return err }, http.MethodPost, "/api/v1/authorizations/a1/cosign", nil},
		{"ListOverrides", func() error { _, err := c.ListOverrides(); return err }, http.MethodGet, "/api/v1/overrides", nil},
		{"CosignOverride", func() error { _, err := c.CosignOverride("o1"); return err }, http.MethodPost, "/api/v1/overrides/o1/cosign", nil},
		{"ListCheckDrafts", func() error { _, err := c.ListCheckDrafts(); return err }, http.MethodGet, "/api/v1/check-drafts", nil},
		{"ConfirmCheckDraft", func() error { _, err := c.ConfirmCheckDraft("d1"); return err }, http.MethodPost, "/api/v1/check-drafts/d1/confirm", nil},
		{"BacktestCheckDraft", func() error { _, err := c.BacktestCheckDraft("d1"); return err }, http.MethodPost, "/api/v1/check-drafts/d1/backtest", nil},
		{"BacktestCheck", func() error { _, err := c.BacktestCheck("dom", map[string]any{"name": "format"}); return err }, http.MethodPost, "/api/v1/checks/backtest", []string{"domain_id", "check"}},
		{"DriftAttribution", func() error { _, err := c.DriftAttribution("dom"); return err }, http.MethodGet, "/api/v1/drift/attribution?domain_id=dom", nil},
		{"StartMCPOAuth", func() error { _, err := c.StartMCPOAuth("dom", "srv", "http://127.0.0.1/cb"); return err }, http.MethodPost, "/api/v1/mcp/oauth/start", []string{"domain_id", "server", "redirect_url"}},
		{"ListMemories", func() error { _, err := c.ListMemories("dom"); return err }, http.MethodGet, "/api/v1/memories?domain_id=dom", nil},
		{"PromoteMemory", func() error { _, err := c.PromoteMemory("m1"); return err }, http.MethodPost, "/api/v1/memories/m1/promote", nil},
		{"QuarantineMemory", func() error { _, err := c.QuarantineMemory("m1", "reason"); return err }, http.MethodPost, "/api/v1/memories/m1/quarantine", []string{"reason"}},
		{"ListDeferred", func() error { _, err := c.ListDeferred(); return err }, http.MethodGet, "/api/v1/deferred", nil},
		{"ResolveDeferred", func() error { _, err := c.ResolveDeferred("def1", true); return err }, http.MethodPost, "/api/v1/deferred/def1/resolve", []string{"approved"}},
		{"StartInvestigation", func() error { _, err := c.StartInvestigation(map[string]any{"domain_id": "dom"}); return err }, http.MethodPost, "/api/v1/investigations", []string{"domain_id"}},
		{"BuildSwarm", func() error { _, err := c.BuildSwarm(map[string]any{"goal": "sort"}); return err }, http.MethodPost, "/api/v1/swarms/builds", []string{"goal"}},
		{"GetSwarmBuild", func() error { _, err := c.GetSwarmBuild("b1"); return err }, http.MethodGet, "/api/v1/swarms/builds/b1", nil},
		{"Spending", func() error { _, err := c.Spending("dom"); return err }, http.MethodGet, "/api/v1/domains/dom/spending", nil},
		{"SetSpending", func() error { _, err := c.SetSpending("dom", 10, false); return err }, http.MethodPost, "/api/v1/domains/dom/spending", []string{"spending_limit", "unlimited_spending"}},
		{"PastAnswers", func() error { _, err := c.PastAnswers("dom"); return err }, http.MethodGet, "/api/v1/domains/dom/past-answers", nil},
		{"SettlePastAnswer", func() error { _, err := c.SettlePastAnswer("dom", "case-1", "a", "a"); return err }, http.MethodPost, "/api/v1/domains/dom/past-answers", []string{"case_id", "choice", "answer"}},
		{"ListRules", func() error { _, err := c.ListRules("dom"); return err }, http.MethodGet, "/api/v1/domains/dom/rules", nil},
		{"AddRule", func() error { _, err := c.AddRule("dom", "keep sku"); return err }, http.MethodPost, "/api/v1/domains/dom/rules", []string{"statement"}},
		{"LearnRules", func() error { _, err := c.LearnRules("dom"); return err }, http.MethodPost, "/api/v1/domains/dom/rules/learn", nil},
		{"ApproveRule", func() error { _, err := c.ApproveRule("r1", "ok"); return err }, http.MethodPost, "/api/v1/rules/r1/approve", []string{"reason"}},
		{"PauseRule", func() error { _, err := c.PauseRule("r1"); return err }, http.MethodPost, "/api/v1/rules/r1/pause", nil},
		{"ImproveSwarm", func() error { _, err := c.ImproveSwarm("dom"); return err }, http.MethodPost, "/api/v1/domains/dom/improve", nil},
		{"ListInvestigations", func() error { _, err := c.ListInvestigations("dom"); return err }, http.MethodGet, "/api/v1/investigations?domain_id=dom", nil},
		{"GetInvestigation", func() error { _, err := c.GetInvestigation("inv1"); return err }, http.MethodGet, "/api/v1/investigations/inv1", nil},
		{"InvestigationResults", func() error { _, err := c.InvestigationResults("inv1"); return err }, http.MethodGet, "/api/v1/investigations/inv1/results", nil},
		{"CancelInvestigation", func() error { _, err := c.CancelInvestigation("inv1"); return err }, http.MethodPost, "/api/v1/investigations/inv1/cancel", nil},
		{"InvestigationFindings", func() error { _, err := c.InvestigationFindings("inv1"); return err }, http.MethodGet, "/api/v1/investigations/inv1/findings", nil},
		{"PostInvestigationFinding", func() error {
			_, err := c.PostInvestigationFinding("inv1", map[string]any{"statement": "x"})
			return err
		}, http.MethodPost, "/api/v1/investigations/inv1/findings", []string{"statement"}},
		{"InvestigationHypotheses", func() error { _, err := c.InvestigationHypotheses("inv1"); return err }, http.MethodGet, "/api/v1/investigations/inv1/hypotheses", nil},
		{"InvestigationRounds", func() error { _, err := c.InvestigationRounds("inv1"); return err }, http.MethodGet, "/api/v1/investigations/inv1/rounds", nil},
		{"InvestigationPartitions", func() error { _, err := c.InvestigationPartitions("inv1"); return err }, http.MethodGet, "/api/v1/investigations/inv1/partitions", nil},
		{"ListHypotheses", func() error { _, err := c.ListHypotheses("dom", "inv1"); return err }, http.MethodGet, "/api/v1/hypotheses?domain_id=dom&investigation_id=inv1", nil},
		{"InvestigationTree", func() error { _, err := c.InvestigationTree("inv1"); return err }, http.MethodGet, "/api/v1/investigations/inv1/tree", nil},
		{"InvestigationTraces", func() error { _, err := c.InvestigationTraces("inv1"); return err }, http.MethodGet, "/api/v1/investigations/inv1/traces", nil},
		{"ListPatternsByImpact", func() error { _, err := c.ListPatternsByImpact("dom"); return err }, http.MethodGet, "/api/v1/patterns?domain_id=dom&sort=impact", nil},
		{"ListDataRequests", func() error { _, err := c.ListDataRequests("dom"); return err }, http.MethodGet, "/api/v1/data-requests?domain_id=dom", nil},
		{"ListExperiments", func() error { _, err := c.ListExperiments("dom"); return err }, http.MethodGet, "/api/v1/outcomes/experiments?domain_id=dom", nil},
		{"RecordExperiment", func() error { _, err := c.RecordExperiment(map[string]any{"domain_id": "dom"}); return err }, http.MethodPost, "/api/v1/outcomes/experiments", []string{"domain_id"}},
		{"ListRollouts", func() error { _, err := c.ListRollouts("dom"); return err }, http.MethodGet, "/api/v1/rollouts?domain_id=dom", nil},
		{"ProposeRollout", func() error { _, err := c.ProposeRollout(map[string]any{"finding_id": "f"}); return err }, http.MethodPost, "/api/v1/rollouts", []string{"finding_id"}},
		{"StartRollout", func() error { _, err := c.StartRollout("rol1"); return err }, http.MethodPost, "/api/v1/rollouts/rol1/start", nil},
		{"ObserveRollout", func() error { _, err := c.ObserveRollout("rol1", []map[string]any{{"id": "r"}}); return err }, http.MethodPost, "/api/v1/rollouts/rol1/observe", []string{"rows"}},
		{"StopRollout", func() error { _, err := c.StopRollout("rol1", "why"); return err }, http.MethodPost, "/api/v1/rollouts/rol1/stop", []string{"reason"}},
		{"RecordOutcome", func() error { _, err := c.RecordOutcome(map[string]any{"id": "o"}); return err }, http.MethodPost, "/api/v1/outcomes", []string{"id"}},
		{"RecordOutcomeBatch", func() error { _, err := c.RecordOutcomeBatch([]map[string]any{{"id": "o"}}); return err }, http.MethodPost, "/api/v1/outcomes/batch", []string{"outcomes"}},
		{"ListOutcomes", func() error { _, err := c.ListOutcomes("dom"); return err }, http.MethodGet, "/api/v1/outcomes?domain_id=dom", nil},
		{"ListPredictions", func() error { _, err := c.ListPredictions("dom"); return err }, http.MethodGet, "/api/v1/predictions?domain_id=dom", nil},
		{"ForecastCalibration", func() error { _, err := c.ForecastCalibration("dom"); return err }, http.MethodGet, "/api/v1/calibration?domain_id=dom", nil},
		{"PullOutcomes", func() error { _, err := c.PullOutcomes("dom"); return err }, http.MethodPost, "/api/v1/outcomes/pull", []string{"domain_id"}},
		{"RunBacktest", func() error { _, err := c.RunBacktest(map[string]any{"domain_id": "dom"}); return err }, http.MethodPost, "/api/v1/backtests", []string{"domain_id"}},
		{"ListBacktests", func() error { _, err := c.ListBacktests("dom"); return err }, http.MethodGet, "/api/v1/backtests?domain_id=dom", nil},
		{"GetBacktest", func() error { _, err := c.GetBacktest("bt1"); return err }, http.MethodGet, "/api/v1/backtests/bt1", nil},
		{"RunRollingBacktest", func() error { _, err := c.RunRollingBacktest("dom", "1d", []string{"2026-01-01"}); return err }, http.MethodPost, "/api/v1/backtests/rolling", []string{"domain_id", "horizon", "cutoffs"}},
		{"ReassessLessons", func() error { _, err := c.ReassessLessons("dom"); return err }, http.MethodPost, "/api/v1/lessons/reassess", []string{"domain_id"}},
		{"RunGenerality", func() error { _, err := c.RunGenerality(map[string]any{}); return err }, http.MethodPost, "/api/v1/generality", nil},
		{"ListGenerality", func() error { _, err := c.ListGenerality(); return err }, http.MethodGet, "/api/v1/generality", nil},
		{"GetGenerality", func() error { _, err := c.GetGenerality("g1"); return err }, http.MethodGet, "/api/v1/generality/g1", nil},
		{"RunLearningCurve", func() error { _, err := c.RunLearningCurve(map[string]any{}); return err }, http.MethodPost, "/api/v1/learning-curves", nil},
		{"ListLearningCurves", func() error { _, err := c.ListLearningCurves(); return err }, http.MethodGet, "/api/v1/learning-curves", nil},
		{"GetLearningCurve", func() error { _, err := c.GetLearningCurve("lc1"); return err }, http.MethodGet, "/api/v1/learning-curves/lc1", nil},
		{"ResumeLearningCurve", func() error { _, err := c.ResumeLearningCurve("lc1"); return err }, http.MethodPost, "/api/v1/learning-curves/lc1/resume", nil},
		{"HoldoutSplit", func() error { _, err := c.HoldoutSplit("dom"); return err }, http.MethodGet, "/api/v1/domains/dom/holdout-split", nil},
		{"DiscoveryCases", func() error { _, err := c.DiscoveryCases("dom"); return err }, http.MethodGet, "/api/v1/domains/dom/discovery-cases", nil},
		{"StartDiscoveryRun", func() error { _, err := c.StartDiscoveryRun("dom"); return err }, http.MethodPost, "/api/v1/discovery-runs", []string{"domain_id"}},
		{"GetDiscoveryRun", func() error { _, err := c.GetDiscoveryRun("dr1"); return err }, http.MethodGet, "/api/v1/discovery-runs/dr1", nil},
		{"RecordHypothesis", func() error { _, err := c.RecordHypothesis("dr1", map[string]any{"claim": "x"}); return err }, http.MethodPost, "/api/v1/discovery-runs/dr1/hypotheses", []string{"claim"}},
		{"CloseDiscoveryRun", func() error { _, err := c.CloseDiscoveryRun("dr1"); return err }, http.MethodPost, "/api/v1/discovery-runs/dr1/close", nil},
		{"ValidatePattern", func() error { _, err := c.ValidatePattern(map[string]any{"id": "p"}); return err }, http.MethodPost, "/api/v1/patterns/validate", []string{"id"}},
		{"GetPattern", func() error { _, err := c.GetPattern("p1"); return err }, http.MethodGet, "/api/v1/patterns/p1", nil},
		{"ListPatterns", func() error { _, err := c.ListPatterns(); return err }, http.MethodGet, "/api/v1/patterns", nil},
		{"SubmitFinding", func() error { _, err := c.SubmitFinding(map[string]any{"statement": "x"}); return err }, http.MethodPost, "/api/v1/findings", []string{"statement"}},
		{"GetFinding", func() error { _, err := c.GetFinding("f1"); return err }, http.MethodGet, "/api/v1/findings/f1", nil},
		{"ListFindings", func() error { _, err := c.ListFindings(); return err }, http.MethodGet, "/api/v1/findings", nil},
		{"ReviewPattern", func() error { _, err := c.ReviewPattern("p1", map[string]any{"verdict": "approve"}); return err }, http.MethodPost, "/api/v1/patterns/p1/review", []string{"verdict"}},
		{"PatternAudit", func() error { _, err := c.PatternAudit("p1"); return err }, http.MethodGet, "/api/v1/patterns/p1/audit", nil},
		{"MonitorPatterns", func() error { _, err := c.MonitorPatterns(); return err }, http.MethodPost, "/api/v1/patterns/monitor", nil},
		{"ListPatternAlerts", func() error { _, err := c.ListPatternAlerts(); return err }, http.MethodGet, "/api/v1/pattern-alerts", nil},
		{"AckPatternAlert", func() error { _, err := c.AckPatternAlert("al1"); return err }, http.MethodPost, "/api/v1/pattern-alerts/al1/ack", nil},
		{"ProveItCatalog", func() error { _, err := c.ProveItCatalog(); return err }, http.MethodGet, "/api/v1/proveit/catalog", nil},
		{"ListProveItBaselines", func() error { _, err := c.ListProveItBaselines(); return err }, http.MethodGet, "/api/v1/proveit/baselines", nil},
		{"RecordProveItBaseline", func() error { _, err := c.RecordProveItBaseline(map[string]any{"id": "b"}); return err }, http.MethodPost, "/api/v1/proveit/baselines", []string{"id"}},
		{"GetProveItBaseline", func() error { _, err := c.GetProveItBaseline("b1"); return err }, http.MethodGet, "/api/v1/proveit/baselines/b1", nil},
		{"ListProveItHoldouts", func() error { _, err := c.ListProveItHoldouts(); return err }, http.MethodGet, "/api/v1/proveit/holdouts", nil},
		{"FreezeProveItRelease", func() error { _, err := c.FreezeProveItRelease(map[string]any{}); return err }, http.MethodPost, "/api/v1/proveit/holdouts", nil},
		{"GetProveItHoldout", func() error { _, err := c.GetProveItHoldout("h1"); return err }, http.MethodGet, "/api/v1/proveit/holdouts/h1", nil},
		{"GetProveItFDRGate", func() error { _, err := c.GetProveItFDRGate(); return err }, http.MethodGet, "/api/v1/proveit/fdr-gate", nil},
		{"RunProveItFDRGate", func() error { _, err := c.RunProveItFDRGate(map[string]any{}); return err }, http.MethodPost, "/api/v1/proveit/fdr-gate", nil},
		{"RunProveItReleaseGate", func() error { _, err := c.RunProveItReleaseGate(map[string]any{}); return err }, http.MethodPost, "/api/v1/proveit/release-gate", nil},
		{"ProveItDiscover", func() error { _, err := c.ProveItDiscover(map[string]any{}); return err }, http.MethodPost, "/api/v1/proveit/discover", nil},
		{"ListProveItScorecards", func() error { _, err := c.ListProveItScorecards(); return err }, http.MethodGet, "/api/v1/proveit/scorecards", nil},
		{"GetProveItScorecard", func() error { _, err := c.GetProveItScorecard(); return err }, http.MethodGet, "/api/v1/proveit/scorecard", nil},
		{"GetProveItScorecardVersion", func() error { _, err := c.GetProveItScorecardVersion("1.3.3"); return err }, http.MethodGet, "/api/v1/proveit/scorecard/1.3.3", nil},
		{"GenerateProveItScorecard", func() error { _, err := c.GenerateProveItScorecard(map[string]any{}); return err }, http.MethodPost, "/api/v1/proveit/scorecard", nil},
		{"StatsBinomial", func() error { _, err := c.StatsBinomial(1, 2); return err }, http.MethodPost, "/api/v1/stats/binomial", []string{"k", "n"}},
		{"StatsAdjust", func() error { _, err := c.StatsAdjust([]float64{0.1}, "holm"); return err }, http.MethodPost, "/api/v1/stats/adjust", []string{"p_values", "method"}},
		{"StatsSliceSearch", func() error { _, err := c.StatsSliceSearch(map[string]any{}); return err }, http.MethodPost, "/api/v1/stats/slice-search", nil},
		{"ScoreBusinessValue", func() error { _, err := c.ScoreBusinessValue(map[string]any{}); return err }, http.MethodPost, "/api/v1/business-value", nil},
		{"ListBusinessValue", func() error { _, err := c.ListBusinessValue(); return err }, http.MethodGet, "/api/v1/business-value", nil},
		{"GetBusinessValue", func() error { _, err := c.GetBusinessValue("bv1"); return err }, http.MethodGet, "/api/v1/business-value/bv1", nil},
		{"PreparePublicSubmission", func() error { _, err := c.PreparePublicSubmission(map[string]any{}); return err }, http.MethodPost, "/api/v1/benchmarks/submissions", nil},
		{"ListPublicSubmissions", func() error { _, err := c.ListPublicSubmissions(); return err }, http.MethodGet, "/api/v1/benchmarks/submissions", nil},
		{"GetPublicSubmission", func() error { _, err := c.GetPublicSubmission("ps1"); return err }, http.MethodGet, "/api/v1/benchmarks/submissions/ps1", nil},
		{"RecordPublicSubmissionStatus", func() error {
			_, err := c.RecordPublicSubmissionStatus("ps1", map[string]any{"status": "local"})
			return err
		}, http.MethodPost, "/api/v1/benchmarks/submissions/ps1/status", []string{"status"}},
		{"RefreshPublicSubmissionStatus", func() error { _, err := c.RefreshPublicSubmissionStatus(); return err }, http.MethodPost, "/api/v1/benchmarks/status/refresh", nil},
		{"IntakeChallengePack", func() error { _, err := c.IntakeChallengePack(map[string]any{}); return err }, http.MethodPost, "/api/v1/challenges/packs", nil},
		{"ListChallengePacks", func() error { _, err := c.ListChallengePacks(); return err }, http.MethodGet, "/api/v1/challenges/packs", nil},
		{"GetChallengePack", func() error { _, err := c.GetChallengePack("cp1"); return err }, http.MethodGet, "/api/v1/challenges/packs/cp1", nil},
		{"EvaluateChallengePack", func() error { _, err := c.EvaluateChallengePack("cp1"); return err }, http.MethodPost, "/api/v1/challenges/packs/cp1/evaluate", nil},
		{"ValidateDoneCriteria", func() error { _, err := c.ValidateDoneCriteria(map[string]any{}); return err }, http.MethodPost, "/api/v1/done-criteria/validate", nil},
		{"ListDoneEvaluations", func() error { _, err := c.ListDoneEvaluations("case", "c1"); return err }, http.MethodGet, "/api/v1/done-evaluations?subject_id=c1&subject_kind=case", nil},
		{"GetDoneEvaluation", func() error { _, err := c.GetDoneEvaluation("de1"); return err }, http.MethodGet, "/api/v1/done-evaluations/de1", nil},
		{"EvaluateCaseDone", func() error { _, err := c.EvaluateCaseDone("c1"); return err }, http.MethodPost, "/api/v1/cases/c1/done-criteria/evaluate", nil},
		{"ListReplications", func() error { _, err := c.ListReplications("finding", "f1"); return err }, http.MethodGet, "/api/v1/replications?subject_id=f1&subject_kind=finding", nil},
		{"GetReplication", func() error { _, err := c.GetReplication("r1"); return err }, http.MethodGet, "/api/v1/replications/r1", nil},
		{"ListEvaluatorLocks", func() error { _, err := c.ListEvaluatorLocks("eval"); return err }, http.MethodGet, "/api/v1/evaluator-locks?run_kind=eval", nil},
		{"GetEvaluatorLock", func() error { _, err := c.GetEvaluatorLock("lk1"); return err }, http.MethodGet, "/api/v1/evaluator-locks/lk1", nil},
		{"ListToolTrust", func() error { _, err := c.ListToolTrust("dom"); return err }, http.MethodGet, "/api/v1/tool-trust?domain_id=dom", nil},
		{"ListCriticReviews", func() error { _, err := c.ListCriticReviews("c1"); return err }, http.MethodGet, "/api/v1/critic-reviews?case_id=c1", nil},
		{"ListWikiSources", func() error { _, err := c.ListWikiSources("dom"); return err }, http.MethodGet, "/api/v1/wiki/sources?domain_id=dom", nil},
		{"IngestWikiSource", func() error { _, err := c.IngestWikiSource(map[string]any{"path": "a.md"}); return err }, http.MethodPost, "/api/v1/wiki/sources", []string{"path"}},
		{"GetWikiSource", func() error { _, err := c.GetWikiSource("ws1"); return err }, http.MethodGet, "/api/v1/wiki/sources/ws1", nil},
		{"ListWikiPages", func() error { _, err := c.ListWikiPages("dom"); return err }, http.MethodGet, "/api/v1/wiki/pages?domain_id=dom", nil},
		{"RunTriage", func() error { _, err := c.RunTriage(map[string]any{}); return err }, http.MethodPost, "/api/v1/triage", nil},
		{"GetTriageRun", func() error { _, err := c.GetTriageRun("tr1"); return err }, http.MethodGet, "/api/v1/triage/tr1", nil},
		{"ListIntakes", func() error { _, err := c.ListIntakes(); return err }, http.MethodGet, "/api/v1/intake", nil},
		{"GetIntake", func() error { _, err := c.GetIntake("in1"); return err }, http.MethodGet, "/api/v1/intake/in1", nil},
		{"ConfirmIntake", func() error { _, err := c.ConfirmIntake("in1", map[string]any{"restatement": "goal"}); return err }, http.MethodPost, "/api/v1/intake/in1/confirm", []string{"restatement"}},
		{"GetCriticReview", func() error { _, err := c.GetCriticReview("cr1"); return err }, http.MethodGet, "/api/v1/critic-reviews/cr1", nil},
		{"ApproveCriticReview", func() error { _, err := c.ApproveCriticReview("cr1"); return err }, http.MethodPost, "/api/v1/critic-reviews/cr1/approve", nil},
		{"PutWikiPage", func() error { _, err := c.PutWikiPage(map[string]any{"path": "a.md"}); return err }, http.MethodPost, "/api/v1/wiki/pages", []string{"path"}},
		{"GetWikiPage", func() error { _, err := c.GetWikiPage("wp1"); return err }, http.MethodGet, "/api/v1/wiki/pages/wp1", nil},
		{"LintWikiPage", func() error { _, err := c.LintWikiPage("wp1"); return err }, http.MethodPost, "/api/v1/wiki/pages/wp1/lint", nil},
		{"WikiAnswer", func() error { _, err := c.WikiAnswer(map[string]any{"q": "why"}); return err }, http.MethodPost, "/api/v1/wiki/answer", []string{"q"}},
		{"ChallengePlan", func() error { _, err := c.ChallengePlan(); return err }, http.MethodGet, "/api/v1/challenges/plan", nil},
		{"RenderReport", func() error { _, err := c.RenderReport("finding", map[string]any{"id": "f"}); return err }, http.MethodPost, "/api/v1/reports/render", []string{"kind", "data"}},
		{"GetFindingReport", func() error { _, err := c.GetFindingReport("f1"); return err }, http.MethodGet, "/api/v1/findings/f1/report", nil},
		{"GetPatternReport", func() error { _, err := c.GetPatternReport("p1"); return err }, http.MethodGet, "/api/v1/patterns/p1/report", nil},
		{"GetScorecardReport", func() error { _, err := c.GetScorecardReport("latest"); return err }, http.MethodGet, "/api/v1/proveit/scorecard/report", nil},
		{"GetScorecardReportVersion", func() error { _, err := c.GetScorecardReport("1.3.3"); return err }, http.MethodGet, "/api/v1/reports/scorecard/1.3.3", nil},
		{"GetEvaluationReport", func() error { _, err := c.GetEvaluationReport("e1"); return err }, http.MethodGet, "/api/v1/evaluations/e1/report", nil},
		{"MetricsText", func() error { _, err := c.MetricsText(); return err }, http.MethodGet, "/metrics", nil},
		{"StreamTurnEvents", func() error {
			events, err := c.StreamTurnEvents(context.Background(), "case-1", "hi")
			if err != nil {
				return err
			}
			for range events {
			}
			return nil
		}, http.MethodPost, "/api/v1/cases/case-1/turns?stream=1", []string{"message"}},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if err := tc.call(); err != nil {
				t.Fatal(err)
			}
			mu.Lock()
			got := last
			mu.Unlock()
			if got.method != tc.method || got.path != tc.path {
				t.Fatalf("got %s %s, want %s %s", got.method, got.path, tc.method, tc.path)
			}
			for _, key := range tc.bodyKeys {
				if _, ok := got.body[key]; !ok {
					t.Fatalf("body missing %s: %#v", key, got.body)
				}
			}
		})
	}

	if _, err := c.url("https://evil.example/api"); err == nil {
		t.Fatal("expected off-origin path refusal")
	}
	fail := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusTeapot)
		_, _ = io.WriteString(w, "nope")
	}))
	defer fail.Close()
	bad := New(fail.URL, "tok")
	bad.HTTPClient = fail.Client()
	if _, err := bad.Health(); err == nil {
		t.Fatal("expected HTTP error")
	}
	if _, err := bad.MetricsText(); err == nil {
		t.Fatal("expected metrics error")
	}
	if _, err := bad.StreamTurn("case-1", "hi"); err == nil {
		t.Fatal("expected stream error")
	}
	if _, err := bad.StreamTurnEvents(context.Background(), "case-1", "hi"); err == nil {
		t.Fatal("expected stream events error")
	}
}

func sliceResponse(r *http.Request) bool {
	if r.Method != http.MethodGet {
		return false
	}
	path := r.URL.Path
	switch {
	case strings.HasSuffix(path, "/past-answers"), strings.HasSuffix(path, "/rules"),
		path == "/api/v1/done-evaluations", path == "/api/v1/replications",
		path == "/api/v1/evaluator-locks", path == "/api/v1/tool-trust",
		path == "/api/v1/critic-reviews", path == "/api/v1/wiki/sources",
		path == "/api/v1/wiki/pages", path == "/api/v1/intake":
		return true
	}
	return false
}
