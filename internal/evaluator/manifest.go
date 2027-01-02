// Package evaluator hash-locks scoring rules and check files.
package evaluator

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	pathpkg "path"
	"path/filepath"
	"sort"
	"strings"

	"github.com/idristarwala/agent-factory/internal/model"
)

const Tampered = "evaluator_tampered"

// NormalizePath converts separators to slash and cleans the path.
func NormalizePath(path string) string {
	if path == "" {
		return ""
	}
	return pathpkg.Clean(strings.ReplaceAll(path, "\\", "/"))
}

// NormalizeBytes converts CRLF to LF so hashes match across platforms.
func NormalizeBytes(raw []byte) []byte {
	return []byte(strings.ReplaceAll(string(raw), "\r\n", "\n"))
}

// HashBytes is SHA-256 of normalized content.
func HashBytes(raw []byte) string {
	sum := sha256.Sum256(NormalizeBytes(raw))
	return hex.EncodeToString(sum[:])
}

// HashFile reads and hashes one evaluator file.
func HashFile(path string) (string, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return "", err
	}
	return HashBytes(raw), nil
}

// Manifest is a deterministic SHA-256 over sorted normalized paths and contents.
type Manifest struct {
	Hash  string                `json:"hash"`
	Files []model.EvaluatorFile `json:"files"`
}

// BuildManifest hashes the given files. Missing files are recorded as empty hashes
// so a later deletion is detectable.
func BuildManifest(paths []string) (Manifest, error) {
	uniq := map[string]string{}
	for _, path := range paths {
		if strings.TrimSpace(path) == "" {
			continue
		}
		norm := NormalizePath(path)
		uniq[norm] = path
	}
	keys := make([]string, 0, len(uniq))
	for key := range uniq {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	files := make([]model.EvaluatorFile, 0, len(keys))
	for _, key := range keys {
		hash, err := HashFile(uniq[key])
		if err != nil {
			if os.IsNotExist(err) {
				hash = HashBytes(nil)
			} else {
				return Manifest{}, err
			}
		}
		files = append(files, model.EvaluatorFile{Path: key, SHA256: hash})
	}
	raw, err := json.Marshal(files)
	if err != nil {
		return Manifest{}, err
	}
	return Manifest{Hash: HashBytes(raw), Files: files}, nil
}

// Diff returns added, removed, or changed paths.
func Diff(before, after Manifest) []string {
	prev := map[string]string{}
	for _, file := range before.Files {
		prev[file.Path] = file.SHA256
	}
	next := map[string]string{}
	for _, file := range after.Files {
		next[file.Path] = file.SHA256
	}
	changed := []string{}
	seen := map[string]bool{}
	for path, hash := range prev {
		seen[path] = true
		if next[path] != hash {
			changed = append(changed, path)
		}
	}
	for path := range next {
		if !seen[path] {
			changed = append(changed, path)
		}
	}
	sort.Strings(changed)
	return changed
}

// ProtectedPath reports whether an agent write must be refused.
func ProtectedPath(path string) bool {
	if path == "" {
		return false
	}
	norm := strings.ToLower(NormalizePath(path))
	// The path as written is checked too, because "link/../x" can point elsewhere than "x".
	written := strings.ToLower(strings.ReplaceAll(path, "\\", "/"))
	// The added slashes let a marker match the first and the last part of a relative path.
	candidates := []string{"/" + norm + "/", "/" + written + "/"}
	markers := []string{
		"/holdout", "/heldout", "/sealed", "holdout-manifest", "holdouts.json",
		"/grader", "/graders/", "scoring", "/checks/", "done_criteria",
		"domain.yaml", "domain.yml", "domain.json",
		"labels/ground_truth", "release_test",
	}
	for _, marker := range markers {
		for _, candidate := range candidates {
			if strings.Contains(candidate, marker) {
				return true
			}
		}
	}
	base := filepath.Base(norm)
	switch base {
	case "score.py", "grader.py", "grade.py", "checks.yaml", "checks.yml", "thresholds.json":
		return true
	}
	return false
}

// TamperError names the changed evaluator paths.
func TamperError(changed []string) error {
	return fmt.Errorf("%s: %s", Tampered, strings.Join(changed, ", "))
}
