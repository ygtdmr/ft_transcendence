package integration_test

import (
	"context"
	"crypto/rand"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/websocket"
	amqp "github.com/rabbitmq/amqp091-go"
)

// topology is one test's exchanges and the dead-letter queue behind them, so
// tests never share events.
type topology struct {
	url          string
	exchange     string
	deadExchange string
	deadQueue    string
	channel      *amqp.Channel
}

// newTopology declares a durable topic exchange, a fanout dead-letter
// exchange and a queue bound to it, on the broker of RABBITMQ_TEST_URL. The
// test is skipped when the variable is unset; everything is deleted at the end.
func newTopology(t *testing.T) *topology {
	t.Helper()
	url := os.Getenv("RABBITMQ_TEST_URL")
	if url == "" {
		t.Skip("set RABBITMQ_TEST_URL to run the RabbitMQ integration tests")
	}
	suffix := strings.ToLower(rand.Text())[:12]
	top := &topology{url: url, exchange: "room.events.t" + suffix, deadExchange: "room.events.dlx.t" + suffix,
		deadQueue: "room.events.dead-letter.t" + suffix}
	top.channel = openChannel(t, url)
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	must(top.channel.ExchangeDeclare(top.exchange, "topic", true, false, false, false, nil))
	must(top.channel.ExchangeDeclare(top.deadExchange, "fanout", true, false, false, false, nil))
	_, err := top.channel.QueueDeclare(top.deadQueue, true, false, false, false, nil)
	must(err)
	must(top.channel.QueueBind(top.deadQueue, "", top.deadExchange, false, nil))
	t.Cleanup(func() {
		ch := openChannel(t, url)
		_ = ch.ExchangeDelete(top.exchange, false, false)
		_ = ch.ExchangeDelete(top.deadExchange, false, false)
		_, _ = ch.QueueDelete(top.deadQueue, false, false, false)
	})

	return top
}

func openChannel(t *testing.T, url string) *amqp.Channel {
	t.Helper()
	conn, err := amqp.Dial(url)
	if err != nil {
		t.Fatal("connect to RABBITMQ_TEST_URL failed")
	}
	t.Cleanup(func() { _ = conn.Close() })
	ch, err := conn.Channel()
	if err != nil {
		t.Fatal(err)
	}

	return ch
}

// harness starts a gateway pointed at this topology, with its consumer bound.
func (top *topology) harness(t *testing.T) *harness {
	t.Helper()
	h := newHarnessWith(t, true, map[string]string{
		"RABBITMQ_URL":                     top.url,
		"ROOM_EVENTS_EXCHANGE":             top.exchange,
		"ROOM_EVENTS_DEAD_LETTER_EXCHANGE": top.deadExchange,
	})
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		h.gateway.Events.Run(ctx)
	}()
	t.Cleanup(func() {
		cancel()
		<-done
	})
	waitFor(t, h.gateway.Events.Connected, "the consumer to bind its queue")

	return h
}

// publish sends one room event as Game Session's relay would and waits for the
// broker to take it.
func (top *topology) publish(t *testing.T, eventType, body string) {
	t.Helper()
	ch := openChannel(t, top.url)
	confirms := ch.NotifyPublish(make(chan amqp.Confirmation, 1))
	if err := ch.Confirm(false); err != nil {
		t.Fatal(err)
	}
	err := ch.PublishWithContext(context.Background(), top.exchange, eventType, false, false,
		amqp.Publishing{ContentType: "application/json", DeliveryMode: amqp.Persistent, Body: []byte(body)})
	if err != nil {
		t.Fatal(err)
	}
	select {
	case confirmation := <-confirms:
		if !confirmation.Ack {
			t.Fatalf("broker did not confirm %s", eventType)
		}
	case <-time.After(5 * time.Second):
		t.Fatalf("no confirm for %s", eventType)
	}
}

func roomEvent(id, eventType string, room, sequence, recipient int64, payload string) string {
	return fmt.Sprintf(`{"event_id":%q,"event_type":%q,"occurred_at":"2026-09-10T08:44:01Z","room_id":%d,"room_version":%d,`+
		`"event_sequence":%d,"recipient_user_id":%d,"payload":%s}`, id, eventType, room, sequence, sequence, recipient, payload)
}

func frameOf(eventType string, room, sequence int64, payload string) string {
	return fmt.Sprintf(`{"type":%q,"event_id":"evt_%d","room_id":%d,"sent_at":"2026-09-10T08:44:01Z","payload":%s}`,
		eventType, sequence, room, payload)
}

// TestRoomEventsReachTheRecipientsSocketsOfThatRoomOnly
//
// Expected output: user 42's two tabs in room 1001 each get the room.state
// exactly as the contract frames it; user 43, who is in the same room and also
// in room 1002, gets nothing of it. An event for user 43 in room 1001 reaches
// only 43's socket for room 1001, not the one for room 1002.
func TestRoomEventsReachTheRecipientsSocketsOfThatRoomOnly(t *testing.T) {
	top := newTopology(t)
	h := top.harness(t)
	tabA, tabB := mustDial(t, h.public.URL, roomOpen, "valid-a"), mustDial(t, h.public.URL, roomOpen, "valid-b")
	other, otherElsewhere := mustDial(t, h.public.URL, roomOpen, "valid-c"), mustDial(t, h.public.URL, roomNotMine, "valid-c")

	state := `{"room":{"room_id":1001,"status":"WAITING"}}`
	top.publish(t, "room.state", roomEvent("00000000-0000-4000-8000-000000000001", "room.state", roomOpen, 1, 42, state))
	want := frameOf("room.state", roomOpen, 1, state)
	for name, conn := range map[string]*websocket.Conn{"tab A": tabA, "tab B": tabB} {
		if got := readRaw(t, conn); got != want {
			t.Fatalf("%s got\n%s\nwant\n%s", name, got, want)
		}
	}

	top.publish(t, "room.player.updated", roomEvent("00000000-0000-4000-8000-000000000002", "room.player.updated", roomOpen, 2, 43, `{"ready":true}`))
	top.publish(t, "room.player.updated", roomEvent("00000000-0000-4000-8000-000000000003", "room.player.updated", roomOpen, 3, 42, `{"ready":false}`))
	if got := readRaw(t, other); got != frameOf("room.player.updated", roomOpen, 2, `{"ready":true}`) {
		t.Fatalf("user 43 in room 1001 got %s", got)
	}
	for name, conn := range map[string]*websocket.Conn{"tab A": tabA, "tab B": tabB} {
		if got := readRaw(t, conn); got != frameOf("room.player.updated", roomOpen, 3, `{"ready":false}`) {
			t.Fatalf("%s got %s, want only the event for user 42 (user 43's event was not for it)", name, got)
		}
	}
	// user 43's socket in the other room never saw either event: the next thing
	// it receives is an event for that room.
	top.publish(t, "room.state", roomEvent("00000000-0000-4000-8000-000000000004", "room.state", roomNotMine, 1, 43, `{"room":{"room_id":1002}}`))
	if got := readRaw(t, otherElsewhere); got != frameOf("room.state", roomNotMine, 1, `{"room":{"room_id":1002}}`) {
		t.Fatalf("user 43 in room 1002 got %s, want only room 1002's event", got)
	}
}

// TestRedeliveredRoomEventIsDeliveredOnce
//
// Expected output: the same event_id published twice reaches the socket once.
func TestRedeliveredRoomEventIsDeliveredOnce(t *testing.T) {
	top := newTopology(t)
	h := top.harness(t)
	conn := mustDial(t, h.public.URL, roomOpen, "valid-a")

	top.publish(t, "game.turn.changed", roomEvent("dup", "game.turn.changed", roomOpen, 1, 42, `{"n":1}`))
	top.publish(t, "game.turn.changed", roomEvent("dup", "game.turn.changed", roomOpen, 1, 42, `{"n":1}`))
	top.publish(t, "game.turn.changed", roomEvent("next", "game.turn.changed", roomOpen, 2, 42, `{"n":2}`))

	if got := readRaw(t, conn); got != frameOf("game.turn.changed", roomOpen, 1, `{"n":1}`) {
		t.Fatalf("first frame = %s", got)
	}
	if got := readRaw(t, conn); got != frameOf("game.turn.changed", roomOpen, 2, `{"n":2}`) {
		t.Fatalf("second frame = %s, want the next event (the duplicate must not be delivered)", got)
	}
}

// TestSocketCloseClosesOnlyThatMembersSocketsOfThatRoom
//
// Expected output: a socket.close for user 43 in room 1001 closes 43's socket
// for room 1001 with 4403 KICKED_FROM_ROOM; 43's socket for room 1002 and
// user 42's tab stay open and still receive events.
func TestSocketCloseClosesOnlyThatMembersSocketsOfThatRoom(t *testing.T) {
	top := newTopology(t)
	h := top.harness(t)
	kicked := mustDial(t, h.public.URL, roomOpen, "valid-c")
	elsewhere := mustDial(t, h.public.URL, roomNotMine, "valid-c")
	bystander := mustDial(t, h.public.URL, roomOpen, "valid-a")

	top.publish(t, "socket.close", roomEvent("close-1", "socket.close", roomOpen, 1, 43, `{"code":4403,"reason":"KICKED_FROM_ROOM"}`))
	if code, reason := expectClose(t, kicked); code != 4403 || reason != "KICKED_FROM_ROOM" {
		t.Fatalf("closed with %d %q, want 4403 KICKED_FROM_ROOM", code, reason)
	}
	top.publish(t, "room.state", roomEvent("after-1", "room.state", roomNotMine, 2, 43, `{"room":{}}`))
	top.publish(t, "room.state", roomEvent("after-2", "room.state", roomOpen, 3, 42, `{"room":{}}`))
	if got := readRaw(t, elsewhere); got != frameOf("room.state", roomNotMine, 2, `{"room":{}}`) {
		t.Fatalf("user 43's socket for room 1002 got %s", got)
	}
	if got := readRaw(t, bystander); got != frameOf("room.state", roomOpen, 3, `{"room":{}}`) {
		t.Fatalf("user 42's tab got %s", got)
	}
}

// TestMalformedRoomEventsAreDeadLetteredAndLaterEventsStillFlow
//
// Expected output: a body that is not an event and a socket.close with a
// protocol code both reach the dead-letter queue untouched, and the valid
// event published after them is delivered to the socket.
func TestMalformedRoomEventsAreDeadLetteredAndLaterEventsStillFlow(t *testing.T) {
	top := newTopology(t)
	h := top.harness(t)
	conn := mustDial(t, h.public.URL, roomOpen, "valid-a")

	badClose := roomEvent("bad-close", "socket.close", roomOpen, 1, 42, `{"code":1000,"reason":"x"}`)
	top.publish(t, "room.state", `not json at all`)
	top.publish(t, "socket.close", badClose)
	top.publish(t, "room.state", roomEvent("good", "room.state", roomOpen, 2, 42, `{"room":{}}`))

	if got := readRaw(t, conn); got != frameOf("room.state", roomOpen, 2, `{"room":{}}`) {
		t.Fatalf("socket got %s, want the valid event after two poison events (and still open)", got)
	}
	dead := map[string]bool{}
	waitFor(t, func() bool {
		for {
			msg, ok, err := top.channel.Get(top.deadQueue, true)
			if err != nil || !ok {
				break
			}
			dead[string(msg.Body)] = true
		}

		return len(dead) == 2
	}, "both poison events in the dead-letter queue")
	if !dead["not json at all"] || !dead[badClose] {
		t.Fatalf("dead letters = %v", dead)
	}
}

// TestConsumerReconnectsAfterTheBrokerRestarts
//
// Expected output: after the broker restarts, the consumer binds a new queue by
// itself, and an event published then reaches the socket, which stayed open.
func TestConsumerReconnectsAfterTheBrokerRestarts(t *testing.T) {
	container := os.Getenv("RABBITMQ_TEST_CONTAINER")
	if container == "" {
		t.Skip("set RABBITMQ_TEST_CONTAINER to restart the broker")
	}
	top := newTopology(t)
	h := top.harness(t)
	conn := mustDial(t, h.public.URL, roomOpen, "valid-a")

	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	if out, err := exec.CommandContext(ctx, "docker", "restart", container).CombinedOutput(); err != nil {
		t.Fatalf("docker restart: %v: %s", err, out)
	}
	waitFor(t, func() bool {
		c, err := amqp.Dial(top.url)
		if err != nil {
			return false
		}
		_ = c.Close()

		return true
	}, "the broker to accept connections again")

	// A read that times out corrupts a websocket connection, so one goroutine
	// owns the reads and the loop below only publishes and waits.
	received := make(chan string, 16)
	go func() {
		for {
			_, data, err := conn.ReadMessage()
			if err != nil {
				return
			}
			received <- string(data)
		}
	}()
	// The consumer retries with a backoff that reaches 30 s, and a slow restart can leave it
	// in its longest sleep when the broker is back: wait longer than that.
	deadline := time.After(75 * time.Second)
	for sent := int64(1); ; sent++ {
		// Events published before the new queue is bound are unroutable and
		// dropped, which is why the loop publishes again.
		top.publish(t, "room.state", roomEvent(fmt.Sprintf("after-%d", sent), "room.state", roomOpen, sent, 42, `{"room":{}}`))
		select {
		case data := <-received:
			if !strings.Contains(data, `"type":"room.state"`) {
				t.Fatalf("socket got %s", data)
			}

			return
		case <-time.After(500 * time.Millisecond):
		case <-deadline:
			t.Fatal("no event reached the socket within 75s of the broker restart")
		}
	}
}
