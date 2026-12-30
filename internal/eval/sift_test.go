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
