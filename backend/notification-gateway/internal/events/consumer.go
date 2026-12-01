package events

import (
	"log/slog"

	"github.com/melmut-42/ft_transcendence/backend/shared/eventqueue"
	"github.com/melmut-42/ft_transcendence/backend/shared/rabbitmq"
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
// this instance: the shared event queue consumer (one exclusive queue per
// instance, acknowledge after delivery, redelivery once, reject to the
// dead-letter exchange, reconnect with backoff), bound with the exact routing
// keys of RoutingKeys and decoding with Project. Every instance needs every
// event, because any instance may hold a recipient's sockets; nothing is
// replayed, which is the socket contract: clients read the REST lists again
// after every notifications.ready.
type Consumer = eventqueue.Consumer

// New returns a consumer. Run starts it.
func New(opts Options) *Consumer {
	return eventqueue.New(eventqueue.Options{
		Broker:             opts.Broker,
		Exchange:           opts.Exchange,
		RoutingKeys:        RoutingKeys,
		DeadLetterExchange: opts.DeadLetterExchange,
		Logger:             opts.Logger,
		Name:               "user_event",
		Prefetch:           opts.Prefetch,
		SeenSize:           opts.SeenSize,
		Decode: func(body []byte) (eventqueue.Event, error) {
			delivery, err := Project(body)
			if err != nil {
				return eventqueue.Event{}, err
			}

			return eventqueue.Event{ID: delivery.EventID, Type: delivery.Type, Deliver: func() {
				for _, frame := range delivery.Frames {
					opts.Sender.SendToUser(frame.UserID, frame.Message)
				}
			}}, nil
		},
	})
}
