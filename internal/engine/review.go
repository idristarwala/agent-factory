package engine

import (
	"bytes"
	"encoding/json"
	"net/http"
	"os"
	"sort"
	"strings"
	"time"

	"github.com/idristarwala/agent-factory/internal/clock"
	"github.com/idristarwala/agent-factory/internal/ids"
	"github.com/idristarwala/agent-factory/internal/model"
	"github.com/idristarwala/agent-factory/internal/store"
)

const defaultClaimLease = 5 * time.Minute

func (f *Factory) beginHumanReview(c model.Case) model.Case {
	d, err := f.getDomain(c.DomainID)
	if err != nil {
		return c
	}
	now := f.Clock.NowISO()
	if c.WaitingSince == "" {
		c.WaitingSince = now
	}
	if c.RequiredAuthority == "" {
		c.RequiredAuthority = "clerk"
	}
	if c.SLADueAt == "" {
		c.SLADueAt = clock.Format(f.Clock.Now().Add(slaDuration(d)).UTC())
	}
	if !c.CalibrationRequired && d.ReviewOps.CalibrationRate > 0 {
		f.mu.Lock()
		sample := f.RNG.Float64()
		f.mu.Unlock()
		if sample < d.ReviewOps.CalibrationRate {
			c.CalibrationRequired = true
			c.CalibrationStatus = "pending"
		}
	}
	_ = f.saveCase(c)
	if c.ReviewRoute == "consequential" || d.Risk == "high" || d.Risk == "critical" {
		f.notifyReview(d, c, "waiting_for_person", "Consequential case is waiting for a person")
	}
	return c
}

func slaDuration(d model.Domain) time.Duration {
	hours := 24.0
	switch strings.ToLower(d.Risk) {
	case "critical", "high":
		hours = 1
	case "medium":
		hours = 8
	}
	if d.ReviewOps.SLAHours != nil {
		if v, ok := d.ReviewOps.SLAHours[strings.ToLower(d.Risk)]; ok && v > 0 {
			hours = v
		} else if v, ok := d.ReviewOps.SLAHours["default"]; ok && v > 0 {
			hours = v
		}
	}
	return time.Duration(hours * float64(time.Hour))
}

func claimLease(d model.Domain) time.Duration {
	if d.ReviewOps.ClaimLeaseSeconds > 0 {
		return time.Duration(d.ReviewOps.ClaimLeaseSeconds) * time.Second
	}
	return defaultClaimLease
}

func (f *Factory) ClaimCase(caseID, actorID, sessionID string) (model.ReviewClaim, error) {
	c, err := f.getCase(caseID)
	if err != nil {
		return model.ReviewClaim{}, err
	}
	if c.Condition != model.CaseWaitingForPerson {
		return model.ReviewClaim{}, f.refuse("claim", "only a case waiting for a person can be claimed")
	}
	d, err := f.getDomain(c.DomainID)
	if err != nil {
		return model.ReviewClaim{}, err
	}
	person, err := f.person(actorID)
	if err != nil {
		return model.ReviewClaim{}, err
	}
	if !f.reviewerEligible(person, d, c) {
		return model.ReviewClaim{}, f.refuse("claim", "this reviewer is not eligible for the case")
	}
	existing, err := f.liveClaim(caseID)
	if err != nil {
		return model.ReviewClaim{}, err
	}
	if existing != nil && existing.ClaimedBy != actorID {
		return model.ReviewClaim{}, f.refuse("claim", "case is already claimed")
	}
	now := f.Clock.Now()
	claim := model.ReviewClaim{
		CaseID: caseID, ClaimedBy: actorID, SessionID: sessionID,
		ClaimedAt: clock.Format(now.UTC()), ClaimedUntil: clock.Format(now.Add(claimLease(d)).UTC()),
	}
	if existing != nil {
		claim.ClaimedAt = existing.ClaimedAt
		claim.RenewedAt = clock.Format(now.UTC())
	}
	if err := f.Store.PutReviewClaim(store.ReviewClaim{
		CaseID: claim.CaseID, ClaimedBy: claim.ClaimedBy, ClaimedUntil: claim.ClaimedUntil,
		ClaimedAt: claim.ClaimedAt, SessionID: claim.SessionID, RenewedAt: claim.RenewedAt,
	}); err != nil {
		return model.ReviewClaim{}, err
	}
	c.ClaimedBy = claim.ClaimedBy
	c.ClaimedUntil = claim.ClaimedUntil
	_ = f.saveCase(c)
	f.event("review_claim", map[string]any{"case_id": caseID, "actor_id": actorID})
	return claim, nil
}

func (f *Factory) RenewClaim(caseID, actorID, sessionID string) (model.ReviewClaim, error) {
	claim, err := f.liveClaim(caseID)
	if err != nil {
		return model.ReviewClaim{}, err
	}
	if claim == nil || claim.ClaimedBy != actorID {
		return model.ReviewClaim{}, f.refuse("claim", "no live claim to renew")
	}
	return f.ClaimCase(caseID, actorID, sessionID)
}

func (f *Factory) ReleaseClaim(caseID, actorID string) error {
	claim, err := f.Store.GetReviewClaim(caseID)
	if err != nil {
		return err
	}
	if claim == nil {
		return nil
	}
	if actorID != "" && claim.ClaimedBy != actorID {
		person, perr := f.person(actorID)
		if perr != nil || (!contains(person.Authorities, "owner") && !contains(person.Authorities, "policy")) {
			return f.refuse("claim", "only the claimant or an owner can release this claim")
		}
	}
	if err := f.Store.DeleteReviewClaim(caseID); err != nil {
		return err
	}
	if c, err := f.getCase(caseID); err == nil {
		start := claim.RenewedAt
		if start == "" {
			start = claim.ClaimedAt
		}
		f.addReviewSeconds(&c, start)
		c.ClaimedBy = ""
		c.ClaimedUntil = ""
		_ = f.saveCase(c)
	}
	f.event("review_release", map[string]any{"case_id": caseID, "actor_id": actorID})
	return nil
}

func (f *Factory) ReviewQueue(actorID, domainID, skill string) ([]model.ReviewQueueItem, error) {
	person, err := f.person(actorID)
	if err != nil {
		return nil, err
	}
	all, err := f.Store.Find("case", "condition", string(model.CaseWaitingForPerson))
	if err != nil {
		return nil, err
	}
	now := f.Clock.Now()
	var out []model.ReviewQueueItem
	for _, raw := range all {
		c, err := decode[model.Case](raw)
		if err != nil {
			continue
		}
		if domainID != "" && c.DomainID != domainID {
			continue
		}
		d, err := f.getDomain(c.DomainID)
		if err != nil {
			continue
		}
		if skill != "" && d.Skill != "" && !strings.Contains(strings.ToLower(d.Skill), strings.ToLower(skill)) && !contains(person.Skills, skill) {
			continue
		}
		if !f.reviewerEligible(person, d, c) {
			continue
		}
		claim, _ := f.liveClaim(c.ID)
		if claim != nil && claim.ClaimedBy != actorID {
			continue
		}
		doubt := 0.0
		if c.ProposalID != "" {
			if prop, err := f.getProposal(c.ProposalID); err == nil {
				doubt = prop.Doubt
			}
		}
		age := 0.0
		if c.WaitingSince != "" {
			if t, err := clock.Parse(c.WaitingSince); err == nil {
				age = now.Sub(t).Seconds()
			}
		} else if c.CreatedAt != "" {
			if t, err := clock.Parse(c.CreatedAt); err == nil {
				age = now.Sub(t).Seconds()
			}
		}
		item := model.ReviewQueueItem{
			CaseID: c.ID, DomainID: c.DomainID, ProposalID: c.ProposalID, Risk: d.Risk, Doubt: doubt,
			AgeSeconds: age, Priority: reviewPriority(d.Risk, doubt, age), ReviewRoute: c.ReviewRoute,
			RequiredAuthority: first(c.RequiredAuthority, "clerk"), SLADueAt: c.SLADueAt,
			ReviewSeconds: c.ReviewSeconds, ExpertTimeLimit: d.ExpertTimeLimit, CalibrationRequired: c.CalibrationRequired,
		}
		if claim != nil {
			item.ClaimedBy = claim.ClaimedBy
			item.ClaimedUntil = claim.ClaimedUntil
		}
		out = append(out, item)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Priority == out[j].Priority {
			return out[i].CaseID < out[j].CaseID
		}
		return out[i].Priority > out[j].Priority
	})
	return out, nil
}

func reviewPriority(risk string, doubt, ageSeconds float64) float64 {
	weight := 1.0
	switch strings.ToLower(risk) {
	case "critical":
		weight = 4
	case "high":
		weight = 3
	case "medium":
		weight = 2
	}
	return weight*1000 + doubt*100 + ageSeconds/60
}

func (f *Factory) reviewerEligible(person model.Person, d model.Domain, c model.Case) bool {
	if !hasAuthority(person, d, "decide") && !contains(person.Authorities, "owner") {
		return false
	}
	need := first(c.RequiredAuthority, "clerk")
	if authorityRank(speakerAuthority(person)) < authorityRank(need) && !contains(person.Authorities, "owner") {
		return false
	}
	if len(person.Skills) > 0 && d.Skill != "" {
		matched := false
		skill := strings.ToLower(d.Skill)
		for _, item := range person.Skills {
			if strings.Contains(skill, strings.ToLower(item)) || strings.EqualFold(item, d.PackID) || strings.EqualFold(item, d.ID) {
				matched = true
				break
			}
		}
		if !matched {
			return false
		}
	}
	if len(person.DomainIDs) > 0 && !contains(person.DomainIDs, d.ID) {
		return false
	}
	return true
}

func (f *Factory) liveClaim(caseID string) (*model.ReviewClaim, error) {
	raw, err := f.Store.GetReviewClaim(caseID)
	if err != nil || raw == nil {
		return nil, err
	}
	if raw.ClaimedUntil != "" && clock.After(f.Clock.NowISO(), raw.ClaimedUntil) {
		_ = f.Store.DeleteReviewClaim(caseID)
		return nil, nil
	}
	claim := model.ReviewClaim{
		CaseID: raw.CaseID, ClaimedBy: raw.ClaimedBy, ClaimedUntil: raw.ClaimedUntil,
		ClaimedAt: raw.ClaimedAt, SessionID: raw.SessionID, RenewedAt: raw.RenewedAt,
	}
	return &claim, nil
}

func (f *Factory) assertReviewAccess(c model.Case, d model.Domain, actorID, standingID string) error {
	if standingID != "" {
		return nil
	}
	person, err := f.person(actorID)
	if err != nil {
		return err
	}
	if c.RequiredAuthority != "" && authorityRank(speakerAuthority(person)) < authorityRank(c.RequiredAuthority) && !contains(person.Authorities, "owner") {
		return f.refuse("Decide", "this case is escalated to "+c.RequiredAuthority)
	}
	claim, err := f.liveClaim(c.ID)
	if err != nil {
		return err
	}
	if claim != nil && claim.ClaimedBy != actorID {
		return f.refuse("Decide", "case is claimed by another reviewer")
	}
	return nil
}

func (f *Factory) maybeCalibrationVote(proposalID, actorID, verdict, comment, standingID string, fieldDecisions []model.FieldDecision) (model.Decision, bool, error) {
	if standingID != "" {
		return model.Decision{}, false, nil
	}
	prop, err := f.getProposal(proposalID)
	if err != nil {
		return model.Decision{}, false, err
	}
	c, err := f.getCase(prop.CaseID)
	if err != nil {
		return model.Decision{}, false, err
	}
	if !c.CalibrationRequired || c.CalibrationStatus == "agreed" || c.CalibrationStatus == "disagreed" {
		return model.Decision{}, false, nil
	}
	d, err := f.getDomain(c.DomainID)
	if err != nil {
		return model.Decision{}, false, err
	}
	if err := f.assertReviewAccess(c, d, actorID, standingID); err != nil {
		return model.Decision{}, true, err
	}
	person, err := f.person(actorID)
	if err != nil {
		return model.Decision{}, true, err
	}
	if !hasAuthority(person, d, "decide") {
		return model.Decision{}, true, f.refuse("Decide", "the person lacks authority")
	}
	if !validDecisionVerdict(verdict) {
		return model.Decision{}, true, f.refuse("Decide", "verdict must be accept or reject")
	}
	existing, _ := f.Store.Find("calibration_review", "proposal_id", proposalID)
	for _, raw := range existing {
		rev, err := decode[model.CalibrationReview](raw)
		if err == nil && rev.ActorID == actorID {
			return model.Decision{}, true, f.refuse("Decide", "this reviewer already submitted a calibration vote")
		}
	}
	vote := model.CalibrationReview{
		ID: ids.New("cal"), CaseID: c.ID, ProposalID: prop.ID, DomainID: d.ID,
		ActorID: actorID, Verdict: verdict, Comment: comment, CreatedAt: f.Clock.NowISO(),
	}
	if prepared, prepErr := f.prepareDecision(proposalID, actorID, verdict, comment, standingID, fieldDecisions, false, "", true); prepErr == nil {
		vote.FieldDecisions = prepared.dec.FieldDecisions
	} else if len(fieldDecisions) > 0 {
		vote.FieldDecisions = append([]model.FieldDecision{}, fieldDecisions...)
	}
	if err := f.save("calibration_review", vote.ID, vote); err != nil {
		return model.Decision{}, true, err
	}
	votes := append(existing, map[string]any{"actor_id": actorID, "verdict": verdict})
	if len(existing) == 0 {
		c.CalibrationStatus = "awaiting_second"
		_ = f.saveCase(c)
		f.event("calibration_vote", map[string]any{"case_id": c.ID, "actor_id": actorID, "verdict": verdict})
		return model.Decision{
			ID: vote.ID, ProposalID: prop.ID, CaseID: c.ID, ActorID: actorID, ActorKind: "person",
			Verdict: verdict, Comment: comment, DecidedAt: vote.CreatedAt, Calibration: true,
		}, true, nil
	}
	firstVote, _ := decode[model.CalibrationReview](existing[0])
	if firstVote.Verdict == verdict {
		c.CalibrationStatus = "agreed"
		c.CalibrationRequired = false
		_ = f.saveCase(c)
		f.event("calibration_agreed", map[string]any{"case_id": c.ID, "verdict": verdict})
		return model.Decision{}, false, nil
	}
	c.CalibrationStatus = "disagreed"
	c.RequiredAuthority = "owner"
	_ = f.saveCase(c)
	f.notifyReview(d, c, "calibration_disagreement", "Independent reviewers disagreed; rubric may be ambiguous")
	f.event("calibration_disagreed", map[string]any{"case_id": c.ID, "votes": votes})
	return model.Decision{
		ID: vote.ID, ProposalID: prop.ID, CaseID: c.ID, ActorID: actorID, ActorKind: "person",
		Verdict: verdict, Comment: comment, DecidedAt: vote.CreatedAt, Calibration: true, CalibrationComplete: true,
	}, true, nil
}

func (f *Factory) CalibrationReport(domainID string) (model.CalibrationReport, error) {
	all, err := f.Store.All("calibration_review")
	if err != nil {
		return model.CalibrationReport{}, err
	}
	byProposal := map[string][]model.CalibrationReview{}
	for _, raw := range all {
		rev, err := decode[model.CalibrationReview](raw)
		if err != nil {
			continue
		}
		if domainID != "" && rev.DomainID != domainID {
			continue
		}
		byProposal[rev.ProposalID] = append(byProposal[rev.ProposalID], rev)
	}
	report := model.CalibrationReport{DomainID: domainID, ByVerdict: map[string]int{}}
	var bothAccept, bothReject, firstAcceptSecondReject, firstRejectSecondAccept int
	for _, votes := range byProposal {
		if len(votes) < 2 {
			continue
		}
		sort.Slice(votes, func(i, j int) bool { return votes[i].CreatedAt < votes[j].CreatedAt })
		a, b := votes[0], votes[1]
		report.Pairs++
		report.ByVerdict[a.Verdict]++
		report.ByVerdict[b.Verdict]++
		if a.Verdict == b.Verdict {
			report.Agreed++
			if a.Verdict == "accept" {
				bothAccept++
			} else {
				bothReject++
			}
		} else {
			report.Disagreed++
			report.AmbiguousCases = append(report.AmbiguousCases, a.CaseID)
			if a.Verdict == "accept" {
				firstAcceptSecondReject++
			} else {
				firstRejectSecondAccept++
			}
		}
	}
	if report.Pairs > 0 {
		report.RawAgreement = float64(report.Agreed) / float64(report.Pairs)
		n := float64(report.Pairs)
		pYesA := float64(bothAccept+firstAcceptSecondReject) / n
		pYesB := float64(bothAccept+firstRejectSecondAccept) / n
		pNoA := 1 - pYesA
		pNoB := 1 - pYesB
		pe := pYesA*pYesB + pNoA*pNoB
		if pe < 1 {
			report.CohenKappa = (report.RawAgreement - pe) / (1 - pe)
		} else {
			report.CohenKappa = 1
		}
	}
	sort.Strings(report.AmbiguousCases)
	return report, nil
}

// TickReviewOps expires leases, tracks expert time, and escalates SLA breaches.
func (f *Factory) TickReviewOps() error {
	claims, err := f.Store.ListReviewClaims()
	if err != nil {
		return err
	}
	now := f.Clock.NowISO()
	for _, claim := range claims {
		c, err := f.getCase(claim.CaseID)
		if err != nil {
			continue
		}
		start := claim.RenewedAt
		if start == "" {
			start = claim.ClaimedAt
		}
		f.addReviewSeconds(&c, start)
		if claim.ClaimedUntil != "" && clock.After(now, claim.ClaimedUntil) {
			_ = f.Store.DeleteReviewClaim(claim.CaseID)
			c.ClaimedBy = ""
			c.ClaimedUntil = ""
		} else {
			claim.RenewedAt = now
			_ = f.Store.PutReviewClaim(claim)
		}
		_ = f.saveCase(c)
	}
	waiting, err := f.Store.Find("case", "condition", string(model.CaseWaitingForPerson))
	if err != nil {
		return err
	}
	for _, raw := range waiting {
		c, err := decode[model.Case](raw)
		if err != nil {
			continue
		}
		d, err := f.getDomain(c.DomainID)
		if err != nil {
			continue
		}
		limitSeconds := d.ExpertTimeLimit * 60
		if limitSeconds > 0 && c.ReviewSeconds > limitSeconds {
			f.escalateReview(d, c, "expert_time_limit")
			continue
		}
		if c.SLADueAt != "" && clock.After(now, c.SLADueAt) {
			f.escalateReview(d, c, "sla")
		}
	}
	return nil
}

func (f *Factory) addReviewSeconds(c *model.Case, start string) {
	if c == nil || start == "" {
		return
	}
	t, err := clock.Parse(start)
	if err != nil {
		return
	}
	delta := f.Clock.Now().Sub(t).Seconds()
	if delta > 0 {
		c.ReviewSeconds += delta
	}
}

func (f *Factory) escalateReview(d model.Domain, c model.Case, reason string) {
	next := nextReviewAuthority(first(c.RequiredAuthority, "clerk"))
	if next == c.RequiredAuthority {
		return
	}
	c.RequiredAuthority = next
	c.SLADueAt = clock.Format(f.Clock.Now().Add(slaDuration(d)).UTC())
	_ = f.saveCase(c)
	f.notifyReview(d, c, "review_escalation", "Review escalated to "+next+" after "+reason)
	f.event("review_escalation", map[string]any{"case_id": c.ID, "to": next, "reason": reason})
}

func nextReviewAuthority(current string) string {
	switch current {
	case "clerk", "":
		return "expert"
	case "expert":
		return "owner"
	default:
		return "owner"
	}
}

func (f *Factory) notifyReview(d model.Domain, c model.Case, kind, title string) {
	note := model.OwnerNotification{
		ID: ids.New("note"), DomainID: d.ID, Kind: kind, Title: title,
		Body: title + " (" + c.ID + ")", RefID: c.ID, CreatedAt: f.Clock.NowISO(),
		Payload: map[string]any{"case_id": c.ID, "risk": d.Risk, "route": c.ReviewRoute, "required_authority": c.RequiredAuthority},
	}
	_ = f.save("owner_notification", note.ID, note)
	payload := map[string]any{"kind": kind, "title": title, "case_id": c.ID, "domain_id": d.ID, "risk": d.Risk}
	webhook := first(d.ReviewOps.NotifyWebhook, os.Getenv("AGENT_FACTORY_REVIEW_WEBHOOK_URL"))
	slack := first(d.ReviewOps.NotifySlack, os.Getenv("AGENT_FACTORY_SLACK_WEBHOOK_URL"))
	email := first(d.ReviewOps.NotifyEmail, os.Getenv("AGENT_FACTORY_EMAIL_WEBHOOK"))
	if webhook != "" {
		f.postReviewNotice(webhook, payload)
	}
	if slack != "" {
		f.postReviewNotice(slack, map[string]any{"text": title + " " + c.ID})
	}
	if email != "" {
		if strings.Contains(email, "://") {
			f.postReviewNotice(email, payload)
		} else {
			note.Payload["email"] = email
			_ = f.save("owner_notification", note.ID, note)
		}
	}
}

func (f *Factory) postReviewNotice(rawURL string, payload map[string]any) {
	body, err := json.Marshal(payload)
	if err != nil {
		return
	}
	client := f.EgressPolicy().Client(10 * time.Second)
	req, err := http.NewRequest(http.MethodPost, rawURL, bytes.NewReader(body))
	if err != nil {
		return
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := client.Do(req)
	if err != nil {
		f.event("review_notify_failed", map[string]any{"url": rawURL, "error": err.Error()})
		return
	}
	_ = resp.Body.Close()
}
