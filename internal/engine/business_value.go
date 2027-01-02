package engine

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/idristarwala/agent-factory/internal/bizvalue"
	"github.com/idristarwala/agent-factory/internal/confine"
	"github.com/idristarwala/agent-factory/internal/domains"
	"github.com/idristarwala/agent-factory/internal/ids"
	"github.com/idristarwala/agent-factory/internal/model"
	"github.com/idristarwala/agent-factory/internal/providers"
	"github.com/idristarwala/agent-factory/internal/publicbench"
)

// BusinessValueInput is the grader-side scoring request. Labels stay here.
type BusinessValueInput struct {
	DatasetID   string                    `json:"dataset_id"`
	Method      string                    `json:"method"`
	Currency    string                    `json:"currency,omitempty"`
	ComputeCost float64                   `json:"compute_cost"`
	SpendCapUSD float64                   `json:"spend_cap_usd,omitempty"`
	AlertCount  int                       `json:"alert_count"`
	Periods     []bizvalue.Period         `json:"periods"`
	Findings    []bizvalue.Finding        `json:"findings"`
	Compare     map[string]bizvalue.Input `json:"compare,omitempty"`
}

func repoRootGuess() string {
	if v := strings.TrimSpace(os.Getenv("AGENT_FACTORY_REPO_ROOT")); v != "" {
		return v
	}
	starts := []string{}
	if wd, err := os.Getwd(); err == nil {
		starts = append(starts, wd)
	}
	if exe, err := os.Executable(); err == nil {
		starts = append(starts, filepath.Dir(exe))
	}
	for _, start := range starts {
		wd := start
		for i := 0; i < 8; i++ {
			if _, err := os.Stat(filepath.Join(wd, "benchmarks/phase13/costs")); err == nil {
				return wd
			}
			parent := filepath.Dir(wd)
			if parent == wd {
				break
			}
			wd = parent
		}
	}
	return "."
}

func (f *Factory) loadRetailCosts(datasetID string) (bizvalue.Assumptions, error) {
	files := bizvalue.RetailCostFiles()
	rel, ok := files[datasetID]
	if !ok {
		return bizvalue.Assumptions{}, f.refuse("BusinessValue", "unknown retail dataset "+datasetID)
	}
	cfg, err := bizvalue.LoadAssumptions(filepath.Join(repoRootGuess(), rel))
	if err != nil {
		return bizvalue.Assumptions{}, f.refuse("BusinessValue", err.Error())
	}
	return cfg, nil
}

// ScoreBusinessValue scores one method, persists the modeled report, and never
// writes labels into an agent-visible path.
func (f *Factory) ScoreBusinessValue(actorID string, in BusinessValueInput) (model.BusinessValueRun, error) {
	if err := bizvalue.ValidateManifest(repoRootGuess()); err != nil {
		return model.BusinessValueRun{}, f.refuse("BusinessValue", err.Error())
	}
	if in.SpendCapUSD > 0 {
		guard := NewBudgetGuard(in.SpendCapUSD)
		if !guard.Reserve(in.ComputeCost) {
			return model.BusinessValueRun{}, f.refuse("BusinessValue", "hard budget guard refused the scoring cost")
		}
		guard.Commit(in.ComputeCost, in.ComputeCost)
	}
	cfg, err := f.loadRetailCosts(in.DatasetID)
	if err != nil {
		return model.BusinessValueRun{}, err
	}
	method := in.Method
	if method == "" {
		method = "agent_factory"
	}
	report, err := bizvalue.ScoreReport(bizvalue.Input{
		DatasetID: in.DatasetID, Method: method, Currency: in.Currency, ComputeCost: in.ComputeCost,
		AlertCount: in.AlertCount, Periods: in.Periods, Findings: in.Findings, Costs: cfg,
	})
	if err != nil {
		return model.BusinessValueRun{}, f.refuse("BusinessValue", err.Error())
	}
	refs := map[string]bizvalue.Report{}
	for name, other := range in.Compare {
		other.DatasetID = in.DatasetID
		other.Costs = cfg
		got, err := bizvalue.ScoreReport(other)
		if err != nil {
			return model.BusinessValueRun{}, f.refuse("BusinessValue", err.Error())
		}
		refs[name] = got
	}
	if len(refs) > 0 {
		report = bizvalue.CompareAgainst(report, refs)
	}
	raw, _ := json.Marshal(report)
	var decoded map[string]any
	_ = json.Unmarshal(raw, &decoded)
	rec := model.BusinessValueRun{
		ID: ids.New("bv"), TenantID: f.Store.CurrentTenant(), DatasetID: in.DatasetID, Method: method,
		Currency: cfg.Currency, CostVersion: cfg.Version, Modeled: true,
		Label:  "modeled results, not measured production savings",
		Report: decoded, CSV: bizvalue.CSV([]bizvalue.Report{report}),
		CreatedAt: f.Clock.NowISO(), CreatedBy: actorID,
	}
	if err := f.Store.PutBusinessValueRun(rec); err != nil {
		return rec, err
	}
	return rec, nil
}

// GetBusinessValueRun returns one persisted score.
func (f *Factory) GetBusinessValueRun(id string) (model.BusinessValueRun, error) {
	rec, err := f.Store.GetBusinessValueRun(id)
	if err != nil {
		return model.BusinessValueRun{}, err
	}
	if rec == nil {
		return model.BusinessValueRun{}, f.refuse("BusinessValue", "unknown business-value run")
	}
	return *rec, nil
}

// ListBusinessValueRuns lists persisted scores.
func (f *Factory) ListBusinessValueRuns(datasetID string) ([]model.BusinessValueRun, error) {
	return f.Store.ListBusinessValueRuns(datasetID)
}

// PublicSubmissionInput prepares local upload files. It never auto-submits.
type PublicSubmissionInput struct {
	Benchmark   string                       `json:"benchmark"`
	Dataset     string                       `json:"dataset"`
	Split       string                       `json:"split"`
	License     string                       `json:"license"`
	Synthetic   bool                         `json:"synthetic"`
	Official    bool                         `json:"official"`
	OutDir      string                       `json:"out_dir"`
	Notes       string                       `json:"notes"`
	TSBAD       []publicbench.Point          `json:"tsb_ad,omitempty"`
	M5          []publicbench.SeriesForecast `json:"m5,omitempty"`
	Tau         *publicbench.TauSubmission   `json:"tau,omitempty"`
	SpendCapUSD float64                      `json:"spend_cap_usd,omitempty"`
	ComputeCost float64                      `json:"compute_cost,omitempty"`
	// OutputRoot is set by trusted callers only. OutDir must stay inside it.
	OutputRoot string `json:"-"`
}

// PreparePublicSubmission writes local artifacts and records status=local.
func (f *Factory) PreparePublicSubmission(actorID string, in PublicSubmissionInput) (model.PublicSubmission, error) {
	if in.Official {
		return model.PublicSubmission{}, f.refuse("PublicSubmission", "this tooling records local artifacts only and does not mark an entry official")
	}
	if in.SpendCapUSD > 0 {
		guard := NewBudgetGuard(in.SpendCapUSD)
		if !guard.Reserve(in.ComputeCost) {
			return model.PublicSubmission{}, f.refuse("PublicSubmission", "hard budget guard refused the export cost")
		}
		guard.Commit(in.ComputeCost, in.ComputeCost)
	}
	outDir, err := confinedOutput(in.OutputRoot, "agent-factory-submissions", in.OutDir, ids.New("sub"))
	if err != nil {
		return model.PublicSubmission{}, err
	}
	var metrics map[string]float64
	switch in.Benchmark {
	case "tsb-ad":
		if _, err := publicbench.ExportTSBAD(outDir, in.TSBAD, in.Synthetic); err != nil {
			return model.PublicSubmission{}, f.refuse("PublicSubmission", err.Error())
		}
	case "m5-style", "m5":
		if _, err := publicbench.ExportM5(outDir, in.M5, in.Synthetic); err != nil {
			return model.PublicSubmission{}, f.refuse("PublicSubmission", err.Error())
		}
		in.Benchmark = "m5-style"
	case "tau-bench":
		if in.Tau == nil {
			return model.PublicSubmission{}, f.refuse("PublicSubmission", "tau-bench submission payload is required")
		}
		if _, err := publicbench.ExportTau(outDir, *in.Tau, in.Synthetic); err != nil {
			return model.PublicSubmission{}, f.refuse("PublicSubmission", err.Error())
		}
	default:
		return model.PublicSubmission{}, f.refuse("PublicSubmission", "benchmark must be tsb-ad, m5-style, or tau-bench")
	}
	now := f.Clock.NowISO()
	local := publicbench.LocalRecord(ids.New("pub"), in.Benchmark, in.Dataset, in.Split, in.License, outDir, in.Notes, in.Synthetic)
	rec := model.PublicSubmission{
		ID: local.ID, TenantID: f.Store.CurrentTenant(), Benchmark: local.Benchmark, Dataset: local.Dataset,
		Split: local.Split, License: local.License, Synthetic: local.Synthetic, Official: false,
		Status: publicbench.StatusLocal, ArtifactDir: outDir, Metrics: metrics, Notes: local.Notes,
		AutoSubmitted: false, CreatedAt: now, UpdatedAt: now, CreatedBy: actorID,
	}
	if err := f.Store.PutPublicSubmission(rec); err != nil {
		return rec, err
	}
	return rec, nil
}

// RecordPublicSubmissionStatus updates local/submitted/accepted/published. It never uploads.
func (f *Factory) RecordPublicSubmissionStatus(id, status, link, actorID string) (model.PublicSubmission, error) {
	rec, err := f.Store.GetPublicSubmission(id)
	if err != nil {
		return model.PublicSubmission{}, err
	}
	if rec == nil {
		return model.PublicSubmission{}, f.refuse("PublicSubmission", "unknown submission")
	}
	switch status {
	case publicbench.StatusLocal, publicbench.StatusSubmitted, publicbench.StatusAccepted, publicbench.StatusPublished:
	default:
		return model.PublicSubmission{}, f.refuse("PublicSubmission", "status must be local, submitted, accepted, or published")
	}
	if rec.Synthetic && status != publicbench.StatusLocal {
		return model.PublicSubmission{}, f.refuse("PublicSubmission", "synthetic fixture results cannot be recorded as official submissions")
	}
	rec.Status = status
	rec.StatusLink = link
	rec.Official = status == publicbench.StatusAccepted || status == publicbench.StatusPublished
	rec.AutoSubmitted = false
	rec.UpdatedAt = f.Clock.NowISO()
	rec.CreatedBy = actorID
	if err := f.Store.PutPublicSubmission(*rec); err != nil {
		return *rec, err
	}
	return *rec, nil
}

// ListPublicSubmissions lists recorded submissions.
func (f *Factory) ListPublicSubmissions(benchmark string) ([]model.PublicSubmission, error) {
	return f.Store.ListPublicSubmissions(benchmark)
}

// GetPublicSubmission loads one submission.
func (f *Factory) GetPublicSubmission(id string) (model.PublicSubmission, error) {
	rec, err := f.Store.GetPublicSubmission(id)
	if err != nil {
		return model.PublicSubmission{}, err
	}
	if rec == nil {
		return model.PublicSubmission{}, f.refuse("PublicSubmission", "unknown submission")
	}
	return *rec, nil
}

// RefreshPublicSubmissionStatus re-reads stored statuses for a release sweep.
func (f *Factory) RefreshPublicSubmissionStatus() (map[string]any, error) {
	rows, err := f.Store.ListPublicSubmissions("")
	if err != nil {
		return nil, err
	}
	counts := map[string]int{"local": 0, "submitted": 0, "accepted": 0, "published": 0}
	for _, row := range rows {
		counts[row.Status]++
	}
	return map[string]any{
		"refreshed_at": f.Clock.NowISO(),
		"counts":       counts,
		"items":        rows,
		"auto_submit":  false,
		"note":         "Statuses are recorded locally. This process never uploads to an external leaderboard.",
	}, nil
}

// IntakeChallengePack validates a pack and stores the intake result.
func (f *Factory) IntakeChallengePack(actorID, path string, privateHold bool) (model.ChallengePackRecord, error) {
	pack, err := publicbench.IntakeChallenge(path)
	now := f.Clock.NowISO()
	rec := model.ChallengePackRecord{
		ID: ids.New("chl"), TenantID: f.Store.CurrentTenant(), Name: filepath.Base(path), Path: path,
		PrivateHold: privateHold, CreatedAt: now, UpdatedAt: now, CreatedBy: actorID,
	}
	if err != nil {
		rec.Status = "rejected"
		rec.Reason = err.Error()
		_ = f.Store.PutChallengePack(rec)
		return rec, f.refuse("Challenge", err.Error())
	}
	rec.License = pack.License
	rec.Status = "accepted"
	rec.Files = pack.Files
	if err := f.Store.PutChallengePack(rec); err != nil {
		return rec, err
	}
	return rec, nil
}

// EvaluateChallengePack runs an isolated, secret-free check of an accepted pack.
func (f *Factory) EvaluateChallengePack(id string) (model.ChallengePackRecord, error) {
	rec, err := f.Store.GetChallengePack(id)
	if err != nil {
		return model.ChallengePackRecord{}, err
	}
	if rec == nil {
		return model.ChallengePackRecord{}, f.refuse("Challenge", "unknown challenge pack")
	}
	if rec.Status != "accepted" && rec.Status != "evaluated" {
		return *rec, f.refuse("Challenge", "only accepted packs can be evaluated")
	}
	run, evalErr := f.evaluateChallengeApart(rec.Path)
	if evalErr != nil {
		return *rec, f.refuse("Challenge", evalErr.Error())
	}
	exact := run.Scorecard["exact_match_rate"]
	total := run.Scorecard["total_cases"]
	rec.Status = "evaluated"
	rec.EvalSummary = fmt.Sprintf("evaluated pack %s: exact_match_rate=%v cases=%v score=%v", run.DomainID, exact, total, exact)
	rec.UpdatedAt = f.Clock.NowISO()
	if err := f.Store.PutChallengePack(*rec); err != nil {
		return *rec, err
	}
	return *rec, nil
}

// evaluateChallengeApart scores an untrusted pack in a throwaway factory with its
// own database and the offline provider. The pack is loaded with the limits of
// an HTTP caller and may not name servers or action targets, so nothing it
// declares can reach this factory, its secrets, or the network.
func (f *Factory) evaluateChallengeApart(path string) (model.EvalRun, error) {
	dir, err := os.MkdirTemp("", "af-challenge-*")
	if err != nil {
		return model.EvalRun{}, err
	}
	defer os.RemoveAll(dir)
	pack := filepath.Join(dir, "pack")
	if _, err := publicbench.SnapshotChallenge(path, pack); err != nil {
		return model.EvalRun{}, err
	}
	loaded, err := domains.LoadWith(pack, domains.LoadOptions{FromHTTP: true, AllowRoot: pack})
	if err != nil {
		return model.EvalRun{}, err
	}
	if len(loaded.MCP) > 0 || len(loaded.ActionTargets) > 0 {
		return model.EvalRun{}, fmt.Errorf("challenge packs cannot declare MCP servers or action targets")
	}
	apart, err := Open(filepath.Join(dir, "challenge.db"), providers.NewOffline(), f.Clock)
	if err != nil {
		return model.EvalRun{}, err
	}
	defer apart.Close()
	d, _, err := apart.LoadDomainFromAPIRoot("", pack, nil, pack)
	if err != nil {
		return model.EvalRun{}, err
	}
	return apart.EvaluateLabeledCases(d.ID, "local", filepath.Join(pack, "eval-cases.jsonl"), "offline", nil)
}

// confinedOutput returns the directory a run may write to. A requested directory
// must be inside root, or AGENT_FACTORY_ALLOWED_ROOT, or else the default folder.
func confinedOutput(root, defaultFolder, requested, name string) (string, error) {
	fallback := filepath.Join(os.TempDir(), defaultFolder)
	if strings.TrimSpace(requested) == "" {
		return filepath.Join(fallback, name), nil
	}
	root = first(strings.TrimSpace(root), confine.RootFromEnv())
	if root == "" {
		if err := os.MkdirAll(fallback, 0o755); err != nil {
			return "", err
		}
		root = fallback
	}
	return confine.PathForWrite(root, requested)
}

// ListChallengePacks lists intake records.
func (f *Factory) ListChallengePacks() ([]model.ChallengePackRecord, error) {
	return f.Store.ListChallengePacks()
}

// GetChallengePack loads one pack.
func (f *Factory) GetChallengePack(id string) (model.ChallengePackRecord, error) {
	rec, err := f.Store.GetChallengePack(id)
	if err != nil {
		return model.ChallengePackRecord{}, err
	}
	if rec == nil {
		return model.ChallengePackRecord{}, f.refuse("Challenge", "unknown challenge pack")
	}
	return *rec, nil
}

// ChallengeEvalPlan lists accepted packs for generality and false-discovery sweeps.
func (f *Factory) ChallengeEvalPlan() (map[string]any, error) {
	rows, err := f.Store.ListChallengePacks()
	if err != nil {
		return nil, err
	}
	var accepted []model.ChallengePackRecord
	for _, row := range rows {
		if row.Status == "accepted" || row.Status == "evaluated" {
			accepted = append(accepted, row)
		}
	}
	return map[string]any{
		"accepted":        accepted,
		"generality":      true,
		"false_discovery": true,
		"note":            "Accepted challenge packs join the generality and false-discovery evaluations.",
	}, nil
}
