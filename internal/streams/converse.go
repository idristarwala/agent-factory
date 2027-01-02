package streams

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/idristarwala/agent-factory/internal/clock"
	"github.com/idristarwala/agent-factory/internal/model"
	"github.com/idristarwala/agent-factory/internal/store"
)

const (
	// maxTries is how often a message is checked again because another came first.
	maxTries = 100
	dueBatch = 200
)

// inThread checks a message against its thread and appends it. Both look at the same
// last message, so two writers cannot both take a claim.
func (b *Bus) inThread(ctx context.Context, streamID string, msg *AgentMessage, write func(tail *int64) error) error {
	if msg.ThreadID == "" {
		if needsThread(msg.Kind) {
			return fmt.Errorf("%w: a %s needs a thread id", ErrThreadRule, msg.Kind)
		}
		msg.DeadlineAt = ""
		return write(nil)
	}
	at, err := normalAsOf(msg.DeadlineAt)
	if err != nil {
		return fmt.Errorf("deadline: %w", err)
	}
	msg.DeadlineAt = at
	for range maxTries {
		if err := ctx.Err(); err != nil {
			return err
		}
		if msg.ID != "" {
			if old, err := b.Local.Store.FindStreamMessage(streamID, msg.ID); err != nil {
				return err
			} else if old != nil {
				return write(nil) // The append sees that it is a repeat.
			}
		}
		threads, tail, err := b.threads(streamID)
		if err != nil {
			return err
		}
		if err := b.stop(ctx, streamID, findThread(threads, msg.ThreadID), *msg); err != nil {
			return err
		}
		next := *msg
		next.Seq = tail + 1
		after, err := applyToThreads(threads, next)
		if err != nil {
			return err
		}
		err = write(&tail)
		if errors.Is(err, store.ErrStreamMoved) {
			continue
		}
		if err != nil || msg.Kind == KindTermination {
			return err
		}
		// The message is stored, so the work behind it is kept even when it was the last.
		if t := findThread(after, msg.ThreadID); t != nil && !t.Settled() {
			if reason, limit := t.over(msg.Limits); reason != "" {
				return b.terminate(ctx, streamID, *t, *msg, reason, limit, nil)
			}
		}
		return nil
	}
	return fmt.Errorf("conversation %s is too busy to write to", msg.ThreadID)
}

// stop refuses a message that would go on with a thread past its limits.
func (b *Bus) stop(ctx context.Context, streamID string, t *Thread, msg AgentMessage) error {
	if msg.Kind == KindTermination {
		return nil
	}
	if most := NormalizeLimits(msg.Limits).MaxFanoutPerMessage; most > 0 && len(msg.Mentions) > most {
		if t == nil {
			t = &Thread{ID: msg.ThreadID, Protocol: protocolOf(msg.Kind)}
		}
		const limit = "max_fanout_per_message"
		// The text goes with the termination, so that whoever takes over can send it.
		if err := b.terminate(ctx, streamID, *t, msg, ReasonCap, limit, map[string]any{"refused": msg.Body, "mentions": msg.Mentions}); err != nil {
			return err
		}
		return &StoppedError{msg.ThreadID, ReasonCap, limit}
	}
	if t == nil || finishes(msg.Kind) {
		return nil
	}
	reason, limit := t.over(msg.Limits)
	if reason == "" || reason != ReasonCap && len(t.newEvidence(msg)) > 0 {
		return nil
	}
	if t.Stopped == "" {
		if err := b.terminate(ctx, streamID, *t, msg, reason, limit, nil); err != nil {
			return err
		}
	}
	return &StoppedError{msg.ThreadID, reason, limit}
}

// Stop ends a thread at a limit that its caller keeps.
func (b *Bus) Stop(ctx context.Context, streamID, threadID, limit string, by AgentMessage) error {
	t, err := b.Thread(streamID, threadID)
	if err != nil || t == nil || t.Stopped != "" {
		return err
	}
	return b.terminate(ctx, streamID, *t, by, ReasonCap, limit, nil)
}

// terminate says on the stream that a limit ended a thread, and why.
func (b *Bus) terminate(ctx context.Context, streamID string, t Thread, by AgentMessage, reason, limit string, more map[string]any) error {
	payload := map[string]any{"protocol": t.Protocol, "state": t.State, "turns": t.Turns, "tokens": t.Tokens, "cost_usd": t.CostUSD}
	for key, value := range more {
		payload[key] = value
	}
	_, err := b.publish(ctx, streamID, AgentMessage{
		ID: fmt.Sprintf("stop:%s:%s:%d", t.ID, limit, t.Turns), Kind: KindTermination, ThreadID: t.ID, Status: reason, Key: limit,
		CaseID: by.CaseID, DomainID: by.DomainID, AuthorID: busAuthor, AuthorRole: busAuthor, CreatedAt: by.CreatedAt, Payload: payload,
		Body:       fmt.Sprintf("conversation %s stopped after %d messages: %s (%s)", t.ID, t.Turns, reason, limit),
		Provenance: clean(),
	})
	return err
}

// clean is the provenance of what the bus itself writes.
func clean() *model.Provenance {
	return &model.Provenance{AuthorKind: model.AuthorCoordinator, TaintLevel: model.TaintClean}
}

// threads works out the state of every thread, and the last message it covers.
func (b *Bus) threads(streamID string) ([]Thread, int64, error) {
	prev, err := b.checkpointAsOf(streamID, "")
	if err != nil {
		return nil, 0, err
	}
	cp, err := b.fold(streamID, prev, "")
	if err != nil {
		return nil, 0, err
	}
	stream, err := b.Local.Store.GetStream(streamID)
	if err != nil || stream == nil {
		return cp.Threads, cp.ThroughSeq, err
	}
	// Retention may have removed the newest messages too, which carry no thread then.
	return cp.Threads, max(cp.ThroughSeq, stream.PrunedThrough), nil
}

// Threads returns the state of the conversations on a stream.
func (b *Bus) Threads(streamID string) ([]Thread, error) {
	if !b.ready() {
		return nil, errNoBus
	}
	threads, _, err := b.threads(strings.TrimSpace(streamID))
	return threads, err
}

// Thread returns the state of one conversation, or nil.
func (b *Bus) Thread(streamID, threadID string) (*Thread, error) {
	threads, err := b.Threads(streamID)
	return findThread(threads, threadID), err
}

// ExpireDue writes the timeouts of every stream that are due at now.
func (b *Bus) ExpireDue(ctx context.Context, now string) error {
	if !b.ready() {
		return errNoBus
	}
	var failed []error
	for {
		due, err := b.Local.Store.StreamDeadlinesDue(now, dueBatch)
		if err != nil {
			return errors.Join(append(failed, err)...)
		}
		dropped := 0
		for _, item := range due {
			if err := b.Expire(ctx, item.StreamID, now); err != nil {
				failed = append(failed, fmt.Errorf("timeouts of %s: %w", item.StreamID, err))
				continue
			}
			if err := b.Local.Store.DropStreamDeadline(item.ID); err != nil {
				return errors.Join(append(failed, err)...)
			}
			dropped++
		}
		if len(due) < dueBatch || dropped == 0 {
			return errors.Join(failed...)
		}
	}
}

// Expire writes a timeout for everything on a stream that is overdue at now. Nobody
// waits for an answer on a closed stream.
func (b *Bus) Expire(ctx context.Context, streamID, now string) error {
	stream, err := b.Local.Store.GetStream(streamID)
	if err != nil || stream == nil || stream.Closed {
		return err
	}
	threads, err := b.Threads(streamID)
	if err != nil {
		return err
	}
	var failed []error
	late := func(t Thread, correlation, deadline, text string, to []string) {
		if deadline == "" || deadline > now {
			return
		}
		_, err := b.publish(ctx, streamID, AgentMessage{
			ID: "timeout:" + t.ID + ":" + correlation + ":" + deadline, Kind: KindTimeout, ThreadID: t.ID, CorrelationID: correlation,
			AuthorID: busAuthor, AuthorRole: busAuthor, Mentions: to, Body: text, CreatedAt: now, Provenance: clean(),
		})
		// Somebody may have answered in the meantime.
		if err != nil && !errors.Is(err, ErrThreadRule) {
			failed = append(failed, err)
		}
	}
	for _, t := range threads {
		for _, q := range t.Questions {
			late(t, q.ID, q.DeadlineAt, strings.Join(q.To, ", ")+" gave no answer in time", []string{q.From})
		}
		if !t.Settled() {
			late(t, "", t.DeadlineAt, first(t.Holder, strings.Join(t.To, ", "))+" did not finish in time", []string{t.Author})
		}
	}
	return errors.Join(failed...)
}

func first(values ...string) string {
	return values[max(0, slices.IndexFunc(values, func(v string) bool { return v != "" }))]
}

// Await waits until a question has its reply, decline or timeout, and returns it. It
// writes the timeout itself when the deadline passes, so a caller never hangs.
func (b *Bus) Await(ctx context.Context, streamID, threadID, correlationID string) (AgentMessage, error) {
	if !b.ready() {
		return AgentMessage{}, errNoBus
	}
	changed, stop := b.Local.Store.Watch("stream", streamID)
	defer stop()
	recheck := time.NewTicker(boardRecheck)
	defer recheck.Stop()
	for {
		t, err := b.Thread(streamID, threadID)
		if err != nil {
			return AgentMessage{}, err
		}
		if t == nil {
			return AgentMessage{}, fmt.Errorf("%w: there is no conversation %s", ErrThreadRule, threadID)
		}
		at := findItem(t.Questions, correlationID)
		if at < 0 {
			return b.outcome(streamID, threadID, correlationID)
		}
		var due <-chan time.Time
		stopTimer := func() bool { return true }
		if deadline := t.Questions[at].DeadlineAt; deadline != "" {
			when, err := clock.Parse(deadline)
			if err != nil {
				return AgentMessage{}, err
			}
			left := time.Until(when)
			if left <= 0 {
				if err := b.Expire(ctx, streamID, clock.Format(clock.Real{}.Now())); err != nil {
					return AgentMessage{}, err
				}
				continue
			}
			timer := time.NewTimer(left)
			due, stopTimer = timer.C, timer.Stop
		}
		select {
		case <-ctx.Done():
			err = ctx.Err()
		case <-changed:
		case <-recheck.C:
		case <-due:
		}
		stopTimer()
		if err != nil {
			return AgentMessage{}, err
		}
	}
}

// outcome finds the message that ended a question, the newest first.
func (b *Bus) outcome(streamID, threadID, correlationID string) (AgentMessage, error) {
	for before := int64(0); ; {
		chunk, err := b.Local.Store.ListStreamTail(streamID, 0, before, "", tailChunk)
		if err != nil {
			return AgentMessage{}, err
		}
		for _, item := range chunk {
			before = item.Seq
			msg, ok := b.open(item)
			if ok && msg.Kind != KindQuestion && msg.answers(threadID, correlationID) && msg.Provenance != nil && msg.Provenance.AuthorKind != model.AuthorUnverified {
				return msg, nil
			}
		}
		if len(chunk) < tailChunk {
			return AgentMessage{}, fmt.Errorf("%w: question %s was never asked, or its answer is no longer stored", ErrThreadRule, correlationID)
		}
	}
}
