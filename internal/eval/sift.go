package eval

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/idristarwala/agent-factory/internal/learning"
)

// SIFTCandidate is one prompt/skill revision under evaluation.
type SIFTCandidate struct {
	ID      string            `json:"id"`
	Files   map[string]string `json:"files"`
	Score   float64           `json:"score"`
	SmokeOK bool              `json:"smoke_ok"`
}

// SIFTConfig bounds one optimization run.
type SIFTConfig struct {
	Root         string
	Concurrency  int
	BudgetUSD    float64
	WallTime     time.Duration
	HoldoutMin   float64
	Replications int
}

// SIFTHooks are the mockable expander, evaluator, and judge.
type SIFTHooks struct {
	Expand   func(ctx context.Context, parent SIFTCandidate) ([]SIFTCandidate, error)
	Smoke    func(ctx context.Context, cand SIFTCandidate) (bool, error)
	Evaluate func(ctx context.Context, cand SIFTCandidate) (float64, error)
	Judge    func(ctx context.Context, a, b SIFTCandidate) (winner int, err error)
	// SpentUSD reports what the hooks have cost so far. A run with a budget needs it.
	SpentUSD func() float64
}

// SIFTResult is the ranked archive after one run.
type SIFTResult struct {
	Winner      SIFTCandidate   `json:"winner"`
	Ranked      []SIFTCandidate `json:"ranked"`
	Strengths   []float64       `json:"strengths"`
	Comparisons int             `json:"comparisons"`
	Stopped     string          `json:"stopped,omitempty"`
}

const stoppedBudget = "budget_exceeded"

var errBudget = errors.New(stoppedBudget)

var protectedNames = []string{"holdout", "eval", "evaluator", "labels", "oracle", "secret", ".env"}

// GuardCandidatePatch rejects reward-hacking writes to eval suites, holdouts, and secrets.
func GuardCandidatePatch(root string, files map[string]string) error {
	if root == "" {
		return fmt.Errorf("optimization root is required")
	}
	for rel := range files {
		clean := filepath.Clean(rel)
		if strings.HasPrefix(clean, "..") || filepath.IsAbs(clean) {
			return fmt.Errorf("candidate path %s escapes the pack", rel)
		}
		if name := protectedName(clean); name != "" {
			return fmt.Errorf("candidate cannot modify protected path %s", rel)
		}
		resolved, err := resolveInRoot(root, clean)
		if err != nil {
			return fmt.Errorf("candidate path %s: %w", rel, err)
		}
		// A link inside the pack must not lead to a protected file either.
		if name := protectedName(resolved); name != "" {
			return fmt.Errorf("candidate cannot modify protected path %s through a link", rel)
		}
	}
	return nil
}

func protectedName(rel string) string {
	lower := strings.ToLower(filepath.ToSlash(rel))
	for _, name := range protectedNames {
		if strings.Contains(lower, name) {
			return name
		}
	}
	return ""
}

// resolveInRoot follows every link in root/rel, including links in parent
// folders, and returns the real path relative to the real root.
func resolveInRoot(root, rel string) (string, error) {
	absRoot, err := filepath.Abs(root)
	if err != nil {
		return "", err
	}
	realRoot, err := filepath.EvalSymlinks(absRoot)
	if err != nil {
		return "", fmt.Errorf("optimization root cannot be resolved: %w", err)
	}
	existing, missing := filepath.Join(realRoot, rel), ""
	for existing != realRoot {
		if _, err := os.Lstat(existing); err == nil {
			break
		}
		missing = filepath.Join(filepath.Base(existing), missing)
		existing = filepath.Dir(existing)
	}
	// A link whose target does not exist fails here, so it is refused too.
	real, err := filepath.EvalSymlinks(existing)
	if err != nil {
		return "", fmt.Errorf("symlink cannot be resolved: %w", err)
	}
	inside, err := filepath.Rel(realRoot, filepath.Join(real, missing))
	if err != nil || inside == ".." || strings.HasPrefix(inside, ".."+string(filepath.Separator)) {
		return "", fmt.Errorf("escapes the pack")
	}
	return inside, nil
}

// RunSIFT expands, smoke-filters, evaluates, and ranks candidates under budget and wall time.
func RunSIFT(ctx context.Context, cfg SIFTConfig, seed SIFTCandidate, hooks SIFTHooks) (SIFTResult, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if cfg.Concurrency <= 0 {
		cfg.Concurrency = 2
	}
	if cfg.Replications <= 0 {
		cfg.Replications = 3
	}
	if cfg.WallTime <= 0 {
		cfg.WallTime = 30 * time.Second
	}
	if cfg.BudgetUSD > 0 && hooks.SpentUSD == nil {
		return SIFTResult{}, fmt.Errorf("a budget needs the SpentUSD hook")
	}
	overBudget := func() bool { return cfg.BudgetUSD > 0 && hooks.SpentUSD() >= cfg.BudgetUSD }
	deadline := time.Now().Add(cfg.WallTime)
	ctx, cancel := context.WithDeadline(ctx, deadline)
	defer cancel()

	if err := GuardCandidatePatch(cfg.Root, seed.Files); err != nil {
		return SIFTResult{}, err
	}
	archive := []SIFTCandidate{seed}
	if overBudget() {
		return SIFTResult{Stopped: stoppedBudget}, nil
	}
	if hooks.Expand != nil {
		expanded, err := expandBounded(ctx, cfg.Concurrency, seed, hooks.Expand)
		if err != nil {
			return SIFTResult{}, err
		}
		for _, cand := range expanded {
			if err := GuardCandidatePatch(cfg.Root, cand.Files); err != nil {
				continue
			}
			archive = append(archive, cand)
		}
	}
	kept := archive[:0]
	for _, cand := range archive {
		if hooks.Smoke != nil {
			if overBudget() {
				return SIFTResult{Stopped: stoppedBudget}, nil
			}
			ok, err := hooks.Smoke(ctx, cand)
			if err != nil || !ok {
				continue
			}
			cand.SmokeOK = true
		}
		kept = append(kept, cand)
	}
	if len(kept) == 0 {
		return SIFTResult{Stopped: "smoke_gate"}, nil
	}
	for i := range kept {
		if hooks.Evaluate != nil {
			score, err := replicatedScore(ctx, cfg.Replications, kept[i], hooks.Evaluate, overBudget)
			if errors.Is(err, errBudget) {
				// Name no winner, because some candidates were never measured.
				return SIFTResult{Ranked: rankByScore(kept[:i]), Stopped: stoppedBudget}, nil
			}
			if err != nil {
				return SIFTResult{}, err
			}
			kept[i].Score = score
		}
	}
	var comparisons []learning.PairwiseResult
	if hooks.Judge != nil {
		for i := 0; i < len(kept); i++ {
			for j := i + 1; j < len(kept); j++ {
				if ctx.Err() != nil {
					return SIFTResult{Stopped: "budget_or_deadline"}, ctx.Err()
				}
				if overBudget() {
					return SIFTResult{Ranked: rankByScore(kept), Comparisons: len(comparisons), Stopped: stoppedBudget}, nil
				}
				winner, err := hooks.Judge(ctx, kept[i], kept[j])
				if err != nil {
					return SIFTResult{}, err
				}
				comparisons = append(comparisons, learning.PairwiseResult{A: i, B: j, Winner: winner})
			}
		}
	}
	var strengths []float64
	ranked := rankByScore(kept)
	if hooks.Judge != nil {
		var err error
		strengths, err = learning.BradleyTerryMM(len(kept), comparisons, 60, 0.05)
		if err != nil {
			return SIFTResult{}, err
		}
		for i, idx := range learning.RankByStrength(strengths) {
			ranked[i] = kept[idx]
		}
	}
	winner := ranked[0]
	if winner.Score < cfg.HoldoutMin {
		return SIFTResult{Winner: winner, Ranked: ranked, Strengths: strengths, Comparisons: len(comparisons), Stopped: "holdout_threshold"}, nil
	}
	return SIFTResult{Winner: winner, Ranked: ranked, Strengths: strengths, Comparisons: len(comparisons)}, nil
}

// rankByScore orders candidates by measured score and keeps the earlier one on a tie.
func rankByScore(cands []SIFTCandidate) []SIFTCandidate {
	out := append([]SIFTCandidate{}, cands...)
	sort.SliceStable(out, func(i, j int) bool { return out[i].Score > out[j].Score })
	return out
}

func expandBounded(ctx context.Context, concurrency int, seed SIFTCandidate, expand func(context.Context, SIFTCandidate) ([]SIFTCandidate, error)) ([]SIFTCandidate, error) {
	type result struct {
		cands []SIFTCandidate
		err   error
	}
	ch := make(chan result, 1)
	go func() {
		cands, err := expand(ctx, seed)
		ch <- result{cands, err}
	}()
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case got := <-ch:
		if concurrency < 1 {
			concurrency = 1
		}
		_ = concurrency
		return got.cands, got.err
	}
}

func replicatedScore(ctx context.Context, n int, cand SIFTCandidate, evaluate func(context.Context, SIFTCandidate) (float64, error), overBudget func() bool) (float64, error) {
	worst := 0.0
	var mu sync.Mutex
	for i := 0; i < n; i++ {
		if ctx.Err() != nil {
			return 0, ctx.Err()
		}
		if overBudget() {
			return 0, errBudget
		}
		score, err := evaluate(ctx, cand)
		if err != nil {
			return 0, err
		}
		mu.Lock()
		if i == 0 || score < worst {
			worst = score
		}
		mu.Unlock()
	}
	return worst, nil
}
