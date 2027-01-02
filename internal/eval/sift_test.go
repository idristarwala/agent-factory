package eval

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"
)

func TestGuardCandidatePatchRejectsEvalAndTraversal(t *testing.T) {
	root := t.TempDir()
	if err := GuardCandidatePatch(root, map[string]string{"SKILL.md": "ok"}); err != nil {
		t.Fatal(err)
	}
	if err := GuardCandidatePatch(root, map[string]string{"../etc/passwd": "x"}); err == nil {
		t.Fatal("path traversal must fail")
	}
	if err := GuardCandidatePatch(root, map[string]string{"eval/cases.jsonl": "x"}); err == nil {
		t.Fatal("eval suite writes must fail")
	}
	if err := GuardCandidatePatch(root, map[string]string{"holdout/final.json": "x"}); err == nil {
		t.Fatal("holdout writes must fail")
	}
	targets := []string{"/etc/passwd", "../outside.txt"}
	if runtime.GOOS == "windows" {
		targets = append(targets, `C:\Windows\System32\drivers\etc\hosts`, `..\outside.txt`)
	}
	for _, target := range targets {
		link := filepath.Join(root, "skill-link")
		_ = os.Remove(link)
		if err := os.Symlink(target, link); err != nil {
			continue
		}
		if err := GuardCandidatePatch(root, map[string]string{"skill-link": "x"}); err == nil {
			t.Fatalf("escaping symlink to %s must fail", target)
		}
	}
	inside := filepath.Join(root, "SKILL.md")
	if err := os.WriteFile(inside, []byte("ok"), 0o644); err != nil {
		t.Fatal(err)
	}
	safe := filepath.Join(root, "safe-link")
	if err := os.Symlink("SKILL.md", safe); err == nil {
		if err := GuardCandidatePatch(root, map[string]string{"safe-link": "x"}); err != nil {
			t.Fatalf("in-pack symlink should be allowed: %v", err)
		}
	}
}

func TestRunSIFTPromotesOnlyReplicatedHoldoutGain(t *testing.T) {
	root := t.TempDir()
	seed := SIFTCandidate{ID: "seed", Files: map[string]string{"SKILL.md": "base"}, Score: 0.4}
	hooks := SIFTHooks{
		Expand: func(ctx context.Context, parent SIFTCandidate) ([]SIFTCandidate, error) {
			return []SIFTCandidate{
				{ID: "good", Files: map[string]string{"SKILL.md": "better"}},
				{ID: "cheat", Files: map[string]string{"eval/cases.jsonl": "hack"}},
			}, nil
		},
		Smoke: func(ctx context.Context, cand SIFTCandidate) (bool, error) { return true, nil },
		Evaluate: func(ctx context.Context, cand SIFTCandidate) (float64, error) {
			if cand.ID == "good" {
				return 0.9, nil
			}
			return 0.4, nil
		},
		Judge: func(ctx context.Context, a, b SIFTCandidate) (int, error) {
			if a.Score >= b.Score {
				return 0, nil
			}
			return 1, nil
		},
	}
	got, err := RunSIFT(context.Background(), SIFTConfig{Root: root, HoldoutMin: 0.8, Replications: 3, WallTime: 5 * time.Second}, seed, hooks)
	if err != nil {
		t.Fatal(err)
	}
	if got.Winner.ID != "good" {
		t.Fatalf("winner %#v", got.Winner)
	}
	for _, cand := range got.Ranked {
		if cand.ID == "cheat" {
			t.Fatal("reward-hacking candidate entered the archive")
		}
	}
}

func TestRunSIFTRanksByScoreWithoutJudge(t *testing.T) {
	hooks := siftHooks(func(id string) float64 { return map[string]float64{"seed": 0.4, "good": 0.9, "other": 0.6}[id] })
	got, err := RunSIFT(context.Background(), SIFTConfig{Root: t.TempDir()}, SIFTCandidate{ID: "seed"}, hooks)
	if err != nil {
		t.Fatal(err)
	}
	if got.Winner.ID != "good" || got.Ranked[1].ID != "other" || got.Ranked[2].ID != "seed" {
		t.Fatalf("ranked %#v", got.Ranked)
	}
}

func TestRunSIFTStopsAtItsBudget(t *testing.T) {
	spent := 0.0
	hooks := siftHooks(func(string) float64 { spent++; return 0.9 })
	cfg := SIFTConfig{Root: t.TempDir(), BudgetUSD: 4, Replications: 3}
	if _, err := RunSIFT(context.Background(), cfg, SIFTCandidate{ID: "seed"}, hooks); err == nil {
		t.Fatal("a budget without a cost hook must be refused")
	}
	hooks.SpentUSD = func() float64 { return spent }
	got, err := RunSIFT(context.Background(), cfg, SIFTCandidate{ID: "seed"}, hooks)
	if err != nil {
		t.Fatal(err)
	}
	if spent != 4 || got.Stopped != "budget_exceeded" || got.Winner.ID != "" || len(got.Ranked) != 1 {
		t.Fatalf("spent %v, result %#v", spent, got)
	}
}

func siftHooks(score func(id string) float64) SIFTHooks {
	return SIFTHooks{
		Expand: func(context.Context, SIFTCandidate) ([]SIFTCandidate, error) {
			return []SIFTCandidate{{ID: "good"}, {ID: "other"}}, nil
		},
		Evaluate: func(_ context.Context, cand SIFTCandidate) (float64, error) { return score(cand.ID), nil },
	}
}

func TestGuardCandidatePatchFollowsParentLinks(t *testing.T) {
	root, outside := t.TempDir(), t.TempDir()
	for _, dir := range []string{"skills", "holdout"} {
		if err := os.Mkdir(filepath.Join(root, dir), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	for name, target := range map[string]string{"away": outside, "near": "skills", "hidden": "holdout"} {
		if err := os.Symlink(target, filepath.Join(root, name)); err != nil {
			t.Skip("symlinks are not available")
		}
	}
	for path, ok := range map[string]bool{"near/new/SKILL.md": true, "away/SKILL.md": false, "away/new/SKILL.md": false, "hidden/rows.json": false} {
		if err := GuardCandidatePatch(root, map[string]string{path: "x"}); (err == nil) != ok {
			t.Errorf("%s: %v", path, err)
		}
	}
}
