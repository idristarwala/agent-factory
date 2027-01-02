package runtime

import (
	"database/sql"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/idristarwala/agent-factory/internal/errs"
	"github.com/idristarwala/agent-factory/internal/ids"
	"github.com/idristarwala/agent-factory/internal/model"
	"github.com/idristarwala/agent-factory/internal/obs"
	"github.com/idristarwala/agent-factory/internal/store"
)

const (
	defaultMaxBoardRounds = 16
	defaultMaxCaseTokens  = 16000
)

var mentionRE = regexp.MustCompile(`@([A-Za-z0-9][A-Za-z0-9_-]*)`)

func NormalizeSwarmPolicy(p model.SwarmPolicy, specialist model.SpecialistPolicy) model.SwarmPolicy {
	if p.MaxBoardRounds <= 0 {
		p.MaxBoardRounds = defaultMaxBoardRounds
	}
	if p.MaxCaseTokens <= 0 {
		if specialist.MaxTotalTokens > 0 {
			p.MaxCaseTokens = specialist.MaxTotalTokens
		} else {
			p.MaxCaseTokens = defaultMaxCaseTokens
		}
	}
	return p
}

// ParseMentions extracts unique @handles from a board body.
func ParseMentions(body string, extra []string) []string {
	seen := map[string]bool{}
	var out []string
	add := func(raw string) {
		id := strings.ToLower(strings.TrimPrefix(strings.TrimSpace(raw), "@"))
		if id == "" || seen[id] {
			return
		}
		seen[id] = true
		out = append(out, id)
	}
	for _, match := range mentionRE.FindAllStringSubmatch(body, -1) {
		if len(match) > 1 {
			add(match[1])
		}
	}
	for _, item := range extra {
		add(item)
	}
	return out
}

func (r *Runner) ListBoard(caseID string) ([]model.CaseBoardMessage, error) {
	if _, err := r.host.GetCase(caseID); err != nil {
		return nil, err
	}
	return r.host.Store().ListBoardMessages(caseID)
}

func (r *Runner) CaseBoardView(caseID string) (model.CaseBoardView, error) {
	c, err := r.host.GetCase(caseID)
	if err != nil {
		return model.CaseBoardView{}, err
	}
	messages, err := r.host.Store().ListBoardMessages(caseID)
	if err != nil {
		return model.CaseBoardView{}, err
	}
	state, _ := r.LoadSwarmState(c)
	return model.CaseBoardView{
		CaseID: caseID, Messages: messages, Roster: state.Roster,
		Trajectory: r.caseTrajectory(c, messages, state), State: state,
	}, nil
}

type BoardPostInput struct {
	ActorID      string
	AuthorRole   string
	Kind         string
	Body         string
	Mentions     []string
	EvidenceRefs []string
	TokenUsage   model.TokenUsage
}

func (r *Runner) PostBoardMessage(caseID string, in BoardPostInput) (model.CaseBoardMessage, error) {
	c, err := r.host.GetCase(caseID)
	if err != nil {
		return model.CaseBoardMessage{}, err
	}
	d, err := r.host.GetDomain(c.DomainID)
	if err != nil {
		return model.CaseBoardMessage{}, err
	}
	if strings.TrimSpace(in.ActorID) == "" {
		return model.CaseBoardMessage{}, r.host.Refuse("Board", "an authenticated actor is required")
	}
	person, err := r.host.Person(in.ActorID)
	if err != nil {
		return model.CaseBoardMessage{}, errs.NewForbidden("only a registered actor can post to the case board")
	}
	if !hasAuthority(person, d, "decide") && !contains(person.Authorities, "owner") && !contains(person.Authorities, "policy") && !contains(person.Authorities, "decide") {
		return model.CaseBoardMessage{}, errs.NewForbidden("posting to the case board requires decide, policy, or owner authority")
	}
	kind := strings.TrimSpace(in.Kind)
	if kind == "" {
		kind = model.BoardKindSteer
	}
	if !model.ValidBoardKind(kind) {
		return model.CaseBoardMessage{}, r.host.Refuse("Board", "board kind must be finding, challenge, revision, steer, verdict, or handoff")
	}
	body := strings.TrimSpace(in.Body)
	if body == "" {
		return model.CaseBoardMessage{}, r.host.Refuse("Board", "board body is required")
	}
	msg, err := r.AppendBoard(c, d, in.ActorID, first(in.AuthorRole, "operator"), kind, body, in.Mentions, in.EvidenceRefs, in.TokenUsage, false)
	if err != nil {
		return model.CaseBoardMessage{}, err
	}
	return msg, nil
}

func (r *Runner) appendBoard(c model.Case, d model.Domain, authorID, role, kind, body string, mentions, refs []string, usage model.TokenUsage, dryRun bool) (model.CaseBoardMessage, error) {
	r.swarmMu.Lock()
	policy := NormalizeSwarmPolicy(d.SwarmPolicy, d.SpecialistPolicy)
	state, _ := r.LoadSwarmState(c)
	tokens := usage.TotalTokens
	if tokens == 0 {
		tokens = usage.PromptTokens + usage.CompletionTokens
	}
	if state.Rounds >= policy.MaxBoardRounds {
		state.CapReason = "max_board_rounds"
		_ = r.SaveSwarmState(c, state, dryRun)
		r.swarmMu.Unlock()
		return model.CaseBoardMessage{}, r.host.Refuse("Board", "max_board_rounds reached")
	}
	if policy.MaxCaseTokens > 0 && state.Tokens+tokens > policy.MaxCaseTokens {
		state.CapReason = "max_case_tokens"
		_ = r.SaveSwarmState(c, state, dryRun)
		r.swarmMu.Unlock()
		return model.CaseBoardMessage{}, r.host.Refuse("Board", "max_case_tokens reached")
	}
	msg := model.CaseBoardMessage{
		ID: ids.New("brd"), CaseID: c.ID, AuthorID: authorID, AuthorRole: role,
		Mentions: ParseMentions(body, mentions), EvidenceRefs: append([]string{}, refs...),
		Kind: kind, Body: body, TokenUsage: usage, CreatedAt: r.host.Clock().NowISO(),
	}
	if dryRun {
		msg.Seq = state.Rounds + 1
		r.swarmMu.Unlock()
		return msg, nil
	}
	saved, err := r.host.Store().AppendBoardMessage(msg)
	if err != nil {
		r.swarmMu.Unlock()
		return model.CaseBoardMessage{}, err
	}
	state.Rounds++
	state.Tokens += tokens
	state.Telemetry.BoardRounds = state.Rounds
	state.Telemetry.CaseTokens = state.Tokens
	_ = r.SaveSwarmState(c, state, false)
	withinBudget := state.Rounds < policy.MaxBoardRounds && (policy.MaxCaseTokens <= 0 || state.Tokens < policy.MaxCaseTokens)
	r.swarmMu.Unlock()

	r.host.Event("case_board", map[string]any{
		"case_id":       c.ID,
		"domain_id":     c.DomainID,
		"seq":           saved.Seq,
		"kind":          saved.Kind,
		"author_id":     saved.AuthorID,
		"author_role":   saved.AuthorRole,
		"mentions":      saved.Mentions,
		"evidence_refs": saved.EvidenceRefs,
		"body":          saved.Body,
	})
	r.PublishBoard(c.ID, saved)
	if len(saved.Mentions) > 0 && withinBudget {
		_ = r.WakeMentioned(c, d, saved)
	}
	return saved, nil
}

// SubscribeBoard sends new board messages until cancel is called, then closes
// the channel. The sending goroutine closes it, so a send never meets a closed
// channel.
func (r *Runner) SubscribeBoard(caseID string) (<-chan model.CaseBoardMessage, func()) {
	ch := make(chan model.CaseBoardMessage, 16)
	r.boardMu.Lock()
	if r.boardSubs == nil {
		r.boardSubs = map[string][]chan model.CaseBoardMessage{}
	}
	r.boardSubs[caseID] = append(r.boardSubs[caseID], ch)
	r.boardMu.Unlock()
	stop := make(chan struct{})
	sending := r.host.Store() != nil
	if sending {
		scoped := r.host.Store()
		if tenant := r.host.Store().CurrentTenant(); tenant != "" {
			scoped = r.host.Store().For(store.WithTenant(r.live(caseID), tenant))
		}
		peer, peerCancel := scoped.SubscribeNotify("board")
		go func() {
			defer close(ch)
			defer peerCancel()
			seen := 0
			if msgs, err := scoped.ListBoardMessages(caseID); err == nil {
				seen = len(msgs)
			}
			poll := time.NewTicker(200 * time.Millisecond)
			defer poll.Stop()
			flush := func() {
				msgs, err := scoped.ListBoardMessages(caseID)
				if err != nil {
					return
				}
				if seen > len(msgs) {
					seen = 0
				}
				for _, msg := range msgs[seen:] {
					select {
					case <-stop:
						return
					default:
					}
					select {
					case ch <- msg:
					default:
					}
				}
				seen = len(msgs)
			}
			for {
				select {
				case <-stop:
					return
				case payload, ok := <-peer:
					if !ok {
						return
					}
					if payload.ID != "" && payload.ID != caseID {
						continue
					}
					flush()
				case <-poll.C:
					if scoped.Dialect() != store.Postgres {
						flush()
					}
				}
			}
		}()
	}
	var once sync.Once
	cancel := func() {
		once.Do(func() {
			close(stop)
			r.boardMu.Lock()
			defer r.boardMu.Unlock()
			subs := r.boardSubs[caseID]
			kept := subs[:0]
			for _, item := range subs {
				if item != ch {
					kept = append(kept, item)
				}
			}
			if len(kept) == 0 {
				delete(r.boardSubs, caseID)
			} else {
				r.boardSubs[caseID] = kept
			}
			if !sending {
				close(ch)
			}
		})
	}
	return ch, cancel
}

func (r *Runner) PublishBoard(caseID string, msg model.CaseBoardMessage) {
	if r.host.Store() != nil {
		r.host.Store().Notify("board", caseID)
	}
	r.boardMu.Lock()
	subs := append([]chan model.CaseBoardMessage{}, r.boardSubs[caseID]...)
	r.boardMu.Unlock()
	_ = msg
	_ = subs
}

func (r *Runner) LoadSwarmState(c model.Case) (model.SwarmState, error) {
	id := first(c.SwarmStateID, "swarm-"+c.ID)
	raw, err := r.host.Store().Get("swarm_state", id)
	if err != nil {
		return model.SwarmState{}, err
	}
	if raw == nil {
		return model.SwarmState{ID: id, CaseID: c.ID, DomainID: c.DomainID, Roster: []model.SwarmRosterEntry{}}, nil
	}
	return decode[model.SwarmState](raw)
}

func (r *Runner) SaveSwarmState(c model.Case, state model.SwarmState, dryRun bool) error {
	if dryRun {
		return nil
	}
	if state.ID == "" {
		state.ID = first(c.SwarmStateID, "swarm-"+c.ID)
	}
	state.CaseID = c.ID
	state.DomainID = c.DomainID
	state.UpdatedAt = r.host.Clock().NowISO()
	if err := r.host.Save("swarm_state", state.ID, state); err != nil {
		return err
	}
	fresh, err := r.host.GetCase(c.ID)
	if err != nil {
		return err
	}
	if fresh.SwarmStateID != state.ID {
		fresh.SwarmStateID = state.ID
		fresh.UpdatedAt = r.host.Clock().NowISO()
		return r.host.Save("case", fresh.ID, fresh)
	}
	return nil
}

func (r *Runner) ParkSpecialist(c model.Case, d model.Domain, spec model.SpecialistTemplate, dryRun bool) error {
	r.swarmMu.Lock()
	defer r.swarmMu.Unlock()
	state, _ := r.LoadSwarmState(c)
	id := first(spec.ID, spec.Role)
	found := false
	for i, entry := range state.Roster {
		if entry.ID == id || entry.Role == spec.Role {
			state.Roster[i].Parked = true
			state.Roster[i].Status = "idle"
			found = true
			break
		}
	}
	if !found {
		state.Roster = append(state.Roster, model.SwarmRosterEntry{
			ID: id, Role: first(spec.Role, id), Model: first(spec.ModelTier, "worker"),
			Owns: append([]string{}, spec.Owns...), MustNotTouch: append([]string{}, spec.MustNotTouch...),
			DoneCriteria: append([]string{}, spec.DoneCriteria...), Status: "idle", Parked: true, ToolStatus: "parked",
		})
	}
	return r.SaveSwarmState(c, state, dryRun)
}

func (r *Runner) WakeSpecialist(c model.Case, spec model.SpecialistTemplate, dryRun bool) (bool, error) {
	r.swarmMu.Lock()
	defer r.swarmMu.Unlock()
	state, _ := r.LoadSwarmState(c)
	id := first(spec.ID, spec.Role)
	for i, entry := range state.Roster {
		if entry.ID == id || strings.EqualFold(entry.Role, spec.Role) || strings.EqualFold(entry.ID, spec.Role) {
			if !entry.Parked && entry.Status == "running" {
				return true, nil
			}
			state.Roster[i].Parked = false
			state.Roster[i].Status = "running"
			state.Roster[i].ToolStatus = "awake"
			return true, r.SaveSwarmState(c, state, dryRun)
		}
	}
	state.Roster = append(state.Roster, model.SwarmRosterEntry{
		ID: id, Role: first(spec.Role, id), Model: first(spec.ModelTier, "worker"),
		Owns: append([]string{}, spec.Owns...), MustNotTouch: append([]string{}, spec.MustNotTouch...),
		DoneCriteria: append([]string{}, spec.DoneCriteria...), Status: "running", Parked: false, ToolStatus: "awake",
	})
	return true, r.SaveSwarmState(c, state, dryRun)
}

func (r *Runner) SpecialistIsMentioned(msg model.CaseBoardMessage, spec model.SpecialistTemplate) bool {
	id := strings.ToLower(first(spec.ID, spec.Role))
	role := strings.ToLower(spec.Role)
	for _, mention := range msg.Mentions {
		if mention == id || mention == role {
			return true
		}
	}
	return false
}

func (r *Runner) WakeMentioned(c model.Case, d model.Domain, msg model.CaseBoardMessage) error {
	r.swarmMu.Lock()
	defer r.swarmMu.Unlock()
	state, _ := r.LoadSwarmState(c)
	changed := false
	for i, entry := range state.Roster {
		for _, mention := range msg.Mentions {
			if mention == strings.ToLower(entry.ID) || mention == strings.ToLower(entry.Role) {
				state.Roster[i].Parked = false
				state.Roster[i].Status = "running"
				state.Roster[i].ToolStatus = "awake"
				changed = true
			}
		}
	}
	if !changed {
		return nil
	}
	if err := r.SaveSwarmState(c, state, false); err != nil {
		return err
	}
	open, err := r.host.Store().HasOpenWork(c.ID)
	if err != nil {
		return err
	}
	if open {
		return nil
	}
	now := r.host.Clock().NowISO()
	return r.host.Store().Tx(func(tx *sql.Tx) error {
		return r.host.Store().EnqueueWork(tx, model.WorkItem{
			ID: ids.New("work"), CaseID: c.ID, Kind: "advance", Status: "ready",
			NextAttemptAt: now, CreatedAt: now, Trace: obs.Traceparent(r.host.CallContext(c.ID)),
		})
	})
}

func (r *Runner) RecordRosterUsage(c model.Case, spec model.SpecialistTemplate, usage model.TokenUsage, status, toolStatus string, dryRun bool) {
	r.swarmMu.Lock()
	defer r.swarmMu.Unlock()
	state, _ := r.LoadSwarmState(c)
	id := first(spec.ID, spec.Role)
	for i, entry := range state.Roster {
		if entry.ID == id || entry.Role == spec.Role {
			state.Roster[i].TokenUsage = addUsage(entry.TokenUsage, usage)
			state.Roster[i].Status = status
			state.Roster[i].ToolStatus = toolStatus
			state.Roster[i].Parked = status == "idle"
			_ = r.SaveSwarmState(c, state, dryRun)
			return
		}
	}
}

func (r *Runner) BoardContextFor(c model.Case, spec model.SpecialistTemplate) string {
	messages, err := r.host.Store().ListBoardMessages(c.ID)
	if err != nil || len(messages) == 0 {
		return ""
	}
	id := strings.ToLower(first(spec.ID, spec.Role))
	role := strings.ToLower(spec.Role)
	share := false
	if d, err := r.host.GetDomain(c.DomainID); err == nil {
		share = d.SwarmPolicy.ShareFindings
	}
	var lines []string
	for _, msg := range messages {
		relevant := msg.AuthorRole == spec.Role || msg.AuthorID == spec.ID
		for _, mention := range msg.Mentions {
			if mention == id || mention == role {
				relevant = true
			}
		}
		if msg.Kind == model.BoardKindHandoff || msg.Kind == model.BoardKindSteer {
			relevant = true
		}
		if share && (msg.Kind == model.BoardKindFinding || msg.Kind == model.BoardKindChallenge || msg.Kind == model.BoardKindRevision) {
			relevant = true
		}
		if !relevant {
			continue
		}
		lines = append(lines, msg.AuthorRole+" "+msg.Kind+": "+msg.Body)
	}
	limit := 16
	if share && len(lines) > limit {
		lines = lines[len(lines)-limit:]
	}
	return strings.Join(lines, "\n")
}
