package rest_test

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"

	"game-session/rest"
)

func TestServiceAccessCheck(t *testing.T) {
	access := rest.NewServiceAccessCheck(
		map[string][]string{"auth-service": {"auth-secret"}},
		map[string][]string{"auth-service": {"membership.read"}},
	)
	router := gin.New()
	router.GET("/ping", access.RequireScope("membership.read"), func(c *gin.Context) {
		c.String(http.StatusOK, "pong")
	})

	// True password -> allowed
	w := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/ping", nil)
	req.Header.Set("Authorization", "Bearer auth-secret")
	router.ServeHTTP(w, req)
	if w.Code != http.StatusOK || w.Body.String() != "pong" {
		t.Fatalf("right token: got %d %q", w.Code, w.Body.String())
	}

	// None password -> forbidden
	w = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodGet, "/ping", nil)
	router.ServeHTTP(w, req)
	if w.Code != http.StatusUnauthorized {
		t.Fatalf("no token: got %d", w.Code)
	}
}

// TestServiceAccessCheckRotation checks a credential rotation and scopes.
//
// Expected output: during a rotation both the current and the previous
// credential of a caller are accepted with that caller's scopes; another
// caller's credential gets only its own scopes; an unknown credential, a
// prefix of a real one and a non-Bearer header are 401 SERVICE_UNAUTHENTICATED.
func TestServiceAccessCheckRotation(t *testing.T) {
	access := rest.NewServiceAccessCheck(
		map[string][]string{
			"auth-service": {"auth-current", "auth-previous"},
			"user-service": {"user-current"},
		},
		map[string][]string{"auth-service": {"membership.read"}, "user-service": {"account.cleanup"}},
	)
	router := gin.New()
	router.GET("/ping", access.RequireScope("membership.read"), func(c *gin.Context) {
		c.String(http.StatusOK, "pong")
	})

	for _, tt := range []struct {
		header string
		want   int
	}{
		{"Bearer auth-current", http.StatusOK},
		{"Bearer auth-previous", http.StatusOK},
		{"bearer auth-previous", http.StatusOK},
		{"Bearer user-current", http.StatusForbidden},
		{"Bearer auth-curren", http.StatusUnauthorized},
		{"Bearer auth-current-and-more", http.StatusUnauthorized},
		{"Bearer ", http.StatusUnauthorized},
		{"Basic auth-current", http.StatusUnauthorized},
		{"auth-current", http.StatusUnauthorized},
	} {
		w := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodGet, "/ping", nil)
		req.Header.Set("Authorization", tt.header)
		router.ServeHTTP(w, req)
		if w.Code != tt.want {
			t.Errorf("Authorization %q: got %d, want %d", tt.header, w.Code, tt.want)
		}
	}
}
