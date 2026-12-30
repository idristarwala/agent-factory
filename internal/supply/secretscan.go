package supply

import (
	"math"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"unicode"
)

// SecretHit is one pre-install secret finding.
type SecretHit struct {
	Path    string `json:"path"`
	Kind    string `json:"kind"`
	Excerpt string `json:"excerpt"`
}

var (
	pemBlock       = regexp.MustCompile(`-----BEGIN [A-Z0-9 ]*PRIVATE KEY-----`)
	providerToken  = regexp.MustCompile(`\b(sk-ant-[A-Za-z0-9_\-]{8,}|sk-[A-Za-z0-9_\-]{16,}|ghp_[A-Za-z0-9]{20,}|github_pat_[A-Za-z0-9_]{20,}|xox[baprs]-[A-Za-z0-9-]{10,}|AKIA[0-9A-Z]{16}|AIza[0-9A-Za-z_\-]{20,})`)
	configAssign   = regexp.MustCompile(`(?i)(api[_-]?key|secret|token|password|private[_-]?key)\s*[:=]\s*['"]?([^\s'"]{8,})`)
	allowMarker    = regexp.MustCompile(`(?i)agent-factory:allow-secret`)
	placeholderVal = regexp.MustCompile(`(?i)^(\$\{?[A-Z0-9_]+\}?|changeme|placeholder|example|dummy|redacted|your[-_].+|<.*>|xxx+|todo|replace[-_]?me)$`)
)

// ScanSecrets walks a package directory and reports likely secrets.
func ScanSecrets(root string) ([]SecretHit, error) {
	var hits []SecretHit
	err := filepath.Walk(root, func(path string, info os.FileInfo, err error) error {
		if err != nil {
			return err
		}
		if info.IsDir() {
			name := info.Name()
			if name == ".git" || name == "node_modules" || name == "dist" || name == "testdata" || name == "fixtures" || name == "data" {
				return filepath.SkipDir
			}
			return nil
		}
		if info.Size() > 1<<20 {
			return nil
		}
		switch strings.ToLower(filepath.Ext(path)) {
		case ".yaml", ".yml", ".json", ".md", ".txt", ".env", ".pem", ".toml", ".ini", ".cfg":
		default:
			return nil
		}
		raw, readErr := os.ReadFile(path)
		if readErr != nil {
			return readErr
		}
		rel, _ := filepath.Rel(root, path)
		hits = append(hits, scanSecretBytes(rel, raw)...)
		return nil
	})
	return hits, err
}

// ScanSecretText scans one blob, used by tests and inline installs.
func ScanSecretText(path, text string) []SecretHit {
	return scanSecretBytes(path, []byte(text))
}

func scanSecretBytes(path string, raw []byte) []SecretHit {
	text := string(raw)
	var hits []SecretHit
	for i, line := range strings.Split(text, "\n") {
		if allowMarker.MatchString(line) {
			continue
		}
		if pemBlock.MatchString(line) {
			hits = append(hits, SecretHit{Path: path, Kind: "private_key", Excerpt: "[redacted]"})
		}
		if loc := providerToken.FindString(line); loc != "" && !isPlaceholder(loc) {
			hits = append(hits, SecretHit{Path: path, Kind: "provider_token", Excerpt: "[redacted]"})
		}
		if m := configAssign.FindStringSubmatch(line); len(m) == 3 && !isPlaceholder(m[2]) {
			kind := "config_secret"
			if shannonEntropy(m[2]) >= 3.5 && len(m[2]) >= 16 {
				kind = "high_entropy"
			}
			hits = append(hits, SecretHit{Path: path, Kind: kind, Excerpt: "[redacted]"})
		}
		_ = i
	}
	return hits
}

func isPlaceholder(value string) bool {
	value = strings.TrimSpace(value)
	if value == "" {
		return true
	}
	if placeholderVal.MatchString(value) {
		return true
	}
	lower := strings.ToLower(value)
	return strings.Contains(lower, "example") || strings.Contains(lower, "placeholder") || strings.Contains(lower, "changeme")
}

func shannonEntropy(s string) float64 {
	if s == "" {
		return 0
	}
	counts := map[rune]int{}
	for _, r := range s {
		if unicode.IsSpace(r) {
			continue
		}
		counts[r]++
	}
	n := 0
	for _, c := range counts {
		n += c
	}
	if n == 0 {
		return 0
	}
	var h float64
	for _, c := range counts {
		p := float64(c) / float64(n)
		h -= p * math.Log2(p)
	}
	return h
}

// RefuseSecrets fails closed when a package contains live secrets.
func RefuseSecrets(root string) error {
	hits, err := ScanSecrets(root)
	if err != nil {
		return err
	}
	if len(hits) == 0 {
		return nil
	}
	return errSecretsFound(hits)
}

type secretsFoundError struct {
	hits []SecretHit
}

func (e secretsFoundError) Error() string {
	return "package contains secrets and cannot be installed"
}

func errSecretsFound(hits []SecretHit) error {
	return secretsFoundError{hits: hits}
}
