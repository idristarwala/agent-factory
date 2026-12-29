package publicbench

import (
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

const maxChallengeBytes = 2 << 20

var secretRE = regexp.MustCompile(`(?i)(api[_-]?key|secret|password|token)\s*[:=]\s*['\"][^'\"]{8,}`)
var execExt = map[string]bool{
	".exe": true, ".dll": true, ".so": true, ".dylib": true, ".bin": true,
	".sh": true, ".bash": true, ".ps1": true, ".bat": true, ".cmd": true,
	".py": true, ".pyc": true, ".js": true, ".mjs": true, ".rb": true, ".pl": true,
}

// ChallengePack is an accepted or rejected intake record.
type ChallengePack struct {
	ID          string   `json:"id"`
	Name        string   `json:"name"`
	Path        string   `json:"path"`
	License     string   `json:"license"`
	Status      string   `json:"status"`
	Reason      string   `json:"reason,omitempty"`
	PrivateHold bool     `json:"private_holdout"`
	Files       []string `json:"files,omitempty"`
}

// IntakeChallenge validates a declarative domain pack and rejects unsafe content.
func IntakeChallenge(root string) (ChallengePack, error) {
	info, err := os.Stat(root)
	if err != nil || !info.IsDir() {
		return ChallengePack{}, fmt.Errorf("challenge pack must be a directory")
	}
	required := []string{"domain.yaml", "schema.json", "policies.yaml", "SKILL.md"}
	for _, name := range required {
		if _, err := os.Stat(filepath.Join(root, name)); err != nil {
			return ChallengePack{}, fmt.Errorf("invalid schemas: missing %s", name)
		}
	}
	license := ""
	for _, name := range []string{"LICENSE", "LICENSE.md", "LICENSE.txt"} {
		if raw, err := os.ReadFile(filepath.Join(root, name)); err == nil && len(strings.TrimSpace(string(raw))) > 0 {
			license = name
			break
		}
	}
	if license == "" {
		return ChallengePack{}, fmt.Errorf("missing licenses")
	}
	var files []string
	var total int64
	err = filepath.WalkDir(root, func(path string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if d.IsDir() {
			return nil
		}
		rel, _ := filepath.Rel(root, path)
		files = append(files, rel)
		st, err := d.Info()
		if err != nil {
			return err
		}
		total += st.Size()
		if total > maxChallengeBytes {
			return fmt.Errorf("pack exceeds size limits")
		}
		ext := strings.ToLower(filepath.Ext(path))
		if execExt[ext] {
			return fmt.Errorf("executable payloads are refused")
		}
		raw, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		if secretRE.Match(raw) {
			return fmt.Errorf("secrets are refused")
		}
		lower := strings.ToLower(string(raw))
		if strings.Contains(lower, "os.system") || strings.Contains(lower, "subprocess") || strings.Contains(lower, "eval(") {
			return fmt.Errorf("executable payloads are refused")
		}
		return nil
	})
	if err != nil {
		return ChallengePack{}, err
	}
	return ChallengePack{
		ID: filepath.Base(root), Name: filepath.Base(root), Path: root,
		License: license, Status: "accepted", Files: files,
	}, nil
}

// IsolatedEnv returns an environment with secrets stripped for challenge eval.
func IsolatedEnv(base []string) []string {
	deny := []string{"KEY", "TOKEN", "SECRET", "PASSWORD", "OPENROUTER", "DATABASE_URL", "AGENT_FACTORY_MASTER"}
	var out []string
	for _, kv := range base {
		upper := strings.ToUpper(kv)
		blocked := false
		for _, d := range deny {
			if strings.Contains(upper, d) {
				blocked = true
				break
			}
		}
		if !blocked {
			out = append(out, kv)
		}
	}
	out = append(out, "AGENT_FACTORY_CHALLENGE_ISOLATED=1", "NO_PROXY=*", "HTTP_PROXY=", "HTTPS_PROXY=")
	return out
}
