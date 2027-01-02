package engine

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"sync"
	"time"

	"github.com/idristarwala/agent-factory/internal/model"
	"github.com/idristarwala/agent-factory/internal/redact"
)

const (
	webhookTimeout      = 5 * time.Second
	webhookWorkers      = 4
	webhookQueueLimit   = 64
	webhookDrainTimeout = 10 * time.Second
)

// webhookQueue sends webhooks in the background with a fixed number of workers.
// Tenant copies of a factory share one queue.
type webhookQueue struct {
	mu      sync.Mutex
	waiting []func(context.Context)
	workers int
	closed  bool
	running sync.WaitGroup
	ctx     context.Context
	cancel  context.CancelFunc
}

func newWebhookQueue() *webhookQueue {
	ctx, cancel := context.WithCancel(context.Background())
	return &webhookQueue{ctx: ctx, cancel: cancel}
}

// add queues one delivery. It refuses when the queue is full or closed.
func (q *webhookQueue) add(send func(context.Context)) error {
	q.mu.Lock()
	defer q.mu.Unlock()
	if q.closed {
		return errors.New("the factory is shutting down")
	}
	if len(q.waiting) >= webhookQueueLimit {
		return errors.New("too many webhooks are waiting")
	}
	q.waiting = append(q.waiting, send)
	if q.workers < webhookWorkers {
		q.workers++
		q.running.Add(1)
		go q.work()
	}
	return nil
}

func (q *webhookQueue) work() {
	defer q.running.Done()
	for {
		q.mu.Lock()
		if len(q.waiting) == 0 {
			q.workers--
			q.mu.Unlock()
			return
		}
		send := q.waiting[0]
		q.waiting = q.waiting[1:]
		q.mu.Unlock()
		send(q.ctx)
	}
}

// close refuses new deliveries and waits for the queued ones. After limit it cancels what is left,
// and still waits, so no delivery touches the store after it closes.
func (q *webhookQueue) close(limit time.Duration) {
	if q == nil {
		return
	}
	q.mu.Lock()
	q.closed = true
	q.mu.Unlock()
	timer := time.AfterFunc(limit, q.cancel)
	q.running.Wait()
	timer.Stop()
	q.cancel()
}

func (f *Factory) sendPatternWebhook(target string, alert model.PatternAlert) {
	err := f.webhooks.add(func(ctx context.Context) {
		if err := f.postPatternWebhook(ctx, target, alert); err != nil {
			f.patternWebhookFailed(alert, err)
		}
	})
	if err != nil {
		f.patternWebhookFailed(alert, err)
	}
}

func (f *Factory) patternWebhookFailed(alert model.PatternAlert, err error) {
	// The HTTP client puts the whole URL in its error, and a webhook URL can hold a secret.
	var withURL *url.Error
	if errors.As(err, &withURL) {
		err = withURL.Err
	}
	f.event("pattern_alert_webhook_failed", map[string]any{"id": alert.ID, "error": err.Error()})
}

func (f *Factory) postPatternWebhook(ctx context.Context, target string, alert model.PatternAlert) error {
	body, err := json.Marshal(redact.Value(alert))
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, target, bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	policy := f.EgressPolicy()
	if err := policy.ValidateURL(req.URL); err != nil {
		return err
	}
	client := policy.Client(webhookTimeout)
	defer client.CloseIdleConnections()
	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	_ = resp.Body.Close()
	if resp.StatusCode >= 300 {
		return fmt.Errorf("webhook answered HTTP %d", resp.StatusCode)
	}
	return nil
}
