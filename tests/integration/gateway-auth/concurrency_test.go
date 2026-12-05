package gatewayauth_test

// Concurrency proof (#199): many users act at the same moment against the real stack, and the
// invariants that only concurrency can break are checked afterwards.
//
// What it does, in phases, with sixteen users and a start barrier so the requests really overlap:
//
//  1. registration: sixteen at once, and four racing for one e-mail address;
//  2. rooms: fourteen users each try to join two full-but-for-three rooms at the same moment;
//  3. sockets: every room member opens a room socket and a notification socket;
//  4. social: eight pairs send each other a friend request at the same moment;
//  5. account deletion: four users who hold seats and sockets delete their accounts together,
//     then one more account checks what a deletion leaves behind: cleared cookies, dead
//     credentials, and a username and e-mail that register again under a new user_id (#150).
//
// It asserts correctness, not speed: every seat is taken exactly once, nobody is in two rooms, a
// duplicate registration is refused cleanly, no request is answered with a 5xx, deleted users lose
// their session, their sockets and their seat while everyone else keeps theirs, and no container
// restarted or panicked. It reports how many requests it made and their latencies, and invents no
// performance target. The limits it runs under are the stack's own and are printed with the result:
// the ingress allows 50 requests per second with a burst of 100 and 20 sockets per client address,
// so sixteen users with two sockets each is as many as one address can hold.
//
// Registration and login are limited per address (five per ten minutes, ten per minute), which one
// client address would exhaust at once, so the run needs them relaxed:
// `make concurrency-test` does that with docker-compose.load.yml and restores them afterwards.
// Without CONCURRENCY_TEST=1 the test is skipped.

import (
	"encoding/json"
	"fmt"
	"math/rand"
	"net/http"
	"os"
	"os/exec"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

const (
	loadUsers = 16
	seatsFree = 3 // each of the two rooms has a host and three free seats
)

// --- Measurements ----------------------------------------------------------------------------

type tally struct {
	mu        sync.Mutex
	statuses  map[string]map[int]int
	latencies map[string][]time.Duration
	fiveXX    []string
	transport []string
}

var load = &tally{statuses: map[string]map[int]int{}, latencies: map[string][]time.Duration{}}

// call sends one request through the ingress and records it under a phase.
func call(phase, method, path, cookie string, body any, header map[string]string) (int, string) {
	started := time.Now()
	status, out, _ := api(method, path, cookie, body, header)
	elapsed := time.Since(started)
	load.mu.Lock()
	defer load.mu.Unlock()
	if load.statuses[phase] == nil {
		load.statuses[phase] = map[int]int{}
	}
	load.statuses[phase][status]++
	load.latencies[phase] = append(load.latencies[phase], elapsed)
	switch {
	case status == 0:
		load.transport = append(load.transport, fmt.Sprintf("%s %s %s: %s", phase, method, path, out))
	case status >= 500:
		load.fiveXX = append(load.fiveXX, fmt.Sprintf("%s %s %s: %d %s", phase, method, path, status, out))
	}

	return status, out
}

func percentile(sorted []time.Duration, p float64) time.Duration {
	if len(sorted) == 0 {
		return 0
	}

	return sorted[int(float64(len(sorted)-1)*p)]
}

func (l *tally) report(t *testing.T, took time.Duration) {
	l.mu.Lock()
	defer l.mu.Unlock()
	phases := make([]string, 0, len(l.statuses))
	total := 0
	for phase, byStatus := range l.statuses {
		phases = append(phases, phase)
		for _, n := range byStatus {
			total += n
		}
	}
	sort.Strings(phases)
	t.Logf("concurrency run: %d users, %d requests in %s (%.1f requests/s on average)", loadUsers, total, took.Round(time.Millisecond), float64(total)/took.Seconds())
	t.Logf("%-14s %9s %9s %9s %9s  statuses", "phase", "requests", "p50", "p95", "max")
	for _, phase := range phases {
		lat := append([]time.Duration(nil), l.latencies[phase]...)
		sort.Slice(lat, func(i, j int) bool { return lat[i] < lat[j] })
		codes := make([]string, 0)
		keys := make([]int, 0)
		for code := range l.statuses[phase] {
			keys = append(keys, code)
		}
		sort.Ints(keys)
		for _, code := range keys {
			codes = append(codes, fmt.Sprintf("%d x%d", code, l.statuses[phase][code]))
		}
		t.Logf("%-14s %9d %9s %9s %9s  %s", phase, len(lat), percentile(lat, 0.5).Round(time.Millisecond),
			percentile(lat, 0.95).Round(time.Millisecond), percentile(lat, 1).Round(time.Millisecond), strings.Join(codes, ", "))
	}
}

// --- Helpers ---------------------------------------------------------------------------------

type player struct {
	session
	room int64 // the room it holds a seat in, 0 for none
}

var (
	roomIDPattern   = regexp.MustCompile(`"room_id":(\d+)`)
	activeRoomRegex = regexp.MustCompile(`"active_room_id":(\d+|null)`)
	requestIDRegex  = regexp.MustCompile(`"request_id":(\d+)`)
)

// everyone runs fn(i) for i in [0, n) at the same moment and waits for all of them.
func everyone(n int, fn func(i int)) {
	start := make(chan struct{})
	var done sync.WaitGroup
	for i := 0; i < n; i++ {
		done.Add(1)
		go func() {
			defer done.Done()
			<-start
			fn(i)
		}()
	}
	close(start)
	done.Wait()
}

func register(phase, username, email string) (session, int, string) {
	started := time.Now()
	status, body, cookies := api("POST", "/api/v1/auth/register", "", map[string]string{
		"username": username, "email": email, "password": passwordFor}, nil)
	load.mu.Lock()
	if load.statuses[phase] == nil {
		load.statuses[phase] = map[int]int{}
	}
	load.statuses[phase][status]++
	load.latencies[phase] = append(load.latencies[phase], time.Since(started))
	if status >= 500 || status == 0 {
		load.fiveXX = append(load.fiveXX, fmt.Sprintf("%s register: %d %s", phase, status, body))
	}
	load.mu.Unlock()
	s := session{name: username, session: cookies["ft_session"], refresh: cookies["ft_refresh"]}
	if m := userIDPattern.FindStringSubmatch(body); m != nil {
		s.userID, _ = strconv.ParseInt(m[1], 10, 64)
	}

	return s, status, body
}

type roomSnapshot struct {
	Data struct {
		PlayerCount int `json:"player_count"`
		MaxPlayers  int `json:"max_players"`
		Players     []struct {
			UserID int64 `json:"user_id"`
		} `json:"players"`
	} `json:"data"`
}

func snapshot(t *testing.T, who session, room int64) roomSnapshot {
	t.Helper()
	status, body := call("check", "GET", fmt.Sprintf("/api/v2/rooms/%d", room), who.cookie(), nil, nil)
	if status != 200 {
		t.Fatalf("room %d snapshot as %s: %d %s", room, who.name, status, body)
	}
	var s roomSnapshot
	if err := json.Unmarshal([]byte(body), &s); err != nil {
		t.Fatalf("room %d snapshot is not JSON: %v: %s", room, err, body)
	}

	return s
}

func activeRoom(who session) string {
	_, body := call("check", "GET", "/api/v1/auth/session", who.cookie(), nil, nil)
	if m := activeRoomRegex.FindStringSubmatch(body); m != nil {
		return m[1]
	}

	return "?"
}

func eventuallyTrue(within time.Duration, check func() bool) bool {
	deadline := time.Now().Add(within)
	for time.Now().Before(deadline) {
		if check() {
			return true
		}
		time.Sleep(500 * time.Millisecond)
	}

	return check()
}

// --- The test --------------------------------------------------------------------------------

func TestConcurrentUsers(t *testing.T) {
	if os.Getenv("CONCURRENCY_TEST") != "1" {
		t.Skip("set CONCURRENCY_TEST=1 (make concurrency-test relaxes the registration and login limits first)")
	}
	began := time.Now()
	logsFrom := began.UTC().Format(time.RFC3339)
	tag := rand.Intn(900000) + 100000
	players := make([]*player, loadUsers)

	t.Run("1a. four registrations race for one e-mail address: one wins, the others are refused cleanly", func(t *testing.T) {
		name := fmt.Sprintf("dup_%d", tag)
		var mu sync.Mutex
		created, refused := 0, 0
		everyone(4, func(i int) {
			_, status, body := register("register-dup", fmt.Sprintf("%s_%d", name, i), name+"@example.com")
			mu.Lock()
			defer mu.Unlock()
			switch {
			case status == 201:
				created++
			case status == 409 && strings.Contains(body, "EMAIL_TAKEN"):
				refused++
			default:
				t.Errorf("a racing registration was answered %d %s, want 201 or 409 EMAIL_TAKEN", status, body)
			}
		})
		if created != 1 || refused != 3 {
			t.Errorf("created %d and refused %d, want exactly one account and three refusals", created, refused)
		}
	})

	t.Run("1b. sixteen users register at the same moment", func(t *testing.T) {
		everyone(loadUsers, func(i int) {
			name := fmt.Sprintf("ld_%d_%d", i, tag)
			s, status, body := register("register", name, name+"@example.com")
			if status != 201 || s.session == "" {
				t.Errorf("user %d: register answered %d %s", i, status, body)
				return
			}
			players[i] = &player{session: s}
		})
		ids := map[int64]bool{}
		for i, p := range players {
			if p == nil {
				t.Fatalf("user %d was not created: the rest of the run needs all of them", i)
			}
			if ids[p.userID] {
				t.Errorf("user id %d was handed out twice", p.userID)
			}
			ids[p.userID] = true
		}
	})
	if t.Failed() {
		load.report(t, time.Since(began))
		t.FailNow()
	}

	var roomA, roomB int64
	t.Run("2. two rooms with three free seats each, fourteen users try to join both at the same moment", func(t *testing.T) {
		create := func(host *player) int64 {
			status, body := call("create-room", "POST", "/api/v2/rooms", host.cookie(), map[string]int{"max_players": 4}, nil)
			m := roomIDPattern.FindStringSubmatch(body)
			if status != 201 || m == nil {
				t.Fatalf("create room as %s: %d %s", host.name, status, body)
			}
			id, _ := strconv.ParseInt(m[1], 10, 64)
			host.room = id

			return id
		}
		roomA, roomB = create(players[0]), create(players[1])

		var mu sync.Mutex
		joined := map[int]int64{}    // user index to the room it got a seat in
		outcomes := map[string]int{} // every non-201 answer by error code
		everyone(2*(loadUsers-2), func(k int) {
			i, room := 2+k/2, roomA
			if k%2 == 1 {
				room = roomB
			}
			status, body := call("join-room", "POST", fmt.Sprintf("/api/v2/rooms/%d/members", room), players[i].cookie(), map[string]any{}, nil)
			mu.Lock()
			defer mu.Unlock()
			if status == 201 {
				if previous, twice := joined[i]; twice {
					t.Errorf("user %d got a seat in room %d and in room %d", i, previous, room)
				}
				joined[i] = room
				return
			}
			code := "?"
			if m := regexp.MustCompile(`"code":"([A-Z_]+)"`).FindStringSubmatch(body); m != nil {
				code = m[1]
			}
			outcomes[fmt.Sprintf("%d %s", status, code)]++
			if status != 409 || (code != "ROOM_FULL" && code != "ALREADY_IN_ROOM") {
				t.Errorf("a join was answered %d %s, want 201, 409 ROOM_FULL or 409 ALREADY_IN_ROOM", status, body)
			}
		})
		for i, room := range joined {
			players[i].room = room
		}
		t.Logf("seats taken: %d; refusals: %v", len(joined), outcomes)
		if len(joined) != 2*seatsFree {
			t.Errorf("%d users got a seat, want exactly %d (every free seat taken once, none twice)", len(joined), 2*seatsFree)
		}
		for _, room := range []int64{roomA, roomB} {
			host := players[0]
			if room == roomB {
				host = players[1]
			}
			snap := snapshot(t, host.session, room)
			if snap.Data.PlayerCount != 4 || len(snap.Data.Players) != 4 {
				t.Errorf("room %d holds %d players (%d listed), want exactly its capacity of 4", room, snap.Data.PlayerCount, len(snap.Data.Players))
			}
		}
		for i, p := range players {
			want := "null"
			if p.room != 0 {
				want = strconv.FormatInt(p.room, 10)
			}
			if got := activeRoom(p.session); got != want {
				t.Errorf("user %d: active_room_id is %s, want %s", i, got, want)
			}
		}
	})

	seated := []*player{}
	for _, p := range players {
		if p.room != 0 {
			seated = append(seated, p)
		}
	}
	sockets := map[*player][]*sock{}
	var socketsMu sync.Mutex
	t.Run("3. every seated user opens a room socket and a notification socket at the same moment", func(t *testing.T) {
		everyone(len(seated), func(i int) {
			p := seated[i]
			for _, path := range []string{fmt.Sprintf("%s%d", roomPrefix, p.room), notifications} {
				s, status, code := dial(path, p.cookie(), base, nil)
				if s == nil {
					t.Errorf("%s as %s: handshake refused %d %s", path, p.name, status, code)
					continue
				}
				if path == notifications {
					select {
					case <-s.frames:
					case <-time.After(6 * time.Second):
						t.Errorf("%s as %s: no notifications.ready within 6s", path, p.name)
					}
				} else {
					// The room socket's first room.state frame needs room events, which are not delivered
					// until the RabbitMQ topology exists (#89, #189): the contract's admission is what is
					// checked here, and that the gateway keeps the socket open.
					select {
					case <-s.done:
						t.Errorf("%s as %s: closed right after admission (%v)", path, p.name, s.err)
					case <-time.After(500 * time.Millisecond):
					}
				}
				socketsMu.Lock()
				sockets[p] = append(sockets[p], s)
				socketsMu.Unlock()
			}
		})
		for p, list := range sockets {
			if len(list) != 2 {
				t.Errorf("%s holds %d sockets, want 2", p.name, len(list))
			}
		}
	})
	defer func() {
		for _, list := range sockets {
			for _, s := range list {
				s.close()
			}
		}
	}()

	t.Run("4. eight pairs send each other a friend request at the same moment", func(t *testing.T) {
		pairs := loadUsers / 2
		type sent struct {
			status int
			id     string
		}
		results := make([][2]sent, pairs)
		everyone(2*pairs, func(k int) {
			pair, side := k/2, k%2
			from, to := players[2*pair+side], players[2*pair+1-side]
			status, body := call("friend-request", "POST", "/api/v1/friends/requests", from.cookie(), map[string]int64{"user_id": to.userID}, nil)
			id := ""
			if m := requestIDRegex.FindStringSubmatch(body); m != nil {
				id = m[1]
			}
			results[pair][side] = sent{status, id}
			if status != 201 && !(status == 409 && strings.Contains(body, "REQUEST_ALREADY_RECEIVED")) {
				t.Errorf("pair %d side %d: friend request answered %d %s, want 201 or 409 REQUEST_ALREADY_RECEIVED", pair, side, status, body)
			}
		})
		for pair, r := range results {
			created := 0
			for side := 0; side < 2; side++ {
				if r[side].status == 201 {
					created++
				}
			}
			if created == 0 {
				t.Errorf("pair %d: no request was created at all", pair)
				continue
			}
			if created == 2 {
				t.Errorf("pair %d: both requests were created, so two pending requests exist between the same two users", pair)
			}
			// The side whose request exists is accepted by the other user.
			for side := 0; side < 2; side++ {
				if r[side].status != 201 {
					continue
				}
				accepter := players[2*pair+1-side]
				if status, body := call("friend-accept", "POST", "/api/v1/friends/requests/"+r[side].id+"/accept", accepter.cookie(), nil, nil); status != 200 {
					t.Errorf("pair %d: accepting request %s answered %d %s", pair, r[side].id, status, body)
				}
			}
			a, b := players[2*pair], players[2*pair+1]
			for _, side := range [][2]*player{{a, b}, {b, a}} {
				_, body := call("check", "GET", "/api/v1/friends?limit=50&offset=0", side[0].cookie(), nil, nil)
				if n := strings.Count(body, fmt.Sprintf(`"user_id":%d`, side[1].userID)); n != 1 {
					t.Errorf("pair %d: %s lists %s %d times, want exactly once", pair, side[0].name, side[1].name, n)
				}
			}
		}
	})

	t.Run("5. four seated users delete their accounts at the same moment, holding sockets and seats", func(t *testing.T) {
		victims := seated[:4]
		survivors := seated[4:]
		before := map[int64]int{}
		for _, p := range victims {
			before[p.room] = 0
		}
		everyone(len(victims), func(i int) {
			p := victims[i]
			if status, body := call("delete-account", "DELETE", "/api/v1/users/me", p.cookie(), map[string]string{"confirm_username": p.name}, nil); status != 204 {
				t.Errorf("%s: account deletion answered %d %s, want 204", p.name, status, body)
			}
		})
		started := time.Now()
		for _, p := range victims {
			if !eventuallyTrue(60*time.Second, func() bool {
				status, _ := call("check", "GET", "/api/v1/auth/session", p.cookie(), nil, nil)
				return status == 401
			}) {
				t.Errorf("%s: the session still works 60s after the deletion", p.name)
			}
		}
		for _, p := range victims {
			for n, s := range sockets[p] {
				select {
				case <-s.done:
				case <-time.After(30 * time.Second):
					t.Errorf("%s: socket %d is still open 30s after the deletion", p.name, n)
				}
			}
		}
		for _, p := range victims {
			p := p
			if !eventuallyTrue(60*time.Second, func() bool {
				status, _ := call("check", "GET", fmt.Sprintf("/api/v1/users/%d", survivors[0].userID), survivors[0].cookie(), nil, nil)
				other, _ := call("check", "GET", fmt.Sprintf("/api/v1/users/%d", p.userID), survivors[0].cookie(), nil, nil)
				return status == 200 && other == 404
			}) {
				t.Errorf("%s: the profile is still served 60s after the deletion", p.name)
			}
		}
		t.Logf("deleted accounts lost session, sockets and profile after %s", time.Since(started).Round(100*time.Millisecond))

		// Seats: each room shrinks by the number of its deleted members, and host moves on.
		gone := map[int64]int{}
		for _, p := range victims {
			gone[p.room]++
		}
		for room, n := range gone {
			var observer *player
			for _, s := range survivors {
				if s.room == room {
					observer = s
					break
				}
			}
			if observer == nil {
				continue // every member of that room was deleted: the room closes
			}
			want := 4 - n
			if !eventuallyTrue(60*time.Second, func() bool {
				status, body := call("check", "GET", fmt.Sprintf("/api/v2/rooms/%d", room), observer.cookie(), nil, nil)
				var s roomSnapshot
				return status == 200 && json.Unmarshal([]byte(body), &s) == nil && s.Data.PlayerCount == want
			}) {
				t.Errorf("room %d did not shrink to %d players after %d deleted members", room, want, n)
			}
		}
		for _, p := range survivors {
			if status, body := call("check", "GET", "/api/v1/auth/session", p.cookie(), nil, nil); status != 200 {
				t.Errorf("survivor %s lost the session: %d %s", p.name, status, body)
			}
			for n, s := range sockets[p] {
				select {
				case <-s.done:
					t.Errorf("survivor %s: socket %d was closed (%v)", p.name, n, s.err)
				default:
				}
			}
		}
	})

	t.Run("5b. after a deletion: cookies cleared, credentials dead, name and e-mail free again with a new id", func(t *testing.T) {
		name := fmt.Sprintf("del_%d", tag)
		email := name + "@example.com"
		owner, status, body := register("delete-identity", name, email)
		if status != 201 || owner.session == "" {
			t.Fatalf("register %s: %d %s", name, status, body)
		}

		if status, body := call("delete-identity", "DELETE", "/api/v1/users/me", owner.cookie(), map[string]string{"confirm_username": name + "_x"}, map[string]string{"Origin": base}); status != 422 || errorCodeOf(body) != "CONFIRMATION_MISMATCH" {
			t.Errorf("deletion with a wrong confirmation: %d %s, want 422 CONFIRMATION_MISMATCH", status, body)
		}
		if status, body := call("delete-identity", "GET", "/api/v1/auth/session", owner.cookie(), nil, nil); status != 200 {
			t.Fatalf("a refused deletion must leave the account alone, the session answered %d %s", status, body)
		}

		// The cookie attributes are the point here, so this request is made by hand.
		req, _ := http.NewRequest("DELETE", base+"/api/v1/users/me", strings.NewReader(fmt.Sprintf(`{"confirm_username":%q}`, strings.ToUpper(name))))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Origin", base)
		req.Header.Set("Cookie", owner.cookie()+"; ft_refresh="+owner.refresh)
		resp, err := client.Do(req)
		if err != nil {
			t.Fatalf("delete account: %v", err)
		}
		resp.Body.Close()
		if resp.StatusCode != 204 {
			t.Fatalf("delete account (confirmation in another letter case): %d, want 204", resp.StatusCode)
		}
		cleared := map[string]string{}
		for _, c := range resp.Cookies() {
			if c.Value == "" && (c.MaxAge < 0 || (!c.Expires.IsZero() && c.Expires.Before(time.Now()))) {
				cleared[c.Name] = c.Path
			}
		}
		for cookie, path := range map[string]string{"ft_session": "/", "ft_refresh": "/api/v1/auth/refresh"} {
			if got, ok := cleared[cookie]; !ok || got != path {
				t.Errorf("the 204 must clear %s on Path=%s; Set-Cookie headers: %q", cookie, path, resp.Header.Values("Set-Cookie"))
			}
		}

		if status, body := call("delete-identity", "GET", "/api/v1/auth/session", owner.cookie(), nil, nil); status != 401 {
			t.Errorf("the deleted account's session: %d %s, want 401", status, body)
		}
		if status, body, _ := api("POST", "/api/v1/auth/refresh", "ft_refresh="+owner.refresh, nil, map[string]string{"Origin": base}); status != 401 {
			t.Errorf("the deleted account's refresh token: %d %s, want 401", status, body)
		}
		if status, body := call("delete-identity", "POST", "/api/v1/auth/login", "", map[string]string{"email": email, "password": passwordFor}, nil); status != 401 || errorCodeOf(body) != "INVALID_CREDENTIALS" {
			t.Errorf("login to the deleted account: %d %s, want 401 INVALID_CREDENTIALS", status, body)
		}

		again, status, body := register("delete-identity", name, email)
		if status != 201 || again.session == "" {
			t.Fatalf("registering the deleted account's username and e-mail again: %d %s, want 201", status, body)
		}
		if again.userID <= owner.userID {
			t.Errorf("the new account got user_id %d, want one greater than the deleted %d: an id is never reassigned", again.userID, owner.userID)
		}
		if status, body := call("delete-identity", "GET", fmt.Sprintf("/api/v1/users/%d", owner.userID), again.cookie(), nil, nil); status != 404 {
			t.Errorf("the deleted user's profile: %d %s, want 404 (it must not come back)", status, body)
		}
		if status, body := call("delete-identity", "GET", "/api/v1/users/me", again.cookie(), nil, nil); status != 200 || !strings.Contains(body, fmt.Sprintf(`"user_id":%d`, again.userID)) || !strings.Contains(body, fmt.Sprintf(`"username":%q`, name)) {
			t.Errorf("the new account's own profile: %d %s, want user %d named %s", status, body, again.userID, name)
		}
	})

	t.Run("6. nothing failed on the server side", func(t *testing.T) {
		load.mu.Lock()
		five, transport := append([]string(nil), load.fiveXX...), append([]string(nil), load.transport...)
		load.mu.Unlock()
		for _, line := range five {
			t.Errorf("a request was answered with a 5xx: %s", line)
		}
		for _, line := range transport {
			t.Errorf("a request got no answer: %s", line)
		}
		out, err := exec.Command("docker", "compose", "ps", "--format", "{{.Service}} {{.State}}").Output()
		if err == nil {
			for _, line := range strings.Split(strings.TrimSpace(string(out)), "\n") {
				if strings.Contains(line, "restarting") || strings.Contains(line, "exited") && !strings.Contains(line, "migrate") {
					t.Errorf("container not running: %s", line)
				}
			}
		}
		logs, _ := exec.Command("docker", "compose", "logs", "--no-color", "--since", logsFrom).CombinedOutput()
		text := string(logs)
		t.Logf("service logs during the run: %d ERROR records, %d WARN records, %d panics", strings.Count(text, `"level":"ERROR"`), strings.Count(text, `"level":"WARN"`),
			strings.Count(text, "panic:")+strings.Count(text, `"msg":"http_panic"`))
		if n := strings.Count(text, "panic:") + strings.Count(text, `"msg":"http_panic"`); n != 0 {
			t.Errorf("%d panics were logged during the run", n)
		}
	})

	load.report(t, time.Since(began))
}
