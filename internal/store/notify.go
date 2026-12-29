package store

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"
)

const notifyChannel = "agent_factory_wakeup"

// NotifyPayload is one cross-node wakeup.
type NotifyPayload struct {
	Kind string
	ID   string
}

type notifyHub struct {
	mu   sync.Mutex
	subs map[string][]chan NotifyPayload
}

func newNotifyHub() *notifyHub {
	return &notifyHub{subs: map[string][]chan NotifyPayload{}}
}

func (h *notifyHub) subscribe(kind string) (<-chan NotifyPayload, func()) {
	ch := make(chan NotifyPayload, 8)
	h.mu.Lock()
	h.subs[kind] = append(h.subs[kind], ch)
	h.mu.Unlock()
	cancel := func() {
		h.mu.Lock()
		defer h.mu.Unlock()
		cur := h.subs[kind]
		out := cur[:0]
		for _, item := range cur {
			if item != ch {
				out = append(out, item)
			}
		}
		if len(out) == 0 {
			delete(h.subs, kind)
		} else {
			h.subs[kind] = out
		}
	}
	return ch, cancel
}

func (h *notifyHub) publish(payload NotifyPayload) {
	h.mu.Lock()
	defer h.mu.Unlock()
	for _, kind := range []string{payload.Kind, "*"} {
		for _, ch := range h.subs[kind] {
			select {
			case ch <- payload:
			default:
			}
		}
	}
}

// Notify wakes local waiters and, on Postgres, peer nodes through LISTEN/NOTIFY.
func (s *Store) Notify(kind, id string) {
	if s == nil {
		return
	}
	payload := NotifyPayload{Kind: strings.TrimSpace(kind), ID: strings.TrimSpace(id)}
	if tenant := s.currentTenantID(); tenant != "" {
		payload.ID = tenant + ":" + payload.ID
	}
	if s.hub != nil {
		s.hub.publish(payload)
	}
	if s.dialect != Postgres || s.db == nil {
		return
	}
	body := payload.Kind + ":" + payload.ID
	_ = s.retryBusy(func() error {
		_, err := s.db.Exec(`SELECT pg_notify($1, $2)`, notifyChannel, body)
		return err
	})
}

// SubscribeNotify receives local and peer wakeups for kind, or "*" for every kind.
func (s *Store) SubscribeNotify(kind string) (<-chan NotifyPayload, func()) {
	if s == nil || s.hub == nil {
		ch := make(chan NotifyPayload)
		close(ch)
		return ch, func() {}
	}
	return s.hub.subscribe(kind)
}

func (s *Store) startListener() {
	if s == nil || s.dialect != Postgres || strings.TrimSpace(s.dsn) == "" {
		return
	}
	ctx, cancel := context.WithCancel(context.Background())
	s.listenCancel = cancel
	s.listenWG.Add(1)
	go func() {
		defer s.listenWG.Done()
		s.listenLoop(ctx)
	}()
}

func (s *Store) listenLoop(ctx context.Context) {
	backoff := 200 * time.Millisecond
	for {
		if ctx.Err() != nil {
			return
		}
		if err := s.listenOnce(ctx); err != nil && ctx.Err() == nil {
			timer := time.NewTimer(backoff)
			select {
			case <-ctx.Done():
				timer.Stop()
				return
			case <-timer.C:
			}
			if backoff < 2*time.Second {
				backoff *= 2
			}
			continue
		}
		backoff = 200 * time.Millisecond
	}
}

func (s *Store) listenOnce(ctx context.Context) error {
	conn, err := pgx.Connect(ctx, s.dsn)
	if err != nil {
		return err
	}
	defer conn.Close(context.Background())
	if _, err := conn.Exec(ctx, "LISTEN "+notifyChannel); err != nil {
		return err
	}
	for {
		notification, err := conn.WaitForNotification(ctx)
		if err != nil {
			return err
		}
		if notification == nil {
			continue
		}
		kind, id, ok := strings.Cut(notification.Payload, ":")
		if !ok {
			kind = notification.Payload
		}
		if s.hub != nil {
			s.hub.publish(NotifyPayload{Kind: kind, ID: id})
		}
	}
}

func parseNotifyPayload(raw string) (NotifyPayload, error) {
	kind, id, ok := strings.Cut(raw, ":")
	if !ok || kind == "" {
		return NotifyPayload{}, fmt.Errorf("invalid notify payload")
	}
	return NotifyPayload{Kind: kind, ID: id}, nil
}
