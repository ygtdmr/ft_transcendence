// Package events turns Game Session's per-recipient room events from the broker
// into room-socket frames and delivers them to the recipient's sockets for that
// room on this instance.
//
// The message on the broker is a Game Session outbox row that has a recipient
// (the table is outbox_events), published to the topic exchange room.events
// with the event type as routing key:
//
//	{"event_id", "event_type", "occurred_at", "room_id", "room_version",
//	 "event_sequence", "recipient_user_id", "payload"}
//
// A room event becomes the frame of the room-socket contract,
// {"type", "event_id", "room_id", "sent_at", "payload"}, with event_id
// "evt_<event_sequence>": the contract wants it unique and increasing within
// the room. The event type "socket.close" is not a frame: it closes the
// recipient's sockets for the room with the code and reason in its payload.
package events

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"time"
)

// TypeSocketClose is the event type that closes the recipient's room sockets.
const TypeSocketClose = "socket.close"

// ErrMalformed marks an event that can never be delivered. The consumer
// rejects it without requeue so it reaches the dead-letter exchange.
var ErrMalformed = errors.New("malformed event")

const (
	maxEventIDLength = 128
	maxReasonLength  = 123
	// sentAtLayout is ISO 8601 UTC with second precision, as in the contract.
	sentAtLayout = "2006-01-02T15:04:05Z"
)

// typePattern is the shape of every event name in the contract, such as
// room.player.joined or game.card.revealed.
var typePattern = regexp.MustCompile(`^[a-z][a-z_]*(\.[a-z][a-z_]*)+$`)

// Delivery is what one broker message becomes.
type Delivery struct {
	// EventID is the identity redelivery is recognised by.
	EventID string
	Type    string
	// Scope is the room, as the socket registry names it.
	Scope  string
	UserID int64
	// Frame is the socket message; empty for socket.close.
	Frame []byte
	// Close is set for socket.close.
	Close *Closure
}

// Closure is the close code and reason of a socket.close event.
type Closure struct {
	Code   int
	Reason string
}

type envelope struct {
	EventID     string          `json:"event_id"`
	EventType   string          `json:"event_type"`
	OccurredAt  string          `json:"occurred_at"`
	RoomID      int64           `json:"room_id"`
	EventSeq    int64           `json:"event_sequence"`
	RecipientID int64           `json:"recipient_user_id"`
	Payload     json.RawMessage `json:"payload"`
}

type roomFrame struct {
	Type    string          `json:"type"`
	EventID string          `json:"event_id"`
	RoomID  int64           `json:"room_id"`
	SentAt  string          `json:"sent_at"`
	Payload json.RawMessage `json:"payload"`
}

// Project decodes one broker message body. It returns ErrMalformed (wrapped
// with the reason) for anything that cannot be delivered.
func Project(body []byte) (Delivery, error) {
	var event envelope
	if err := json.Unmarshal(body, &event); err != nil {
		return Delivery{}, fmt.Errorf("%w: envelope is not JSON", ErrMalformed)
	}
	switch {
	case event.EventID == "" || len(event.EventID) > maxEventIDLength:
		return Delivery{}, fmt.Errorf("%w: event_id", ErrMalformed)
	case !typePattern.MatchString(event.EventType):
		return Delivery{}, fmt.Errorf("%w: event_type", ErrMalformed)
	case event.RoomID <= 0 || event.EventSeq <= 0 || event.RecipientID <= 0:
		return Delivery{}, fmt.Errorf("%w: room_id, event_sequence or recipient_user_id", ErrMalformed)
	}
	occurredAt, err := time.Parse(time.RFC3339Nano, event.OccurredAt)
	if err != nil {
		return Delivery{}, fmt.Errorf("%w: occurred_at", ErrMalformed)
	}
	payload := bytes.TrimSpace(event.Payload)
	if len(payload) == 0 || payload[0] != '{' {
		return Delivery{}, fmt.Errorf("%w: payload is not a JSON object", ErrMalformed)
	}

	delivery := Delivery{
		EventID: event.EventID, Type: event.EventType,
		Scope: strconv.FormatInt(event.RoomID, 10), UserID: event.RecipientID,
	}
	if event.EventType == TypeSocketClose {
		closure, err := projectClose(payload)
		if err != nil {
			return Delivery{}, err
		}
		delivery.Close = &closure

		return delivery, nil
	}

	frame, err := json.Marshal(roomFrame{
		Type:    event.EventType,
		EventID: "evt_" + strconv.FormatInt(event.EventSeq, 10),
		RoomID:  event.RoomID,
		SentAt:  occurredAt.UTC().Format(sentAtLayout),
		Payload: payload,
	})
	if err != nil {
		return Delivery{}, fmt.Errorf("%w: payload", ErrMalformed)
	}
	delivery.Frame = frame

	return delivery, nil
}

// projectClose reads {"code", "reason"}. Only the application range 4000-4999
// is accepted, the same rule the gateway applies to the closures Game Session
// returns with a command, so a broker message cannot close a socket with a
// protocol code.
func projectClose(payload []byte) (Closure, error) {
	var in struct {
		Code   int    `json:"code"`
		Reason string `json:"reason"`
	}
	if err := json.Unmarshal(payload, &in); err != nil || in.Code < 4000 || in.Code > 4999 || len(in.Reason) > maxReasonLength {
		return Closure{}, fmt.Errorf("%w: socket.close payload", ErrMalformed)
	}

	return Closure{Code: in.Code, Reason: in.Reason}, nil
}
