package api

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"io/fs"
	"net"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/idristarwala/agent-factory/internal/auth"
	"github.com/idristarwala/agent-factory/internal/confine"
	"github.com/idristarwala/agent-factory/internal/domains"
	"github.com/idristarwala/agent-factory/internal/engine"
	"github.com/idristarwala/agent-factory/internal/errs"
	"github.com/idristarwala/agent-factory/internal/model"
	"github.com/idristarwala/agent-factory/internal/obs"
	"github.com/idristarwala/agent-factory/internal/openapi"
	"github.com/idristarwala/agent-factory/internal/store"
)

type ctxKey int

const principalKey ctxKey = 1

type Server struct {
	Factory          *engine.Factory
	UI               fs.FS
	AllowedRoot      string
	DisableRateLimit bool
	trusted          []*net.IPNet
	loginLimit       *limiter
	webhookLimit     *limiter
	llmLimit         *limiter
}

func New(f *engine.Factory, ui fs.FS) *Server {
	return &Server{
		Factory: f, UI: ui, AllowedRoot: confine.RootFromEnv(),
		trusted:      parseTrustedProxies(os.Getenv("AGENT_FACTORY_TRUSTED_PROXIES")),
		loginLimit:   newLimiter(envRate("AGENT_FACTORY_RATE_LIMIT_LOGIN", 20)),
		webhookLimit: newLimiter(envRate("AGENT_FACTORY_RATE_LIMIT_WEBHOOK", 120)),
		llmLimit:     newLimiter(envRate("AGENT_FACTORY_RATE_LIMIT_LLM", 180)),
	}
}

func (s *Server) fac(r *http.Request) *engine.Factory {
	if s == nil || s.Factory == nil {
		return nil
	}
	if r == nil {
		return s.Factory
	}
	return s.Factory.WithTenant(r.Context())
}

func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", s.health)
	mux.HandleFunc("GET /readyz", s.ready)
	mux.HandleFunc("GET /metrics", s.prometheus)
	mux.HandleFunc("GET /api/openapi.json", s.openapiSpec)
	mux.HandleFunc("POST /api/auth/login", s.login)
	mux.HandleFunc("POST /api/auth/logout", s.logout)
	mux.HandleFunc("GET /api/auth/me", s.me)
	mux.HandleFunc("GET /api/auth/oidc", s.oidcStatus)
	mux.HandleFunc("GET /api/auth/oidc/login", s.oidcLogin)
	mux.HandleFunc("GET /api/auth/oidc/callback", s.oidcCallback)
	mux.HandleFunc("GET /api/actors", s.actors)
	mux.HandleFunc("POST /api/actors", s.actors)
	mux.HandleFunc("/api/actors/", s.actorByID)
	mux.HandleFunc("GET /api/tokens", s.tokens)
	mux.HandleFunc("POST /api/tokens", s.tokens)
	mux.HandleFunc("/api/tokens/", s.tokenByID)
	mux.HandleFunc("GET /api/sessions", s.sessions)
	mux.HandleFunc("/api/sessions/", s.sessionByID)
	mux.HandleFunc("GET /api/standing-permissions", s.standingPermissions)
	mux.HandleFunc("POST /api/standing-permissions", s.standingPermissions)
	mux.HandleFunc("/api/standing-permissions/", s.standingPermissionByID)
	mux.HandleFunc("GET /api/review/queue", s.reviewQueue)
	mux.HandleFunc("GET /api/review/calibration", s.calibration)
	mux.HandleFunc("POST /api/review/tick", s.reviewTick)
	mux.HandleFunc("GET /api/overrides", s.overrides)
	mux.HandleFunc("/api/overrides/", s.overrideByID)
	mux.HandleFunc("GET /api/status", s.status)
	mux.HandleFunc("GET /api/cases", s.cases)
	mux.HandleFunc("POST /api/cases", s.admit)
	mux.HandleFunc("/api/cases/", s.caseByID)
	mux.HandleFunc("GET /api/questions", s.listQuestions)
	mux.HandleFunc("/api/questions/", s.questions)
	mux.HandleFunc("GET /api/metrics", s.metrics)
	mux.HandleFunc("GET /api/proposals", s.proposals)
	mux.HandleFunc("GET /api/lessons", s.lessons)
	mux.HandleFunc("GET /api/actions", s.actions)
	mux.HandleFunc("/api/actions/", s.actionByID)
	mux.HandleFunc("GET /api/deliveries", s.deliveries)
	mux.HandleFunc("/api/deliveries/", s.deliveryByID)
	mux.HandleFunc("GET /api/evaluations", s.evaluations)
	mux.HandleFunc("POST /api/evaluations", s.evaluations)
	mux.HandleFunc("GET /api/evaluations/{id}/report", s.evaluationReport)
	mux.HandleFunc("GET /api/trigger-runs", s.triggerRuns)
	mux.HandleFunc("GET /api/explain/", s.explain)
	mux.HandleFunc("POST /api/define", s.define)
	mux.HandleFunc("POST /api/domains/load", s.loadDomain)
	mux.HandleFunc("GET /api/domains", s.domains)
	mux.HandleFunc("/api/domains/", s.domainByID)
	mux.HandleFunc("/api/shadow", s.shadow)
	mux.HandleFunc("/api/shadow/", s.shadowByID)
	mux.HandleFunc("GET /api/specialists", s.specialists)
	mux.HandleFunc("/api/specialists/", s.specialistsByID)
	mux.HandleFunc("POST /api/admit", s.admit)
	mux.HandleFunc("POST /api/observe", s.observe)
	mux.HandleFunc("POST /api/propose", s.propose)
	mux.HandleFunc("POST /api/check", s.check)
	mux.HandleFunc("POST /api/decide", s.decide)
	mux.HandleFunc("POST /api/preview", s.preview)
	mux.HandleFunc("POST /api/authorize", s.authorize)
	mux.HandleFunc("/api/authorizations/", s.authorizationByID)
	mux.HandleFunc("POST /api/execute", s.execute)
	mux.HandleFunc("POST /api/settle", s.settle)
	mux.HandleFunc("POST /api/feedback", s.feedback)
	mux.HandleFunc("POST /api/corrections", s.corrections)
	mux.HandleFunc("POST /api/lessons/pause", s.pause)
	mux.HandleFunc("POST /api/lessons/withdraw", s.withdraw)
	mux.HandleFunc("POST /api/lessons/activate", s.activate)
	mux.HandleFunc("POST /api/lessons/confirm-understanding", s.confirmUnderstanding)
	mux.HandleFunc("POST /api/feedback/confirm", s.confirmUnderstanding)
	mux.HandleFunc("POST /api/lessons/classify", s.classifyLesson)
	mux.HandleFunc("POST /api/lessons/prepare-activation", s.prepareActivation)
	mux.HandleFunc("POST /api/lessons/assess", s.assessLesson)
	mux.HandleFunc("POST /api/lessons/assess-estimate", s.assessEstimate)
	mux.HandleFunc("POST /api/lessons/reassess", s.reassessLessons)
	mux.HandleFunc("POST /api/lessons/preview-activation", s.previewActivation)
	mux.HandleFunc("POST /api/discovery-runs", s.discoveryRuns)
	mux.HandleFunc("/api/discovery-runs/", s.discoveryRunByID)
	mux.HandleFunc("POST /api/patterns/validate", s.validatePattern)
	mux.HandleFunc("GET /api/patterns", s.patternList)
	mux.HandleFunc("GET /api/patterns/{id}/report", s.patternReport)
	mux.HandleFunc("/api/patterns/", s.patternByID)
	mux.HandleFunc("GET /api/findings", s.findings)
	mux.HandleFunc("POST /api/findings", s.findings)
	mux.HandleFunc("GET /api/findings/{id}/report", s.findingReport)
	mux.HandleFunc("/api/findings/", s.findingByID)
	mux.HandleFunc("GET /api/pattern-alerts", s.patternAlerts)
	mux.HandleFunc("/api/pattern-alerts/", s.patternAlertByID)
	mux.HandleFunc("GET /api/conflicts", s.conflicts)
	mux.HandleFunc("/api/conflicts/", s.conflictByID)
	mux.HandleFunc("GET /api/pins", s.pins)
	mux.HandleFunc("POST /api/pins", s.pins)
	mux.HandleFunc("/api/pins/", s.pinByID)
	mux.HandleFunc("GET /api/proposal-sets", s.proposalSets)
	mux.HandleFunc("POST /api/proposal-sets", s.proposalSets)
	mux.HandleFunc("/api/proposal-sets/", s.proposalSetByID)
	mux.HandleFunc("GET /api/approvals/groups", s.approvalGroups)
	mux.HandleFunc("POST /api/approvals/bulk-preview", s.bulkPreview)
	mux.HandleFunc("POST /api/approvals/bulk-decide", s.bulkDecide)
	mux.HandleFunc("GET /api/addons", s.addons)
	mux.HandleFunc("POST /api/addons", s.addons)
	mux.HandleFunc("/api/addons/", s.addonByID)
	mux.HandleFunc("GET /api/memories", s.memories)
	mux.HandleFunc("/api/memories/", s.memoryByID)
	mux.HandleFunc("POST /api/mcp", s.memoryMCP)
	mux.HandleFunc("POST /api/mcp/oauth/start", s.mcpOAuthStart)
	mux.HandleFunc("GET /api/mcp/oauth/callback", s.mcpOAuthCallback)
	mux.HandleFunc("GET /api/drift", s.drift)
	mux.HandleFunc("GET /api/drift/attribution", s.driftAttribution)
	mux.HandleFunc("POST /api/checks/backtest", s.checkBacktest)
	mux.HandleFunc("GET /api/outcomes", s.outcomes)
	mux.HandleFunc("POST /api/outcomes", s.outcomes)
	mux.HandleFunc("POST /api/outcomes/batch", s.outcomeBatch)
	mux.HandleFunc("POST /api/outcomes/pull", s.outcomePull)
	mux.HandleFunc("GET /api/outcomes/experiments", s.experimentReadouts)
	mux.HandleFunc("POST /api/outcomes/experiments", s.experimentReadouts)
	mux.HandleFunc("GET /api/predictions", s.predictions)
	mux.HandleFunc("GET /api/calibration", s.liveCalibration)
	mux.HandleFunc("GET /api/outcome-autonomy", s.outcomeAutonomy)
	mux.HandleFunc("GET /api/outcome-autonomy/trust", s.outcomeAutonomyTrust)
	mux.HandleFunc("GET /api/outcome-autonomy/audit", s.outcomeAutonomyAudit)
	mux.HandleFunc("POST /api/outcome-autonomy/tick", s.outcomeAutonomyTick)
	mux.HandleFunc("POST /api/outcome-autonomy/confirm", s.outcomeAutonomyConfirm)
	mux.HandleFunc("GET /api/backtests", s.backtests)
	mux.HandleFunc("POST /api/backtests", s.backtests)
	mux.HandleFunc("POST /api/backtests/rolling", s.rollingBacktest)
	mux.HandleFunc("GET /api/backtests/{id}", s.backtestByID)
	mux.HandleFunc("GET /api/circuit-breakers", s.circuitBreakers)
	mux.HandleFunc("GET /api/notifications", s.notifications)
	mux.HandleFunc("GET /api/gaps", s.gaps)
	mux.HandleFunc("/api/gaps/", s.gapByID)
	mux.HandleFunc("GET /api/check-drafts", s.checkDrafts)
	mux.HandleFunc("/api/check-drafts/", s.checkDraftByID)
	mux.HandleFunc("GET /api/lessons/replay-progress", s.replayProgress)
	mux.HandleFunc("/api/streams/", s.streams)
	mux.HandleFunc("/api/streams", s.streams)
	mux.HandleFunc("/api/events/stream", s.eventsStreamAlias)
	mux.HandleFunc("GET /api/swarms/builds", s.listSwarmBuilds)
	mux.HandleFunc("POST /api/rules/{id}/approve", s.approveRule)
	mux.HandleFunc("POST /api/rules/{id}/pause", s.pauseRule)
	mux.HandleFunc("POST /api/swarms/builds", s.startSwarmBuild)
	mux.HandleFunc("GET /api/swarms/builds/{id}", s.swarmBuild)
	mux.HandleFunc("GET /api/investigations", s.investigations)
	mux.HandleFunc("POST /api/investigations", s.investigations)
	mux.HandleFunc("/api/investigations/", s.investigationByID)
	mux.HandleFunc("GET /api/hypotheses", s.hypotheses)
	mux.HandleFunc("GET /api/data-requests", s.dataRequests)
	mux.HandleFunc("GET /api/rollouts", s.rollouts)
	mux.HandleFunc("POST /api/rollouts", s.rollouts)
	mux.HandleFunc("POST /api/rollouts/{id}/start", s.startRollout)
	mux.HandleFunc("POST /api/rollouts/{id}/observe", s.observeRollout)
	mux.HandleFunc("POST /api/rollouts/{id}/stop", s.stopRollout)
	mux.HandleFunc("GET /api/proveit/catalog", s.proveitCatalog)
	mux.HandleFunc("GET /api/proveit/baselines", s.proveitBaselines)
	mux.HandleFunc("POST /api/proveit/baselines", s.proveitBaselines)
	mux.HandleFunc("/api/proveit/baselines/", s.proveitBaselineByID)
	mux.HandleFunc("GET /api/proveit/holdouts", s.proveitHoldouts)
	mux.HandleFunc("POST /api/proveit/holdouts", s.proveitHoldouts)
	mux.HandleFunc("/api/proveit/holdouts/", s.proveitHoldoutByDomain)
	mux.HandleFunc("GET /api/proveit/fdr-gate", s.proveitFDRGate)
	mux.HandleFunc("POST /api/proveit/fdr-gate", s.proveitFDRGate)
	mux.HandleFunc("POST /api/proveit/release-gate", s.proveitReleaseGate)
	mux.HandleFunc("POST /api/proveit/discover", s.proveitDiscover)
	mux.HandleFunc("GET /api/proveit/scorecards", s.proveitScorecards)
	mux.HandleFunc("GET /api/proveit/scorecard", s.proveitScorecard)
	mux.HandleFunc("POST /api/proveit/scorecard", s.proveitScorecard)
	mux.HandleFunc("GET /api/proveit/scorecard/{version}", s.proveitScorecardByVersion)
	mux.HandleFunc("GET /api/proveit/scorecard/report", s.scorecardReport)
	mux.HandleFunc("POST /api/reports/render", s.renderReport)
	mux.HandleFunc("GET /api/reports/scorecard", s.scorecardReport)
	mux.HandleFunc("GET /api/reports/scorecard/{version}", s.scorecardReportByVersion)
	mux.HandleFunc("POST /api/stats/binomial", s.statsBinomial)
	mux.HandleFunc("POST /api/stats/adjust", s.statsAdjust)
	mux.HandleFunc("POST /api/stats/slice-search", s.statsSliceSearch)
	mux.HandleFunc("GET /api/business-value", s.businessValue)
	mux.HandleFunc("POST /api/business-value", s.businessValue)
	mux.HandleFunc("/api/business-value/", s.businessValueByID)
	mux.HandleFunc("GET /api/benchmarks/submissions", s.publicSubmissions)
	mux.HandleFunc("POST /api/benchmarks/submissions", s.publicSubmissions)
	mux.HandleFunc("/api/benchmarks/submissions/", s.publicSubmissionByID)
	mux.HandleFunc("POST /api/benchmarks/status/refresh", s.publicSubmissionRefresh)
	mux.HandleFunc("GET /api/challenges/packs", s.challengePacks)
	mux.HandleFunc("POST /api/challenges/packs", s.challengePacks)
	mux.HandleFunc("/api/challenges/packs/", s.challengePackByID)
	mux.HandleFunc("GET /api/challenges/plan", s.challengePlan)
	mux.HandleFunc("POST /api/done-criteria/validate", s.validateDoneCriteria)
	mux.HandleFunc("GET /api/done-evaluations", s.doneEvaluations)
	mux.HandleFunc("GET /api/done-evaluations/{id}", s.doneEvaluationByID)
	mux.HandleFunc("POST /api/cases/{id}/done-criteria/evaluate", s.evaluateCaseDone)
	mux.HandleFunc("GET /api/replications", s.replications)
	mux.HandleFunc("GET /api/replications/{id}", s.replicationByID)
	mux.HandleFunc("GET /api/evaluator-locks", s.evaluatorLocks)
	mux.HandleFunc("GET /api/evaluator-locks/{id}", s.evaluatorLockByID)
	mux.HandleFunc("GET /api/triage", s.triageRuns)
	mux.HandleFunc("POST /api/triage", s.triageRuns)
	mux.HandleFunc("GET /api/triage/{id}", s.triageRunByID)
	mux.HandleFunc("GET /api/intake", s.intakeRecords)
	mux.HandleFunc("GET /api/intake/{id}", s.intakeByID)
	mux.HandleFunc("POST /api/intake/{id}/confirm", s.confirmIntake)
	mux.HandleFunc("GET /api/cases/{id}/intake", s.caseIntake)
	mux.HandleFunc("GET /api/tool-trust", s.toolTrust)
	mux.HandleFunc("GET /api/tool-tier-changes", s.toolTierChanges)
	mux.HandleFunc("POST /api/tool-trust/record", s.recordToolOutcome)
	mux.HandleFunc("GET /api/domains/{id}/tool-tiers", s.domainToolTiers)
	mux.HandleFunc("GET /api/critic-reviews", s.criticReviews)
	mux.HandleFunc("GET /api/critic-reviews/{id}", s.criticReviewByID)
	mux.HandleFunc("POST /api/critic-reviews/{id}/approve", s.approveCriticReview)
	mux.HandleFunc("POST /api/critic/review", s.reviewProposedAction)
	mux.HandleFunc("GET /api/wiki/sources", s.wikiSources)
	mux.HandleFunc("POST /api/wiki/sources", s.wikiSources)
	mux.HandleFunc("GET /api/wiki/sources/{id}", s.wikiSourceByID)
	mux.HandleFunc("PUT /api/wiki/sources/{id}", s.wikiSourceByID)
	mux.HandleFunc("POST /api/wiki/sources/{id}", s.wikiSourceByID)
	mux.HandleFunc("GET /api/wiki/pages", s.wikiPages)
	mux.HandleFunc("POST /api/wiki/pages", s.wikiPages)
	mux.HandleFunc("GET /api/wiki/pages/{id}", s.wikiPageByID)
	mux.HandleFunc("POST /api/wiki/pages/{id}/lint", s.wikiPageLint)
	mux.HandleFunc("GET /api/wiki/pages/{id}/evidence", s.wikiPageEvidence)
	mux.HandleFunc("POST /api/wiki/pages/{id}/review", s.wikiPageReview)
	mux.HandleFunc("GET /api/wiki/lint", s.wikiLint)
	mux.HandleFunc("POST /api/wiki/answer", s.wikiAnswer)
	mux.HandleFunc("GET /api/generality", s.generality)
	mux.HandleFunc("POST /api/generality", s.generality)
	mux.HandleFunc("GET /api/generality/{id}", s.generalityByID)
	mux.HandleFunc("GET /api/learning-curves", s.learningCurves)
	mux.HandleFunc("POST /api/learning-curves", s.learningCurves)
	mux.HandleFunc("GET /api/learning-curves/{id}", s.learningCurveByID)
	mux.HandleFunc("POST /api/learning-curves/{id}/resume", s.resumeLearningCurve)
	mux.HandleFunc("GET /api/deferred", s.listDeferred)
	mux.HandleFunc("/api/deferred/", s.deferredByID)
	if s.UI != nil {
		mux.Handle("/", spa(s.UI))
	}
	return obs.Middleware(limit(rewriteV1(s.rateLimit(s.protect(s.limitLLMByActor(mux))))))
}

func rewriteV1(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/api/v1/") {
			cloned := r.Clone(r.Context())
			cloned.URL.Path = "/api/" + strings.TrimPrefix(r.URL.Path, "/api/v1/")
			next.ServeHTTP(w, cloned)
			return
		}
		next.ServeHTTP(w, r)
	})
}

func (s *Server) Listen(addr string) error {
	return s.HTTPServer(addr).ListenAndServe()
}

func (s *Server) HTTPServer(addr string) *http.Server {
	return &http.Server{
		Addr: addr, Handler: s.Handler(),
		ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 30 * time.Second,
		WriteTimeout: 5 * time.Minute, IdleTimeout: 60 * time.Second,
	}
}

func limit(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		r.Body = http.MaxBytesReader(w, r.Body, 2<<20)
		next.ServeHTTP(w, r)
	})
}

func (s *Server) protect(next http.Handler) http.Handler {
	allowed := auth.AllowedOrigins(os.Getenv(auth.OriginsEnv))
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		origin := r.Header.Get("Origin")
		proto := s.requestProto(r)
		originOK := auth.OriginAllowed(origin, r.Host, proto, allowed)
		if origin != "" && originOK {
			w.Header().Set("Access-Control-Allow-Origin", origin)
			w.Header().Set("Access-Control-Allow-Credentials", "true")
			w.Header().Set("Vary", "Origin")
			w.Header().Set("Access-Control-Allow-Headers", "Authorization, Content-Type, Idempotency-Key, X-AgentFactory-Signature, X-AgentFactory-Timestamp, X-Hub-Signature-256, X-Request-Id, Traceparent, Producer-Id, Producer-Epoch, Producer-Seq, Stream-Closed")
			w.Header().Set("Access-Control-Allow-Methods", "GET, POST, PUT, DELETE, HEAD, OPTIONS")
			w.Header().Set("Access-Control-Expose-Headers", "Stream-Next-Offset, Stream-Up-To-Date, Stream-Closed, Stream-Cursor, Producer-Epoch, Producer-Seq, Producer-Expected-Seq, Producer-Received-Seq")
		}
		if r.Method == http.MethodOptions {
			if origin != "" && !originOK {
				writeJSON(w, http.StatusForbidden, map[string]any{"error": "cross-origin request refused"})
				return
			}
			w.WriteHeader(http.StatusNoContent)
			return
		}
		if desc, ok := LookupRoute(r.Method, r.URL.Path); ok && desc.Webhook {
			next.ServeHTTP(w, r)
			return
		}
		if webhookPath(r.URL.Path) {
			next.ServeHTTP(w, r)
			return
		}
		if strings.HasPrefix(r.URL.Path, "/api/") && isStateChanging(r.Method) {
			site := strings.ToLower(r.Header.Get("Sec-Fetch-Site"))
			if !originOK || site == "cross-site" && !originAllowedExplicitly(origin, allowed) {
				writeJSON(w, http.StatusForbidden, map[string]any{"error": "cross-origin request refused"})
				return
			}
		} else if origin != "" && !originOK && strings.HasPrefix(r.URL.Path, "/api/") {
			writeJSON(w, http.StatusForbidden, map[string]any{"error": "cross-origin request refused"})
			return
		}
		if desc, ok := LookupRoute(r.Method, r.URL.Path); ok && desc.Public {
			next.ServeHTTP(w, r)
			return
		}
		if publicPath(r.URL.Path) {
			next.ServeHTTP(w, r)
			return
		}
		if r.URL.Path == "/metrics" {
			if s.metricsAuthRequired() {
				person, sessionID, named, err := s.authenticateFull(r)
				if err != nil {
					writeJSON(w, http.StatusUnauthorized, map[string]any{"error": "unauthenticated"})
					return
				}
				ctx := context.WithValue(r.Context(), principalKey, principal{Person: person, SessionID: sessionID, TokenID: named.ID, Token: named})
				ctx = store.WithTenant(ctx, requestTenant(named))
				unbind := store.BindRequestTenant(ctx)
				defer unbind()
				req := r.WithContext(ctx)
				secured, ok := s.enforceRouteSecurity(w, req)
				if !ok {
					return
				}
				next.ServeHTTP(w, secured)
				return
			}
			next.ServeHTTP(w, r)
			return
		}
		if !strings.HasPrefix(r.URL.Path, "/api/") {
			next.ServeHTTP(w, r)
			return
		}
		person, sessionID, named, err := s.authenticateFull(r)
		if err != nil {
			writeJSON(w, http.StatusUnauthorized, map[string]any{"error": "unauthenticated"})
			return
		}
		ctx := context.WithValue(r.Context(), principalKey, principal{Person: person, SessionID: sessionID, TokenID: named.ID, Token: named})
		ctx = store.WithTenant(ctx, requestTenant(named))
		obs.SpanFrom(ctx).Set("tenant_id", obs.Tenant(ctx))
		unbind := store.BindRequestTenant(ctx)
		defer unbind()
		req := r.WithContext(ctx)
		secured, ok := s.enforceRouteSecurity(w, req)
		if !ok {
			return
		}
		next.ServeHTTP(w, secured)
	})
}

type principal struct {
	Person    model.Person
	SessionID string
	TokenID   string
	Token     model.APIToken
}

func requestTenant(tok model.APIToken) string {
	if tenant := strings.TrimSpace(tok.TenantID); tenant != "" {
		return tenant
	}
	return strings.TrimSpace(os.Getenv("AGENT_FACTORY_TENANT_ID"))
}

func (s *Server) authenticate(r *http.Request) (model.Person, string, error) {
	person, session, _, err := s.authenticateFull(r)
	return person, session, err
}

func (s *Server) authenticateFull(r *http.Request) (model.Person, string, model.APIToken, error) {
	if token := auth.BearerToken(r.Header.Get("Authorization")); token != "" {
		person, named, err := s.fac(r).AuthenticateBearer(token)
		return person, "", named, err
	}
	if c, err := r.Cookie(auth.CookieName); err == nil && c.Value != "" {
		person, sessionID, named, err := s.Factory.AuthenticateSessionFull(c.Value)
		return person, sessionID, named, err
	}
	return model.Person{}, "", model.APIToken{}, errs.Refuse("unauthenticated")
}

func actor(r *http.Request) model.Person {
	p, _ := r.Context().Value(principalKey).(principal)
	return p.Person
}

func sessionID(r *http.Request) string {
	p, _ := r.Context().Value(principalKey).(principal)
	return p.SessionID
}

func publicPath(path string) bool {
	return path == "/healthz" || path == "/readyz" || path == "/api/openapi.json" || path == "/api/auth/login" || path == "/api/auth/oidc" || path == "/api/auth/oidc/login" || path == "/api/auth/oidc/callback" || path == "/api/mcp/oauth/callback" || webhookPath(path)
}

func isStateChanging(method string) bool {
	switch method {
	case http.MethodPost, http.MethodPut, http.MethodPatch, http.MethodDelete:
		return true
	default:
		return false
	}
}

func originAllowedExplicitly(origin string, allowed []string) bool {
	for _, item := range allowed {
		if strings.EqualFold(origin, item) {
			return true
		}
	}
	return false
}

func (s *Server) health(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, 200, map[string]any{"ok": true})
}

func (s *Server) ready(w http.ResponseWriter, r *http.Request) {
	report := s.fac(r).Ready(r.Context())
	code := 200
	if !report.OK {
		code = http.StatusServiceUnavailable
	}
	writeJSON(w, code, report)
}

func (s *Server) metricsAuthRequired() bool {
	if s == nil || s.Factory == nil || s.Factory.Store == nil {
		return false
	}
	n, err := s.Factory.Store.CredentialCount()
	return err == nil && n > 0
}

func (s *Server) prometheus(w http.ResponseWriter, r *http.Request) {
	s.fac(r).RefreshRuntimeMetrics()
	w.Header().Set("Content-Type", "text/plain; version=0.0.4; charset=utf-8")
	_ = obs.Default().WritePrometheus(w)
}

func (s *Server) openapiSpec(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(200)
	_, _ = w.Write(openapi.Spec)
}

func (s *Server) login(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"error": "POST required"})
		return
	}
	var in struct {
		Token string `json:"token"`
	}
	if err := readJSON(r, &in); err != nil {
		writeErr(w, err)
		return
	}
	person, named, err := s.Factory.AuthenticateBearer(in.Token)
	if err != nil {
		writeJSON(w, http.StatusUnauthorized, map[string]any{"error": "unauthenticated"})
		return
	}
	if named.ID == "" {
		named = engine.FullAuthorityToken(person.ID, requestTenant(named))
	}
	ctx := store.WithTenant(r.Context(), requestTenant(named))
	cookie, err := s.Factory.WithTenant(ctx).CreateSessionFromToken(person.ID, named)
	if err != nil {
		writeErr(w, err)
		return
	}
	http.SetCookie(w, s.sessionCookie(r, cookie, 12*time.Hour))
	writeJSON(w, 200, principalBody(person))
}

func (s *Server) logout(w http.ResponseWriter, r *http.Request) {
	_ = s.fac(r).LogoutSession(sessionID(r))
	http.SetCookie(w, s.sessionCookie(r, "", -time.Hour))
	writeJSON(w, 200, map[string]any{"ok": true})
}

func (s *Server) me(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, 200, principalBody(actor(r)))
}

func principalBody(person model.Person) map[string]any {
	return map[string]any{"id": person.ID, "name": person.Name, "authorities": person.Authorities, "role": primaryRole(person)}
}

func primaryRole(person model.Person) string {
	if len(person.Authorities) == 0 {
		return ""
	}
	best := person.Authorities[0]
	rank := map[string]int{"owner": 3, "policy": 3, "expert": 2, "clerk": 1}
	for _, authority := range person.Authorities {
		if rank[authority] > rank[best] {
			best = authority
		}
	}
	return best
}

func (s *Server) sessionCookie(r *http.Request, value string, ttl time.Duration) *http.Cookie {
	secure := s.requestProto(r) == "https"
	return &http.Cookie{
		Name:     auth.CookieName,
		Value:    value,
		Path:     "/",
		HttpOnly: true,
		SameSite: http.SameSiteStrictMode,
		Secure:   secure,
		MaxAge:   int(ttl.Seconds()),
	}
}

func (s *Server) status(w http.ResponseWriter, r *http.Request) {
	domains, _ := s.publicDomains(r)
	status := map[string]any{
		"counts": s.fac(r).CaseCounts(""), "provider": s.fac(r).Provider.Name(),
		"token_usage": s.fac(r).TokenUsage(), "targets": s.fac(r).ListTargetNames(),
		"domains": domains,
	}
	if limit, err := engine.DefaultBuildLimitUSD(); err == nil {
		status["default_build_limit_usd"] = limit
	}
	if tokens, err := engine.DefaultBuildTokens(); err == nil {
		status["default_build_tokens"] = tokens
	}
	writeJSON(w, 200, status)
}

func (s *Server) metrics(w http.ResponseWriter, r *http.Request) {
	s.status(w, r)
}

func (s *Server) cases(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodPost {
		s.admit(w, r)
		return
	}
	s.writeList(w, r, "case", nil)
}

func (s *Server) caseByID(w http.ResponseWriter, r *http.Request) {
	path := strings.TrimPrefix(r.URL.Path, "/api/cases/")
	path = strings.Trim(path, "/")
	if path == "" {
		s.cases(w, r)
		return
	}
	if strings.HasSuffix(path, "/lineage") {
		id := strings.TrimSuffix(path, "/lineage")
		id = strings.Trim(id, "/")
		s.caseLineage(w, r, id)
		return
	}
	if strings.HasSuffix(path, "/board/stream") {
		id := strings.TrimSuffix(path, "/board/stream")
		id = strings.Trim(id, "/")
		s.caseBoardStream(w, r, id)
		return
	}
	if strings.HasSuffix(path, "/board") {
		id := strings.TrimSuffix(path, "/board")
		id = strings.Trim(id, "/")
		s.caseBoard(w, r, id)
		return
	}
	if strings.HasSuffix(path, "/roster") {
		id := strings.TrimSuffix(path, "/roster")
		id = strings.Trim(id, "/")
		if r.Method != http.MethodGet {
			writeMethod(w, "GET /api/cases/{id}/roster")
			return
		}
		roster, err := s.fac(r).CaseRoster(id)
		writeResult(w, roster, err)
		return
	}
	if strings.HasSuffix(path, "/trajectory") {
		id := strings.TrimSuffix(path, "/trajectory")
		id = strings.Trim(id, "/")
		if r.Method != http.MethodGet {
			writeMethod(w, "GET /api/cases/{id}/trajectory")
			return
		}
		steps, err := s.fac(r).CaseTrajectory(id)
		writeResult(w, steps, err)
		return
	}
	if strings.HasSuffix(path, "/claim/renew") {
		id := strings.TrimSuffix(path, "/claim/renew")
		id = strings.Trim(id, "/")
		if r.Method != http.MethodPost {
			writeMethod(w, "POST /api/cases/{id}/claim/renew")
			return
		}
		claim, err := s.fac(r).RenewClaim(id, actor(r).ID, sessionOrToken(r))
		writeResult(w, claim, err)
		return
	}
	if strings.HasSuffix(path, "/claim/release") {
		id := strings.TrimSuffix(path, "/claim/release")
		id = strings.Trim(id, "/")
		if r.Method != http.MethodPost {
			writeMethod(w, "POST /api/cases/{id}/claim/release")
			return
		}
		writeResult(w, map[string]any{"ok": true}, s.fac(r).ReleaseClaim(id, actor(r).ID))
		return
	}
	if strings.HasSuffix(path, "/claim") {
		id := strings.TrimSuffix(path, "/claim")
		id = strings.Trim(id, "/")
		if r.Method != http.MethodPost {
			writeMethod(w, "POST /api/cases/{id}/claim")
			return
		}
		claim, err := s.fac(r).ClaimCase(id, actor(r).ID, sessionOrToken(r))
		writeResult(w, claim, err)
		return
	}
	if strings.HasSuffix(path, "/turns") {
		id := strings.TrimSuffix(path, "/turns")
		id = strings.Trim(id, "/")
		if r.Method != http.MethodPost {
			writeMethod(w, "POST /api/cases/{id}/turns")
			return
		}
		var in struct {
			Message string `json:"message"`
			Content string `json:"content"`
		}
		if err := readJSON(r, &in); err != nil {
			writeErr(w, err)
			return
		}
		text := strings.TrimSpace(in.Message)
		if text == "" {
			text = strings.TrimSpace(in.Content)
		}
		if wantsTurnStream(r) {
			s.streamTurn(w, r, id, text)
			return
		}
		result, err := s.fac(r).RunTurn(id, text)
		if writePausedTurn(w, err) {
			return
		}
		writeResult(w, result, err)
		return
	}
	if r.Method != http.MethodGet {
		writeMethod(w, "GET /api/cases/{id}")
		return
	}
	view, err := s.fac(r).CaseView(path)
	writeResult(w, view, err)
}

func (s *Server) proposals(w http.ResponseWriter, r *http.Request) {
	if id := r.URL.Query().Get("id"); id != "" {
		writeJSON(w, 200, s.fac(r).Explain(id))
		return
	}
	s.writeList(w, r, "proposal", nil)
}

func (s *Server) lessons(w http.ResponseWriter, r *http.Request) {
	rows, err := s.fac(r).LessonViews()
	if err != nil {
		writeErr(w, err)
		return
	}
	s.writePaged(w, r, rows)
}

func (s *Server) actions(w http.ResponseWriter, r *http.Request) {
	s.writeList(w, r, "action", nil)
}

func (s *Server) explain(w http.ResponseWriter, r *http.Request) {
	id := strings.TrimPrefix(r.URL.Path, "/api/explain/")
	writeJSON(w, 200, s.fac(r).Explain(id))
}

func (s *Server) define(w http.ResponseWriter, r *http.Request) {
	var in engine.DefineInput
	if err := readJSON(r, &in); err != nil {
		writeErr(w, err)
		return
	}
	in.CallerID = actor(r).ID
	in.FromHTTP = true
	d, cfg, err := s.fac(r).Define(in)
	if err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, 200, map[string]any{"domain": d.Public(), "configuration": cfg})
}

func (s *Server) admit(w http.ResponseWriter, r *http.Request) {
	var in struct {
		DomainID     string                  `json:"domain_id"`
		ItemID       string                  `json:"item_id"`
		Related      []string                `json:"related"`
		Kind         string                  `json:"kind"`
		Evidence     []engine.InlineEvidence `json:"evidence"`
		Observations []engine.InlineEvidence `json:"observations"`
		AutoAdvance  *bool                   `json:"auto_advance"`
		Input        map[string]any          `json:"input"`
		Metadata     map[string]any          `json:"metadata"`
		Images       []model.ImageEvidence   `json:"images"`
		DoneCriteria *model.DoneCriteria     `json:"done_criteria"`
		Intake       *bool                   `json:"intake"`
		Question     string                  `json:"question"`
	}
	if err := readJSON(r, &in); err != nil {
		writeErr(w, err)
		return
	}
	c, err := s.fac(r).AdmitCase(engine.AdmitOptions{
		DomainID: in.DomainID, ItemID: in.ItemID, Related: in.Related, Kind: in.Kind,
		Evidence: in.Evidence, Observations: in.Observations, AutoAdvance: in.AutoAdvance,
		Input: in.Input, Metadata: engine.StampTrace(r.Context(), in.Metadata), Images: in.Images,
		DoneCriteria: in.DoneCriteria, Intake: in.Intake, Question: in.Question,
	})
	writeResult(w, c, err)
}

func (s *Server) loadDomain(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Path     string          `json:"path"`
		People   []model.Person  `json:"people"`
		Domain   *domains.Domain `json:"domain"`
		Skill    string          `json:"skill"`
		Schema   map[string]any  `json:"schema"`
		Policies map[string]any  `json:"policies"`
	}
	if err := readJSON(r, &in); err != nil {
		writeErr(w, err)
		return
	}
	caller := actor(r).ID
	var (
		d   model.Domain
		cfg model.Configuration
		err error
	)
	switch {
	case strings.TrimSpace(in.Path) != "":
		confined, confErr := confine.Path(s.AllowedRoot, in.Path)
		if confErr != nil {
			writeErr(w, confErr)
			return
		}
		d, cfg, err = s.fac(r).LoadDomainFromAPIRoot(caller, confined, in.People, s.AllowedRoot)
	case in.Domain != nil:
		if in.Skill != "" {
			in.Domain.Skill = in.Skill
		}
		if in.Schema != nil {
			in.Domain.Schema = in.Schema
		}
		if in.Policies != nil {
			if rules, ok := in.Policies["offline_rules"].([]any); ok {
				for _, item := range rules {
					if m, ok := item.(map[string]any); ok {
						in.Domain.OfflineRules = append(in.Domain.OfflineRules, m)
					}
				}
			}
		}
		d, cfg, err = s.fac(r).LoadDomainDefinitionFromAPI(caller, in.Domain, in.People)
	default:
		writeErr(w, errs.Refuse("path or domain definition is required"))
		return
	}
	if err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, 200, map[string]any{"domain": d.Public(), "configuration": cfg})
}

// publicDomains lists domains without connector credentials.
func (s *Server) publicDomains(r *http.Request) ([]model.Domain, error) {
	rows, err := s.fac(r).ListDomains()
	for i := range rows {
		rows[i] = rows[i].Public()
	}
	return rows, err
}

func (s *Server) domains(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeMethod(w, "GET /api/domains")
		return
	}
	rows, err := s.publicDomains(r)
	writeResult(w, rows, err)
}

func (s *Server) domainByID(w http.ResponseWriter, r *http.Request) {
	path := strings.Trim(strings.TrimPrefix(r.URL.Path, "/api/domains/"), "/")
	if path == "" || path == "load" {
		s.domains(w, r)
		return
	}
	if strings.HasSuffix(path, "/pins") || strings.Contains(path, "/pins/") {
		s.domainPins(w, r, path)
		return
	}
	if s.domainWave2(w, r, path) {
		return
	}
	if s.domainWave120(w, r, path) {
		return
	}
	if strings.HasSuffix(path, "/discovery-memory") {
		id := strings.Trim(strings.TrimSuffix(path, "/discovery-memory"), "/")
		switch r.Method {
		case http.MethodGet:
			rows, err := s.fac(r).ListDiscoveryMemory(id, r.URL.Query().Get("kind"), r.URL.Query().Get("scope"))
			writeResult(w, rows, err)
		case http.MethodPost:
			if err := s.requireOwnerOrPolicy(r, "discovery memory writes require owner or policy authority"); err != nil {
				writeErr(w, err)
				return
			}
			var in model.DiscoveryMemoryEntry
			if err := readJSON(r, &in); err != nil {
				writeErr(w, err)
				return
			}
			in.DomainID = id
			row, err := s.fac(r).WriteDiscoveryMemory(in)
			writeResult(w, row, err)
		default:
			writeMethod(w, "GET or POST /api/domains/{id}/discovery-memory")
		}
		return
	}
	if strings.HasSuffix(path, "/tool-tiers") {
		if r.Method != http.MethodGet {
			writeMethod(w, "GET /api/domains/{id}/tool-tiers")
			return
		}
		id := strings.Trim(strings.TrimSuffix(path, "/tool-tiers"), "/")
		rows, err := s.fac(r).ListToolTrust(id)
		writeResult(w, rows, err)
		return
	}
	if strings.HasSuffix(path, "/pipelines") {
		id := strings.TrimSuffix(path, "/pipelines")
		s.domainPipelines(w, r, strings.Trim(id, "/"))
		return
	}
	if strings.HasSuffix(path, "/addons") {
		id := strings.TrimSuffix(path, "/addons")
		s.domainAddons(w, r, strings.Trim(id, "/"))
		return
	}
	if strings.HasSuffix(path, "/mode") {
		if r.Method != http.MethodPost {
			writeMethod(w, "POST /api/domains/{id}/mode")
			return
		}
		id := strings.TrimSuffix(path, "/mode")
		id = strings.Trim(id, "/")
		var in struct {
			Mode string `json:"mode"`
		}
		if err := readJSON(r, &in); err != nil {
			writeErr(w, err)
			return
		}
		d, err := s.fac(r).SetExecutionMode(id, actor(r).ID, in.Mode)
		writeResult(w, d.Public(), err)
		return
	}
	if r.Method != http.MethodGet {
		writeMethod(w, "GET /api/domains/{id}")
		return
	}
	d, err := s.publicDomains(r)
	if err != nil {
		writeErr(w, err)
		return
	}
	for _, item := range d {
		if item.ID == path {
			writeJSON(w, 200, item)
			return
		}
	}
	writeErr(w, errs.Refuse("unknown domain "+path))
}

func (s *Server) shadow(w http.ResponseWriter, r *http.Request) {
	domainID := r.URL.Query().Get("domain_id")
	if r.URL.Query().Get("summary") == "1" || strings.HasSuffix(r.URL.Path, "/summary") {
		summary, err := s.fac(r).ShadowSummary(domainID)
		writeResult(w, summary, err)
		return
	}
	if r.Method == http.MethodPost {
		s.shadowOutcome(w, r)
		return
	}
	rows, err := s.fac(r).ListShadowRecords(domainID)
	writeResult(w, rows, err)
}

func (s *Server) shadowByID(w http.ResponseWriter, r *http.Request) {
	path := strings.Trim(strings.TrimPrefix(r.URL.Path, "/api/shadow/"), "/")
	if path == "summary" {
		summary, err := s.fac(r).ShadowSummary(r.URL.Query().Get("domain_id"))
		writeResult(w, summary, err)
		return
	}
	if path == "outcomes" || r.Method == http.MethodPost {
		s.shadowOutcome(w, r)
		return
	}
	writeJSON(w, 200, s.fac(r).Explain(path))
}

func (s *Server) shadowOutcome(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeErr(w, errs.Refuse("POST is required"))
		return
	}
	var in struct {
		ShadowID string `json:"shadow_id"`
		CaseID   string `json:"case_id"`
		Observed any    `json:"observed"`
		Outcome  any    `json:"outcome"`
	}
	if err := readJSON(r, &in); err != nil {
		writeErr(w, err)
		return
	}
	observed := in.Observed
	if observed == nil {
		observed = in.Outcome
	}
	rec, err := s.fac(r).RecordShadowOutcome(in.ShadowID, in.CaseID, actor(r).ID, observed)
	writeResult(w, rec, err)
}

func (s *Server) specialists(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodPost {
		s.specialistsAction(w, r, "")
		return
	}
	rows, err := s.fac(r).ListSpecialistTraces(r.URL.Query().Get("case_id"), r.URL.Query().Get("domain_id"))
	writeResult(w, rows, err)
}

func (s *Server) specialistsByID(w http.ResponseWriter, r *http.Request) {
	path := strings.Trim(strings.TrimPrefix(r.URL.Path, "/api/specialists/"), "/")
	s.specialistsAction(w, r, path)
}

func (s *Server) specialistsAction(w http.ResponseWriter, r *http.Request, path string) {
	switch path {
	case "baseline", "gate":
		if r.Method != http.MethodPost {
			writeMethod(w, "POST /api/specialists/baseline")
			return
		}
		var in struct {
			DomainID       string   `json:"domain_id"`
			HeldOutCaseIDs []string `json:"held_out_case_ids"`
			Baseline       any      `json:"baseline"`
			Scores         any      `json:"scores"`
		}
		if err := readJSON(r, &in); err != nil {
			writeErr(w, err)
			return
		}
		if in.Baseline != nil || in.Scores != nil {
			writeErr(w, errs.Refuse("baseline gate rejects caller-supplied scores; the system replays cases itself"))
			return
		}
		gate, err := s.fac(r).EvaluateBaselineGate(in.DomainID, actor(r).ID, in.HeldOutCaseIDs)
		writeResult(w, gate, err)
	case "promote":
		if r.Method != http.MethodPost {
			writeMethod(w, "POST /api/specialists/promote")
			return
		}
		var in struct {
			DomainID       string `json:"domain_id"`
			Force          bool   `json:"force"`
			OverrideReason string `json:"override_reason"`
		}
		if err := readJSON(r, &in); err != nil {
			writeErr(w, err)
			return
		}
		if in.Force && s.fac(r).DomainNeedsForceQuorum(in.DomainID) {
			ovr, oerr := s.fac(r).RequestForceOverride("promote_specialists", in.DomainID, in.DomainID, actor(r).ID, sessionOrToken(r), in.OverrideReason, nil)
			if oerr != nil {
				writeErr(w, oerr)
				return
			}
			writeJSON(w, http.StatusConflict, map[string]any{"error": "force override needs a second distinct actor", "override": ovr})
			return
		}
		d, err := s.fac(r).PromoteSpecialists(in.DomainID, actor(r).ID, in.OverrideReason, in.Force)
		writeResult(w, d.Public(), err)
	case "disable":
		if r.Method != http.MethodPost {
			writeMethod(w, "POST /api/specialists/disable")
			return
		}
		var in struct {
			DomainID string `json:"domain_id"`
		}
		if err := readJSON(r, &in); err != nil {
			writeErr(w, err)
			return
		}
		d, err := s.fac(r).DisableSpecialists(in.DomainID, actor(r).ID)
		writeResult(w, d.Public(), err)
	default:
		if r.Method != http.MethodGet {
			writeMethod(w, "GET /api/specialists")
			return
		}
		rows, err := s.fac(r).ListSpecialistTraces(r.URL.Query().Get("case_id"), firstNonEmpty(path, r.URL.Query().Get("domain_id")))
		writeResult(w, rows, err)
	}
}

func firstNonEmpty(values ...string) string {
	for _, v := range values {
		if strings.TrimSpace(v) != "" {
			return v
		}
	}
	return ""
}

func (s *Server) observe(w http.ResponseWriter, r *http.Request) {
	var in struct {
		CaseID   string                  `json:"case_id"`
		Facts    []string                `json:"facts"`
		Evidence []engine.InlineEvidence `json:"evidence"`
		Records  []engine.InlineEvidence `json:"records"`
		Images   []model.ImageEvidence   `json:"images"`
	}
	if err := readJSON(r, &in); err != nil {
		writeErr(w, err)
		return
	}
	records := in.Evidence
	if len(records) == 0 {
		records = in.Records
	}
	var (
		snap model.Snapshot
		err  error
	)
	if len(records) > 0 {
		snap, err = s.fac(r).ObserveRecords(in.CaseID, records)
	} else {
		snap, err = s.fac(r).Observe(in.CaseID, in.Facts)
	}
	if err == nil && len(in.Images) > 0 {
		if _, imgErr := s.fac(r).AttachCaseImages(in.CaseID, in.Images); imgErr != nil {
			writeErr(w, imgErr)
			return
		}
	}
	writeResult(w, snap, err)
}

func (s *Server) propose(w http.ResponseWriter, r *http.Request) {
	var in struct {
		CaseID          string `json:"case_id"`
		ConfigurationID string `json:"configuration_id"`
	}
	if err := readJSON(r, &in); err != nil {
		writeErr(w, err)
		return
	}
	prop, err := s.fac(r).Propose(in.CaseID, in.ConfigurationID)
	writeResult(w, prop, err)
}

func (s *Server) check(w http.ResponseWriter, r *http.Request) {
	var in struct {
		ProposalID string   `json:"proposal_id"`
		Skip       []string `json:"skip"`
	}
	if err := readJSON(r, &in); err != nil {
		writeErr(w, err)
		return
	}
	skip := map[string]bool{}
	for _, name := range in.Skip {
		skip[name] = true
	}
	res, err := s.fac(r).Check(in.ProposalID, skip)
	writeResult(w, res, err)
}

func (s *Server) decide(w http.ResponseWriter, r *http.Request) {
	var in struct {
		ProposalID     string                `json:"proposal_id"`
		ActorID        string                `json:"actor_id"`
		Verdict        string                `json:"verdict"`
		Comment        string                `json:"comment"`
		FieldDecisions []model.FieldDecision `json:"field_decisions"`
		Pin            bool                  `json:"pin"`
		PinReason      string                `json:"pin_reason"`
	}
	if err := readJSON(r, &in); err != nil {
		writeErr(w, err)
		return
	}
	if err := s.requireScope(r, "decide"); err != nil {
		writeErr(w, err)
		return
	}
	dec, err := s.fac(r).DecidePinned(in.ProposalID, actor(r).ID, in.Verdict, in.Comment, "", in.FieldDecisions, in.Pin, in.PinReason)
	writeResult(w, dec, err)
}

func (s *Server) preview(w http.ResponseWriter, r *http.Request) {
	var in struct {
		CaseID        string              `json:"case_id"`
		Target        string              `json:"target"`
		Content       map[string]any      `json:"content"`
		ReliedOn      map[string]any      `json:"relied_on"`
		Reversibility model.Reversibility `json:"reversibility"`
	}
	if err := readJSON(r, &in); err != nil {
		writeErr(w, err)
		return
	}
	action, preview, err := s.fac(r).Preview(in.CaseID, in.Target, in.Content, in.ReliedOn, in.Reversibility, nil, "")
	if err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, 200, map[string]any{"action": action, "preview": preview})
}

func (s *Server) authorize(w http.ResponseWriter, r *http.Request) {
	var in struct {
		PreviewID            string  `json:"preview_id"`
		ActorID              string  `json:"actor_id"`
		StandingPermissionID string  `json:"standing_permission_id"`
		ExpiresHours         float64 `json:"expires_hours"`
	}
	if err := readJSON(r, &in); err != nil {
		writeErr(w, err)
		return
	}
	hours := in.ExpiresHours
	if hours == 0 {
		hours = 1
	}
	if err := s.requireScope(r, "act"); err != nil {
		writeErr(w, err)
		return
	}
	authz, err := s.fac(r).AuthorizeSession(in.PreviewID, actor(r).ID, hours, in.StandingPermissionID, "", sessionOrToken(r))
	writeResult(w, authz, err)
}

func (s *Server) authorizationByID(w http.ResponseWriter, r *http.Request) {
	path := strings.Trim(strings.TrimPrefix(r.URL.Path, "/api/authorizations/"), "/")
	id, suffix, _ := strings.Cut(path, "/")
	if suffix != "cosign" {
		writeMethod(w, "POST /api/authorizations/{id}/cosign")
		return
	}
	if r.Method != http.MethodPost {
		writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"error": "POST required"})
		return
	}
	authz, err := s.fac(r).CosignSession(id, actor(r).ID, sessionOrToken(r))
	writeResult(w, authz, err)
}

func (s *Server) execute(w http.ResponseWriter, r *http.Request) {
	var in struct {
		ActionID string `json:"action_id"`
	}
	if err := readJSON(r, &in); err != nil {
		writeErr(w, err)
		return
	}
	receipt, err := s.fac(r).Execute(in.ActionID, nil)
	writeResult(w, receipt, err)
}

func (s *Server) settle(w http.ResponseWriter, r *http.Request) {
	var in struct {
		ActionID string `json:"action_id"`
		Outcome  string `json:"outcome"`
	}
	if err := readJSON(r, &in); err != nil {
		writeErr(w, err)
		return
	}
	var outcome *model.ReceiptOutcome
	switch strings.TrimSpace(in.Outcome) {
	case "":
	case string(model.ReceiptConfirmed):
		v := model.ReceiptConfirmed
		outcome = &v
	case string(model.ReceiptDidNotHappen):
		v := model.ReceiptDidNotHappen
		outcome = &v
	default:
		writeErr(w, errs.Refuse("outcome must be confirmed or did_not_happen"))
		return
	}
	receipt, err := s.fac(r).SettleAs(actor(r).ID, in.ActionID, outcome)
	writeResult(w, receipt, err)
}

func (s *Server) feedback(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Speaker    string         `json:"speaker_id"`
		Words      string         `json:"words"`
		LookingAt  map[string]any `json:"looking_at"`
		CaseID     string         `json:"case_id"`
		ProposalID string         `json:"proposal_id"`
		DomainID   string         `json:"domain_id"`
		Correction any            `json:"correction"`
		Pin        bool           `json:"pin"`
		PinReason  string         `json:"pin_reason"`
	}
	if err := readJSON(r, &in); err != nil {
		writeErr(w, err)
		return
	}
	if in.DomainID != "" {
		if in.LookingAt == nil {
			in.LookingAt = map[string]any{}
		}
		in.LookingAt["domain_id"] = in.DomainID
	}
	fb, err := s.fac(r).RecordFeedbackPin(actor(r).ID, in.Words, in.LookingAt, in.CaseID, in.ProposalID, in.Correction, in.Pin, in.PinReason)
	writeResult(w, fb, err)
}

func (s *Server) corrections(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeMethod(w, "POST /api/corrections")
		return
	}
	var in struct {
		CaseID     string `json:"case_id"`
		ProposalID string `json:"proposal_id"`
		Words      string `json:"words"`
		Correction any    `json:"correction"`
		Pin        bool   `json:"pin"`
		PinReason  string `json:"pin_reason"`
	}
	if err := readJSON(r, &in); err != nil {
		writeErr(w, err)
		return
	}
	if in.Correction == nil {
		writeErr(w, errs.Refuse("correction is required"))
		return
	}
	words := in.Words
	if words == "" {
		words = "authorized correction"
	}
	fb, err := s.fac(r).RecordFeedbackPin(actor(r).ID, words, nil, in.CaseID, in.ProposalID, in.Correction, in.Pin, in.PinReason)
	writeResult(w, fb, err)
}

func (s *Server) listQuestions(w http.ResponseWriter, r *http.Request) {
	s.writeList(w, r, "question", nil)
}

func (s *Server) questions(w http.ResponseWriter, r *http.Request) {
	path := strings.TrimPrefix(r.URL.Path, "/api/questions/")
	id := strings.TrimSuffix(path, "/answer")
	id = strings.Trim(id, "/")
	if r.Method != http.MethodPost || !strings.HasSuffix(strings.TrimSuffix(r.URL.Path, "/"), "/answer") {
		writeMethod(w, "POST /api/questions/{id}/answer")
		return
	}
	var in struct {
		ActorID string `json:"actor_id"`
		Choice  int    `json:"choice"`
	}
	if err := readJSON(r, &in); err != nil {
		writeErr(w, err)
		return
	}
	fb, err := s.fac(r).AnswerQuestion(id, actor(r).ID, in.Choice)
	writeResult(w, fb, err)
}

func (s *Server) pause(w http.ResponseWriter, r *http.Request) {
	var in struct{ LessonID, ActorID string }
	if err := readJSON(r, &in); err != nil {
		writeErr(w, err)
		return
	}
	res, err := s.fac(r).PauseLesson(in.LessonID, actor(r).ID)
	writeResult(w, res, err)
}

func (s *Server) withdraw(w http.ResponseWriter, r *http.Request) {
	var in struct{ LessonID, ActorID string }
	if err := readJSON(r, &in); err != nil {
		writeErr(w, err)
		return
	}
	res, err := s.fac(r).WithdrawLesson(in.LessonID, actor(r).ID)
	writeResult(w, res, err)
}

func (s *Server) activate(w http.ResponseWriter, r *http.Request) {
	var in struct {
		LessonID       string   `json:"lesson_id"`
		ActorID        string   `json:"actor_id"`
		Consent        []string `json:"consented_case_ids"`
		Force          bool     `json:"force"`
		OverrideReason string   `json:"override_reason"`
	}
	if err := readJSON(r, &in); err != nil {
		writeErr(w, err)
		return
	}
	if in.Force {
		lesson := s.fac(r).Explain(in.LessonID)
		domainID := ""
		if raw, ok := lesson["lesson"].(model.Lesson); ok {
			domainID = raw.DomainID
		} else if m, ok := lesson["lesson"].(map[string]any); ok {
			domainID, _ = m["domain_id"].(string)
		}
		if domainID != "" && s.fac(r).DomainNeedsForceQuorum(domainID) {
			ovr, oerr := s.fac(r).RequestForceOverride("activate_lesson", in.LessonID, domainID, actor(r).ID, sessionOrToken(r), in.OverrideReason, map[string]any{"consented_case_ids": in.Consent})
			if oerr != nil {
				writeErr(w, oerr)
				return
			}
			writeJSON(w, http.StatusConflict, map[string]any{"error": "force override needs a second distinct actor", "override": ovr})
			return
		}
	}
	cfg, err := s.fac(r).ActivateLessonForceReason(in.LessonID, actor(r).ID, in.Consent, in.Force, in.OverrideReason)
	writeResult(w, cfg, err)
}

func (s *Server) confirmUnderstanding(w http.ResponseWriter, r *http.Request) {
	var in struct {
		LessonID  string         `json:"lesson_id"`
		ActorID   string         `json:"actor_id"`
		Statement string         `json:"statement"`
		Scope     map[string]any `json:"scope"`
	}
	if err := readJSON(r, &in); err != nil {
		writeErr(w, err)
		return
	}
	lesson, err := s.fac(r).ConfirmUnderstanding(in.LessonID, actor(r).ID, in.Statement, in.Scope)
	writeResult(w, lesson, err)
}

func (s *Server) classifyLesson(w http.ResponseWriter, r *http.Request) {
	var in struct {
		LessonID string           `json:"lesson_id"`
		ActorID  string           `json:"actor_id"`
		Kind     model.LessonKind `json:"kind"`
	}
	if err := readJSON(r, &in); err != nil {
		writeErr(w, err)
		return
	}
	lesson, err := s.fac(r).ClassifyLesson(in.LessonID, actor(r).ID, in.Kind)
	writeResult(w, lesson, err)
}

func (s *Server) prepareActivation(w http.ResponseWriter, r *http.Request) {
	var in struct {
		LessonID string           `json:"lesson_id"`
		ActorID  string           `json:"actor_id"`
		Kind     model.LessonKind `json:"kind"`
	}
	if err := readJSON(r, &in); err != nil {
		writeErr(w, err)
		return
	}
	lesson, err := s.fac(r).PrepareActivation(in.LessonID, actor(r).ID, in.Kind)
	writeResult(w, lesson, err)
}

func (s *Server) assessLesson(w http.ResponseWriter, r *http.Request) {
	var in struct {
		LessonID         string               `json:"lesson_id"`
		Baseline         map[string][]float64 `json:"baseline"`
		Candidate        map[string][]float64 `json:"candidate"`
		IdenticalA       map[string][]float64 `json:"identical_a"`
		IdenticalB       map[string][]float64 `json:"identical_b"`
		HeldOut          bool                 `json:"held_out"`
		HeldOutCaseIDs   []string             `json:"held_out_case_ids"`
		IncludeProposed  bool                 `json:"include_proposed"`
		DiscoveryRunID   string               `json:"discovery_run_id"`
		HypothesisCount  int                  `json:"hypothesis_count"`
		RequireHoldout   bool                 `json:"require_holdout"`
		ReviseHypothesis bool                 `json:"revise_hypothesis"`
		Resume           bool                 `json:"resume"`
		Workers          int                  `json:"workers"`
	}
	if err := readJSON(r, &in); err != nil {
		writeErr(w, err)
		return
	}
	if len(in.Baseline) > 0 || len(in.Candidate) > 0 || len(in.IdenticalA) > 0 || len(in.IdenticalB) > 0 {
		writeErr(w, errs.Refuse("assess rejects caller-supplied scores; the system replays held-out cases itself"))
		return
	}
	result, err := s.fac(r).AssessLessonWithOptions(in.LessonID, nil, nil, nil, nil, engine.AssessOptions{
		HeldOut: true, HeldOutCaseIDs: in.HeldOutCaseIDs, IncludeProposed: in.IncludeProposed,
		DiscoveryRunID: in.DiscoveryRunID, HypothesisCount: in.HypothesisCount,
		RequireHoldout: in.RequireHoldout, ReviseHypothesis: in.ReviseHypothesis,
		Resume: in.Resume, Workers: in.Workers,
	})
	writeResult(w, result, err)
}

func (s *Server) assessEstimate(w http.ResponseWriter, r *http.Request) {
	var in struct {
		LessonID        string   `json:"lesson_id"`
		HeldOutCaseIDs  []string `json:"held_out_case_ids"`
		IncludeProposed bool     `json:"include_proposed"`
		Workers         int      `json:"workers"`
	}
	if err := readJSON(r, &in); err != nil {
		writeErr(w, err)
		return
	}
	result, err := s.fac(r).EstimateLessonReplay(in.LessonID, engine.AssessOptions{
		HeldOut: true, HeldOutCaseIDs: in.HeldOutCaseIDs, IncludeProposed: in.IncludeProposed, Workers: in.Workers,
	})
	writeResult(w, result, err)
}

func (s *Server) previewActivation(w http.ResponseWriter, r *http.Request) {
	var in struct {
		LessonID      string               `json:"lesson_id"`
		Settled       map[string]any       `json:"settled"`
		CandidateRuns map[string][]any     `json:"candidate_runs"`
		Baseline      map[string][]float64 `json:"baseline"`
		Candidate     map[string][]float64 `json:"candidate"`
		IdenticalA    map[string][]float64 `json:"identical_a"`
		IdenticalB    map[string][]float64 `json:"identical_b"`
		Harm          *float64             `json:"harm"`
		Delta         *float64             `json:"delta"`
	}
	if err := readJSON(r, &in); err != nil {
		writeErr(w, err)
		return
	}
	if len(in.Settled) > 0 || len(in.CandidateRuns) > 0 || len(in.Baseline) > 0 || len(in.Candidate) > 0 || len(in.IdenticalA) > 0 || len(in.IdenticalB) > 0 || in.Harm != nil || in.Delta != nil {
		writeErr(w, errs.Refuse("preview-activation rejects caller-supplied figures; the preview is computed from the system assessment"))
		return
	}
	result, err := s.fac(r).PreviewActivation(in.LessonID, nil, nil, nil, nil, nil, nil)
	writeResult(w, result, err)
}

func (s *Server) conflicts(w http.ResponseWriter, r *http.Request) {
	s.writeList(w, r, "conflict", nil)
}

func (s *Server) conflictByID(w http.ResponseWriter, r *http.Request) {
	path := strings.Trim(strings.TrimPrefix(r.URL.Path, "/api/conflicts/"), "/")
	id, suffix, _ := strings.Cut(path, "/")
	if suffix != "settle" || r.Method != http.MethodPost {
		writeMethod(w, "POST /api/conflicts/{id}/settle")
		return
	}
	var in struct {
		Winner string `json:"winner"`
		Reason string `json:"reason"`
	}
	if err := readJSON(r, &in); err != nil {
		writeErr(w, err)
		return
	}
	result, err := s.fac(r).SettleConflict(id, actor(r).ID, in.Winner, in.Reason)
	writeResult(w, result, err)
}

func (s *Server) writeList(w http.ResponseWriter, r *http.Request, kind string, rows []map[string]any) {
	q := r.URL.Query()
	limitRaw, offsetRaw, cursor := q.Get("limit"), q.Get("offset"), q.Get("cursor")
	paged := limitRaw != "" || offsetRaw != "" || cursor != ""
	filters := listFilters(kind, r.URL.Query())
	if rows == nil && kind == "proposal" && q.Get("status") == "pending" {
		limit, offset := parsePage(limitRaw, offsetRaw)
		if !paged {
			limit, offset = 0, 0
		}
		pending, total, err := s.fac(r).Store.PendingProposals(limit, offset, cursor)
		if err != nil {
			writeErr(w, err)
			return
		}
		if !paged {
			writeJSON(w, 200, pending)
			return
		}
		next := ""
		if limit > 0 && len(pending) == limit {
			next = fmt.Sprint(pending[len(pending)-1]["id"])
		}
		writeJSON(w, 200, map[string]any{"items": pending, "next_cursor": next, "limit": limit, "offset": offset, "total": total})
		return
	}
	if rows == nil && paged {
		limit, offset := parsePage(limitRaw, offsetRaw)
		var err error
		var total int
		if cursor != "" {
			rows, err = s.fac(r).Store.ListAfterWhere(kind, cursor, limit, filters)
		} else {
			rows, err = s.fac(r).Store.ListWhere(kind, filters, limit, offset)
		}
		if err != nil {
			writeErr(w, err)
			return
		}
		total, err = s.fac(r).Store.CountWhere(kind, filters)
		if err != nil {
			writeErr(w, err)
			return
		}
		next := ""
		if len(rows) == limit && len(rows) > 0 {
			next = fmt.Sprint(rows[len(rows)-1]["id"])
		}
		writeJSON(w, 200, map[string]any{"items": rows, "next_cursor": next, "limit": limit, "offset": offset, "total": total})
		return
	}
	if rows == nil {
		var err error
		if len(filters) > 0 {
			rows, err = s.fac(r).Store.ListWhere(kind, filters, 0, 0)
		} else {
			rows, err = s.fac(r).Store.All(kind)
		}
		if err != nil {
			writeErr(w, err)
			return
		}
	}
	s.writePaged(w, r, rows)
}

func parsePage(limitRaw, offsetRaw string) (int, int) {
	limit := 50
	if limitRaw != "" {
		if n, err := strconv.Atoi(limitRaw); err == nil && n > 0 {
			limit = n
		}
	}
	if limit > 500 {
		limit = 500
	}
	offset := 0
	if offsetRaw != "" {
		if n, err := strconv.Atoi(offsetRaw); err == nil && n > 0 {
			offset = n
		}
	}
	return limit, offset
}

func listFilters(kind string, q url.Values) []store.FieldFilter {
	get := func(key string) string {
		if vals := q[key]; len(vals) > 0 {
			return strings.TrimSpace(vals[0])
		}
		return ""
	}
	var filters []store.FieldFilter
	add := func(field, value string) {
		if value != "" {
			filters = append(filters, store.FieldFilter{Field: field, Value: value})
		}
	}
	add("domain_id", get("domain_id"))
	switch kind {
	case "case":
		add("condition", firstNonEmpty(get("condition"), get("status")))
	case "action":
		add("state", firstNonEmpty(get("state"), get("status")))
	case "lesson":
		add("state", firstNonEmpty(get("state"), get("status")))
	case "proposal":
		if status := get("status"); status != "" && status != "pending" {
			add("answer_kind", status)
		}
	}
	return filters
}

func (s *Server) writePaged(w http.ResponseWriter, r *http.Request, rows []map[string]any) {
	q := r.URL.Query()
	limitRaw, offsetRaw, cursor := q.Get("limit"), q.Get("offset"), q.Get("cursor")
	if limitRaw == "" && offsetRaw == "" && cursor == "" {
		writeJSON(w, 200, rows)
		return
	}
	limit := 50
	if limitRaw != "" {
		if n, err := strconv.Atoi(limitRaw); err == nil && n > 0 {
			limit = n
		}
	}
	if limit > 500 {
		limit = 500
	}
	offset := 0
	if offsetRaw != "" {
		if n, err := strconv.Atoi(offsetRaw); err == nil && n > 0 {
			offset = n
		}
	}
	start := offset
	if cursor != "" {
		start = 0
		for i, row := range rows {
			if fmt.Sprint(row["id"]) > cursor {
				start = i
				break
			}
			start = len(rows)
		}
	}
	if start > len(rows) {
		start = len(rows)
	}
	end := start + limit
	if end > len(rows) {
		end = len(rows)
	}
	page := rows[start:end]
	next := ""
	if end < len(rows) && len(page) > 0 {
		next = fmt.Sprint(page[len(page)-1]["id"])
	}
	writeJSON(w, 200, map[string]any{
		"items": page, "next_cursor": next, "limit": limit, "offset": start, "total": len(rows),
	})
}

func spa(ui fs.FS) http.Handler {
	fileServer := http.FileServer(http.FS(ui))
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		path := strings.TrimPrefix(r.URL.Path, "/")
		if path == "" {
			path = "index.html"
		}
		if _, err := fs.Stat(ui, path); err != nil {
			r.URL.Path = "/"
			w.Header().Set("Cache-Control", "no-store")
			fileServer.ServeHTTP(w, r)
			return
		}
		if strings.Contains(path, ".") && path != "index.html" {
			w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
		} else {
			w.Header().Set("Cache-Control", "no-store")
		}
		fileServer.ServeHTTP(w, r)
	})
}

func readJSON(r *http.Request, dest any) error {
	defer r.Body.Close()
	return json.NewDecoder(io.LimitReader(r.Body, 2<<20)).Decode(dest)
}

func writeResult(w http.ResponseWriter, v any, err error) {
	if err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, 200, v)
}

func writeErr(w http.ResponseWriter, err error) {
	code := 400
	switch {
	case errs.IsForbidden(err):
		code = 403
	case errs.IsNotFound(err):
		code = 404
	case errs.IsConflict(err):
		code = 409
	case errs.IsRateLimited(err):
		code = 429
	case errs.IsRefused(err):
		code = 400
	}
	writeJSON(w, code, map[string]any{"error": err.Error()})
}

func writeMethod(w http.ResponseWriter, want string) {
	writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"error": want + " is required"})
}

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(v)
}
