package publisher

import (
	"context"
	"fmt"
	"time"

	amqp "github.com/rabbitmq/amqp091-go"

	"github.com/melmut-42/ft_transcendence/backend/user-service/internal/service"
)

const exchange = "user.events"

// Publisher sends OutboxMessages to the user.events topic exchange with
// publisher confirms. A single Publisher is not safe for concurrent use; the
// outbox relay uses one goroutine.
type Publisher struct {
	url  string
	conn *amqp.Connection
	ch   *amqp.Channel
}

func New(url string) *Publisher {
	return &Publisher{url: url}
}

func (p *Publisher) connect() error {
	conn, err := amqp.Dial(p.url)
	if err != nil {
		return fmt.Errorf("dial: %w", err)
	}
	ch, err := conn.Channel()
	if err != nil {
		conn.Close()
		return fmt.Errorf("channel: %w", err)
	}
	if err := ch.Confirm(false); err != nil {
		ch.Close()
		conn.Close()
		return fmt.Errorf("confirm mode: %w", err)
	}
	p.conn = conn
	p.ch = ch
	return nil
}

func (p *Publisher) ensureConnected() error {
	if p.conn != nil && !p.conn.IsClosed() {
		return nil
	}
	p.close()
	return p.connect()
}

func (p *Publisher) close() {
	if p.ch != nil {
		p.ch.Close()
		p.ch = nil
	}
	if p.conn != nil {
		p.conn.Close()
		p.conn = nil
	}
}

// Close releases the connection. Safe to call multiple times.
func (p *Publisher) Close() {
	p.close()
}

// Publish sends message to user.events using message.EventType as the routing
// key and message.Body() as the envelope. Returns nil only after the broker
// confirms receipt.
func (p *Publisher) Publish(ctx context.Context, message service.OutboxMessage) error {
	body, err := message.Body()
	if err != nil {
		return err
	}
	if err := p.ensureConnected(); err != nil {
		return err
	}
	confirm, err := p.ch.PublishWithDeferredConfirmWithContext(ctx, exchange, message.EventType, true, false, amqp.Publishing{
		DeliveryMode: amqp.Persistent,
		ContentType:  "application/json",
		Timestamp:    time.Now().UTC(),
		Body:         body,
	})
	if err != nil {
		p.close()
		return fmt.Errorf("publish: %w", err)
	}
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-confirm.Done():
		if !confirm.Acked() {
			p.close()
			return fmt.Errorf("broker nacked message with routing key %q", message.EventType)
		}
		return nil
	}
}
