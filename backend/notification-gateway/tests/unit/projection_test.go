package unit_test

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/melmut-42/ft_transcendence/backend/notification-gateway/internal/events"
)

func envelope(eventID, eventType, occurredAt, payload string) []byte {
	return fmt.Appendf(nil, `{"event_id":%q,"event_type":%q,"occurred_at":%q,"payload":%s}`, eventID, eventType, occurredAt, payload)
}

func project(t *testing.T, eventType, payload string) events.Delivery {
	t.Helper()
	delivery, err := events.Project(envelope("5f0c1a9e-0000-4000-8000-000000000001", eventType, "2026-09-10T08:42:00.123456789Z", payload))
	if err != nil {
		t.Fatalf("Project(%s): %v", eventType, err)
	}

	return delivery
}

func decode(t *testing.T, message []byte) map[string]any {
	t.Helper()
	var out map[string]any
	if err := json.Unmarshal(message, &out); err != nil {
		t.Fatalf("frame %q is not JSON: %v", message, err)
	}

	return out
}

func frameFor(t *testing.T, delivery events.Delivery, userID int64) map[string]any {
	t.Helper()
	for _, frame := range delivery.Frames {
		if frame.UserID == userID {
			return decode(t, frame.Message)
		}
	}
	t.Fatalf("no frame for user %d among %d frames", userID, len(delivery.Frames))

	return nil
}

func payloadOf(t *testing.T, frame map[string]any) map[string]any {
	t.Helper()
	payload, ok := frame["payload"].(map[string]any)
	if !ok {
		t.Fatalf("frame %v has no payload object", frame)
	}

	return payload
}

// TestFrameCarriesTheContractEnvelope
//
// Expected output: the frame is exactly {type, event_id, sent_at, payload} in
// that order; sent_at is UTC with second precision whatever the offset and
// precision of occurred_at.
func TestFrameCarriesTheContractEnvelope(t *testing.T) {
	delivery, err := events.Project(envelope("evt-1", "friend.removed", "2026-09-10T10:50:00.9+02:00", `{"user_low":42,"user_high":45}`))
	if err != nil {
		t.Fatal(err)
	}
	want := `{"type":"friend.removed","event_id":"evt-1","sent_at":"2026-09-10T08:50:00Z","payload":{"user_id":45}}`
	for _, frame := range delivery.Frames {
		if frame.UserID == 42 && string(frame.Message) != want {
			t.Fatalf("frame for 42 = %s, want %s", frame.Message, want)
		}
	}
}

// TestFriendRequestReceivedGoesToBothUsersUnchanged
//
// Expected output: sender and recipient each get the request object exactly as
// User Service wrote it, and nothing else of the outbox payload.
func TestFriendRequestReceivedGoesToBothUsersUnchanged(t *testing.T) {
	request := `{"request_id":702,"from_user":{"user_id":46,"username":"extra_red","avatar_url":"/a/46.svg"},"to_user":{"user_id":42,"username":"player_one","avatar_url":"/a/42.svg"},"status":"PENDING","created_at":"2026-09-10T08:41:00Z"}`
	delivery := project(t, "friend.request.received", `{"request":`+request+`,"internal_note":"never shown"}`)
	if len(delivery.Frames) != 2 {
		t.Fatalf("%d frames, want 2", len(delivery.Frames))
	}
	for _, user := range []int64{46, 42} {
		frame := frameFor(t, delivery, user)
		payload := payloadOf(t, frame)
		if len(payload) != 1 || payload["request"] == nil {
			t.Fatalf("payload for %d = %v, want only request", user, payload)
		}
		got, _ := json.Marshal(payload["request"])
		var want any
		_ = json.Unmarshal([]byte(request), &want)
		wantJSON, _ := json.Marshal(want)
		if string(got) != string(wantJSON) {
			t.Fatalf("request for %d = %s, want %s", user, got, wantJSON)
		}
	}
}

// TestAcceptedRequestShowsEachUserTheOtherAsFriend
//
// Expected output: the sender's copy has friend = the recipient and the
// recipient's copy has friend = the sender; friend has user_id, username and
// avatar_url only (no presence); from_user and to_user do not reach the socket.
func TestAcceptedRequestShowsEachUserTheOtherAsFriend(t *testing.T) {
	delivery := project(t, "friend.request.resolved", `{"request_id":702,"from_user_id":46,"to_user_id":42,"status":"ACCEPTED",`+
		`"from_user":{"user_id":46,"username":"extra_red","avatar_url":"/a/46.svg","is_online":true},`+
		`"to_user":{"user_id":42,"username":"player_one","avatar_url":"/a/42.svg"}}`)
	for user, friend := range map[int64]float64{46: 42, 42: 46} {
		payload := payloadOf(t, frameFor(t, delivery, user))
		got, _ := payload["friend"].(map[string]any)
		if got["user_id"] != friend {
			t.Fatalf("friend of %d = %v, want %v", user, got, friend)
		}
		if len(got) != 3 {
			t.Fatalf("friend entry %v must have user_id, username, avatar_url only", got)
		}
		if _, leaked := payload["from_user"]; leaked {
			t.Fatalf("from_user reached the socket: %v", payload)
		}
		if payload["request_id"] != float64(702) || payload["from_user_id"] != float64(46) || payload["to_user_id"] != float64(42) || payload["status"] != "ACCEPTED" {
			t.Fatalf("payload = %v", payload)
		}
	}
}

// TestDeclinedAndCancelledRequestsCarryNoFriend
//
// Expected output: both users are told, with no friend entry.
func TestDeclinedAndCancelledRequestsCarryNoFriend(t *testing.T) {
	for _, status := range []string{"DECLINED", "CANCELLED"} {
		delivery := project(t, "friend.request.resolved", `{"request_id":9,"from_user_id":3,"to_user_id":4,"status":"`+status+`"}`)
		if len(delivery.Frames) != 2 {
			t.Fatalf("%s: %d frames, want 2", status, len(delivery.Frames))
		}
		for _, user := range []int64{3, 4} {
			payload := payloadOf(t, frameFor(t, delivery, user))
			if _, has := payload["friend"]; has || payload["status"] != status {
				t.Fatalf("%s payload for %d = %v", status, user, payload)
			}
		}
	}
}

// TestFriendRemovedNamesTheOtherUserAndNeverTheCause
//
// Expected output: each of the two users is told the other one's id; the frame
// carries nothing that says who ended the friendship or why.
func TestFriendRemovedNamesTheOtherUserAndNeverTheCause(t *testing.T) {
	delivery := project(t, "friend.removed", `{"user_low":42,"user_high":45,"blocked_by":45}`)
	if len(delivery.Frames) != 2 {
		t.Fatalf("%d frames, want 2", len(delivery.Frames))
	}
	if got := payloadOf(t, frameFor(t, delivery, 42)); len(got) != 1 || got["user_id"] != float64(45) {
		t.Fatalf("payload for 42 = %v", got)
	}
	if got := payloadOf(t, frameFor(t, delivery, 45)); len(got) != 1 || got["user_id"] != float64(42) {
		t.Fatalf("payload for 45 = %v", got)
	}
	for _, frame := range delivery.Frames {
		if strings.Contains(strings.ToLower(string(frame.Message)), "block") {
			t.Fatalf("a frame mentions a block: %s", frame.Message)
		}
	}
}

// TestFriendRestoredShowsEachUserTheOtherAsFriend
//
// Expected output: each user gets friend = the other, without presence.
func TestFriendRestoredShowsEachUserTheOtherAsFriend(t *testing.T) {
	delivery := project(t, "friend.restored", `{"users":[{"user_id":42,"username":"a","avatar_url":"/a/42.svg"},{"user_id":45,"username":"b","avatar_url":"/a/45.svg"}]}`)
	for user, friend := range map[int64]float64{42: 45, 45: 42} {
		payload := payloadOf(t, frameFor(t, delivery, user))
		got, _ := payload["friend"].(map[string]any)
		if len(payload) != 1 || got["user_id"] != friend || len(got) != 3 {
			t.Fatalf("payload for %d = %v", user, payload)
		}
	}
}

// TestProfileUpdateGoesToTheNamedRecipientsOnly
//
// Expected output: one frame per distinct recipient, duplicates collapsed; the
// socket payload is user_id, username, avatar_url and never the recipient list;
// an empty list delivers nothing.
func TestProfileUpdateGoesToTheNamedRecipientsOnly(t *testing.T) {
	delivery := project(t, "user.profile.updated", `{"user_id":42,"username":"player_one_updated","avatar_url":"/a/42.svg","recipient_user_ids":[42,7,9,7]}`)
	if len(delivery.Frames) != 3 {
		t.Fatalf("%d frames, want 3 (42, 7, 9)", len(delivery.Frames))
	}
	for _, frame := range delivery.Frames {
		payload := payloadOf(t, decode(t, frame.Message))
		if len(payload) != 3 || payload["username"] != "player_one_updated" {
			t.Fatalf("payload = %v", payload)
		}
		if strings.Contains(string(frame.Message), "recipient") {
			t.Fatalf("the recipient list reached a socket: %s", frame.Message)
		}
	}
	if empty := project(t, "user.profile.updated", `{"user_id":42,"username":"x","avatar_url":"/a","recipient_user_ids":[]}`); len(empty.Frames) != 0 {
		t.Fatalf("empty recipient list produced %d frames", len(empty.Frames))
	}
}

// TestOnlyContractEventsAreBound
//
// Expected output: the gateway binds exactly the five types User Service
// writes and none that could name a block.
func TestOnlyContractEventsAreBound(t *testing.T) {
	want := map[string]bool{"user.profile.updated": true, "friend.request.received": true, "friend.request.resolved": true, "friend.removed": true, "friend.restored": true}
	if len(events.RoutingKeys) != len(want) {
		t.Fatalf("RoutingKeys = %v", events.RoutingKeys)
	}
	for _, key := range events.RoutingKeys {
		if !want[key] || strings.ContainsAny(key, "*#") {
			t.Fatalf("unexpected routing key %q", key)
		}
	}
}

// TestMalformedEventsAreRefused
//
// Expected output: every case returns ErrMalformed, so the consumer rejects it
// without requeue instead of retrying forever or delivering a half event.
func TestMalformedEventsAreRefused(t *testing.T) {
	const at = "2026-09-10T08:42:00Z"
	long := strings.Repeat("e", 129)
	cases := map[string][]byte{
		"not json":                       []byte(`{`),
		"no event_id":                    envelope("", "friend.removed", at, `{"user_low":1,"user_high":2}`),
		"event_id too long":              envelope(long, "friend.removed", at, `{"user_low":1,"user_high":2}`),
		"bad occurred_at":                envelope("e", "friend.removed", "yesterday", `{"user_low":1,"user_high":2}`),
		"payload is an array":            envelope("e", "friend.removed", at, `[1,2]`),
		"payload is null":                envelope("e", "friend.removed", at, `null`),
		"unknown type":                   envelope("e", "user.blocked", at, `{"user_id":1}`),
		"request without users":          envelope("e", "friend.request.received", at, `{"request":{}}`),
		"request to oneself":             envelope("e", "friend.request.received", at, `{"request":{"from_user":{"user_id":3},"to_user":{"user_id":3}}}`),
		"resolved with a bad status":     envelope("e", "friend.request.resolved", at, `{"request_id":1,"from_user_id":1,"to_user_id":2,"status":"PENDING"}`),
		"accepted without both users":    envelope("e", "friend.request.resolved", at, `{"request_id":1,"from_user_id":1,"to_user_id":2,"status":"ACCEPTED"}`),
		"accepted with the wrong users":  envelope("e", "friend.request.resolved", at, `{"request_id":1,"from_user_id":1,"to_user_id":2,"status":"ACCEPTED","from_user":{"user_id":2},"to_user":{"user_id":1}}`),
		"removed with an unordered pair": envelope("e", "friend.removed", at, `{"user_low":5,"user_high":2}`),
		"removed with a single user":     envelope("e", "friend.removed", at, `{"user_low":2,"user_high":2}`),
		"restored with one user":         envelope("e", "friend.restored", at, `{"users":[{"user_id":1}]}`),
		"restored with the same user":    envelope("e", "friend.restored", at, `{"users":[{"user_id":1},{"user_id":1}]}`),
		"profile without a username":     envelope("e", "user.profile.updated", at, `{"user_id":1,"username":"","avatar_url":"/a","recipient_user_ids":[1]}`),
		"profile with a bad recipient":   envelope("e", "user.profile.updated", at, `{"user_id":1,"username":"x","avatar_url":"/a","recipient_user_ids":[1,-4]}`),
	}
	for name, body := range cases {
		if _, err := events.Project(body); err == nil || !strings.Contains(err.Error(), "malformed event") {
			t.Errorf("%s: err = %v, want ErrMalformed", name, err)
		}
	}
}
