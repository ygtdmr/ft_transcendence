package integration_test

import (
	"context"
	"encoding/json"
	"os"
	"testing"
	"time"

	amqp "github.com/rabbitmq/amqp091-go"

	"github.com/melmut-42/ft_transcendence/backend/user-service/internal/publisher"
	userpostgres "github.com/melmut-42/ft_transcendence/backend/user-service/internal/repository/postgres"
	"github.com/melmut-42/ft_transcendence/backend/user-service/internal/service"
)

// dialTestBroker skips if USER_TEST_RABBITMQ_URL is not set.
func dialTestBroker(t *testing.T) *amqp.Connection {
	t.Helper()
	url := os.Getenv("USER_TEST_RABBITMQ_URL")
	if url == "" {
		t.Skip("USER_TEST_RABBITMQ_URL not set")
	}
	conn, err := amqp.Dial(url)
	if err != nil {
		t.Fatalf("dial rabbitmq: %v", err)
	}
	t.Cleanup(func() { conn.Close() })
	return conn
}

// bindTempQueue declares a server-named exclusive queue bound to user.events
// with the given routing key and returns its name. The exchange is declared
// idempotently so the test broker does not need a pre-existing topology.
func bindTempQueue(t *testing.T, conn *amqp.Connection, routingKey string) string {
	t.Helper()
	ch, err := conn.Channel()
	if err != nil {
		t.Fatalf("channel: %v", err)
	}
	t.Cleanup(func() { ch.Close() })
	if err := ch.ExchangeDeclare("user.events", "topic", true, false, false, false, nil); err != nil {
		t.Fatalf("declare user.events: %v", err)
	}
	q, err := ch.QueueDeclare("", false, true, true, false, nil)
	if err != nil {
		t.Fatalf("queue declare: %v", err)
	}
	if err := ch.QueueBind(q.Name, routingKey, "user.events", false, nil); err != nil {
		t.Fatalf("queue bind: %v", err)
	}
	return q.Name
}

// consumeOneFromBroker reads one message from queue with a short deadline.
func consumeOneFromBroker(t *testing.T, conn *amqp.Connection, queue string) amqp.Delivery {
	t.Helper()
	ch, err := conn.Channel()
	if err != nil {
		t.Fatalf("channel: %v", err)
	}
	defer ch.Close()
	msgs, err := ch.Consume(queue, "", true, false, false, false, nil)
	if err != nil {
		t.Fatalf("consume: %v", err)
	}
	select {
	case msg := <-msgs:
		return msg
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for message on", queue)
		panic("unreachable")
	}
}

// TestOutboxRelayPublishesToBroker is a full end-to-end check:
// event written to outbox → relay picks it up → published to user.events →
// arrives with the correct routing key and envelope → marked published in DB.
func TestOutboxRelayPublishesToBroker(t *testing.T) {
	pool := schemaPool(t)
	amqpConn := dialTestBroker(t)

	// Bind a temp queue before inserting the event so we don't miss the message.
	queue := bindTempQueue(t, amqpConn, service.EventUserProfileUpdated)

	ids := appendCommitted(t, pool,
		service.OutboxEvent{
			AggregateType: "profile",
			AggregateID:   "1",
			EventType:     service.EventUserProfileUpdated,
			Payload:       map[string]any{"user_id": 1, "username": "alice"},
		},
	)

	rabbitURL := os.Getenv("USER_TEST_RABBITMQ_URL")
	pub := publisher.New(rabbitURL)
	defer pub.Close()
	relay := service.NewOutboxRelay(userpostgres.NewOutbox(testORM(pool)), pub, service.WithRelayBackoff(noBackoff))

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	go relay.Run(ctx, 100*time.Millisecond, nil)

	msg := consumeOneFromBroker(t, amqpConn, queue)
	if msg.RoutingKey != service.EventUserProfileUpdated {
		t.Fatalf("routing key = %q, want %q", msg.RoutingKey, service.EventUserProfileUpdated)
	}

	var envelope struct {
		EventID    string          `json:"event_id"`
		EventType  string          `json:"event_type"`
		OccurredAt string          `json:"occurred_at"`
		Payload    json.RawMessage `json:"payload"`
	}
	if err := json.Unmarshal(msg.Body, &envelope); err != nil {
		t.Fatalf("unmarshal envelope: %v", err)
	}
	if envelope.EventID != ids[0] || envelope.EventType != service.EventUserProfileUpdated ||
		envelope.OccurredAt == "" || len(envelope.Payload) == 0 {
		t.Fatalf("envelope = %s, want event_id=%s event_type=%s", msg.Body, ids[0], service.EventUserProfileUpdated)
	}
	if _, err := time.Parse(time.RFC3339Nano, envelope.OccurredAt); err != nil {
		t.Fatalf("occurred_at %q: %v", envelope.OccurredAt, err)
	}

	// Wait briefly for the relay to call DeliverBatch and mark published.
	time.Sleep(200 * time.Millisecond)
	if got := count(t, pool, "SELECT count(*) FROM outbox WHERE published_at IS NOT NULL"); got != 1 {
		t.Fatalf("published rows = %d, want 1", got)
	}
}
