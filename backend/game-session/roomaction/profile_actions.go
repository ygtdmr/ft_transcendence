package roomaction

import (
	"errors"
	"time"

	"game-session/room"
	"game-session/service"
)

// HandleProfileUpdated tells the members of userID's active room that the
// user's username or avatar changed: room.player.updated with changedFields,
// then each member's room.state. The member entry is built from the profile
// User Service returns now, so it carries the current values. Team, role,
// ready, startability and a running countdown are not touched.
//
// A user without an active room, or whose room closed or who left it before
// the room lock was taken, changes nothing and reports no error.
func (handler *Handler) HandleProfileUpdated(tx service.RoomStore, userID int64, changedFields []string, now time.Time) error {
	roomID, ok, err := tx.ActiveRoomOf(userID)
	if err != nil || !ok {
		return err
	}
	// The membership was read without the room lock. beforeAction takes the
	// lock and builds the user's own view, which fails for a room that closed
	// or that the user left in the meantime.
	context, err := handler.beforeAction(tx, roomID, userID, now)
	if errors.Is(err, room.ErrRoomNotFound) || errors.Is(err, room.ErrNotRoomMember) {
		return nil
	}
	if err != nil {
		return err
	}
	events := []eventDraft{playerUpdatedEvent(context.before, userID, changedFields)}
	_, err = handler.complete(tx, context, actionResult{events: events, after: context.beforeState, afterView: context.before})
	return err
}
