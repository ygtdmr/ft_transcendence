package integration_test

import (
	"bufio"
	"context"
	"errors"
	"io"
	"log/slog"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	amqp "github.com/rabbitmq/amqp091-go"

	"github.com/melmut-42/ft_transcendence/backend/shared/rabbitmq"
	"github.com/melmut-42/ft_transcendence/backend/stats-service/internal/consumer"
)

// accountRow reads the stats-service row of deploy/rabbitmq/accounts.tsv, the
// file the broker is configured from, so this test and the deployment cannot
// disagree.
func accountRow(t *testing.T) (configure, write, read string) {
	t.Helper()
	file, err := os.Open(filepath.Join("..", "..", "..", "..", "deploy", "rabbitmq", "accounts.tsv"))
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	scanner := bufio.NewScanner(file)
	for scanner.Scan() {
		if fields := strings.Split(scanner.Text(), "\t"); len(fields) == 4 && fields[0] == "stats-service" {
			return fields[1], fields[2], fields[3]
		}
	}
	t.Fatal("no stats-service account in accounts.tsv")

	return "", "", ""
}

type countingIngester struct{ calls atomic.Int64 }

func (c *countingIngester) Ingest(_ context.Context, _ []byte) (bool, error) {
	c.calls.Add(1)

	return true, nil
}

type countingPenalties struct{ calls atomic.Int64 }

func (c *countingPenalties) Ingest(_ context.Context, _ string, _ []byte) (bool, error) {
	c.calls.Add(1)

	return true, nil
}

// TestConsumerWorksWithItsLeastPrivilegeAccount
//
// Expected output: with the account of accounts.tsv and nothing more, Stats'
// real consumer loop (Qos, Consume, Ack) receives a match.finalized from
// stats.game-events; the same account is refused when it publishes, declares a
// queue or an exchange, deletes the queue, or reads another queue.
func TestConsumerWorksWithItsLeastPrivilegeAccount(t *testing.T) {
	container := os.Getenv("RABBITMQ_TEST_CONTAINER")
	adminURL := os.Getenv("STATS_TEST_RABBITMQ_URL")
	if container == "" || adminURL == "" {
		t.Skip("set STATS_TEST_RABBITMQ_URL and RABBITMQ_TEST_CONTAINER to create a broker account")
	}
	configure, write, read := accountRow(t)

	const password = "least-privilege-test-password"
	// rabbitmqctl starts an Erlang VM and, on a loaded host, now and then does not return:
	// each attempt is bounded and a hung one is tried again.
	rabbitmqctl := func(stdin string, args ...string) {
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
	rabbitmqctl("", "delete_user", "stats-service")
	rabbitmqctl(password+"\n", "add_user", "stats-service")
	t.Cleanup(func() { rabbitmqctl("", "delete_user", "stats-service") })
	rabbitmqctl("", "set_permissions", "-p", "/", "stats-service", configure, write, read)
	u, err := url.Parse(adminURL)
	if err != nil {
		t.Fatal(err)
	}
	u.User = url.UserPassword("stats-service", password)
	accountURL := u.String()

	// The topology declares the queue, as the administrator.
	adminConn, err := amqp.Dial(adminURL)
	if err != nil {
		t.Fatal("connect to STATS_TEST_RABBITMQ_URL failed")
	}
	t.Cleanup(func() { _ = adminConn.Close() })
	admin, err := adminConn.Channel()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := admin.QueueDeclare("stats.game-events", true, false, false, false, nil); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_, _ = admin.QueueDelete("stats.game-events", false, false, false)
		_, _ = admin.QueueDelete("other-queue", false, false, false)
	})
	if _, err := admin.QueueDeclare("other-queue", true, false, false, false, nil); err != nil {
		t.Fatal(err)
	}

	matches, penalties := &countingIngester{}, &countingPenalties{}
	runner := consumer.NewRunner(rabbitmq.Config{URL: accountURL, Name: "stats-service"}, "stats.game-events",
		consumer.NewHandler(matches, penalties), slog.New(slog.NewTextHandler(io.Discard, nil)))
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		runner.Run(ctx)
	}()
	t.Cleanup(func() {
		cancel()
		<-done
	})
	// Retried: the consumer may not be attached yet when the first message is published.
	deadline := time.Now().Add(15 * time.Second)
	for matches.calls.Load() == 0 {
		if time.Now().After(deadline) {
			t.Fatal("the consumer did not receive the event with its least-privilege account")
		}
		err := admin.PublishWithContext(context.Background(), "", "stats.game-events", false, false, amqp.Publishing{
			ContentType: "application/json",
			Body:        []byte(`{"event_id":"e-lp","event_type":"match.finalized","occurred_at":"2026-09-10T08:50:00Z","payload":{}}`),
		})
		if err != nil {
			t.Fatal(err)
		}
		time.Sleep(300 * time.Millisecond)
	}

	for name, operate := range map[string]func(ch *amqp.Channel) error{
		"publish to a queue": func(ch *amqp.Channel) error {
			return ch.PublishWithContext(context.Background(), "", "stats.game-events", false, false, amqp.Publishing{Body: []byte(`{}`)})
		},
		"publish to game.events": func(ch *amqp.Channel) error {
			return ch.PublishWithContext(context.Background(), "game.events", "match.finalized", false, false, amqp.Publishing{Body: []byte(`{}`)})
		},
		"declare a queue": func(ch *amqp.Channel) error {
			_, err := ch.QueueDeclare("own-queue", true, false, false, false, nil)
			return err
		},
		"declare an exchange": func(ch *amqp.Channel) error {
			return ch.ExchangeDeclare("own.exchange", "topic", true, false, false, false, nil)
		},
		"delete its queue": func(ch *amqp.Channel) error {
			_, err := ch.QueueDelete("stats.game-events", false, false, false)
			return err
		},
		"consume another queue": func(ch *amqp.Channel) error {
			_, err := ch.Consume("other-queue", "", true, false, false, false, nil)
			return err
		},
	} {
		if !accessRefused(t, accountURL, operate) {
			t.Errorf("the account was allowed to %s", name)
		}
	}
}

// accessRefused reports whether an operation was answered with ACCESS_REFUSED
// (403). RabbitMQ closes the channel, so each operation runs on its own one.
func accessRefused(t *testing.T, accountURL string, operate func(ch *amqp.Channel) error) bool {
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
		// Publishing is answered asynchronously.
		select {
		case amqpErr := <-closed:
			return amqpErr != nil && amqpErr.Code == amqp.AccessRefused
		case <-time.After(time.Second):
			return false
		}
	}
	var amqpErr *amqp.Error

	return errors.As(err, &amqpErr) && amqpErr.Code == amqp.AccessRefused
}
