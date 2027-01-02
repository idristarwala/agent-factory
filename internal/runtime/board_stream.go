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

func (r *Runner) sharesFindings(c model.Case) bool {
	d, err := r.host.GetDomain(c.DomainID)
	return err == nil && d.SwarmPolicy.ShareFindings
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

// publishBoardMessage puts a board post on the case stream, where the other agents
// read it. The board keeps the post when this fails, and readers fall back to it.
func (r *Runner) publishBoardMessage(c model.Case, msg model.CaseBoardMessage) {
	bus := r.host.Bus()
	if bus == nil {
		return
	}
	key := ""
	if msg.Kind == model.BoardKindFinding || msg.Kind == model.BoardKindReply {
		// An agent reports again in full, so its latest report stands. A person's
		// posts each say something else.
		if _, err := r.host.Person(msg.AuthorID); err != nil {
			key = streams.FindingKeyPrefix + msg.AuthorID
		}
	}
	_, err := bus.Publish(r.live(c.ID), streams.CaseStreamID(c.ID), streams.AgentMessage{
		ID: msg.ID, Kind: msg.Kind, Key: key, CaseID: c.ID, DomainID: c.DomainID, AuthorID: msg.AuthorID, AuthorRole: msg.AuthorRole,
		BoardSeq: msg.Seq, Mentions: msg.Mentions, EvidenceRefs: msg.EvidenceRefs, Body: redact.Text(msg.Body), CreatedAt: msg.CreatedAt,
	})
	if err != nil {
		slog.Warn("board message not published to the case stream", "case_id", c.ID, "seq", msg.Seq, "err", err)
	}
}

var errBoardIncomplete = errors.New("the case stream does not hold the whole board")

// readBoardStream returns the posts one agent should see, and the last message it
// covers. A trial run works as if the case were new, so it sees none.
func (r *Runner) readBoardStream(ctx context.Context, c model.Case, spec model.SpecialistTemplate, dryRun bool) (string, int64) {
	if dryRun {
		return "", 0
	}
	asOf := r.boardCutoff(ctx, c)
	text, through, err := r.boardFromStream(ctx, c, spec, asOf)
	if err == nil {
		return text, through
	}
	if asOf != "" {
		// The board has no cutoff, so a backtest goes without.
		return "", 0
	}
	return r.BoardContextFor(c, spec), through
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

func (r *Runner) boardFromStream(ctx context.Context, c model.Case, spec model.SpecialistTemplate, asOf string) (string, int64, error) {
	bus := r.host.Bus()
	if bus == nil {
		return "", 0, errBoardIncomplete
	}
	got, err := bus.ReadForConsumer(ctx, streams.CaseStreamID(c.ID), boardConsumer(spec), streams.ReadOptions{ContextBudgetBytes: boardBudget, AsOf: asOf, Replay: true})
	if err != nil {
		return "", 0, err
	}
	posts, covered := boardPosts(got)
	if asOf == "" {
		// A case from before the bus, or a post that did not reach the stream.
		board, err := r.host.Store().ListBoardMessages(c.ID)
		if err != nil || len(board) != covered {
			return "", got.NextSeq, errors.Join(err, errBoardIncomplete)
		}
	}
	share := r.sharesFindings(c)
	var old, fresh []string
	for _, post := range posts {
		if !boardRelevant(post.msg, spec, share) {
			continue
		}
		line := post.msg.AuthorRole + " " + post.msg.Kind + ": " + post.msg.Body
		if got.CommittedSeq > 0 && post.seq > got.CommittedSeq {
			fresh = append(fresh, line)
		} else {
			old = append(old, line)
		}
	}
	if len(fresh) > 0 {
		old = append(append(old, "New since your last turn:"), fresh...)
	}
	return strings.Join(old, "\n"), got.NextSeq, nil
}

type boardPost struct {
	seq int64
	msg model.CaseBoardMessage
}

// boardPosts joins the checkpoint and the messages after it in stream order, and
// counts the board posts that both cover.
func boardPosts(got streams.ConsumerReadResult) ([]boardPost, int) {
	var posts []boardPost
	seen := map[int64]bool{}
	covered, through := 0, int64(0)
	if got.Checkpoint != nil {
		covered, through = got.Checkpoint.BoardPosts, got.Checkpoint.ThroughSeq
	}
	for _, msg := range got.Messages {
		if msg.BoardSeq == 0 {
			continue
		}
		if msg.Seq > through {
			covered++
		}
		seen[msg.Seq] = true
		posts = append(posts, boardPost{msg.Seq, model.CaseBoardMessage{AuthorID: msg.AuthorID, AuthorRole: msg.AuthorRole, Kind: msg.Kind, Body: msg.Body, Mentions: msg.Mentions}})
	}
	for _, entry := range got.Checkpoint.Entries() {
		if !seen[entry.Seq] {
			posts = append(posts, boardPost{entry.Seq, model.CaseBoardMessage{AuthorID: entry.AuthorID, AuthorRole: entry.AuthorRole, Kind: entry.Kind, Body: entry.Body, Mentions: entry.Mentions}})
		}
	}
	sort.SliceStable(posts, func(i, j int) bool { return posts[i].seq < posts[j].seq })
	return posts, covered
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

// unreadMentions returns the posts that name an agent and that it has not read.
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
	posts, _ := boardPosts(got)
	var asks []model.TeamQuestion
	for _, post := range posts {
		named := post.msg.Mentions
		if post.msg.Kind == model.BoardKindReply {
			// A reply is addressed to whoever asked. That alone asks for nothing.
			named = ParseMentions(post.msg.Body, nil)
		}
		if post.seq <= got.CommittedSeq || post.msg.AuthorID == id || !mentions(named, spec) {
			continue
		}
		asks = append(asks, model.TeamQuestion{From: first(post.msg.AuthorID, post.msg.AuthorRole), To: id, Question: clip(post.msg.Body, maxQuestionLength)})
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
	add := func(key, body string, payload map[string]any) {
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
			add(entry.Key, entry.Body, entry.Payload)
		}
	}
	for _, msg := range got.Messages {
		if msg.Kind == streams.KindPatternShared {
			add(msg.Key, msg.Body, msg.Payload)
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
