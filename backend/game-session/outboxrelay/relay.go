package outboxrelay

import (
	"context"
	"encoding/json"
	"fmt"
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
	EventID     string
	EventType   string
	OccurredAt  time.Time
	RoomID      int64
	RoomVersion int64
	Payload     []byte
}

// RecipientEvent is a pending outbox event addressed to a specific user (sent to room.events).
type RecipientEvent struct {
	EventID         string
	EventType       string
	OccurredAt      time.Time
	RoomID          int64
	RoomVersion     int64
	RecipientUserID int64
	Sequence        int64
	Payload         []byte
}

// envelope is the message body consumers read. It is one outbox row:
//
//	{"event_id", "event_type", "occurred_at", "room_id", "room_version",
//	 "event_sequence", "recipient_user_id", "payload"}
//
// event_sequence and recipient_user_id are present only on room.events, where
// the Game Gateway needs them to address and order the room-socket frame.
// event_id is what consumers deduplicate by; payload is the event itself.
type envelope struct {
	EventID         string          `json:"event_id"`
	EventType       string          `json:"event_type"`
	OccurredAt      string          `json:"occurred_at"`
	RoomID          int64           `json:"room_id"`
	RoomVersion     int64           `json:"room_version"`
	EventSequence   int64           `json:"event_sequence,omitempty"`
	RecipientUserID int64           `json:"recipient_user_id,omitempty"`
	Payload         json.RawMessage `json:"payload"`
}

// Body returns the message body published for a broadcast event.
func (ev BroadcastEvent) Body() ([]byte, error) {
	return marshalEnvelope(envelope{
		EventID: ev.EventID, EventType: ev.EventType, OccurredAt: formatTime(ev.OccurredAt),
		RoomID: ev.RoomID, RoomVersion: ev.RoomVersion, Payload: ev.Payload,
	})
}

// Body returns the message body published for a recipient event.
func (ev RecipientEvent) Body() ([]byte, error) {
	return marshalEnvelope(envelope{
		EventID: ev.EventID, EventType: ev.EventType, OccurredAt: formatTime(ev.OccurredAt),
		RoomID: ev.RoomID, RoomVersion: ev.RoomVersion, EventSequence: ev.Sequence,
		RecipientUserID: ev.RecipientUserID, Payload: ev.Payload,
	})
}

func formatTime(t time.Time) string { return t.UTC().Format(time.RFC3339Nano) }

func marshalEnvelope(e envelope) ([]byte, error) {
	if !json.Valid(e.Payload) {
		return nil, fmt.Errorf("outbox event %s: payload is not JSON", e.EventID)
	}
	return json.Marshal(e)
}

// Store is the subset of postgres.Store the relay needs.
type Store interface {
	PendingBroadcastEvents(limit int) ([]BroadcastEvent, error)
	PendingRecipientOutboxEvents(limit int) ([]RecipientEvent, error)
	MarkPublished(eventID string) error
	RecordError(eventID string, errMsg string) error
	RecordTransientError(eventID string, errMsg string) error
}

// EventPublisher publishes a single event to the broker and waits for a confirm.
type EventPublisher interface {
	Publish(ctx context.Context, routingKey string, body []byte) error
}

// Relay polls the outbox and publishes unpublished events to the broker.
// It runs until ctx is cancelled. After a process restart, any events that were not
// marked published (crashed before MarkPublished) are automatically re-sent.
type Relay struct {
	store         Store
	gamePublisher EventPublisher
	roomPublisher EventPublisher
	log           *slog.Logger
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
	published := 0
	for _, ev := range events {
		body, err := ev.Body()
		if err != nil {
			r.log.Error("broadcast event has invalid payload; skipping", "event_id", ev.EventID, "err", err)
			if rerr := r.store.RecordError(ev.EventID, err.Error()); rerr != nil {
				r.log.Error("record error failed", "event_id", ev.EventID, "err", rerr)
			}
			continue
		}
		if err := r.gamePublisher.Publish(ctx, ev.EventType, body); err != nil {
			if rerr := r.store.RecordTransientError(ev.EventID, err.Error()); rerr != nil {
				r.log.Error("record transient error failed", "event_id", ev.EventID, "err", rerr)
			}
			return published, err
		}
		if err := r.store.MarkPublished(ev.EventID); err != nil {
			r.log.Error("mark published failed; event will be re-delivered", "event_id", ev.EventID, "err", err)
			return published, err
		}
		r.log.Info("broadcast event published", "event_id", ev.EventID, "routing_key", ev.EventType)
		published++
	}
	return published, nil
}

// flushRecipient publishes one batch of pending recipient events (room.events). Returns the number published.
func (r *Relay) flushRecipient(ctx context.Context) (int, error) {
	events, err := r.store.PendingRecipientOutboxEvents(batchSize)
	if err != nil {
		return 0, err
	}
	published := 0
	for _, ev := range events {
		body, err := ev.Body()
		if err != nil {
			r.log.Error("recipient event has invalid payload; skipping", "event_id", ev.EventID, "err", err)
			if rerr := r.store.RecordError(ev.EventID, err.Error()); rerr != nil {
				r.log.Error("record error failed", "event_id", ev.EventID, "err", rerr)
			}
			continue
		}
		if err := r.roomPublisher.Publish(ctx, ev.EventType, body); err != nil {
			if rerr := r.store.RecordTransientError(ev.EventID, err.Error()); rerr != nil {
				r.log.Error("record transient error failed", "event_id", ev.EventID, "err", rerr)
			}
			return published, err
		}
		if err := r.store.MarkPublished(ev.EventID); err != nil {
			r.log.Error("mark published failed; event will be re-delivered", "event_id", ev.EventID, "err", err)
			return published, err
		}
		r.log.Info("recipient event published", "event_id", ev.EventID, "routing_key", ev.EventType, "recipient_user_id", ev.RecipientUserID)
		published++
	}
	return published, nil
}

func min(a, b time.Duration) time.Duration {
	if a < b {
		return a
	}
	return b
}
