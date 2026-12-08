// Package presence serves GET /api/v2/rooms/{room_id}/presence, the one Web BFF
// route that is composed rather than forwarded.
//
// The member list comes from Game Session's room snapshot, read with the same
// identity hop the forwarded room routes use, so Game Session also decides who
// may see the room: its 403, 404 and 422 answers are returned unchanged. Only
// the members' user ids are taken from the snapshot; nothing else in it, such
// as the board, leaves the BFF. Presence for those ids then comes from User
// Service's private GET /internal/v1/presence (scope presence.read).
//
// A failure of either service is 503 SERVICE_UNAVAILABLE: a member is never
// reported offline because a dependency could not answer.
package presence

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"time"

	"github.com/melmut-42/ft_transcendence/backend/shared/httpresponse"
	"github.com/melmut-42/ft_transcendence/backend/shared/identity"
	"github.com/melmut-42/ft_transcendence/backend/shared/privateclient"
	"github.com/melmut-42/ft_transcendence/backend/shared/requestcontext"
)

// maxSnapshotBytes bounds the room snapshot read from Game Session. A room has
// at most 20 members and 25 cards, far below this.
const maxSnapshotBytes = 1 << 20

// maxMembers is the most users one presence read may ask for.
const maxMembers = 100

// Reader reads current presence for a set of users.
type Reader interface {
	// Read returns is_online for every id. Any failure, including a user whose
	// presence is unknown, is an error: no partial answer is returned.
	Read(ctx context.Context, userIDs []int64) (map[int64]bool, error)
}

// UserReader reads presence from User Service's private listener.
type UserReader struct {
	client *privateclient.Client
}

// NewUserReader returns a Reader over client, which must be configured with the
// BFF's credential for User Service.
func NewUserReader(client *privateclient.Client) *UserReader {
	return &UserReader{client: client}
}

// Read sends GET /internal/v1/presence with one user_id per id.
func (u *UserReader) Read(ctx context.Context, userIDs []int64) (map[int64]bool, error) {
	query := url.Values{}
	for _, id := range userIDs {
		query.Add("user_id", strconv.FormatInt(id, 10))
	}
	var answer struct {
		Presence []struct {
			UserID   int64 `json:"user_id"`
			IsOnline *bool `json:"is_online"`
		} `json:"presence"`
	}
	if err := u.client.Do(ctx, privateclient.Request{Method: http.MethodGet, Path: "/internal/v1/presence", Query: query}, &answer); err != nil {
		return nil, err
	}
	online := make(map[int64]bool, len(answer.Presence))
	for _, p := range answer.Presence {
		if p.IsOnline == nil {
			return nil, errors.New("presence: answer without is_online")
		}
		online[p.UserID] = *p.IsOnline
	}
	for _, id := range userIDs {
		if _, ok := online[id]; !ok {
			return nil, errors.New("presence: answer misses a requested user")
		}
	}

	return online, nil
}

// Options configures the handler.
type Options struct {
	// Game is Game Session's public listener origin.
	Game *url.URL
	// Transport sends the snapshot request; nil uses http.DefaultTransport. It
	// is wrapped so the request carries the request ID and trace context.
	Transport http.RoundTripper
	// Timeout bounds the snapshot request.
	Timeout time.Duration
	// GameCredential is the BFF's Bearer credential for Game Session's room
	// routes (scope room.rest).
	GameCredential string
	// Presence reads presence for the members.
	Presence Reader
	// Logger receives dependency failures, by kind only. May be nil.
	Logger *slog.Logger
}

// Handler serves the room presence route. It requires identity.Authenticate
// to have run and reads the room id from the room_id path value.
type Handler struct {
	game     *url.URL
	gameAuth string
	client   *http.Client
	presence Reader
	logger   *slog.Logger
}

// New returns the handler.
func New(opts Options) *Handler {
	transport := opts.Transport
	if transport == nil {
		transport = http.DefaultTransport
	}
	logger := opts.Logger
	if logger == nil {
		logger = slog.New(slog.DiscardHandler)
	}

	return &Handler{
		game:     opts.Game,
		gameAuth: opts.GameCredential,
		client: &http.Client{
			Timeout:       opts.Timeout,
			Transport:     requestcontext.Transport(transport),
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		},
		presence: opts.Presence,
		logger:   logger,
	}
}

// Serve answers one presence request for roomID.
func (h *Handler) Serve(w http.ResponseWriter, r *http.Request, roomID string) {
	caller, ok := identity.FromContext(r.Context())
	if !ok {
		httpresponse.WriteError(w, httpresponse.InternalError())
		return
	}

	members, refusal, err := h.members(r.Context(), roomID, caller.UserID)
	switch {
	case err != nil:
		h.logger.WarnContext(r.Context(), "upstream_unavailable", "upstream", "game-session")
		writeUnavailable(w)
		return
	case refusal != nil:
		// Game Session's own error envelope: 403, 404 or 422.
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Cache-Control", "no-store")
		w.WriteHeader(refusal.status)
		_, _ = w.Write(refusal.body)
		return
	}

	online, err := h.presence.Read(r.Context(), members)
	if err != nil {
		if errors.Is(err, privateclient.ErrServiceRejected) {
			h.logger.ErrorContext(r.Context(), "presence_rejected", "upstream", "user-service")
		} else {
			h.logger.WarnContext(r.Context(), "upstream_unavailable", "upstream", "user-service")
		}
		writeUnavailable(w)
		return
	}

	type member struct {
		UserID   int64 `json:"user_id"`
		IsOnline bool  `json:"is_online"`
	}
	out := make([]member, 0, len(members))
	for _, id := range members {
		out = append(out, member{UserID: id, IsOnline: online[id]})
	}
	httpresponse.WriteData(w, http.StatusOK, map[string]any{"members": out})
}

type refusal struct {
	status int
	body   []byte
}

// members reads the room snapshot as the caller and returns the member ids in
// ascending order, or Game Session's refusal. An error means Game Session gave
// no usable answer.
func (h *Handler) members(ctx context.Context, roomID string, userID int64) ([]int64, *refusal, error) {
	target := *h.game
	target.Path = "/api/v2/rooms/" + url.PathEscape(roomID)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, target.String(), nil)
	if err != nil {
		return nil, nil, err
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("X-User-Id", strconv.FormatInt(userID, 10))
	if h.gameAuth != "" {
		req.Header.Set("Authorization", "Bearer "+h.gameAuth)
	}

	resp, err := h.client.Do(req)
	if err != nil {
		return nil, nil, err
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxSnapshotBytes+1))
	if err != nil || len(raw) > maxSnapshotBytes {
		return nil, nil, errors.New("presence: unreadable room snapshot")
	}

	switch resp.StatusCode {
	case http.StatusOK:
	case http.StatusForbidden, http.StatusNotFound, http.StatusUnprocessableEntity:
		return nil, &refusal{status: resp.StatusCode, body: raw}, nil
	default:
		// 401 would mean the identity hop is broken; 5xx is unavailable.
		return nil, nil, errors.New("presence: unexpected room snapshot status " + strconv.Itoa(resp.StatusCode))
	}

	var snapshot struct {
		Data struct {
			Players []struct {
				UserID int64 `json:"user_id"`
			} `json:"players"`
		} `json:"data"`
	}
	if err := json.Unmarshal(raw, &snapshot); err != nil {
		return nil, nil, errors.New("presence: malformed room snapshot")
	}
	ids := make([]int64, 0, len(snapshot.Data.Players))
	for _, p := range snapshot.Data.Players {
		if p.UserID <= 0 {
			return nil, nil, errors.New("presence: malformed room snapshot")
		}
		ids = append(ids, p.UserID)
	}
	slices.Sort(ids)
	ids = slices.Compact(ids)
	if len(ids) == 0 || len(ids) > maxMembers {
		return nil, nil, errors.New("presence: room snapshot member count out of range")
	}

	return ids, nil, nil
}

func writeUnavailable(w http.ResponseWriter) {
	httpresponse.WriteError(w, &httpresponse.Error{
		Status:  http.StatusServiceUnavailable,
		Code:    "SERVICE_UNAVAILABLE",
		Message: "Presence is unavailable.",
	})
}
