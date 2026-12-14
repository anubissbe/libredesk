package chat

import (
	"context"
	"slices"
	"strings"
	"testing"
)

func TestInitialMembers(t *testing.T) {
	// Whichever side starts the chat, both transactions must insert the same pair.
	for _, pair := range [][2]int{{8, 3}, {3, 8}} {
		ids, err := initialMembers(pair[0], "direct", "", []int{pair[1], pair[0], pair[1]})
		if err != nil || !slices.Equal(ids, []int{3, 8}) {
			t.Fatalf("direct pair: %v, %v", ids, err)
		}
	}
	for _, tc := range []struct {
		kind, title string
		agents      []int
	}{
		{"direct", "", []int{8}},
		{"direct", "", []int{4, 5}},
		{"group", "", []int{3}},
		{"group", strings.Repeat("ü", 121), []int{3}},
		{"group", "g", []int{3, 0}},
		{"group", "g", nil},
		{"unknown", "g", []int{3}},
	} {
		if _, err := initialMembers(8, tc.kind, tc.title, tc.agents); err != ErrInvalid {
			t.Errorf("%+v: %v", tc, err)
		}
	}
	agents := make([]int, 20)
	for i := range agents {
		agents[i] = i + 1
	}
	ids, err := initialMembers(21, "group", strings.Repeat("ü", 120), agents)
	if err != nil || len(ids) != 21 {
		t.Errorf("membership over call capacity: %v, %v", ids, err)
	}
}

func TestGroupActions(t *testing.T) {
	admin := membership{kind: "group", role: "admin"}
	member := membership{kind: "group", role: "member"}
	direct := membership{kind: "direct", role: "member"}
	for _, action := range []string{"rename", "add", "remove", "promote", "leave"} {
		if err := admin.authorize(1, action, 2, "new"); err != nil {
			t.Errorf("admin %s: %v", action, err)
		}
		if err := direct.authorize(1, action, 2, "new"); err != ErrForbidden {
			t.Errorf("direct %s: %v", action, err)
		}
		if err := member.authorize(1, action, 2, "new"); (err == nil) != (action == "leave") {
			t.Errorf("member %s: %v", action, err)
		}
	}
	if admin.authorize(1, "remove", 1, "") != ErrInvalid || admin.authorize(1, "rename", 0, "") != ErrInvalid {
		t.Fatal("allowed self-removal or empty title")
	}
}

func TestMessageValidation(t *testing.T) {
	s := New(nil, nil)
	const id = "550e8400-e29b-41d4-a716-446655440000"
	for _, text := range []string{" ", "\r\n", "bad\x00text", "\xff", strings.Repeat("🟢", 8001)} {
		if _, err := s.Send(context.Background(), 1, id, id, text); err != ErrInvalid {
			t.Errorf("accepted invalid text (length %d)", len(text))
		}
	}
	if !validText(strings.Repeat("🟢", 8000), 8000) {
		t.Error("length measured in bytes")
	}
	if _, err := s.Send(context.Background(), 1, id, "invalid", "text"); err != ErrInvalid {
		t.Error("accepted invalid client message ID")
	}
	for _, bounds := range [][2]int64{{-1, 0}, {0, -1}, {1, 2}} {
		if _, err := s.Messages(context.Background(), 1, id, bounds[0], bounds[1]); err != ErrInvalid {
			t.Errorf("accepted bounds %v", bounds)
		}
	}
	if err := s.Read(context.Background(), 1, id, -1); err != ErrInvalid {
		t.Error("accepted negative read cursor")
	}
}
