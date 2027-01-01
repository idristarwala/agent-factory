package governance

import (
	"database/sql"
	"fmt"
	"sort"
	"strings"

	"github.com/idristarwala/agent-factory/internal/canonical"
	"github.com/idristarwala/agent-factory/internal/errs"
	"github.com/idristarwala/agent-factory/internal/ids"
	"github.com/idristarwala/agent-factory/internal/model"
)

type BulkDecideItem struct {
	ProposalID      string `json:"proposal_id"`
	ExpectedVersion string `json:"expected_version"`
}

func (s *Service) ListReviewGroups(domainID string) ([]model.ReviewGroup, error) {
	pending, err := s.pendingReviewProposals(domainID)
	if err != nil {
		return nil, err
	}
	groups := map[string]*model.ReviewGroup{}
	var order []string
	for _, item := range pending {
		key := reviewGroupKey(item.domainID, item.kind, item.prop)
		group, ok := groups[key]
		if !ok {
			group = &model.ReviewGroup{Key: key, DomainID: item.domainID, Kind: item.kind, Answer: item.prop.Answer}
			groups[key] = group
			order = append(order, key)
		}
		group.ProposalIDs = append(group.ProposalIDs, item.prop.ID)
		group.Count++
	}
	out := make([]model.ReviewGroup, 0, len(order))
	for _, key := range order {
		out = append(out, *groups[key])
	}
	return out, nil
}

func (s *Service) BulkPreview(actorID, groupKey string, proposalIDs []string) (model.BulkPreview, error) {
	person, err := s.person(actorID)
	if err != nil {
		return model.BulkPreview{}, err
	}
	idsToPreview := append([]string{}, proposalIDs...)
	if len(idsToPreview) == 0 && groupKey != "" {
		groups, err := s.ListReviewGroups("")
		if err != nil {
			return model.BulkPreview{}, err
		}
		for _, group := range groups {
			if group.Key == groupKey {
				idsToPreview = append(idsToPreview, group.ProposalIDs...)
				break
			}
		}
	}
	if len(idsToPreview) == 0 {
		return model.BulkPreview{}, s.refuse("bulk", "select at least one pending proposal")
	}
	preview := model.BulkPreview{
		ID: ids.New("bpv"), ActorID: actorID, GroupKey: groupKey, CreatedAt: s.clock().NowISO(),
	}
	for _, proposalID := range idsToPreview {
		item, err := s.bulkPreviewItem(proposalID)
		if err != nil {
			return model.BulkPreview{}, err
		}
		d, err := s.getDomain(item.DomainID)
		if err != nil {
			return model.BulkPreview{}, err
		}
		if !hasAuthority(person, d, "decide") {
			return model.BulkPreview{}, s.refuse("bulk", "the person lacks authority")
		}
		preview.Items = append(preview.Items, item)
	}
	hash, err := canonical.Hash(preview.Items)
	if err != nil {
		return model.BulkPreview{}, err
	}
	preview.ContentHash = hash
	if err := s.store().PutBulkPreview(preview); err != nil {
		return model.BulkPreview{}, err
	}
	s.event("bulk_preview", map[string]any{"preview_id": preview.ID, "count": len(preview.Items), "actor_id": actorID, "content_hash": hash})
	return preview, nil
}

func (s *Service) BulkDecide(actorID, previewID, previewHash, verdict, comment, reason string, items []BulkDecideItem) (map[string]any, error) {
	if !validDecisionVerdict(verdict) {
		return nil, s.refuse("bulk", "verdict must be accept or reject")
	}
	if strings.TrimSpace(reason) == "" && strings.TrimSpace(comment) == "" {
		return nil, s.refuse("bulk", "a reason is required for a bulk decision")
	}
	preview, err := s.store().GetBulkPreview(previewID)
	if err != nil {
		return nil, err
	}
	if preview == nil {
		return nil, s.refuse("bulk", "a per-change preview is required before a bulk decision")
	}
	if preview.ActorID != actorID {
		return nil, s.refuse("bulk", "the preview belongs to another reviewer")
	}
	if previewHash == "" || previewHash != preview.ContentHash {
		return nil, s.refuse("bulk", "the preview hash does not match the reviewed changes")
	}
	if len(items) == 0 {
		return nil, s.refuse("bulk", "the bulk decision must list every previewed change")
	}
	if len(items) != len(preview.Items) {
		return nil, s.refuse("bulk", "the bulk decision must include every previewed change")
	}
	expected := map[string]model.BulkPreviewItem{}
	for _, item := range preview.Items {
		expected[item.ProposalID] = item
	}
	seen := map[string]bool{}
	for _, item := range items {
		previewItem, ok := expected[item.ProposalID]
		if !ok {
			return nil, s.refuse("bulk", "proposal "+item.ProposalID+" was not in the preview")
		}
		if seen[item.ProposalID] {
			return nil, s.refuse("bulk", "duplicate proposal in bulk decision")
		}
		seen[item.ProposalID] = true
		if item.ExpectedVersion == "" || item.ExpectedVersion != previewItem.ExpectedVersion {
			return nil, s.refuse("bulk", "proposal "+item.ProposalID+" changed after preview")
		}
		prop, err := s.getProposal(item.ProposalID)
		if err != nil {
			return nil, err
		}
		if s.proposalVersion(prop) != item.ExpectedVersion {
			return nil, errs.NewConflict("proposal " + item.ProposalID + " changed after preview")
		}
	}
	idemKey := "bulk:" + previewID + ":" + previewHash + ":" + verdict
	if remembered, err := s.store().Lookup(idemKey); err != nil {
		return nil, err
	} else if remembered != nil {
		return remembered, nil
	}
	if preview.Used {
		return nil, s.refuse("bulk", "this preview was already used")
	}
	if err := s.store().Tx(func(tx *sql.Tx) error {
		return s.store().MarkBulkPreviewUsedTx(tx, previewID)
	}); err != nil {
		if strings.Contains(err.Error(), "already used") {
			return nil, s.refuse("bulk", "this preview was already used")
		}
		return nil, err
	}
	results := make([]map[string]any, 0, len(items))
	commentText := first(comment, reason)
	for _, item := range items {
		dec, err := s.DecidePinned(item.ProposalID, actorID, verdict, commentText, "", nil, false, "")
		row := map[string]any{"proposal_id": item.ProposalID}
		if err != nil {
			row["ok"] = false
			row["error"] = err.Error()
		} else {
			row["ok"] = true
			row["decision"] = dec
		}
		results = append(results, row)
	}
	out := map[string]any{"preview_id": previewID, "verdict": verdict, "reason": commentText, "results": results}
	_, _ = s.store().Remember(idemKey, out)
	s.event("bulk_decide", map[string]any{"preview_id": previewID, "verdict": verdict, "actor_id": actorID, "count": len(results)})
	return out, nil
}

type pendingProposal struct {
	prop     model.Proposal
	domainID string
	kind     string
}

func (s *Service) pendingReviewProposals(domainID string) ([]pendingProposal, error) {
	rows, _, err := s.store().PendingProposals(0, 0, "")
	if err != nil {
		return nil, err
	}
	var out []pendingProposal
	for _, raw := range rows {
		prop, err := decode[model.Proposal](raw)
		if err != nil {
			continue
		}
		decisions, _ := s.store().Find("decision", "proposal_id", prop.ID)
		if len(decisions) > 0 {
			continue
		}
		setID, _ := s.store().SetIDForProposal(prop.ID)
		if setID != "" {
			continue
		}
		c, err := s.getCase(prop.CaseID)
		if err != nil {
			continue
		}
		if domainID != "" && c.DomainID != domainID {
			continue
		}
		if c.ProposalID != prop.ID {
			continue
		}
		out = append(out, pendingProposal{prop: prop, domainID: c.DomainID, kind: c.Kind})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].prop.ID < out[j].prop.ID })
	return out, nil
}

func (s *Service) bulkPreviewItem(proposalID string) (model.BulkPreviewItem, error) {
	prop, err := s.getProposal(proposalID)
	if err != nil {
		return model.BulkPreviewItem{}, err
	}
	c, err := s.getCase(prop.CaseID)
	if err != nil {
		return model.BulkPreviewItem{}, err
	}
	decisions, _ := s.store().Find("decision", "proposal_id", prop.ID)
	if len(decisions) > 0 {
		return model.BulkPreviewItem{}, s.refuse("bulk", "proposal "+proposalID+" is already decided")
	}
	checks, _ := s.store().Find("check", "proposal_id", prop.ID)
	var checkResults []model.CheckResult
	for _, raw := range checks {
		item, err := decode[model.CheckResult](raw)
		if err == nil {
			checkResults = append(checkResults, item)
		}
	}
	conflicts, err := s.pinConflictsFor(c, mustDomain(s, c.DomainID), prop.Answer, prop.Fields)
	if err != nil {
		return model.BulkPreviewItem{}, err
	}
	return model.BulkPreviewItem{
		ProposalID: prop.ID, CaseID: c.ID, DomainID: c.DomainID, SnapshotID: prop.SnapshotID,
		ExpectedVersion: s.proposalVersion(prop), Answer: prop.Answer, Fields: prop.Fields,
		Members: c.Members, Kind: c.Kind, Reasons: prop.Reasons, Checks: checkResults,
		PinConflicts: conflicts, ProposalSetID: prop.ProposalSetID, CreatedAt: prop.CreatedAt,
	}, nil
}

func mustDomain(s *Service, id string) model.Domain {
	d, _ := s.getDomain(id)
	return d
}

func reviewGroupKey(domainID, kind string, prop model.Proposal) string {
	answer := fmt.Sprint(prop.Answer)
	if len(prop.Fields) > 0 {
		parts := make([]string, 0, len(prop.Fields))
		for _, field := range prop.Fields {
			parts = append(parts, field.Name+"="+fmt.Sprint(field.Value))
		}
		answer = strings.Join(parts, ",")
	}
	return domainID + "|" + kind + "|" + answer
}
