package integration_test

import (
	"bufio"
	"context"
	"errors"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	amqp "github.com/rabbitmq/amqp091-go"
)

// account is one row of deploy/rabbitmq/accounts.tsv.
type account struct{ user, configure, write, read string }

// accountOf reads the account of user from the file the broker is configured
// from, so the test and the deployment cannot disagree.
func accountOf(t *testing.T, user string) account {
	t.Helper()
	file, err := os.Open(filepath.Join("..", "..", "..", "..", "deploy", "rabbitmq", "accounts.tsv"))
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	scanner := bufio.NewScanner(file)
	for scanner.Scan() {
		line := scanner.Text()
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		if fields := strings.Split(line, "\t"); len(fields) == 4 && fields[0] == user {
			return account{fields[0], fields[1], fields[2], fields[3]}
		}
	}
	t.Fatalf("no account %q in accounts.tsv", user)

	return account{}
}

// createAccount creates the account on the throwaway broker, the way the
// deployment does (the password on standard input), and removes it afterwards.
// It returns the broker URL that logs in as the account.
func createAccount(t *testing.T, container, adminURL string, a account) string {
	t.Helper()
	const password = "least-privilege-test-password"
	// rabbitmqctl starts an Erlang VM and, on a loaded host, now and then does not return:
	// each attempt is bounded and a hung one is tried again.
	run := func(stdin string, args ...string) {
		t.Helper()
		var out []byte
		var err error
		for attempt := 1; attempt <= 3; attempt++ {
			ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
			cmd := exec.CommandContext(ctx, "docker", append([]string{"exec", "-i", container, "rabbitmqctl", "-q"}, args...)...)
			cmd.Stdin = strings.NewReader(stdin)
			out, err = cmd.CombinedOutput()
			cancel()
			if err == nil {
				return
			}
		}
		t.Fatalf("rabbitmqctl %s: %v: %s", args[0], err, out)
	}
	run("", "delete_user", a.user) // a leftover of an earlier run; the error is not interesting
	run(password+"\n", "add_user", a.user)
	t.Cleanup(func() { run("", "delete_user", a.user) })
	run("", "set_permissions", "-p", "/", a.user, a.configure, a.write, a.read)

	u, err := url.Parse(adminURL)
	if err != nil {
		t.Fatal(err)
	}
	u.User = url.UserPassword(a.user, password)

	return u.String()
}

// refused reports whether an operation was refused with ACCESS_REFUSED (403).
// RabbitMQ answers by closing the channel, so the operation runs on its own one.
func refused(t *testing.T, accountURL string, operate func(ch *amqp.Channel) error) bool {
	t.Helper()
	conn, err := amqp.Dial(accountURL)
	if err != nil {
		t.Fatalf("the account cannot log in: %v", err)
	}
	defer conn.Close()
	ch, err := conn.Channel()
	if err != nil {
		t.Fatal(err)
	}
	closed := ch.NotifyClose(make(chan *amqp.Error, 1))
	err = operate(ch)
	if err == nil {
		// Publishing and binding with no confirm are answered asynchronously.
		select {
		case amqpErr := <-closed:
			return amqpErr != nil && amqpErr.Code == amqp.AccessRefused
		case <-time.After(1 * time.Second):
			return false
		}
	}
	var amqpErr *amqp.Error
	return errors.As(err, &amqpErr) && amqpErr.Code == amqp.AccessRefused
}

// TestConsumerWorksWithItsLeastPrivilegeAccount
//
// Expected output: with the account of accounts.tsv and nothing more, the
// gateway's consumer binds its queue, delivers a room event to the member's
// socket and dead-letters a bad one; the same account is refused when it
// publishes to room.events or game.events, declares a queue of its own name,
// deletes the exchange, reads the dead-letter queue, or binds from game.events.
func TestConsumerWorksWithItsLeastPrivilegeAccount(t *testing.T) {
	container := os.Getenv("RABBITMQ_TEST_CONTAINER")
	adminURL := os.Getenv("RABBITMQ_TEST_URL")
	if container == "" || adminURL == "" {
		t.Skip("set RABBITMQ_TEST_URL and RABBITMQ_TEST_CONTAINER to create a broker account")
	}
	acc := accountOf(t, "game-gateway")
	accountURL := createAccount(t, container, adminURL, acc)

	// The real names: the account's patterns name them.
	admin := openChannel(t, adminURL)
	for _, ex := range []struct{ name, kind string }{{"room.events", "topic"}, {"room.events.dlx", "fanout"}, {"game.events", "topic"}} {
		if err := admin.ExchangeDeclare(ex.name, ex.kind, true, false, false, false, nil); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := admin.QueueDeclare("room.events.dead-letter", true, false, false, false, nil); err != nil {
		t.Fatal(err)
	}
	if err := admin.QueueBind("room.events.dead-letter", "", "room.events.dlx", false, nil); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		ch := openChannel(t, adminURL)
		_ = ch.ExchangeDelete("room.events", false, false)
		_ = ch.ExchangeDelete("room.events.dlx", false, false)
		_ = ch.ExchangeDelete("game.events", false, false)
		_, _ = ch.QueueDelete("room.events.dead-letter", false, false, false)
	})
	publisher := &topology{url: adminURL, exchange: "room.events", deadExchange: "room.events.dlx", deadQueue: "room.events.dead-letter", channel: admin}
	// The gateway, logged in as the account, on the default names.
	consumer := &topology{url: accountURL, exchange: "room.events", deadExchange: "room.events.dlx"}
	h := consumer.harness(t)
	conn := mustDial(t, h.public.URL, roomOpen, "valid-a")

	publisher.publish(t, "room.state", roomEvent("00000000-0000-4000-8000-0000000000aa", "room.state", roomOpen, 1, 42, `{"room":{}}`))
	if got := readRaw(t, conn); got != frameOf("room.state", roomOpen, 1, `{"room":{}}`) {
		t.Fatalf("socket got %s", got)
	}
	publisher.publish(t, "room.state", `not json at all`)
	waitFor(t, func() bool {
		msg, ok, err := admin.Get("room.events.dead-letter", true)
		return err == nil && ok && string(msg.Body) == "not json at all"
	}, "the bad event in the dead-letter queue")

	for name, operate := range map[string]func(ch *amqp.Channel) error{
		"publish to room.events": func(ch *amqp.Channel) error {
			return ch.PublishWithContext(context.Background(), "room.events", "room.state", false, false, amqp.Publishing{Body: []byte(`{}`)})
		},
		"publish to game.events": func(ch *amqp.Channel) error {
			return ch.PublishWithContext(context.Background(), "game.events", "match.finalized", false, false, amqp.Publishing{Body: []byte(`{}`)})
		},
		"declare a queue with a name of its own": func(ch *amqp.Channel) error {
			_, err := ch.QueueDeclare("game-gateway-private", true, false, false, false, nil)
			return err
		},
		"delete room.events": func(ch *amqp.Channel) error { return ch.ExchangeDelete("room.events", false, false) },
		"declare an exchange": func(ch *amqp.Channel) error {
			return ch.ExchangeDeclare("own.exchange", "topic", true, false, false, false, nil)
		},
		"consume the dead-letter queue": func(ch *amqp.Channel) error {
			_, err := ch.Consume("room.events.dead-letter", "", true, false, false, false, nil)
			return err
		},
		"bind its queue from game.events": func(ch *amqp.Channel) error {
			q, err := ch.QueueDeclare("", false, true, true, false, nil)
			if err != nil {
				return err
			}
			return ch.QueueBind(q.Name, "match.finalized", "game.events", false, nil)
		},
	} {
		if !refused(t, accountURL, operate) {
			t.Errorf("the account was allowed to %s", name)
		}
	}
}
