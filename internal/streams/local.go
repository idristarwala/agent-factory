package streams

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"sync"
	"time"

	"github.com/idristarwala/agent-factory/internal/model"
	"github.com/idristarwala/agent-factory/internal/store"
)

// Local is the default SQLite/PostgreSQL Durable Streams backend.
type Local struct {
	Store *store.Store
	mu    *sync.Mutex
	subs  map[string][]chan struct{}
}

func NewLocal(st *store.Store) *Local {
	return &Local{Store: st, mu: &sync.Mutex{}, subs: map[string][]chan struct{}{}}
}

// For returns a view whose store is scoped to ctx. Subscriber maps stay shared
// and are keyed by tenant and stream id.
func (l *Local) For(ctx context.Context) *Local {
	if l == nil {
		return nil
	}
	clone := *l
	if l.Store != nil {
		clone.Store = l.Store.For(ctx)
	}
	if clone.mu == nil {
		clone.mu = &sync.Mutex{}
	}
	if clone.subs == nil {
		clone.subs = map[string][]chan struct{}{}
	}
	return &clone
}

func (l *Local) subKey(id string) string {
	tenant := ""
	if l != nil && l.Store != nil {
		tenant = l.Store.CurrentTenant()
	}
	return tenant + "\x1f" + id
}

func (l *Local) Create(_ context.Context, id, contentType string, closed bool, body []byte) (model.DurableStream, bool, error) {
	if contentType == "" {
		contentType = DefaultContentType
	}
	rec, created, err := l.Store.CreateStream(id, contentType, "", closed, body)
	if rec == nil {
		return model.DurableStream{}, created, err
	}
	if created || len(body) > 0 || closed {
		l.notify(id)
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

func (l *Local) Head(_ context.Context, id string) (model.DurableStream, error) {
	rec, err := l.Store.GetStream(id)
	if err != nil {
		return model.DurableStream{}, err
	}
	if rec == nil {
		return model.DurableStream{}, fmt.Errorf("stream not found")
	}
	return *rec, nil
}

func (l *Local) Append(_ context.Context, id string, body []byte, opts model.StreamAppend) (model.StreamAppendResult, error) {
	if _, err := l.Ensure(context.Background(), id, DefaultContentType); err != nil {
		return model.StreamAppendResult{}, err
	}
	result, err := l.Store.AppendStream(id, body, opts)
	if err == nil && !result.Duplicate {
		l.notify(id)
	}
	return result, err
}

func (l *Local) Read(_ context.Context, id, offset string, limit int) (ReadResult, error) {
	stream, err := l.Head(context.Background(), id)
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

func (l *Local) Wait(ctx context.Context, id, offset string, timeout time.Duration) (ReadResult, error) {
	deadline := time.Now().Add(timeout)
	for {
		got, err := l.Read(ctx, id, offset, 1000)
		if err != nil {
			return ReadResult{}, err
		}
		if len(got.Messages) > 0 || got.Closed {
			return got, nil
		}
		remain := time.Until(deadline)
		if remain <= 0 {
			got.UpToDate = true
			return got, nil
		}
		ch, cancel := l.Subscribe(id)
		var peer <-chan store.NotifyPayload
		var peerCancel func()
		if l.Store != nil {
			peer, peerCancel = l.Store.SubscribeNotify("stream")
		}
		timer := time.NewTimer(remain)
		var poll *time.Ticker
		var pollC <-chan time.Time
		if l.Store == nil || l.Store.Dialect() != store.Postgres {
			poll = time.NewTicker(150 * time.Millisecond)
			pollC = poll.C
		}
		select {
		case <-ctx.Done():
			cancel()
			if peerCancel != nil {
				peerCancel()
			}
			timer.Stop()
			if poll != nil {
				poll.Stop()
			}
			return ReadResult{}, ctx.Err()
		case <-ch:
			cancel()
			if peerCancel != nil {
				peerCancel()
			}
			timer.Stop()
			if poll != nil {
				poll.Stop()
			}
		case payload := <-peer:
			cancel()
			if peerCancel != nil {
				peerCancel()
			}
			timer.Stop()
			if poll != nil {
				poll.Stop()
			}
			if payload.ID != "" && payload.ID != id {
				continue
			}
			if l.Store != nil && payload.Tenant != l.Store.CurrentTenant() {
				continue
			}
		case <-pollC:
			cancel()
			if peerCancel != nil {
				peerCancel()
			}
			timer.Stop()
			if poll != nil {
				poll.Stop()
			}
		case <-timer.C:
			cancel()
			if peerCancel != nil {
				peerCancel()
			}
			if poll != nil {
				poll.Stop()
			}
			got.UpToDate = true
			return got, nil
		}
	}
}

func (l *Local) CloseStream(_ context.Context, id string) error {
	if err := l.Store.CloseStream(id, ""); err != nil {
		return err
	}
	l.notify(id)
	return nil
}

func (l *Local) Subscribe(id string) (<-chan struct{}, func()) {
	ch := make(chan struct{}, 1)
	l.mu.Lock()
	key := l.subKey(id)
	l.subs[key] = append(l.subs[key], ch)
	l.mu.Unlock()
	stop := make(chan struct{})
	if l.Store != nil {
		peer, peerCancel := l.Store.SubscribeNotify("stream")
		go func() {
			defer peerCancel()
			for {
				select {
				case <-stop:
					return
				case payload, ok := <-peer:
					if !ok {
						return
					}
					if payload.ID != "" && payload.ID != id {
						continue
					}
					if l.Store != nil && payload.Tenant != l.Store.CurrentTenant() {
						continue
					}
					select {
					case ch <- struct{}{}:
					default:
					}
				}
			}
		}()
	}
	cancel := func() {
		close(stop)
		l.mu.Lock()
		defer l.mu.Unlock()
		key := l.subKey(id)
		cur := l.subs[key]
		out := cur[:0]
		for _, item := range cur {
			if item != ch {
				out = append(out, item)
			}
		}
		if len(out) == 0 {
			delete(l.subs, key)
		} else {
			l.subs[key] = out
		}
	}
	return ch, cancel
}

func (l *Local) notify(id string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	for _, ch := range l.subs[l.subKey(id)] {
		select {
		case ch <- struct{}{}:
		default:
		}
	}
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
