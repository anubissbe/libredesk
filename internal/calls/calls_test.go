package calls

import (
	"encoding/json"
	"strings"
	"testing"
	"time"
)

func TestCallLifecycle(t *testing.T) {
	now := time.Unix(100, 0)
	ringUntil := now.Add(30 * time.Second)
	c := liveCall{kind: "group", state: "ringing", host: 1, now: now, ringUntil: &ringUntil}
	both := roster{seats: 2, present: 2, hostSeated: true}
	pending := roster{seats: 2, present: 1, hostSeated: true}
	c.now = ringUntil
	if reason := c.advance(pending, false, false); reason != "" || c.state != "ringing" {
		t.Fatalf("reserved seat counted as connected, or cut off early: %+v %q", c, reason)
	}
	if reason := c.advance(both, false, true); reason != "" || c.state != "active" {
		t.Fatalf("connection: %+v %q", c, reason)
	}
	c.now = c.now.Add(time.Second)
	c.advance(pending, false, true)
	if c.aloneSince == nil {
		t.Fatal("did not start grace period")
	}
	c.now = c.now.Add(29 * time.Second)
	if reason := c.advance(both, false, true); reason != "" || c.aloneSince != nil {
		t.Fatalf("recovery: %+v %q", c, reason)
	}
	remaining := roster{seats: 1, present: 1, successor: 2}
	if reason := c.advance(remaining, true, true); reason != "" || c.host != 2 {
		t.Fatalf("transfer: %+v %q", c, reason)
	}
	c.now = c.now.Add(time.Minute)
	if reason := c.advance(remaining, false, false); reason != "timeout" {
		t.Fatalf("lone party: %q", reason)
	}
}

func TestExpiryAndTicketRules(t *testing.T) {
	now := time.Unix(100, 0)
	for _, tc := range []struct {
		kind, state string
		people      roster
		hostLeft    bool
		reason      string
	}{
		{"direct", "ringing", roster{}, false, "missed"},
		{"group", "ringing", roster{seats: 1, present: 1, hostSeated: true}, false, "missed"},
		{"group", "active", roster{}, true, "left"},
		{"ticket", "active", roster{seats: 1, present: 1}, true, "left"},
		{"ticket", "active", roster{seats: 2, present: 1, staff: 1, hostSeated: true}, false, "left"},
		{"ticket", "active", roster{seats: 2, present: 2, staff: 1, presentStaff: 1, successor: 3}, true, ""},
	} {
		c := liveCall{state: tc.state, kind: tc.kind, now: now, ringUntil: &now, host: 1}
		if reason := c.advance(tc.people, tc.hostLeft, true); reason != tc.reason {
			t.Errorf("%+v => %q", tc, reason)
		}
		if tc.reason == "" && c.host != 3 {
			t.Error("wrong successor")
		}
	}
}

func TestValidationAndPublicResponse(t *testing.T) {
	s := New(nil, nil, nil)
	const id = "550e8400-e29b-41d4-a716-446655440000"
	ctx := t.Context()
	for _, tc := range [][4]string{{id, id, "video", id}, {"", "", "video", id}, {"", "bad", "video", id}, {id, "", "x", id}, {id, "", "audio", ""}} {
		if _, err := s.Start(ctx, 1, tc[0], tc[1], tc[2], tc[3]); err != ErrInvalid {
			t.Errorf("%v: %v", tc, err)
		}
	}
	if _, err := s.Start(ctx, 1, id, "", "audio", id); err != ErrUnavailable {
		t.Fatal(err)
	}
	if _, err := s.Join(ctx, 1, id, ""); err != ErrInvalid {
		t.Fatal(err)
	}
	if err := s.Action(ctx, 1, id, "leave", ""); err != ErrInvalid {
		t.Fatal(err)
	}
	if err := s.Evict(ctx, "bad", 1); err != ErrInvalid {
		t.Fatal(err)
	}
	b, err := json.Marshal(Call{Participants: []Participant{{ID: 1, Name: "Agent"}}})
	if err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{"room", "identity", "token", "session_id", "request_id"} {
		if strings.Contains(string(b), key) {
			t.Errorf("private field %s in %s", key, b)
		}
	}
}
