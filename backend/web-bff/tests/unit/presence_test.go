package unit_test

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/melmut-42/ft_transcendence/backend/shared/config"
	"github.com/melmut-42/ft_transcendence/backend/shared/privateclient"
	"github.com/melmut-42/ft_transcendence/backend/web-bff/internal/presence"
)

// fakePresence answers from online, or fails with err. It records the ids it
// was asked for.
type fakePresence struct {
	mu     sync.Mutex
	online map[int64]bool
	err    error
	asked  [][]int64
}

func (f *fakePresence) Read(_ context.Context, ids []int64) (map[int64]bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.asked = append(f.asked, slices.Clone(ids))
	if f.err != nil {
		return nil, f.err
	}
	out := map[int64]bool{}
	for _, id := range ids {
		out[id] = f.online[id]
	}
	return out, nil
}

func (f *fakePresence) set(online map[int64]bool, err error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.online, f.err, f.asked = online, err, nil
}

func (f *fakePresence) calls() [][]int64 {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.asked)
}

func (h *harness) answerGame(handler http.HandlerFunc) {
	h.gameMu.Lock()
	h.gameHandler = handler
	h.gameMu.Unlock()
}

func gameReply(status int, body string) http.HandlerFunc {
	return func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_, _ = w.Write([]byte(body))
	}
}

// The snapshot carries more than members; none of it may reach the response.
const roomSnapshot = `{"data":{"room_id":1001,"players":[{"user_id":43,"username":"b"},{"user_id":42,"username":"a"}],` +
	`"game":{"board":[{"word":"APPLE","color":"RED"}]}}}`

// TestRoomPresence checks the composed route.
//
// Expected output: Game Session is asked for the snapshot as the session's user
// with no cookie; User Service is asked for the members in ascending order;
// the answer lists exactly those members, ascending, with is_online and
// nothing else from the snapshot.
func TestRoomPresence(t *testing.T) {
	h := newHarness(t)
	h.answerGame(gameReply(http.StatusOK, roomSnapshot))
	h.presence.set(map[int64]bool{42: true, 43: false}, nil)

	rec := h.do(t, http.MethodGet, "/api/v2/rooms/1001/presence", "", map[string]string{
		"Cookie": "ft_session=" + validCookie, "X-User-Id": "7",
	})
	if rec.Code != http.StatusOK {
		t.Fatalf("status %d body %s, want 200", rec.Code, rec.Body.String())
	}
	if got, want := strings.TrimSpace(rec.Body.String()), `{"data":{"members":[{"user_id":42,"is_online":true},{"user_id":43,"is_online":false}]}}`; got != want {
		t.Fatalf("body %s, want %s", got, want)
	}
	req, _, _ := h.game.snapshot()
	if req.URL.Path != "/api/v2/rooms/1001" || req.Method != http.MethodGet {
		t.Fatalf("Game Session got %s %s, want GET /api/v2/rooms/1001", req.Method, req.URL.Path)
	}
	if req.Header.Get("Authorization") != "Bearer "+gameCredential {
		t.Fatalf("Game Session Authorization = %q, want the BFF's credential", req.Header.Get("Authorization"))
	}
	if req.Header.Get("X-User-Id") != "42" || req.Header.Get("Cookie") != "" || req.Header.Get("X-Request-ID") == "" {
		t.Fatalf("Game Session headers: X-User-Id=%q Cookie=%q X-Request-ID=%q, want the session's user 42, no cookie and a request id",
			req.Header.Get("X-User-Id"), req.Header.Get("Cookie"), req.Header.Get("X-Request-ID"))
	}
	if calls := h.presence.calls(); len(calls) != 1 || !slices.Equal(calls[0], []int64{42, 43}) {
		t.Fatalf("presence asked %v, want [[42 43]]", calls)
	}
}

// TestRoomPresenceRefusals checks that Game Session decides access.
//
// Expected output: Game Session's 403, 404 and 422 are returned unchanged and
// User Service is not asked; with no session neither service is asked.
func TestRoomPresenceRefusals(t *testing.T) {
	h := newHarness(t)
	for _, tt := range []struct {
		status int
		body   string
	}{
		{http.StatusForbidden, `{"error":{"code":"NOT_ROOM_MEMBER","message":"Not a member.","details":{}}}`},
		{http.StatusNotFound, `{"error":{"code":"ROOM_NOT_FOUND","message":"No room.","details":{}}}`},
		{http.StatusUnprocessableEntity, `{"error":{"code":"VALIDATION_ERROR","message":"Bad id.","details":{"field":"room_id"}}}`},
	} {
		h.answerGame(gameReply(tt.status, tt.body))
		h.presence.set(nil, nil)
		rec := h.do(t, http.MethodGet, "/api/v2/rooms/1001/presence", "", sessionCookie(validCookie))
		if rec.Code != tt.status || strings.TrimSpace(rec.Body.String()) != tt.body {
			t.Errorf("Game Session %d: BFF answered %d %s, want it unchanged", tt.status, rec.Code, rec.Body.String())
		}
		if calls := h.presence.calls(); len(calls) != 0 {
			t.Errorf("Game Session %d: presence was asked %v", tt.status, calls)
		}
	}

	_, _, before := h.game.snapshot()
	rec := h.do(t, http.MethodGet, "/api/v2/rooms/1001/presence", "", nil)
	if rec.Code != http.StatusUnauthorized || errorCode(t, rec) != "UNAUTHORIZED" {
		t.Fatalf("no session: %d %s, want 401 UNAUTHORIZED", rec.Code, rec.Body.String())
	}
	if _, _, after := h.game.snapshot(); after != before || len(h.presence.calls()) != 0 {
		t.Fatal("a request with no session reached a service")
	}
}

// TestRoomPresenceUnavailable checks that no dependency failure becomes an
// answer.
//
// Expected output: 503 SERVICE_UNAVAILABLE when Game Session fails, answers
// something unusable, or User Service cannot give every member's presence.
func TestRoomPresenceUnavailable(t *testing.T) {
	h := newHarness(t)
	for name, tt := range map[string]struct {
		game     http.HandlerFunc
		presence error
	}{
		"Game Session 500":           {gameReply(http.StatusInternalServerError, `{"error":{"code":"INTERNAL_ERROR","message":"x","details":{}}}`), nil},
		"Game Session 401":           {gameReply(http.StatusUnauthorized, `{"error":{"code":"UNAUTHORIZED","message":"x","details":{}}}`), nil},
		"malformed snapshot":         {gameReply(http.StatusOK, `{"data":`), nil},
		"snapshot without members":   {gameReply(http.StatusOK, `{"data":{"players":[]}}`), nil},
		"User Service unavailable":   {gameReply(http.StatusOK, roomSnapshot), privateclient.ErrUnavailable},
		"User Service rejects us":    {gameReply(http.StatusOK, roomSnapshot), privateclient.ErrServiceRejected},
		"presence partially unknown": {gameReply(http.StatusOK, roomSnapshot), errors.New("presence: answer misses a requested user")},
	} {
		t.Run(name, func(t *testing.T) {
			h.answerGame(tt.game)
			h.presence.set(map[int64]bool{42: true, 43: true}, tt.presence)
			rec := h.do(t, http.MethodGet, "/api/v2/rooms/1001/presence", "", sessionCookie(validCookie))
			if rec.Code != http.StatusServiceUnavailable || errorCode(t, rec) != "SERVICE_UNAVAILABLE" {
				t.Fatalf("status %d body %s, want 503 SERVICE_UNAVAILABLE", rec.Code, rec.Body.String())
			}
		})
	}

	t.Run("Game Session unreachable", func(t *testing.T) {
		h.game.server.Close()
		rec := h.do(t, http.MethodGet, "/api/v2/rooms/1001/presence", "", sessionCookie(validCookie))
		if rec.Code != http.StatusServiceUnavailable || errorCode(t, rec) != "SERVICE_UNAVAILABLE" {
			t.Fatalf("status %d body %s, want 503 SERVICE_UNAVAILABLE", rec.Code, rec.Body.String())
		}
	})
}

// TestUserPresenceReader checks the call to User Service's private route.
//
// Expected output: one GET /internal/v1/presence with the BFF's credential and
// one user_id per member; an answer missing a member, a 503 and an unknown
// credential are errors, never a partial or offline answer.
func TestUserPresenceReader(t *testing.T) {
	var mu sync.Mutex
	var gotAuth, gotPath string
	var gotIDs []string
	reply := `{"data":{"presence":[{"user_id":42,"is_online":true},{"user_id":43,"is_online":false}]}}`
	status := http.StatusOK
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		gotAuth, gotPath, gotIDs = r.Header.Get("Authorization"), r.URL.Path, r.URL.Query()["user_id"]
		body, code := reply, status
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(code)
		_, _ = w.Write([]byte(body))
	}))
	t.Cleanup(server.Close)
	credential := strings.Repeat("u", 64)
	client, err := privateclient.New(privateclient.Config{BaseURL: server.URL, Credential: config.NewSecret(credential), Timeout: 2 * time.Second})
	if err != nil {
		t.Fatal(err)
	}
	reader := presence.NewUserReader(client)

	online, err := reader.Read(context.Background(), []int64{42, 43})
	if err != nil || !online[42] || online[43] || len(online) != 2 {
		t.Fatalf("Read = %v, %v; want 42 online and 43 offline", online, err)
	}
	if gotAuth != "Bearer "+credential || gotPath != "/internal/v1/presence" || !slices.Equal(gotIDs, []string{"42", "43"}) {
		t.Fatalf("User Service got credential sent=%t path=%q user_id=%v", gotAuth == "Bearer "+credential, gotPath, gotIDs)
	}

	for name, tt := range map[string]struct {
		status int
		body   string
		want   error
	}{
		"missing member":     {http.StatusOK, `{"data":{"presence":[{"user_id":42,"is_online":true}]}}`, nil},
		"no is_online":       {http.StatusOK, `{"data":{"presence":[{"user_id":42},{"user_id":43,"is_online":false}]}}`, nil},
		"unknown presence":   {http.StatusServiceUnavailable, `{"error":{"code":"SERVICE_UNAVAILABLE","message":"x","details":{}}}`, privateclient.ErrUnavailable},
		"credential refused": {http.StatusUnauthorized, `{"error":{"code":"SERVICE_UNAUTHENTICATED","message":"x","details":{}}}`, privateclient.ErrServiceRejected},
	} {
		t.Run(name, func(t *testing.T) {
			mu.Lock()
			reply, status = tt.body, tt.status
			mu.Unlock()
			online, err := reader.Read(context.Background(), []int64{42, 43})
			if err == nil || online != nil {
				t.Fatalf("Read = %v, %v; want an error and no answer", online, err)
			}
			if tt.want != nil && !errors.Is(err, tt.want) {
				t.Fatalf("Read error = %v, want %v", err, tt.want)
			}
		})
	}
}
