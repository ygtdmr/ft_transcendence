package gatewayauth_test

// Proof, on the running stack, that GET /api/v1/auth/session (#105) reports what the
// owning services know right now: the username comes from User Service, so a rename
// shows at once, even in a token issued before it; the room comes from Game Session,
// so a member who opens a new browser recovers the room and its protocol version, and
// both fields are cleared together when the member leaves. When Game Session cannot
// answer, the endpoint is a 503: it never reports an empty membership and never logs
// the user out.

import (
	"encoding/json"
	"fmt"
	"math/rand"
	"regexp"
	"strconv"
	"testing"
	"time"
)

// currentSession is the part of the current-session answer these tests check. The
// pointers keep "null" apart from a missing field.
type currentSession struct {
	Data struct {
		User struct {
			UserID   int64  `json:"user_id"`
			Username string `json:"username"`
		} `json:"user"`
		ActiveRoomID         *int64  `json:"active_room_id"`
		ActiveRoomAPIVersion *string `json:"active_room_api_version"`
	} `json:"data"`
}

func readSession(t *testing.T, who session) currentSession {
	t.Helper()
	status, body, _ := api("GET", "/api/v1/auth/session", who.cookie(), nil, nil)
	if status != 200 {
		t.Fatalf("GET /api/v1/auth/session: %d %s", status, body)
	}
	var raw map[string]map[string]json.RawMessage
	if err := json.Unmarshal([]byte(body), &raw); err != nil {
		t.Fatalf("current session is not JSON: %v: %s", err, body)
	}
	for _, field := range []string{"active_room_id", "active_room_api_version"} {
		if _, ok := raw["data"][field]; !ok {
			t.Fatalf("current session has no %s field (null is required, absence is not): %s", field, body)
		}
	}
	var s currentSession
	_ = json.Unmarshal([]byte(body), &s)
	if s.Data.User.UserID != who.userID {
		t.Fatalf("current session is user %d, want %d: %s", s.Data.User.UserID, who.userID, body)
	}

	return s
}

// noRoom fails unless both membership fields are null.
func noRoom(t *testing.T, what string, s currentSession) {
	t.Helper()
	if s.Data.ActiveRoomID != nil || s.Data.ActiveRoomAPIVersion != nil {
		t.Errorf("%s: active_room_id=%v active_room_api_version=%v, want both null", what, deref(s.Data.ActiveRoomID), deref(s.Data.ActiveRoomAPIVersion))
	}
}

// inRoom fails unless the session reports exactly this v2 room.
func inRoom(t *testing.T, what string, s currentSession, room int64) {
	t.Helper()
	if s.Data.ActiveRoomID == nil || *s.Data.ActiveRoomID != room || s.Data.ActiveRoomAPIVersion == nil || *s.Data.ActiveRoomAPIVersion != "v2" {
		t.Errorf("%s: active_room_id=%v active_room_api_version=%v, want %d and v2", what, deref(s.Data.ActiveRoomID), deref(s.Data.ActiveRoomAPIVersion), room)
	}
}

func deref[T any](p *T) any {
	if p == nil {
		return "null"
	}

	return *p
}

func rename(t *testing.T, who session, username string) {
	t.Helper()
	status, body, _ := api("PATCH", "/api/v1/users/me", who.cookie(), map[string]string{"username": username}, map[string]string{"Origin": base})
	if status != 200 {
		t.Fatalf("rename to %s: %d %s", username, status, body)
	}
}

func TestCurrentSession(t *testing.T) {
	// The shared BFF account: registration is limited per client address.
	alice := bffUser(t)

	t.Run("a rename shows at once, also for a session opened before it", func(t *testing.T) {
		before := login(t, alice)
		if got := readSession(t, before).Data.User.Username; got != alice.name {
			t.Fatalf("username before the rename is %q, want %q", got, alice.name)
		}
		renamed := fmt.Sprintf("gw_rn_%d", rand.Intn(900000)+100000)
		rename(t, alice, renamed)
		t.Cleanup(func() { rename(t, alice, alice.name) })

		for name, who := range map[string]session{"the renaming session": alice, "a session opened before the rename": before} {
			if got := readSession(t, who).Data.User.Username; got != renamed {
				t.Errorf("%s: username is %q, want the renamed %q", name, got, renamed)
			}
		}
	})

	t.Run("a room member recovers the room and its version from a new browser; leaving clears both", func(t *testing.T) {
		noRoom(t, "before joining a room", readSession(t, alice))

		status, body, _ := api("POST", "/api/v2/rooms", alice.cookie(), map[string]int{"max_players": 4}, nil)
		m := roomIDPattern.FindStringSubmatch(body)
		if status != 201 || m == nil {
			t.Fatalf("create room: %d %s", status, body)
		}
		room, _ := strconv.ParseInt(m[1], 10, 64)
		left := false
		leave := func() {
			if left {
				return
			}
			left = true
			if status, body, _ := api("DELETE", fmt.Sprintf("/api/v2/rooms/%d/members/me", room), alice.cookie(), nil, map[string]string{"Origin": base}); status/100 != 2 {
				t.Errorf("leave room %d: %d %s", room, status, body)
			}
		}
		t.Cleanup(leave)

		inRoom(t, "the session that created the room", readSession(t, alice), room)
		other := login(t, alice)
		inRoom(t, "a new session of the same user (another browser)", readSession(t, other), room)

		leave()
		noRoom(t, "after leaving, the session that left", readSession(t, alice))
		noRoom(t, "after leaving, the other session", readSession(t, other))
	})

	t.Run("Game Session down: a 503, never an empty membership and never a logout", func(t *testing.T) {
		stopService(t, "game-session")
		eventually(t, "current-session to notice Game Session is down", 30*time.Second, func() bool {
			status, _, _ := api("GET", "/api/v1/auth/session", alice.cookie(), nil, nil)

			return status == 503
		})
		status, body, _ := api("GET", "/api/v1/auth/session", alice.cookie(), nil, nil)
		if status != 503 || errorCodeOf(body) != "SERVICE_UNAVAILABLE" {
			t.Errorf("GET /api/v1/auth/session while Game Session is down: %d %s, want 503 SERVICE_UNAVAILABLE", status, body)
		}
		if regexp.MustCompile(`"active_room_id"|"username"`).MatchString(body) {
			t.Errorf("the 503 carries session data: %s", body)
		}

		compose(t, "start", "game-session")
		eventually(t, "the same session to work again", 60*time.Second, func() bool {
			status, _, _ := api("GET", "/api/v1/auth/session", alice.cookie(), nil, nil)

			return status == 200
		})
		noRoom(t, "after Game Session returned", readSession(t, alice))
	})
}
