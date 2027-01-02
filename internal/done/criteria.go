// Package done validates and evaluates done-criteria contracts outside the agent loop.
package done

import (
	"crypto/sha256"
	"encoding/csv"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/idristarwala/agent-factory/internal/model"
)

const maxChecks = 8

// maxArtifactBytes caps the size of a file an artifact check accepts.
const maxArtifactBytes = 16 << 20

var knownKinds = map[string]bool{
	model.DoneCheckMetric:   true,
	model.DoneCheckTest:     true,
	model.DoneCheckArtifact: true,
}

var knownOperators = map[string]bool{
	">=": true, ">": true, "<=": true, "<": true, "==": true, "!=": true,
}

var knownSchemas = map[string]bool{
	"": true, "json": true, "csv": true, "markdown_front_matter": true,
}

// registeredTests are offline, deterministic graders. Arbitrary shell is refused.
var registeredTests = map[string]func(Context) (bool, string){
	"always_pass": func(Context) (bool, string) { return true, "pass" },
	"always_fail": func(Context) (bool, string) { return false, "fail" },
	"artifact_present": func(ctx Context) (bool, string) {
		if ctx.ArtifactRoot == "" {
			return false, "no artifact root"
		}
		entries, err := os.ReadDir(ctx.ArtifactRoot)
		if err != nil {
			return false, err.Error()
		}
		if len(entries) == 0 {
			return false, "empty artifact root"
		}
		return true, "present"
	},
}

// Context supplies observed metrics, artifacts, and named tests.
type Context struct {
	Metrics      map[string]float64
	ArtifactRoot string
	Now          string
	Tests        map[string]func() (bool, string)
}

// Validate rejects unknown kinds, missing fields, and empty contracts.
func Validate(criteria *model.DoneCriteria) error {
	if criteria == nil {
		return fmt.Errorf("done-criteria contract is required")
	}
	if len(criteria.Checks) == 0 {
		return fmt.Errorf("done-criteria contract is empty")
	}
	if len(criteria.Checks) > maxChecks {
		return fmt.Errorf("done-criteria contract has %d checks; at most %d are allowed", len(criteria.Checks), maxChecks)
	}
	seen := map[string]bool{}
	for i, check := range criteria.Checks {
		id := strings.TrimSpace(check.ID)
		if id == "" {
			return fmt.Errorf("done-criteria check %d is missing id", i)
		}
		if seen[id] {
			return fmt.Errorf("duplicate done-criteria check id %q", id)
		}
		seen[id] = true
		kind := strings.TrimSpace(check.Kind)
		if !knownKinds[kind] {
			return fmt.Errorf("unknown done-criteria check kind %q", check.Kind)
		}
		switch kind {
		case model.DoneCheckMetric:
			if strings.TrimSpace(check.Metric) == "" {
				return fmt.Errorf("done-criteria check %s is missing metric", id)
			}
			if !knownOperators[strings.TrimSpace(check.Operator)] {
				return fmt.Errorf("done-criteria check %s has unknown operator %q", id, check.Operator)
			}
			if check.Value == nil || math.IsNaN(*check.Value) || math.IsInf(*check.Value, 0) {
				return fmt.Errorf("done-criteria check %s is missing a finite value", id)
			}
		case model.DoneCheckTest:
			if strings.TrimSpace(check.Test) == "" && strings.TrimSpace(check.Command) == "" {
				return fmt.Errorf("done-criteria check %s needs a test or command name", id)
			}
		case model.DoneCheckArtifact:
			if strings.TrimSpace(check.Path) == "" {
				return fmt.Errorf("done-criteria check %s is missing path", id)
			}
			if !knownSchemas[strings.TrimSpace(check.Schema)] {
				return fmt.Errorf("done-criteria check %s has unknown schema %q", id, check.Schema)
			}
		}
	}
	return nil
}

// Canonical returns a stable JSON encoding used for hashing.
func Canonical(criteria model.DoneCriteria) ([]byte, error) {
	type canonCheck struct {
		ID       string   `json:"id"`
		Kind     string   `json:"kind"`
		Metric   string   `json:"metric,omitempty"`
		Operator string   `json:"operator,omitempty"`
		Value    *float64 `json:"value,omitempty"`
		Test     string   `json:"test,omitempty"`
		Command  string   `json:"command,omitempty"`
		Path     string   `json:"path,omitempty"`
		Schema   string   `json:"schema,omitempty"`
	}
	out := make([]canonCheck, 0, len(criteria.Checks))
	for _, check := range criteria.Checks {
		item := canonCheck{
			ID: strings.TrimSpace(check.ID), Kind: strings.TrimSpace(check.Kind),
			Metric: strings.TrimSpace(check.Metric), Operator: strings.TrimSpace(check.Operator),
			Value: check.Value, Test: strings.TrimSpace(check.Test), Command: strings.TrimSpace(check.Command),
			Path: strings.ReplaceAll(filepath.ToSlash(strings.TrimSpace(check.Path)), `\`, "/"), Schema: strings.TrimSpace(check.Schema),
		}
		out = append(out, item)
	}
	return json.Marshal(out)
}

// Hash is the SHA-256 of the canonical contract.
func Hash(criteria model.DoneCriteria) (string, error) {
	raw, err := Canonical(criteria)
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:]), nil
}

// Normalize validates and stamps the canonical hash.
func Normalize(criteria model.DoneCriteria) (model.DoneCriteria, error) {
	if err := Validate(&criteria); err != nil {
		return model.DoneCriteria{}, err
	}
	hash, err := Hash(criteria)
	if err != nil {
		return model.DoneCriteria{}, err
	}
	criteria.Hash = hash
	return criteria, nil
}

// Evaluate runs every check and returns per-check results. A missing metric fails.
func Evaluate(criteria model.DoneCriteria, ctx Context) []model.DoneCheckResult {
	now := ctx.Now
	if now == "" {
		now = time.Now().UTC().Format("2006-01-02T15:04:05.000000000Z")
	}
	results := make([]model.DoneCheckResult, 0, len(criteria.Checks))
	for _, check := range criteria.Checks {
		results = append(results, evaluateOne(check, ctx, now))
	}
	return results
}

// AllPassed is true only when every result passed.
func AllPassed(results []model.DoneCheckResult) bool {
	if len(results) == 0 {
		return false
	}
	for _, result := range results {
		if !result.Passed {
			return false
		}
	}
	return true
}

func evaluateOne(check model.DoneCheck, ctx Context, now string) model.DoneCheckResult {
	result := model.DoneCheckResult{CheckID: check.ID, Kind: check.Kind, Timestamp: now}
	switch check.Kind {
	case model.DoneCheckMetric:
		result.Expected = fmt.Sprintf("%s %s %s", check.Metric, check.Operator, formatFloat(*check.Value))
		observed, ok := lookupMetric(ctx.Metrics, check.Metric)
		if !ok {
			result.Observed = "missing"
			result.Error = "metric " + check.Metric + " is missing"
			return result
		}
		result.Observed = formatFloat(observed)
		result.Passed = compare(observed, check.Operator, *check.Value)
		if !result.Passed {
			result.Error = "metric threshold failed"
		}
	case model.DoneCheckTest:
		name := strings.TrimSpace(check.Test)
		if name == "" {
			name = strings.TrimSpace(check.Command)
		}
		result.Expected = "pass"
		passed, observed := runTest(name, ctx)
		result.Observed = observed
		result.Passed = passed
		if !passed {
			result.Error = "test " + name + " failed"
		}
	case model.DoneCheckArtifact:
		result.Expected = check.Path
		if check.Schema != "" {
			result.Expected += " schema=" + check.Schema
		}
		observed, err := checkArtifact(ctx.ArtifactRoot, check.Path, check.Schema)
		result.Observed = observed
		if err != nil {
			result.Error = err.Error()
			return result
		}
		result.Passed = true
	default:
		result.Expected = "known kind"
		result.Observed = check.Kind
		result.Error = "unknown check kind"
	}
	return result
}

func lookupMetric(metrics map[string]float64, name string) (float64, bool) {
	if metrics == nil {
		return 0, false
	}
	value, ok := metrics[name]
	return value, ok
}

func compare(observed float64, operator string, want float64) bool {
	switch operator {
	case ">=":
		return observed >= want
	case ">":
		return observed > want
	case "<=":
		return observed <= want
	case "<":
		return observed < want
	case "==":
		return observed == want
	case "!=":
		return observed != want
	default:
		return false
	}
}

// KnownTest reports whether name is a registered grader.
func KnownTest(name string) bool {
	_, ok := registeredTests[strings.TrimSpace(name)]
	return ok
}

func runTest(name string, ctx Context) (bool, string) {
	if ctx.Tests != nil {
		if fn, ok := ctx.Tests[name]; ok {
			return fn()
		}
	}
	if fn, ok := registeredTests[name]; ok {
		return fn(ctx)
	}
	return false, "unknown test " + name
}

func checkArtifact(root, rel, schema string) (string, error) {
	if strings.TrimSpace(rel) == "" {
		return "missing path", fmt.Errorf("artifact path is required")
	}
	if strings.TrimSpace(root) == "" {
		return "no artifact root", fmt.Errorf("artifact checks need an artifact directory")
	}
	clean := filepath.Clean(rel)
	if !filepath.IsLocal(clean) {
		return "refused path", fmt.Errorf("artifact path must stay inside the run root")
	}
	// os.Root refuses any path or symlink that leaves the directory, including
	// one swapped in between a check and the read.
	dir, err := os.OpenRoot(root)
	if err != nil {
		if os.IsNotExist(err) {
			return "missing", fmt.Errorf("artifact %s does not exist", rel)
		}
		return "unreadable", fmt.Errorf("artifact directory cannot be opened")
	}
	defer dir.Close()
	info, err := dir.Stat(clean)
	if err != nil {
		if os.IsNotExist(err) {
			return "missing", fmt.Errorf("artifact %s does not exist", rel)
		}
		return "unreadable", fmt.Errorf("artifact %s cannot be read inside the run root", rel)
	}
	if info.IsDir() {
		return "directory", fmt.Errorf("artifact %s is a directory", rel)
	}
	if !info.Mode().IsRegular() {
		return "not a file", fmt.Errorf("artifact %s is not a regular file", rel)
	}
	if info.Size() > maxArtifactBytes {
		return "too large", fmt.Errorf("artifact %s is larger than %d bytes", rel, maxArtifactBytes)
	}
	if schema == "" {
		return "exists", nil
	}
	file, err := dir.Open(clean)
	if err != nil {
		return "unreadable", fmt.Errorf("artifact %s cannot be read inside the run root", rel)
	}
	defer file.Close()
	raw, err := io.ReadAll(io.LimitReader(file, maxArtifactBytes+1))
	if err != nil {
		return "unreadable", fmt.Errorf("artifact %s cannot be read", rel)
	}
	if len(raw) > maxArtifactBytes {
		return "too large", fmt.Errorf("artifact %s is larger than %d bytes", rel, maxArtifactBytes)
	}
	switch schema {
	case "json":
		var value any
		if err := json.Unmarshal(raw, &value); err != nil {
			return "unparsable json", fmt.Errorf("artifact %s is not valid JSON", rel)
		}
		return "json", nil
	case "csv":
		reader := csv.NewReader(strings.NewReader(string(raw)))
		if _, err := reader.ReadAll(); err != nil {
			return "unparsable csv", fmt.Errorf("artifact %s is not valid CSV", rel)
		}
		return "csv", nil
	case "markdown_front_matter":
		text := strings.ReplaceAll(string(raw), "\r\n", "\n")
		if !strings.HasPrefix(text, "---\n") {
			return "missing front matter", fmt.Errorf("artifact %s has no Markdown front matter", rel)
		}
		rest := strings.TrimPrefix(text, "---\n")
		end := strings.Index(rest, "\n---")
		if end < 0 {
			return "unclosed front matter", fmt.Errorf("artifact %s has unclosed Markdown front matter", rel)
		}
		return "markdown_front_matter", nil
	default:
		return "unknown schema", fmt.Errorf("unknown artifact schema %s", schema)
	}
}

func formatFloat(value float64) string {
	return strconv.FormatFloat(value, 'f', -1, 64)
}

// MetricMap copies numeric fields from loosely typed maps.
func MetricMap(sources ...map[string]any) map[string]float64 {
	out := map[string]float64{}
	for _, source := range sources {
		for key, raw := range source {
			if value, ok := asFloat(raw); ok {
				out[key] = value
			}
		}
	}
	return out
}

func asFloat(raw any) (float64, bool) {
	switch value := raw.(type) {
	case float64:
		return value, true
	case float32:
		return float64(value), true
	case int:
		return float64(value), true
	case int64:
		return float64(value), true
	case json.Number:
		parsed, err := value.Float64()
		return parsed, err == nil
	case string:
		parsed, err := strconv.ParseFloat(strings.TrimSpace(value), 64)
		return parsed, err == nil
	default:
		return 0, false
	}
}
