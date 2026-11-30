package events

import (
	"log/slog"

	"github.com/melmut-42/ft_transcendence/backend/shared/eventqueue"
	"github.com/melmut-42/ft_transcendence/backend/shared/rabbitmq"
	"github.com/melmut-42/ft_transcendence/backend/shared/socketregistry"
)

const (
	defaultPrefetch = 64
	defaultSeenSize = 8192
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
// sockets of this instance: the shared event queue consumer (one exclusive
// queue per instance, acknowledge after delivery, redelivery once, reject to
// the dead-letter exchange, reconnect with backoff), bound for every event type
// (#, because the exchange carries only room-socket traffic) and decoding with
// Project. Nothing is replayed: after a reconnect the room.state of the next
// connect is authoritative, as the socket contract says. An event for a user
// with no socket here is acknowledged and dropped: another instance, or nobody,
// holds that user's sockets.
type Consumer = eventqueue.Consumer

// New returns a consumer. Run starts it.
func New(opts Options) *Consumer {
	if opts.Prefetch <= 0 {
		opts.Prefetch = defaultPrefetch
	}
	if opts.SeenSize <= 0 {
		opts.SeenSize = defaultSeenSize
	}

	return eventqueue.New(eventqueue.Options{
		Broker:             opts.Broker,
		Exchange:           opts.Exchange,
		RoutingKeys:        []string{"#"},
		DeadLetterExchange: opts.DeadLetterExchange,
		Logger:             opts.Logger,
		Name:               "room_event",
		Prefetch:           opts.Prefetch,
		SeenSize:           opts.SeenSize,
		Decode: func(body []byte) (eventqueue.Event, error) {
			delivery, err := Project(body)
			if err != nil {
				return eventqueue.Event{}, err
			}

			return eventqueue.Event{ID: delivery.EventID, Type: delivery.Type, Deliver: func() {
				if delivery.Close != nil {
					opts.Sockets.CloseUserIn(delivery.Scope, delivery.UserID,
						socketregistry.Closure{Code: delivery.Close.Code, Reason: delivery.Close.Reason})

					return
				}
				opts.Sockets.SendToUserIn(delivery.Scope, delivery.UserID, delivery.Frame)
			}}, nil
		},
	})
}
