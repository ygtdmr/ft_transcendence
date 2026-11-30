package integration_test

import (
	"strconv"
	"testing"

	"github.com/gorilla/websocket"
)

const earlyFrame = `{"type":"room.state","event_id":"evt_1","room_id":1001,"sent_at":"2026-09-10T08:44:01Z","payload":{"room":{"room_id":1001}}}`

// deliverDuringHandshake makes Game Session's "socket opened" call answer with
// the member's room.state already delivered to the gateway, as the broker could
// do before the upgrade finishes.
func deliverDuringHandshake(h *harness) {
	h.game.set(func(g *gameStub) {
		g.onConnected = func(room, user int64) {
			h.gateway.Registry.SendToUserIn(strconv.FormatInt(room, 10), user, []byte(earlyFrame))
		}
	})
}

// TestAnEventThatArrivesDuringTheHandshakeIsNotLost
//
// Expected output: the room.state that reaches the gateway while the handshake
// is still in progress is the first thing the new socket receives. Before the
// socket was registered ahead of the "socket opened" report, that event found
// no socket and was never replayed, so the client waited for a first frame that
// never came.
func TestAnEventThatArrivesDuringTheHandshakeIsNotLost(t *testing.T) {
	h := newHarness(t, true)
	deliverDuringHandshake(h)

	conn := mustDial(t, h.public.URL, roomOpen, "valid-a")
	if got := readRaw(t, conn); got != earlyFrame {
		t.Fatalf("first frame = %s, want the room.state delivered during the handshake", got)
	}
}

// TestASecondTabAndTheFirstBothGetTheEventOfTheSecondHandshake
//
// Expected output: the member's first tab and the tab being opened both receive
// the room.state written for the new connection.
func TestASecondTabAndTheFirstBothGetTheEventOfTheSecondHandshake(t *testing.T) {
	h := newHarness(t, true)
	first := mustDial(t, h.public.URL, roomOpen, "valid-a")
	deliverDuringHandshake(h)
	second := mustDial(t, h.public.URL, roomOpen, "valid-b")

	for name, conn := range map[string]*websocket.Conn{"first tab": first, "second tab": second} {
		if got := readRaw(t, conn); got != earlyFrame {
			t.Fatalf("%s got %q, want the room.state", name, got)
		}
	}
}

// TestARefusedHandshakeLeavesNoSocketBehind
//
// Expected output: a handshake Game Session refuses (not a member, missing or
// closed room) registers nothing, so the user is not reported as connected.
func TestARefusedHandshakeLeavesNoSocketBehind(t *testing.T) {
	h := newHarness(t, true)
	for _, room := range []int64{roomNotMine, roomMissing, roomClosed} {
		if _, resp, err := dial(t, h.public.URL, strconv.FormatInt(room, 10), "valid-a", publicOrigin, nil); err == nil || resp == nil {
			t.Fatalf("room %d: handshake succeeded or gave no response (%v)", room, err)
		}
	}
	if got := connectedIDs(t, h, 42); got != "[]" {
		t.Fatalf("connected = %s after refused handshakes, want none", got)
	}
}
