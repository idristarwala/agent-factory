package engine

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"sort"
	"strings"

	"github.com/idristarwala/agent-factory/internal/investigate"
	"github.com/idristarwala/agent-factory/internal/model"
	"github.com/idristarwala/agent-factory/internal/redact"
)

const (
	kindDataRequest = "data_request"
	// maxDataRequests bounds what one investigation can ask for.
	maxDataRequests = 20
)

// domainCatalog tells an investigation which sources its domain declares, and
// records requests for data. It holds no way to read a source.
type domainCatalog struct {
	f               *Factory
	domain          model.Domain
	investigationID string
}

func (c domainCatalog) Sources() ([]investigate.SourceInfo, error) {
	out := []investigate.SourceInfo{}
	for _, raw := range c.domain.Sources {
		name := strings.TrimSpace(asString(raw["name"]))
		if name == "" {
			continue
		}
		info := investigate.SourceInfo{Name: name, Kind: first(strings.TrimSpace(asString(raw["kind"])), "declared"), Description: asString(redact.PersonalValue(redact.Value(asString(raw["description"]))))}
		if schema := asMap(raw["schema"]); len(schema) > 0 {
			columns := schema
			if nested := asMap(schema["properties"]); len(nested) > 0 {
				columns = nested
			}
			for column := range columns {
				info.Columns = append(info.Columns, column)
			}
			sort.Strings(info.Columns)
		}
		out = append(out, info)
	}
	return out, nil
}

// RequestData stores a request and its hypothesis. Asking twice for the same data
// gives the first request back.
func (c domainCatalog) RequestData(req investigate.DataRequest) (investigate.DataRequest, error) {
	req.DomainID, req.InvestigationID = c.domain.ID, c.investigationID
	clean := func(text string) string { return asString(redact.PersonalValue(redact.Value(text))) }
	req.Hypothesis, req.Needed, req.Decides, req.Grain, req.TimeRange = clean(req.Hypothesis), clean(req.Needed), clean(req.Decides), clean(req.Grain), clean(req.TimeRange)
	existing, err := c.f.ListDataRequests(c.domain.ID, c.investigationID)
	if err != nil {
		return req, err
	}
	for _, old := range existing {
		if old.Hypothesis == req.Hypothesis && old.Needed == req.Needed && old.Source == req.Source {
			return old, nil
		}
	}
	if len(existing) >= maxDataRequests {
		return req, fmt.Errorf("this investigation already made %d data requests", len(existing))
	}
	if req.HypothesisID != "" {
		known, err := c.f.ListHypotheses(c.domain.ID, "")
		if err != nil {
			return req, err
		}
		found := false
		for _, h := range known {
			found = found || h.ID == req.HypothesisID
		}
		if !found {
			return req, fmt.Errorf("unknown hypothesis %q: leave hypothesis_id out to record a new one", req.HypothesisID)
		}
	} else {
		// The statement is the hypothesis, so it stands in for the mechanism too.
		h, _, err := c.f.RegisterHypothesis(c.domain.ID, c.investigationID, "needs_data", map[string]any{}, req.Hypothesis, "", req.Hypothesis, "investigator", 0, false)
		if err != nil {
			return req, err
		}
		req.HypothesisID = h.ID
	}
	// The id follows from the request, so two agents that ask at once share a record.
	sum := sha256.Sum256([]byte(strings.Join([]string{c.domain.ID, c.investigationID, req.Hypothesis, req.Needed, req.Source}, "\x00")))
	req.ID, req.Status, req.CreatedAt = "dreq_"+hex.EncodeToString(sum[:16]), "open", c.f.Clock.NowISO()
	if err := c.f.save(kindDataRequest, req.ID, req); err != nil {
		return req, err
	}
	c.f.event("investigation_data_requested", map[string]any{
		"id": req.ID, "domain_id": req.DomainID, "investigation_id": req.InvestigationID, "hypothesis_id": req.HypothesisID,
		"needed": req.Needed, "source": req.Source, "columns": req.Columns, "fetched": false,
	})
	return req, nil
}

// ListDataRequests returns the data that investigations asked for, oldest first.
func (f *Factory) ListDataRequests(domainID, investigationID string) ([]investigate.DataRequest, error) {
	rows, err := f.findDomain(kindDataRequest, domainID)
	if err != nil {
		return nil, err
	}
	out := []investigate.DataRequest{}
	for _, raw := range rows {
		req, err := decode[investigate.DataRequest](raw)
		if err != nil {
			return nil, err
		}
		if investigationID == "" || req.InvestigationID == investigationID {
			out = append(out, req)
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].CreatedAt < out[j].CreatedAt })
	return out, nil
}
