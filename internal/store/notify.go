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
	Kind   string
	ID     string
	Tenant string
}

type notifyHub struct {
	mu   sync.Mutex
	subs map[string][]chan NotifyPayload
	// watch holds the waiters for one thing. Each has room for one signal, so a
	// busy neighbour cannot crowd it out.
	watch map[string]map[chan struct{}]bool
}

func newNotifyHub() *notifyHub {
	return &notifyHub{subs: map[string][]chan NotifyPayload{}, watch: map[string]map[chan struct{}]bool{}}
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
		found := false
		for _, item := range cur {
			if item != ch {
				out = append(out, item)
			} else {
				found = true
			}
		}
		if found {
			close(ch)
		}
		if len(out) == 0 {
			delete(h.subs, kind)
		} else {
			h.subs[kind] = out
		}
	}
	return ch, cancel
}

func watchKey(tenant, kind, id string) string { return tenant + "\x1f" + kind + "\x1f" + id }

func signal(waiters map[chan struct{}]bool) {
	for ch := range waiters {
		select {
		case ch <- struct{}{}:
		default:
		}
	}
}

// wakeAll signals every waiter, for when wakeups may have been missed.
func (h *notifyHub) wakeAll() {
	h.mu.Lock()
	defer h.mu.Unlock()
	for _, waiters := range h.watch {
		signal(waiters)
	}
}

func (h *notifyHub) publish(payload NotifyPayload) {
	h.mu.Lock()
	defer h.mu.Unlock()
	signal(h.watch[watchKey(payload.Tenant, payload.Kind, payload.ID)])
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
	payload := NotifyPayload{Kind: strings.TrimSpace(kind), ID: strings.TrimSpace(id), Tenant: s.currentTenantID()}
	if s.hub != nil {
		s.hub.publish(payload)
	}
	if s.dialect != Postgres || s.db == nil {
		return
	}
	body := payload.Tenant + "\x1f" + payload.Kind + ":" + payload.ID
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
	inner, cancel := s.hub.subscribe(kind)
	out := make(chan NotifyPayload, 8)
	tenant := s.currentTenantID()
	go func() {
		defer close(out)
		for payload := range inner {
			if payload.Tenant != tenant {
				continue
			}
			select {
			case out <- payload:
			default:
			}
		}
	}()
	return out, cancel
}

// Watch signals when something of this tenant changes, here or on a peer node. A
// signal says to read again. Several changes can share one.
func (s *Store) Watch(kind, id string) (<-chan struct{}, func()) {
	ch := make(chan struct{}, 1)
	if s == nil || s.hub == nil {
		return ch, func() {}
	}
	key := watchKey(s.currentTenantID(), kind, id)
	s.hub.mu.Lock()
	defer s.hub.mu.Unlock()
	if s.hub.watch[key] == nil {
		s.hub.watch[key] = map[chan struct{}]bool{}
	}
	s.hub.watch[key][ch] = true
	return ch, func() {
		s.hub.mu.Lock()
		defer s.hub.mu.Unlock()
		delete(s.hub.watch[key], ch)
		if len(s.hub.watch[key]) == 0 {
			delete(s.hub.watch, key)
		}
	}
}

// Watchers counts the open watches of one thing.
func (s *Store) Watchers(kind, id string) int {
	s.hub.mu.Lock()
	defer s.hub.mu.Unlock()
	return len(s.hub.watch[watchKey(s.currentTenantID(), kind, id)])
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
	if s.hub != nil {
		// Changes made while nobody listened sent their signal to no one.
		s.hub.wakeAll()
	}
	for {
		notification, err := conn.WaitForNotification(ctx)
		if err != nil {
			return err
		}
		if notification == nil {
			continue
		}
		tenant, rest, hasTenant := strings.Cut(notification.Payload, "\x1f")
		if !hasTenant {
			rest = notification.Payload
			tenant = ""
		}
		kind, id, ok := strings.Cut(rest, ":")
		if !ok {
			kind = rest
		}
		if s.hub != nil {
			s.hub.publish(NotifyPayload{Kind: kind, ID: id, Tenant: tenant})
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
