package events

import (
	"context"
	"errors"
	"log/slog"
	"sync/atomic"
	"time"

	amqp "github.com/rabbitmq/amqp091-go"

	"github.com/melmut-42/ft_transcendence/backend/shared/rabbitmq"
)

const (
	defaultPrefetch   = 32
	defaultSeenSize   = 4096
	minReconnectDelay = time.Second
	maxReconnectDelay = 30 * time.Second
)

// Sender delivers one frame to every open socket of a user on this instance
// and reports how many sockets took it.
type Sender interface {
	SendToUser(userID int64, msg []byte) int
}

// Options configures a Consumer.
type Options struct {
	Broker rabbitmq.Config
	// Exchange is the topic exchange User Service's events are published to.
	Exchange string
	// DeadLetterExchange receives events the gateway rejects. The topology
	// owns it; when it does not exist the broker drops the rejected event.
	DeadLetterExchange string
	Sender             Sender
	Logger             *slog.Logger
	// Prefetch bounds unacknowledged messages; zero means 32.
	Prefetch int
	// SeenSize is how many recent event ids are remembered for
	// deduplication; zero means 4096.
	SeenSize int
}

// Consumer receives User Service's events and delivers them to the sockets of
// this instance.
//
// Every instance needs every event, because any instance may hold a
// recipient's sockets. So each connection declares its own queue: unnamed,
// exclusive and auto-delete, bound to the exchange with the exact routing keys
// of RoutingKeys. The queue dies with the connection. Events published while
// the gateway is disconnected are not replayed, which is the socket contract:
// clients read the REST lists again after every notifications.ready.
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
// gateway: its sockets keep working and only live notifications are missing,
// which the log states.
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
		c.opts.Logger.WarnContext(ctx, "user_event_consumer_disconnected", "error", err, "retry_in", delay.String())
		if !sleep(ctx, delay) {
			return
		}
		delay = min(delay*2, maxReconnectDelay)
	}
}

// session runs one connection until it is lost. consumed reports whether the
// queue was bound and consuming, which resets the reconnect backoff.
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
	for _, key := range RoutingKeys {
		// A missing exchange closes the channel with NOT_FOUND here; the
		// reconnect loop retries, so the gateway recovers once the topology
		// exists.
		if err := channel.QueueBind(queue.Name, key, c.opts.Exchange, false, nil); err != nil {
			return false, errors.New("bind queue to " + c.opts.Exchange)
		}
	}
	deliveries, err := channel.ConsumeWithContext(ctx, queue.Name, "", false, true, false, false, nil)
	if err != nil {
		return false, errors.New("consume queue")
	}

	c.connected.Store(true)
	c.opts.Logger.InfoContext(ctx, "user_event_consumer_started", "exchange", c.opts.Exchange)
	for delivery := range deliveries {
		c.settle(ctx, delivery)
	}

	return true, amqp.ErrClosed
}

// settle handles one message. It acknowledges only after the event was
// delivered to this instance's sockets or recognised as already delivered.
func (c *Consumer) settle(ctx context.Context, delivery amqp.Delivery) {
	event, err := Project(delivery.Body)
	if err != nil {
		// The body is not logged: it carries usernames.
		c.opts.Logger.ErrorContext(ctx, "user_event_rejected", "routing_key", delivery.RoutingKey, "error", err)
		_ = delivery.Nack(false, false)

		return
	}
	if c.seen.has(event.EventID) {
		c.opts.Logger.DebugContext(ctx, "user_event_duplicate", "event_type", event.Type, "event_id", event.EventID)
		_ = delivery.Ack(false)

		return
	}
	for _, frame := range event.Frames {
		c.opts.Sender.SendToUser(frame.UserID, frame.Message)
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
