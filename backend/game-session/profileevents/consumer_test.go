package profileevents_test

import (
	"errors"
	"fmt"
	"testing"

	"game-session/profileevents"
	"game-session/service"
)

func body(eventType, payload string) []byte {
	return []byte(fmt.Sprintf(`{"event_id":"e-1","event_type":%q,"occurred_at":"2026-12-13T10:00:00Z","payload":%s}`, eventType, payload))
}

func TestDecodeReadsTheUserAndTheChangedField(t *testing.T) {
	change, err := profileevents.Decode(body("user.profile.updated",
		`{"user_id":7,"username":"new_name","avatar_url":"/a/7.svg","recipient_user_ids":[7],"changed_fields":["username"]}`))
	if err != nil || change.EventID != "e-1" || change.UserID != 7 || len(change.ChangedFields) != 1 || change.ChangedFields[0] != "username" {
		t.Fatalf("change = %+v, err = %v", change, err)
	}
}

func TestDecodeWithoutChangedFieldsNamesBoth(t *testing.T) {
	change, err := profileevents.Decode(body("user.profile.updated", `{"user_id":7,"username":"x","avatar_url":"/a"}`))
	if err != nil || fmt.Sprint(change.ChangedFields) != "[username avatar_url]" {
		t.Fatalf("change = %+v, err = %v", change, err)
	}
}

func TestDecodeRejectsWhatCanNeverApply(t *testing.T) {
	for name, raw := range map[string][]byte{
		"not json":          []byte("{"),
		"no event id":       []byte(`{"event_type":"user.profile.updated","payload":{"user_id":7}}`),
		"other event type":  body("friend.removed", `{"user_id":7}`),
		"no user":           body("user.profile.updated", `{"username":"x"}`),
		"unknown field":     body("user.profile.updated", `{"user_id":7,"changed_fields":["email"]}`),
		"field named twice": body("user.profile.updated", `{"user_id":7,"changed_fields":["username","username"]}`),
	} {
		if _, err := profileevents.Decode(raw); !errors.Is(err, profileevents.ErrMalformed) {
			t.Errorf("%s: err = %v, want ErrMalformed", name, err)
		}
	}
}

func TestSettle(t *testing.T) {
	valid := body("user.profile.updated", `{"user_id":7,"changed_fields":["avatar_url"]}`)
	failWith := func(err error) profileevents.Apply {
		return func(profileevents.Change) error { return err }
	}
	unavailable := fmt.Errorf("%w: status 503", service.ErrProfileSourceUnavailable)
	other := errors.New("connection reset")
	cases := []struct {
		name        string
		body        []byte
		redelivered bool
		apply       profileevents.Apply
		want        profileevents.Outcome
	}{
		{"applied", valid, false, failWith(nil), profileevents.Ack},
		{"malformed", []byte("{"), false, failWith(nil), profileevents.Reject},
		{"user service down", valid, true, failWith(unavailable), profileevents.Retry},
		{"other failure, first time", valid, false, failWith(other), profileevents.Retry},
		{"other failure, again", valid, true, failWith(other), profileevents.Reject},
	}
	for _, c := range cases {
		if got, _, _ := profileevents.Settle(c.body, c.redelivered, c.apply); got != c.want {
			t.Errorf("%s: outcome = %d, want %d", c.name, got, c.want)
		}
	}
}
