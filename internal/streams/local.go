package streams

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/idristarwala/agent-factory/internal/model"
	"github.com/idristarwala/agent-factory/internal/store"
)

// Local is the default SQLite/PostgreSQL Durable Streams backend.
type Local struct {
	Store *store.Store
	// onSubscribe runs before each subscription, so a test can hold one back.
	onSubscribe func()
}

func NewLocal(st *store.Store) *Local {
	return &Local{Store: st}
}

// For returns a view whose store is scoped to ctx.
func (l *Local) For(ctx context.Context) *Local {
	if l == nil || l.Store == nil {
		return l
	}
	return &Local{Store: l.Store.For(ctx)}
}

func (l *Local) Create(_ context.Context, id, contentType string, closed bool, body []byte) (model.DurableStream, bool, error) {
	if contentType == "" {
		contentType = DefaultContentType
	}
	rec, created, err := l.Store.CreateStream(id, contentType, "", closed, body)
	if rec == nil {
		return model.DurableStream{}, created, err
	}
	return *rec, created, err
}

func (l *Local) Ensure(_ context.Context, id, contentType string) (model.DurableStream, error) {
	rec, _, err := l.Store.EnsureStream(id, contentType, "")
	if rec == nil {
		return model.DurableStream{}, err
	}
	return *rec, err
}

// ErrNoStream means that nothing was ever written to the stream.
var ErrNoStream = errors.New("stream not found")

func (l *Local) Head(_ context.Context, id string) (model.DurableStream, error) {
	rec, err := l.Store.GetStream(id)
	if err != nil {
		return model.DurableStream{}, err
	}
	if rec == nil {
		return model.DurableStream{}, ErrNoStream
	}
	return *rec, nil
}

func (l *Local) Append(ctx context.Context, id string, body []byte, opts model.StreamAppend) (model.StreamAppendResult, error) {
	if _, err := l.Ensure(ctx, id, DefaultContentType); err != nil {
		return model.StreamAppendResult{}, err
	}
	return l.Store.AppendStream(id, body, opts)
}

func (l *Local) Read(ctx context.Context, id, offset string, limit int) (ReadResult, error) {
	stream, err := l.Head(ctx, id)
	if err != nil {
		return ReadResult{}, err
	}
	kind, seq, err := store.ParseStreamOffset(offset)
	if err != nil {
		return ReadResult{}, err
	}
	after := seq
	if kind == "start" {
		after = 0
	}
	if kind == "now" {
		after = stream.NextSeq - 1
	}
	msgs, err := l.Store.ListStreamMessages(id, after, limit)
	if err != nil {
		return ReadResult{}, err
	}
	next := stream.TailOffset
	if len(msgs) > 0 {
		next = msgs[len(msgs)-1].Offset
	} else if kind == "now" {
		next = stream.TailOffset
	} else if offset != "" && offset != "-1" && kind == "seq" {
		next = store.FormatStreamOffset(seq)
	} else {
		next = store.FormatStreamOffset(0)
		if stream.NextSeq > 1 {
			next = stream.TailOffset
		}
	}
	upToDate := next == stream.TailOffset || (len(msgs) == 0 && (kind == "now" || after >= stream.NextSeq-1))
	if stream.NextSeq == 1 && len(msgs) == 0 {
		upToDate = true
		next = store.FormatStreamOffset(0)
	}
	body := encodeJSONMessages(msgs, stream.ContentType)
	return ReadResult{
		Stream: stream, Messages: msgs, Body: body, NextOffset: next,
		UpToDate: upToDate, Closed: stream.Closed && upToDate, Cursor: next,
	}, nil
}

// Wait returns the messages after offset, or an empty page once timeout passes.
// It subscribes before the first read, so an append between a read and the wait
// still wakes it. "now" is fixed before that, so an append during the subscribe
// counts as new.
func (l *Local) Wait(ctx context.Context, id, offset string, timeout time.Duration) (ReadResult, error) {
	timer := time.NewTimer(timeout)
	defer timer.Stop()
	offset, err := l.resolveNow(ctx, id, offset)
	if err != nil {
		return ReadResult{}, err
	}
	wake, cancel := l.Subscribe(id)
	defer cancel()
	var poll <-chan time.Time
	if l.Store == nil || l.Store.Dialect() != store.Postgres {
		ticker := time.NewTicker(150 * time.Millisecond)
		defer ticker.Stop()
		poll = ticker.C
	}
	for expired := false; ; {
		got, err := l.Read(ctx, id, offset, 1000)
		if err != nil {
			return ReadResult{}, err
		}
		if len(got.Messages) > 0 || got.Closed {
			return got, nil
		}
		if expired {
			got.UpToDate = true
			return got, nil
		}
		select {
		case <-ctx.Done():
			return ReadResult{}, ctx.Err()
		case <-wake:
		case <-poll:
		case <-timer.C:
			expired = true
		}
	}
}

// resolveNow turns "now" into the offset of the current last message. Reading
// "now" again after an append would skip the message that was appended.
func (l *Local) resolveNow(ctx context.Context, id, offset string) (string, error) {
	kind, _, err := store.ParseStreamOffset(offset)
	if err != nil || kind != "now" {
		return offset, err
	}
	stream, err := l.Head(ctx, id)
	if err != nil {
		return "", err
	}
	return store.FormatStreamOffset(stream.NextSeq - 1), nil
}

func (l *Local) CloseStream(_ context.Context, id string) error {
	return l.Store.CloseStream(id, "")
}

// Subscribe signals when the stream changes.
func (l *Local) Subscribe(id string) (<-chan struct{}, func()) {
	if l.onSubscribe != nil {
		l.onSubscribe()
	}
	return l.Store.Watch("stream", id)
}

func encodeJSONMessages(msgs []model.StreamMessage, contentType string) []byte {
	if contentType != "" && contentType != DefaultContentType && contentType != "application/json" {
		var buf bytes.Buffer
		for _, msg := range msgs {
			buf.WriteString(msg.Body)
		}
		return buf.Bytes()
	}
	items := make([]json.RawMessage, 0, len(msgs))
	for _, msg := range msgs {
		raw := json.RawMessage(msg.Body)
		if !json.Valid(raw) {
			encoded, _ := json.Marshal(msg.Body)
			raw = encoded
		}
		items = append(items, raw)
	}
	if len(items) == 0 {
		return nil
	}
	out, _ := json.Marshal(items)
	return out
}
