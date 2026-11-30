package events

import (
	"context"
	"errors"
	"log/slog"
	"sync/atomic"
	"time"

	amqp "github.com/rabbitmq/amqp091-go"

	"github.com/melmut-42/ft_transcendence/backend/shared/rabbitmq"
	"github.com/melmut-42/ft_transcendence/backend/shared/socketregistry"
)

const (
	defaultPrefetch   = 64
	defaultSeenSize   = 8192
	minReconnectDelay = time.Second
	maxReconnectDelay = 30 * time.Second
)

// Sockets is the part of the socket registry the consumer uses.
type Sockets interface {
	SendToUserIn(scope string, userID int64, msg []byte) int
	CloseUserIn(scope string, userID int64, c socketregistry.Closure) int
}

// Options configures a Consumer.
type Options struct {
	Broker rabbitmq.Config
	// Exchange is the topic exchange Game Session's room events are published to.
	Exchange string
	// DeadLetterExchange receives events the gateway rejects. The topology
	// owns it; when it does not exist the broker drops the rejected event.
	DeadLetterExchange string
	Sockets            Sockets
	Logger             *slog.Logger
	// Prefetch bounds unacknowledged messages; zero means 64.
	Prefetch int
	// SeenSize is how many recent event ids are remembered for
	// deduplication; zero means 8192.
	SeenSize int
}

// Consumer receives Game Session's room events and delivers them to the
// sockets of this instance.
//
// Each connection declares its own queue (unnamed, exclusive, auto-delete) and
// binds it to the exchange for every event type (#): the exchange carries only
// room-socket traffic. The queue dies with the connection and nothing is
// replayed: after a reconnect the room.state of the next connect is
// authoritative, as the socket contract says. An event for a user with no
// socket here is acknowledged and dropped: another instance, or nobody, holds
// that user's sockets.
type Consumer struct {
	opts      Options
	seen      *seenSet
	connected atomic.Bool
}

// New returns a consumer. Run starts it.
func New(opts Options) *Consumer {
	if opts.Prefetch <= 0 {
		opts.Prefetch = defaultPrefetch
	}
	if opts.SeenSize <= 0 {
		opts.SeenSize = defaultSeenSize
	}
	if opts.Logger == nil {
		opts.Logger = slog.Default()
	}

	return &Consumer{opts: opts, seen: newSeenSet(opts.SeenSize)}
}

// Connected reports whether the consumer holds a bound queue right now.
func (c *Consumer) Connected() bool { return c.connected.Load() }

// Run consumes until ctx ends, reconnecting with backoff after a lost
// connection. A broker that is down or has no such exchange never stops the
// gateway: its sockets keep working and only room events are missing, which
// the log states.
func (c *Consumer) Run(ctx context.Context) {
	delay := minReconnectDelay
	for ctx.Err() == nil {
		consumed, err := c.session(ctx)
		c.connected.Store(false)
		if ctx.Err() != nil {
			return
		}
		if consumed {
			delay = minReconnectDelay
		}
		c.opts.Logger.WarnContext(ctx, "room_event_consumer_disconnected", "error", err, "retry_in", delay.String())
		if !sleep(ctx, delay) {
			return
		}
		delay = min(delay*2, maxReconnectDelay)
	}
}

func (c *Consumer) session(ctx context.Context) (consumed bool, err error) {
	conn, err := rabbitmq.Open(ctx, c.opts.Broker)
	if err != nil {
		return false, err
	}
	defer conn.Close()
	channel, err := conn.Channel()
	if err != nil {
		return false, err
	}
	defer channel.Close()
	if err := channel.Qos(c.opts.Prefetch, 0, false); err != nil {
		return false, errors.New("set prefetch")
	}

	args := amqp.Table{}
	if c.opts.DeadLetterExchange != "" {
		args["x-dead-letter-exchange"] = c.opts.DeadLetterExchange
	}
	queue, err := channel.QueueDeclare("", false, true, true, false, args)
	if err != nil {
		return false, errors.New("declare queue")
	}
	if err := channel.QueueBind(queue.Name, "#", c.opts.Exchange, false, nil); err != nil {
		return false, errors.New("bind queue to " + c.opts.Exchange)
	}
	deliveries, err := channel.ConsumeWithContext(ctx, queue.Name, "", false, true, false, false, nil)
	if err != nil {
		return false, errors.New("consume queue")
	}

	c.connected.Store(true)
	c.opts.Logger.InfoContext(ctx, "room_event_consumer_started", "exchange", c.opts.Exchange)
	for delivery := range deliveries {
		c.settle(ctx, delivery)
	}

	return true, amqp.ErrClosed
}

// settle handles one message. It acknowledges only after the event was offered
// to this instance's sockets or recognised as already delivered.
func (c *Consumer) settle(ctx context.Context, delivery amqp.Delivery) {
	event, err := Project(delivery.Body)
	if err != nil {
		// The body is not logged: it holds the room's state.
		c.opts.Logger.ErrorContext(ctx, "room_event_rejected", "routing_key", delivery.RoutingKey, "error", err)
		_ = delivery.Nack(false, false)

		return
	}
	if c.seen.has(event.EventID) {
		c.opts.Logger.DebugContext(ctx, "room_event_duplicate", "event_type", event.Type, "event_id", event.EventID)
		_ = delivery.Ack(false)

		return
	}
	if event.Close != nil {
		c.opts.Sockets.CloseUserIn(event.Scope, event.UserID, socketregistry.Closure{Code: event.Close.Code, Reason: event.Close.Reason})
	} else {
		c.opts.Sockets.SendToUserIn(event.Scope, event.UserID, event.Frame)
	}
	c.seen.add(event.EventID)
	_ = delivery.Ack(false)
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
