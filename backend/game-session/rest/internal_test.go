package rest_test

import (
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"game-session/postgres"
	"game-session/rest"
	"game-session/roomaction"
	"game-session/service"
	"game-session/websocketprotocol"
)

func newInternalServers(t *testing.T) (public *httptest.Server, internal *httptest.Server) {
	t.Helper()
	dsn := os.Getenv("GS_DB")
	if dsn == "" {
		t.Skip("GS_DB not set")
	}
	store, err := postgres.Open(dsn)
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	if err := store.ResetForTests(); err != nil {
		t.Fatalf("reset: %v", err)
	}
	svc := service.NewRoomService(placeholderProfiles{}, nil)
	actions := roomaction.New(svc, placeholderProfiles{})
	handler := rest.NewHandler(svc, actions, websocketprotocol.NewCommandHandler(actions, store), store, slog.New(slog.NewTextHandler(io.Discard, nil)))
	access := rest.NewServiceAccessCheck(
		map[string][]string{"user-service": {"secret"}, "auth-service": {"auth-secret"}, "game-gateway": {"gateway-secret"}},
		map[string][]string{"user-service": {"account.cleanup"}, "auth-service": {"session.departure"}, "game-gateway": {"room.socket"}},
	)
	public = httptest.NewServer(handler.Routes(bffAccess()))
	internal = httptest.NewServer(handler.InternalRoutes(access))
	t.Cleanup(public.Close)
	t.Cleanup(internal.Close)
	return public, internal
}

func cleanupUser(t *testing.T, internal *httptest.Server, userID string) int {
	t.Helper()
	req, _ := http.NewRequest(http.MethodPut, internal.URL+"/internal/v1/account-cleanups/6b1f0c2e-9a4d-4c7e-8f3b-2d5e7a9c1b40", strings.NewReader(`{"user_id": `+userID+`}`))
	req.Header.Set("Authorization", "Bearer secret")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("cleanup: %v", err)
	}
	resp.Body.Close()
	return resp.StatusCode
}

func TestAccountCleanupRemovesMember(t *testing.T) {
	public, internal := newInternalServers(t)

	status, payload := call(t, public, "POST", "/api/v2/rooms", "42", `{"max_players": 4}`)
	if status != http.StatusCreated {
		t.Fatalf("create: want 201, got %d %v", status, payload)
	}
	roomID := itoa(int64(data(payload)["room_id"].(float64)))
	if status, payload = call(t, public, "POST", "/api/v2/rooms/"+roomID+"/members", "43", ""); status != http.StatusCreated {
		t.Fatalf("join: want 201, got %d %v", status, payload)
	}

	if status := cleanupUser(t, internal, "43"); status != http.StatusCreated {
		t.Fatalf("cleanup: want 201, got %d", status)
	}
	if status, payload = call(t, public, "GET", "/api/v2/rooms/"+roomID, "43", ""); status != http.StatusForbidden {
		t.Fatalf("snapshot after cleanup: want 403, got %d %v", status, payload)
	}
}

func TestJoinAfterAccountCleanup(t *testing.T) {
	public, internal := newInternalServers(t)

	status, payload := call(t, public, "POST", "/api/v2/rooms", "42", `{"max_players": 4}`)
	if status != http.StatusCreated {
		t.Fatalf("create: want 201, got %d %v", status, payload)
	}
	roomID := itoa(int64(data(payload)["room_id"].(float64)))

	if status := cleanupUser(t, internal, "43"); status != http.StatusCreated {
		t.Fatalf("cleanup: want 201, got %d", status)
	}
	if status, payload = call(t, public, "POST", "/api/v2/rooms/"+roomID+"/members", "43", ""); status != http.StatusUnauthorized {
		t.Fatalf("join after cleanup: want 401, got %d %v", status, payload)
	}
}

func TestSessionDepartureRemovesMember(t *testing.T) {
	public, internal := newInternalServers(t)

	status, payload := call(t, public, "POST", "/api/v2/rooms", "42", `{"max_players": 4}`)
	if status != http.StatusCreated {
		t.Fatalf("create: want 201, got %d %v", status, payload)
	}
	roomID := itoa(int64(data(payload)["room_id"].(float64)))
	if status, payload = call(t, public, "POST", "/api/v2/rooms/"+roomID+"/members", "43", ""); status != http.StatusCreated {
		t.Fatalf("join: want 201, got %d %v", status, payload)
	}

	req, _ := http.NewRequest(http.MethodPut, internal.URL+"/internal/v1/session-departures/3f9b2c71-5d4e-4a86-9c1b-7e2a6d0f8b53", strings.NewReader(`{"user_id": 43}`))
	req.Header.Set("Authorization", "Bearer auth-secret")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("departure: %v", err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("departure: want 201, got %d", resp.StatusCode)
	}
	if status, payload = call(t, public, "GET", "/api/v2/rooms/"+roomID, "43", ""); status != http.StatusForbidden {
		t.Fatalf("snapshot after departure: want 403, got %d %v", status, payload)
	}
	if status, payload = call(t, public, "POST", "/api/v2/rooms/"+roomID+"/members", "43", ""); status != http.StatusCreated {
		t.Fatalf("join again after logout: want 201, got %d %v", status, payload)
	}
}

func TestInternalHealthNeedsNoCredential(t *testing.T) {
	_, internal := newInternalServers(t)

	for _, path := range []string{"/healthz", "/readyz"} {
		resp, err := http.Get(internal.URL + path)
		if err != nil {
			t.Fatalf("%s: %v", path, err)
		}
		resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("%s without a credential: want 200, got %d", path, resp.StatusCode)
		}
	}
	// The room routes on the same listener still want one.
	resp, err := http.Get(internal.URL + "/internal/v1/memberships/1")
	if err != nil {
		t.Fatalf("membership: %v", err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("membership without a credential: want 401, got %d", resp.StatusCode)
	}
}

func gatewayCall(t *testing.T, internal *httptest.Server, method, path, body string) *http.Response {
	t.Helper()
	req, _ := http.NewRequest(method, internal.URL+path, strings.NewReader(body))
	req.Header.Set("Authorization", "Bearer gateway-secret")
	req.Header.Set("X-User-Id", "43")
	req.Header.Set("X-Session-Id", "3f9b2c71-5d4e-4a86-9c1b-7e2a6d0f8b53")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("%s %s: %v", method, path, err)
	}
	return resp
}

func TestGatewayCallsRoundTrip(t *testing.T) {
	public, internal := newInternalServers(t)

	status, payload := call(t, public, "POST", "/api/v2/rooms", "42", `{"max_players": 4}`)
	if status != http.StatusCreated {
		t.Fatalf("create: want 201, got %d %v", status, payload)
	}
	roomID := itoa(int64(data(payload)["room_id"].(float64)))
	if status, payload = call(t, public, "POST", "/api/v2/rooms/"+roomID+"/members", "43", ""); status != http.StatusCreated {
		t.Fatalf("join: want 201, got %d %v", status, payload)
	}

	resp := gatewayCall(t, internal, http.MethodPut, "/internal/v1/rooms/"+roomID+"/connections/43", "")
	resp.Body.Close()
	if resp.StatusCode != http.StatusNoContent {
		t.Fatalf("socket opened: want 204, got %d", resp.StatusCode)
	}
	resp = gatewayCall(t, internal, http.MethodDelete, "/internal/v1/room-connections", "")
	resp.Body.Close()
	if resp.StatusCode != http.StatusNoContent {
		t.Fatalf("gateway started: want 204, got %d", resp.StatusCode)
	}
	resp = gatewayCall(t, internal, http.MethodPost, "/internal/v1/rooms/"+roomID+"/commands", `{"type":"room.role.select","request_id":"r1","payload":{"team":"RED","role":"OPERATIVE"}}`)
	var result map[string]any
	json.NewDecoder(resp.Body).Decode(&result)
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK || data(result)["reply"].(map[string]any)["type"] != "ack" {
		t.Fatalf("command: want 200 with ack, got %d %v", resp.StatusCode, result)
	}

	resp = gatewayCall(t, internal, http.MethodDelete, "/internal/v1/rooms/"+roomID+"/connections/43", "")
	resp.Body.Close()
	if resp.StatusCode != http.StatusNoContent {
		t.Fatalf("last socket closed: want 204, got %d", resp.StatusCode)
	}
}
