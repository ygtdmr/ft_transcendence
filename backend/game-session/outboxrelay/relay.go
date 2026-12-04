package outboxrelay

import (
	"context"
	"log/slog"
	"time"
)

const (
	batchSize    = 50
	pollInterval = 500 * time.Millisecond
	maxBackoff   = 30 * time.Second
)

// BroadcastEvent is a pending outbox event with no specific recipient (broadcast to exchange).
type BroadcastEvent struct {
	EventID   string
	EventType string
	Payload   []byte
}

// RecipientEvent is a pending outbox event addressed to a specific user (sent to room.events).
type RecipientEvent struct {
	EventID         string
	EventType       string
	RecipientUserID int64
	Sequence        int64
	Payload         []byte
}

// Store is the subset of postgres.Store the relay needs.
type Store interface {
	PendingBroadcastEvents(limit int) ([]BroadcastEvent, error)
	PendingRecipientOutboxEvents(limit int) ([]RecipientEvent, error)
	MarkPublished(eventID string) error
}

// EventPublisher publishes a single event to the broker and waits for a confirm.
type EventPublisher interface {
	Publish(ctx context.Context, routingKey string, body []byte) error
}

// Relay polls the outbox and publishes unpublished events to the broker.
// It runs until ctx is cancelled. After a process restart, any events that were not
// marked published (crashed before MarkPublished) are automatically re-sent.
type Relay struct {
	store            Store
	gamePublisher    EventPublisher
	roomPublisher    EventPublisher
	log              *slog.Logger
}

func New(store Store, gamePublisher, roomPublisher EventPublisher, log *slog.Logger) *Relay {
	return &Relay{store: store, gamePublisher: gamePublisher, roomPublisher: roomPublisher, log: log}
}

// Run polls the outbox at a fixed interval until ctx is cancelled.
func (r *Relay) Run(ctx context.Context) {
	backoff := pollInterval
	for {
		select {
		case <-ctx.Done():
			return
		case <-time.After(backoff):
		}

		nb, err := r.flushBroadcast(ctx)
		if err != nil {
			backoff = min(backoff*2, maxBackoff)
			r.log.Error("outbox relay broadcast flush failed", "err", err, "next_backoff", backoff)
			continue
		}
		nr, err := r.flushRecipient(ctx)
		if err != nil {
			backoff = min(backoff*2, maxBackoff)
			r.log.Error("outbox relay recipient flush failed", "err", err, "next_backoff", backoff)
			continue
		}
		if nb+nr > 0 {
			backoff = pollInterval
		}
	}
}

// flushBroadcast publishes one batch of pending broadcast events (game.events). Returns the number published.
func (r *Relay) flushBroadcast(ctx context.Context) (int, error) {
	events, err := r.store.PendingBroadcastEvents(batchSize)
	if err != nil {
		return 0, err
	}
	for _, ev := range events {
		if err := r.gamePublisher.Publish(ctx, ev.EventType, ev.Payload); err != nil {
			return 0, err
		}
		if err := r.store.MarkPublished(ev.EventID); err != nil {
			r.log.Error("mark published failed; event will be re-delivered", "event_id", ev.EventID, "err", err)
			return 0, err
		}
		r.log.Info("broadcast event published", "event_id", ev.EventID, "routing_key", ev.EventType)
	}
	return len(events), nil
}

// flushRecipient publishes one batch of pending recipient events (room.events). Returns the number published.
func (r *Relay) flushRecipient(ctx context.Context) (int, error) {
	events, err := r.store.PendingRecipientOutboxEvents(batchSize)
	if err != nil {
		return 0, err
	}
	for _, ev := range events {
		if err := r.roomPublisher.Publish(ctx, ev.EventType, ev.Payload); err != nil {
			return 0, err
		}
		if err := r.store.MarkPublished(ev.EventID); err != nil {
			r.log.Error("mark published failed; event will be re-delivered", "event_id", ev.EventID, "err", err)
			return 0, err
		}
		r.log.Info("recipient event published", "event_id", ev.EventID, "routing_key", ev.EventType, "recipient_user_id", ev.RecipientUserID)
	}
	return len(events), nil
}

func min(a, b time.Duration) time.Duration {
	if a < b {
		return a
	}
	return b
}
