package unit_test

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/melmut-42/ft_transcendence/backend/game-gateway/internal/events"
)

func message(eventID, eventType, occurredAt string, room, sequence, recipient int64, payload string) []byte {
	return fmt.Appendf(nil,
		`{"event_id":%q,"event_type":%q,"occurred_at":%q,"room_id":%d,"room_version":7,"event_sequence":%d,"recipient_user_id":%d,"payload":%s}`,
		eventID, eventType, occurredAt, room, sequence, recipient, payload)
}

// TestFrameIsTheContractEnvelope
//
// Expected output: the frame is exactly {type, event_id, room_id, sent_at,
// payload} in that order; event_id is evt_<event_sequence>; sent_at is UTC to
// the second whatever the offset and precision of occurred_at; the payload is
// passed through untouched; the delivery names the room scope and the user.
func TestFrameIsTheContractEnvelope(t *testing.T) {
	delivery, err := events.Project(message("0d6f8c8e-0000-4000-8000-000000000001", "game.score.updated",
		"2026-09-10T10:44:01.9+02:00", 1001, 144, 42, `{"game_id":5001,"score":{"red":3,"blue":2},"changed_color":"RED"}`))
	if err != nil {
		t.Fatal(err)
	}
	want := `{"type":"game.score.updated","event_id":"evt_144","room_id":1001,"sent_at":"2026-09-10T08:44:01Z",` +
		`"payload":{"game_id":5001,"score":{"red":3,"blue":2},"changed_color":"RED"}}`
	if string(delivery.Frame) != want {
		t.Fatalf("frame\n%s\nwant\n%s", delivery.Frame, want)
	}
	if delivery.Scope != "1001" || delivery.UserID != 42 || delivery.Close != nil || delivery.EventID != "0d6f8c8e-0000-4000-8000-000000000001" {
		t.Fatalf("delivery = %+v", delivery)
	}
}

// TestSocketCloseBecomesAClosureNotAFrame
//
// Expected output: no frame, and the code and reason of the payload.
func TestSocketCloseBecomesAClosureNotAFrame(t *testing.T) {
	delivery, err := events.Project(message("e1", "socket.close", "2026-09-10T08:44:01Z", 1001, 9, 43, `{"code":4403,"reason":"KICKED_FROM_ROOM"}`))
	if err != nil {
		t.Fatal(err)
	}
	if len(delivery.Frame) != 0 || delivery.Close == nil || delivery.Close.Code != 4403 || delivery.Close.Reason != "KICKED_FROM_ROOM" || delivery.UserID != 43 {
		t.Fatalf("delivery = %+v", delivery)
	}
}

// TestEveryEventOfTheCatalogIsAccepted
//
// Expected output: the event names of the room-socket contract and of Game
// Session's code all project; none of them needs a list in the gateway.
func TestEveryEventOfTheCatalogIsAccepted(t *testing.T) {
	for _, name := range []string{
		"room.state", "room.player.joined", "room.player.left", "room.settings.updated", "room.player.updated",
		"room.countdown.started", "room.countdown.tick", "room.countdown.cancelled", "room.closed",
		"room.post_game.started", "room.post_game.completed", "room.player.returned_to_lobby",
		"game.started", "game.clue.submitted", "game.card.revealed", "game.score.updated", "game.turn.changed",
		"game.ended", "game.cancelled", "game.history.appended", "game.staffing.required", "game.staffing.restored",
	} {
		if _, err := events.Project(message("e", name, "2026-09-10T08:44:01Z", 1, 1, 1, `{}`)); err != nil {
			t.Errorf("%s: %v", name, err)
		}
	}
}

// TestMalformedEventsAreRefused
//
// Expected output: every case returns ErrMalformed, so the consumer rejects it
// without requeue instead of retrying forever or delivering half an event; a
// socket.close can only use the application range 4000-4999.
func TestMalformedEventsAreRefused(t *testing.T) {
	const at = "2026-09-10T08:44:01Z"
	cases := map[string][]byte{
		"not json":                       []byte(`{`),
		"no event_id":                    message("", "room.state", at, 1, 1, 1, `{}`),
		"event_id too long":              message(strings.Repeat("e", 129), "room.state", at, 1, 1, 1, `{}`),
		"event type with a capital":      message("e", "Room.state", at, 1, 1, 1, `{}`),
		"event type without a dot":       message("e", "state", at, 1, 1, 1, `{}`),
		"bad occurred_at":                message("e", "room.state", "yesterday", 1, 1, 1, `{}`),
		"no room":                        message("e", "room.state", at, 0, 1, 1, `{}`),
		"no sequence":                    message("e", "room.state", at, 1, 0, 1, `{}`),
		"no recipient":                   message("e", "room.state", at, 1, 1, 0, `{}`),
		"payload is an array":            message("e", "room.state", at, 1, 1, 1, `[1]`),
		"payload is null":                message("e", "room.state", at, 1, 1, 1, `null`),
		"close with a protocol code":     message("e", "socket.close", at, 1, 1, 1, `{"code":1000,"reason":"x"}`),
		"close with a reserved code":     message("e", "socket.close", at, 1, 1, 1, `{"code":5000,"reason":"x"}`),
		"close with no code":             message("e", "socket.close", at, 1, 1, 1, `{"reason":"x"}`),
		"close with a reason over 123 B": message("e", "socket.close", at, 1, 1, 1, `{"code":4403,"reason":"`+strings.Repeat("r", 124)+`"}`),
	}
	for name, body := range cases {
		if _, err := events.Project(body); err == nil || !strings.Contains(err.Error(), "malformed event") {
			t.Errorf("%s: err = %v, want ErrMalformed", name, err)
		}
	}
	var decoded map[string]any
	if err := json.Unmarshal(message("e", "room.state", at, 1, 1, 1, `{}`), &decoded); err != nil {
		t.Fatalf("the fixture itself is not JSON: %v", err)
	}
}
