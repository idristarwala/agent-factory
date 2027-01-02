package streams

import (
	"context"
	"database/sql"
	"fmt"
	"time"

	"github.com/idristarwala/agent-factory/internal/model"
	"github.com/idristarwala/agent-factory/internal/obs"
	"github.com/idristarwala/agent-factory/internal/store"
)

// boardRecheck is how often a watcher looks again without a signal. A signal
// arrives at once. This only covers another process on the same SQLite file and a
// lost PostgreSQL connection.
const boardRecheck = 2 * time.Second

// Post appends one post to the board of a case, which is the posts on the case
// stream. queue runs in the same transaction. with may add what a board post does not show. A post with a known ID changes
// nothing, and the one on the board comes back with duplicate set.
func (b *Bus) Post(ctx context.Context, post model.CaseBoardMessage, domainID, key string, queue func(tx *sql.Tx) error, with func(*AgentMessage)) (saved model.CaseBoardMessage, duplicate bool, err error) {
	if !b.ready() {
		return saved, false, errNoBus
	}
	streamID := CaseStreamID(post.CaseID)
	msg := AgentMessage{
		ID: post.ID, Kind: post.Kind, Key: key, CaseID: post.CaseID, DomainID: domainID,
		AuthorID: post.AuthorID, AuthorRole: post.AuthorRole, Mentions: post.Mentions, EvidenceRefs: post.EvidenceRefs,
		Body: post.Body, TokenUsage: &post.TokenUsage, CreatedAt: post.CreatedAt, Trace: obs.Traceparent(ctx),
		Provenance: post.Provenance, ThreadID: post.ThreadID, CorrelationID: post.CorrelationID, DeadlineAt: post.DeadlineAt,
	}
	if with != nil {
		with(&msg)
	}
	// The append below holds the database, so the key has to be at hand before it.
	if _, err := b.Local.Store.StreamSigningKey(); err != nil {
		return saved, false, err
	}
	var stored model.StreamMessage
	err = b.inThread(ctx, streamID, &msg, func(tail *int64) (err error) {
		stored, duplicate, err = b.Local.Store.AppendBoardPost(streamID, store.BoardPost{
			MessageID: post.ID, At: post.CreatedAt, With: queue, Tail: tail, DeadlineAt: msg.DeadlineAt,
			Body: func(boardSeq int) ([]byte, error) { msg.BoardSeq = boardSeq; return b.seal(streamID, &msg) },
		})
		return err
	})
	if err != nil {
		return saved, false, err
	}
	if !duplicate {
		b.mirror(ctx, streamID, []byte(stored.Body), post.CreatedAt)
	}
	saved, err = b.boardMessage(post.CaseID, stored)
	return saved, duplicate, err
}

// Board returns the posts of a case numbered above after, in order.
func (b *Bus) Board(caseID string, after int) ([]model.CaseBoardMessage, error) {
	if !b.ready() {
		return nil, errNoBus
	}
	stored, err := b.Local.Store.ListBoardPosts(CaseStreamID(caseID), after)
	if err != nil {
		return nil, err
	}
	out := make([]model.CaseBoardMessage, 0, len(stored))
	for _, item := range stored {
		msg, err := b.boardMessage(caseID, item)
		if err != nil {
			return nil, err
		}
		out = append(out, msg)
	}
	return out, nil
}

// FindPost returns the post with an ID, or nil.
func (b *Bus) FindPost(caseID, id string) (*model.CaseBoardMessage, error) {
	if !b.ready() {
		return nil, errNoBus
	}
	stored, err := b.Local.Store.FindStreamMessage(CaseStreamID(caseID), id)
	if err != nil || stored == nil {
		return nil, err
	}
	msg, err := b.boardMessage(caseID, *stored)
	return &msg, err
}

func (b *Bus) boardMessage(caseID string, item model.StreamMessage) (model.CaseBoardMessage, error) {
	msg, ok := b.open(item)
	if !ok {
		return model.CaseBoardMessage{}, fmt.Errorf("message %d of case %s is not a board post", item.Seq, caseID)
	}
	out := model.CaseBoardMessage{
		ID: msg.ID, CaseID: caseID, Seq: msg.BoardSeq, AuthorID: msg.AuthorID, AuthorRole: msg.AuthorRole, Kind: msg.Kind, Body: msg.Body,
		Mentions: append([]string{}, msg.Mentions...), EvidenceRefs: append([]string{}, msg.EvidenceRefs...), CreatedAt: msg.CreatedAt,
		Provenance: msg.Provenance, ThreadID: msg.ThreadID, CorrelationID: msg.CorrelationID, DeadlineAt: msg.DeadlineAt,
	}
	if msg.TokenUsage != nil {
		out.TokenUsage = *msg.TokenUsage
	}
	return out, nil
}

// WatchBoard sends each post made after the call, once and in order, until ctx
// ends. Then it closes the channel. A slow reader holds up nobody else.
func (b *Bus) WatchBoard(ctx context.Context, caseID string) (<-chan model.CaseBoardMessage, error) {
	if !b.ready() {
		return nil, errNoBus
	}
	streamID := CaseStreamID(caseID)
	// Watch first, so a post made while the last number is read still signals.
	changed, stop := b.Local.Store.Watch("stream", streamID)
	seen, err := b.Local.Store.LastBoardSeq(streamID)
	if err != nil {
		stop()
		return nil, err
	}
	out := make(chan model.CaseBoardMessage)
	go func() {
		defer close(out)
		defer stop()
		recheck := time.NewTicker(boardRecheck)
		defer recheck.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-changed:
			case <-recheck.C:
			}
			posts, err := b.Board(caseID, seen)
			if err != nil {
				continue // The next signal or recheck reads them.
			}
			for _, post := range posts {
				select {
				case <-ctx.Done():
					return
				case out <- post:
					seen = post.Seq
				}
			}
		}
	}()
	return out, nil
}
