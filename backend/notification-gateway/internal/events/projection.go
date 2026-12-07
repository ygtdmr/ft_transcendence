// Package events turns User Service's integration events from the broker into
// notification-socket frames and delivers them to every open socket of each
// recipient.
//
// The envelope on the broker is the one User Service's outbox relay publishes
// (the same shape Stats consumes):
//
//	{"event_id": string, "event_type": string, "occurred_at": string, "payload": object}
//
// The routing key is event_type. The outbox payloads are aggregates; the
// socket contract wants one copy per recipient, so this package projects each
// payload mechanically and names no field that is not in the contract.
package events

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"time"
)

// Event types User Service writes to its outbox, each also the routing key.
const (
	TypeProfileUpdated    = "user.profile.updated"
	TypeFriendRequestRecv = "friend.request.received"
	TypeFriendRequestDone = "friend.request.resolved"
	TypeFriendRemoved     = "friend.removed"
	TypeFriendRestored    = "friend.restored"
)

// RoutingKeys are the exact keys the gateway binds. Patterns such as user.*
// are deliberately not used: an event type nobody planned for must not reach
// the gateway by accident.
var RoutingKeys = []string{
	TypeProfileUpdated,
	TypeFriendRequestRecv,
	TypeFriendRequestDone,
	TypeFriendRemoved,
	TypeFriendRestored,
}

// ErrMalformed marks an event that can never be delivered. The consumer
// rejects it without requeue so it reaches the dead-letter exchange.
var ErrMalformed = errors.New("malformed event")

const (
	maxEventIDLength = 128
	// maxRecipients bounds one event's fan-out; a profile update goes to the
	// user, their friends and the other side of their pending requests.
	maxRecipients = 5000
	// sentAtLayout is ISO 8601 UTC with second precision, as in the contract
	// examples.
	sentAtLayout = "2006-01-02T15:04:05Z"
)

// Frame is one socket message and the user it is for.
type Frame struct {
	UserID  int64
	Message []byte
}

// Delivery is what one broker event becomes: its identity (for deduplication)
// and one frame per recipient. Frames may be empty.
type Delivery struct {
	EventID string
	Type    string
	Frames  []Frame
}

type envelope struct {
	EventID    string          `json:"event_id"`
	EventType  string          `json:"event_type"`
	OccurredAt string          `json:"occurred_at"`
	Payload    json.RawMessage `json:"payload"`
}

// socketEvent is the frame every notification event has.
type socketEvent struct {
	Type    string `json:"type"`
	EventID string `json:"event_id"`
	SentAt  string `json:"sent_at"`
	Payload any    `json:"payload"`
}

// userRef is a user as the socket shows one in friend entries: no presence,
// which clients read over REST.
type userRef struct {
	UserID    int64  `json:"user_id"`
	Username  string `json:"username"`
	AvatarURL string `json:"avatar_url"`
}

func (u userRef) valid() bool { return u.UserID > 0 }

// Project decodes one broker message body. It returns ErrMalformed (wrapped
// with the reason) for anything that cannot be delivered.
func Project(body []byte) (Delivery, error) {
	var event envelope
	if err := json.Unmarshal(body, &event); err != nil {
		return Delivery{}, fmt.Errorf("%w: envelope is not JSON", ErrMalformed)
	}
	if event.EventID == "" || len(event.EventID) > maxEventIDLength {
		return Delivery{}, fmt.Errorf("%w: event_id", ErrMalformed)
	}
	occurredAt, err := time.Parse(time.RFC3339Nano, event.OccurredAt)
	if err != nil {
		return Delivery{}, fmt.Errorf("%w: occurred_at", ErrMalformed)
	}
	payload := bytes.TrimSpace(event.Payload)
	if len(payload) == 0 || payload[0] != '{' {
		return Delivery{}, fmt.Errorf("%w: payload is not a JSON object", ErrMalformed)
	}

	var recipients []recipient
	switch event.EventType {
	case TypeFriendRequestRecv:
		recipients, err = projectRequestReceived(payload)
	case TypeFriendRequestDone:
		recipients, err = projectRequestResolved(payload)
	case TypeFriendRemoved:
		recipients, err = projectFriendRemoved(payload)
	case TypeFriendRestored:
		recipients, err = projectFriendRestored(payload)
	case TypeProfileUpdated:
		recipients, err = projectProfileUpdated(payload)
	default:
		return Delivery{}, fmt.Errorf("%w: unknown event type", ErrMalformed)
	}
	if err != nil {
		return Delivery{}, err
	}

	sentAt := occurredAt.UTC().Format(sentAtLayout)
	frames := make([]Frame, 0, len(recipients))
	for _, r := range recipients {
		message, err := json.Marshal(socketEvent{Type: event.EventType, EventID: event.EventID, SentAt: sentAt, Payload: r.payload})
		if err != nil {
			return Delivery{}, fmt.Errorf("%w: payload", ErrMalformed)
		}
		frames = append(frames, Frame{UserID: r.userID, Message: message})
	}

	return Delivery{EventID: event.EventID, Type: event.EventType, Frames: frames}, nil
}

// recipient is one user and the payload that user's sockets receive.
type recipient struct {
	userID  int64
	payload any
}

// friend.request.received: both users get the request exactly as it was made.
func projectRequestReceived(raw []byte) ([]recipient, error) {
	var in struct {
		Request json.RawMessage `json:"request"`
	}
	if err := json.Unmarshal(raw, &in); err != nil || len(in.Request) == 0 {
		return nil, fmt.Errorf("%w: request", ErrMalformed)
	}
	var request struct {
		From userRef `json:"from_user"`
		To   userRef `json:"to_user"`
	}
	if err := json.Unmarshal(in.Request, &request); err != nil || !request.From.valid() || !request.To.valid() ||
		request.From.UserID == request.To.UserID {
		return nil, fmt.Errorf("%w: request users", ErrMalformed)
	}
	payload := map[string]json.RawMessage{"request": in.Request}

	return []recipient{{request.From.UserID, payload}, {request.To.UserID, payload}}, nil
}

// friend.request.resolved: both users get the outcome; on ACCEPTED each also
// gets the other user as friend.
func projectRequestResolved(raw []byte) ([]recipient, error) {
	var in struct {
		RequestID int64    `json:"request_id"`
		FromID    int64    `json:"from_user_id"`
		ToID      int64    `json:"to_user_id"`
		Status    string   `json:"status"`
		FromUser  *userRef `json:"from_user"`
		ToUser    *userRef `json:"to_user"`
	}
	if err := json.Unmarshal(raw, &in); err != nil || in.RequestID <= 0 || in.FromID <= 0 || in.ToID <= 0 || in.FromID == in.ToID {
		return nil, fmt.Errorf("%w: request fields", ErrMalformed)
	}
	switch in.Status {
	case "DECLINED", "CANCELLED":
	case "ACCEPTED":
		if in.FromUser == nil || in.ToUser == nil || in.FromUser.UserID != in.FromID || in.ToUser.UserID != in.ToID {
			return nil, fmt.Errorf("%w: accepted request without both users", ErrMalformed)
		}
	default:
		return nil, fmt.Errorf("%w: status", ErrMalformed)
	}

	type resolved struct {
		RequestID int64    `json:"request_id"`
		FromID    int64    `json:"from_user_id"`
		ToID      int64    `json:"to_user_id"`
		Status    string   `json:"status"`
		Friend    *userRef `json:"friend,omitempty"`
	}
	forSender := resolved{RequestID: in.RequestID, FromID: in.FromID, ToID: in.ToID, Status: in.Status}
	forRecipient := forSender
	if in.Status == "ACCEPTED" {
		forSender.Friend = in.ToUser
		forRecipient.Friend = in.FromUser
	}

	return []recipient{{in.FromID, forSender}, {in.ToID, forRecipient}}, nil
}

// friend.removed: the outbox names the pair; each user gets the other one.
func projectFriendRemoved(raw []byte) ([]recipient, error) {
	var in struct {
		Low  int64 `json:"user_low"`
		High int64 `json:"user_high"`
	}
	if err := json.Unmarshal(raw, &in); err != nil || in.Low <= 0 || in.High <= in.Low {
		return nil, fmt.Errorf("%w: friend pair", ErrMalformed)
	}
	type removed struct {
		UserID int64 `json:"user_id"`
	}

	return []recipient{{in.Low, removed{UserID: in.High}}, {in.High, removed{UserID: in.Low}}}, nil
}

// friend.restored: the outbox names both users; each gets the other as friend.
func projectFriendRestored(raw []byte) ([]recipient, error) {
	var in struct {
		Users []userRef `json:"users"`
	}
	if err := json.Unmarshal(raw, &in); err != nil || len(in.Users) != 2 || !in.Users[0].valid() ||
		!in.Users[1].valid() || in.Users[0].UserID == in.Users[1].UserID {
		return nil, fmt.Errorf("%w: friend pair", ErrMalformed)
	}
	type restored struct {
		Friend userRef `json:"friend"`
	}

	return []recipient{{in.Users[0].UserID, restored{Friend: in.Users[1]}}, {in.Users[1].UserID, restored{Friend: in.Users[0]}}}, nil
}

// user.profile.updated: User Service names who learns of the change in
// recipient_user_ids; that list never reaches a socket.
func projectProfileUpdated(raw []byte) ([]recipient, error) {
	var in struct {
		UserID     int64   `json:"user_id"`
		Username   string  `json:"username"`
		AvatarURL  string  `json:"avatar_url"`
		Recipients []int64 `json:"recipient_user_ids"`
	}
	if err := json.Unmarshal(raw, &in); err != nil || in.UserID <= 0 || in.Username == "" {
		return nil, fmt.Errorf("%w: profile fields", ErrMalformed)
	}
	if len(in.Recipients) > maxRecipients {
		return nil, fmt.Errorf("%w: too many recipients", ErrMalformed)
	}
	payload := userRef{UserID: in.UserID, Username: in.Username, AvatarURL: in.AvatarURL}

	seen := make(map[int64]struct{}, len(in.Recipients))
	recipients := make([]recipient, 0, len(in.Recipients))
	for _, id := range in.Recipients {
		if id <= 0 {
			return nil, fmt.Errorf("%w: recipient id", ErrMalformed)
		}
		if _, dup := seen[id]; dup {
			continue
		}
		seen[id] = struct{}{}
		recipients = append(recipients, recipient{id, payload})
	}

	return recipients, nil
}
