package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/idristarwala/agent-factory/internal/api"
	"github.com/idristarwala/agent-factory/internal/confine"
	"github.com/idristarwala/agent-factory/internal/engine"
	"github.com/idristarwala/agent-factory/internal/eval"
	"github.com/idristarwala/agent-factory/internal/learning"
	"github.com/idristarwala/agent-factory/internal/model"
	"github.com/idristarwala/agent-factory/internal/obs"
	"github.com/idristarwala/agent-factory/internal/providers"
	"github.com/idristarwala/agent-factory/internal/quickstart"
	"github.com/idristarwala/agent-factory/internal/reports"
	"github.com/idristarwala/agent-factory/internal/source"
	"github.com/idristarwala/agent-factory/internal/store"
	"github.com/idristarwala/agent-factory/internal/webui"
	"github.com/idristarwala/agent-factory/internal/worker"
	"github.com/idristarwala/agent-factory/pkg/target"
)

type stringList []string

func (s *stringList) String() string { return strings.Join(*s, ",") }
func (s *stringList) Set(value string) error {
	*s = append(*s, value)
	return nil
}

var (
	version = "dev"
	commit  = "none"
)

func main() {
	obs.Setup(os.Stderr)
	obs.ConfigureFromEnv()
	os.Exit(run(os.Args[1:], os.Stdout, os.Stderr))
}

func run(args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 || isHelp(args[0]) {
		fmt.Fprint(stdout, usageText())
		return 0
	}
	switch args[0] {
	case "version":
		fmt.Fprintf(stdout, "agent-factory %s (%s)\n", version, commit)
		return 0
	case "quickstart":
		return runQuickstart(args[1:], stdout, stderr)
	case "serve":
		return runServe(args[1:], stderr)
	case "worker":
		return runWorker(args[1:], stderr)
	case "queue":
		return runQueue(args[1:], stdout, stderr)
	case "status":
		return runStatus(stdout, stderr)
	case "explain":
		return runExplain(args[1:], stdout, stderr)
	case "evaluate":
		return runEvaluate(args[1:], stdout, stderr)
	case "eval":
		return runLabeledEval(args[1:], stdout, stderr)
	case "lessons":
		return runLessons(stdout, stderr)
	case "build":
		return runBuild(args[1:], stdout, stderr)
	case "spending":
		return runSpending(args[1:], stdout, stderr)
	case "past-answers":
		return runPastAnswers(args[1:], stdout, stderr)
	case "rules":
		return runRules(args[1:], stdout, stderr)
	case "feedback":
		return runFeedback(args[1:], stdout, stderr)
	case "improve":
		return runImprove(args[1:], stdout, stderr)
	case "run":
		return runCases(args[1:], stdout, stderr)
	case "load-domain":
		return runLoadDomain(args[1:], stdout, stderr)
	case "domain":
		return runDomain(args[1:], stdout, stderr)
	case "answer-question":
		return runAnswerQuestion(args[1:], stdout, stderr)
	case "issue-token":
		return runIssueToken(args[1:], stdout, stderr)
	case "decide":
		return runDecide(args[1:], stdout, stderr)
	case "set-mode":
		return runSetMode(args[1:], stdout, stderr)
	case "shadow-summary":
		return runShadowSummary(args[1:], stdout, stderr)
	case "baseline-gate":
		return runBaselineGate(args[1:], stdout, stderr)
	case "promote-specialists":
		return runPromoteSpecialists(args[1:], stdout, stderr)
	case "disable-specialists":
		return runDisableSpecialists(args[1:], stdout, stderr)
	case "addon":
		return runAddon(args[1:], stdout, stderr)
	case "diagnose":
		return runDiagnose(args[1:], stdout, stderr)
	case "drift":
		return runDrift(args[1:], stdout, stderr)
	case "outcome-loop":
		return runOutcomeLoop(args[1:], stdout, stderr)
	case "backtest-check":
		return runBacktestCheck(args[1:], stdout, stderr)
	case "investigate":
		return runInvestigate(args[1:], stdout, stderr)
	case "investigation":
		return runInvestigationStatus(args[1:], stdout, stderr)
	case "investigation-cancel":
		return runInvestigationCancel(args[1:], stdout, stderr)
	case "reassess-lessons":
		return runReassessLessons(args[1:], stdout, stderr)
	case "business-value":
		return runBusinessValue(args[1:], stdout, stderr)
	case "benchmark-submit":
		return runBenchmarkSubmit(args[1:], stdout, stderr)
	case "challenge-intake":
		return runChallengeIntake(args[1:], stdout, stderr)
	case "generality":
		return runGenerality(args[1:], stdout, stderr)
	case "learning-curve":
		return runLearningCurve(args[1:], stdout, stderr)
	case "triage":
		return runTriage(args[1:], stdout, stderr)
	case "intake-confirm":
		return runIntakeConfirm(args[1:], stdout, stderr)
	case "mcp":
		return runMCP(args[1:], stdout, stderr)
	case "db":
		return runDB(args[1:], stdout, stderr)
	case "proveit":
		return runProveIt(args[1:], stdout, stderr)
	case "stats":
		return runStats(args[1:], stdout, stderr)
	case "pattern":
		return runPattern(args[1:], stdout, stderr)
	case "replication":
		return runReplication(args[1:], stdout, stderr)
	case "evaluator-lock":
		return runEvaluatorLock(args[1:], stdout, stderr)
	case "report":
		return runReport(args[1:], stdout, stderr)
	case "forecast":
		return runForecast(args[1:], stdout, stderr)
	default:
		fmt.Fprintf(stderr, "unknown command %s\nSee agent-factory --help\n", args[0])
		return 2
	}
}

func isHelp(arg string) bool {
	return arg == "help" || arg == "-h" || arg == "--help"
}

func usageText() string {
	return `usage: agent-factory <command> [flags]

commands:
  help, -h, --help     show this help
  version              print version and commit
  quickstart           run the keyless starter demo
  serve                serve the HTTP API and operator UI
                       [--targets-config file] [--http-target name=url]
  worker               run API-less leased job workers [--concurrency N]
  queue                inspect or recover the work queue: list|retry|dlq
  status               print case counts
  explain <id>         explain a stored record
  evaluate             run the offline evaluation harness [--live]
  eval                 score a domain against labeled past cases [--domain ID] [--cases FILE] [--live]
  lessons              list stored lessons
  build --goal TEXT [--cases FILE] [--min-skill N] [--spending-limit USD] [--max-tokens N] [--ask-me] let the steward build and test the agents a goal needs
  build --resume BUILD_ID --spending-limit USD   continue a stopped build; money already spent counts toward the new limit
  run --domain ID --cases FILE     answer new cases with a built domain
  feedback --case ID --answer ANSWER --words TEXT  correct a result; the reason can become a rule
  spending --domain ID      show what a domain spent, change its limit or have none
  past-answers --domain ID  show past answers that looked wrong, undo or settle one
  rules --domain ID    show the rules, where each came from, and if it helps
  improve --domain ID  let the steward change a team it built, from settled answers
  load-domain <dir>    load and validate a declarative domain folder
  domain resolve <dir> print the effective merged domain pack [--json]
  domain test <dir>    validate a domain pack and score eval-cases in an ephemeral DB
  answer-question <id> answer an asked clarification and resume lesson capture
  issue-token          issue or rotate an API token for a stored actor
  decide               decide a proposal [--field-decisions JSON]
  set-mode             set a domain to live or practice [--domain ID] [--mode live|practice]
  shadow-summary       print practice-mode agreement against recorded outcomes
  baseline-gate        compare specialist-team mode with the single-agent baseline
  promote-specialists  enable specialist-team mode after a passing gate or owner override
  disable-specialists  run a domain as one agent [--domain ID]
  addon                install, list, inspect, pin, or remove a versioned add-on
  diagnose             mine repeated failure gaps for a domain [--domain ID] [--window 24h]
  drift                print live lesson and permission drift metrics [--domain ID] [--attribution]
  outcome-loop         score realized outcomes and update finding-type trust [--domain ID]
  backtest-check       backtest a candidate check against historical decisions [--domain ID] [--draft ID]
  investigate          start a dataset-level discovery run [--domain ID] [--question TEXT] [--records FILE]
  investigation        print investigation status or results [--id ID] [--results]
  investigation-cancel cancel a dataset investigation [--id ID]
  reassess-lessons     reassess stored lessons with the stable significance test [--domain ID]
  business-value       score retail predictions in modeled dollars and analyst hours [--input FILE]
  benchmark-submit     write local TSB-AD, M5-style, or tau-bench upload files [--input FILE]
  challenge-intake     validate an adversarial domain pack [--path DIR]
  generality           score cross-field generality for discovered domain packs [--root DIR]
  learning-curve       replay a chronological learning curve against a frozen copy [--dataset NAME] [--scenario NAME]
  triage               run a domain triage cascade over items [--domain ID] [--items FILE]
  intake-confirm       confirm clarify-first intake [--id ID] [--restatement TEXT]
  mcp oauth            start interactive OAuth 2.1 PKCE for a domain MCP server [--domain ID] [--server NAME]
  db backup            write an online database backup [--out FILE]
  db retain            archive expired events, work, sessions, and idempotency keys
  db rotate-keys       re-wrap stored secrets under the current master key or KMS key
  db migrate           apply pending versioned schema migrations
  db status            print applied and pending schema migrations
  db rollback          roll back the latest schema migration [--to VERSION]
  proveit              run Prove It baselines, sealed holdouts, the FDR gate, or the scorecard
  stats                compute BinomialTail, rest-rate, or FDR-adjusted p-values
  pattern              run anomaly, change-point, RCA, causal, VUS, or offline eval tools
  replication          list worst-of-N replication gates [--id ID]
  evaluator-lock       list hash-locked evaluator manifests [--id ID]
  report               render a finding, scorecard, or run HTML report from structured data
  forecast             run a labeled forecasting tool [--tool NAME] [--input FILE]
`
}

func dbPath() string {
	if v := os.Getenv("DATABASE_URL"); v != "" {
		return v
	}
	if v := os.Getenv("AGENT_FACTORY_DB"); v != "" {
		return v
	}
	return filepath.Join(".agent-factory", "factory.db")
}

func examplesDir() string {
	if v := os.Getenv("AGENT_FACTORY_EXAMPLES"); v != "" {
		return v
	}
	if st, err := os.Stat("examples"); err == nil && st.IsDir() {
		return "examples"
	}
	return ""
}

func openFactory(stderr io.Writer) (*engine.Factory, int) {
	if err := providers.ValidateEnv(); err != nil {
		fmt.Fprintln(stderr, err)
		return nil, 1
	}
	if _, err := engine.DefaultBuildLimitUSD(); err != nil {
		fmt.Fprintln(stderr, err)
		return nil, 1
	}
	if _, err := engine.DefaultBuildTokens(); err != nil {
		fmt.Fprintln(stderr, err)
		return nil, 1
	}
	db := dbPath()
	if path := strings.TrimPrefix(db, "sqlite:"); !strings.Contains(path, "://") && !strings.HasPrefix(path, "file:") {
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			fmt.Fprintln(stderr, err)
			return nil, 1
		}
	}
	f, err := engine.Open(db, providers.SelectFromEnv(), nil)
	if err != nil {
		fmt.Fprintln(stderr, err)
		return nil, 1
	}
	return f, 0
}

func runQuickstart(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("quickstart", flag.ContinueOnError)
	fs.SetOutput(stderr)
	serve := fs.Bool("serve", false, "serve the UI after the demo")
	addr := fs.String("addr", "127.0.0.1:8765", "listen address when --serve is set")
	targetsConfig := fs.String("targets-config", "", "YAML or JSON file of action targets")
	var httpTargets stringList
	fs.Var(&httpTargets, "http-target", "HTTP action target as name=url")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	_ = os.MkdirAll(".agent-factory", 0o755)
	result, err := quickstart.Run(filepath.Join(".agent-factory", "quickstart.db"), examplesDir())
	if err != nil {
		fmt.Fprintln(stderr, err)
		return 1
	}
	enc := json.NewEncoder(stdout)
	enc.SetIndent("", "  ")
	_ = enc.Encode(result)
	if result["provider"] == "offline" && result["later_answer"] != "split" {
		return 1
	}
	if *serve {
		return runServeAddr(*addr, filepath.Join(".agent-factory", "quickstart.db"), false, *targetsConfig, httpTargets, stderr)
	}
	return 0
}

func runServe(args []string, stderr io.Writer) int {
	fs := flag.NewFlagSet("serve", flag.ContinueOnError)
	fs.SetOutput(stderr)
	addr := fs.String("addr", "127.0.0.1:8765", "listen address")
	noWorkers := fs.Bool("no-workers", false, "disable the background worker pool")
	targetsConfig := fs.String("targets-config", "", "YAML or JSON file of action targets")
	var httpTargets stringList
	fs.Var(&httpTargets, "http-target", "HTTP action target as name=url")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	return runServeAddr(*addr, dbPath(), *noWorkers, *targetsConfig, httpTargets, stderr)
}

func workerCount(noWorkers bool) int {
	if noWorkers {
		return 0
	}
	if v := strings.TrimSpace(os.Getenv("AGENT_FACTORY_WORKERS")); v != "" {
		n, err := strconv.Atoi(v)
		if err == nil {
			if n < 0 {
				return 0
			}
			return n
		}
	}
	return 4
}

func runServeAddr(addr, db string, noWorkers bool, targetsConfig string, httpTargets []string, stderr io.Writer) int {
	if err := providers.ValidateEnv(); err != nil {
		fmt.Fprintln(stderr, err)
		return 1
	}
	if _, err := engine.DefaultBuildLimitUSD(); err != nil {
		fmt.Fprintln(stderr, err)
		return 1
	}
	if _, err := engine.DefaultBuildTokens(); err != nil {
		fmt.Fprintln(stderr, err)
		return 1
	}
	_ = os.MkdirAll(filepath.Dir(db), 0o755)
	f, err := engine.Open(db, providers.SelectFromEnv(), nil)
	if err != nil {
		fmt.Fprintln(stderr, err)
		return 1
	}
	specs, err := target.LoadFromEnv(targetsConfig, httpTargets)
	if err != nil {
		fmt.Fprintln(stderr, err)
		_ = f.Close()
		return 1
	}
	if err := target.Register(specs, f.RegisterTarget); err != nil {
		fmt.Fprintln(stderr, err)
		_ = f.Close()
		return 1
	}
	if names := f.ListTargetNames(); len(names) > 0 {
		fmt.Fprintf(stderr, "action targets: %s\n", strings.Join(names, ", "))
	}
	ui, err := webui.FS()
	if err != nil || !webui.Ready() {
		fmt.Fprintln(stderr, "embedded UI is missing; run make build, or download a release binary from https://github.com/idristarwala/agent-factory/releases")
		_ = f.Close()
		return 1
	}
	n := workerCount(noWorkers)
	sigCtx, stopSignals := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stopSignals()
	var pool *worker.Pool
	if n > 0 {
		pool = worker.New(f, n)
		pool.Start(sigCtx)
	}
	var schedWG interface{ Wait() }
	stopSched := make(chan struct{})
	if strings.TrimSpace(os.Getenv("AGENT_FACTORY_SCHEDULER")) != "0" {
		schedWG = f.StartScheduler(stopSched)
	}
	stopRetain := make(chan struct{})
	go runRetentionLoop(f.Store, stopRetain)
	token, issued, err := f.BootstrapAuth()
	if err != nil {
		fmt.Fprintln(stderr, err)
		close(stopSched)
		close(stopRetain)
		if schedWG != nil {
			schedWG.Wait()
		}
		if pool != nil {
			pool.Stop()
		}
		_ = f.Close()
		return 1
	}
	fmt.Fprintf(stderr, "agent-factory serving on http://%s\n", addr)
	if issued {
		fmt.Fprintf(stderr, "bootstrap owner token: %s\n", token)
		fmt.Fprintln(stderr, "sign in with this token; it is stored hashed and will not be shown again")
	} else if token != "" {
		fmt.Fprintln(stderr, "using AGENT_FACTORY_BOOTSTRAP_TOKEN for the owner API credential")
	}
	srv := api.New(f, ui).HTTPServer(addr)
	errCh := make(chan error, 1)
	go func() {
		errCh <- srv.ListenAndServe()
	}()
	select {
	case err := <-errCh:
		if err != nil && err != http.ErrServerClosed {
			slog.Error("http serve failed", "err", err)
			fmt.Fprintln(stderr, err)
			shutdownRuntime(srv, stopSched, stopRetain, schedWG, pool, f)
			return 1
		}
	case <-sigCtx.Done():
		slog.Info("shutting down", "signal", "interrupt")
	}
	shutdownRuntime(srv, stopSched, stopRetain, schedWG, pool, f)
	return 0
}

func runRetentionLoop(st *store.Store, stop <-chan struct{}) {
	ticker := time.NewTicker(time.Hour)
	defer ticker.Stop()
	holder := fmt.Sprintf("retain-%d", os.Getpid())
	fence := fmt.Sprintf("retain-%d-%d", os.Getpid(), time.Now().UnixNano())
	defer func() { _ = st.ReleaseLease("retention", holder, fence) }()
	for {
		select {
		case <-stop:
			return
		case <-ticker.C:
			_, held, err := st.AcquireLease("retention", holder, fence, 2*time.Minute, time.Now().UTC())
			if err != nil {
				slog.Error("retention lease failed", "err", err)
				continue
			}
			if !held {
				continue
			}
			if _, err := st.Retain(store.RetentionFromEnv(), time.Now().UTC()); err != nil {
				slog.Error("retention failed", "err", err)
			}
		}
	}
}

func shutdownRuntime(srv *http.Server, stopSched, stopRetain chan struct{}, schedWG interface{ Wait() }, pool *worker.Pool, f *engine.Factory) {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	if err := srv.Shutdown(ctx); err != nil {
		slog.Error("http shutdown failed", "err", err)
	}
	close(stopSched)
	close(stopRetain)
	if schedWG != nil {
		schedWG.Wait()
	}
	if pool != nil {
		pool.Stop()
	}
	obs.Flush()
	if err := f.Close(); err != nil {
		slog.Error("factory close failed", "err", err)
	}
}

func runStatus(stdout, stderr io.Writer) int {
	f, code := openFactory(stderr)
	if f == nil {
		return code
	}
	defer f.Close()
	_ = json.NewEncoder(stdout).Encode(map[string]any{"counts": f.CaseCounts(""), "token_usage": f.TokenUsage()})
	return 0
}

func runAnswerQuestion(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("answer-question", flag.ContinueOnError)
	fs.SetOutput(stderr)
	choice := fs.Int("choice", 0, "reading index to accept")
	actor := fs.String("actor", "owner-1", "person answering the question")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	rest := fs.Args()
	if len(rest) < 1 {
		fmt.Fprintln(stderr, "usage: agent-factory answer-question <id> [--choice N] [--actor ID]")
		return 2
	}
	f, code := openFactory(stderr)
	if f == nil {
		return code
	}
	defer f.Close()
	fb, err := f.AnswerQuestion(rest[0], *actor, *choice)
	if err != nil {
		fmt.Fprintln(stderr, err)
		return 1
	}
	enc := json.NewEncoder(stdout)
	enc.SetIndent("", "  ")
	_ = enc.Encode(fb)
	return 0
}

func runDecide(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("decide", flag.ContinueOnError)
	fs.SetOutput(stderr)
	proposal := fs.String("proposal", "", "proposal id")
	verdict := fs.String("verdict", "", "accept or reject")
	comment := fs.String("comment", "", "decision comment")
	actor := fs.String("actor", "owner-1", "person deciding")
	fields := fs.String("field-decisions", "", "JSON array of field decisions")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if *proposal == "" {
		fmt.Fprintln(stderr, "usage: agent-factory decide --proposal ID --verdict accept|reject [--field-decisions JSON] [--actor ID]")
		return 2
	}
	f, code := openFactory(stderr)
	if f == nil {
		return code
	}
	defer f.Close()
	var fieldDecisions []model.FieldDecision
	if strings.TrimSpace(*fields) != "" {
		if err := json.Unmarshal([]byte(*fields), &fieldDecisions); err != nil {
			fmt.Fprintln(stderr, err)
			return 2
		}
	}
	dec, err := f.DecideFields(*proposal, *actor, *verdict, *comment, "", fieldDecisions)
	if err != nil {
		fmt.Fprintln(stderr, err)
		return 1
	}
	enc := json.NewEncoder(stdout)
	enc.SetIndent("", "  ")
	_ = enc.Encode(dec)
	return 0
}

func runExplain(args []string, stdout, stderr io.Writer) int {
	if len(args) < 1 {
		fmt.Fprintln(stderr, "usage: agent-factory explain <id>")
		return 2
	}
	f, code := openFactory(stderr)
	if f == nil {
		return code
	}
	defer f.Close()
	enc := json.NewEncoder(stdout)
	enc.SetIndent("", "  ")
	_ = enc.Encode(f.Explain(args[0]))
	return 0
}

func runLessons(stdout, stderr io.Writer) int {
	f, code := openFactory(stderr)
	if f == nil {
		return code
	}
	defer f.Close()
	rows, err := f.LessonViews()
	if err != nil {
		fmt.Fprintln(stderr, err)
		return 1
	}
	_ = json.NewEncoder(stdout).Encode(rows)
	return 0
}

func runLoadDomain(args []string, stdout, stderr io.Writer) int {
	if len(args) < 1 {
		fmt.Fprintln(stderr, "usage: agent-factory load-domain <dir>")
		return 2
	}
	f, code := openFactory(stderr)
	if f == nil {
		return code
	}
	defer f.Close()
	d, cfg, err := f.LoadDomain(args[0], nil)
	if err != nil {
		fmt.Fprintln(stderr, err)
		return 1
	}
	enc := json.NewEncoder(stdout)
	enc.SetIndent("", "  ")
	_ = enc.Encode(map[string]any{"domain": d, "configuration": cfg})
	return 0
}

func runIssueToken(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("issue-token", flag.ContinueOnError)
	fs.SetOutput(stderr)
	actor := fs.String("actor", "owner-1", "actor id to issue a token for")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	f, code := openFactory(stderr)
	if f == nil {
		return code
	}
	defer f.Close()
	if _, err := f.SessionSecret(); err != nil {
		fmt.Fprintln(stderr, err)
		return 1
	}
	token, err := f.IssueToken(*actor)
	if err != nil {
		fmt.Fprintln(stderr, err)
		return 1
	}
	fmt.Fprintln(stdout, token)
	return 0
}

func runEvaluate(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("evaluate", flag.ContinueOnError)
	fs.SetOutput(stderr)
	live := fs.Bool("live", false, "compare Agent Factory with a single-prompt baseline using a live model")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	_, _ = eval.Generate(7, "eval-data")
	report, err := eval.RunExperiment(7, "eval-results", 4)
	if err != nil {
		fmt.Fprintln(stderr, err)
		return 1
	}
	planted, err := eval.RunPlanted(5, os.TempDir())
	if err != nil {
		fmt.Fprintln(stderr, err)
		return 1
	}
	reviewer, err := eval.RunReviewerCatch(os.TempDir())
	if err != nil {
		fmt.Fprintln(stderr, err)
		return 1
	}
	_ = os.MkdirAll("eval-results", 0o755)
	b, _ := json.MarshalIndent(planted, "", "  ")
	_ = os.WriteFile("eval-results/planted.json", b, 0o644)
	rb, _ := json.MarshalIndent(reviewer, "", "  ")
	_ = os.WriteFile("eval-results/reviewer.json", rb, 0o644)
	out := map[string]any{"experiment": report, "planted": planted, "reviewer": reviewer}
	if *live {
		liveReport, err := eval.RunLiveComparison(7, "eval-results")
		if err != nil {
			fmt.Fprintln(stderr, err)
			return 1
		}
		out["live"] = liveReport
	}
	enc := json.NewEncoder(stdout)
	enc.SetIndent("", "  ")
	_ = enc.Encode(out)
	return 0
}

func runLabeledEval(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("eval", flag.ContinueOnError)
	fs.SetOutput(stderr)
	domain := fs.String("domain", "", "domain id or folder")
	cases := fs.String("cases", "", "labeled cases JSON or JSONL file")
	live := fs.Bool("live", false, "use the configured live provider")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if *domain == "" || *cases == "" {
		fmt.Fprintln(stderr, "usage: agent-factory eval --domain ID --cases FILE [--live]")
		return 2
	}
	f, code := openFactory(stderr)
	if f == nil {
		return code
	}
	defer f.Close()
	domainID := *domain
	if st, err := os.Stat(*domain); err == nil && st.IsDir() {
		d, _, loadErr := f.LoadDomain(*domain, nil)
		if loadErr != nil {
			fmt.Fprintln(stderr, loadErr)
			return 1
		}
		domainID = d.ID
	}
	mode := "offline"
	if *live {
		mode = "live"
	}
	run, err := f.EvaluateLabeledCases(domainID, "local", *cases, mode, nil)
	if err != nil {
		fmt.Fprintln(stderr, err)
		return 1
	}
	enc := json.NewEncoder(stdout)
	enc.SetIndent("", "  ")
	_ = enc.Encode(run)
	return 0
}

func runSetMode(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("set-mode", flag.ContinueOnError)
	fs.SetOutput(stderr)
	domainID := fs.String("domain", "", "domain id")
	mode := fs.String("mode", "", "live, practice, or shadow")
	actor := fs.String("actor", "owner-1", "authorized actor")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if *domainID == "" || *mode == "" {
		fmt.Fprintln(stderr, "usage: agent-factory set-mode --domain ID --mode live|practice")
		return 2
	}
	f, code := openFactory(stderr)
	if f == nil {
		return code
	}
	defer f.Close()
	d, err := f.SetExecutionMode(*domainID, *actor, *mode)
	if err != nil {
		fmt.Fprintln(stderr, err)
		return 1
	}
	enc := json.NewEncoder(stdout)
	enc.SetIndent("", "  ")
	_ = enc.Encode(d)
	return 0
}

func runShadowSummary(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("shadow-summary", flag.ContinueOnError)
	fs.SetOutput(stderr)
	domainID := fs.String("domain", "", "domain id")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	f, code := openFactory(stderr)
	if f == nil {
		return code
	}
	defer f.Close()
	summary, err := f.ShadowSummary(*domainID)
	if err != nil {
		fmt.Fprintln(stderr, err)
		return 1
	}
	enc := json.NewEncoder(stdout)
	enc.SetIndent("", "  ")
	_ = enc.Encode(summary)
	return 0
}

func runBaselineGate(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("baseline-gate", flag.ContinueOnError)
	fs.SetOutput(stderr)
	domainID := fs.String("domain", "", "domain id")
	actor := fs.String("actor", "owner-1", "authorized actor")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if *domainID == "" {
		fmt.Fprintln(stderr, "usage: agent-factory baseline-gate --domain ID")
		return 2
	}
	f, code := openFactory(stderr)
	if f == nil {
		return code
	}
	defer f.Close()
	gate, err := f.EvaluateBaselineGate(*domainID, *actor, nil)
	if err != nil {
		fmt.Fprintln(stderr, err)
		return 1
	}
	enc := json.NewEncoder(stdout)
	enc.SetIndent("", "  ")
	_ = enc.Encode(gate)
	return 0
}

func runPromoteSpecialists(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("promote-specialists", flag.ContinueOnError)
	fs.SetOutput(stderr)
	domainID := fs.String("domain", "", "domain id")
	actor := fs.String("actor", "owner-1", "authorized actor")
	force := fs.Bool("force", false, "owner override of a failed or missing gate")
	reason := fs.String("reason", "", "override reason")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if *domainID == "" {
		fmt.Fprintln(stderr, "usage: agent-factory promote-specialists --domain ID")
		return 2
	}
	f, code := openFactory(stderr)
	if f == nil {
		return code
	}
	defer f.Close()
	d, err := f.PromoteSpecialists(*domainID, *actor, *reason, *force)
	if err != nil {
		fmt.Fprintln(stderr, err)
		return 1
	}
	enc := json.NewEncoder(stdout)
	enc.SetIndent("", "  ")
	_ = enc.Encode(d)
	return 0
}

func runDisableSpecialists(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("disable-specialists", flag.ContinueOnError)
	fs.SetOutput(stderr)
	domainID := fs.String("domain", "", "domain id")
	actor := fs.String("actor", "owner-1", "authorized actor")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if *domainID == "" {
		fmt.Fprintln(stderr, "usage: agent-factory disable-specialists --domain ID")
		return 2
	}
	f, code := openFactory(stderr)
	if f == nil {
		return code
	}
	defer f.Close()
	d, err := f.DisableSpecialists(*domainID, *actor)
	if err != nil {
		fmt.Fprintln(stderr, err)
		return 1
	}
	enc := json.NewEncoder(stdout)
	enc.SetIndent("", "  ")
	_ = enc.Encode(d)
	return 0
}

func runDiagnose(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("diagnose", flag.ContinueOnError)
	fs.SetOutput(stderr)
	domainID := fs.String("domain", "", "domain id")
	window := fs.String("window", "24h", "lookback window such as 24h")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if *domainID == "" {
		fmt.Fprintln(stderr, "usage: agent-factory diagnose --domain ID [--window 24h]")
		return 2
	}
	f, code := openFactory(stderr)
	if f == nil {
		return code
	}
	defer f.Close()
	gaps, err := f.MineGaps(*domainID, *window)
	if err != nil {
		fmt.Fprintln(stderr, err)
		return 1
	}
	enc := json.NewEncoder(stdout)
	enc.SetIndent("", "  ")
	_ = enc.Encode(map[string]any{"domain_id": *domainID, "window": *window, "gaps": gaps})
	return 0
}

func runInvestigate(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("investigate", flag.ContinueOnError)
	fs.SetOutput(stderr)
	domainID := fs.String("domain", "", "domain id")
	question := fs.String("question", "", "dataset discovery question")
	recordsPath := fs.String("records", "", "JSON, JSONL, or CSV records, or comma-separated table files")
	measure := fs.String("measure", "", "target measure field")
	groupBy := fs.String("group-by", "", "comma-separated group fields")
	wait := fs.Bool("wait", true, "wait for the investigation to finish")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if *domainID == "" || *question == "" {
		fmt.Fprintln(stderr, "usage: agent-factory investigate --domain ID --question TEXT [--records FILE] [--measure FIELD] [--group-by a,b]")
		return 2
	}
	var records []map[string]any
	if *recordsPath != "" {
		paths := strings.Split(*recordsPath, ",")
		loaded, err := source.LoadTableFiles(paths)
		if err != nil {
			fmt.Fprintln(stderr, err)
			return 1
		}
		records = loaded
	}
	f, code := openFactory(stderr)
	if f == nil {
		return code
	}
	defer f.Close()
	req := engine.InvestigationRequest{DomainID: *domainID, Question: *question, Records: records, Wait: *wait, Unattended: true}
	if *measure != "" {
		req.Measures = []string{*measure}
	}
	if *groupBy != "" {
		req.GroupBy = strings.Split(*groupBy, ",")
	}
	run, err := f.StartInvestigation(req)
	if err != nil {
		fmt.Fprintln(stderr, err)
		return 1
	}
	enc := json.NewEncoder(stdout)
	enc.SetIndent("", "  ")
	_ = enc.Encode(run)
	return 0
}

func runInvestigationStatus(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("investigation", flag.ContinueOnError)
	fs.SetOutput(stderr)
	id := fs.String("id", "", "investigation id")
	results := fs.Bool("results", false, "print ranked patterns")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if *id == "" {
		fmt.Fprintln(stderr, "usage: agent-factory investigation --id ID [--results]")
		return 2
	}
	f, code := openFactory(stderr)
	if f == nil {
		return code
	}
	defer f.Close()
	enc := json.NewEncoder(stdout)
	enc.SetIndent("", "  ")
	if *results {
		out, err := f.InvestigationResults(*id)
		if err != nil {
			fmt.Fprintln(stderr, err)
			return 1
		}
		_ = enc.Encode(out)
		return 0
	}
	run, err := f.GetInvestigation(*id)
	if err != nil {
		fmt.Fprintln(stderr, err)
		return 1
	}
	_ = enc.Encode(run)
	return 0
}

func runInvestigationCancel(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("investigation-cancel", flag.ContinueOnError)
	fs.SetOutput(stderr)
	id := fs.String("id", "", "investigation id")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if *id == "" {
		fmt.Fprintln(stderr, "usage: agent-factory investigation-cancel --id ID")
		return 2
	}
	f, code := openFactory(stderr)
	if f == nil {
		return code
	}
	defer f.Close()
	run, err := f.CancelInvestigation(*id)
	if err != nil {
		fmt.Fprintln(stderr, err)
		return 1
	}
	enc := json.NewEncoder(stdout)
	enc.SetIndent("", "  ")
	_ = enc.Encode(run)
	return 0
}

func runOutcomeLoop(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("outcome-loop", flag.ContinueOnError)
	fs.SetOutput(stderr)
	domainID := fs.String("domain", "", "domain id")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	f, code := openFactory(stderr)
	if f == nil {
		return code
	}
	defer f.Close()
	enc := json.NewEncoder(stdout)
	enc.SetIndent("", "  ")
	if strings.TrimSpace(*domainID) == "" {
		reports, err := f.CloseAllOutcomeLoops()
		if err != nil {
			fmt.Fprintln(stderr, err)
			return 1
		}
		_ = enc.Encode(reports)
		return 0
	}
	report, err := f.CloseOutcomeLoop(*domainID)
	if err != nil {
		fmt.Fprintln(stderr, err)
		return 1
	}
	_ = enc.Encode(report)
	return 0
}

func runDrift(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("drift", flag.ContinueOnError)
	fs.SetOutput(stderr)
	domainID := fs.String("domain", "", "domain id")
	attribution := fs.Bool("attribution", false, "include leave-one-out attribution")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	f, code := openFactory(stderr)
	if f == nil {
		return code
	}
	defer f.Close()
	metrics, err := f.ListDriftMetrics(*domainID)
	if err != nil {
		fmt.Fprintln(stderr, err)
		return 1
	}
	breaks, err := f.ListCircuitBreakers(*domainID)
	if err != nil {
		fmt.Fprintln(stderr, err)
		return 1
	}
	payload := map[string]any{"metrics": metrics, "circuit_breakers": breaks}
	if *attribution {
		if strings.TrimSpace(*domainID) == "" {
			fmt.Fprintln(stderr, "usage: agent-factory drift --domain ID --attribution")
			return 2
		}
		rows, attrErr := f.LeaveOneOutDrift(*domainID)
		if attrErr != nil {
			fmt.Fprintln(stderr, attrErr)
			return 1
		}
		payload["attribution"] = rows
	}
	enc := json.NewEncoder(stdout)
	enc.SetIndent("", "  ")
	_ = enc.Encode(payload)
	return 0
}

func runBacktestCheck(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("backtest-check", flag.ContinueOnError)
	fs.SetOutput(stderr)
	domainID := fs.String("domain", "", "domain id")
	draftID := fs.String("draft", "", "check draft id")
	checkJSON := fs.String("check", "", "candidate check JSON")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	f, code := openFactory(stderr)
	if f == nil {
		return code
	}
	defer f.Close()
	var (
		report model.CheckBacktest
		err    error
	)
	switch {
	case strings.TrimSpace(*draftID) != "":
		report, err = f.BacktestCheckDraft(*draftID)
	case strings.TrimSpace(*domainID) != "" && strings.TrimSpace(*checkJSON) != "":
		var check map[string]any
		if unmarshalErr := json.Unmarshal([]byte(*checkJSON), &check); unmarshalErr != nil {
			fmt.Fprintln(stderr, unmarshalErr)
			return 2
		}
		report, err = f.BacktestCheck(*domainID, check)
	default:
		fmt.Fprintln(stderr, "usage: agent-factory backtest-check --draft ID | --domain ID --check JSON")
		return 2
	}
	if err != nil {
		fmt.Fprintln(stderr, err)
		return 1
	}
	enc := json.NewEncoder(stdout)
	enc.SetIndent("", "  ")
	_ = enc.Encode(report)
	return 0
}

func runReassessLessons(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("reassess-lessons", flag.ContinueOnError)
	fs.SetOutput(stderr)
	domainID := fs.String("domain", "", "optional domain id")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	f, code := openFactory(stderr)
	if f == nil {
		return code
	}
	defer f.Close()
	rows, err := f.ReassessLessons(*domainID)
	if err != nil {
		fmt.Fprintln(stderr, err)
		return 1
	}
	enc := json.NewEncoder(stdout)
	enc.SetIndent("", "  ")
	_ = enc.Encode(rows)
	return 0
}

func runBusinessValue(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("business-value", flag.ContinueOnError)
	fs.SetOutput(stderr)
	inputPath := fs.String("input", "", "JSON scoring request")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if *inputPath == "" {
		fmt.Fprintln(stderr, "usage: agent-factory business-value --input FILE")
		return 2
	}
	raw, err := os.ReadFile(*inputPath)
	if err != nil {
		fmt.Fprintln(stderr, err)
		return 1
	}
	var in engine.BusinessValueInput
	if err := json.Unmarshal(raw, &in); err != nil {
		fmt.Fprintln(stderr, err)
		return 1
	}
	f, code := openFactory(stderr)
	if f == nil {
		return code
	}
	defer f.Close()
	rec, err := f.ScoreBusinessValue("cli", in)
	if err != nil {
		fmt.Fprintln(stderr, err)
		return 1
	}
	enc := json.NewEncoder(stdout)
	enc.SetIndent("", "  ")
	_ = enc.Encode(rec)
	return 0
}

func runBenchmarkSubmit(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("benchmark-submit", flag.ContinueOnError)
	fs.SetOutput(stderr)
	inputPath := fs.String("input", "", "JSON submission request")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if *inputPath == "" {
		fmt.Fprintln(stderr, "usage: agent-factory benchmark-submit --input FILE")
		return 2
	}
	raw, err := os.ReadFile(*inputPath)
	if err != nil {
		fmt.Fprintln(stderr, err)
		return 1
	}
	var in engine.PublicSubmissionInput
	if err := json.Unmarshal(raw, &in); err != nil {
		fmt.Fprintln(stderr, err)
		return 1
	}
	f, code := openFactory(stderr)
	if f == nil {
		return code
	}
	defer f.Close()
	if in.OutputRoot = confine.RootFromEnv(); in.OutputRoot == "" {
		in.OutputRoot = "."
	}
	rec, err := f.PreparePublicSubmission("cli", in)
	if err != nil {
		fmt.Fprintln(stderr, err)
		return 1
	}
	enc := json.NewEncoder(stdout)
	enc.SetIndent("", "  ")
	_ = enc.Encode(rec)
	return 0
}

func runChallengeIntake(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("challenge-intake", flag.ContinueOnError)
	fs.SetOutput(stderr)
	packPath := fs.String("path", "", "domain pack directory")
	privateHold := fs.Bool("private-holdout", false, "private holdout submission")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if *packPath == "" {
		fmt.Fprintln(stderr, "usage: agent-factory challenge-intake --path DIR")
		return 2
	}
	f, code := openFactory(stderr)
	if f == nil {
		return code
	}
	defer f.Close()
	rec, err := f.IntakeChallengePack("cli", *packPath, *privateHold)
	if err != nil {
		fmt.Fprintln(stderr, err)
		return 1
	}
	enc := json.NewEncoder(stdout)
	enc.SetIndent("", "  ")
	_ = enc.Encode(rec)
	return 0
}

func runMCP(args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 || isHelp(args[0]) {
		fmt.Fprintln(stderr, "usage: agent-factory mcp oauth --domain ID [--server NAME] [--redirect URL]")
		return 2
	}
	if args[0] != "oauth" {
		fmt.Fprintln(stderr, "usage: agent-factory mcp oauth --domain ID [--server NAME] [--redirect URL]")
		return 2
	}
	fs := flag.NewFlagSet("mcp oauth", flag.ContinueOnError)
	fs.SetOutput(stderr)
	domainID := fs.String("domain", "", "domain id")
	server := fs.String("server", "", "MCP server name")
	redirect := fs.String("redirect", "http://127.0.0.1:8766/oauth/callback", "OAuth redirect URL")
	if err := fs.Parse(args[1:]); err != nil {
		return 2
	}
	if strings.TrimSpace(*domainID) == "" {
		fmt.Fprintln(stderr, "usage: agent-factory mcp oauth --domain ID [--server NAME] [--redirect URL]")
		return 2
	}
	f, code := openFactory(stderr)
	if f == nil {
		return code
	}
	defer f.Close()
	started, err := f.StartMCPOAuth(*domainID, *server, *redirect)
	if err != nil {
		fmt.Fprintln(stderr, err)
		return 1
	}
	fmt.Fprintf(stdout, "Open this URL to authorize MCP access:\n%s\n", started["authorization_url"])
	return 0
}

func runDB(args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 || isHelp(args[0]) {
		fmt.Fprintln(stderr, "usage: agent-factory db backup|retain|rotate-keys|migrate|status|rollback")
		return 2
	}
	open := store.Open
	if args[0] == "status" || args[0] == "rollback" {
		open = store.OpenRaw
	}
	st, err := open(dbPath())
	if err != nil {
		fmt.Fprintln(stderr, err)
		return 1
	}
	defer st.Close()
	switch args[0] {
	case "migrate":
		if err := st.Migrate(); err != nil {
			fmt.Fprintln(stderr, err)
			return 1
		}
		status, err := st.MigrationStatus()
		if err != nil {
			fmt.Fprintln(stderr, err)
			return 1
		}
		enc := json.NewEncoder(stdout)
		enc.SetIndent("", "  ")
		_ = enc.Encode(status)
		return 0
	case "status":
		status, err := st.MigrationStatus()
		if err != nil {
			fmt.Fprintln(stderr, err)
			return 1
		}
		enc := json.NewEncoder(stdout)
		enc.SetIndent("", "  ")
		_ = enc.Encode(status)
		return 0
	case "rollback":
		fs := flag.NewFlagSet("db rollback", flag.ContinueOnError)
		fs.SetOutput(stderr)
		to := fs.Int("to", -1, "target schema version")
		if err := fs.Parse(args[1:]); err != nil {
			return 2
		}
		if err := st.Rollback(*to); err != nil {
			fmt.Fprintln(stderr, err)
			return 1
		}
		status, err := st.MigrationStatus()
		if err != nil {
			fmt.Fprintln(stderr, err)
			return 1
		}
		enc := json.NewEncoder(stdout)
		enc.SetIndent("", "  ")
		_ = enc.Encode(status)
		return 0
	case "backup":
		fs := flag.NewFlagSet("db backup", flag.ContinueOnError)
		fs.SetOutput(stderr)
		out := fs.String("out", filepath.Join(".agent-factory", "backup.db"), "backup destination")
		if err := fs.Parse(args[1:]); err != nil {
			return 2
		}
		if err := st.Backup(*out); err != nil {
			fmt.Fprintln(stderr, err)
			return 1
		}
		fmt.Fprintf(stdout, "backed up to %s\n", *out)
		return 0
	case "retain":
		results, err := st.Retain(store.RetentionFromEnv(), time.Now().UTC())
		if err != nil {
			fmt.Fprintln(stderr, err)
			return 1
		}
		enc := json.NewEncoder(stdout)
		enc.SetIndent("", "  ")
		_ = enc.Encode(map[string]any{"archives": results})
		return 0
	case "rotate-keys":
		n, err := st.RotateSecrets()
		if err != nil {
			fmt.Fprintln(stderr, err)
			return 1
		}
		fmt.Fprintf(stdout, "rotated %d secrets\n", n)
		return 0
	default:
		fmt.Fprintf(stderr, "unknown db command %s\n", args[0])
		return 2
	}
}

func runStats(args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 || isHelp(args[0]) {
		fmt.Fprintln(stderr, "usage: agent-factory stats binomial --k K --n N | proportion --slice-hits H --slice-n N --rest-hits H --rest-n N | adjust --pvalues LIST [--method NAME]")
		return 2
	}
	switch args[0] {
	case "binomial":
		fs := flag.NewFlagSet("stats binomial", flag.ContinueOnError)
		fs.SetOutput(stderr)
		k := fs.Int("k", 0, "successes")
		n := fs.Int("n", 0, "trials")
		if err := fs.Parse(args[1:]); err != nil {
			return 2
		}
		_ = json.NewEncoder(stdout).Encode(map[string]any{"k": *k, "n": *n, "p_value": learning.BinomialTail(*k, *n)})
		return 0
	case "proportion":
		fs := flag.NewFlagSet("stats proportion", flag.ContinueOnError)
		fs.SetOutput(stderr)
		sliceHits := fs.Int("slice-hits", 0, "slice hits")
		sliceN := fs.Int("slice-n", 0, "slice n")
		restHits := fs.Int("rest-hits", 0, "rest hits")
		restN := fs.Int("rest-n", 0, "rest n")
		if err := fs.Parse(args[1:]); err != nil {
			return 2
		}
		p := learning.RateDifferencePValue(*sliceHits, *sliceN, *restHits, *restN)
		_ = json.NewEncoder(stdout).Encode(map[string]any{
			"slice_hits": *sliceHits, "slice_n": *sliceN, "rest_hits": *restHits, "rest_n": *restN, "p_value": p,
		})
		return 0
	case "adjust":
		fs := flag.NewFlagSet("stats adjust", flag.ContinueOnError)
		fs.SetOutput(stderr)
		raw := fs.String("pvalues", "", "comma-separated p-values")
		method := fs.String("method", "benjamini_hochberg", "correction method")
		if err := fs.Parse(args[1:]); err != nil {
			return 2
		}
		vals := []float64{}
		for _, part := range strings.Split(*raw, ",") {
			part = strings.TrimSpace(part)
			if part == "" {
				continue
			}
			v, err := strconv.ParseFloat(part, 64)
			if err != nil {
				fmt.Fprintln(stderr, err)
				return 2
			}
			vals = append(vals, v)
		}
		_ = json.NewEncoder(stdout).Encode(map[string]any{"adjusted": learning.AdjustPValues(vals, *method), "method": *method})
		return 0
	default:
		fmt.Fprintf(stderr, "unknown stats command %s\n", args[0])
		return 2
	}
}

func runProveIt(args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 || isHelp(args[0]) {
		fmt.Fprintln(stderr, "usage: agent-factory proveit catalog|discover|fdr-gate|holdouts|release-gate|scorecard")
		return 2
	}
	switch args[0] {
	case "catalog":
		_ = json.NewEncoder(stdout).Encode(map[string]any{"domains": engine.ProveItCatalog(), "holdouts": engine.HoldoutManifest()})
		return 0
	case "discover":
		fs := flag.NewFlagSet("proveit discover", flag.ContinueOnError)
		fs.SetOutput(stderr)
		domainID := fs.String("domain", "pattern-discovery", "domain id")
		recordsPath := fs.String("records", "", "JSON records for discovery")
		holdoutPath := fs.String("holdout", "", "JSON records for holdout")
		seed := fs.Int64("seed", 0, "sampling seed for a reproducible discovery run")
		temperature := fs.Float64("temperature", -1, "sampling temperature; omitted when negative")
		if err := fs.Parse(args[1:]); err != nil {
			return 2
		}
		if *seed != 0 {
			_ = os.Setenv("AGENT_FACTORY_DISCOVERY_SEED", fmt.Sprintf("%d", *seed))
		}
		if *temperature >= 0 {
			_ = os.Setenv("AGENT_FACTORY_DISCOVERY_TEMPERATURE", fmt.Sprintf("%g", *temperature))
		}
		discovery, err := readJSONMaps(*recordsPath)
		if err != nil {
			fmt.Fprintln(stderr, err)
			return 1
		}
		holdout, err := readJSONMaps(*holdoutPath)
		if err != nil {
			fmt.Fprintln(stderr, err)
			return 1
		}
		f, code := openFactory(stderr)
		if f == nil {
			return code
		}
		defer f.Close()
		result, err := f.ConfirmDiscovery(*domainID, discovery, holdout)
		if err != nil {
			fmt.Fprintln(stderr, err)
			return 1
		}
		enc := json.NewEncoder(stdout)
		enc.SetIndent("", "  ")
		_ = enc.Encode(result)
		return 0
	case "fdr-gate":
		fs := flag.NewFlagSet("proveit fdr-gate", flag.ContinueOnError)
		fs.SetOutput(stderr)
		trialsPath := fs.String("trials", "", "JSON array of FDR trials")
		if err := fs.Parse(args[1:]); err != nil {
			return 2
		}
		raw, err := os.ReadFile(*trialsPath)
		if err != nil {
			fmt.Fprintln(stderr, err)
			return 1
		}
		var trials []engine.FDRTrial
		if err := json.Unmarshal(raw, &trials); err != nil {
			fmt.Fprintln(stderr, err)
			return 1
		}
		report := engine.EvaluateFDRGate(trials, nil, engine.ProveItMinNullTrials, engine.ProveItFDRMax, engine.ProveItMinPlantedRecall)
		enc := json.NewEncoder(stdout)
		enc.SetIndent("", "  ")
		_ = enc.Encode(report)
		if !report.Passed {
			return 1
		}
		return 0
	case "holdouts":
		_ = json.NewEncoder(stdout).Encode(map[string]any{"holdouts": engine.HoldoutManifest()})
		return 0
	case "release-gate":
		fs := flag.NewFlagSet("proveit release-gate", flag.ContinueOnError)
		fs.SetOutput(stderr)
		input := fs.String("input", "", "JSON release-gate request")
		if err := fs.Parse(args[1:]); err != nil {
			return 2
		}
		if strings.TrimSpace(*input) == "" {
			fmt.Fprintln(stderr, "usage: agent-factory proveit release-gate --input FILE")
			return 2
		}
		raw, err := os.ReadFile(*input)
		if err != nil {
			fmt.Fprintln(stderr, err)
			return 1
		}
		var in struct {
			ReleaseID      string            `json:"release_id"`
			ConfigHash     string            `json:"config_hash"`
			HoldoutResults map[string]any    `json:"holdout_results"`
			Trials         []engine.FDRTrial `json:"trials"`
			RetiredSeeds   []int             `json:"retired_seeds"`
			ReleaseSeed    int               `json:"release_seed"`
		}
		if err := json.Unmarshal(raw, &in); err != nil {
			fmt.Fprintln(stderr, err)
			return 1
		}
		f, code := openFactory(stderr)
		if f == nil {
			return code
		}
		defer f.Close()
		report, err := f.EvaluateReleaseGate(in.ReleaseID, in.ConfigHash, in.HoldoutResults, in.Trials, in.RetiredSeeds, in.ReleaseSeed)
		if err != nil {
			fmt.Fprintln(stderr, err)
			return 1
		}
		enc := json.NewEncoder(stdout)
		enc.SetIndent("", "  ")
		_ = enc.Encode(report)
		if passed, _ := report["passed"].(bool); !passed {
			return 1
		}
		return 0
	case "scorecard":
		fs := flag.NewFlagSet("proveit scorecard", flag.ContinueOnError)
		fs.SetOutput(stderr)
		input := fs.String("input", "", "recorded results JSON")
		outDir := fs.String("out", "", "output directory")
		version := fs.String("version", engine.ProveItScorecardVersion, "release version")
		commit := fs.String("commit", "", "evaluated commit")
		verify := fs.Bool("verify", false, "verify a published scorecard directory")
		dir := fs.String("dir", "", "published scorecard directory")
		if err := fs.Parse(args[1:]); err != nil {
			return 2
		}
		if *verify {
			target := *dir
			if target == "" {
				target = *outDir
			}
			errsFound := engine.VerifyProveItScorecard(target, *commit, true)
			if len(errsFound) > 0 {
				for _, item := range errsFound {
					fmt.Fprintln(stderr, item)
				}
				return 1
			}
			_ = json.NewEncoder(stdout).Encode(map[string]any{"ok": true})
			return 0
		}
		if strings.TrimSpace(*input) == "" {
			card, err := engine.LoadProveItScorecard(*version)
			if err != nil {
				fmt.Fprintln(stderr, err)
				return 1
			}
			enc := json.NewEncoder(stdout)
			enc.SetIndent("", "  ")
			_ = enc.Encode(card)
			return 0
		}
		raw, err := os.ReadFile(*input)
		if err != nil {
			fmt.Fprintln(stderr, err)
			return 1
		}
		var recorded map[string]any
		if err := json.Unmarshal(raw, &recorded); err != nil {
			fmt.Fprintln(stderr, err)
			return 1
		}
		f, code := openFactory(stderr)
		if f == nil {
			return code
		}
		defer f.Close()
		report, err := f.GenerateProveItScorecard(recorded, *version, *commit, *outDir)
		if err != nil {
			fmt.Fprintln(stderr, err)
			return 1
		}
		enc := json.NewEncoder(stdout)
		enc.SetIndent("", "  ")
		_ = enc.Encode(report)
		return 0
	default:
		fmt.Fprintf(stderr, "unknown proveit command %s\n", args[0])
		return 2
	}
}

func runReport(args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 || isHelp(args[0]) {
		fmt.Fprintln(stderr, "usage: agent-factory report finding|scorecard|run [--input FILE] [--id ID] [--version VERSION] [--out FILE]")
		return 2
	}
	kind := args[0]
	fs := flag.NewFlagSet("report "+kind, flag.ContinueOnError)
	fs.SetOutput(stderr)
	input := fs.String("input", "", "structured JSON report data")
	id := fs.String("id", "", "stored finding, pattern, evaluation, or investigation id")
	version := fs.String("version", "latest", "published scorecard version")
	outPath := fs.String("out", "", "write HTML to this file instead of stdout")
	if err := fs.Parse(args[1:]); err != nil {
		return 2
	}
	html, err := renderCLIReport(kind, *input, *id, *version, stderr)
	if err != nil {
		fmt.Fprintln(stderr, err)
		return 1
	}
	if strings.TrimSpace(*outPath) != "" {
		if err := os.WriteFile(*outPath, []byte(html), 0o644); err != nil {
			fmt.Fprintln(stderr, err)
			return 1
		}
		return 0
	}
	_, _ = io.WriteString(stdout, html)
	return 0
}

func renderCLIReport(kind, input, id, version string, stderr io.Writer) (string, error) {
	if strings.TrimSpace(input) != "" {
		raw, err := os.ReadFile(input)
		if err != nil {
			return "", err
		}
		return reports.RenderJSON(kind, raw)
	}
	switch kind {
	case "scorecard", "scorecards":
		card, err := engine.LoadProveItScorecard(version)
		if err != nil {
			return "", err
		}
		raw, err := json.Marshal(card)
		if err != nil {
			return "", err
		}
		return reports.RenderJSON(reports.KindScorecard, raw)
	case "finding", "findings", "pattern", "patterns", "run", "runs", "eval", "evaluation", "investigation":
		if strings.TrimSpace(id) == "" {
			return "", fmt.Errorf("--input FILE or --id ID is required")
		}
		f, code := openFactory(stderr)
		if f == nil {
			return "", fmt.Errorf("open factory: exit %d", code)
		}
		defer f.Close()
		switch kind {
		case "finding", "findings", "pattern", "patterns":
			view, err := f.GetPatternReview(id)
			if err != nil {
				return "", err
			}
			raw, err := json.Marshal(view)
			if err != nil {
				return "", err
			}
			return reports.RenderJSON(reports.KindFinding, raw)
		case "investigation":
			run, err := f.GetInvestigation(id)
			if err != nil {
				return "", err
			}
			raw, err := json.Marshal(run)
			if err != nil {
				return "", err
			}
			return reports.RenderJSON(reports.KindRun, raw)
		default:
			run, err := f.GetEvalRun(id)
			if err != nil {
				return "", err
			}
			raw, err := json.Marshal(run)
			if err != nil {
				return "", err
			}
			return reports.RenderJSON(reports.KindRun, raw)
		}
	default:
		return "", fmt.Errorf("unknown report kind %s", kind)
	}
}

func readJSONMaps(path string) ([]map[string]any, error) {
	if strings.TrimSpace(path) == "" {
		return nil, nil
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var rows []map[string]any
	if err := json.Unmarshal(raw, &rows); err != nil {
		return nil, err
	}
	return rows, nil
}

func runGenerality(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("generality", flag.ContinueOnError)
	fs.SetOutput(stderr)
	root := fs.String("root", filepath.Join("benchmarks", "phase13", "domains"), "domain pack root")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	_ = os.MkdirAll(filepath.Dir(dbPath()), 0o755)
	f, code := openFactory(stderr)
	if f == nil {
		return code
	}
	defer f.Close()
	report, err := f.RunGeneralityEval(engine.GeneralityRequest{Root: *root})
	if err != nil {
		fmt.Fprintln(stderr, err)
		return 1
	}
	enc := json.NewEncoder(stdout)
	enc.SetIndent("", "  ")
	_ = enc.Encode(report)
	return 0
}

func runLearningCurve(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("learning-curve", flag.ContinueOnError)
	fs.SetOutput(stderr)
	dataset := fs.String("dataset", "retail-inventory", "retail-inventory or energy-gefcom")
	scenario := fs.String("scenario", "stable", "stable, regime, fade, seasonal, or noise")
	months := fs.Int("months", 6, "simulated months")
	seed := fs.Int64("seed", 13, "deterministic seed")
	resume := fs.String("resume", "", "resume an interrupted run")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	_ = os.MkdirAll(filepath.Dir(dbPath()), 0o755)
	f, code := openFactory(stderr)
	if f == nil {
		return code
	}
	defer f.Close()
	report, err := f.RunLearningCurveReplay(engine.LearningCurveRequest{
		Dataset: *dataset, Scenario: *scenario, Months: *months, Seed: *seed, ResumeID: *resume,
	})
	if err != nil {
		fmt.Fprintln(stderr, err)
		return 1
	}
	enc := json.NewEncoder(stdout)
	enc.SetIndent("", "  ")
	_ = enc.Encode(report)
	return 0
}

func runTriage(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("triage", flag.ContinueOnError)
	fs.SetOutput(stderr)
	domainID := fs.String("domain", "", "domain id")
	itemsPath := fs.String("items", "", "JSON array of items")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if *domainID == "" || *itemsPath == "" {
		fmt.Fprintln(stderr, "usage: agent-factory triage --domain ID --items FILE")
		return 2
	}
	raw, err := os.ReadFile(*itemsPath)
	if err != nil {
		fmt.Fprintln(stderr, err)
		return 1
	}
	var items []map[string]any
	if err := json.Unmarshal(raw, &items); err != nil {
		fmt.Fprintln(stderr, err)
		return 1
	}
	f, code := openFactory(stderr)
	if f == nil {
		return code
	}
	defer f.Close()
	run, err := f.RunTriage(engine.TriageRequest{DomainID: *domainID, Items: items})
	if err != nil {
		fmt.Fprintln(stderr, err)
		return 1
	}
	enc := json.NewEncoder(stdout)
	enc.SetIndent("", "  ")
	_ = enc.Encode(run)
	return 0
}

func runIntakeConfirm(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("intake-confirm", flag.ContinueOnError)
	fs.SetOutput(stderr)
	id := fs.String("id", "", "intake id")
	restatement := fs.String("restatement", "", "corrected restatement")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if *id == "" {
		fmt.Fprintln(stderr, "usage: agent-factory intake-confirm --id ID [--restatement TEXT]")
		return 2
	}
	f, code := openFactory(stderr)
	if f == nil {
		return code
	}
	defer f.Close()
	rec, err := f.ConfirmIntake(*id, engine.IntakeConfirmInput{ActorID: "owner-1", Restatement: *restatement})
	if err != nil {
		fmt.Fprintln(stderr, err)
		return 1
	}
	enc := json.NewEncoder(stdout)
	enc.SetIndent("", "  ")
	_ = enc.Encode(rec)
	return 0
}

func runReplication(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("replication", flag.ContinueOnError)
	fs.SetOutput(stderr)
	id := fs.String("id", "", "replication gate id")
	kind := fs.String("subject-kind", "", "lesson, pattern, or finding")
	subject := fs.String("subject-id", "", "candidate id")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	f, code := openFactory(stderr)
	if f == nil {
		return code
	}
	defer f.Close()
	enc := json.NewEncoder(stdout)
	enc.SetIndent("", "  ")
	if strings.TrimSpace(*id) != "" {
		got, err := f.GetReplicationGate(*id)
		if err != nil {
			fmt.Fprintln(stderr, err)
			return 1
		}
		_ = enc.Encode(got)
		return 0
	}
	rows, err := f.ListReplicationGates(*kind, *subject)
	if err != nil {
		fmt.Fprintln(stderr, err)
		return 1
	}
	_ = enc.Encode(rows)
	return 0
}

func runEvaluatorLock(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("evaluator-lock", flag.ContinueOnError)
	fs.SetOutput(stderr)
	id := fs.String("id", "", "evaluator lock id")
	kind := fs.String("run-kind", "", "eval, release, or scorecard")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	f, code := openFactory(stderr)
	if f == nil {
		return code
	}
	defer f.Close()
	enc := json.NewEncoder(stdout)
	enc.SetIndent("", "  ")
	if strings.TrimSpace(*id) != "" {
		got, err := f.GetEvaluatorLock(*id)
		if err != nil {
			fmt.Fprintln(stderr, err)
			return 1
		}
		_ = enc.Encode(got)
		return 0
	}
	rows, err := f.ListEvaluatorLocks(*kind)
	if err != nil {
		fmt.Fprintln(stderr, err)
		return 1
	}
	_ = enc.Encode(rows)
	return 0
}
