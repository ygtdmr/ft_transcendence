package main

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"game-session/config"
	"game-session/outboxrelay"
	"game-session/postgres"
	"game-session/profileevents"
	"game-session/publisher"
	"game-session/rest"
	"game-session/roomaction"
	"game-session/service"
	"game-session/userclient"
	"game-session/websocketprotocol"
	"game-session/worker"
	sharedconfig "github.com/ygtdmr/ft_transcendence/backend/shared/config"
	"github.com/ygtdmr/ft_transcendence/backend/shared/logging"
	"github.com/ygtdmr/ft_transcendence/backend/shared/rabbitmq"
)

// profileEventsQueue is the queue the broker topology declares for Game Session
// (deploy/rabbitmq/definitions.json): user.profile.updated from user.events.
const profileEventsQueue = "game-session.user-events"

func createServers(cfg config.Config, handler *rest.Handler, log *slog.Logger) (*http.Server, *http.Server) {
	serviceScopes := map[string][]string{
		"auth-service": {"membership.read", "session.departure"},
		"user-service": {"membership.read", "account.cleanup"},
		"game-gateway": {"room.socket"},
		"web-bff":      {"room.rest"},
	}
	if len(cfg.ServiceTokens) == 0 {
		log.Warn("no service credential files configured, every room and internal route will reject every caller")
	}
	access := rest.NewServiceAccessCheck(cfg.ServiceTokens, serviceScopes)
	server := &http.Server{
		Addr:              cfg.PublicAddress(),
		Handler:           handler.Routes(access),
		ReadHeaderTimeout: 5 * time.Second,
	}
	internal := &http.Server{
		Addr:              cfg.InternalAddress(),
		Handler:           handler.InternalRoutes(access),
		ReadHeaderTimeout: 5 * time.Second,
	}
	return server, internal
}

func startServer(server *http.Server, name string, log *slog.Logger, stop context.CancelFunc) {
	log.Info("starting HTTP server", "server", name, "addr", server.Addr)

	err := server.ListenAndServe()
	if err != nil && !errors.Is(err, http.ErrServerClosed) {
		log.Error("HTTP server failed", "server", name, "err", err)
		stop()
	}
}

func shutdownServer(server *http.Server, name string, log *slog.Logger, shutdownCtx context.Context) {
	err := server.Shutdown(shutdownCtx)
	if err != nil {
		log.Error("HTTP server shutdown failed, closing", "server", name, "err", err)
		if err := server.Close(); err != nil {
			log.Error("HTTP server close failed", "server", name, "err", err)
		}
	}
}

func shutdown(server, internalServer *http.Server, workerDone, relayDone, profilesDone <-chan struct{}, log *slog.Logger) {
	shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	shutdownServer(server, "public", log, shutdownCtx)
	shutdownServer(internalServer, "internal", log, shutdownCtx)

	select {
	case <-workerDone:
		log.Info("worker stopped")
	case <-shutdownCtx.Done():
		log.Error("worker shutdown timed out")
	}

	select {
	case <-relayDone:
		log.Info("outbox relay stopped")
	case <-shutdownCtx.Done():
		log.Error("outbox relay shutdown timed out")
	}

	select {
	case <-profilesDone:
		log.Info("profile event consumer stopped")
	case <-shutdownCtx.Done():
		log.Error("profile event consumer shutdown timed out")
	}
}

func main() {
	log, err := logging.New(logging.Config{Service: "game-session", Format: "json"}, os.Stdout)
	if err != nil {
		slog.Error("logger configuration failed", "err", err)
		os.Exit(1)
	}
	slog.SetDefault(log)

	// Connection URLs that carry a password arrive as files (NAME_FILE).
	if err := sharedconfig.FromFiles("DATABASE_URL", "RABBITMQ_URL"); err != nil {
		log.Error("config", "err", err)
		os.Exit(1)
	}
	cfg, err := config.Load()
	if err != nil {
		log.Error("config", "err", err)
		os.Exit(1)
	}

	store, err := postgres.Open(cfg.DatabaseURL)
	if err != nil {
		log.Error("database open", "err", err)
		os.Exit(1)
	}

	profiles := userclient.New(cfg.UserServiceURL, cfg.UserServiceCredential)
	if cfg.Penalty == nil {
		log.Warn("leave penalty is not configured, penalties will not be recorded")
	}
	svc := service.NewRoomService(profiles, cfg.Penalty)
	actions := roomaction.New(svc, profiles)
	commands := websocketprotocol.NewCommandHandler(actions, store)
	handler := rest.NewHandler(svc, actions, commands, store, log)
	deadlines := worker.New(store, svc, actions, log)

	gamePub := publisher.New(cfg.RabbitMQURL, "game.events")
	defer gamePub.Close()
	roomPub := publisher.New(cfg.RabbitMQURL, "room.events")
	defer roomPub.Close()
	relay := outboxrelay.New(store, gamePub, roomPub, log)
	profileEvents := profileevents.NewRunner(
		rabbitmq.Config{URL: cfg.RabbitMQURL, Name: "game-session"}, profileEventsQueue,
		func(change profileevents.Change) error {
			return store.Transaction(func(tx service.RoomStore) error {
				return actions.HandleProfileUpdated(tx, change.UserID, change.ChangedFields, time.Now().UTC())
			})
		}, log)

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	workerDone := make(chan struct{})
	go func() {
		defer close(workerDone)
		deadlines.Run(ctx, cfg.TickInterval)
	}()

	relayDone := make(chan struct{})
	go func() {
		defer close(relayDone)
		relay.Run(ctx)
	}()

	profilesDone := make(chan struct{})
	go func() {
		defer close(profilesDone)
		profileEvents.Run(ctx)
	}()

	server, internalServer := createServers(cfg, handler, log)
	go startServer(server, "public", log, stop)
	go startServer(internalServer, "internal", log, stop)

	<-ctx.Done()
	log.Info("shutting down")
	shutdown(server, internalServer, workerDone, relayDone, profilesDone, log)
}
