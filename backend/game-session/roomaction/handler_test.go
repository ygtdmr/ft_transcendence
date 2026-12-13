package roomaction_test

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"game-session/game"
	"game-session/postgres"
	"game-session/room"
	"game-session/roomaction"
	"game-session/service"
)

var now = time.Date(2026, 11, 17, 10, 0, 0, 0, time.UTC)

type placeholderProfiles struct{}

func (placeholderProfiles) ProfilesByUserIDs(userIDs []int64) (map[int64]room.Profile, error) {
	profiles := make(map[int64]room.Profile, len(userIDs))
	for _, id := range userIDs {
		profiles[id] = room.Profile{Username: fmt.Sprintf("user-%d", id), AvatarURL: fmt.Sprintf("/static/avatars/default/%d.svg", id)}
	}
	return profiles, nil
}

type harness struct {
	store   *postgres.Store
	svc     *service.RoomService
	actions *roomaction.Handler
}

func newHarness(t *testing.T) harness {
	t.Helper()
	dsn := os.Getenv("GS_DB")
	if dsn == "" {
		t.Skip("GS_DB not set")
	}
	store, err := postgres.Open(dsn)
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	if err := store.ResetForTests(); err != nil {
		t.Fatalf("reset: %v", err)
	}
	svc := service.NewRoomService(placeholderProfiles{}, nil)
	return harness{store: store, svc: svc, actions: roomaction.New(svc, placeholderProfiles{})}
}

// Every action runs inside one transaction, the way the callers open it.
func (h harness) run(action func(tx service.RoomStore) (roomaction.Outcome, error)) (roomaction.Outcome, error) {
	var outcome roomaction.Outcome
	err := h.store.Transaction(func(tx service.RoomStore) error {
		var err error
		outcome, err = action(tx)
		return err
	})
	return outcome, err
}

// Four seated and ready members: the room is in COUNTDOWN. turnTimer nil keeps turns untimed.
func readyRoom(t *testing.T, h harness, turnTimer *room.TurnTimer) int64 {
	t.Helper()
	capacity := 4
	snapshot, err := h.svc.Create(h.store, 1, &capacity, now)
	if err != nil {
		t.Fatalf("create: %v", err)
	}
	roomID := snapshot.RoomID
	if turnTimer != nil {
		update := room.SettingsUpdate{UpdateTurnTimer: true, TurnTimerSeconds: turnTimer}
		if _, err := h.svc.UpdateSettings(h.store, roomID, 1, update); err != nil {
			t.Fatalf("settings: %v", err)
		}
	}
	for _, id := range []int64{2, 3, 4} {
		if _, err := h.svc.Join(h.store, roomID, id, now); err != nil {
			t.Fatalf("join %d: %v", id, err)
		}
	}
	seats := []struct {
		user int64
		team game.Team
		role game.Role
	}{{1, game.TeamRed, game.RoleSpymaster}, {2, game.TeamRed, game.RoleOperative}, {3, game.TeamBlue, game.RoleSpymaster}, {4, game.TeamBlue, game.RoleOperative}}
	for _, s := range seats {
		if _, err := h.svc.SelectRole(h.store, roomID, s.user, s.team, s.role, now); err != nil {
			t.Fatalf("seat %d: %v", s.user, err)
		}
	}
	for _, id := range []int64{1, 2, 3, 4} {
		if _, err := h.svc.SetReady(h.store, roomID, id, true, now); err != nil {
			t.Fatalf("ready %d: %v", id, err)
		}
	}
	return roomID
}

// Spymaster gives a clue for 9, the operative reveals all 9 starting-team cards: the game ends.
func finishGame(t *testing.T, h harness, roomID int64, at time.Time) {
	t.Helper()
	snapshot, err := h.svc.Snapshot(h.store, roomID, 1, at)
	if err != nil {
		t.Fatalf("snapshot: %v", err)
	}
	spymaster, operative := int64(1), int64(2)
	if snapshot.Game.StartingTeam == game.TeamBlue {
		spymaster, operative = 3, 4
	}
	if _, err := h.svc.GiveClue(h.store, roomID, spymaster, game.Clue{Word: "qwertyuiop", Number: 9}, at); err != nil {
		t.Fatalf("clue: %v", err)
	}
	spymasterView, err := h.svc.Snapshot(h.store, roomID, spymaster, at)
	if err != nil {
		t.Fatalf("spymaster snapshot: %v", err)
	}
	for _, card := range spymasterView.Game.Board {
		if card.Color != nil && string(*card.Color) == string(snapshot.Game.StartingTeam) {
			if _, err := h.svc.GuessCard(h.store, roomID, operative, card.CardID, at); err != nil {
				t.Fatalf("guess %d: %v", card.CardID, err)
			}
		}
	}
}

// Outbox rows written after the first `skip` rows.
func eventsAfter(t *testing.T, h harness, roomID int64, skip int) []postgres.OutboxEvent {
	t.Helper()
	events, err := h.store.PendingRecipientEvents(roomID)
	if err != nil {
		t.Fatalf("outbox: %v", err)
	}
	return events[skip:]
}

func countEvents(events []postgres.OutboxEvent, eventType string) int {
	n := 0
	for _, e := range events {
		if e.EventType == eventType {
			n++
		}
	}
	return n
}

func recipientsOf(events []postgres.OutboxEvent, eventType string) map[int64]bool {
	recipients := map[int64]bool{}
	for _, e := range events {
		if e.EventType == eventType {
			recipients[e.RecipientUserID] = true
		}
	}
	return recipients
}

func payloadOf(t *testing.T, events []postgres.OutboxEvent, eventType string) map[string]any {
	t.Helper()
	for _, e := range events {
		if e.EventType == eventType {
			var payload map[string]any
			if err := json.Unmarshal(e.Payload, &payload); err != nil {
				t.Fatalf("payload of %s: %v", eventType, err)
			}
			return payload
		}
	}
	return nil
}

func eventTypesFor(events []postgres.OutboxEvent, recipientUserID int64) []string {
	var types []string
	for _, e := range events {
		if e.RecipientUserID == recipientUserID {
			types = append(types, e.EventType)
		}
	}
	return types
}

func hiddenCards(t *testing.T, payload map[string]any) int {
	t.Helper()
	board := payload["room"].(map[string]any)["game"].(map[string]any)["board"].([]any)
	hidden := 0
	for _, card := range board {
		if card.(map[string]any)["color"] == nil {
			hidden++
		}
	}
	return hidden
}

func TestJoinAndLeaveTellTheOtherMembers(t *testing.T) {
	h := newHarness(t)
	capacity := 4
	created, err := h.svc.Create(h.store, 1, &capacity, now)
	if err != nil {
		t.Fatalf("create: %v", err)
	}
	roomID := created.RoomID

	joined, err := h.run(func(tx service.RoomStore) (roomaction.Outcome, error) { return h.actions.Join(tx, roomID, 2, now) })
	if err != nil {
		t.Fatalf("join: %v", err)
	}
	if snapshot, ok := joined.ActorReply.(room.RoomSnapshot); !ok || snapshot.PlayerCount != 2 {
		t.Fatalf("join reply must be the newcomer's snapshot, got %+v", joined.ActorReply)
	}
	events := eventsAfter(t, h, roomID, 0)
	if countEvents(events, "room.player.joined") != 2 || countEvents(events, "room.state") != 2 {
		t.Fatalf("join events: %+v", events)
	}
	if payloadOf(t, events, "room.player.joined")["player"].(map[string]any)["user_id"] != float64(2) {
		t.Fatalf("joined payload must describe user 2")
	}
	written := len(events)

	if _, err := h.run(func(tx service.RoomStore) (roomaction.Outcome, error) {
		return h.actions.Leave(tx, roomID, 2, room.DepartureExited, now)
	}); err != nil {
		t.Fatalf("leave: %v", err)
	}
	events = eventsAfter(t, h, roomID, written)
	if countEvents(events, "room.player.left") != 1 || !recipientsOf(events, "room.player.left")[1] {
		t.Fatalf("only the remaining host must hear player.left: %+v", events)
	}
	if payloadOf(t, events, "room.player.left")["reason"] != string(room.DepartureExited) {
		t.Fatalf("left reason: %+v", payloadOf(t, events, "room.player.left"))
	}
	if !recipientsOf(events, "socket.close")[2] || payloadOf(t, events, "socket.close")["code"] != float64(4403) {
		t.Fatalf("departed member's socket must close with 4403: %+v", events)
	}
	written += len(events)

	if _, err := h.run(func(tx service.RoomStore) (roomaction.Outcome, error) {
		return h.actions.Leave(tx, roomID, 1, room.DepartureExited, now)
	}); err != nil {
		t.Fatalf("last leave: %v", err)
	}
	events = eventsAfter(t, h, roomID, written)
	if len(events) != 1 || events[0].EventType != "socket.close" {
		t.Fatalf("empty room has nobody to tell, only the socket closes: %+v", events)
	}
}

// A departure during COUNTDOWN: countdown.cancelled comes first, then player.left, then room.state.
func TestDepartureDuringCountdownCancelsFirst(t *testing.T) {
	h := newHarness(t)
	roomID := readyRoom(t, h, nil)

	if _, err := h.run(func(tx service.RoomStore) (roomaction.Outcome, error) {
		return h.actions.Leave(tx, roomID, 2, room.DepartureExited, now)
	}); err != nil {
		t.Fatalf("leave: %v", err)
	}
	events := eventsAfter(t, h, roomID, 0)
	want := []string{"room.countdown.cancelled", "room.player.left", "room.state"}
	got := eventTypesFor(events, 1)
	if strings.Join(got, ",") != strings.Join(want, ",") {
		t.Fatalf("order for the host: want %v, got %v", want, got)
	}
	if payloadOf(t, events, "room.countdown.cancelled")["reason"] != "PLAYER_LEFT" {
		t.Fatalf("cancel reason: %+v", payloadOf(t, events, "room.countdown.cancelled"))
	}
	written := len(events)

	// User 2 comes back and gets ready (the other three still are), countdown restarts; then the host kicks.
	if _, err := h.svc.Join(h.store, roomID, 2, now); err != nil {
		t.Fatalf("rejoin: %v", err)
	}
	if _, err := h.svc.SelectRole(h.store, roomID, 2, game.TeamRed, game.RoleOperative, now); err != nil {
		t.Fatalf("seat: %v", err)
	}
	if _, err := h.svc.SetReady(h.store, roomID, 2, true, now); err != nil {
		t.Fatalf("ready 2: %v", err)
	}
	if _, err := h.run(func(tx service.RoomStore) (roomaction.Outcome, error) {
		return h.actions.KickMember(tx, roomID, 1, 2, now)
	}); err != nil {
		t.Fatalf("kick: %v", err)
	}
	events = eventsAfter(t, h, roomID, written)
	got = eventTypesFor(events, 3)
	if strings.Join(got, ",") != strings.Join(want, ",") {
		t.Fatalf("order after kick: want %v, got %v", want, got)
	}
	if payloadOf(t, events, "room.countdown.cancelled")["reason"] != "PLAYER_KICKED" {
		t.Fatalf("kick cancel reason: %+v", payloadOf(t, events, "room.countdown.cancelled"))
	}
}

func TestStartGameDeadlineSendsEachMemberTheirOwnBoard(t *testing.T) {
	h := newHarness(t)
	roomID := readyRoom(t, h, nil)

	if _, err := h.run(func(tx service.RoomStore) (roomaction.Outcome, error) {
		return h.actions.RunDeadline(tx, roomaction.DeadlineStartGame, roomID, 0, now.Add(5*time.Second))
	}); err != nil {
		t.Fatalf("start game: %v", err)
	}
	events := eventsAfter(t, h, roomID, 0)
	if countEvents(events, "game.started") != 4 || countEvents(events, "room.state") != 4 {
		t.Fatalf("start events: %+v", events)
	}
	for _, e := range events {
		if e.EventType != "game.started" {
			continue
		}
		var payload map[string]any
		if err := json.Unmarshal(e.Payload, &payload); err != nil {
			t.Fatalf("payload: %v", err)
		}
		hidden := hiddenCards(t, payload)
		isSpymaster := e.RecipientUserID == 1 || e.RecipientUserID == 3
		if isSpymaster && hidden != 0 || !isSpymaster && hidden != 25 {
			t.Fatalf("user %d sees %d hidden cards", e.RecipientUserID, hidden)
		}
	}
}

func TestCountdownTickDeadlineSendsSecondsRemaining(t *testing.T) {
	h := newHarness(t)
	roomID := readyRoom(t, h, nil)

	// Still 3 seconds left: the started event already carries 3, so no tick is sent.
	if _, err := h.run(func(tx service.RoomStore) (roomaction.Outcome, error) {
		return h.actions.RunDeadline(tx, roomaction.DeadlineCountdownTick, roomID, 0, now.Add(100*time.Millisecond))
	}); err != nil {
		t.Fatalf("tick at 3: %v", err)
	}
	if n := countEvents(eventsAfter(t, h, roomID, 0), "room.countdown.tick"); n != 0 {
		t.Fatalf("tick at 3 sent %d events, want 0", n)
	}

	// 1.5 seconds later: 2 seconds left, every member gets one tick.
	if _, err := h.run(func(tx service.RoomStore) (roomaction.Outcome, error) {
		return h.actions.RunDeadline(tx, roomaction.DeadlineCountdownTick, roomID, 0, now.Add(1500*time.Millisecond))
	}); err != nil {
		t.Fatalf("tick at 2: %v", err)
	}
	events := eventsAfter(t, h, roomID, 0)
	if n := countEvents(events, "room.countdown.tick"); n != 4 {
		t.Fatalf("tick at 2 sent %d events, want 4", n)
	}
	if got := payloadOf(t, events, "room.countdown.tick")["seconds_remaining"]; got != float64(2) {
		t.Fatalf("seconds_remaining = %v, want 2", got)
	}
}

func TestExpireTurnDeadlineChangesTurnOnlyWhenTimerRanOut(t *testing.T) {
	h := newHarness(t)
	timer := room.OneMinute
	roomID := readyRoom(t, h, &timer)
	startAt := now.Add(5 * time.Second)
	started, err := h.svc.StartGame(h.store, roomID, startAt)
	if err != nil {
		t.Fatalf("start: %v", err)
	}
	startingTeam := started.ToRecord().CurrentTurn.Team

	if _, err := h.run(func(tx service.RoomStore) (roomaction.Outcome, error) {
		return h.actions.RunDeadline(tx, roomaction.DeadlineExpireTurn, roomID, 0, startAt.Add(30*time.Second))
	}); err != nil {
		t.Fatalf("timer still running: %v", err)
	}
	if events := eventsAfter(t, h, roomID, 0); len(events) != 0 {
		t.Fatalf("timer still running, no events expected: %+v", events)
	}

	if _, err := h.run(func(tx service.RoomStore) (roomaction.Outcome, error) {
		return h.actions.RunDeadline(tx, roomaction.DeadlineExpireTurn, roomID, 0, startAt.Add(61*time.Second))
	}); err != nil {
		t.Fatalf("expire turn: %v", err)
	}
	events := eventsAfter(t, h, roomID, 0)
	if countEvents(events, "game.turn.changed") != 4 || countEvents(events, "room.state") != 4 {
		t.Fatalf("turn events: %+v", events)
	}
	payload := payloadOf(t, events, "game.turn.changed")
	if payload["previous_team"] != string(startingTeam) || payload["reason"] != string(game.ChangeReasonTurnTimerExpired) {
		t.Fatalf("turn.changed payload: %+v", payload)
	}
}

func TestExpireGraceDeadlineRemovesTheDisconnectedMember(t *testing.T) {
	h := newHarness(t)
	capacity := 4
	created, _ := h.svc.Create(h.store, 1, &capacity, now)
	roomID := created.RoomID
	if _, err := h.svc.Join(h.store, roomID, 2, now); err != nil {
		t.Fatalf("join: %v", err)
	}
	err := h.store.Transaction(func(tx service.RoomStore) error {
		return h.actions.HandleLastSocketClosed(tx, roomID, 2, now)
	})
	if err != nil {
		t.Fatalf("disconnect: %v", err)
	}

	if _, err := h.run(func(tx service.RoomStore) (roomaction.Outcome, error) {
		return h.actions.RunDeadline(tx, roomaction.DeadlineExpireGrace, roomID, 2, now.Add(10*time.Second))
	}); err != nil {
		t.Fatalf("grace still running: %v", err)
	}
	if events := eventsAfter(t, h, roomID, 0); len(events) != 0 {
		t.Fatalf("grace still running, no events expected: %+v", events)
	}

	if _, err := h.run(func(tx service.RoomStore) (roomaction.Outcome, error) {
		return h.actions.RunDeadline(tx, roomaction.DeadlineExpireGrace, roomID, 2, now.Add(31*time.Second))
	}); err != nil {
		t.Fatalf("expire grace: %v", err)
	}
	events := eventsAfter(t, h, roomID, 0)
	if countEvents(events, "room.player.left") != 1 || payloadOf(t, events, "room.player.left")["reason"] != string(room.DepartureDisconnected) {
		t.Fatalf("grace events: %+v", events)
	}
	if !recipientsOf(events, "socket.close")[2] {
		t.Fatalf("grace closures: %+v", events)
	}
	written := len(events)

	if _, err := h.run(func(tx service.RoomStore) (roomaction.Outcome, error) {
		return h.actions.RunDeadline(tx, roomaction.DeadlineExpireGrace, roomID, 2, now.Add(32*time.Second))
	}); err != nil {
		t.Fatalf("already removed member must be a no-op: %v", err)
	}
	if events := eventsAfter(t, h, roomID, written); len(events) != 0 {
		t.Fatalf("already removed member must write nothing: %+v", events)
	}
}

func TestExpireStaffingDeadlineCancelsGameAndClosesRoom(t *testing.T) {
	h := newHarness(t)
	roomID := readyRoom(t, h, nil)
	startAt := now.Add(5 * time.Second)
	if _, err := h.svc.StartGame(h.store, roomID, startAt); err != nil {
		t.Fatalf("start: %v", err)
	}
	if _, err := h.run(func(tx service.RoomStore) (roomaction.Outcome, error) {
		return h.actions.Leave(tx, roomID, 2, room.DepartureExited, startAt)
	}); err != nil {
		t.Fatalf("leave in game: %v", err)
	}
	events := eventsAfter(t, h, roomID, 0)
	if countEvents(events, "game.staffing.required") != 3 {
		t.Fatalf("leaving operative must pause the game for the other three: %+v", events)
	}
	written := len(events)

	if _, err := h.run(func(tx service.RoomStore) (roomaction.Outcome, error) {
		return h.actions.RunDeadline(tx, roomaction.DeadlineExpireStaffing, roomID, 0, startAt.Add(121*time.Second))
	}); err != nil {
		t.Fatalf("expire staffing: %v", err)
	}
	events = eventsAfter(t, h, roomID, written)
	if countEvents(events, "game.cancelled") != 3 || countEvents(events, "room.closed") != 3 {
		t.Fatalf("cancel events: %+v", events)
	}
	if countEvents(events, "room.state") != 0 {
		t.Fatalf("a closed room has no room.state: %+v", events)
	}
	if payloadOf(t, events, "game.cancelled")["deficient_team"] != string(game.TeamRed) {
		t.Fatalf("red lost its operative: %+v", payloadOf(t, events, "game.cancelled"))
	}
	cancelledBoard := payloadOf(t, events, "game.cancelled")["board"].([]any)
	if len(cancelledBoard) != 25 || cancelledBoard[0].(map[string]any)["color"] == nil {
		t.Fatalf("cancelled board must carry every card with its color: %+v", cancelledBoard)
	}
	if countEvents(events, "socket.close") != 3 || payloadOf(t, events, "socket.close")["code"] != float64(4404) {
		t.Fatalf("every remaining socket closes with 4404: %+v", events)
	}
}

// TestExpireStaffingDeadlineInEmptyRoom checks a staffing deadline that expires
// after every member is gone: the room has no member to view it from.
//
// Expected output: no error and no panic; nothing is written, because nobody is
// left to receive an event.
func TestExpireStaffingDeadlineInEmptyRoom(t *testing.T) {
	h := newHarness(t)
	roomID := readyRoom(t, h, nil)
	startAt := now.Add(5 * time.Second)
	if _, err := h.svc.StartGame(h.store, roomID, startAt); err != nil {
		t.Fatalf("start: %v", err)
	}
	for _, userID := range []int64{2, 1, 3, 4} {
		if _, err := h.run(func(tx service.RoomStore) (roomaction.Outcome, error) {
			return h.actions.Leave(tx, roomID, userID, room.DepartureExited, startAt)
		}); err != nil {
			t.Fatalf("leave %d: %v", userID, err)
		}
	}
	written := len(eventsAfter(t, h, roomID, 0))

	if _, err := h.run(func(tx service.RoomStore) (roomaction.Outcome, error) {
		return h.actions.RunDeadline(tx, roomaction.DeadlineExpireStaffing, roomID, 0, startAt.Add(121*time.Second))
	}); err != nil && !errors.Is(err, room.ErrRoomNotFound) {
		t.Fatalf("expire staffing in an empty room: %v", err)
	}
	if events := eventsAfter(t, h, roomID, written); len(events) != 0 {
		t.Fatalf("nobody is left to receive events: %+v", events)
	}
}

func TestExpirePostGameDeadlineReturnsUndecidedMembersToLobby(t *testing.T) {
	h := newHarness(t)
	roomID := readyRoom(t, h, nil)
	startAt := now.Add(5 * time.Second)
	if _, err := h.svc.StartGame(h.store, roomID, startAt); err != nil {
		t.Fatalf("start: %v", err)
	}
	finishGame(t, h, roomID, startAt)

	if _, err := h.run(func(tx service.RoomStore) (roomaction.Outcome, error) {
		return h.actions.RunDeadline(tx, roomaction.DeadlineExpirePostGame, roomID, 0, startAt.Add(61*time.Second))
	}); err != nil {
		t.Fatalf("expire post game: %v", err)
	}
	events := eventsAfter(t, h, roomID, 0)
	if countEvents(events, "room.player.returned_to_lobby") != 16 || countEvents(events, "room.post_game.completed") != 4 {
		t.Fatalf("four returns and one completion, each announced to all four: %+v", events)
	}
	if countEvents(events, "room.player.left") != 0 || countEvents(events, "socket.close") != 0 {
		t.Fatalf("nobody may be removed at the deadline: %+v", events)
	}
}

// TestMatchFinalizedCarriesTheRoster checks the integration record Stats
// ingests when a game finishes.
//
// Expected output: one match.finalized whose players each carry user_id,
// username, team and role; Stats keeps the username in the match history.
func TestMatchFinalizedCarriesTheRoster(t *testing.T) {
	h := newHarness(t)
	roomID := readyRoom(t, h, nil)
	startAt := now.Add(5 * time.Second)
	if _, err := h.svc.StartGame(h.store, roomID, startAt); err != nil {
		t.Fatalf("start: %v", err)
	}
	finishGame(t, h, roomID, startAt)

	pending, err := h.store.PendingBroadcastEvents(50)
	if err != nil {
		t.Fatalf("pending: %v", err)
	}
	var finalized []map[string]any
	for _, ev := range pending {
		if ev.EventType != "match.finalized" {
			continue
		}
		var payload struct {
			Players []map[string]any `json:"players"`
		}
		if err := json.Unmarshal(ev.Payload, &payload); err != nil {
			t.Fatalf("payload: %v", err)
		}
		finalized = append(finalized, payload.Players...)
	}
	if len(finalized) != 4 {
		t.Fatalf("players in match.finalized = %+v, want the four seated members", finalized)
	}
	for _, player := range finalized {
		if name, _ := player["username"].(string); name == "" || player["user_id"] == nil || player["team"] == nil || player["role"] == nil {
			t.Fatalf("player %+v misses a field", player)
		}
	}
}

func TestFinishedSnapshotJSONShowsEveryColor(t *testing.T) {
	h := newHarness(t)
	roomID := readyRoom(t, h, nil)
	startAt := now.Add(5 * time.Second)
	if _, err := h.svc.StartGame(h.store, roomID, startAt); err != nil {
		t.Fatalf("start: %v", err)
	}
	finishGame(t, h, roomID, startAt)

	for _, userID := range []int64{1, 2, 3, 4} {
		snapshot, err := h.svc.Snapshot(h.store, roomID, userID, startAt)
		if err != nil {
			t.Fatalf("snapshot %d: %v", userID, err)
		}
		raw, err := json.Marshal(snapshot)
		if err != nil {
			t.Fatalf("marshal %d: %v", userID, err)
		}
		var payload map[string]any
		if err := json.Unmarshal(raw, &payload); err != nil {
			t.Fatalf("unmarshal %d: %v", userID, err)
		}
		if hidden := hiddenCards(t, map[string]any{"room": payload}); hidden != 0 {
			t.Fatalf("user %d: %d cards hidden after finish", userID, hidden)
		}
	}
	if _, err := h.svc.Join(h.store, roomID, 5, startAt); !errors.Is(err, room.ErrRoomNotJoinable) {
		t.Fatalf("late joiner must be refused, got %v", err)
	}
}

// A clue sent after the timer ran out: the turn switches for everyone, the sender gets the rejection, nothing is lost.
func TestLateClueSwitchesTurnAndRejectsSender(t *testing.T) {
	h := newHarness(t)
	timer := room.OneMinute
	roomID := readyRoom(t, h, &timer)
	startAt := now.Add(5 * time.Second)
	started, err := h.svc.StartGame(h.store, roomID, startAt)
	if err != nil {
		t.Fatalf("start: %v", err)
	}
	startingTeam := started.ToRecord().CurrentTurn.Team
	spymaster := int64(1)
	if startingTeam == game.TeamBlue {
		spymaster = 3
	}

	outcome, err := h.run(func(tx service.RoomStore) (roomaction.Outcome, error) {
		return h.actions.SubmitClue(tx, roomID, spymaster, game.Clue{Word: "qwertyuiop", Number: 1}, startAt.Add(61*time.Second))
	})
	if err != nil {
		t.Fatalf("late clue must not be a hard error: %v", err)
	}
	if !errors.Is(outcome.ActorError, game.ErrTurnExpired) || outcome.ActorReply != nil {
		t.Fatalf("sender must be rejected without an ack: %+v", outcome)
	}
	events := eventsAfter(t, h, roomID, 0)
	if countEvents(events, "game.turn.changed") != 4 || payloadOf(t, events, "game.turn.changed")["previous_team"] != string(startingTeam) {
		t.Fatalf("everyone must hear the timer switch: %+v", events)
	}
}

// A return after the deadline succeeds like any other: the deadline no longer rejects anyone.
func TestLateReturnStillReturnsTheSender(t *testing.T) {
	h := newHarness(t)
	roomID := readyRoom(t, h, nil)
	startAt := now.Add(5 * time.Second)
	if _, err := h.svc.StartGame(h.store, roomID, startAt); err != nil {
		t.Fatalf("start: %v", err)
	}
	finishGame(t, h, roomID, startAt)

	outcome, err := h.run(func(tx service.RoomStore) (roomaction.Outcome, error) {
		return h.actions.ReturnToLobby(tx, roomID, 2, startAt.Add(61*time.Second))
	})
	if err != nil || outcome.ActorError != nil || outcome.ActorReply == nil {
		t.Fatalf("a late return must succeed like any other: err=%v outcome=%+v", err, outcome)
	}
	if countEvents(eventsAfter(t, h, roomID, 0), "room.player.returned_to_lobby") != 4 {
		t.Fatalf("one return announced to all four: %+v", eventsAfter(t, h, roomID, 0))
	}
}

// A username change reaches every member as room.player.updated, then room.state, and
// leaves seats, readiness and a running countdown as they were.
func TestProfileUpdateTellsTheRoomWithoutTouchingTheCountdown(t *testing.T) {
	h := newHarness(t)
	roomID := readyRoom(t, h, nil)
	written := len(eventsAfter(t, h, roomID, 0))

	if err := h.store.Transaction(func(tx service.RoomStore) error {
		return h.actions.HandleProfileUpdated(tx, 2, []string{"username"}, now)
	}); err != nil {
		t.Fatalf("profile update: %v", err)
	}
	events := eventsAfter(t, h, roomID, written)
	for _, member := range []int64{1, 2, 3, 4} {
		if got := eventTypesFor(events, member); len(got) != 2 || got[0] != "room.player.updated" || got[1] != "room.state" {
			t.Fatalf("member %d events = %v, want room.player.updated then room.state", member, got)
		}
	}
	payload := payloadOf(t, events, "room.player.updated")
	player := payload["player"].(map[string]any)
	if player["user_id"] != float64(2) || player["username"] != "user-2" || player["ready"] != true {
		t.Fatalf("player = %+v", player)
	}
	if fields := payload["changed_fields"].([]any); len(fields) != 1 || fields[0] != "username" {
		t.Fatalf("changed_fields = %v", fields)
	}
	if payload["room_status"] != string(room.StatusCountDown) {
		t.Fatalf("room_status = %v, want the running countdown", payload["room_status"])
	}
}

// A user without an active room, or one whose room is gone, changes nothing.
func TestProfileUpdateWithoutARoomChangesNothing(t *testing.T) {
	h := newHarness(t)
	capacity := 4
	created, err := h.svc.Create(h.store, 1, &capacity, now)
	if err != nil {
		t.Fatalf("create: %v", err)
	}
	written := len(eventsAfter(t, h, created.RoomID, 0))
	if err := h.store.Transaction(func(tx service.RoomStore) error {
		return h.actions.HandleProfileUpdated(tx, 9, []string{"avatar_url"}, now)
	}); err != nil {
		t.Fatalf("profile update of a user in no room: %v", err)
	}
	if events := eventsAfter(t, h, created.RoomID, written); len(events) != 0 {
		t.Fatalf("events = %+v, want none", events)
	}
}
