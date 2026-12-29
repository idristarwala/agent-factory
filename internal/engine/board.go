package engine

import (
	"context"
	"database/sql"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/idristarwala/agent-factory/internal/errs"
	"github.com/idristarwala/agent-factory/internal/ids"
	"github.com/idristarwala/agent-factory/internal/model"
	"github.com/idristarwala/agent-factory/internal/store"
)

const (
	defaultMaxBoardRounds = 16
	defaultMaxCaseTokens  = 16000
)

var mentionRE = regexp.MustCompile(`@([A-Za-z0-9][A-Za-z0-9_-]*)`)

func normalizeSwarmPolicy(p model.SwarmPolicy, specialist model.SpecialistPolicy) model.SwarmPolicy {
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

func (f *Factory) ListBoard(caseID string) ([]model.CaseBoardMessage, error) {
	if _, err := f.getCase(caseID); err != nil {
		return nil, err
	}
	return f.Store.ListBoardMessages(caseID)
}

func (f *Factory) CaseBoardView(caseID string) (model.CaseBoardView, error) {
	c, err := f.getCase(caseID)
	if err != nil {
		return model.CaseBoardView{}, err
	}
	messages, err := f.Store.ListBoardMessages(caseID)
	if err != nil {
		return model.CaseBoardView{}, err
	}
	state, _ := f.loadSwarmState(c)
	return model.CaseBoardView{
		CaseID: caseID, Messages: messages, Roster: state.Roster,
		Trajectory: f.caseTrajectory(c, messages, state), State: state,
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

func (f *Factory) PostBoardMessage(caseID string, in BoardPostInput) (model.CaseBoardMessage, error) {
	c, err := f.getCase(caseID)
	if err != nil {
		return model.CaseBoardMessage{}, err
	}
	d, err := f.getDomain(c.DomainID)
	if err != nil {
		return model.CaseBoardMessage{}, err
	}
	if strings.TrimSpace(in.ActorID) == "" {
		return model.CaseBoardMessage{}, f.refuse("Board", "an authenticated actor is required")
	}
	person, err := f.person(in.ActorID)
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
		return model.CaseBoardMessage{}, f.refuse("Board", "board kind must be finding, challenge, revision, steer, verdict, or handoff")
	}
	body := strings.TrimSpace(in.Body)
	if body == "" {
		return model.CaseBoardMessage{}, f.refuse("Board", "board body is required")
	}
	msg, err := f.appendBoard(c, d, in.ActorID, first(in.AuthorRole, "operator"), kind, body, in.Mentions, in.EvidenceRefs, in.TokenUsage, false)
	if err != nil {
		return model.CaseBoardMessage{}, err
	}
	if kind == model.BoardKindSteer || kind == model.BoardKindHandoff {
		_ = f.wakeMentioned(c, d, msg)
	}
	return msg, nil
}

func (f *Factory) appendBoard(c model.Case, d model.Domain, authorID, role, kind, body string, mentions, refs []string, usage model.TokenUsage, dryRun bool) (model.CaseBoardMessage, error) {
	f.swarmMu.Lock()
	defer f.swarmMu.Unlock()
	policy := normalizeSwarmPolicy(d.SwarmPolicy, d.SpecialistPolicy)
	state, _ := f.loadSwarmState(c)
	tokens := usage.TotalTokens
	if tokens == 0 {
		tokens = usage.PromptTokens + usage.CompletionTokens
	}
	if state.Rounds >= policy.MaxBoardRounds {
		state.CapReason = "max_board_rounds"
		_ = f.saveSwarmState(c, state, dryRun)
		return model.CaseBoardMessage{}, f.refuse("Board", "max_board_rounds reached")
	}
	if policy.MaxCaseTokens > 0 && state.Tokens+tokens > policy.MaxCaseTokens {
		state.CapReason = "max_case_tokens"
		_ = f.saveSwarmState(c, state, dryRun)
		return model.CaseBoardMessage{}, f.refuse("Board", "max_case_tokens reached")
	}
	msg := model.CaseBoardMessage{
		ID: ids.New("brd"), CaseID: c.ID, AuthorID: authorID, AuthorRole: role,
		Mentions: ParseMentions(body, mentions), EvidenceRefs: append([]string{}, refs...),
		Kind: kind, Body: body, TokenUsage: usage, CreatedAt: f.Clock.NowISO(),
	}
	if dryRun {
		msg.Seq = state.Rounds + 1
		return msg, nil
	}
	saved, err := f.Store.AppendBoardMessage(msg)
	if err != nil {
		return model.CaseBoardMessage{}, err
	}
	state.Rounds++
	state.Tokens += tokens
	state.Telemetry.BoardRounds = state.Rounds
	state.Telemetry.CaseTokens = state.Tokens
	_ = f.saveSwarmState(c, state, false)
	f.event("case_board", map[string]any{"case_id": c.ID, "seq": saved.Seq, "kind": saved.Kind, "author_role": saved.AuthorRole, "mentions": saved.Mentions})
	f.publishBoard(c.ID, saved)
	return saved, nil
}

func (f *Factory) SubscribeBoard(caseID string) (<-chan model.CaseBoardMessage, func()) {
	ch := make(chan model.CaseBoardMessage, 16)
	f.boardMu.Lock()
	if f.boardSubs == nil {
		f.boardSubs = map[string][]chan model.CaseBoardMessage{}
	}
	f.boardSubs[caseID] = append(f.boardSubs[caseID], ch)
	f.boardMu.Unlock()
	stop := make(chan struct{})
	if f.Store != nil {
		scoped := f.Store
		if tenant := f.Store.CurrentTenant(); tenant != "" {
			scoped = f.Store.For(store.WithTenant(context.Background(), tenant))
		}
		peer, peerCancel := scoped.SubscribeNotify("board")
		go func() {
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
			f.boardMu.Lock()
			defer f.boardMu.Unlock()
			subs := f.boardSubs[caseID]
			kept := subs[:0]
			for _, item := range subs {
				if item != ch {
					kept = append(kept, item)
				}
			}
			if len(kept) == 0 {
				delete(f.boardSubs, caseID)
			} else {
				f.boardSubs[caseID] = kept
			}
			close(ch)
		})
	}
	return ch, cancel
}

func (f *Factory) publishBoard(caseID string, msg model.CaseBoardMessage) {
	if f.Store != nil {
		f.Store.Notify("board", caseID)
	}
	f.boardMu.Lock()
	subs := append([]chan model.CaseBoardMessage{}, f.boardSubs[caseID]...)
	f.boardMu.Unlock()
	_ = msg
	_ = subs
}

func (f *Factory) loadSwarmState(c model.Case) (model.SwarmState, error) {
	id := first(c.SwarmStateID, "swarm-"+c.ID)
	raw, err := f.Store.Get("swarm_state", id)
	if err != nil {
		return model.SwarmState{}, err
	}
	if raw == nil {
		return model.SwarmState{ID: id, CaseID: c.ID, DomainID: c.DomainID, Roster: []model.SwarmRosterEntry{}}, nil
	}
	return decode[model.SwarmState](raw)
}

func (f *Factory) saveSwarmState(c model.Case, state model.SwarmState, dryRun bool) error {
	if dryRun {
		return nil
	}
	if state.ID == "" {
		state.ID = first(c.SwarmStateID, "swarm-"+c.ID)
	}
	state.CaseID = c.ID
	state.DomainID = c.DomainID
	state.UpdatedAt = f.Clock.NowISO()
	if err := f.save("swarm_state", state.ID, state); err != nil {
		return err
	}
	fresh, err := f.getCase(c.ID)
	if err != nil {
		return err
	}
	if fresh.SwarmStateID != state.ID {
		fresh.SwarmStateID = state.ID
		fresh.UpdatedAt = f.Clock.NowISO()
		return f.save("case", fresh.ID, fresh)
	}
	return nil
}

func (f *Factory) parkSpecialist(c model.Case, d model.Domain, spec model.SpecialistTemplate, dryRun bool) error {
	f.swarmMu.Lock()
	defer f.swarmMu.Unlock()
	state, _ := f.loadSwarmState(c)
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
	return f.saveSwarmState(c, state, dryRun)
}

func (f *Factory) wakeSpecialist(c model.Case, spec model.SpecialistTemplate, dryRun bool) (bool, error) {
	f.swarmMu.Lock()
	defer f.swarmMu.Unlock()
	state, _ := f.loadSwarmState(c)
	id := first(spec.ID, spec.Role)
	for i, entry := range state.Roster {
		if entry.ID == id || strings.EqualFold(entry.Role, spec.Role) || strings.EqualFold(entry.ID, spec.Role) {
			if !entry.Parked && entry.Status == "running" {
				return true, nil
			}
			state.Roster[i].Parked = false
			state.Roster[i].Status = "running"
			state.Roster[i].ToolStatus = "awake"
			return true, f.saveSwarmState(c, state, dryRun)
		}
	}
	state.Roster = append(state.Roster, model.SwarmRosterEntry{
		ID: id, Role: first(spec.Role, id), Model: first(spec.ModelTier, "worker"),
		Owns: append([]string{}, spec.Owns...), MustNotTouch: append([]string{}, spec.MustNotTouch...),
		DoneCriteria: append([]string{}, spec.DoneCriteria...), Status: "running", Parked: false, ToolStatus: "awake",
	})
	return true, f.saveSwarmState(c, state, dryRun)
}

func (f *Factory) specialistIsMentioned(msg model.CaseBoardMessage, spec model.SpecialistTemplate) bool {
	id := strings.ToLower(first(spec.ID, spec.Role))
	role := strings.ToLower(spec.Role)
	for _, mention := range msg.Mentions {
		if mention == id || mention == role {
			return true
		}
	}
	return false
}

func (f *Factory) wakeMentioned(c model.Case, d model.Domain, msg model.CaseBoardMessage) error {
	f.swarmMu.Lock()
	defer f.swarmMu.Unlock()
	state, _ := f.loadSwarmState(c)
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
	if err := f.saveSwarmState(c, state, false); err != nil {
		return err
	}
	open, err := f.Store.HasOpenWork(c.ID)
	if err != nil {
		return err
	}
	if open {
		return nil
	}
	now := f.Clock.NowISO()
	return f.Store.Tx(func(tx *sql.Tx) error {
		return f.Store.EnqueueWork(tx, model.WorkItem{
			ID: ids.New("work"), CaseID: c.ID, Kind: "advance", Status: "ready",
			NextAttemptAt: now, CreatedAt: now,
		})
	})
}

func (f *Factory) recordRosterUsage(c model.Case, spec model.SpecialistTemplate, usage model.TokenUsage, status, toolStatus string, dryRun bool) {
	f.swarmMu.Lock()
	defer f.swarmMu.Unlock()
	state, _ := f.loadSwarmState(c)
	id := first(spec.ID, spec.Role)
	for i, entry := range state.Roster {
		if entry.ID == id || entry.Role == spec.Role {
			state.Roster[i].TokenUsage = addUsage(entry.TokenUsage, usage)
			state.Roster[i].Status = status
			state.Roster[i].ToolStatus = toolStatus
			state.Roster[i].Parked = status == "idle"
			_ = f.saveSwarmState(c, state, dryRun)
			return
		}
	}
}

func (f *Factory) boardContextFor(c model.Case, spec model.SpecialistTemplate) string {
	messages, err := f.Store.ListBoardMessages(c.ID)
	if err != nil || len(messages) == 0 {
		return ""
	}
	id := strings.ToLower(first(spec.ID, spec.Role))
	role := strings.ToLower(spec.Role)
	share := false
	if d, err := f.getDomain(c.DomainID); err == nil {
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
