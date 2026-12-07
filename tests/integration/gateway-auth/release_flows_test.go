package gatewayauth_test

// Proof, on the running stack, of the user flows the release checklist (#199) lists for Auth
// and User (#193) and for social behaviour and presence (#196):
//
//  1. While User Service is down, registration and login issue no session: the account waits.
//  2. Once it is back, retrying the same registration, or logging in, finishes the account
//     with exactly one profile; another password cannot claim it, and a retry after success
//     creates nothing.
//  3. A friend request, a removal and a block take effect at once on both sides, with the
//     effects the contract lists (Bruno: 05 - Friends, 06 - Blocking): a block cancels the
//     pending request, suspends the friendship and refuses requests both ways, the blocked
//     user is not told, and the friendship comes back only when neither user blocks the other.
//  4. Presence follows the user's sockets on both gateways, and while one gateway's registry
//     cannot be read it is unknown (503), never offline.
//  5. Room presence (GET /api/v2/rooms/{room_id}/presence, composed by the Web BFF) lists the
//     room's members with the same global presence, only to members, and is 503 while User
//     Service is down (#88).
//  6. A member the host kicks loses access at once: every room socket of theirs closes with the
//     contract's 4403 KICKED_FROM_ROOM (Bruno: 01 - Room Lobby, kick-member), their other sockets
//     and the host's stay open, and they may join again (#89).
//
// Everything goes through the real ingress, the Web BFF and the real services with the users'
// own cookies. User Service and the Notification Gateway are stopped for real and started again
// in a cleanup, so a failing run leaves the stack up. Each step builds on the previous one, so the
// first failing step ends the run.
//
// Profiles that a provisioning replay must not bring back after an account deletion are proven
// against real PostgreSQL by User Service's TestProvisionRespectsDeletion, not here.
//
// The run sends five registration requests, Auth's limit per client address (five per ten
// minutes), so it needs counters of its own: `make flows-test` restarts Auth first and sets
// RELEASE_FLOWS=1. Without it the test is skipped, and `make integration-test` keeps its own five.

import (
	"encoding/json"
	"fmt"
	"math/rand"
	"net/url"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"testing"
	"time"
)

func TestReleaseFlows(t *testing.T) {
	if os.Getenv("RELEASE_FLOWS") != "1" {
		t.Skip("set RELEASE_FLOWS=1 (make flows-test restarts Auth first, so the registration limit starts empty)")
	}
	logsFrom := time.Now().UTC().Format(time.RFC3339)
	tag := rand.Intn(900000) + 100000
	p := session{name: fmt.Sprintf("rf_p_%d", tag)}
	q := session{name: fmt.Sprintf("rf_q_%d", tag)}

	mustRun(t, "1. with User Service down, registration and login issue no session", func(t *testing.T) {
		stopService(t, "user-service")
		for _, who := range []session{p, q} {
			status, body, cookies := registerAs(who, passwordFor)
			expectRefusal(t, "register "+who.name, status, body, cookies, 503, "SERVICE_UNAVAILABLE")
		}
		status, body, cookies := loginAs(p, passwordFor)
		expectRefusal(t, "login "+p.name+" while its profile is pending", status, body, cookies, 503, "SERVICE_UNAVAILABLE")
	})

	mustRun(t, "2. once User Service is back, the same registration or a login finishes the account, once", func(t *testing.T) {
		waitReady(t)

		status, body, cookies := registerAs(q, passwordFor)
		m := userIDPattern.FindStringSubmatch(body)
		if status != 201 || m == nil || cookies["ft_session"] == "" || cookies["ft_refresh"] == "" {
			t.Fatalf("retried registration of %s: %d %s (cookies %v), want 201 with a session", q.name, status, body, cookieNames(cookies))
		}
		q.userID, _ = strconv.ParseInt(m[1], 10, 64)
		q.session, q.refresh = cookies["ft_session"], cookies["ft_refresh"]
		if id := ownID(t, q); id != q.userID {
			t.Fatalf("%s's own profile has user_id %d, the registration answered %d", q.name, id, q.userID)
		}

		status, body, cookies = registerAs(p, "Another7!Password")
		expectRefusal(t, "registering "+p.name+"'s pending account with another password", status, body, cookies, 409, "EMAIL_TAKEN")

		status, body, cookies = loginAs(p, passwordFor)
		if status != 200 || cookies["ft_session"] == "" || cookies["ft_refresh"] == "" {
			t.Fatalf("login of the pending %s: %d %s (cookies %v), want 200 with a session", p.name, status, body, cookieNames(cookies))
		}
		p.session, p.refresh = cookies["ft_session"], cookies["ft_refresh"]
		p.userID = ownID(t, p)

		status, body, cookies = registerAs(p, passwordFor)
		expectRefusal(t, "registering "+p.name+" again after it finished", status, body, cookies, 409, "EMAIL_TAKEN")

		if p.userID == q.userID {
			t.Fatalf("two accounts share user_id %d", p.userID)
		}
		for _, pair := range [][2]session{{q, p}, {p, q}} {
			if ids := searchIDs(t, pair[0], pair[1].name); len(ids) != 1 || ids[0] != pair[1].userID {
				t.Errorf("searching %q as %s found %v, want exactly [%d]", pair[1].name, pair[0].name, ids, pair[1].userID)
			}
		}
	})

	mustRun(t, "3. a friend request, a removal and a block take effect at once on both sides", func(t *testing.T) {
		// A request and its acceptance.
		r1 := sendRequest(t, q, p)
		expectRelationship(t, p, q, "REQUEST_RECEIVED")
		expectRelationship(t, q, p, "REQUEST_SENT")
		expectStatus(t, "accept", 200, "", writeAs(p, "POST", fmt.Sprintf("/api/v1/friends/requests/%d/accept", r1)))
		expectFriends(t, p, q, true)
		expectRelationship(t, p, q, "FRIENDS")
		expectRelationship(t, q, p, "FRIENDS")

		// A removal ends it for both; removing again finds nothing.
		removePath := fmt.Sprintf("/api/v1/friends/%d", q.userID)
		expectStatus(t, "remove friend", 204, "", writeAs(p, "DELETE", removePath))
		expectFriends(t, p, q, false)
		expectRelationship(t, p, q, "NONE")
		expectRelationship(t, q, p, "NONE")
		expectStatus(t, "remove the same friend again", 404, "NOT_FRIENDS", writeAs(p, "DELETE", removePath))

		// A block cancels the pending request, refuses requests both ways and is not revealed.
		r2 := sendRequest(t, q, p)
		block(t, p, q)
		if in, out := requestIDs(t, p), requestIDs(t, q); len(in) != 0 || len(out) != 0 {
			t.Errorf("after the block %s still has requests %v and %s %v, want the pending request %d cancelled", p.name, in, q.name, out, r2)
		}
		acceptR2 := fmt.Sprintf("/api/v1/friends/requests/%d/accept", r2)
		expectStatus(t, "accept while the block holds", 403, "RELATIONSHIP_BLOCKED", writeAs(p, "POST", acceptR2))
		expectStatus(t, "request from the blocked user", 403, "RELATIONSHIP_BLOCKED", requestFrom(q, p))
		expectStatus(t, "request from the blocker", 403, "RELATIONSHIP_BLOCKED", requestFrom(p, q))
		expectRelationship(t, p, q, "BLOCKED")
		expectRelationship(t, q, p, "NONE") // the blocked user is never told

		// Unblocking recreates nothing: no friendship, and the cancelled request stays cancelled.
		unblock(t, p, q)
		expectStatus(t, "accept the request the block cancelled", 404, "REQUEST_NOT_FOUND", writeAs(p, "POST", acceptR2))
		expectFriends(t, p, q, false)
		expectRelationship(t, p, q, "NONE")
		expectRelationship(t, q, p, "NONE")

		// Between friends a block suspends the friendship; it comes back only when neither blocks.
		r3 := sendRequest(t, q, p)
		expectStatus(t, "accept", 200, "", writeAs(p, "POST", fmt.Sprintf("/api/v1/friends/requests/%d/accept", r3)))
		expectFriends(t, p, q, true)
		block(t, p, q)
		expectFriends(t, p, q, false)
		expectRelationship(t, p, q, "BLOCKED")
		expectRelationship(t, q, p, "NONE")
		block(t, q, p)
		unblock(t, p, q)
		expectFriends(t, p, q, false) // q still blocks p
		expectRelationship(t, q, p, "BLOCKED")
		unblock(t, q, p)
		expectFriends(t, p, q, true)
		expectRelationship(t, p, q, "FRIENDS")
		expectRelationship(t, q, p, "FRIENDS")
	})

	mustRun(t, "4. presence follows the sockets on both gateways, and is unknown, not offline, while a registry is lost", func(t *testing.T) {
		// q and p are friends again, so q sees p's presence in p's profile and in the friend list.
		expectPresence(t, q, p, false, "with no socket")

		note := openSocket(t, notifications, p)
		note.frame(t, "notifications.ready")
		eventually(t, p.name+" online through a notification socket", 10*time.Second, presenceIs(t, q, p, true))
		note.close()
		eventually(t, p.name+" offline once the socket is closed", 10*time.Second, presenceIs(t, q, p, false))

		status, body := gameREST(t, p, "/api/v2/rooms", `{"max_players":4}`)
		m := roomIDPattern.FindStringSubmatch(body)
		if status != 201 || m == nil {
			t.Fatalf("create room: %d %s", status, body)
		}
		t.Cleanup(func() { writeAs(p, "DELETE", "/api/v2/rooms/"+m[1]+"/members/me") })
		roomSocket := openSocket(t, roomPrefix+m[1], p)
		defer roomSocket.close()
		note = openSocket(t, notifications, p)
		defer note.close()
		eventually(t, p.name+" online through both gateways", 10*time.Second, presenceIs(t, q, p, true))

		stopService(t, "notification-gateway")
		expectPresence(t, q, p, true, "with the Notification Gateway down and a room socket open: one registry reporting the user is enough")

		roomSocket.close()
		var last string
		if !eventuallyTrue(10*time.Second, func() bool {
			status, _, body := viewOf(t, q, p)
			last = fmt.Sprintf("%d %s", status, body)

			return status == 503 && errorCodeOf(body) == "SERVICE_UNAVAILABLE"
		}) {
			t.Fatalf("%s's profile with no socket and a registry lost: %s, want 503 SERVICE_UNAVAILABLE, never offline", p.name, last)
		}
		if status, _, body := friendsOf(t, q); status != 503 || errorCodeOf(body) != "SERVICE_UNAVAILABLE" {
			t.Errorf("%s's friend list with a registry lost: %d %s, want 503 SERVICE_UNAVAILABLE, never offline", q.name, status, body)
		}

		compose(t, "start", "notification-gateway")
		waitReady(t)
		expectPresence(t, q, p, false, "once the Notification Gateway is back")
	})

	mustRun(t, "5. room presence lists the members with their global presence, only to members", func(t *testing.T) {
		status, body := gameREST(t, p, "/api/v2/rooms", `{"max_players":4}`)
		m := roomIDPattern.FindStringSubmatch(body)
		if status != 201 || m == nil {
			t.Fatalf("create room: %d %s", status, body)
		}
		room := m[1]
		t.Cleanup(func() { writeAs(p, "DELETE", "/api/v2/rooms/"+room+"/members/me") })

		if status, _, body := roomPresence(t, q, room); status != 403 || errorCodeOf(body) != "NOT_ROOM_MEMBER" {
			t.Fatalf("room presence for a non-member: %d %s, want 403 NOT_ROOM_MEMBER", status, body)
		}
		if status, _, body := roomPresence(t, q, "999999999"); status != 404 || errorCodeOf(body) != "ROOM_NOT_FOUND" {
			t.Fatalf("room presence for a missing room: %d %s, want 404 ROOM_NOT_FOUND", status, body)
		}
		if status, body := gameREST(t, q, "/api/v2/rooms/"+room+"/members", `{}`); status != 201 {
			t.Fatalf("%s joins the room: %d %s", q.name, status, body)
		}
		t.Cleanup(func() { writeAs(q, "DELETE", "/api/v2/rooms/"+room+"/members/me") })

		expectRoomPresence(t, p, room, map[int64]bool{p.userID: false, q.userID: false}, "with no socket")

		qNote := openSocket(t, notifications, q)
		defer qNote.close()
		qNote.frame(t, "notifications.ready")
		expectRoomPresence(t, p, room, map[int64]bool{p.userID: false, q.userID: true}, "with only "+q.name+"'s notification socket open")

		pRoom := openSocket(t, roomPrefix+room, p)
		defer pRoom.close()
		pNote := openSocket(t, notifications, p)
		defer pNote.close()
		expectRoomPresence(t, q, room, map[int64]bool{p.userID: true, q.userID: true}, "with both of "+p.name+"'s sockets open")
		pRoom.close()
		expectRoomPresence(t, q, room, map[int64]bool{p.userID: true, q.userID: true}, "after "+p.name+"'s room socket closed and the notification socket stayed")
		pNote.close()
		expectRoomPresence(t, q, room, map[int64]bool{p.userID: false, q.userID: true}, "after "+p.name+"'s last socket closed (still a member)")

		stopService(t, "user-service")
		var last string
		if !eventuallyTrue(30*time.Second, func() bool {
			status, _, body := roomPresence(t, q, room)
			last = fmt.Sprintf("%d %s", status, body)

			return status == 503 && errorCodeOf(body) == "SERVICE_UNAVAILABLE"
		}) {
			t.Fatalf("room presence with User Service down: %s, want 503 SERVICE_UNAVAILABLE, never offline", last)
		}
		compose(t, "start", "user-service")
		waitReady(t)
		expectRoomPresence(t, p, room, map[int64]bool{p.userID: false, q.userID: true}, "once User Service is back")
	})

	mustRun(t, "6. a kicked member's room sockets close with 4403, and nothing else of theirs", func(t *testing.T) {
		status, body := gameREST(t, p, "/api/v2/rooms", `{"max_players":4}`)
		m := roomIDPattern.FindStringSubmatch(body)
		if status != 201 || m == nil {
			t.Fatalf("create room: %d %s", status, body)
		}
		room := m[1]
		t.Cleanup(func() {
			writeAs(q, "DELETE", "/api/v2/rooms/"+room+"/members/me")
			writeAs(p, "DELETE", "/api/v2/rooms/"+room+"/members/me")
		})
		if status, body := gameREST(t, q, "/api/v2/rooms/"+room+"/members", `{}`); status != 201 {
			t.Fatalf("%s joins: %d %s", q.name, status, body)
		}
		if got := activeRoom(q); got != room {
			t.Fatalf("%s's active room is %s, want %s", q.name, got, room)
		}

		hostTab := openSocket(t, roomPrefix+room, p)
		defer hostTab.close()
		tab1, tab2 := openSocket(t, roomPrefix+room, q), openSocket(t, roomPrefix+room, q)
		defer tab1.close()
		defer tab2.close()
		note := openSocket(t, notifications, q)
		defer note.close()
		note.frame(t, "notifications.ready")

		ack := hostTab.command(t, "kick1", "room.member.kick", fmt.Sprintf(`{"user_id":%d}`, q.userID))
		if !strings.Contains(ack, `"ok":true`) || !strings.Contains(ack, fmt.Sprintf(`"kicked_user_id":%d`, q.userID)) {
			t.Fatalf("kick: %s, want an ack naming %d", ack, q.userID)
		}
		for name, tab := range map[string]*sock{"first tab": tab1, "second tab": tab2} {
			if code, reason := tab.closed(t, q.name+"'s "+name); code != 4403 || reason != "KICKED_FROM_ROOM" {
				t.Errorf("%s's %s closed with %d %q, want 4403 KICKED_FROM_ROOM", q.name, name, code, reason)
			}
		}
		note.stillOpen(t, q.name+"'s notification socket")
		hostTab.stillOpen(t, "the host's room socket")
		if got := activeRoom(q); got != "null" {
			t.Errorf("%s's active room after the kick is %s, want null", q.name, got)
		}
		if _, status, code := dial(roomPrefix+room, q.cookie(), base, nil); status != 403 || code != "NOT_ROOM_MEMBER" {
			t.Errorf("%s reopening the room socket after the kick: %d %q, want 403 NOT_ROOM_MEMBER", q.name, status, code)
		}
		if status, body := gameREST(t, q, "/api/v2/rooms/"+room+"/members", `{}`); status != 201 {
			t.Errorf("%s joins again after the kick (v2 has no ban list): %d %s, want 201", q.name, status, body)
		}
	})

	t.Run("7. no service panicked", func(t *testing.T) {
		cmd := exec.Command("docker", "compose", "logs", "--no-color", "--since", logsFrom)
		cmd.Dir = repoRoot
		logs, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("docker compose logs: %v", err)
		}
		text := string(logs)
		if n := strings.Count(text, "panic:") + strings.Count(text, `"msg":"http_panic"`); n != 0 {
			t.Errorf("%d panics were logged during the run", n)
		}
	})
}

// --- Steps and the stack ---------------------------------------------------------------------

// roomPresence reads GET /api/v2/rooms/{room}/presence as who: the status, the members' presence
// by user id in the order received, and the raw body.
func roomPresence(t *testing.T, who session, room string) (int, []roomMember, string) {
	t.Helper()
	status, body, _ := api("GET", "/api/v2/rooms/"+room+"/presence", who.cookie(), nil, nil)
	var answer struct {
		Data struct {
			Members []roomMember `json:"members"`
		} `json:"data"`
	}
	if status == 200 {
		if err := json.Unmarshal([]byte(body), &answer); err != nil {
			t.Fatalf("room presence is not JSON: %v: %s", err, body)
		}
	}

	return status, answer.Data.Members, body
}

type roomMember struct {
	UserID   int64 `json:"user_id"`
	IsOnline bool  `json:"is_online"`
}

// expectRoomPresence waits until viewer sees exactly want, members in ascending user id order.
func expectRoomPresence(t *testing.T, viewer session, room string, want map[int64]bool, when string) {
	t.Helper()
	var last string
	if !eventuallyTrue(10*time.Second, func() bool {
		status, members, body := roomPresence(t, viewer, room)
		last = fmt.Sprintf("%d %s", status, body)
		if status != 200 || len(members) != len(want) {
			return false
		}
		for i, member := range members {
			if online, ok := want[member.UserID]; !ok || online != member.IsOnline || (i > 0 && members[i-1].UserID >= member.UserID) {
				return false
			}
		}

		return true
	}) {
		t.Fatalf("room presence %s: %s, want %v in ascending user id order", when, last, want)
	}
}

// mustRun runs one step and ends the test if it failed: each step builds on what the last one left.
func mustRun(t *testing.T, name string, step func(t *testing.T)) {
	t.Helper()
	if !t.Run(name, step) {
		t.FailNow()
	}
}

// waitReady waits until every service answers its readiness check.
func waitReady(t *testing.T) {
	t.Helper()
	cmd := exec.Command("sh", "scripts/wait-ready.sh")
	cmd.Dir = repoRoot
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("the stack did not become ready: %v\n%s", err, out)
	}
}

// --- Auth ------------------------------------------------------------------------------------

func registerAs(who session, password string) (int, string, map[string]string) {
	return api("POST", "/api/v1/auth/register", "", map[string]string{
		"username": who.name, "email": who.name + "@example.com", "password": password,
	}, nil)
}

func loginAs(who session, password string) (int, string, map[string]string) {
	return api("POST", "/api/v1/auth/login", "", map[string]string{
		"email": who.name + "@example.com", "password": password,
	}, nil)
}

// expectRefusal checks a refused registration or login: the status and code, and no session.
func expectRefusal(t *testing.T, what string, status int, body string, cookies map[string]string, wantStatus int, wantCode string) {
	t.Helper()
	if status != wantStatus || errorCodeOf(body) != wantCode {
		t.Errorf("%s: %d %s, want %d %s", what, status, body, wantStatus, wantCode)
	}
	if cookies["ft_session"] != "" || cookies["ft_refresh"] != "" {
		t.Errorf("%s issued session cookies %v", what, cookieNames(cookies))
	}
}

func cookieNames(cookies map[string]string) []string {
	names := make([]string, 0, len(cookies))
	for name := range cookies {
		names = append(names, name)
	}

	return names
}

// ownID reads the caller's own profile, which exists only once provisioning finished.
func ownID(t *testing.T, who session) int64 {
	t.Helper()
	status, body, _ := api("GET", "/api/v1/users/me", who.cookie(), nil, nil)
	var own struct {
		Data struct {
			UserID   int64  `json:"user_id"`
			Username string `json:"username"`
		} `json:"data"`
	}
	if status != 200 || json.Unmarshal([]byte(body), &own) != nil || own.Data.Username != who.name {
		t.Fatalf("%s's own profile: %d %s", who.name, status, body)
	}

	return own.Data.UserID
}

// searchIDs returns the user IDs a username search finds, as viewer sees them.
func searchIDs(t *testing.T, viewer session, query string) []int64 {
	t.Helper()
	status, body, _ := api("GET", "/api/v1/users/search?q="+url.QueryEscape(query), viewer.cookie(), nil, nil)
	var found struct {
		Data struct {
			Results []struct {
				UserID int64 `json:"user_id"`
			} `json:"results"`
		} `json:"data"`
	}
	if status != 200 || json.Unmarshal([]byte(body), &found) != nil {
		t.Fatalf("search %q as %s: %d %s", query, viewer.name, status, body)
	}
	ids := make([]int64, 0, len(found.Data.Results))
	for _, r := range found.Data.Results {
		ids = append(ids, r.UserID)
	}

	return ids
}

// --- Social ----------------------------------------------------------------------------------

// reply is one answer to a write.
type reply struct {
	status int
	body   string
}

// writeAs sends a write the way a browser on this site does: with the session cookie and the site's Origin.
func writeAs(who session, method, path string, body ...any) reply {
	var payload any
	if len(body) > 0 {
		payload = body[0]
	}
	status, out, _ := api(method, path, who.cookie(), payload, map[string]string{"Origin": base})

	return reply{status, out}
}

func expectStatus(t *testing.T, what string, wantStatus int, wantCode string, r reply) {
	t.Helper()
	if r.status != wantStatus || (wantCode != "" && errorCodeOf(r.body) != wantCode) {
		t.Fatalf("%s: %d %s, want %d %s", what, r.status, r.body, wantStatus, wantCode)
	}
}

func requestFrom(from, to session) reply {
	return writeAs(from, "POST", "/api/v1/friends/requests", map[string]int64{"user_id": to.userID})
}

// sendRequest sends a friend request that must be created and returns its ID.
func sendRequest(t *testing.T, from, to session) int64 {
	t.Helper()
	r := requestFrom(from, to)
	m := requestIDRegex.FindStringSubmatch(r.body)
	if r.status != 201 || m == nil {
		t.Fatalf("friend request from %s to %s: %d %s, want 201", from.name, to.name, r.status, r.body)
	}
	id, _ := strconv.ParseInt(m[1], 10, 64)

	return id
}

// requestIDs returns the IDs of who's pending requests, incoming and outgoing.
func requestIDs(t *testing.T, who session) []int64 {
	t.Helper()
	status, body, _ := api("GET", "/api/v1/friends/requests", who.cookie(), nil, nil)
	if status != 200 {
		t.Fatalf("%s's friend requests: %d %s", who.name, status, body)
	}
	ids := []int64{}
	for _, m := range requestIDRegex.FindAllStringSubmatch(body, -1) {
		id, _ := strconv.ParseInt(m[1], 10, 64)
		ids = append(ids, id)
	}

	return ids
}

func block(t *testing.T, blocker, target session) {
	t.Helper()
	expectStatus(t, blocker.name+" blocks "+target.name, 200, "", writeAs(blocker, "PUT", fmt.Sprintf("/api/v1/users/%d/block", target.userID)))
}

func unblock(t *testing.T, blocker, target session) {
	t.Helper()
	expectStatus(t, blocker.name+" unblocks "+target.name, 204, "", writeAs(blocker, "DELETE", fmt.Sprintf("/api/v1/users/%d/block", target.userID)))
}

type profileView struct {
	Data struct {
		IsOnline     bool   `json:"is_online"`
		Relationship string `json:"relationship"`
	} `json:"data"`
}

// viewOf reads target's public profile as viewer sees it.
func viewOf(t *testing.T, viewer, target session) (int, profileView, string) {
	t.Helper()
	status, body, _ := api("GET", fmt.Sprintf("/api/v1/users/%d", target.userID), viewer.cookie(), nil, nil)
	var v profileView
	if status == 200 && json.Unmarshal([]byte(body), &v) != nil {
		t.Fatalf("%s's profile as %s is not JSON: %s", target.name, viewer.name, body)
	}

	return status, v, body
}

func expectRelationship(t *testing.T, viewer, target session, want string) {
	t.Helper()
	status, v, body := viewOf(t, viewer, target)
	if status != 200 || v.Data.Relationship != want {
		t.Fatalf("%s's relationship to %s: %d %s, want %s", viewer.name, target.name, status, body, want)
	}
}

type friendList struct {
	Data struct {
		Friends []struct {
			UserID   int64 `json:"user_id"`
			IsOnline bool  `json:"is_online"`
		} `json:"friends"`
	} `json:"data"`
}

func friendsOf(t *testing.T, who session) (int, friendList, string) {
	t.Helper()
	status, body, _ := api("GET", "/api/v1/friends?limit=100&offset=0", who.cookie(), nil, nil)
	var list friendList
	if status == 200 && json.Unmarshal([]byte(body), &list) != nil {
		t.Fatalf("%s's friend list is not JSON: %s", who.name, body)
	}

	return status, list, body
}

// listedAs reports whether who's friend list names other, and as online.
func listedAs(t *testing.T, who, other session) (listed, online bool) {
	t.Helper()
	status, list, body := friendsOf(t, who)
	if status != 200 {
		t.Fatalf("%s's friend list: %d %s", who.name, status, body)
	}
	for _, f := range list.Data.Friends {
		if f.UserID == other.userID {
			return true, f.IsOnline
		}
	}

	return false, false
}

// expectFriends checks both friend lists, right away: a change must already be visible to both users.
func expectFriends(t *testing.T, a, b session, want bool) {
	t.Helper()
	for _, side := range [][2]session{{a, b}, {b, a}} {
		if listed, _ := listedAs(t, side[0], side[1]); listed != want {
			t.Fatalf("%s's friend list names %s: %v, want %v", side[0].name, side[1].name, listed, want)
		}
	}
}

// --- Presence --------------------------------------------------------------------------------

func openSocket(t *testing.T, path string, who session) *sock {
	t.Helper()
	s, status, code := dial(path, who.cookie(), base, nil)
	if s == nil {
		t.Fatalf("open %s as %s: %d %s", path, who.name, status, code)
	}

	return s
}

// presenceIs reports whether viewer sees target's presence as want, in the profile and in the friend list.
func presenceIs(t *testing.T, viewer, target session, want bool) func() bool {
	return func() bool {
		status, v, _ := viewOf(t, viewer, target)
		if status != 200 || v.Data.IsOnline != want {
			return false
		}
		status, list, _ := friendsOf(t, viewer)
		if status != 200 {
			return false
		}
		for _, f := range list.Data.Friends {
			if f.UserID == target.userID {
				return f.IsOnline == want
			}
		}

		return false
	}
}

func expectPresence(t *testing.T, viewer, target session, want bool, when string) {
	t.Helper()
	if !presenceIs(t, viewer, target, want)() {
		_, _, profile := viewOf(t, viewer, target)
		_, _, list := friendsOf(t, viewer)
		t.Fatalf("%s: %s's presence as %s is not is_online=%v\nprofile: %s\nfriends: %s", when, target.name, viewer.name, want, profile, list)
	}
}
