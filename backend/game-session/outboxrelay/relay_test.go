package outboxrelay

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"sync"
	"testing"
	"time"
)

type fakeStore struct {
	mu              sync.Mutex
	broadcast       []BroadcastEvent
	recipient       []RecipientEvent
	published       []string
	errors          []string
	transientErrors []string
}

func (f *fakeStore) PendingBroadcastEvents(int) ([]BroadcastEvent, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := f.broadcast
	f.broadcast = nil
	return out, nil
}

func (f *fakeStore) PendingRecipientOutboxEvents(int) ([]RecipientEvent, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := f.recipient
	f.recipient = nil
	return out, nil
}

func (f *fakeStore) MarkPublished(id string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.published = append(f.published, id)
	return nil
}

func (f *fakeStore) RecordError(id string, _ string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.errors = append(f.errors, id)
	return nil
}

func (f *fakeStore) RecordTransientError(id string, _ string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.transientErrors = append(f.transientErrors, id)
	return nil
}

type message struct {
	key  string
	body []byte
}

type fakePublisher struct {
	mu   sync.Mutex
	sent []message
}

func (f *fakePublisher) Publish(_ context.Context, key string, body []byte) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.sent = append(f.sent, message{key, body})
	return nil
}

func decode(t *testing.T, body []byte) map[string]json.RawMessage {
	t.Helper()
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(body, &fields); err != nil {
		t.Fatalf("body is not a JSON object: %v: %s", err, body)
	}
	return fields
}

// TestRelayPublishesEnvelopes checks the message bodies consumers decode.
//
// Expected output: a game.events message carries event_id, event_type,
// occurred_at (RFC 3339, UTC), room_id, room_version and the payload, with no
// recipient fields; a room.events message also carries event_sequence and
// recipient_user_id. Both are marked published after the publish.
func TestRelayPublishesEnvelopes(t *testing.T) {
	at := time.Date(2026, 12, 5, 15, 4, 5, 123456000, time.FixedZone("x", 3*3600))
	store := &fakeStore{
		broadcast: []BroadcastEvent{{EventID: "b-1", EventType: "match.finalized", OccurredAt: at, RoomID: 7, RoomVersion: 3,
			Payload: []byte(`{"game_id":42}`)}},
		recipient: []RecipientEvent{{EventID: "r-1", EventType: "room.state", OccurredAt: at, RoomID: 7, RoomVersion: 3,
			RecipientUserID: 42, Sequence: 9, Payload: []byte(`{"room_id":7}`)}},
	}
	game, room := &fakePublisher{}, &fakePublisher{}
	relay := New(store, game, room, slog.New(slog.NewTextHandler(io.Discard, nil)))

	if n, err := relay.flushBroadcast(context.Background()); n != 1 || err != nil {
		t.Fatalf("flushBroadcast = %d, %v", n, err)
	}
	if n, err := relay.flushRecipient(context.Background()); n != 1 || err != nil {
		t.Fatalf("flushRecipient = %d, %v", n, err)
	}
	if len(game.sent) != 1 || game.sent[0].key != "match.finalized" || len(room.sent) != 1 || room.sent[0].key != "room.state" {
		t.Fatalf("sent game=%v room=%v", game.sent, room.sent)
	}

	b := decode(t, game.sent[0].body)
	want := map[string]string{
		"event_id": `"b-1"`, "event_type": `"match.finalized"`, "occurred_at": `"2026-12-05T12:04:05.123456Z"`,
		"room_id": `7`, "room_version": `3`, "payload": `{"game_id":42}`,
	}
	if len(b) != len(want) {
		t.Fatalf("broadcast fields = %s, want exactly %v", game.sent[0].body, want)
	}
	for k, v := range want {
		if string(b[k]) != v {
			t.Errorf("broadcast %s = %s, want %s", k, b[k], v)
		}
	}

	r := decode(t, room.sent[0].body)
	want = map[string]string{
		"event_id": `"r-1"`, "event_type": `"room.state"`, "occurred_at": `"2026-12-05T12:04:05.123456Z"`,
		"room_id": `7`, "room_version": `3`, "event_sequence": `9`, "recipient_user_id": `42`, "payload": `{"room_id":7}`,
	}
	if len(r) != len(want) {
		t.Fatalf("recipient fields = %s, want exactly %v", room.sent[0].body, want)
	}
	for k, v := range want {
		if string(r[k]) != v {
			t.Errorf("recipient %s = %s, want %s", k, r[k], v)
		}
	}
	if len(store.published) != 2 || store.published[0] != "b-1" || store.published[1] != "r-1" {
		t.Fatalf("published = %v", store.published)
	}
}

type stickyStore struct {
	fakeStore
	sticky BroadcastEvent
}

func (s *stickyStore) PendingBroadcastEvents(int) ([]BroadcastEvent, error) {
	s.fakeStore.mu.Lock()
	defer s.fakeStore.mu.Unlock()
	if len(s.fakeStore.published) > 0 {
		return nil, nil
	}
	return []BroadcastEvent{s.sticky}, nil
}

type failNPublisher struct {
	mu   sync.Mutex
	n    int
	sent []message
}

func (f *failNPublisher) Publish(_ context.Context, key string, body []byte) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.n > 0 {
		f.n--
		return errors.New("broker down")
	}
	f.sent = append(f.sent, message{key, body})
	return nil
}

func TestRelayBrokerOutageDoesNotExhaustAttempts(t *testing.T) {
	store := &stickyStore{sticky: BroadcastEvent{EventID: "b-1", EventType: "match.finalized", Payload: []byte(`{"x":1}`)}}
	pub := &failNPublisher{n: 15}
	relay := New(store, pub, &fakePublisher{}, slog.New(slog.NewTextHandler(io.Discard, nil)))

	for i := 0; i < 15; i++ {
		if _, err := relay.flushBroadcast(context.Background()); err == nil {
			t.Fatalf("flush %d: expected broker error", i)
		}
	}
	if len(store.errors) != 0 {
		t.Fatalf("broker failures called RecordError (increments attempts): %v", store.errors)
	}
	if len(store.transientErrors) != 15 {
		t.Fatalf("expected 15 RecordTransientError calls, got %d", len(store.transientErrors))
	}

	if n, err := relay.flushBroadcast(context.Background()); n != 1 || err != nil {
		t.Fatalf("expected 1 published after broker recovery, got n=%d err=%v", n, err)
	}
	if len(store.published) != 1 || store.published[0] != "b-1" {
		t.Fatalf("published=%v", store.published)
	}
}

func TestRelayKeepsUnpublishableEvent(t *testing.T) {
	store := &fakeStore{broadcast: []BroadcastEvent{{EventID: "b-1", EventType: "match.finalized", Payload: []byte(`{`)}}}
	game := &fakePublisher{}
	relay := New(store, game, &fakePublisher{}, slog.New(slog.NewTextHandler(io.Discard, nil)))
	n, err := relay.flushBroadcast(context.Background())
	if err != nil {
		t.Fatalf("flushBroadcast returned error for unpublishable event: %v", err)
	}
	if n != 0 {
		t.Fatalf("expected 0 published, got %d", n)
	}
	if len(game.sent) != 0 || len(store.published) != 0 {
		t.Fatalf("sent=%v published=%v, want neither", game.sent, store.published)
	}
	if len(store.errors) != 1 || store.errors[0] != "b-1" {
		t.Fatalf("errors=%v, want [b-1]", store.errors)
	}
}
