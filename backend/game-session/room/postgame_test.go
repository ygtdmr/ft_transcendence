package room

import (
	"testing"
	"time"
)

func TestPostGameExpiryReturnsPendingMembersToLobby(t *testing.T) {
	now := time.Date(2026, 11, 8, 12, 0, 0, 0, time.UTC)
	host := int64(42)
	r := Room{Status: StatusPostGame, MaxPlayers: 4, HostUserID: &host, PostGameEndsAt: &now}
	members := []RoomMember{
		{UserID: host, State: StateInLobby},
		{UserID: 43, State: StatePostGame, Ready: true},
		{UserID: 44, State: StatePostGame},
	}

	early, err := r.ExpirePostGame(RoomInput{Members: members}, now.Add(-time.Second))
	if err != nil || len(early.ReturnedMembers) != 0 || r.Status != StatusPostGame {
		t.Fatalf("before the deadline nothing should change: result=%+v err=%v", early, err)
	}

	result, err := r.ExpirePostGame(RoomInput{Members: members}, now)
	if err != nil || len(result.ReturnedMembers) != 2 {
		t.Fatalf("expiry: result=%+v err=%v", result, err)
	}
	for _, member := range result.ReturnedMembers {
		if member.State != StateInLobby || member.Ready {
			t.Fatalf("member %d should be back in the lobby and not ready: %+v", member.UserID, member)
		}
	}
	if r.Status != StatusWaiting || r.PostGameEndsAt != nil || r.HostUserID == nil || *r.HostUserID != host {
		t.Fatalf("room should wait with the same host: %+v", r)
	}
}

func TestEmptyRoomClosesAfterTimeout(t *testing.T) {
	now := time.Date(2026, 11, 8, 12, 0, 0, 0, time.UTC)
	host := int64(42)
	r := Room{Status: StatusWaiting, MaxPlayers: 4, HostUserID: &host}
	members := []RoomMember{{UserID: host, State: StateInLobby}}
	if _, err := r.Leave(RoomInput{Members: members}, host, DepartureExited, now); err != nil {
		t.Fatalf("leave: %v", err)
	}
	if r.HostUserID != nil || r.EmptySince == nil || !r.EmptySince.Equal(now) || r.CloseAt == nil || !r.CloseAt.Equal(now.Add(300*time.Second)) {
		t.Fatalf("empty room should start the closure timer: %+v", r)
	}

	t.Run("closes at deadline", func(t *testing.T) {
		retained := r
		if retained.CloseIfEmpty(RoomInput{}, now.Add(299*time.Second)) {
			t.Fatal("room closed before deadline")
		}
		if !retained.CloseIfEmpty(RoomInput{}, now.Add(300*time.Second)) {
			t.Fatal("room did not close at deadline")
		}
	})
	t.Run("join cancels closure", func(t *testing.T) {
		retained := r
		member, err := retained.Join(RoomInput{}, 43, now.Add(time.Second))
		if err != nil || retained.HostUserID == nil || *retained.HostUserID != 43 || retained.CloseAt != nil || retained.EmptySince != nil {
			t.Fatalf("join: room=%+v err=%v", retained, err)
		}
		if retained.CloseIfEmpty(RoomInput{Members: []RoomMember{member}}, now.Add(300*time.Second)) {
			t.Fatal("occupied room closed")
		}
	})
}
