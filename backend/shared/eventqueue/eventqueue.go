// Package eventqueue consumes a topic exchange with one queue per service instance
// and hands each message to a decoder, with the delivery rules every consumer of the
// stack needs and none should write again.
//
// Each connection declares its own queue (unnamed, exclusive, auto-delete), binds it
// to the exchange with the keys the caller names, and consumes with manual
// acknowledgements. The queue dies with the connection and nothing is replayed.
// A message is acknowledged only after it was delivered, or when its event id was
// already delivered (the most recent ids are remembered, so a redelivery is
// delivered once); a message that cannot be decoded is rejected without requeue, so
// it goes to the dead-letter exchange when the topology has one, and the next
// messages are processed. The consumer reconnects with backoff (1 s to 30 s) and
// never stops its service: a broker that is down, or an exchange that does not exist
// yet, is logged and retried.
package eventqueue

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

// Event is one decoded message.
type Event struct {
	// ID is the identity a redelivery is recognised by.
	ID string
	// Type is only for the log.
	Type string
	// Deliver hands the event to this instance's sockets. It runs once per ID.
	Deliver func()
}

// Decoder turns a message body into an Event. An error means the message can never
// be delivered: it is rejected without requeue.
type Decoder func(body []byte) (Event, error)

// Options configures a Consumer.
type Options struct {
	Broker rabbitmq.Config
	// Exchange is the topic exchange to bind to.
	Exchange string
	// RoutingKeys are the keys the queue is bound with; "#" takes every type.
	RoutingKeys []string
	// DeadLetterExchange receives the messages the decoder rejects. The topology
	// owns it; when it does not exist the broker drops the rejected message.
	DeadLetterExchange string
	Decode             Decoder
	Logger             *slog.Logger
	// Name prefixes the log messages: Name+"_consumer_started", "_consumer_disconnected",
	// "_rejected" and "_duplicate".
	Name string
	// Prefetch bounds unacknowledged messages; zero means 32.
	Prefetch int
	// SeenSize is how many recent event ids are remembered; zero means 4096.
	SeenSize int
}

// Consumer runs one queue of one exchange.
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
	if opts.Name == "" {
		opts.Name = "event"
	}

	return &Consumer{opts: opts, seen: newSeenSet(opts.SeenSize)}
}

// Connected reports whether the consumer holds a bound queue right now.
func (c *Consumer) Connected() bool { return c.connected.Load() }

// Run consumes until ctx ends, reconnecting with backoff after a lost connection.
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
		c.opts.Logger.WarnContext(ctx, c.opts.Name+"_consumer_disconnected", "error", err, "retry_in", delay.String())
		if !sleep(ctx, delay) {
			return
		}
		delay = min(delay*2, maxReconnectDelay)
	}
}

// session runs one connection until it is lost. consumed reports whether the queue
// was bound and consuming, which resets the reconnect backoff.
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
	for _, key := range c.opts.RoutingKeys {
		// A missing exchange closes the channel with NOT_FOUND here; the reconnect
		// loop retries, so the service recovers once the topology exists.
		if err := channel.QueueBind(queue.Name, key, c.opts.Exchange, false, nil); err != nil {
			return false, errors.New("bind queue to " + c.opts.Exchange)
		}
	}
	deliveries, err := channel.ConsumeWithContext(ctx, queue.Name, "", false, true, false, false, nil)
	if err != nil {
		return false, errors.New("consume queue")
	}

	c.connected.Store(true)
	c.opts.Logger.InfoContext(ctx, c.opts.Name+"_consumer_started", "exchange", c.opts.Exchange)
	for delivery := range deliveries {
		c.settle(ctx, delivery)
	}

	return true, amqp.ErrClosed
}

// settle handles one message: acknowledge after delivery or when already delivered,
// reject without requeue when it cannot be decoded.
func (c *Consumer) settle(ctx context.Context, delivery amqp.Delivery) {
	event, err := c.opts.Decode(delivery.Body)
	if err != nil {
		// The body is not logged: it holds usernames or the state of a room.
		c.opts.Logger.ErrorContext(ctx, c.opts.Name+"_rejected", "routing_key", delivery.RoutingKey, "error", err)
		_ = delivery.Nack(false, false)

		return
	}
	if c.seen.has(event.ID) {
		c.opts.Logger.DebugContext(ctx, c.opts.Name+"_duplicate", "event_type", event.Type, "event_id", event.ID)
		_ = delivery.Ack(false)

		return
	}
	event.Deliver()
	c.seen.add(event.ID)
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
