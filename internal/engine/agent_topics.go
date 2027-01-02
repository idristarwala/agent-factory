package engine

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/idristarwala/agent-factory/internal/model"
	"github.com/idristarwala/agent-factory/internal/redact"
	"github.com/idristarwala/agent-factory/internal/streams"
)

const (
	// topicValidatedPatterns carries every pattern that passed its holdout.
	topicValidatedPatterns = "patterns.validated"

	compactBacklog  = 200
	compactInterval = 5 * time.Minute
)

// sharedPatternFields are what another domain may see of a pattern. Nothing that
// was measured on the holdout is among them.
var sharedPatternFields = []string{"mechanism", "slice", "measure", "onset", "support", "effect_size"}

// sharePatterns publishes the confirmed patterns of a finished investigation to
// its own domain and to the domains that subscribe to them.
func (f *Factory) sharePatterns(run model.InvestigationRun) {
	bus := f.StreamBus()
	if bus == nil || run.Status != model.InvestigationCompleted {
		return
	}
	ctx, span := f.startSharing(run)
	defer span.End()
	shared := 0
	ids := []string{streams.DomainStreamID(run.DomainID), bus.TopicStreamID(topicValidatedPatterns)}
	if d, err := f.getDomain(run.DomainID); err == nil {
		for _, topic := range d.SwarmPolicy.PublishTopics {
			if topic != topicValidatedPatterns {
				ids = append(ids, bus.TopicStreamID(topic))
			}
		}
	}
	for _, item := range run.ConfirmedPatterns {
		if item["confirmed"] != true {
			continue
		}
		payload := map[string]any{"from_domain": run.DomainID}
		for _, name := range sharedPatternFields {
			if value := item[name]; value != nil && value != "" {
				payload[name] = value
			}
		}
		payload, _ = redact.PersonalValue(redact.Value(payload)).(map[string]any)
		msg := streams.AgentMessage{
			ID: fmt.Sprint(item["id"]), Kind: streams.KindPatternShared, DomainID: run.DomainID, AuthorRole: "discovery",
			Key:  hypothesisKey(run.DomainID, payload),
			Body: fmt.Sprintf("%v in %v", payload["mechanism"], payload["slice"]), Payload: payload,
			EvidenceRefs: []string{run.ID}, CreatedAt: f.Clock.NowISO(),
		}
		for _, id := range ids {
			if _, err := bus.Publish(ctx, id, msg); err != nil {
				slog.Warn("pattern not shared", "stream", id, "investigation_id", run.ID, "err", err)
				continue
			}
			shared++
		}
	}
	if shared == 0 {
		return
	}
	if err := f.deliverSubscriptions(ctx); err != nil {
		slog.Warn("shared patterns not delivered", "err", err)
	}
}

// hypothesisKey is the same for the same pattern in a later investigation, so the
// newest result replaces the older one.
func hypothesisKey(domainID string, payload map[string]any) string {
	return domainID + ":" + HypothesisFingerprint(asMap(payload["slice"]), fmt.Sprint(payload["mechanism"]), fmt.Sprint(payload["measure"]), "")
}

// deliverSubscriptions copies new messages on the topics to the
// stream of each domain that subscribes to them. A message that arrives twice
// keeps its key, so it counts once.
func (f *Factory) deliverSubscriptions(ctx context.Context) error {
	bus := f.StreamBus()
	if bus == nil {
		return nil
	}
	domains, err := f.ListDomains()
	if err != nil {
		return err
	}
	var failed []error
	for _, d := range domains {
		for _, topic := range d.SwarmPolicy.Subscriptions {
			id := bus.TopicStreamID(topic)
			if _, err := bus.Local.Ensure(ctx, id, streams.DefaultContentType); err != nil {
				failed = append(failed, err)
				continue
			}
			failed = append(failed, bus.Drain(ctx, id, "domain:"+d.ID, streams.ReadOptions{}, func(page streams.ConsumerReadResult) error {
				return f.deliver(ctx, bus, d, page)
			}))
		}
	}
	return errors.Join(failed...)
}

func (f *Factory) deliver(ctx context.Context, bus *streams.Bus, d model.Domain, page streams.ConsumerReadResult) error {
	ctx, span := f.startDelivery(ctx, d.ID, page)
	defer span.End()
	var msgs []streams.AgentMessage
	if page.Checkpoint != nil {
		for _, entry := range page.Checkpoint.Patterns {
			from, _ := entry.Payload["from_domain"].(string)
			msgs = append(msgs, streams.AgentMessage{ID: entry.ID, Kind: entry.Kind, Key: entry.Key, DomainID: from, AuthorRole: entry.AuthorRole, EvidenceRefs: entry.EvidenceRefs, Body: entry.Body, Payload: entry.Payload, Provenance: entry.Provenance})
		}
	}
	for _, msg := range append(msgs, page.Messages...) {
		if msg.DomainID == d.ID {
			continue
		}
		// The copy says what it was copied from, and stays as tainted as that.
		if msg.Provenance != nil && msg.ID != "" {
			by := *msg.Provenance
			by.ParentMessageIDs = append(append([]string{}, by.ParentMessageIDs...), msg.ID)
			msg.Provenance = &by
		}
		// It counts as known here from now on, which is what a backtest needs.
		msg.CreatedAt = f.Clock.NowISO()
		if _, err := bus.Publish(ctx, streams.DomainStreamID(d.ID), msg); err != nil {
			return err
		}
	}
	return nil
}

// maintainStreams delivers what a subscription missed, ends questions that nobody
// answered in time, and compacts long streams,
// so a new reader starts from a recent checkpoint.
func (f *Factory) maintainStreams() error {
	ctx := f.baseContext()
	bus := f.StreamBus()
	if bus == nil {
		return nil
	}
	failed := []error{f.deliverSubscriptions(ctx), bus.ExpireDue(ctx, f.Clock.NowISO())}
	due, err := f.Store.StreamsToCompact(compactBacklog, streamCasePrefix, streamDomainPrefix, streams.TopicPrefix)
	failed = append(failed, err)
	for _, id := range due {
		_, err := bus.CompactCheckpoint(ctx, id, "")
		failed = append(failed, err)
	}
	return errors.Join(failed...)
}
