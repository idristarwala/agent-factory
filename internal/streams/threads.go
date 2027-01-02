package streams

import (
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"fmt"
	"hash/fnv"
	"math/bits"
	"slices"
	"strings"
	"unicode"

	"github.com/idristarwala/agent-factory/internal/model"
)

// A thread is a conversation with rules. The bus knows four kinds:
//
//	ask        question, then reply, decline or timeout
//	handoff    handoff (the offer), then handoff_accept or handoff_reject, then handoff_complete
//	debate     propose, then challenge and revision, then verdict or conclude
//	replicate  finding, then replicate_claim, then replicate_confirm or replicate_refute
//
// The state is only ever worked out from the messages, so a restart, another worker
// and a checkpoint all see the same one. A message that breaks the rules is refused
// before it is stored.
const (
	ProtocolAsk       = "ask"
	ProtocolHandoff   = "handoff"
	ProtocolDebate    = "debate"
	ProtocolReplicate = "replicate"

	StateOpen       = "open"
	StateAnswered   = "answered"
	StateDeclined   = "declined"
	StateTimedOut   = "timed_out"
	StateOffered    = "offered"
	StateAccepted   = "accepted"
	StateRejected   = "rejected"
	StateCompleted  = "completed"
	StateSettled    = "settled"
	StateConcluded  = "concluded"
	StateReported   = "reported"
	StateClaimed    = "claimed"
	StateReplicated = "replicated"
	StateRefuted    = "refuted"

	ReasonCycle      = "cycle"
	ReasonStagnation = "stagnation"
	ReasonCap        = "cap_reached"

	// StatusRevise is the status of a verdict that asks for another revision.
	StatusRevise = "revise"

	// busAuthor writes timeouts and terminations.
	busAuthor = "bus"

	keepSettled  = 200
	keepSketches = 6
	keepEvidence = 500
)

// ErrThreadRule means that a message does not fit the state of its thread.
var ErrThreadRule = errors.New("the message does not fit its conversation")

// StoppedError means that a limit ended the conversation. It goes on once the limit
// is raised, or for a cycle and a stagnation with a message that brings new evidence.
type StoppedError struct {
	ThreadID, Reason, Limit string
}

func (e *StoppedError) Error() string {
	return fmt.Sprintf("conversation %s was stopped: %s (%s)", e.ThreadID, e.Reason, e.Limit)
}

// ThreadRef names a question or challenge in a thread.
type ThreadRef struct {
	ThreadID      string `json:"thread_id"`
	CorrelationID string `json:"correlation_id,omitempty"`
}

// OpenItem is a question without an answer, or a challenge.
type OpenItem struct {
	ID         string   `json:"id"`
	From       string   `json:"from"`
	To         []string `json:"to,omitempty"`
	DeadlineAt string   `json:"deadline_at,omitempty"`
	Seq        int64    `json:"seq"`
}

// Thread is the state of one conversation.
type Thread struct {
	ID       string `json:"id"`
	Protocol string `json:"protocol"`
	State    string `json:"state"`
	// Author opened it. To are the agents that an offer is for.
	Author string   `json:"author,omitempty"`
	To     []string `json:"to,omitempty"`
	// Questions wait for an answer, Challenges for a revision or a verdict.
	Questions  []OpenItem `json:"questions,omitempty"`
	Challenges []OpenItem `json:"challenges,omitempty"`
	// Holder has the work until DeadlineAt. It has to show Fence to finish it, so one
	// that lost its claim cannot.
	Holder     string `json:"holder,omitempty"`
	Fence      int64  `json:"fence,omitempty"`
	DeadlineAt string `json:"deadline_at,omitempty"`

	Turns   int     `json:"turns"`
	Tokens  int     `json:"tokens,omitempty"`
	CostUSD float64 `json:"cost_usd,omitempty"`
	// Idle counts turns between the same two agents without new evidence, Repeats
	// messages in a row that say what one before them said.
	Idle     int      `json:"idle,omitempty"`
	Repeats  int      `json:"repeats,omitempty"`
	Speakers []string `json:"speakers,omitempty"`
	Evidence []string `json:"evidence,omitempty"`
	Sketches []string `json:"sketches,omitempty"`

	// Stopped is the reason of the last termination, until the thread goes on.
	Stopped string `json:"stopped,omitempty"`
	Limit   string `json:"limit,omitempty"`
	LastSeq int64  `json:"last_seq"`
}

// Settled reports whether nobody owes the thread anything.
func (t *Thread) Settled() bool {
	switch t.State {
	case StateOpen, StateOffered, StateAccepted, StateReported, StateClaimed:
		return false
	}
	return true
}

// Waiting reports whether a question has no answer yet.
func (t *Thread) Waiting(id string) bool { return findItem(t.Questions, id) >= 0 }

func (t *Thread) challenged(id string) bool {
	return slices.ContainsFunc(t.Challenges, func(c OpenItem) bool { return c.ID == id })
}

func cloneThreads(threads []Thread) []Thread {
	out := slices.Clone(threads)
	for i := range out {
		t := &out[i]
		t.To, t.Questions, t.Challenges = slices.Clone(t.To), slices.Clone(t.Questions), slices.Clone(t.Challenges)
		t.Speakers, t.Evidence, t.Sketches = slices.Clone(t.Speakers), slices.Clone(t.Evidence), slices.Clone(t.Sketches)
	}
	return out
}

func findThread(threads []Thread, id string) *Thread {
	for i := range threads {
		if threads[i].ID == id {
			return &threads[i]
		}
	}
	return nil
}

func (msg AgentMessage) refs() []ThreadRef {
	if msg.ThreadID == "" {
		return nil
	}
	return append([]ThreadRef{{msg.ThreadID, msg.CorrelationID}}, msg.Also...)
}

// answers reports whether the message answers a question of a thread.
func (msg AgentMessage) answers(threadID, correlationID string) bool {
	return threadID != "" && slices.Contains(msg.refs(), ThreadRef{threadID, correlationID})
}

// needsThread reports whether a kind means nothing outside a thread.
func needsThread(kind string) bool {
	switch kind {
	case KindDecline, KindTimeout, KindHandoffAccept, KindHandoffReject, KindHandoffComplete, KindPropose, KindConclude,
		KindReplicateClaim, KindReplicated, KindRefuted, KindTermination:
		return true
	}
	return false
}

func protocolOf(kind string) string {
	switch kind {
	case KindQuestion, KindReply, KindDecline:
		return ProtocolAsk
	case KindHandoff, KindHandoffAccept, KindHandoffReject, KindHandoffComplete:
		return ProtocolHandoff
	case KindPropose, KindChallenge, KindRevision, KindVerdict, KindConclude:
		return ProtocolDebate
	case KindFinding, KindReplicateClaim, KindReplicated, KindRefuted:
		return ProtocolReplicate
	}
	return ""
}

// opens reports whether a kind starts a thread.
func opens(kind string) bool {
	return kind == KindQuestion || kind == KindHandoff || kind == KindPropose || kind == KindFinding
}

// finishes reports whether a kind hands in work or ends something. A stopped thread
// still takes it, so that no work is lost and an arbiter can settle it.
func finishes(kind string) bool {
	switch kind {
	case KindReply, KindDecline, KindTimeout, KindHandoffReject, KindHandoffComplete, KindVerdict, KindConclude, KindReplicated, KindRefuted, KindTermination:
		return true
	}
	return false
}

// addToThread works a stored message into the threads. It reports false for one that
// does not fit, which only bytes written past the bus can be.
func (cp *StreamCheckpoint) addToThread(msg AgentMessage) bool {
	if msg.Provenance == nil || msg.Provenance.AuthorKind == model.AuthorUnverified {
		return false
	}
	threads, err := applyToThreads(cp.Threads, msg)
	if err != nil {
		return false
	}
	cp.Threads = threads
	return true
}

// applyToThreads returns the threads after a message, or why it does not fit. The
// input does not change.
func applyToThreads(threads []Thread, msg AgentMessage) ([]Thread, error) {
	threads = cloneThreads(threads)
	if len(msg.Also) > 0 && msg.Kind != KindReply {
		return nil, fmt.Errorf("%w: only a reply can answer several questions", ErrThreadRule)
	}
	for i, ref := range msg.refs() {
		t := findThread(threads, ref.ThreadID)
		if t == nil {
			if !opens(msg.Kind) && msg.Kind != KindTermination {
				return nil, fmt.Errorf("%w: there is no conversation %s for a %s", ErrThreadRule, ref.ThreadID, msg.Kind)
			}
			threads = append(threads, Thread{ID: ref.ThreadID, Protocol: protocolOf(msg.Kind), State: StateOpen})
			t = &threads[len(threads)-1]
		}
		if err := t.apply(msg, ref.CorrelationID); err != nil {
			return nil, fmt.Errorf("%w: %s", ErrThreadRule, err)
		}
		if i == 0 {
			t.count(msg)
		}
		t.LastSeq = msg.Seq
	}
	return forgetSettled(threads), nil
}

// forgetSettled keeps every open thread and the newest settled ones.
func forgetSettled(threads []Thread) []Thread {
	var settled []int64
	for _, t := range threads {
		if t.Settled() {
			settled = append(settled, t.LastSeq)
		}
	}
	if len(settled) <= keepSettled {
		return threads
	}
	slices.Sort(settled)
	oldest := settled[len(settled)-keepSettled]
	return slices.DeleteFunc(threads, func(t Thread) bool { return t.Settled() && t.LastSeq < oldest })
}

// apply moves the thread to its next state.
func (t *Thread) apply(msg AgentMessage, correlation string) error {
	isAuthor := func(name string) bool { return name != "" && addresses([]string{name}, msg.AuthorID, msg.AuthorRole) }
	wrong := fmt.Errorf("a %s does not fit a %s conversation that is %s", msg.Kind, t.Protocol, t.State)
	switch msg.Kind {
	case KindTermination:
		if t.Protocol == "" {
			t.Protocol, _ = msg.Payload["protocol"].(string)
		}
		t.Stopped, t.Limit = msg.Status, msg.Key
		return nil
	case KindTimeout:
		return t.timeOut(msg, correlation)
	}
	if protocolOf(msg.Kind) != t.Protocol {
		return wrong
	}
	first := t.Turns == 0
	if opens(msg.Kind) && msg.Kind != KindQuestion && !first || !opens(msg.Kind) && first {
		return wrong
	}
	if first {
		t.Author = msg.AuthorID
	}
	// A claim lapses by itself. Until somebody looks, the state may still say claimed.
	lapsed := t.DeadlineAt != "" && t.DeadlineAt <= msg.CreatedAt
	takes := func() error {
		if t.Holder != "" && !lapsed && !(isAuthor(t.Holder) && msg.Fence == t.Fence) {
			return fmt.Errorf("%s already has this work", t.Holder)
		}
		if !isAuthor(t.Holder) || lapsed {
			t.Fence = msg.Seq
		}
		t.Holder, t.DeadlineAt = msg.AuthorID, msg.DeadlineAt
		return nil
	}
	holds := func() error {
		if !isAuthor(t.Holder) || msg.Fence != t.Fence {
			return fmt.Errorf("%s no longer has this work", msg.AuthorID)
		}
		return nil
	}

	switch msg.Kind {
	case KindQuestion:
		if correlation == "" || len(msg.Mentions) == 0 {
			return fmt.Errorf("a question needs a correlation id and somebody to answer it")
		}
		if findItem(t.Questions, correlation) >= 0 {
			return fmt.Errorf("question %s was asked before", correlation)
		}
		t.Questions = append(t.Questions, OpenItem{ID: correlation, From: msg.AuthorID, To: msg.Mentions, DeadlineAt: msg.DeadlineAt, Seq: msg.Seq})
		t.State = StateOpen
	case KindReply, KindDecline:
		at := findItem(t.Questions, correlation)
		if at < 0 {
			return fmt.Errorf("question %s is not open", correlation)
		}
		if !addresses(t.Questions[at].To, msg.AuthorID, msg.AuthorRole) {
			return fmt.Errorf("question %s is not for %s", correlation, msg.AuthorID)
		}
		t.Questions = slices.Delete(t.Questions, at, at+1)
		if len(t.Questions) == 0 {
			t.State = map[string]string{KindReply: StateAnswered, KindDecline: StateDeclined}[msg.Kind]
		}

	case KindHandoff:
		if len(msg.Mentions) == 0 {
			return fmt.Errorf("an offer needs somebody to take it")
		}
		t.To, t.DeadlineAt, t.State = msg.Mentions, msg.DeadlineAt, StateOffered
	case KindHandoffAccept:
		if !addresses(t.To, msg.AuthorID, msg.AuthorRole) {
			return fmt.Errorf("the offer is not for %s", msg.AuthorID)
		}
		if t.State == StateOffered && lapsed || t.State != StateOffered && t.State != StateAccepted {
			return wrong
		}
		if err := takes(); err != nil {
			return err
		}
		t.State = StateAccepted
	case KindHandoffReject:
		if t.State != StateOffered || !addresses(t.To, msg.AuthorID, msg.AuthorRole) {
			return wrong
		}
		t.To = slices.DeleteFunc(t.To, func(name string) bool { return isAuthor(name) })
		if len(t.To) == 0 {
			t.State = StateRejected
		}
	case KindHandoffComplete:
		if t.State != StateAccepted {
			return wrong
		}
		if err := holds(); err != nil {
			return err
		}
		t.State, t.DeadlineAt = StateCompleted, ""

	case KindPropose:
		t.State = StateOpen
	case KindChallenge:
		if t.State != StateOpen || isAuthor(t.Author) {
			return wrong
		}
		if correlation == "" || t.challenged(correlation) {
			return fmt.Errorf("a challenge needs a correlation id of its own")
		}
		t.Challenges = append(t.Challenges, OpenItem{ID: correlation, From: msg.AuthorID, Seq: msg.Seq})
	case KindRevision:
		if t.State != StateOpen || !isAuthor(t.Author) {
			return wrong
		}
		if correlation == "" {
			t.Challenges = nil
			break
		}
		at := findItem(t.Challenges, correlation)
		if at < 0 {
			return fmt.Errorf("challenge %s is not open", correlation)
		}
		t.Challenges = slices.Delete(t.Challenges, at, at+1)
	case KindVerdict:
		if t.State != StateOpen || isAuthor(t.Author) {
			return wrong
		}
		if msg.Status != StatusRevise {
			t.State, t.Challenges = StateSettled, nil
		}
	case KindConclude:
		if t.State != StateOpen || !isAuthor(t.Author) {
			return wrong
		}
		if len(t.Challenges) > 0 {
			return fmt.Errorf("%d challenges have no revision or verdict yet", len(t.Challenges))
		}
		t.State = StateConcluded

	case KindFinding:
		t.State = StateReported
	case KindReplicateClaim:
		if isAuthor(t.Author) {
			return fmt.Errorf("%s cannot replicate its own finding", msg.AuthorID)
		}
		if t.State != StateClaimed {
			t.Holder, t.DeadlineAt = "", ""
		}
		if err := takes(); err != nil {
			return err
		}
		t.State = StateClaimed
	case KindReplicated, KindRefuted:
		if t.State != StateClaimed {
			return wrong
		}
		if err := holds(); err != nil {
			return err
		}
		t.DeadlineAt = ""
		t.State = map[string]string{KindReplicated: StateReplicated, KindRefuted: StateRefuted}[msg.Kind]
	}
	return nil
}

// timeOut ends a question or an offer that nobody took in time, and frees work whose
// holder went quiet.
func (t *Thread) timeOut(msg AgentMessage, correlation string) error {
	if t.Protocol == ProtocolAsk {
		at := findItem(t.Questions, correlation)
		if at < 0 || t.Questions[at].DeadlineAt == "" || t.Questions[at].DeadlineAt > msg.CreatedAt {
			return fmt.Errorf("question %s is not overdue", correlation)
		}
		t.Questions = slices.Delete(t.Questions, at, at+1)
		if len(t.Questions) == 0 {
			t.State = StateTimedOut
		}
		return nil
	}
	if t.Settled() || t.DeadlineAt == "" || t.DeadlineAt > msg.CreatedAt {
		return fmt.Errorf("nothing is overdue")
	}
	switch t.State {
	case StateOffered, StateAccepted:
		t.State = StateTimedOut
	case StateClaimed:
		t.State = StateReported
	}
	t.Holder, t.DeadlineAt = "", ""
	return nil
}

func findItem(items []OpenItem, id string) int {
	return slices.IndexFunc(items, func(item OpenItem) bool { return item.ID == id })
}

// count adds the message to what the limits look at.
func (t *Thread) count(msg AgentMessage) {
	if msg.Kind == KindTermination || msg.Kind == KindTimeout {
		return
	}
	t.Stopped, t.Limit = "", ""
	t.Turns++
	if use := msg.TokenUsage; use != nil {
		t.Tokens += max(use.TotalTokens, use.PromptTokens+use.CompletionTokens)
		if msg.CostUSD == 0 {
			t.CostUSD += use.CostUSD + use.ToolUSD
		}
	}
	t.CostUSD += msg.CostUSD

	fresh := t.newEvidence(msg)
	t.Evidence = append(t.Evidence, fresh...)
	t.Evidence = t.Evidence[max(0, len(t.Evidence)-keepEvidence):]
	sketch := sketchOf(msg.Body)
	repeated := slices.ContainsFunc(t.Sketches, func(old string) bool { return sameSketch(old, sketch) })
	t.Sketches = append(t.Sketches, sketch)
	t.Sketches = t.Sketches[max(0, len(t.Sketches)-keepSketches):]

	n := len(t.Speakers)
	switch {
	case len(fresh) > 0:
		t.Idle = 0
	case n > 0 && t.Speakers[n-1] == msg.AuthorID:
		// The same agent goes on.
	case n < 2 || t.Speakers[n-2] == msg.AuthorID:
		t.Idle++
	default:
		// A third agent joined in.
		t.Idle = 1
	}
	if repeated && len(fresh) == 0 {
		t.Repeats++
	} else {
		t.Repeats = 0
	}
	if n == 0 || t.Speakers[n-1] != msg.AuthorID {
		t.Speakers = append(t.Speakers, msg.AuthorID)
		t.Speakers = t.Speakers[max(0, len(t.Speakers)-2):]
	}
}

func (t *Thread) newEvidence(msg AgentMessage) []string {
	var fresh []string
	for _, ref := range msg.EvidenceRefs {
		if !slices.Contains(t.Evidence, ref) && !slices.Contains(fresh, ref) {
			fresh = append(fresh, ref)
		}
	}
	return fresh
}

// over returns the limit that the thread has reached.
func (t *Thread) over(l model.ConversationLimits) (reason, limit string) {
	l = NormalizeLimits(l)
	reached := func(used, most int) bool { return most > 0 && used >= most }
	switch {
	case reached(t.Turns, l.MaxRoundsPerThread):
		return ReasonCap, "max_rounds_per_thread"
	case reached(t.Tokens, l.MaxConversationTokens):
		return ReasonCap, "max_conversation_tokens"
	case l.MaxConversationCostUSD > 0 && t.CostUSD >= l.MaxConversationCostUSD:
		return ReasonCap, "max_conversation_cost_usd"
	case reached(t.Idle, 2*l.MaxIdleExchanges):
		return ReasonCycle, "max_idle_exchanges"
	case reached(t.Repeats, l.MaxRepeats):
		return ReasonStagnation, "max_repeats"
	}
	return "", ""
}

// NormalizeLimits fills in the defaults.
func NormalizeLimits(l model.ConversationLimits) model.ConversationLimits {
	set := func(value *int, usual int) {
		if *value == 0 {
			*value = usual
		}
	}
	set(&l.MaxRoundsPerThread, 64)
	set(&l.MaxFanoutPerMessage, 16)
	set(&l.MaxConversationTokens, 2_000_000)
	set(&l.MaxIdleExchanges, 6)
	set(&l.MaxRepeats, 3)
	set(&l.AnswerDeadlineSeconds, 900)
	if l.MaxConversationCostUSD == 0 {
		l.MaxConversationCostUSD = 100
	}
	return l
}

// sketchOf makes a short print of a text. Texts with nearly the same words get nearly
// the same print. Words with a digit must match exactly, because another number is
// another statement.
func sketchOf(text string) string {
	words := strings.FieldsFunc(strings.ToLower(text), func(r rune) bool { return !unicode.IsLetter(r) && !unicode.IsDigit(r) && r != '.' && r != '-' })
	slices.Sort(words)
	var sum [64]int
	exact := sha256.New()
	for _, word := range slices.Compact(words) {
		if strings.ContainsFunc(word, unicode.IsDigit) {
			_, _ = exact.Write([]byte(word + " "))
		}
		h := fnv.New64a()
		_, _ = h.Write([]byte(word))
		for bit, v := 0, h.Sum64(); bit < 64; bit++ {
			sum[bit] += int(v>>bit&1)*2 - 1
		}
	}
	var out uint64
	for bit, n := range sum {
		if n > 0 {
			out |= 1 << bit
		}
	}
	return fmt.Sprintf("%016x%08x", out, binary.BigEndian.Uint32(exact.Sum(nil)))
}

func sameSketch(a, b string) bool {
	if len(a) != 24 || len(b) != 24 || a[16:] != b[16:] {
		return false
	}
	var x, y uint64
	_, errX := fmt.Sscanf(a[:16], "%x", &x)
	_, errY := fmt.Sscanf(b[:16], "%x", &y)
	return errX == nil && errY == nil && bits.OnesCount64(x^y) <= 3
}
