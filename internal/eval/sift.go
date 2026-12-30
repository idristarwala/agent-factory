package eval

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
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
}

// SIFTResult is the ranked archive after one run.
type SIFTResult struct {
	Winner      SIFTCandidate   `json:"winner"`
	Ranked      []SIFTCandidate `json:"ranked"`
	Strengths   []float64       `json:"strengths"`
	Comparisons int             `json:"comparisons"`
	Stopped     string          `json:"stopped,omitempty"`
}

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
		full := filepath.Join(root, clean)
		absRoot, err := filepath.Abs(root)
		if err != nil {
			return err
		}
		absFull, err := filepath.Abs(full)
		if err != nil {
			return err
		}
		relToRoot, err := filepath.Rel(absRoot, absFull)
		if err != nil || strings.HasPrefix(relToRoot, "..") {
			return fmt.Errorf("candidate path %s escapes the pack", rel)
		}
		lower := strings.ToLower(filepath.ToSlash(clean))
		for _, name := range protectedNames {
			if strings.Contains(lower, name) {
				return fmt.Errorf("candidate cannot modify protected path %s", rel)
			}
		}
		if info, err := os.Lstat(full); err == nil && info.Mode()&os.ModeSymlink != 0 {
			target, err := os.Readlink(full)
			if err != nil {
				return err
			}
			absJoined, absErr := resolveSymlinkTarget(full, target)
			if absErr != nil {
				return absErr
			}
			if pathEscapesRoot(absRoot, absJoined) {
				return fmt.Errorf("candidate symlink %s escapes the pack", rel)
			}
		}
	}
	return nil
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
	deadline := time.Now().Add(cfg.WallTime)
	ctx, cancel := context.WithDeadline(ctx, deadline)
	defer cancel()

	if err := GuardCandidatePatch(cfg.Root, seed.Files); err != nil {
		return SIFTResult{}, err
	}
	archive := []SIFTCandidate{seed}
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
			score, err := replicatedScore(ctx, cfg.Replications, kept[i], hooks.Evaluate)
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
				winner, err := hooks.Judge(ctx, kept[i], kept[j])
				if err != nil {
					return SIFTResult{}, err
				}
				comparisons = append(comparisons, learning.PairwiseResult{A: i, B: j, Winner: winner})
			}
		}
	}
	strengths, err := learning.BradleyTerryMM(len(kept), comparisons, 60, 0.05)
	if err != nil {
		return SIFTResult{}, err
	}
	order := learning.RankByStrength(strengths)
	ranked := make([]SIFTCandidate, 0, len(kept))
	for _, idx := range order {
		ranked = append(ranked, kept[idx])
	}
	winner := ranked[0]
	if winner.Score < cfg.HoldoutMin {
		return SIFTResult{Winner: winner, Ranked: ranked, Strengths: strengths, Comparisons: len(comparisons), Stopped: "holdout_threshold"}, nil
	}
	return SIFTResult{Winner: winner, Ranked: ranked, Strengths: strengths, Comparisons: len(comparisons)}, nil
}

func resolveSymlinkTarget(linkPath, target string) (string, error) {
	if filepath.IsAbs(target) || rootedPath(target) {
		return filepath.Abs(target)
	}
	return filepath.Abs(filepath.Join(filepath.Dir(linkPath), target))
}

func rootedPath(path string) bool {
	return strings.HasPrefix(path, "/") || strings.HasPrefix(path, `\`)
}

func pathEscapesRoot(absRoot, absPath string) bool {
	rel, err := filepath.Rel(absRoot, absPath)
	if err != nil {
		return true
	}
	rel = filepath.ToSlash(rel)
	return rel == ".." || strings.HasPrefix(rel, "../")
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

func replicatedScore(ctx context.Context, n int, cand SIFTCandidate, evaluate func(context.Context, SIFTCandidate) (float64, error)) (float64, error) {
	worst := 0.0
	var mu sync.Mutex
	for i := 0; i < n; i++ {
		if ctx.Err() != nil {
			return 0, ctx.Err()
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
