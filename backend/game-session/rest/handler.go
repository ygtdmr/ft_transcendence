package rest

import (
	"log/slog"
	"net/http"
	"time"

	"game-session/room"
	"game-session/roomaction"
	"game-session/service"
	"game-session/websocketprotocol"

	"github.com/gin-gonic/gin"
	"github.com/melmut-42/ft_transcendence/backend/shared/ginhttp"
)

type Store interface {
	service.RoomStore
	Ping() error
}

type Handler struct {
	svc      *service.RoomService
	actions  *roomaction.Handler
	commands *websocketprotocol.CommandHandler
	store    Store
	log      *slog.Logger
	now      func() time.Time
}

func NewHandler(svc *service.RoomService, actions *roomaction.Handler, commands *websocketprotocol.CommandHandler, store Store, log *slog.Logger) *Handler {
	return &Handler{
		svc:      svc,
		actions:  actions,
		commands: commands,
		store:    store,
		log:      log,
		now: func() time.Time {
			return time.Now().UTC()
		},
	}
}

// Routes serves the public room routes. Only a caller holding the room.rest
// scope (the Web BFF) may use them: it sets X-User-Id from a session it has
// validated, so the header is trusted only after the caller's credential is.
func (h *Handler) Routes(access *ServiceAccessCheck) http.Handler {
	router := gin.New()
	router.Use(ginhttp.Trace(), ginhttp.AccessLog(h.log), gin.Recovery())
	router.GET("/healthz", h.health)
	router.GET("/readyz", h.ready)
	rooms := router.Group("/api/v2/rooms", access.RequireScope("room.rest"))
	rooms.POST("", h.createRoom)
	rooms.GET("/lookup/:room_code", h.lookupRoom)
	rooms.GET("/:room_id", h.roomSnapshot)
	rooms.POST("/:room_id/members", h.joinRoom)
	rooms.DELETE("/:room_id/members/me", h.leaveRoom)
	return router
}

func (h *Handler) InternalRoutes(access *ServiceAccessCheck) http.Handler {
	router := gin.New()
	router.Use(ginhttp.Trace(), ginhttp.AccessLog(h.log), gin.Recovery())
	// Liveness and readiness carry no room data, so they need no credential. The
	// public listener answers only on game-rest; these let a probe on the private
	// network (the status service) see Game Session without joining game-rest.
	router.GET("/healthz", h.health)
	router.GET("/readyz", h.ready)
	router.GET("/internal/v1/memberships/:user_id", access.RequireScope("membership.read"), h.membership)
	router.PUT("/internal/v1/account-cleanups/:operation_id", access.RequireScope("account.cleanup"), h.accountCleanup)
	router.PUT("/internal/v1/session-departures/:session_id", access.RequireScope("session.departure"), h.sessionDeparture)
	router.PUT("/internal/v1/rooms/:room_id/connections/:user_id", access.RequireScope("room.socket"), h.socketOpened)
	router.DELETE("/internal/v1/rooms/:room_id/connections/:user_id", access.RequireScope("room.socket"), h.lastSocketClosed)
	router.DELETE("/internal/v1/room-connections", access.RequireScope("room.socket"), h.gatewayStarted)
	router.POST("/internal/v1/rooms/:room_id/commands", access.RequireScope("room.socket"), h.forwardCommand)
	return router
}

func (h *Handler) health(c *gin.Context) {
	writeData(c, http.StatusOK, map[string]string{"status": "ok"})
}

func (h *Handler) ready(c *gin.Context) {
	if err := h.store.Ping(); err != nil {
		writeError(c, http.StatusServiceUnavailable, "SERVICE_UNAVAILABLE", "Database unavailable.", nil)
		return
	}
	writeData(c, http.StatusOK, map[string]string{"status": "ready"})
}

func (h *Handler) createRoom(c *gin.Context) {
	userID, ok := userIDParam(c)
	if !ok {
		return
	}
	req, ok := readCreateRoomRequest(c)
	if !ok {
		return
	}

	var snapshot room.RoomSnapshot
	err := h.store.Transaction(func(tx service.RoomStore) error {
		var err error
		snapshot, err = h.svc.Create(tx, userID, req.MaxPlayers, h.now())
		return err
	})
	if err != nil {
		writeDomainError(c, err)
		return
	}
	writeData(c, http.StatusCreated, snapshot)
}

func (h *Handler) lookupRoom(c *gin.Context) {
	if _, ok := userIDParam(c); !ok {
		return
	}
	code, ok := roomCodeParam(c)
	if !ok {
		return
	}

	var summary service.RoomSummary
	err := h.store.ReadTransaction(func(tx service.RoomStore) error {
		var err error
		summary, err = h.svc.FindRoomByCode(tx, code)
		return err
	})
	if err != nil {
		writeDomainError(c, err)
		return
	}
	writeData(c, http.StatusOK, summary)
}

func (h *Handler) roomSnapshot(c *gin.Context) {
	userID, ok := userIDParam(c)
	if !ok {
		return
	}
	roomID, ok := roomIDParam(c)
	if !ok {
		return
	}
	var snapshot room.RoomSnapshot
	err := h.store.ReadTransaction(func(tx service.RoomStore) error {
		var err error
		snapshot, err = h.svc.Snapshot(tx, roomID, userID, h.now())
		return err
	})
	if err != nil {
		writeDomainError(c, err)
		return
	}
	writeData(c, http.StatusOK, snapshot)
}

func (h *Handler) joinRoom(c *gin.Context) {
	userID, ok := userIDParam(c)
	if !ok {
		return
	}
	roomID, ok := roomIDParam(c)
	if !ok {
		return
	}
	var outcome roomaction.Outcome
	err := h.store.Transaction(func(tx service.RoomStore) error {
		var err error
		outcome, err = h.actions.Join(tx, roomID, userID, h.now())
		return err
	})
	if err != nil {
		writeDomainError(c, err)
		return
	}
	writeData(c, http.StatusCreated, outcome.ActorReply)
}

func (h *Handler) leaveRoom(c *gin.Context) {
	userID, ok := userIDParam(c)
	if !ok {
		return
	}
	roomID, ok := roomIDParam(c)
	if !ok {
		return
	}
	err := h.store.Transaction(func(tx service.RoomStore) error {
		_, err := h.actions.Leave(tx, roomID, userID, room.DepartureExited, h.now())
		return err
	})
	if err != nil {
		writeDomainError(c, err)
		return
	}
	c.Status(http.StatusNoContent)
}
