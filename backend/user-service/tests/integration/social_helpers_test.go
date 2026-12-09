package integration_test

import (
	"io"
	"log/slog"
	"net/http"
	"sort"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/melmut-42/ft_transcendence/backend/user-service/internal/controller"
	userpostgres "github.com/melmut-42/ft_transcendence/backend/user-service/internal/repository/postgres"
	"github.com/melmut-42/ft_transcendence/backend/user-service/internal/server"
	"github.com/melmut-42/ft_transcendence/backend/user-service/internal/service"
)

// socialHandler serves the friend request, friend and user search routes on pool.
func socialHandler(t *testing.T, pool *pgxpool.Pool) http.Handler {
	t.Helper()
	gin.SetMode(gin.TestMode)
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	avatars := service.AvatarURLs{}
	requests := service.NewFriendRequests(userpostgres.NewFriendRequests(testORM(pool)), avatars, service.NoPresence{})
	health := controller.NewHealth(service.NewHealth(userpostgres.NewHealth(pool)))
	return server.New("0", health, logger,
		controller.NewFriendRequests(requests, fakeSessions{}),
		controller.NewFriends(service.NewFriends(userpostgres.NewFriends(testORM(pool)), avatars, service.NoPresence{}), fakeSessions{}),
		controller.NewUserSearch(service.NewUserSearch(userpostgres.NewUserSearch(testORM(pool)), avatars), fakeSessions{})).Handler
}

// befriend makes from and to friends through a request and its acceptance.
func befriend(t *testing.T, handler http.Handler, from, to int64) {
	t.Helper()
	request := mustSend(t, handler, from, to)
	if response := friendCall(handler, http.MethodPost, resolvePath(request, "accept"), "", session(to)); response.status != http.StatusOK {
		t.Fatalf("accept = %d %s", response.status, response.raw)
	}
}

func payloadKeys(payload map[string]any) string {
	keys := make([]string, 0, len(payload))
	for key := range payload {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	return strings.Join(keys, ",")
}
