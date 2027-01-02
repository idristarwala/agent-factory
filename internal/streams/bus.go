package streams

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/idristarwala/agent-factory/internal/model"
	"github.com/idristarwala/agent-factory/internal/store"
)

// Standard agent-bus message kinds.
const (
	KindBoard         = "board"
	KindFinding       = "finding"
	KindHypothesis    = "hypothesis"
	KindLesson        = "lesson"
	KindDecision      = "decision"
	KindVerdict       = "verdict"
	KindQuestion      = "question"
	KindHandoff       = "handoff"
	KindSteer         = "steer"
	KindCheckpoint    = "checkpoint"
	KindPatternShared = "pattern_shared"

	CrossDomainPrefix = "cross-domain/"
	ModelSummaryLabel = "model_summary"
)

// Stream addressing helpers.
func CaseStreamID(caseID string) string { return "cases/" + strings.TrimSpace(caseID) }
func DomainStreamID(domainID string) string {
	return "domains/" + strings.TrimSpace(domainID) + "/events"
}
func CrossDomainStreamID(topic string) string { return CrossDomainPrefix + strings.TrimSpace(topic) }

// AgentMessage is the structured envelope carried on Durable Streams when
// agents communicate across rounds, cases, and domains.
type AgentMessage struct {
	Kind         string            `json:"kind"`
	Key          string            `json:"key,omitempty"`
	CaseID       string            `json:"case_id,omitempty"`
	DomainID     string            `json:"domain_id,omitempty"`
	AuthorID     string            `json:"author_id,omitempty"`
	AuthorRole   string            `json:"author_role,omitempty"`
	Status       string            `json:"status,omitempty"`
	Mentions     []string          `json:"mentions,omitempty"`
	EvidenceRefs []string          `json:"evidence_refs,omitempty"`
	Body         string            `json:"body,omitempty"`
	Payload      map[string]any    `json:"payload,omitempty"`
	Checkpoint   *StreamCheckpoint `json:"checkpoint,omitempty"`
	CreatedAt    string            `json:"created_at,omitempty"`
	Seq          int64             `json:"seq,omitempty"`
	Offset       string            `json:"offset,omitempty"`
}

// CheckpointEntry captures one structured item inside a deterministic stream
// checkpoint along with the offset it came from.
type CheckpointEntry struct {
	Key        string         `json:"key,omitempty"`
	Kind       string         `json:"kind"`
	Status     string         `json:"status,omitempty"`
	AuthorID   string         `json:"author_id,omitempty"`
	AuthorRole string         `json:"author_role,omitempty"`
	Body       string         `json:"body,omitempty"`
	Payload    map[string]any `json:"payload,omitempty"`
	Offset     string         `json:"offset"`
	Seq        int64          `json:"seq"`
}

// EvidenceRefOffset ties an evidence reference to the stream offset where it
// was cited.
type EvidenceRefOffset struct {
	Ref    string `json:"ref"`
	Offset string `json:"offset"`
	Seq    int64  `json:"seq"`
}

// StreamCheckpoint is the deterministic structured state appended by the stream
// compactor. Decisions and verdicts are never dropped. Any model-written
// summary is explicitly labelled via ModelSummaryLabel.
type StreamCheckpoint struct {
	ThroughSeq        int64                      `json:"through_seq"`
	ThroughOffset     string                     `json:"through_offset"`
	OpenFindings      map[string]CheckpointEntry `json:"open_findings,omitempty"`
	Hypotheses        map[string]CheckpointEntry `json:"hypotheses,omitempty"`
	Lessons           map[string]CheckpointEntry `json:"lessons,omitempty"`
	Decisions         []CheckpointEntry          `json:"decisions,omitempty"`
	Verdicts          []CheckpointEntry          `json:"verdicts,omitempty"`
	OpenQuestions     []CheckpointEntry          `json:"open_questions,omitempty"`
	EvidenceRefs      []EvidenceRefOffset        `json:"evidence_refs,omitempty"`
	ModelSummary      string                     `json:"model_summary,omitempty"`
	ModelSummaryLabel string                     `json:"model_summary_label,omitempty"`
}

// ReadOptions configures an agent's read from a Durable Stream.
type ReadOptions struct {
	// Limit bounds how many messages are read from the store (default 1000).
	Limit int
	// ContextBudgetBytes bounds the serialized backlog returned to the agent.
	// When exceeded, the bus returns the latest checkpoint plus the newest tail
	// that fits inside the budget.
	ContextBudgetBytes int
	// AsOf restricts reads to messages with created_at <= AsOf (for backtests).
	AsOf string
	// CompactKeyed collapses state-like messages (finding, hypothesis, lesson)
	// to the latest message per key. Decisions and verdicts are never dropped.
	CompactKeyed bool
}

// ConsumerReadResult is one durable read for an agent consumer.
type ConsumerReadResult struct {
	StreamID         string
	ConsumerID       string
	StartOffset      string
	NextOffset       string
	NextSeq          int64
	Checkpoint       *StreamCheckpoint
	CheckpointOffset string
	Messages         []AgentMessage
	Truncated        bool
	EarliestOffset   string
	BudgetTrimmed    bool
	UpToDate         bool
}

// Bus provides tenant-isolated agent-to-agent pub/sub, durable consumer
// offsets, checkpoints, keyed compaction, truncation detection, and as-of reads
// over a Local Durable Streams backend.
type Bus struct {
	Local *Local
}

func NewBus(local *Local) *Bus {
	return &Bus{Local: local}
}

// For returns a tenant-scoped Bus view bound to ctx.
func (b *Bus) For(ctx context.Context) *Bus {
	if b == nil || b.Local == nil {
		return &Bus{}
	}
	return &Bus{Local: b.Local.For(ctx)}
}

// sealedFieldNames lists answer/holdout keys that must never cross domains.
var sealedFieldNames = map[string]bool{
	"truth": true, "ground_truth": true, "label": true, "labels": true,
	"latent_demand": true, "expected": true, "expected_answer": true,
	"answer_key": true, "gold": true, "gold_answer": true, "oracle": true,
	"confirmed_answer": true, "holdout_labels": true, "sealed_labels": true,
}

func hasSealedField(v any) bool {
	switch t := v.(type) {
	case map[string]any:
		for k, val := range t {
			norm := strings.ToLower(strings.ReplaceAll(strings.TrimSpace(k), "-", "_"))
			if sealedFieldNames[norm] {
				return true
			}
			if hasSealedField(val) {
				return true
			}
		}
	case []any:
		for _, item := range t {
			if hasSealedField(item) {
				return true
			}
		}
	}
	return false
}

// Publish appends an AgentMessage to streamID. Cross-domain streams refuse
// payloads containing sealed labels or holdout keys.
func (b *Bus) Publish(ctx context.Context, streamID string, msg AgentMessage) (model.StreamAppendResult, error) {
	if b == nil || b.Local == nil {
		return model.StreamAppendResult{}, fmt.Errorf("stream bus is not initialized")
	}
	streamID = strings.TrimSpace(streamID)
	if streamID == "" {
		return model.StreamAppendResult{}, fmt.Errorf("stream_id is required")
	}
	if strings.HasPrefix(streamID, CrossDomainPrefix) && hasSealedField(msg.Payload) {
		return model.StreamAppendResult{}, fmt.Errorf("cross-domain message refused: payload contains sealed label or holdout field")
	}
	if msg.CreatedAt == "" {
		msg.CreatedAt = time.Now().UTC().Format("2006-01-02T15:04:05.000000000Z")
	}
	raw, err := json.Marshal(msg)
	if err != nil {
		return model.StreamAppendResult{}, err
	}
	return b.Local.Append(ctx, streamID, raw, model.StreamAppend{At: msg.CreatedAt})
}

// Commit durably advances the consumer's offset for streamID after the agent
// has acted on the messages.
func (b *Bus) Commit(streamID, consumerID string, seq int64, at string) (model.StreamConsumerOffset, error) {
	if b == nil || b.Local == nil || b.Local.Store == nil {
		return model.StreamConsumerOffset{}, fmt.Errorf("stream bus store is not initialized")
	}
	return b.Local.Store.CommitStreamConsumerOffset(streamID, consumerID, seq, at)
}

// Reset clears the consumer's committed offset so its next read starts from the
// latest checkpoint.
func (b *Bus) Reset(streamID, consumerID string) error {
	if b == nil || b.Local == nil || b.Local.Store == nil {
		return fmt.Errorf("stream bus store is not initialized")
	}
	return b.Local.Store.ResetStreamConsumerOffset(streamID, consumerID)
}

// ReadForConsumer reads unread messages for consumerID on streamID without
// committing the offset.
//   - On a first read or after Reset, it starts from the latest checkpoint (not -1).
//   - If committed offset is older than the earliest retained message, it returns
//     Truncated=true with EarliestOffset and CheckpointOffset instead of silently skipping.
//   - If ContextBudgetBytes is set and the backlog exceeds it, it returns the
//     latest checkpoint plus the newest tail that fits within the budget.
//   - If AsOf is set, only messages with created_at <= AsOf are visible.
func (b *Bus) ReadForConsumer(ctx context.Context, streamID, consumerID string, opts ReadOptions) (ConsumerReadResult, error) {
	if b == nil || b.Local == nil || b.Local.Store == nil {
		return ConsumerReadResult{}, fmt.Errorf("stream bus is not initialized")
	}
	st := b.Local.Store
	if _, err := b.Local.Head(ctx, streamID); err != nil {
		return ConsumerReadResult{}, err
	}
	limit := opts.Limit
	if limit <= 0 {
		limit = 1000
	}
	committed, err := st.GetStreamConsumerOffset(streamID, consumerID)
	if err != nil {
		return ConsumerReadResult{}, err
	}

	// Scan retained messages (honoring AsOf) to locate the latest checkpoint
	// and earliest retained sequence.
	earliestSeq, hasAny, err := st.EarliestStreamSeq(streamID)
	if err != nil {
		return ConsumerReadResult{}, err
	}
	allRetained, err := st.ListStreamMessagesAsOf(streamID, 0, opts.AsOf, 10000)
	if err != nil {
		return ConsumerReadResult{}, err
	}
	var latestCP *StreamCheckpoint
	var latestCPSeq int64
	var latestCPOffset string
	for i := len(allRetained) - 1; i >= 0; i-- {
		am, ok := decodeAgentMessage(allRetained[i])
		if ok && am.Kind == KindCheckpoint && am.Checkpoint != nil {
			latestCP = am.Checkpoint
			latestCPSeq = allRetained[i].Seq
			latestCPOffset = allRetained[i].Offset
			break
		}
	}

	res := ConsumerReadResult{
		StreamID:         streamID,
		ConsumerID:       consumerID,
		Checkpoint:       latestCP,
		CheckpointOffset: latestCPOffset,
	}
	if hasAny {
		res.EarliestOffset = store.FormatStreamOffset(earliestSeq)
	}

	var afterSeq int64
	if committed == nil {
		// First read or reset: start from latest checkpoint if one exists.
		if latestCP != nil {
			afterSeq = latestCPSeq
			res.StartOffset = latestCPOffset
		} else {
			afterSeq = 0
			res.StartOffset = store.FormatStreamOffset(0)
		}
	} else {
		afterSeq = committed.Seq
		res.StartOffset = committed.Offset
		// Explicit truncation detection: messages between committed.Seq+1 and
		// earliestSeq-1 were deleted by retention.
		if hasAny && committed.Seq > 0 && earliestSeq > committed.Seq+1 {
			res.Truncated = true
			if latestCP != nil && latestCPSeq >= earliestSeq {
				afterSeq = latestCPSeq
			} else {
				afterSeq = earliestSeq - 1
			}
		}
	}

	rawMsgs, err := st.ListStreamMessagesAsOf(streamID, afterSeq, opts.AsOf, limit)
	if err != nil {
		return ConsumerReadResult{}, err
	}
	msgs := make([]AgentMessage, 0, len(rawMsgs))
	nextSeq := afterSeq
	for _, rm := range rawMsgs {
		if rm.Seq > nextSeq {
			nextSeq = rm.Seq
		}
		am, ok := decodeAgentMessage(rm)
		if !ok {
			am = AgentMessage{Kind: "raw", Body: rm.Body, CreatedAt: rm.CreatedAt, Seq: rm.Seq, Offset: rm.Offset}
		}
		if am.Kind == KindCheckpoint {
			continue
		}
		msgs = append(msgs, am)
	}
	if opts.CompactKeyed {
		msgs = CompactKeyedMessages(msgs)
	}
	if opts.ContextBudgetBytes > 0 {
		trimmed, didTrim := trimToBudget(msgs, opts.ContextBudgetBytes)
		msgs = trimmed
		res.BudgetTrimmed = didTrim
	}
	res.Messages = msgs
	res.NextSeq = nextSeq
	res.NextOffset = store.FormatStreamOffset(nextSeq)
	res.UpToDate = len(rawMsgs) < limit
	return res, nil
}

// CompactKeyedMessages keeps only the latest message per Key for state-like
// kinds (finding, hypothesis, lesson). Decisions, verdicts, and unkeyed
// messages are never dropped.
func CompactKeyedMessages(msgs []AgentMessage) []AgentMessage {
	lastIndex := map[string]int{}
	for i, m := range msgs {
		if isCompactableKind(m.Kind) && strings.TrimSpace(m.Key) != "" {
			lastIndex[m.Kind+"\x1f"+m.Key] = i
		}
	}
	out := make([]AgentMessage, 0, len(msgs))
	for i, m := range msgs {
		if isCompactableKind(m.Kind) && strings.TrimSpace(m.Key) != "" {
			if lastIndex[m.Kind+"\x1f"+m.Key] != i {
				continue
			}
		}
		out = append(out, m)
	}
	return out
}

func isCompactableKind(kind string) bool {
	switch kind {
	case KindFinding, KindHypothesis, KindLesson:
		return true
	default:
		return false
	}
}

func trimToBudget(msgs []AgentMessage, budget int) ([]AgentMessage, bool) {
	if budget <= 0 || len(msgs) == 0 {
		return msgs, false
	}
	total := 0
	sizes := make([]int, len(msgs))
	for i, m := range msgs {
		raw, _ := json.Marshal(m)
		sizes[i] = len(raw)
		total += sizes[i]
	}
	if total <= budget {
		return msgs, false
	}
	// Keep the newest tail that fits inside budget.
	used := 0
	start := len(msgs)
	for i := len(msgs) - 1; i >= 0; i-- {
		if used+sizes[i] > budget && start < len(msgs) {
			break
		}
		used += sizes[i]
		start = i
	}
	return append([]AgentMessage(nil), msgs[start:]...), true
}

// CompactCheckpoint deterministically folds all messages on streamID since the
// last checkpoint into a structured StreamCheckpoint and appends it to the
// stream. Decisions and verdicts are never dropped. If modelSummary is provided,
// it is stored with ModelSummaryLabel = "model_summary".
func (b *Bus) CompactCheckpoint(ctx context.Context, streamID, modelSummary string) (model.StreamAppendResult, *StreamCheckpoint, error) {
	if b == nil || b.Local == nil || b.Local.Store == nil {
		return model.StreamAppendResult{}, nil, fmt.Errorf("stream bus is not initialized")
	}
	all, err := b.Local.Store.ListStreamMessages(streamID, 0, 10000)
	if err != nil {
		return model.StreamAppendResult{}, nil, err
	}
	cp := &StreamCheckpoint{
		OpenFindings: map[string]CheckpointEntry{},
		Hypotheses:   map[string]CheckpointEntry{},
		Lessons:      map[string]CheckpointEntry{},
	}
	startIdx := 0
	for i := len(all) - 1; i >= 0; i-- {
		am, ok := decodeAgentMessage(all[i])
		if ok && am.Kind == KindCheckpoint && am.Checkpoint != nil {
			// Seed from previous checkpoint so older decisions/verdicts/open items survive.
			prev := am.Checkpoint
			for k, v := range prev.OpenFindings {
				cp.OpenFindings[k] = v
			}
			for k, v := range prev.Hypotheses {
				cp.Hypotheses[k] = v
			}
			for k, v := range prev.Lessons {
				cp.Lessons[k] = v
			}
			cp.Decisions = append(cp.Decisions, prev.Decisions...)
			cp.Verdicts = append(cp.Verdicts, prev.Verdicts...)
			cp.OpenQuestions = append(cp.OpenQuestions, prev.OpenQuestions...)
			cp.EvidenceRefs = append(cp.EvidenceRefs, prev.EvidenceRefs...)
			cp.ThroughSeq = prev.ThroughSeq
			cp.ThroughOffset = prev.ThroughOffset
			startIdx = i + 1
			break
		}
	}

	seenRefs := map[string]bool{}
	for _, er := range cp.EvidenceRefs {
		seenRefs[er.Ref+"@"+er.Offset] = true
	}
	for _, rm := range all[startIdx:] {
		am, ok := decodeAgentMessage(rm)
		if !ok || am.Kind == KindCheckpoint {
			continue
		}
		if rm.Seq > cp.ThroughSeq {
			cp.ThroughSeq = rm.Seq
			cp.ThroughOffset = rm.Offset
		}
		entry := CheckpointEntry{
			Key:        am.Key,
			Kind:       am.Kind,
			Status:     am.Status,
			AuthorID:   am.AuthorID,
			AuthorRole: am.AuthorRole,
			Body:       am.Body,
			Payload:    am.Payload,
			Offset:     rm.Offset,
			Seq:        rm.Seq,
		}
		switch am.Kind {
		case KindFinding:
			key := am.Key
			if key == "" {
				key = rm.Offset
			}
			if strings.EqualFold(am.Status, "closed") || strings.EqualFold(am.Status, "refuted") {
				delete(cp.OpenFindings, key)
			} else {
				cp.OpenFindings[key] = entry
			}
		case KindHypothesis:
			key := am.Key
			if key == "" {
				key = rm.Offset
			}
			cp.Hypotheses[key] = entry
		case KindLesson:
			key := am.Key
			if key == "" {
				key = rm.Offset
			}
			cp.Lessons[key] = entry
		case KindDecision:
			cp.Decisions = append(cp.Decisions, entry)
		case KindVerdict:
			cp.Verdicts = append(cp.Verdicts, entry)
		case KindQuestion:
			cp.OpenQuestions = append(cp.OpenQuestions, entry)
		}
		for _, ref := range am.EvidenceRefs {
			ref = strings.TrimSpace(ref)
			if ref == "" {
				continue
			}
			sig := ref + "@" + rm.Offset
			if !seenRefs[sig] {
				seenRefs[sig] = true
				cp.EvidenceRefs = append(cp.EvidenceRefs, EvidenceRefOffset{Ref: ref, Offset: rm.Offset, Seq: rm.Seq})
			}
		}
	}
	if strings.TrimSpace(modelSummary) != "" {
		cp.ModelSummary = strings.TrimSpace(modelSummary)
		cp.ModelSummaryLabel = ModelSummaryLabel
	}
	sort.SliceStable(cp.EvidenceRefs, func(i, j int) bool { return cp.EvidenceRefs[i].Seq < cp.EvidenceRefs[j].Seq })

	res, err := b.Publish(ctx, streamID, AgentMessage{
		Kind:       KindCheckpoint,
		Checkpoint: cp,
		Body:       fmt.Sprintf("checkpoint through %s", cp.ThroughOffset),
	})
	return res, cp, err
}

// SubscribeAgent subscribes to streamID using Durable Streams push
// notifications, delivers unread pages to handler, and commits the consumer's
// durable offset only after handler returns nil.
func (b *Bus) SubscribeAgent(ctx context.Context, streamID, consumerID string, opts ReadOptions, handler func(ConsumerReadResult) error) error {
	if b == nil || b.Local == nil {
		return fmt.Errorf("stream bus is not initialized")
	}
	if _, err := b.Local.Ensure(ctx, streamID, DefaultContentType); err != nil {
		return err
	}
	wake, cancel := b.Local.Subscribe(streamID)
	defer cancel()

	processOnce := func() error {
		page, err := b.ReadForConsumer(ctx, streamID, consumerID, opts)
		if err != nil {
			return err
		}
		if len(page.Messages) == 0 && !page.Truncated {
			return nil
		}
		if err := handler(page); err != nil {
			return err
		}
		if page.NextSeq > 0 {
			_, err = b.Commit(streamID, consumerID, page.NextSeq, "")
			return err
		}
		return nil
	}

	if err := processOnce(); err != nil {
		return err
	}
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-wake:
			if err := processOnce(); err != nil {
				return err
			}
		}
	}
}

func decodeAgentMessage(rm model.StreamMessage) (AgentMessage, bool) {
	var am AgentMessage
	if err := json.Unmarshal([]byte(rm.Body), &am); err != nil || am.Kind == "" {
		return AgentMessage{}, false
	}
	am.Seq = rm.Seq
	am.Offset = rm.Offset
	if am.CreatedAt == "" {
		am.CreatedAt = rm.CreatedAt
	}
	return am, true
}
