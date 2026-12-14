package main

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/abhinavxd/libredesk/internal/calls"
	"github.com/abhinavxd/libredesk/internal/chat"
	"github.com/alicebob/miniredis/v2"
	"github.com/golang-jwt/jwt/v5"
	"github.com/google/uuid"
	"github.com/redis/go-redis/v9"
)

func TestCollaborationSchema(t *testing.T) {
	raw, err := os.ReadFile("../schema.sql")
	if err != nil {
		t.Fatal(err)
	}
	for _, part := range []string{chat.Schema, calls.Schema} {
		if !strings.Contains(string(raw), strings.TrimSpace(part)) {
			t.Fatal("install and upgrade SQL differ")
		}
	}
}

func TestCollaborationEvent(t *testing.T) {
	key, secret := "provider", strings.Repeat("x", 40)
	body := []byte(`{"event":"participant_left"}`)
	sum := sha256.Sum256(body)
	signed := jwt.NewWithClaims(jwt.SigningMethodHS256, jwt.MapClaims{"iss": key, "exp": time.Now().Unix() + 30, "sha256": base64.StdEncoding.EncodeToString(sum[:])})
	token, err := signed.SignedString([]byte(secret))
	if err != nil {
		t.Fatal(err)
	}
	if !validLivekitEvent(token, body, key, secret) || !validLivekitEvent("Bearer "+token, body, key, secret) {
		t.Fatal("valid signed hint rejected")
	}
	if validLivekitEvent(token, append(body, ' '), key, secret) || validLivekitEvent(token, body, "other", secret) || validLivekitEvent("", body, key, secret) {
		t.Fatal("invalid update accepted")
	}
}

func TestCollaborationGuestPass(t *testing.T) {
	ctx := context.Background()
	cache := miniredis.RunT(t)
	client := redis.NewClient(&redis.Options{Addr: cache.Addr()})
	defer client.Close()
	app := &App{redis: client}
	p := guestPass{Call: uuid.NewString(), Ticket: uuid.NewString(), Contact: 100, Approval: uuid.NewString()}
	code, err := issuePass(ctx, app, "enter", p, time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	if _, e := readPass(ctx, app, "leave", code, true); e != calls.ErrForbidden {
		t.Fatal("scope mismatch")
	}
	got, e := readPass(ctx, app, "enter", code, true)
	if e != nil || got != p {
		t.Fatal("wrong guest pass", e)
	}
	if _, e = readPass(ctx, app, "enter", code, true); e != calls.ErrForbidden {
		t.Fatal("reused pass")
	}
	code, err = issuePass(ctx, app, "enter", p, time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	cache.FastForward(61 * time.Second)
	if _, e = readPass(ctx, app, "enter", code, true); e != calls.ErrForbidden {
		t.Fatal("expired pass")
	}
	if err = client.Set(ctx, waitingKey(p.Call), p.Approval, time.Minute).Err(); err != nil {
		t.Fatal(err)
	}
	call := calls.Call{ID: p.Call}
	if _, err = decideGuest(ctx, app, call, uuid.NewString(), "admit"); err != calls.ErrConflict {
		t.Fatal("decision for stale guest")
	}
	if _, err = decideGuest(ctx, app, call, p.Approval, "admit"); err != nil {
		t.Fatal(err)
	}
	if _, err = decideGuest(ctx, app, call, p.Approval, "refuse"); err != calls.ErrConflict {
		t.Fatal("second decision accepted")
	}
}
