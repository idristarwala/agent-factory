package streams

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"

	"github.com/idristarwala/agent-factory/internal/clock"
	"github.com/idristarwala/agent-factory/internal/model"
	"github.com/idristarwala/agent-factory/internal/store"
)

const (
	// keepEntries is how many entries of one section a checkpoint carries. Older
	// ones move to archive pages, so the checkpoint stays small and nothing is lost.
	keepEntries     = 100
	keepBytes       = 32 << 10
	archivePageSize = 200

	// FindingKeyPrefix starts the key of an agent's own report in a case.
	FindingKeyPrefix = "finding:"
)

// CheckpointEntry is one item of a checkpoint and the message it came from.
type CheckpointEntry struct {
	ID           string         `json:"id,omitempty"`
	Key          string         `json:"key,omitempty"`
	Kind         string         `json:"kind"`
	ThreadID     string         `json:"thread_id,omitempty"`
	Correlation  string         `json:"correlation_id,omitempty"`
	Status       string         `json:"status,omitempty"`
	CaseID       string         `json:"case_id,omitempty"`
	AuthorID     string         `json:"author_id,omitempty"`
	AuthorRole   string         `json:"author_role,omitempty"`
	Mentions     []string       `json:"mentions,omitempty"`
	EvidenceRefs []string       `json:"evidence_refs,omitempty"`
	Body         string         `json:"body,omitempty"`
	Payload      map[string]any `json:"payload,omitempty"`
	Offset       string         `json:"offset"`
	Seq          int64          `json:"seq"`
	// Provenance is that of the message. A checkpoint never makes it look cleaner.
	Provenance *model.Provenance `json:"provenance,omitempty"`
}

// StreamCheckpoint is the state of a stream after ThroughSeq. Code builds it from
// the messages, except ModelSummary, which a model wrote and which is labelled.
// Decisions and verdicts are never dropped: old ones are on the archive pages.
type StreamCheckpoint struct {
	ThroughSeq    int64  `json:"through_seq"`
	ThroughOffset string `json:"through_offset"`
	// LatestAt is when the newest message in it was written.
	LatestAt string `json:"latest_at,omitempty"`
	// PrevSeq is the checkpoint before this one.
	PrevSeq int64 `json:"prev_seq,omitempty"`

	OpenFindings   []CheckpointEntry `json:"open_findings,omitempty"`
	Hypotheses     []CheckpointEntry `json:"hypotheses,omitempty"`
	Lessons        []CheckpointEntry `json:"lessons,omitempty"`
	Patterns       []CheckpointEntry `json:"patterns,omitempty"`
	OpenQuestions  []CheckpointEntry `json:"open_questions,omitempty"`
	OpenChallenges []CheckpointEntry `json:"open_challenges,omitempty"`
	Instructions   []CheckpointEntry `json:"instructions,omitempty"`
	Decisions      []CheckpointEntry `json:"decisions,omitempty"`
	Verdicts       []CheckpointEntry `json:"verdicts,omitempty"`
	// Stopped are the conversations that a limit ended, each with the reason.
	Stopped []CheckpointEntry `json:"stopped,omitempty"`
	// Threads is the state of every open conversation and of the newest settled ones.
	Threads []Thread `json:"threads,omitempty"`

	// ArchivePages counts the pages that hold older entries, numbered from 1.
	ArchivePages int `json:"archive_pages,omitempty"`
	// LeftOut counts the entries that did not fit this read, by section.
	LeftOut map[string]int `json:"left_out,omitempty"`

	ModelSummary      string `json:"model_summary,omitempty"`
	ModelSummaryLabel string `json:"model_summary_label,omitempty"`

	Seq    int64  `json:"-"`
	Offset string `json:"-"`
}

type checkpointSection struct {
	name    string
	entries *[]CheckpointEntry
}

// sections lists the parts of a checkpoint, the ones to keep first at the top.
func (cp *StreamCheckpoint) sections() []checkpointSection {
	return []checkpointSection{
		{"decisions", &cp.Decisions}, {"verdicts", &cp.Verdicts}, {"instructions", &cp.Instructions},
		{"open_questions", &cp.OpenQuestions}, {"open_challenges", &cp.OpenChallenges}, {"stopped", &cp.Stopped},
		{"patterns", &cp.Patterns}, {"open_findings", &cp.OpenFindings},
		{"hypotheses", &cp.Hypotheses}, {"lessons", &cp.Lessons},
	}
}

// Entries returns every entry in stream order.
func (cp *StreamCheckpoint) Entries() []CheckpointEntry {
	if cp == nil {
		return nil
	}
	var out []CheckpointEntry
	for _, section := range cp.sections() {
		out = append(out, *section.entries...)
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].Seq < out[j].Seq })
	return out
}

// taint is the worst of the entries.
func (cp *StreamCheckpoint) taint() string {
	worst := model.TaintClean
	for _, entry := range cp.Entries() {
		if entry.Provenance != nil {
			worst = model.MaxTaint(worst, entry.Provenance.TaintLevel)
		}
	}
	return worst
}

func (cp *StreamCheckpoint) size() int {
	if cp == nil {
		return 0
	}
	raw, _ := json.Marshal(cp)
	return len(raw)
}

// clone copies the lists, so a fold does not change the checkpoint it starts from.
func (cp *StreamCheckpoint) clone() *StreamCheckpoint {
	out := *cp
	for _, section := range out.sections() {
		*section.entries = append([]CheckpointEntry(nil), *section.entries...)
	}
	out.Threads = cloneThreads(cp.Threads)
	return &out
}

// Fit returns a copy of at most about budget bytes. Each section keeps its newest
// entries in turn, and LeftOut counts the rest.
func (cp *StreamCheckpoint) Fit(budget int) *StreamCheckpoint {
	if cp == nil || cp.size() <= budget {
		return cp
	}
	out := cp.clone()
	// The bus keeps track of threads by itself. A reader needs the entries.
	if out.Threads = nil; out.size() <= budget {
		return out
	}
	out.LeftOut = map[string]int{}
	from, to := cp.sections(), out.sections()
	for _, section := range to {
		*section.entries = nil
		out.LeftOut[section.name] = 0
	}
	used := out.size()
	if used > budget {
		out.ModelSummary, out.ModelSummaryLabel = "", ""
		used = out.size()
	}
	full := make([]bool, len(from))
	for taken, more := 0, true; more; taken++ {
		more = false
		for i, section := range from {
			all := *section.entries
			if full[i] || taken >= len(all) {
				continue
			}
			entry := all[len(all)-1-taken]
			raw, _ := json.Marshal(entry)
			if used+len(raw)+1 > budget {
				full[i] = true
				continue
			}
			used += len(raw) + 1
			*to[i].entries = append([]CheckpointEntry{entry}, *to[i].entries...)
			more = true
		}
	}
	for i, section := range from {
		if missing := len(*section.entries) - len(*to[i].entries); missing > 0 {
			out.LeftOut[section.name] = missing
		} else {
			delete(out.LeftOut, section.name)
		}
	}
	return out
}

// checkpointAsOf returns the newest checkpoint that holds nothing written after
// asOf, or nil.
func (b *Bus) checkpointAsOf(streamID, asOf string) (*StreamCheckpoint, error) {
	head, err := b.Local.Store.GetStreamCheckpointHead(streamID)
	if err != nil || head == nil {
		return nil, err
	}
	for seq := head.Seq; seq > 0; {
		raw, err := b.Local.Store.GetStreamMessage(streamID, seq)
		if err != nil {
			return nil, err
		}
		if raw == nil {
			if seq == head.Seq {
				return nil, fmt.Errorf("checkpoint %d of stream %s is missing", seq, streamID)
			}
			return nil, nil
		}
		msg, ok := b.open(*raw)
		if !ok || msg.Checkpoint == nil {
			return nil, fmt.Errorf("checkpoint %d of stream %s cannot be read", seq, streamID)
		}
		cp := msg.Checkpoint
		cp.Seq, cp.Offset = raw.Seq, raw.Offset
		if asOf == "" || raw.CreatedAt <= asOf && cp.LatestAt <= asOf {
			return cp, nil
		}
		seq = cp.PrevSeq
	}
	return nil, nil
}

// CompactCheckpoint folds everything since the last checkpoint into a new one and
// appends it. modelSummary is optional text from a model.
func (b *Bus) CompactCheckpoint(ctx context.Context, streamID, modelSummary string) (*StreamCheckpoint, error) {
	if !b.ready() {
		return nil, errNoBus
	}
	if _, err := b.Local.Head(ctx, streamID); err != nil {
		return nil, err
	}
	for try := 0; ; try++ {
		prev, err := b.checkpointAsOf(streamID, "")
		if err != nil {
			return nil, err
		}
		cp, err := b.fold(streamID, prev, "")
		if err != nil {
			return nil, err
		}
		pages := cp.archive(streamID)
		if prev != nil {
			cp.PrevSeq = prev.Seq
		}
		// An old summary does not describe the newer messages.
		cp.ModelSummary, cp.ModelSummaryLabel = strings.TrimSpace(modelSummary), ""
		if cp.ModelSummary != "" {
			cp.ModelSummaryLabel = ModelSummaryLabel
		}
		at := clock.Format(clock.Real{}.Now())
		raw, err := b.seal(streamID, &AgentMessage{
			Kind: KindCheckpoint, Checkpoint: cp, CreatedAt: at, Body: "checkpoint through " + cp.ThroughOffset,
			Provenance: &model.Provenance{AuthorKind: model.AuthorAgent, TaintLevel: cp.taint()},
		})
		if err != nil {
			return nil, err
		}
		got, err := b.Local.Store.AppendStreamCheckpoint(streamID, cp.PrevSeq, cp.ThroughSeq, raw, pages, at)
		if errors.Is(err, store.ErrCheckpointMoved) && try < 5 {
			continue
		}
		if err != nil {
			return nil, err
		}
		cp.Offset = got.NextOffset
		_, cp.Seq, err = store.ParseStreamOffset(got.NextOffset)
		return cp, err
	}
}

func (b *Bus) refreshCheckpoint(ctx context.Context, streamID string) (*StreamCheckpoint, error) {
	return b.CompactCheckpoint(ctx, streamID, "")
}

// fold adds the messages after prev to a copy of it.
func (b *Bus) fold(streamID string, prev *StreamCheckpoint, asOf string) (*StreamCheckpoint, error) {
	cp := &StreamCheckpoint{ThroughOffset: store.FormatStreamOffset(0)}
	if prev != nil {
		cp = prev.clone()
	}
	for {
		page, err := b.Local.Store.ListStreamMessagesAsOf(streamID, cp.ThroughSeq, asOf, pageLimit)
		if err != nil {
			return nil, err
		}
		for _, item := range page {
			cp.ThroughSeq, cp.ThroughOffset = item.Seq, item.Offset
			msg, ok := b.open(item)
			if !ok || msg.Kind == KindCheckpoint {
				continue
			}
			cp.LatestAt = max(cp.LatestAt, item.CreatedAt)
			cp.add(msg)
		}
		if len(page) < pageLimit {
			break
		}
	}
	return cp, nil
}

func (cp *StreamCheckpoint) add(msg AgentMessage) {
	entry := CheckpointEntry{
		ID: msg.ID, Key: msg.Key, Kind: msg.Kind, Status: msg.Status, CaseID: msg.CaseID, AuthorID: msg.AuthorID, AuthorRole: msg.AuthorRole,
		Mentions: msg.Mentions, EvidenceRefs: msg.EvidenceRefs, Body: msg.Body, Payload: msg.Payload, Offset: msg.Offset, Seq: msg.Seq,
		Provenance: msg.Provenance, ThreadID: msg.ThreadID, Correlation: msg.CorrelationID,
	}
	closed := isClosed(msg.Status)
	if msg.ThreadID != "" {
		if !cp.addToThread(msg) {
			// It broke the rules of its thread, so it changes nothing there.
			return
		}
		if msg.Kind != KindTermination {
			cp.Stopped = outsideThread(cp.Stopped, msg.ThreadID)
		}
	}
	switch msg.Kind {
	case KindFinding:
		replaceKeyed(&cp.OpenFindings, entry, closed)
	case KindHypothesis:
		// A settled hypothesis stays, with its status, so nobody tests it again.
		replaceKeyed(&cp.Hypotheses, entry, false)
	case KindLesson:
		replaceKeyed(&cp.Lessons, entry, closed)
	case KindPatternShared:
		replaceKeyed(&cp.Patterns, entry, closed)
	case KindQuestion:
		replaceKeyed(&cp.OpenQuestions, entry, closed)
	case KindReply:
		cp.OpenQuestions = without(cp.OpenQuestions, func(q CheckpointEntry) bool {
			if q.ThreadID != "" {
				return msg.answers(q.ThreadID, q.Correlation)
			}
			return q.Key != "" && q.Key == msg.Key || addresses(q.Mentions, msg.AuthorID, msg.AuthorRole) && addresses(msg.Mentions, q.AuthorID, q.AuthorRole)
		})
		// A reply gives the agent's whole report again, so it replaces the last one.
		if !strings.HasPrefix(msg.Key, FindingKeyPrefix) {
			entry.Key = ""
		}
		replaceKeyed(&cp.OpenFindings, entry, closed)
	case KindChallenge:
		replaceKeyed(&cp.OpenChallenges, entry, closed)
	case KindRevision:
		cp.closeChallenges(msg)
		if msg.ThreadID != "" {
			entry.Key = msg.ThreadID
		}
		replaceKeyed(&cp.OpenFindings, entry, closed)
	case KindPropose:
		entry.Key = msg.ThreadID
		replaceKeyed(&cp.OpenFindings, entry, closed)
	case KindDecline, KindTimeout:
		cp.OpenQuestions = without(cp.OpenQuestions, func(q CheckpointEntry) bool { return msg.answers(q.ThreadID, q.Correlation) })
		if msg.Kind == KindTimeout {
			cp.Instructions = outsideThread(cp.Instructions, msg.ThreadID)
		}
	case KindHandoffReject, KindHandoffComplete:
		if t := findThread(cp.Threads, msg.ThreadID); t != nil && t.Settled() {
			cp.Instructions = outsideThread(cp.Instructions, msg.ThreadID)
		}
	case KindReplicated, KindRefuted:
		for i := range cp.OpenFindings {
			if cp.OpenFindings[i].ThreadID == msg.ThreadID {
				cp.OpenFindings[i].Status = map[string]string{KindReplicated: "replicated", KindRefuted: "refuted"}[msg.Kind]
			}
		}
	case KindTermination:
		cp.Stopped = append(outsideThread(cp.Stopped, msg.ThreadID), entry)
	case KindSteer, KindHandoff:
		cp.Instructions = append(cp.Instructions, entry)
	case KindDecision:
		// The decision of a case settles what its agents still argue about.
		for i := range cp.Threads {
			if t := &cp.Threads[i]; t.Protocol == ProtocolDebate && !t.Settled() {
				t.State, t.Challenges, t.LastSeq = StateSettled, nil, msg.Seq
				cp.OpenChallenges = outsideThread(cp.OpenChallenges, t.ID)
			}
		}
		cp.Decisions = append(cp.Decisions, entry)
	case KindVerdict:
		cp.Verdicts = append(cp.Verdicts, entry)
		// The verdict of a round answers the challenges of the rounds before it.
		cp.closeChallenges(msg)
	}
}

// closeChallenges drops the challenges that a revision or a verdict answers.
func (cp *StreamCheckpoint) closeChallenges(msg AgentMessage) {
	cp.OpenChallenges = without(cp.OpenChallenges, func(c CheckpointEntry) bool {
		if c.ThreadID != msg.ThreadID {
			return false
		}
		t := findThread(cp.Threads, msg.ThreadID)
		return t == nil || !t.challenged(c.Correlation)
	})
}

// outsideThread drops the entries of a thread.
func outsideThread(list []CheckpointEntry, threadID string) []CheckpointEntry {
	return without(list, func(entry CheckpointEntry) bool { return entry.ThreadID == threadID })
}

func isClosed(status string) bool {
	switch strings.ToLower(strings.TrimSpace(status)) {
	case "closed", "refuted", "retired", "withdrawn", "answered":
		return true
	}
	return false
}

func addresses(mentions []string, id, role string) bool {
	for _, name := range mentions {
		if name != "" && (strings.EqualFold(name, id) || strings.EqualFold(name, role)) {
			return true
		}
	}
	return false
}

func without(list []CheckpointEntry, drop func(CheckpointEntry) bool) []CheckpointEntry {
	var kept []CheckpointEntry
	for _, entry := range list {
		if !drop(entry) {
			kept = append(kept, entry)
		}
	}
	return kept
}

func replaceKeyed(list *[]CheckpointEntry, entry CheckpointEntry, closed bool) {
	if entry.Key != "" {
		*list = without(*list, func(old CheckpointEntry) bool { return old.Key == entry.Key })
	}
	if !closed {
		*list = append(*list, entry)
	}
}

// archive moves the oldest entries of each long section to pages.
func (cp *StreamCheckpoint) archive(streamID string) []model.StreamArchivePage {
	var old []any
	for _, section := range cp.sections() {
		extra := 0
		for i, used := len(*section.entries)-1, 0; i >= 0; i-- {
			raw, _ := json.Marshal((*section.entries)[i])
			used += len(raw)
			// The newest entry stays whatever its size.
			if i < len(*section.entries)-1 && (used > keepBytes || len(*section.entries)-i > keepEntries) {
				extra = i + 1
				break
			}
		}
		if extra > 0 {
			for _, entry := range (*section.entries)[:extra] {
				old = append(old, entry)
			}
			*section.entries = append([]CheckpointEntry(nil), (*section.entries)[extra:]...)
		}
	}
	var pages []model.StreamArchivePage
	for len(old) > 0 {
		n := min(len(old), archivePageSize)
		cp.ArchivePages++
		pages = append(pages, model.StreamArchivePage{StreamID: streamID, Page: cp.ArchivePages, Entries: old[:n]})
		old = old[n:]
	}
	return pages
}

// Archived returns one page of older checkpoint entries, numbered from 1.
func (b *Bus) Archived(streamID string, page int) ([]CheckpointEntry, error) {
	if !b.ready() {
		return nil, errNoBus
	}
	rec, err := b.Local.Store.GetStreamArchivePage(streamID, page)
	if err != nil {
		return nil, err
	}
	if rec == nil {
		return nil, fmt.Errorf("stream %s has no archive page %d", streamID, page)
	}
	raw, err := json.Marshal(rec.Entries)
	if err != nil {
		return nil, err
	}
	var out []CheckpointEntry
	return out, json.Unmarshal(raw, &out)
}
