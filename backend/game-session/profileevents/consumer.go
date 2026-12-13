// Package profileevents consumes user.profile.updated from User Service and
// passes each change to the user's active room, so the other members see the
// new username or avatar without a reload.
//
// The broker topology owns the queue (game-session.user-events, bound to
// user.events with the key user.profile.updated, dead-lettered to
// user.events.dlx); this package never declares anything. The envelope is the
// one User Service's outbox relay publishes:
//
//	{"event_id": string, "event_type": string, "occurred_at": string, "payload": object}
//
// Delivery is at least once. Applying the same change twice sends the members
// the same current profile twice, so no deduplication is kept.
package profileevents

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"time"

	amqp "github.com/rabbitmq/amqp091-go"

	"game-session/service"

	"github.com/ygtdmr/ft_transcendence/backend/shared/rabbitmq"
)

// EventType is the only event type the queue is bound to.
const EventType = "user.profile.updated"

const (
	consumerTag     = "game-session"
	defaultPrefetch = 16
	// retryDelay holds a failed delivery before it is requeued, so an outage
	// of User Service or the database does not turn into a redelivery loop.
	retryDelay        = 5 * time.Second
	minReconnectDelay = time.Second
	maxReconnectDelay = 30 * time.Second
)

// ErrMalformed marks a message that can never be applied. It is rejected
// without requeue, so it reaches the dead-letter exchange.
var ErrMalformed = errors.New("malformed profile event")

// The fields a room member entry carries that a profile change can touch.
var knownFields = map[string]bool{"username": true, "avatar_url": true}

// Change is one decoded profile change.
type Change struct {
	EventID       string
	UserID        int64
	ChangedFields []string
}

// Apply passes one change to the user's active room.
type Apply func(change Change) error

type envelope struct {
	EventID   string          `json:"event_id"`
	EventType string          `json:"event_type"`
	Payload   json.RawMessage `json:"payload"`
}

type profilePayload struct {
	UserID        int64    `json:"user_id"`
	ChangedFields []string `json:"changed_fields"`
}

// Decode reads one message body. An event without changed_fields names both
// fields, since the member entry is rebuilt from the current profile anyway.
func Decode(body []byte) (Change, error) {
	var in envelope
	if err := json.Unmarshal(body, &in); err != nil || in.EventID == "" || len(in.Payload) == 0 {
		return Change{}, fmt.Errorf("%w: envelope", ErrMalformed)
	}
	if in.EventType != EventType {
		return Change{}, fmt.Errorf("%w: event type %q", ErrMalformed, in.EventType)
	}
	var payload profilePayload
	if err := json.Unmarshal(in.Payload, &payload); err != nil || payload.UserID <= 0 {
		return Change{}, fmt.Errorf("%w: user_id", ErrMalformed)
	}
	fields := payload.ChangedFields
	if len(fields) == 0 {
		fields = []string{"username", "avatar_url"}
	}
	seen := make(map[string]bool, len(fields))
	for _, field := range fields {
		if !knownFields[field] || seen[field] {
			return Change{}, fmt.Errorf("%w: changed_fields", ErrMalformed)
		}
		seen[field] = true
	}

	return Change{EventID: in.EventID, UserID: payload.UserID, ChangedFields: fields}, nil
}

// Outcome is what happens to one delivery.
type Outcome int

const (
	// Ack: applied, or nothing to apply.
	Ack Outcome = iota
	// Reject: can never be applied; goes to the dead-letter exchange.
	Reject
	// Retry: requeued after retryDelay.
	Retry
)

// Settle decides the outcome of one delivery. User Service being unavailable
// is retried for as long as it lasts; any other failure is retried once (a
// database that was briefly unreachable) and rejected when it repeats, so one
// event cannot hold the queue forever.
func Settle(body []byte, redelivered bool, apply Apply) (Outcome, Change, error) {
	change, err := Decode(body)
	if err != nil {
		return Reject, change, err
	}
	err = apply(change)
	switch {
	case err == nil:
		return Ack, change, nil
	case errors.Is(err, service.ErrProfileSourceUnavailable), !redelivered:
		return Retry, change, err
	default:
		return Reject, change, err
	}
}

// Runner consumes the queue with manual acknowledgements and reconnects after
// a lost connection or channel.
type Runner struct {
	broker     rabbitmq.Config
	queue      string
	apply      Apply
	logger     *slog.Logger
	retryDelay time.Duration
}

// NewRunner returns a consumer of queue on broker.
func NewRunner(broker rabbitmq.Config, queue string, apply Apply, logger *slog.Logger) *Runner {
	return &Runner{broker: broker, queue: queue, apply: apply, logger: logger, retryDelay: retryDelay}
}

// Run consumes until ctx ends. A broker that is down, or a queue that does not
// exist yet, is logged and retried with backoff (1 s to 30 s).
func (r *Runner) Run(ctx context.Context) {
	delay := minReconnectDelay
	for ctx.Err() == nil {
		consumed, err := r.session(ctx)
		if ctx.Err() != nil {
			return
		}
		if consumed {
			delay = minReconnectDelay
		}
		r.logger.WarnContext(ctx, "profile_event_consumer_disconnected", "error", err, "retry_in", delay.String())
		if !sleep(ctx, delay) {
			return
		}
		delay = min(delay*2, maxReconnectDelay)
	}
}

func (r *Runner) session(ctx context.Context) (consumed bool, err error) {
	conn, err := rabbitmq.Open(ctx, r.broker)
	if err != nil {
		return false, err
	}
	defer conn.Close()
	channel, err := conn.Channel()
	if err != nil {
		return false, err
	}
	defer channel.Close()
	if err := channel.Qos(defaultPrefetch, 0, false); err != nil {
		return false, err
	}
	deliveries, err := channel.ConsumeWithContext(ctx, r.queue, consumerTag, false, false, false, false, nil)
	if err != nil {
		return false, err
	}
	r.logger.InfoContext(ctx, "profile_event_consumer_started", "queue", r.queue)
	for delivery := range deliveries {
		r.settle(ctx, delivery)
	}

	return true, amqp.ErrClosed
}

func (r *Runner) settle(ctx context.Context, delivery amqp.Delivery) {
	// The body is not logged: it holds a username.
	outcome, change, err := Settle(delivery.Body, delivery.Redelivered, r.apply)
	switch outcome {
	case Ack:
		_ = delivery.Ack(false)
	case Reject:
		r.logger.ErrorContext(ctx, "profile_event_rejected", "event_id", change.EventID, "error", err)
		_ = delivery.Nack(false, false)
	case Retry:
		r.logger.WarnContext(ctx, "profile_event_retry", "event_id", change.EventID, "error", err)
		sleep(ctx, r.retryDelay)
		_ = delivery.Nack(false, true)
	}
}

// sleep waits d or until ctx ends, reporting whether the full wait elapsed.
func sleep(ctx context.Context, d time.Duration) bool {
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-timer.C:
		return true
	}
}
