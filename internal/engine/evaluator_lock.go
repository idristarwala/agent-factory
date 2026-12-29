package engine

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/idristarwala/agent-factory/internal/evaluator"
	"github.com/idristarwala/agent-factory/internal/ids"
	"github.com/idristarwala/agent-factory/internal/model"
)

func (f *Factory) evaluatorPaths(d model.Domain, extra []string) []string {
	paths := append([]string{}, extra...)
	if d.DomainDir != "" {
		for _, name := range []string{"domain.yaml", "domain.yml", "domain.json", "checks.yaml", "scoring.json", "thresholds.json"} {
			candidate := filepath.Join(d.DomainDir, name)
			if _, err := os.Stat(candidate); err == nil {
				paths = append(paths, candidate)
			}
		}
		for _, dir := range []string{"checks", "graders", "scoring", "holdout", "heldout"} {
			root := filepath.Join(d.DomainDir, dir)
			_ = filepath.Walk(root, func(path string, info os.FileInfo, err error) error {
				if err != nil || info == nil || info.IsDir() {
					return nil
				}
				paths = append(paths, path)
				return nil
			})
		}
	}
	if d.DoneCriteria != nil {
		for _, check := range d.DoneCriteria.Checks {
			if check.Path != "" {
				paths = append(paths, check.Path)
			}
			if check.Test != "" && (strings.Contains(check.Test, "/") || strings.Contains(check.Test, "\\") || strings.HasSuffix(check.Test, ".py")) {
				paths = append(paths, check.Test)
			}
		}
	}
	root := repoRootGuess()
	for _, rel := range []string{
		filepath.Join("benchmarks", "proveit", "holdouts.json"),
		filepath.Join("benchmarks", "phase13", "datasets.json"),
	} {
		candidate := filepath.Join(root, rel)
		if _, err := os.Stat(candidate); err == nil {
			paths = append(paths, candidate)
		}
	}
	return paths
}

func scoringDigest(d model.Domain) string {
	if d.Scoring == nil {
		return evaluator.HashBytes([]byte("scoring:none"))
	}
	raw, _ := json.Marshal(d.Scoring)
	return evaluator.HashBytes(raw)
}

// LockEvaluator hashes scoring rules and check files at run start.
func (f *Factory) LockEvaluator(runKind, runID, domainID string, extra []string) (model.EvaluatorLock, error) {
	d := model.Domain{ID: domainID}
	if domainID != "" {
		if got, err := f.getDomain(domainID); err == nil {
			d = got
		}
	}
	manifest, err := evaluator.BuildManifest(f.evaluatorPaths(d, extra))
	if err != nil {
		return model.EvaluatorLock{}, err
	}
	files := append([]model.EvaluatorFile{}, manifest.Files...)
	files = append(files, model.EvaluatorFile{Path: "scoring.json", SHA256: scoringDigest(d)})
	if d.DoneCriteria != nil && d.DoneCriteria.Hash != "" {
		files = append(files, model.EvaluatorFile{Path: "done_criteria.hash", SHA256: d.DoneCriteria.Hash})
	}
	raw, _ := json.Marshal(files)
	lock := model.EvaluatorLock{
		ID: ids.New("elock"), TenantID: f.Store.CurrentTenant(), RunKind: runKind, RunID: runID,
		DomainID: domainID, Hash: evaluator.HashBytes(raw), Files: files, Status: "locked",
		CreatedAt: f.Clock.NowISO(),
	}
	if err := f.Store.PutEvaluatorLock(lock); err != nil {
		return lock, err
	}
	f.event("evaluator_locked", map[string]any{"id": lock.ID, "run_kind": runKind, "run_id": runID, "hash": lock.Hash, "files": len(lock.Files)})
	return lock, nil
}

// VerifyEvaluatorLock recomputes the manifest and fails closed on tamper.
func (f *Factory) VerifyEvaluatorLock(runKind, runID, domainID string, extra []string) (model.EvaluatorLock, error) {
	lock, err := f.Store.GetEvaluatorLockByRun(runKind, runID)
	if err != nil {
		return model.EvaluatorLock{}, err
	}
	if lock == nil {
		created, lockErr := f.LockEvaluator(runKind, runID, domainID, extra)
		if lockErr != nil {
			return created, lockErr
		}
		lock = &created
	}
	d := model.Domain{ID: domainID}
	if domainID != "" {
		if got, getErr := f.getDomain(domainID); getErr == nil {
			d = got
		}
	}
	manifest, err := evaluator.BuildManifest(f.evaluatorPaths(d, extra))
	if err != nil {
		return *lock, err
	}
	files := append([]model.EvaluatorFile{}, manifest.Files...)
	files = append(files, model.EvaluatorFile{Path: "scoring.json", SHA256: scoringDigest(d)})
	if d.DoneCriteria != nil && d.DoneCriteria.Hash != "" {
		files = append(files, model.EvaluatorFile{Path: "done_criteria.hash", SHA256: d.DoneCriteria.Hash})
	}
	raw, _ := json.Marshal(files)
	current := evaluator.Manifest{Hash: evaluator.HashBytes(raw), Files: files}
	before := evaluator.Manifest{Hash: lock.Hash, Files: lock.Files}
	changed := evaluator.Diff(before, current)
	lock.CheckedAt = f.Clock.NowISO()
	if len(changed) > 0 || current.Hash != lock.Hash {
		if len(changed) == 0 {
			changed = []string{"manifest"}
		}
		lock.Status = evaluator.Tampered
		lock.Changed = changed
		_ = f.Store.PutEvaluatorLock(*lock)
		f.event("evaluator_tampered", map[string]any{"id": lock.ID, "run_kind": runKind, "run_id": runID, "changed": changed, "hash": lock.Hash})
		return *lock, fmt.Errorf("%s: %s", evaluator.Tampered, strings.Join(changed, ", "))
	}
	lock.Status = "verified"
	_ = f.Store.PutEvaluatorLock(*lock)
	return *lock, nil
}

// GetEvaluatorLock loads one stored lock.
func (f *Factory) GetEvaluatorLock(id string) (model.EvaluatorLock, error) {
	got, err := f.Store.GetEvaluatorLock(id)
	if err != nil {
		return model.EvaluatorLock{}, err
	}
	if got == nil {
		return model.EvaluatorLock{}, f.refuse("EvaluatorLock", "unknown evaluator lock")
	}
	return *got, nil
}

// ListEvaluatorLocks lists stored locks.
func (f *Factory) ListEvaluatorLocks(runKind string) ([]model.EvaluatorLock, error) {
	return f.Store.ListEvaluatorLocks(runKind)
}

func (f *Factory) refuseProtectedWrite(args map[string]any) error {
	for _, key := range []string{"path", "file", "filename", "target", "dest", "destination", "uri", "old_path", "new_path"} {
		raw, ok := args[key]
		if !ok {
			continue
		}
		path := strings.TrimSpace(fmt.Sprint(raw))
		if path == "" || path == "<nil>" {
			continue
		}
		if evaluator.ProtectedPath(path) {
			return fmt.Errorf("agent tools cannot write evaluator path %s", path)
		}
	}
	return nil
}
