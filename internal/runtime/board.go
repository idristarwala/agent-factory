package runtime

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"regexp"
	"strings"

	"github.com/idristarwala/agent-factory/internal/errs"
	"github.com/idristarwala/agent-factory/internal/ids"
	"github.com/idristarwala/agent-factory/internal/model"
	"github.com/idristarwala/agent-factory/internal/obs"
	"github.com/idristarwala/agent-factory/internal/redact"
	"github.com/idristarwala/agent-factory/internal/streams"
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
	return r.bus().Board(caseID, 0)
}

// bus is the host's message bus. It is never nil, because the board is on it.
func (r *Runner) bus() *streams.Bus {
	if bus := r.host.Bus(); bus != nil {
		return bus
	}
	return streams.NewBus(streams.NewLocal(r.host.Store()))
}

func (r *Runner) CaseBoardView(caseID string) (model.CaseBoardView, error) {
	c, err := r.host.GetCase(caseID)
	if err != nil {
		return model.CaseBoardView{}, err
	}
	messages, err := r.bus().Board(caseID, 0)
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
	// IdempotencyKey makes a post safe to send again. The same key from the same
	// actor on the same case is one post.
	IdempotencyKey string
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
	id := ""
	if key := strings.TrimSpace(in.IdempotencyKey); key != "" {
		id = postID(c.ID, in.ActorID, key)
		if old, err := r.bus().FindPost(c.ID, id); err != nil {
			return model.CaseBoardMessage{}, err
		} else if old != nil && (old.Kind != kind || old.Body != redact.Text(body)) {
			return model.CaseBoardMessage{}, r.host.Refuse("Board", "this idempotency key was used for a different post")
		}
	}
	return r.postBoard(c, d, newPost{
		id: id, authorID: in.ActorID, role: first(in.AuthorRole, "operator"), kind: kind, body: body, mentions: in.Mentions, refs: in.EvidenceRefs, usage: in.TokenUsage, wake: true,
		by: &model.Provenance{AuthorKind: model.AuthorPerson, TaintLevel: model.TaintClean},
	}, false)
}

// newPost is a post on its way to the board.
type newPost struct {
	id, authorID, role, kind, body string
	mentions, refs                 []string
	usage                          model.TokenUsage
	by                             *model.Provenance
	// opens starts a conversation, or asks something new in the one named by thread.
	opens bool
	// thread and correlation are the conversation that the post belongs to.
	thread, correlation, deadline, status string
	also                                  []streams.ThreadRef
	cost                                  float64
	// wake queues work for the case when the post names an agent of its team.
	wake bool
}

// postID derives a stable id, so that the same step gives the same post.
func postID(parts ...string) string {
	sum := sha256.Sum256([]byte(strings.Join(parts, "\x1f")))
	return "brd-" + hex.EncodeToString(sum[:16])
}

// appendBoard puts a post on the board once. A post with a known id returns the one
// that is there, and neither counts nor wakes anyone again.
func (r *Runner) appendBoard(c model.Case, d model.Domain, in newPost, dryRun bool) (model.CaseBoardMessage, error) {
	r.swarmMu.Lock()
	defer r.swarmMu.Unlock()
	if in.id == "" && !dryRun {
		in.id = r.replayID(c.ID, in)
	}
	if in.id != "" {
		old, err := r.bus().FindPost(c.ID, in.id)
		if err != nil {
			return model.CaseBoardMessage{}, err
		}
		if old != nil {
			return *old, nil
		}
	}
	policy := NormalizeSwarmPolicy(d.SwarmPolicy, d.SpecialistPolicy)
	state, _ := r.LoadSwarmState(c)
	tokens := in.usage.TotalTokens
	if tokens == 0 {
		tokens = in.usage.PromptTokens + in.usage.CompletionTokens
	}
	if state.Rounds >= policy.MaxBoardRounds {
		state.CapReason = "max_board_rounds"
		_ = r.SaveSwarmState(c, state, dryRun)
		return model.CaseBoardMessage{}, r.host.Refuse("Board", "max_board_rounds reached")
	}
	if policy.MaxCaseTokens > 0 && state.Tokens+tokens > policy.MaxCaseTokens {
		state.CapReason = "max_case_tokens"
		_ = r.SaveSwarmState(c, state, dryRun)
		return model.CaseBoardMessage{}, r.host.Refuse("Board", "max_case_tokens reached")
	}
	msg := model.CaseBoardMessage{
		ID: first(in.id, ids.New("brd")), CaseID: c.ID, AuthorID: in.authorID, AuthorRole: in.role,
		Mentions: ParseMentions(in.body, in.mentions), EvidenceRefs: append([]string{}, in.refs...),
		Kind: in.kind, Body: redact.Text(in.body), TokenUsage: in.usage, CreatedAt: r.host.Clock().NowISO(),
		Provenance: in.by, ThreadID: in.thread, CorrelationID: in.correlation, DeadlineAt: in.deadline,
	}
	if in.opens {
		msg.ThreadID, msg.CorrelationID = first(in.thread, msg.ID), msg.ID
	}
	if dryRun {
		msg.Seq = state.Rounds + 1
		return msg, nil
	}
	var queue func(*sql.Tx) error
	if in.wake && wakeRoster(&state, msg.Mentions) {
		// The post and the work it asks for are saved together, so a crash in
		// between cannot lose the wake and a repeated post cannot add one.
		queue = func(tx *sql.Tx) error { return r.queueAdvance(tx, c.ID) }
	}
	saved, duplicate, err := r.bus().Post(r.live(c.ID), msg, c.DomainID, r.reportKey(msg), queue, func(out *streams.AgentMessage) {
		out.Status, out.Also, out.CostUSD, out.Limits = in.status, in.also, in.cost, d.SwarmPolicy.Conversation
	})
	if err != nil || duplicate {
		return saved, err
	}
	// Every post is one round, so the count heals when a crash cut off the last save.
	state.Rounds = max(state.Rounds+1, saved.Seq)
	state.Tokens += tokens
	state.Telemetry.BoardRounds = state.Rounds
	state.Telemetry.CaseTokens = state.Tokens
	_ = r.SaveSwarmState(c, state, false)
	r.host.Event("case_board", map[string]any{"case_id": c.ID, "seq": saved.Seq, "kind": saved.Kind, "author_role": saved.AuthorRole, "mentions": saved.Mentions})
	return saved, nil
}

// wakeRoster marks the named agents as running and reports whether there were any.
func wakeRoster(state *model.SwarmState, mentions []string) bool {
	woke := false
	for i, entry := range state.Roster {
		if contains(mentions, strings.ToLower(entry.ID)) || contains(mentions, strings.ToLower(entry.Role)) {
			state.Roster[i].Parked, state.Roster[i].Status, state.Roster[i].ToolStatus = false, "running", "awake"
			woke = true
		}
	}
	return woke
}

func (r *Runner) queueAdvance(tx *sql.Tx, caseID string) error {
	open, err := r.host.Store().HasOpenWorkTx(tx, caseID)
	if err != nil || open {
		return err
	}
	now := r.host.Clock().NowISO()
	return r.host.Store().EnqueueWork(tx, model.WorkItem{
		ID: ids.New("work"), CaseID: caseID, Kind: "advance", Status: "ready",
		NextAttemptAt: now, CreatedAt: now, Trace: obs.Traceparent(r.host.CallContext(caseID)),
	})
}

// SubscribeBoard sends each post made after the call, in order and as it happens,
// until cancel is called. Then the channel closes.
func (r *Runner) SubscribeBoard(caseID string) (<-chan model.CaseBoardMessage, func()) {
	ctx, cancel := context.WithCancel(r.live(caseID))
	posts, err := r.bus().WatchBoard(ctx, caseID)
	if err != nil {
		cancel()
		closed := make(chan model.CaseBoardMessage)
		close(closed)
		return closed, func() {}
	}
	return posts, cancel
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
