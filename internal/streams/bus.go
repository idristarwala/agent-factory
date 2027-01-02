package streams

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strings"

	"github.com/idristarwala/agent-factory/internal/clock"
	"github.com/idristarwala/agent-factory/internal/model"
	"github.com/idristarwala/agent-factory/internal/obs"
	"github.com/idristarwala/agent-factory/internal/store"
)

// Kinds of agent messages. Board posts keep their board kind.
const (
	KindFinding       = model.BoardKindFinding
	KindChallenge     = model.BoardKindChallenge
	KindRevision      = model.BoardKindRevision
	KindSteer         = model.BoardKindSteer
	KindVerdict       = model.BoardKindVerdict
	KindHandoff       = model.BoardKindHandoff
	KindQuestion      = model.BoardKindQuestion
	KindReply         = model.BoardKindReply
	KindHypothesis    = "hypothesis"
	KindLesson        = "lesson"
	KindDecision      = "decision"
	KindPatternShared = "pattern_shared"
	KindCheckpoint    = "checkpoint"

	// Kinds that exist only inside a thread. See threads.go.
	KindDecline         = "decline"
	KindTimeout         = "timeout"
	KindHandoffAccept   = "handoff_accept"
	KindHandoffReject   = "handoff_reject"
	KindHandoffComplete = "handoff_complete"
	KindPropose         = "propose"
	KindConclude        = "conclude"
	KindReplicateClaim  = "replicate_claim"
	KindReplicated      = "replicate_confirm"
	KindRefuted         = "replicate_refute"
	KindTermination     = "termination"

	TopicPrefix = store.TopicPrefix
	// ModelSummaryLabel marks text that a model wrote, unlike the rest of a checkpoint.
	ModelSummaryLabel = "model_summary"

	// envelopeVersion tells an agent message from an engine event on the same stream.
	envelopeVersion = 1
	pageLimit       = 1000
	tailChunk       = 200
	// maxTail bounds how far back a budget read looks before it uses a checkpoint.
	maxTail = 2000
)

func CaseStreamID(caseID string) string { return "cases/" + strings.TrimSpace(caseID) }
func DomainStreamID(domainID string) string {
	return "domains/" + strings.TrimSpace(domainID) + "/events"
}

// InboxStreamID names the stream of messages to one agent.
func InboxStreamID(domainID, agentID string) string {
	return "agents/" + strings.TrimSpace(domainID) + "/" + strings.TrimSpace(agentID) + "/inbox"
}

// TopicStreamID names a topic of the bus's tenant.
func (b *Bus) TopicStreamID(topic string) string {
	return store.TopicStreamID(b.Local.Store.CurrentTenant(), topic)
}

// AgentMessage is one message between agents.
type AgentMessage struct {
	Envelope int    `json:"envelope"`
	ID       string `json:"id,omitempty"`
	Kind     string `json:"kind"`
	// Key names what the message is about. A later finding, hypothesis, lesson or
	// pattern with the same key replaces the earlier one in a checkpoint.
	Key          string            `json:"key,omitempty"`
	CaseID       string            `json:"case_id,omitempty"`
	DomainID     string            `json:"domain_id,omitempty"`
	AuthorID     string            `json:"author_id,omitempty"`
	AuthorRole   string            `json:"author_role,omitempty"`
	Status       string            `json:"status,omitempty"`
	BoardSeq     int               `json:"board_seq,omitempty"`
	Mentions     []string          `json:"mentions,omitempty"`
	EvidenceRefs []string          `json:"evidence_refs,omitempty"`
	Body         string            `json:"body,omitempty"`
	TokenUsage   *model.TokenUsage `json:"token_usage,omitempty"`
	Payload      map[string]any    `json:"payload,omitempty"`
	Checkpoint   *StreamCheckpoint `json:"checkpoint,omitempty"`
	// ThreadID puts the message in a conversation with rules, see threads.go. The
	// CorrelationID names the question or challenge that it asks or answers. Also
	// lists more questions that the same message answers.
	ThreadID      string      `json:"thread_id,omitempty"`
	CorrelationID string      `json:"correlation_id,omitempty"`
	Also          []ThreadRef `json:"also,omitempty"`
	// DeadlineAt is when a question or an offer expires, or when a claim lapses.
	DeadlineAt string `json:"deadline_at,omitempty"`
	// Fence is the number that the holder of a claim got when it took it.
	Fence int64 `json:"fence,omitempty"`
	// CostUSD is what it cost to write the message.
	CostUSD float64 `json:"cost_usd,omitempty"`
	// Limits are those of the writer's domain.
	Limits    model.ConversationLimits `json:"-"`
	CreatedAt string                   `json:"created_at,omitempty"`
	// Provenance is stamped by the bus. A publisher sets only the kind of author,
	// its model and tools, what it read and how tainted that was.
	Provenance *model.Provenance `json:"provenance,omitempty"`
	// Trace is the W3C traceparent of the step that wrote it. Agents never see it.
	Trace  string `json:"trace,omitempty"`
	Seq    int64  `json:"-"`
	Offset string `json:"-"`
}

// ReadOptions configures one read.
type ReadOptions struct {
	// Limit is the page size of a read without a budget.
	Limit int
	// ContextBudgetBytes bounds what one read returns, the checkpoint included. A
	// longer backlog comes back as a checkpoint and the newest messages.
	ContextBudgetBytes int
	// AsOf hides everything written after it, for backtests.
	AsOf string
	// CompactKeyed keeps only the latest message of each key.
	CompactKeyed bool
	// Replay starts at the newest checkpoint even when the consumer is further
	// along. A model forgets between calls, so it needs the state again and not
	// only what is new. CommittedSeq says where the new part starts.
	Replay bool
}

// ConsumerReadResult is what one consumer reads. Nothing is committed by reading.
type ConsumerReadResult struct {
	StreamID     string
	ConsumerID   string
	StartOffset  string
	CommittedSeq int64
	NextOffset   string
	NextSeq      int64
	// Checkpoint is set when the read starts from it or needs it to cover messages
	// that are not returned. CheckpointOffset always names the newest one.
	Checkpoint       *StreamCheckpoint
	CheckpointOffset string
	Messages         []AgentMessage
	// Truncated means that messages this consumer never saw are no longer stored.
	Truncated      bool
	EarliestOffset string
	BudgetTrimmed  bool
	UpToDate       bool
}

// Bus carries messages between the agents of one tenant. It always uses the
// factory's own database, because offsets and checkpoints have to commit together
// with the messages they describe.
type Bus struct {
	Local *Local
	// Mirror also receives every published message, for readers of a remote stream
	// server. A failure there does not fail the publish.
	Mirror Backend
}

func NewBus(local *Local) *Bus { return &Bus{Local: local} }

// For returns a view of the bus for the tenant on ctx.
func (b *Bus) For(ctx context.Context) *Bus {
	if !b.ready() {
		return &Bus{}
	}
	out := &Bus{Local: b.Local.For(ctx), Mirror: b.Mirror}
	if remote, ok := b.Mirror.(*HTTP); ok {
		out.Mirror = remote.For(out.Local.Store.CurrentTenant())
	}
	return out
}

func (b *Bus) ready() bool { return b != nil && b.Local != nil && b.Local.Store != nil }

var errNoBus = errors.New("the agent message bus has no store")

// Publish appends one message. Publishing the same ID on a stream again changes
// nothing, so a step that is repeated after a crash is safe. The store
// refuses answer keys and held-out data on topics.
func (b *Bus) Publish(ctx context.Context, streamID string, msg AgentMessage) (model.StreamAppendResult, error) {
	if !b.ready() {
		return model.StreamAppendResult{}, errNoBus
	}
	streamID = strings.TrimSpace(streamID)
	if streamID == "" || msg.Kind == "" {
		return model.StreamAppendResult{}, fmt.Errorf("a stream id and a kind are required")
	}
	if msg.Kind == KindCheckpoint || msg.Kind == KindTimeout || msg.Kind == KindTermination {
		return model.StreamAppendResult{}, fmt.Errorf("only the bus writes a %s", msg.Kind)
	}
	return b.publish(ctx, streamID, msg)
}

func (b *Bus) publish(ctx context.Context, streamID string, msg AgentMessage) (model.StreamAppendResult, error) {
	msg.Checkpoint = nil
	if msg.CreatedAt == "" {
		msg.CreatedAt = clock.Format(clock.Real{}.Now())
	}
	msg.Trace = obs.Traceparent(ctx)
	var got model.StreamAppendResult
	err := b.inThread(ctx, streamID, &msg, func(tail *int64) error {
		raw, err := b.seal(streamID, &msg)
		if err != nil {
			return err
		}
		got, err = b.Local.Append(ctx, streamID, raw, model.StreamAppend{At: msg.CreatedAt, MessageID: msg.ID, Tail: tail, DeadlineAt: msg.DeadlineAt})
		if err == nil && !got.Duplicate {
			b.mirror(ctx, streamID, raw, msg.CreatedAt)
		}
		return err
	})
	return got, err
}

// mirror copies a message to the remote stream server, if there is one.
func (b *Bus) mirror(ctx context.Context, streamID string, raw []byte, at string) {
	if b.Mirror == nil {
		return
	}
	_, err := b.Mirror.Ensure(ctx, streamID, DefaultContentType)
	if err == nil {
		_, err = b.Mirror.Append(ctx, streamID, raw, model.StreamAppend{At: at})
	}
	if err != nil {
		slog.WarnContext(ctx, "agent message not copied to the remote stream server", "stream", streamID, "error", err)
	}
}

// Commit records that the consumer has acted on everything up to seq.
func (b *Bus) Commit(streamID, consumerID string, seq int64, at string) (model.StreamConsumerOffset, error) {
	if !b.ready() {
		return model.StreamConsumerOffset{}, errNoBus
	}
	return b.Local.Store.CommitStreamConsumerOffset(streamID, consumerID, seq, at)
}

// Reset makes the consumer's next read start at the newest checkpoint.
func (b *Bus) Reset(streamID, consumerID string) error {
	if !b.ready() {
		return errNoBus
	}
	return b.Local.Store.ResetStreamConsumerOffset(streamID, consumerID)
}

// normalAsOf puts a cutoff in the stored format, because the two are compared as text.
func normalAsOf(asOf string) (string, error) {
	if strings.TrimSpace(asOf) == "" {
		return "", nil
	}
	at, err := clock.Parse(strings.TrimSpace(asOf))
	if err != nil {
		return "", fmt.Errorf("as-of time: %w", err)
	}
	return clock.Format(at), nil
}

// ReadForConsumer returns what the consumer has not acted on yet. A first read
// starts at the newest checkpoint. Call Commit with NextSeq after acting on it.
func (b *Bus) ReadForConsumer(ctx context.Context, streamID, consumerID string, opts ReadOptions) (ConsumerReadResult, error) {
	res := ConsumerReadResult{StreamID: streamID, ConsumerID: consumerID}
	if !b.ready() {
		return res, errNoBus
	}
	asOf, err := normalAsOf(opts.AsOf)
	if err != nil {
		return res, err
	}
	opts.AsOf = asOf
	st := b.Local.Store
	stream, err := b.Local.Head(ctx, streamID)
	if err != nil {
		return res, err
	}
	committed, err := st.GetStreamConsumerOffset(streamID, consumerID)
	if err != nil {
		return res, err
	}
	cp, err := b.checkpointAsOf(streamID, asOf)
	if err != nil {
		return res, err
	}
	earliest := stream.PrunedThrough + 1
	through := int64(0)
	if cp != nil {
		through, res.CheckpointOffset = cp.ThroughSeq, cp.Offset
	}
	after := through
	if committed != nil {
		res.CommittedSeq = committed.Seq
		if !opts.Replay {
			after = committed.Seq
		}
	}
	res.EarliestOffset = store.FormatStreamOffset(earliest)
	withCheckpoint := cp != nil && (committed == nil || opts.Replay)
	if earliest > after+1 || committed != nil && earliest > committed.Seq+1 {
		res.Truncated, withCheckpoint = true, cp != nil
		after = max(after, through)
	}
	res.StartOffset = store.FormatStreamOffset(after)
	if opts.ContextBudgetBytes > 0 {
		return b.readBudget(ctx, res, stream, cp, withCheckpoint, after, opts)
	}
	if withCheckpoint {
		res.Checkpoint = cp
	}
	limit := opts.Limit
	if limit <= 0 {
		limit = pageLimit
	}
	raw, err := st.ListStreamMessagesAsOf(streamID, after, asOf, limit)
	if err != nil {
		return res, err
	}
	res.NextSeq = after
	if len(raw) < limit {
		res.NextSeq = max(after, earliest-1)
	}
	for _, item := range raw {
		res.NextSeq = max(res.NextSeq, item.Seq)
		if msg, ok := b.open(item); ok && msg.Kind != KindCheckpoint {
			res.Messages = append(res.Messages, msg)
		}
	}
	if opts.CompactKeyed {
		res.Messages = CompactKeyedMessages(res.Messages)
	}
	res.NextOffset = store.FormatStreamOffset(res.NextSeq)
	res.UpToDate = len(raw) < limit
	return res, nil
}

// readBudget reads from the newest message back. When the budget ends first, a
// checkpoint covers everything up to the end of the stream, so a message that is
// left out is never only skipped.
func (b *Bus) readBudget(ctx context.Context, res ConsumerReadResult, stream model.DurableStream, cp *StreamCheckpoint, withCheckpoint bool, after int64, opts ReadOptions) (ConsumerReadResult, error) {
	budget := opts.ContextBudgetBytes
	msgs, last, complete, err := b.tail(res.StreamID, after, max(after, stream.PrunedThrough), opts, budget)
	if err != nil {
		return res, err
	}
	res.NextSeq, res.NextOffset, res.UpToDate = last, store.FormatStreamOffset(last), true
	room := budget - sizeOf(msgs)
	if complete && room >= 0 && (!withCheckpoint || room >= budget/4 || cp.size() <= room) {
		res.Messages = msgs
		if withCheckpoint {
			res.Checkpoint = cp.Fit(room)
		}
		return res, nil
	}
	if cp == nil || cp.ThroughSeq < last {
		if opts.AsOf != "" || stream.Closed {
			cp, err = b.fold(res.StreamID, cp, opts.AsOf)
		} else {
			cp, err = b.refreshCheckpoint(ctx, res.StreamID)
		}
		if err != nil {
			return res, err
		}
	}
	res.BudgetTrimmed = true
	res.CheckpointOffset = cp.Offset
	res.Checkpoint = cp.Fit(budget / 2)
	room = budget - res.Checkpoint.size()
	for len(msgs) > 0 && sizeOf(msgs) > room {
		msgs = msgs[1:]
	}
	res.Messages = msgs
	return res, nil
}

// tail returns the newest messages after a position, oldest first, and the last
// sequence number it saw, or from when there is none. It stops early once they no longer fit the budget.
func (b *Bus) tail(streamID string, after, from int64, opts ReadOptions, budget int) (msgs []AgentMessage, last int64, complete bool, err error) {
	last = from
	seen := map[string]bool{}
	size, scanned := 0, 0
	for before := int64(0); ; {
		chunk, err := b.Local.Store.ListStreamTail(streamID, after, before, opts.AsOf, tailChunk)
		if err != nil {
			return nil, 0, false, err
		}
		for _, item := range chunk {
			last, before = max(last, item.Seq), item.Seq
			msg, ok := b.open(item)
			if !ok || msg.Kind == KindCheckpoint {
				continue
			}
			if opts.CompactKeyed && msg.Key != "" && isKeyedState(msg.Kind) {
				if seen[msg.Kind+"\x1f"+msg.Key] {
					continue
				}
				seen[msg.Kind+"\x1f"+msg.Key] = true
			}
			size += messageSize(msg)
			msgs = append(msgs, msg)
			if size > budget {
				reverse(msgs)
				return msgs, last, false, nil
			}
		}
		scanned += len(chunk)
		if len(chunk) < tailChunk || scanned >= maxTail {
			reverse(msgs)
			return msgs, last, len(chunk) < tailChunk, nil
		}
	}
}

func reverse(msgs []AgentMessage) {
	for i, j := 0, len(msgs)-1; i < j; i, j = i+1, j-1 {
		msgs[i], msgs[j] = msgs[j], msgs[i]
	}
}

func messageSize(msg AgentMessage) int {
	raw, _ := json.Marshal(msg)
	return len(raw)
}

func sizeOf(msgs []AgentMessage) int {
	total := 0
	for _, msg := range msgs {
		total += messageSize(msg)
	}
	return total
}

// Drain hands the consumer every page it has not acted on, and commits each one
// after handle returns nil. A page whose handler failed comes again next time.
func (b *Bus) Drain(ctx context.Context, streamID, consumerID string, opts ReadOptions, handle func(ConsumerReadResult) error) error {
	opts.Replay = false
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		page, err := b.ReadForConsumer(ctx, streamID, consumerID, opts)
		if err != nil {
			return err
		}
		if len(page.Messages) > 0 || page.Truncated || page.Checkpoint != nil && page.CommittedSeq < page.Checkpoint.ThroughSeq {
			if err := handle(page); err != nil {
				return err
			}
		}
		if page.NextSeq > page.CommittedSeq {
			if _, err := b.Commit(streamID, consumerID, page.NextSeq, ""); err != nil {
				return err
			}
		}
		if page.UpToDate {
			return nil
		}
	}
}

// CompactKeyedMessages keeps the latest message of each key for findings,
// hypotheses, lessons and patterns, and every other message.
func CompactKeyedMessages(msgs []AgentMessage) []AgentMessage {
	latest := map[string]int{}
	for i, msg := range msgs {
		if msg.Key != "" && isKeyedState(msg.Kind) {
			latest[msg.Kind+"\x1f"+msg.Key] = i
		}
	}
	out := make([]AgentMessage, 0, len(msgs))
	for i, msg := range msgs {
		if at, keyed := latest[msg.Kind+"\x1f"+msg.Key]; keyed && at != i {
			continue
		}
		out = append(out, msg)
	}
	return out
}

func isKeyedState(kind string) bool {
	switch kind {
	case KindFinding, KindHypothesis, KindLesson, KindPatternShared:
		return true
	}
	return false
}

// decodeAgentMessage reads an agent message. Of the engine events on the same
// stream only decisions count, because agents have to know what was decided.
func decodeAgentMessage(item model.StreamMessage) (AgentMessage, bool) {
	var head struct {
		Envelope int    `json:"envelope"`
		Kind     string `json:"kind"`
	}
	if err := json.Unmarshal([]byte(item.Body), &head); err != nil {
		return AgentMessage{}, false
	}
	var msg AgentMessage
	switch {
	case head.Envelope == envelopeVersion && head.Kind != "":
		if err := json.Unmarshal([]byte(item.Body), &msg); err != nil {
			return AgentMessage{}, false
		}
	case head.Envelope == 0 && head.Kind == "decide":
		var event struct {
			CaseID     string `json:"case_id"`
			DomainID   string `json:"domain_id"`
			DecisionID string `json:"decision_id"`
			Verdict    string `json:"verdict"`
			Answer     any    `json:"confirmed_answer"`
		}
		if err := json.Unmarshal([]byte(item.Body), &event); err != nil {
			return AgentMessage{}, false
		}
		body := "decided " + event.Verdict
		if event.Answer != nil {
			answer, _ := json.Marshal(event.Answer)
			body += " " + string(answer)
		}
		msg = AgentMessage{
			ID: event.DecisionID, Kind: KindDecision, Key: event.DecisionID, CaseID: event.CaseID, DomainID: event.DomainID,
			Status: event.Verdict, AuthorRole: "reviewer", Body: body,
		}
	default:
		return AgentMessage{}, false
	}
	msg.Seq, msg.Offset = item.Seq, item.Offset
	if msg.CreatedAt == "" {
		msg.CreatedAt = item.CreatedAt
	}
	return msg, true
}
