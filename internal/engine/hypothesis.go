package engine

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"math"
	"sort"
	"strconv"
	"strings"

	"github.com/idristarwala/agent-factory/internal/canonical"
	"github.com/idristarwala/agent-factory/internal/ids"
	"github.com/idristarwala/agent-factory/internal/model"
)

func canonicalNumber(v any) any {
	switch t := v.(type) {
	case float64:
		if t == math.Trunc(t) {
			return int64(t)
		}
		return strconv.FormatFloat(t, 'f', -1, 64)
	case float32:
		return canonicalNumber(float64(t))
	case json.Number:
		if i, err := t.Int64(); err == nil {
			return i
		}
		if f, err := t.Float64(); err == nil {
			return canonicalNumber(f)
		}
		return t.String()
	case int, int64, int32:
		return t
	case string:
		if f, err := strconv.ParseFloat(strings.TrimSpace(t), 64); err == nil {
			return canonicalNumber(f)
		}
		return strings.TrimSpace(t)
	default:
		return v
	}
}

func canonicalSlice(slice map[string]any) map[string]any {
	if slice == nil {
		return map[string]any{}
	}
	keys := make([]string, 0, len(slice))
	for k := range slice {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	out := map[string]any{}
	for _, k := range keys {
		out[strings.ToLower(strings.TrimSpace(k))] = canonicalNumber(slice[k])
	}
	return out
}

// HypothesisFingerprint is stable across dimension order and equivalent numbers.
func HypothesisFingerprint(slice map[string]any, mechanism, measure, snapshotHash string) string {
	payload := map[string]any{
		"slice":     canonicalSlice(slice),
		"mechanism": strings.ToLower(strings.TrimSpace(mechanism)),
		"measure":   strings.ToLower(strings.TrimSpace(measure)),
		"snapshot":  snapshotHash,
	}
	raw, err := canonical.JSON(payload)
	if err != nil {
		raw, _ = json.Marshal(payload)
	}
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])
}

func sliceTokens(slice map[string]any) map[string]bool {
	out := map[string]bool{}
	for k, v := range canonicalSlice(slice) {
		out[k+"="+fmt.Sprint(v)] = true
	}
	return out
}

// HypothesisSimilarity is Jaccard similarity of slice tokens, requiring the same mechanism.
func HypothesisSimilarity(a, b model.HypothesisRecord) float64 {
	if !strings.EqualFold(a.Mechanism, b.Mechanism) {
		return 0
	}
	left, right := sliceTokens(a.Slice), sliceTokens(b.Slice)
	if len(left) == 0 && len(right) == 0 {
		if strings.EqualFold(a.Measure, b.Measure) {
			return 1
		}
		return 0
	}
	inter, union := 0, 0
	seen := map[string]bool{}
	for k := range left {
		seen[k] = true
		union++
		if right[k] {
			inter++
		}
	}
	for k := range right {
		if !seen[k] {
			union++
		}
	}
	if union == 0 {
		return 0
	}
	sim := float64(inter) / float64(union)
	if strings.EqualFold(a.Measure, b.Measure) {
		return sim
	}
	return sim * 0.5
}

func snapshotHashOf(records []map[string]any) string {
	raw, err := canonical.JSON(records)
	if err != nil {
		raw, _ = json.Marshal(records)
	}
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])
}

// RegisterHypothesis records a candidate before testing. Identical fingerprints reuse the prior row.
func (f *Factory) RegisterHypothesis(domainID, investigationID, snapshotHash string, slice map[string]any, mechanism, measure, statement, proposer string, round int, retest bool) (model.HypothesisRecord, bool, error) {
	fp := HypothesisFingerprint(slice, mechanism, measure, snapshotHash)
	now := f.Clock.NowISO()
	rec := model.HypothesisRecord{
		ID: ids.New("hyp"), DomainID: domainID, InvestigationID: investigationID, TenantID: f.Store.CurrentTenant(),
		Fingerprint: fp, SnapshotHash: snapshotHash, Slice: canonicalSlice(slice), Mechanism: mechanism, Measure: measure,
		Statement: statement, Status: model.HypothesisProposed, Proposer: proposer, Round: round, CreatedAt: now, UpdatedAt: now,
	}
	if !retest {
		if prior, err := f.nearestHypothesis(domainID, snapshotHash, rec, 0.85); err == nil && prior != nil && prior.Fingerprint != fp {
			rec.Status = model.HypothesisDuplicate
			rec.NearDuplicateOf = prior.ID
			rec.Similarity = HypothesisSimilarity(rec, *prior)
		}
	}
	stored, inserted, err := f.Store.InsertHypothesis(rec)
	if err != nil {
		return rec, false, err
	}
	if !inserted && !retest {
		return stored, false, nil
	}
	if !inserted && retest {
		stored.Status = model.HypothesisTesting
		stored.UpdatedAt = now
		stored.Round = round
		if err := f.Store.UpdateHypothesis(stored); err != nil {
			return stored, false, err
		}
		return stored, true, nil
	}
	return stored, true, nil
}

func (f *Factory) nearestHypothesis(domainID, snapshotHash string, rec model.HypothesisRecord, threshold float64) (*model.HypothesisRecord, error) {
	rows, err := f.Store.ListHypotheses(domainID, "")
	if err != nil {
		return nil, err
	}
	var best *model.HypothesisRecord
	bestSim := 0.0
	for i := range rows {
		if rows[i].SnapshotHash != snapshotHash {
			continue
		}
		sim := HypothesisSimilarity(rec, rows[i])
		if sim >= threshold && sim > bestSim {
			copy := rows[i]
			best = &copy
			bestSim = sim
		}
	}
	return best, nil
}

func (f *Factory) markHypothesis(rec model.HypothesisRecord, status string, rawP, adjP float64, refs []string) error {
	rec.Status = status
	rec.RawP = rawP
	rec.AdjustedP = adjP
	rec.EvidenceRefs = append([]string{}, refs...)
	rec.UpdatedAt = f.Clock.NowISO()
	return f.Store.UpdateHypothesis(rec)
}

// ListHypotheses returns the durable tried-hypothesis ledger.
func (f *Factory) ListHypotheses(domainID, investigationID string) ([]model.HypothesisRecord, error) {
	return f.Store.ListHypotheses(domainID, investigationID)
}

func compactHypothesisView(rows []model.HypothesisRecord, limit int) []map[string]any {
	if limit <= 0 {
		limit = 12
	}
	if len(rows) > limit {
		rows = rows[len(rows)-limit:]
	}
	out := make([]map[string]any, 0, len(rows))
	for _, row := range rows {
		out = append(out, map[string]any{
			"fingerprint": row.Fingerprint, "mechanism": row.Mechanism, "slice": row.Slice,
			"status": row.Status, "measure": row.Measure,
		})
	}
	return out
}
