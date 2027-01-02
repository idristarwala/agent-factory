package runtime

import (
	"context"
	"errors"
	"log/slog"
	"sort"
	"strings"

	"github.com/idristarwala/agent-factory/internal/clock"
	"github.com/idristarwala/agent-factory/internal/model"
	"github.com/idristarwala/agent-factory/internal/redact"
	"github.com/idristarwala/agent-factory/internal/streams"
	"github.com/idristarwala/agent-factory/internal/untrusted"
)

const (
	// boardBudget bounds what one agent reads from the case stream.
	boardBudget = 24 << 10
	// sharedBudget bounds the patterns from other investigations in one proposal.
	sharedBudget = 8 << 10
	maxShared    = 20
)

func boardConsumer(spec model.SpecialistTemplate) string {
	return "agent:" + first(spec.ID, spec.Role)
}

// boardRelevant reports whether one agent should see a post. Without shared
// findings the agents work independently, so each sees only what concerns it.
func boardRelevant(msg model.CaseBoardMessage, spec model.SpecialistTemplate, share bool) bool {
	if msg.AuthorRole == spec.Role || msg.AuthorID == spec.ID || mentions(msg.Mentions, spec) {
		return true
	}
	switch msg.Kind {
	case model.BoardKindHandoff, model.BoardKindSteer:
		return true
	case model.BoardKindFinding, model.BoardKindChallenge, model.BoardKindRevision:
		return share
	}
	return false
}

func mentions(names []string, spec model.SpecialistTemplate) bool {
	for _, name := range names {
		if strings.EqualFold(name, first(spec.ID, spec.Role)) || strings.EqualFold(name, spec.Role) {
			return true
		}
	}
	return false
}

// reportKey is the key of an agent's own report. An agent reports again in full, so
// its latest report stands. A person's posts each say something else.
func (r *Runner) reportKey(msg model.CaseBoardMessage) string {
	if msg.Kind != model.BoardKindFinding && msg.Kind != model.BoardKindReply {
		return ""
	}
	if _, err := r.host.Person(msg.AuthorID); err == nil {
		return ""
	}
	return streams.FindingKeyPrefix + msg.AuthorID
}

// readBoardStream returns the posts one agent should see, and the last message it
// covers. A trial run works as if the case were new, so it sees none.
func (r *Runner) readBoardStream(ctx context.Context, c model.Case, spec model.SpecialistTemplate, dryRun bool) boardRead {
	if dryRun {
		return boardRead{read: reading{taint: model.TaintClean}}
	}
	got, err := r.boardContextFor(ctx, c, spec, r.boardCutoff(ctx, c))
	if err != nil {
		slog.Warn("case board not read", "case_id", c.ID, "agent", first(spec.ID, spec.Role), "err", err)
	}
	return got
}

// boardCutoff is the backtest cutoff for a case that is older than it. A case the
// backtest itself created has nothing from the future.
func (r *Runner) boardCutoff(ctx context.Context, c model.Case) string {
	cutoff := r.host.AsOfCutoff(ctx)
	if cutoff == "" {
		return ""
	}
	at, err := clock.Parse(cutoff)
	created, createdErr := clock.Parse(c.CreatedAt)
	if err == nil && createdErr == nil && created.After(at) {
		return ""
	}
	return cutoff
}

// boardRead is what one agent reads from a board. through is the last message that
// it covers.
type boardRead struct {
	text    string
	through int64
	read    reading
}

// boardContextFor renders the board for one agent: the newest checkpoint, the posts
// after it, and which of them are new to the agent.
// Posts of people stand apart from those of agents, which are fenced as data.
func (r *Runner) boardContextFor(ctx context.Context, c model.Case, spec model.SpecialistTemplate, asOf string) (boardRead, error) {
	out := boardRead{read: reading{taint: model.TaintClean}}
	got, err := r.bus().ReadForConsumer(ctx, streams.CaseStreamID(c.ID), boardConsumer(spec), streams.ReadOptions{ContextBudgetBytes: boardBudget, AsOf: asOf, Replay: true})
	if errors.Is(err, streams.ErrNoStream) {
		return out, nil // Nobody has posted yet.
	}
	if err != nil {
		return out, err
	}
	posts := boardPosts(got)
	d, err := r.host.GetDomain(c.DomainID)
	if err != nil {
		return out, err
	}
	stream := "stream:" + streams.CaseStreamID(c.ID)
	var people, old, fresh []string
	for _, post := range posts {
		if !boardRelevant(post.msg, spec, d.SwarmPolicy.ShareFindings) {
			continue
		}
		by := post.by()
		out.read.add(by.TaintLevel, stream, post.msg.ID)
		line := post.msg.AuthorRole + " " + post.msg.Kind + ": " + r.screenPeer(ctx, c, d, post.msg.AuthorID, post.msg.Body, by)
		isNew := got.CommittedSeq > 0 && post.seq > got.CommittedSeq
		if by.AuthorKind == model.AuthorPerson {
			if isNew {
				line += " (new since your last turn)"
			}
			people = append(people, line)
			continue
		}
		if isNew {
			fresh = append(fresh, line)
		} else {
			old = append(old, line)
		}
	}
	if len(fresh) > 0 {
		old = append(append(old, "New since your last turn:"), fresh...)
	}
	parts := people
	if len(people) > 0 {
		parts = append([]string{"From people who may decide this case:"}, people...)
	}
	if text := untrusted.FencePeers(strings.Join(old, "\n")); text != "" {
		parts = append(parts, text)
	}
	if got.Checkpoint != nil && got.Checkpoint.ModelSummary != "" {
		parts = append(parts, untrusted.FencePeers("Summary that a model wrote: "+got.Checkpoint.ModelSummary))
	}
	out.text, out.through = strings.Join(parts, "\n"), got.NextSeq
	return out, nil
}

type boardPost struct {
	seq int64
	msg model.CaseBoardMessage
}

// by is the provenance of the post. One without any is not vouched for.
func (p boardPost) by() *model.Provenance {
	if p.msg.Provenance != nil {
		return p.msg.Provenance
	}
	return &model.Provenance{AuthorKind: model.AuthorUnverified, TaintLevel: model.TaintUntrusted}
}

// boardPosts joins the checkpoint and the messages after it in stream order.
func boardPosts(got streams.ConsumerReadResult) []boardPost {
	var posts []boardPost
	seen := map[int64]bool{}
	for _, msg := range got.Messages {
		if msg.BoardSeq == 0 {
			continue
		}
		seen[msg.Seq] = true
		posts = append(posts, boardPost{msg.Seq, model.CaseBoardMessage{ID: msg.ID, Provenance: msg.Provenance, AuthorID: msg.AuthorID, AuthorRole: msg.AuthorRole, Kind: msg.Kind, Body: msg.Body, Mentions: msg.Mentions, ThreadID: msg.ThreadID, CorrelationID: msg.CorrelationID, DeadlineAt: msg.DeadlineAt}})
	}
	for _, entry := range got.Checkpoint.Entries() {
		if !seen[entry.Seq] {
			posts = append(posts, boardPost{entry.Seq, model.CaseBoardMessage{ID: entry.ID, Provenance: entry.Provenance, AuthorID: entry.AuthorID, AuthorRole: entry.AuthorRole, Kind: entry.Kind, Body: entry.Body, Mentions: entry.Mentions, ThreadID: entry.ThreadID, CorrelationID: entry.Correlation}})
		}
	}
	sort.SliceStable(posts, func(i, j int) bool { return posts[i].seq < posts[j].seq })
	return posts
}

// commitBoard records what an agent had read, once its report is on the board. An
// agent that failed reads the same posts again.
func (r *Runner) commitBoard(ctx context.Context, c model.Case, spec model.SpecialistTemplate, run model.SpecialistRun) {
	bus := r.host.Bus()
	if bus == nil || run.Status != "completed" || run.ReadThrough == 0 || r.host.AsOfActive(ctx) {
		return
	}
	if _, err := bus.Commit(streams.CaseStreamID(c.ID), boardConsumer(spec), run.ReadThrough, r.host.NowISO()); err != nil {
		slog.Warn("agent offset not saved", "case_id", c.ID, "agent", first(spec.ID, spec.Role), "err", err)
	}
}

// unreadMentions returns the posts that name an agent and that it has not read. A
// question that was answered, declined or overdue is over.
func (r *Runner) unreadMentions(ctx context.Context, c model.Case, spec model.SpecialistTemplate) []model.TeamQuestion {
	bus := r.host.Bus()
	if bus == nil {
		return nil
	}
	got, err := bus.ReadForConsumer(ctx, streams.CaseStreamID(c.ID), boardConsumer(spec), streams.ReadOptions{ContextBudgetBytes: boardBudget})
	if err != nil || got.CommittedSeq == 0 {
		return nil
	}
	id := first(spec.ID, spec.Role)
	posts := boardPosts(got)
	threads, err := bus.Threads(streams.CaseStreamID(c.ID))
	if err != nil {
		return nil
	}
	over := func(msg model.CaseBoardMessage) bool {
		for _, t := range threads {
			if msg.ThreadID == t.ID {
				return !t.Waiting(msg.CorrelationID)
			}
		}
		return false
	}
	var asks []model.TeamQuestion
	for _, post := range posts {
		named := post.msg.Mentions
		if post.msg.Kind == model.BoardKindReply {
			// A reply is addressed to whoever asked. That alone asks for nothing.
			named = ParseMentions(post.msg.Body, nil)
		}
		if post.seq <= got.CommittedSeq || post.msg.AuthorID == id || !mentions(named, spec) || post.msg.Kind == model.BoardKindQuestion && over(post.msg) {
			continue
		}
		asks = append(asks, model.TeamQuestion{From: first(post.msg.AuthorID, post.msg.AuthorRole), To: id, Question: clip(post.msg.Body, maxQuestionLength), PostID: post.msg.ID, Provenance: post.by(), ThreadID: post.msg.ThreadID, CorrelationID: post.msg.CorrelationID, DeadlineAt: post.msg.DeadlineAt})
	}
	return asks
}

func clip(text string, limit int) string {
	if len(text) <= limit {
		return text
	}
	return strings.ToValidUTF8(text[:limit], "")
}

// sharedPatterns returns the confirmed patterns on the domain's stream, its own and
// those of domains it subscribes to, newest last.
func (r *Runner) sharedPatterns(ctx context.Context, d model.Domain) []map[string]any {
	bus := r.host.Bus()
	if bus == nil {
		return nil
	}
	got, err := bus.ReadForConsumer(ctx, streams.DomainStreamID(d.ID), "domain:"+d.ID, streams.ReadOptions{
		ContextBudgetBytes: sharedBudget, AsOf: r.host.AsOfCutoff(ctx), CompactKeyed: true, Replay: true,
	})
	if err != nil {
		return nil
	}
	latest := map[string]map[string]any{}
	var order []string
	add := func(key, body string, payload map[string]any, by *model.Provenance) {
		// A pattern is measured, so one that reads like an attack is no loss.
		if by == nil || by.AuthorKind == model.AuthorUnverified || by.TaintLevel == model.TaintSuspected {
			return
		}
		if latest[key] != nil {
			for i, old := range order {
				if old == key {
					order = append(order[:i], order[i+1:]...)
					break
				}
			}
		}
		doc := map[string]any{"pattern": body}
		for name, value := range payload {
			doc[name] = value
		}
		latest[key], order = doc, append(order, key)
	}
	if got.Checkpoint != nil {
		for _, entry := range got.Checkpoint.Patterns {
			add(entry.Key, entry.Body, entry.Payload, entry.Provenance)
		}
	}
	for _, msg := range got.Messages {
		if msg.Kind == streams.KindPatternShared {
			add(msg.Key, msg.Body, msg.Payload, msg.Provenance)
		}
	}
	if len(order) > maxShared {
		order = order[len(order)-maxShared:]
	}
	var out []map[string]any
	for _, key := range order {
		out = append(out, latest[key])
	}
	return out
}

// publishFinding puts an investigation finding on the domain stream. Personal data
// is masked, because agents of other investigations read it.
func (r *Runner) publishFinding(finding model.InvestigationFinding) {
	bus := r.host.Bus()
	if bus == nil || finding.Kind == model.FindingKindExecution {
		return
	}
	kind := streams.KindFinding
	if finding.Kind == model.FindingKindChallenge {
		kind = streams.KindChallenge
	}
	payload, _ := redact.PersonalValue(redact.Value(map[string]any{
		"investigation_id": finding.InvestigationID, "round": finding.Round, "hypothesis": finding.Hypothesis, "slice": finding.Slice,
		"mechanism": finding.Mechanism, "execution_status": finding.ExecutionStatus, "target_finding_id": finding.TargetFindingID,
	})).(map[string]any)
	_, err := bus.Publish(r.live(""), streams.DomainStreamID(finding.DomainID), streams.AgentMessage{
		ID: finding.ID, Kind: kind, Key: finding.ID, DomainID: finding.DomainID, AuthorID: finding.AuthorID, AuthorRole: finding.AuthorRole,
		EvidenceRefs: finding.EvidenceRefs, Body: redact.PersonalText(finding.Body), Payload: payload, CreatedAt: finding.CreatedAt,
	})
	if err != nil {
		slog.Warn("finding not published to the domain stream", "finding_id", finding.ID, "err", err)
	}
}
