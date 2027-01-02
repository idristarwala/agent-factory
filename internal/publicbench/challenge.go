package publicbench

import (
	"fmt"
	"io"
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
	pack, _, err := readChallenge(root)
	return pack, err
}

// SnapshotChallenge validates the pack at root and writes the bytes it checked
// into dst, so the files that run are the files that were checked.
func SnapshotChallenge(root, dst string) (ChallengePack, error) {
	pack, contents, err := readChallenge(root)
	if err != nil {
		return ChallengePack{}, err
	}
	for _, rel := range pack.Files {
		path := filepath.Join(dst, rel)
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			return ChallengePack{}, err
		}
		if err := os.WriteFile(path, contents[rel], 0o600); err != nil {
			return ChallengePack{}, err
		}
	}
	return pack, nil
}

func readChallenge(root string) (ChallengePack, map[string][]byte, error) {
	root = filepath.Clean(root)
	info, err := os.Lstat(root)
	if err == nil && info.Mode()&fs.ModeSymlink != 0 {
		return ChallengePack{}, nil, fmt.Errorf("symlinks are refused")
	}
	if err != nil || !info.IsDir() {
		return ChallengePack{}, nil, fmt.Errorf("challenge pack must be a directory")
	}
	dir, err := os.OpenRoot(root)
	if err != nil {
		return ChallengePack{}, nil, err
	}
	defer dir.Close()
	var files []string
	contents := map[string][]byte{}
	budget := int64(maxChallengeBytes)
	err = filepath.WalkDir(root, func(path string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if d.Type()&fs.ModeSymlink != 0 {
			return fmt.Errorf("symlinks are refused")
		}
		if d.IsDir() {
			return nil
		}
		if !d.Type().IsRegular() {
			return fmt.Errorf("only regular files are accepted")
		}
		if execExt[strings.ToLower(filepath.Ext(path))] {
			return fmt.Errorf("executable payloads are refused")
		}
		rel, err := filepath.Rel(root, path)
		if err != nil {
			return err
		}
		raw, err := readWithin(dir, rel, budget)
		if err != nil {
			return err
		}
		budget -= int64(len(raw))
		if secretRE.Match(raw) {
			return fmt.Errorf("secrets are refused")
		}
		lower := strings.ToLower(string(raw))
		if strings.Contains(lower, "os.system") || strings.Contains(lower, "subprocess") || strings.Contains(lower, "eval(") {
			return fmt.Errorf("executable payloads are refused")
		}
		files = append(files, rel)
		contents[rel] = raw
		return nil
	})
	if err != nil {
		return ChallengePack{}, nil, err
	}
	for _, name := range []string{"domain.yaml", "schema.json", "policies.yaml", "SKILL.md"} {
		if _, ok := contents[name]; !ok {
			return ChallengePack{}, nil, fmt.Errorf("invalid schemas: missing %s", name)
		}
	}
	license := ""
	for _, name := range []string{"LICENSE", "LICENSE.md", "LICENSE.txt"} {
		if len(strings.TrimSpace(string(contents[name]))) > 0 {
			license = name
			break
		}
	}
	if license == "" {
		return ChallengePack{}, nil, fmt.Errorf("missing licenses")
	}
	return ChallengePack{
		ID: filepath.Base(root), Name: filepath.Base(root), Path: root,
		License: license, Status: "accepted", Files: files,
	}, contents, nil
}

// readWithin reads one pack file. The opened root refuses a path that leaves the
// pack, even if the file was swapped for a link after it was listed.
func readWithin(dir *os.Root, rel string, limit int64) ([]byte, error) {
	file, err := dir.Open(rel)
	if err != nil {
		return nil, err
	}
	defer file.Close()
	raw, err := io.ReadAll(io.LimitReader(file, limit+1))
	if err != nil {
		return nil, err
	}
	if int64(len(raw)) > limit {
		return nil, fmt.Errorf("pack exceeds size limits")
	}
	return raw, nil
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
