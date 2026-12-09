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
	top := &topology{url: url, exchange: "user.events.t" + suffix, deadExchange: "user.events.dlx.t" + suffix,
		deadQueue: "user.events.dead-letter.t" + suffix}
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

// overrides points a gateway at this topology.
func (top *topology) overrides() map[string]string {
	return map[string]string{
		"RABBITMQ_URL":                     top.url,
		"USER_EVENTS_EXCHANGE":             top.exchange,
		"USER_EVENTS_DEAD_LETTER_EXCHANGE": top.deadExchange,
	}
}

// startEvents runs the harness gateway's consumer and waits until it is bound.
func startEvents(t *testing.T, h *harness) {
	t.Helper()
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
	waitUntil(t, "the consumer to bind its queue", h.gateway.Events.Connected)
}

func waitUntil(t *testing.T, what string, condition func() bool) {
	t.Helper()
	deadline := time.Now().Add(15 * time.Second)
	for !condition() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
		time.Sleep(25 * time.Millisecond)
	}
}

// publish sends one event as User Service's relay would and waits for the
// broker to take it. It reports whether the exchange routed it to a queue.
func (top *topology) publish(t *testing.T, eventType string, body string) bool {
	t.Helper()
	ch := openChannel(t, top.url)
	returned := ch.NotifyReturn(make(chan amqp.Return, 1))
	confirms := ch.NotifyPublish(make(chan amqp.Confirmation, 1))
	if err := ch.Confirm(false); err != nil {
		t.Fatal(err)
	}
	err := ch.PublishWithContext(context.Background(), top.exchange, eventType, true, false,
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
	select {
	case <-returned:
		return false
	case <-time.After(100 * time.Millisecond):
		return true
	}
}

func event(eventID, eventType, payload string) string {
	return fmt.Sprintf(`{"event_id":%q,"event_type":%q,"occurred_at":"2026-09-10T08:42:00Z","payload":%s}`, eventID, eventType, payload)
}

// ready opens a socket and reads its notifications.ready.
func ready(t *testing.T, h *harness, cookie string) *websocket.Conn {
	t.Helper()
	conn := mustDial(t, h.public.URL, cookie)
	if got := readFrame(t, conn); got.Type != "notifications.ready" {
		t.Fatalf("first frame = %s, want notifications.ready", got.Type)
	}

	return conn
}

const (
	removed4245 = `{"user_low":42,"user_high":43}`
	requestJSON = `{"request":{"request_id":702,"from_user":{"user_id":43,"username":"extra_red","avatar_url":"/a/43.svg"},` +
		`"to_user":{"user_id":42,"username":"player_one","avatar_url":"/a/42.svg"},"status":"PENDING","created_at":"2026-09-10T08:41:00Z"}}`
)

// TestUserEventsReachEverySocketOfEachRecipient
//
// Expected output: user 42 (two tabs) and user 43 (one tab) each receive the
// friend request exactly as the contract shows it, including the acting user's
// other tab. A profile update naming only user 43 reaches user 43 and never
// user 42, and the recipient list is not in the frame.
func TestUserEventsReachEverySocketOfEachRecipient(t *testing.T) {
	top := newTopology(t)
	h := newHarness(t, top.overrides())
	startEvents(t, h)
	tabA, tabB, other := ready(t, h, "valid-a"), ready(t, h, "valid-b"), ready(t, h, "valid-c")

	if !top.publish(t, "friend.request.received", event("evt-1", "friend.request.received", requestJSON)) {
		t.Fatal("the exchange did not route friend.request.received to the gateway's queue")
	}
	want := `{"type":"friend.request.received","event_id":"evt-1","sent_at":"2026-09-10T08:42:00Z","payload":` + requestJSON + `}`
	for name, conn := range map[string]*websocket.Conn{"tab A": tabA, "tab B": tabB, "user 43": other} {
		if got := readRaw(t, conn); got != want {
			t.Fatalf("%s got\n%s\nwant\n%s", name, got, want)
		}
	}

	top.publish(t, "user.profile.updated", event("evt-2", "user.profile.updated",
		`{"user_id":43,"username":"extra_red2","avatar_url":"/a/43.svg","recipient_user_ids":[43]}`))
	top.publish(t, "friend.removed", event("evt-3", "friend.removed", removed4245))
	if got := readRaw(t, other); !strings.Contains(got, `"event_id":"evt-2"`) || strings.Contains(got, "recipient") {
		t.Fatalf("user 43 got %s, want evt-2 without the recipient list", got)
	}
	for name, conn := range map[string]*websocket.Conn{"tab A": tabA, "tab B": tabB} {
		if got := readFrame(t, conn); got.Type != "friend.removed" {
			t.Fatalf("%s got %s next, want friend.removed (evt-2 was not for user 42)", name, got.Type)
		}
	}
}

// TestRedeliveredEventIsDeliveredOnce
//
// Expected output: the same event_id published twice reaches the socket once;
// the next event is delivered normally.
func TestRedeliveredEventIsDeliveredOnce(t *testing.T) {
	top := newTopology(t)
	h := newHarness(t, top.overrides())
	startEvents(t, h)
	conn := ready(t, h, "valid-a")

	top.publish(t, "friend.removed", event("evt-dup", "friend.removed", removed4245))
	top.publish(t, "friend.removed", event("evt-dup", "friend.removed", removed4245))
	top.publish(t, "friend.removed", event("evt-next", "friend.removed", removed4245))

	if got := readRaw(t, conn); !strings.Contains(got, `"event_id":"evt-dup"`) {
		t.Fatalf("first frame = %s", got)
	}
	if got := readRaw(t, conn); !strings.Contains(got, `"event_id":"evt-next"`) {
		t.Fatalf("second frame = %s, want evt-next (the duplicate must not be delivered)", got)
	}
}

// TestMalformedEventsAreDeadLetteredAndLaterEventsStillFlow
//
// Expected output: a body that is not an event reaches the dead-letter queue
// untouched, an event with a bad shape does too, and the valid event published
// after them is delivered to the socket.
func TestMalformedEventsAreDeadLetteredAndLaterEventsStillFlow(t *testing.T) {
	top := newTopology(t)
	h := newHarness(t, top.overrides())
	startEvents(t, h)
	conn := ready(t, h, "valid-a")

	top.publish(t, "friend.removed", `not json at all`)
	top.publish(t, "friend.removed", event("evt-bad", "friend.removed", `{"user_low":5,"user_high":2}`))
	top.publish(t, "friend.removed", event("evt-good", "friend.removed", removed4245))

	if got := readRaw(t, conn); !strings.Contains(got, `"event_id":"evt-good"`) {
		t.Fatalf("socket got %s, want evt-good after two poison events", got)
	}
	dead := map[string]bool{}
	waitUntil(t, "both poison events in the dead-letter queue", func() bool {
		for {
			msg, ok, err := top.channel.Get(top.deadQueue, true)
			if err != nil || !ok {
				break
			}
			dead[string(msg.Body)] = true
		}

		return len(dead) == 2
	})
	if !dead["not json at all"] {
		t.Fatalf("dead letters = %v, want the non-JSON body among them", dead)
	}
}

// TestEveryGatewayInstanceGetsEveryEvent
//
// Expected output: two gateway instances on one exchange each deliver the same
// event to their own socket of user 42, because every instance has its own
// queue.
func TestEveryGatewayInstanceGetsEveryEvent(t *testing.T) {
	top := newTopology(t)
	first, second := newHarness(t, top.overrides()), newHarness(t, top.overrides())
	startEvents(t, first)
	startEvents(t, second)
	onFirst, onSecond := ready(t, first, "valid-a"), ready(t, second, "valid-a")

	top.publish(t, "friend.removed", event("evt-fanout", "friend.removed", removed4245))
	for name, conn := range map[string]*websocket.Conn{"first instance": onFirst, "second instance": onSecond} {
		if got := readRaw(t, conn); !strings.Contains(got, `"event_id":"evt-fanout"`) {
			t.Fatalf("%s got %s", name, got)
		}
	}
}

// TestOnlyTheFourContractTypesAreRouted
//
// Expected output: the four types reach the gateway's queue; friend.restored,
// user.blocked, user.unblocked and friend.request.sent have no binding, so the
// exchange reports them unroutable and nothing reaches any socket.
func TestOnlyTheFourContractTypesAreRouted(t *testing.T) {
	top := newTopology(t)
	h := newHarness(t, top.overrides())
	startEvents(t, h)
	conn := ready(t, h, "valid-a")

	for _, unbound := range []string{"friend.restored", "user.blocked", "user.unblocked", "friend.request.sent", "friend.request.accepted"} {
		if top.publish(t, unbound, event("evt-"+unbound, unbound, `{"user_low":42,"user_high":43}`)) {
			t.Fatalf("%s was routed to the gateway's queue", unbound)
		}
	}
	top.publish(t, "friend.removed", event("evt-marker", "friend.removed", removed4245))
	if got := readRaw(t, conn); !strings.Contains(got, `"event_id":"evt-marker"`) {
		t.Fatalf("socket got %s, want only the marker", got)
	}
}

// TestConsumerReconnectsAfterTheBrokerRestarts
//
// Expected output: after the broker restarts, the consumer binds a new queue
// by itself, with nobody restarting the gateway, and an event published then
// reaches the socket, which stayed open the whole time.
func TestConsumerReconnectsAfterTheBrokerRestarts(t *testing.T) {
	container := os.Getenv("RABBITMQ_TEST_CONTAINER")
	if container == "" {
		t.Skip("set RABBITMQ_TEST_CONTAINER to restart the broker")
	}
	top := newTopology(t)
	h := newHarness(t, top.overrides())
	startEvents(t, h)
	conn := ready(t, h, "valid-a")

	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	if out, err := exec.CommandContext(ctx, "docker", "restart", container).CombinedOutput(); err != nil {
		t.Fatalf("docker restart: %v: %s", err, out)
	}
	waitUntil(t, "the broker to accept connections again", func() bool {
		channel, err := tryChannel(top.url)
		if err != nil {
			return false
		}
		_ = channel.Close()

		return true
	})
	// readRaw and readFrame leave a 5 s read deadline on the connection; with a slow broker
	// restart it would expire before this reader starts and end it with an i/o timeout, long
	// before any event could arrive. This reader waits as long as the test does.
	_ = conn.SetReadDeadline(time.Time{})
	// A read that times out corrupts a websocket connection, so one goroutine
	// owns the reads and the loop below only publishes and waits.
	received := make(chan string, 16)
	readErr := make(chan error, 1)
	go func() {
		for {
			_, data, err := conn.ReadMessage()
			if err != nil {
				readErr <- err
				return
			}
			received <- string(data)
		}
	}()
	// The consumer retries with a backoff that reaches 30 s, and a slow restart can leave it
	// in its longest sleep when the broker is back: wait longer than that.
	deadline := time.After(75 * time.Second)
	// What the failure message needs: whether the exchange routed the events at all, and whether
	// the consumer held a bound queue when they were published.
	published, routedCount, connectedCount := 0, 0, 0
	for sent := 0; ; sent++ {
		// Events published before the new queue is bound are unroutable and
		// dropped, which is why the loop publishes again.
		connected := h.gateway.Events.Connected()
		routed := top.publish(t, "friend.removed", event(fmt.Sprintf("evt-after-%d", sent), "friend.removed", removed4245))
		published++
		if routed {
			routedCount++
		}
		if connected {
			connectedCount++
		}
		select {
		case data := <-received:
			if !strings.Contains(data, `"type":"friend.removed"`) {
				t.Fatalf("socket got %s", data)
			}

			return
		case err := <-readErr:
			t.Fatalf("the test's own socket ended before any event reached it: %v (%d published, %d routed, "+
				"%d while the consumer was connected, %d sockets left in the registry)", err, published, routedCount,
				connectedCount, h.gateway.Registry.Len())
		case <-time.After(500 * time.Millisecond):
		case <-deadline:
			t.Fatalf("no event reached the socket within 75s of the broker restart: %d published, %d routed by the exchange, "+
				"%d published while the consumer was connected, %d sockets in the registry", published, routedCount,
				connectedCount, h.gateway.Registry.Len())
		}
	}
}

func tryChannel(url string) (*amqp.Channel, error) {
	conn, err := amqp.Dial(url)
	if err != nil {
		return nil, err
	}
	channel, err := conn.Channel()
	if err != nil {
		_ = conn.Close()
		return nil, err
	}

	return channel, nil
}
