package publisher

import (
	"context"
	"fmt"
	"time"

	amqp "github.com/rabbitmq/amqp091-go"
)

// Publisher sends messages to a topic exchange with publisher confirms.
// A single Publisher is not safe for concurrent use; the outbox relay uses one goroutine.
type Publisher struct {
	url      string
	exchange string
	conn     *amqp.Connection
	ch       *amqp.Channel
}

func New(url, exchange string) *Publisher {
	return &Publisher{url: url, exchange: exchange}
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

// Publish sends a message to game.events with the given routing key and waits for a broker confirm.
// Returns an error if the broker nacks or the context is cancelled before a confirm arrives.
func (p *Publisher) Publish(ctx context.Context, routingKey string, body []byte) error {
	if err := p.ensureConnected(); err != nil {
		return err
	}
	confirm, err := p.ch.PublishWithDeferredConfirmWithContext(ctx, p.exchange, routingKey, true, false, amqp.Publishing{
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
			return fmt.Errorf("broker nacked message with routing key %q", routingKey)
		}
		return nil
	}
}
