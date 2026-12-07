package integration

import (
	"context"
	"encoding/json"
	"log/slog"
	"os"
	"testing"
	"time"

	"game-session/outboxrelay"
	"game-session/postgres"
	"game-session/publisher"

	amqp "github.com/rabbitmq/amqp091-go"

	pgx "github.com/jackc/pgx/v5"
)

// openStore skips if GS_DB is not set.
func openStore(t *testing.T) *postgres.Store {
	t.Helper()
	dsn := os.Getenv("GS_DB")
	if dsn == "" {
		t.Skip("GS_DB not set")
	}
	s, err := postgres.Open(dsn)
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	if err := s.ResetForTests(); err != nil {
		t.Fatalf("reset: %v", err)
	}
	return s
}

// openPgx returns a raw pgx connection for test setup (inserting outbox rows directly).
func openPgx(t *testing.T) *pgx.Conn {
	t.Helper()
	dsn := os.Getenv("GS_DB")
	conn, err := pgx.Connect(context.Background(), dsn)
	if err != nil {
		t.Fatalf("pgx connect: %v", err)
	}
	t.Cleanup(func() { conn.Close(context.Background()) })
	return conn
}

// dialRabbitMQ skips if GS_RABBITMQ is not set.
func dialRabbitMQ(t *testing.T) *amqp.Connection {
	t.Helper()
	url := os.Getenv("GS_RABBITMQ")
	if url == "" {
		t.Skip("GS_RABBITMQ not set")
	}
	conn, err := amqp.Dial(url)
	if err != nil {
		t.Fatalf("dial rabbitmq: %v", err)
	}
	t.Cleanup(func() { conn.Close() })
	return conn
}

// insertOutboxEvent inserts a broadcast event directly for test setup.
func insertOutboxEvent(t *testing.T, conn *pgx.Conn, eventType string, payload []byte) string {
	t.Helper()
	var eventID string
	err := conn.QueryRow(context.Background(),
		`INSERT INTO outbox_events (room_id, event_type, outbox_content, room_version)
		 VALUES (0, $1, $2, 0) RETURNING event_id`,
		eventType, payload,
	).Scan(&eventID)
	if err != nil {
		t.Fatalf("insert outbox event: %v", err)
	}
	return eventID
}

// insertRecipientOutboxEvent inserts a recipient event directly for test setup.
func insertRecipientOutboxEvent(t *testing.T, conn *pgx.Conn, eventType string, recipientUserID int64, sequence int64, payload []byte) string {
	t.Helper()
	var eventID string
	err := conn.QueryRow(context.Background(),
		`INSERT INTO outbox_events (room_id, event_type, outbox_content, room_version, recipient_user_id, event_sequence)
		 VALUES (0, $1, $2, 0, $3, $4) RETURNING event_id`,
		eventType, payload, recipientUserID, sequence,
	).Scan(&eventID)
	if err != nil {
		t.Fatalf("insert recipient outbox event: %v", err)
	}
	return eventID
}

// setupBrokerTopology declares the exchanges and queues the relay tests need.
// A fresh test broker has no topology; this mirrors the subset of definitions.json
// that our tests consume from.
func setupBrokerTopology(t *testing.T, conn *amqp.Connection) {
	t.Helper()
	ch, err := conn.Channel()
	if err != nil {
		t.Fatalf("setup topology channel: %v", err)
	}
	defer ch.Close()
	if err := ch.ExchangeDeclare("game.events", "topic", true, false, false, false, nil); err != nil {
		t.Fatalf("declare game.events: %v", err)
	}
	if _, err := ch.QueueDeclare("stats.game-events", true, false, false, false, nil); err != nil {
		t.Fatalf("declare stats.game-events: %v", err)
	}
	for _, key := range []string{"match.finalized", "player.penalized", "game.cancelled"} {
		if err := ch.QueueBind("stats.game-events", key, "game.events", false, nil); err != nil {
			t.Fatalf("bind stats.game-events %s: %v", key, err)
		}
	}
	if err := ch.ExchangeDeclare("room.events", "topic", true, false, false, false, nil); err != nil {
		t.Fatalf("declare room.events: %v", err)
	}
}

// consumeOne reads one message from the given queue with a short deadline.
func consumeOne(t *testing.T, conn *amqp.Connection, queue string) amqp.Delivery {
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

// TestOutboxRelayPublishesMatchFinalized verifies the full relay path:
// outbox row (published_at IS NULL) → relay picks it up →
// published to game.events with routing key match.finalized → arrives in stats.game-events →
// marked published_at in DB (not re-delivered).
func TestOutboxRelayPublishesMatchFinalized(t *testing.T) {
	s := openStore(t)
	pgConn := openPgx(t)
	amqpConn := dialRabbitMQ(t)
	setupBrokerTopology(t, amqpConn)
	rabbitURL := os.Getenv("GS_RABBITMQ")

	payload := []byte(`{"game_id":42,"room_id":1,"winner":"RED","loser":"BLUE","end_reason":"ALL_TEAM_CARDS_REVEALED","score":{"red":8,"blue":4},"players":[]}`)
	eventID := insertOutboxEvent(t, pgConn, "match.finalized", payload)

	gamePub := publisher.New(rabbitURL, "game.events")
	defer gamePub.Close()
	roomPub := publisher.New(rabbitURL, "room.events")
	defer roomPub.Close()
	relay := outboxrelay.New(s, gamePub, roomPub, slog.New(slog.NewTextHandler(os.Stderr, nil)))

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	go relay.Run(ctx)

	msg := consumeOne(t, amqpConn, "stats.game-events")
	if msg.RoutingKey != "match.finalized" {
		t.Fatalf("want routing key match.finalized, got %q", msg.RoutingKey)
	}
	var envelope struct {
		EventID    string          `json:"event_id"`
		EventType  string          `json:"event_type"`
		OccurredAt string          `json:"occurred_at"`
		Payload    json.RawMessage `json:"payload"`
	}
	if err := json.Unmarshal(msg.Body, &envelope); err != nil || envelope.EventID != eventID ||
		envelope.EventType != "match.finalized" || envelope.OccurredAt == "" || len(envelope.Payload) == 0 {
		t.Fatalf("body %s is not the event envelope of %s", msg.Body, eventID)
	}
	if _, err := time.Parse(time.RFC3339Nano, envelope.OccurredAt); err != nil {
		t.Fatalf("occurred_at %q: %v", envelope.OccurredAt, err)
	}

	// Give relay a moment to call MarkPublished, then verify no re-delivery.
	time.Sleep(200 * time.Millisecond)
	pending, err := s.PendingBroadcastEvents(10)
	if err != nil {
		t.Fatalf("pending: %v", err)
	}
	for _, ev := range pending {
		if ev.EventID == eventID {
			t.Fatal("event still marked pending after relay published it")
		}
	}
}

// TestOutboxRelayRecoverAfterRestart verifies that an event inserted before the relay
// starts is published when the relay comes up — simulating a process restart after a crash
// that left the event unpublished.
func TestOutboxRelayRecoverAfterRestart(t *testing.T) {
	s := openStore(t)
	pgConn := openPgx(t)
	amqpConn := dialRabbitMQ(t)
	setupBrokerTopology(t, amqpConn)
	rabbitURL := os.Getenv("GS_RABBITMQ")

	// Insert event BEFORE relay starts.
	payload := []byte(`{"game_id":99,"room_id":2,"winner":"BLUE","loser":"RED","end_reason":"ALL_TEAM_CARDS_REVEALED","score":{"red":3,"blue":8},"players":[]}`)
	insertOutboxEvent(t, pgConn, "match.finalized", payload)

	// Start relay — it must recover the pre-existing event.
	gamePub := publisher.New(rabbitURL, "game.events")
	defer gamePub.Close()
	roomPub := publisher.New(rabbitURL, "room.events")
	defer roomPub.Close()
	relay := outboxrelay.New(s, gamePub, roomPub, slog.New(slog.NewTextHandler(os.Stderr, nil)))

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	go relay.Run(ctx)

	msg := consumeOne(t, amqpConn, "stats.game-events")
	if msg.RoutingKey != "match.finalized" {
		t.Fatalf("want match.finalized, got %q", msg.RoutingKey)
	}
}

// TestOutboxRelayPlayerPenalized verifies the player.penalized routing key.
func TestOutboxRelayPlayerPenalized(t *testing.T) {
	s := openStore(t)
	pgConn := openPgx(t)
	amqpConn := dialRabbitMQ(t)
	setupBrokerTopology(t, amqpConn)
	rabbitURL := os.Getenv("GS_RABBITMQ")

	payload := []byte(`{"user_id":43,"room_id":1,"game_id":7,"role":"SPYMASTER","reason":"EXITED","points":30}`)
	insertOutboxEvent(t, pgConn, "player.penalized", payload)

	gamePub := publisher.New(rabbitURL, "game.events")
	defer gamePub.Close()
	roomPub := publisher.New(rabbitURL, "room.events")
	defer roomPub.Close()
	relay := outboxrelay.New(s, gamePub, roomPub, slog.New(slog.NewTextHandler(os.Stderr, nil)))

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	go relay.Run(ctx)

	msg := consumeOne(t, amqpConn, "stats.game-events")
	if msg.RoutingKey != "player.penalized" {
		t.Fatalf("want player.penalized, got %q", msg.RoutingKey)
	}
}

// TestOutboxRelayRecipientEvent verifies that recipient events (recipient_user_id IS NOT NULL)
// are published to room.events and not to game.events.
func TestOutboxRelayRecipientEvent(t *testing.T) {
	s := openStore(t)
	pgConn := openPgx(t)
	amqpConn := dialRabbitMQ(t)
	setupBrokerTopology(t, amqpConn)
	rabbitURL := os.Getenv("GS_RABBITMQ")

	payload := []byte(`{"room_id":1,"game_id":7,"cards":[]}`)
	eventID := insertRecipientOutboxEvent(t, pgConn, "room.player.left", 42, 1, payload)

	gamePub := publisher.New(rabbitURL, "game.events")
	defer gamePub.Close()
	roomPub := publisher.New(rabbitURL, "room.events")
	defer roomPub.Close()
	relay := outboxrelay.New(s, gamePub, roomPub, slog.New(slog.NewTextHandler(os.Stderr, nil)))

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	go relay.Run(ctx)

	// Consume from room.events by declaring a temporary queue bound to room.events.
	ch, err := amqpConn.Channel()
	if err != nil {
		t.Fatalf("channel: %v", err)
	}
	defer ch.Close()
	q, err := ch.QueueDeclare("", false, true, true, false, nil)
	if err != nil {
		t.Fatalf("queue declare: %v", err)
	}
	if err := ch.QueueBind(q.Name, "room.player.left", "room.events", false, nil); err != nil {
		t.Fatalf("queue bind: %v", err)
	}
	msgs, err := ch.Consume(q.Name, "", true, false, false, false, nil)
	if err != nil {
		t.Fatalf("consume: %v", err)
	}
	select {
	case msg := <-msgs:
		if msg.RoutingKey != "room.player.left" {
			t.Fatalf("want room.player.left, got %q", msg.RoutingKey)
		}
		// The Game Gateway addresses and orders the frame from these fields.
		var envelope struct {
			EventID         string          `json:"event_id"`
			EventType       string          `json:"event_type"`
			EventSequence   int64           `json:"event_sequence"`
			RecipientUserID int64           `json:"recipient_user_id"`
			Payload         json.RawMessage `json:"payload"`
		}
		if err := json.Unmarshal(msg.Body, &envelope); err != nil || envelope.EventID != eventID ||
			envelope.EventType != "room.player.left" || envelope.EventSequence != 1 ||
			envelope.RecipientUserID != 42 || len(envelope.Payload) == 0 {
			t.Fatalf("body %s is not the recipient envelope of %s", msg.Body, eventID)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for recipient event on room.events")
	}
}
