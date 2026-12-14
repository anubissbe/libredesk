package main

import (
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"strings"
	"time"

	"github.com/abhinavxd/libredesk/internal/calls"
	"github.com/golang-jwt/jwt/v5"
	"github.com/zerodha/fastglue"
)

type livekitClaims struct {
	jwt.RegisteredClaims
	Checksum string `json:"sha256"`
}

func validLivekitEvent(auth string, raw []byte, key, secret string) bool {
	if len(raw) == 0 || len(raw) > 1048576 || key == "" || len(secret) < 32 {
		return false
	}
	claims := new(livekitClaims)
	token, err := jwt.ParseWithClaims(strings.TrimPrefix(auth, "Bearer "), claims, func(t *jwt.Token) (any, error) {
		return []byte(secret), nil
	}, jwt.WithIssuer(key), jwt.WithExpirationRequired(), jwt.WithLeeway(5*time.Second), jwt.WithValidMethods([]string{"HS256"}))
	if err != nil || !token.Valid {
		return false
	}
	supplied, err := base64.StdEncoding.DecodeString(claims.Checksum)
	expected := sha256.Sum256(raw)
	return err == nil && subtle.ConstantTimeCompare(supplied, expected[:]) == 1
}

// A webhook is only a wake-up hint. Never transition a call based on event
// order or payload. Reconciliation checks RoomService and the current DB state.
func livekitEvent(r *fastglue.Request) error {
	app := r.Context.(*App)
	s := app.collab
	if s == nil || s.calls == nil {
		return collabErr(r, calls.ErrNotFound)
	}
	if !validLivekitEvent(string(r.RequestCtx.Request.Header.Peek("Authorization")), r.RequestCtx.PostBody(), ko.String("calls.api_key"), ko.String("calls.api_secret")) {
		return collabErr(r, calls.ErrForbidden)
	}
	select {
	case s.wake <- struct{}{}:
	default:
	}
	r.RequestCtx.SetStatusCode(204)
	return nil
}
