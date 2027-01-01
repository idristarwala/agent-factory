package runtime

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"strings"
	"unicode/utf8"

	"github.com/idristarwala/agent-factory/internal/model"
	"github.com/idristarwala/agent-factory/internal/store"
)

const obsPrefix = "obs_"
const defaultRecallLimit = 2000
const maxRecallLimit = 8000

// ObservationRecord is one content-addressed raw tool observation.
type ObservationRecord = store.ObservationRecord

func observationID(sum string) string {
	return obsPrefix + sum
}

func (r *Runner) ArchiveObservation(c model.Case, toolName, body string) ObservationRecord {
	sum := sha256.Sum256([]byte(body))
	hash := hex.EncodeToString(sum[:])
	rec := ObservationRecord{
		ID: observationID(hash), CaseID: c.ID, DomainID: c.DomainID, ToolName: toolName,
		SHA256: hash, Bytes: len(body), Runes: utf8.RuneCountInString(body), Body: body,
		CreatedAt: r.host.Clock().NowISO(),
	}
	if existing, err := r.host.Store().GetObservation(c.ID, hash); err == nil && existing != nil {
		return *existing
	}
	_ = r.host.Store().PutObservation(rec)
	_ = r.host.Save("observation", rec.ID+"_"+c.ID, rec)
	return rec
}

func (r *Runner) RecallObservation(c model.Case, id string, offset, limit int) (map[string]any, error) {
	id = strings.TrimSpace(id)
	if !strings.HasPrefix(id, obsPrefix) || len(id) != len(obsPrefix)+64 {
		return nil, fmt.Errorf("observation id must be obs_<sha256>")
	}
	hash := strings.TrimPrefix(id, obsPrefix)
	rec, err := r.host.Store().GetObservation(c.ID, hash)
	if err != nil {
		return nil, err
	}
	if rec == nil {
		raw, getErr := r.host.Store().Get("observation", id+"_"+c.ID)
		if getErr != nil || raw == nil {
			return nil, fmt.Errorf("unknown observation %s", id)
		}
		decoded, decErr := decode[ObservationRecord](raw)
		if decErr != nil {
			return nil, decErr
		}
		rec = &decoded
	}
	if rec.CaseID != "" && rec.CaseID != c.ID {
		return nil, fmt.Errorf("observation is not owned by this case")
	}
	if offset < 0 {
		offset = 0
	}
	if limit <= 0 {
		limit = defaultRecallLimit
	}
	if limit > maxRecallLimit {
		limit = maxRecallLimit
	}
	runes := []rune(rec.Body)
	if offset > len(runes) {
		offset = len(runes)
	}
	end := offset + limit
	if end > len(runes) {
		end = len(runes)
	}
	return map[string]any{
		"id": rec.ID, "offset": offset, "limit": limit, "next_offset": end,
		"runes": rec.Runes, "bytes": rec.Bytes, "complete": end >= len(runes),
		"slice": string(runes[offset:end]),
	}, nil
}

func recallObservationTool() RegisteredTool {
	return builtinTool(toolRecallObservation, "Page a previously archived raw tool observation by obs_<sha256> id.", map[string]any{
		"type": "object", "properties": map[string]any{
			"id":     map[string]any{"type": "string"},
			"offset": map[string]any{"type": "integer"},
			"limit":  map[string]any{"type": "integer"},
		}, "required": []any{"id"},
	})
}

func observationHint(rec ObservationRecord) map[string]any {
	return map[string]any{
		"observation_id": rec.ID, "sha256": rec.SHA256, "bytes": rec.Bytes, "runes": rec.Runes,
		"hint": "Call recall_observation with id, offset, and limit to page the raw payload.",
	}
}
