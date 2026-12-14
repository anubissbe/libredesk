// Package rtc implements the three LiveKit RoomService RPCs used by LibreDesk.
// Clients only receive a short-lived participant grant, never a service grant.
package rtc

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

type Client struct {
	capacity      int
	endpoint, key string
	secret        []byte
	client        *http.Client
}

func New(endpoint, publicURL, key, secret string) (*Client, error) {
	for i, raw := range []string{endpoint, publicURL} {
		u, err := url.Parse(raw)
		if err != nil || u.Hostname() == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" {
			return nil, errors.New("invalid LiveKit endpoint")
		}
		if i == 0 && u.Scheme != "http" && u.Scheme != "https" {
			return nil, errors.New("expected HTTP(S) for RoomService")
		}
		if i == 1 && u.Scheme != "wss" && !(u.Scheme == "ws" && (u.Hostname() == "localhost" || u.Hostname() == "127.0.0.1" || u.Hostname() == "::1")) {
			return nil, errors.New("expected WSS for public LiveKit URL")
		}
	}
	if strings.TrimSpace(key) == "" || len(secret) < 32 {
		return nil, errors.New("set a LiveKit API key and a secret of at least 32 bytes")
	}
	return &Client{capacity: 20, endpoint: strings.TrimRight(endpoint, "/"), key: key, secret: []byte(secret), client: &http.Client{
		Timeout: 5 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}}, nil
}

// sign always uses HS256. No claims or algorithm are accepted from the browser.
func (c *Client) sign(room, identity, name, grant string) (string, error) {
	if room == "" {
		return "", errors.New("missing room")
	}
	now := time.Now().Unix()
	video := map[string]any{"room": room, grant: true}
	claims := map[string]any{"iss": c.key, "iat": now, "nbf": now - 5, "exp": now + 30, "video": video}
	if grant == "roomJoin" {
		if identity == "" {
			return "", errors.New("missing identity")
		}
		claims["sub"] = identity
		claims["name"] = name
		video["canSubscribe"] = true
		video["canPublish"] = true
		video["canPublishData"] = false
		video["canPublishSources"] = []string{"microphone", "camera", "screen_share", "screen_share_audio"}
	}
	data, err := json.Marshal(claims)
	if err != nil {
		return "", err
	}
	enc := base64.RawURLEncoding
	body := enc.EncodeToString([]byte(`{"alg":"HS256","typ":"JWT"}`)) + "." + enc.EncodeToString(data)
	mac := hmac.New(sha256.New, c.secret)
	mac.Write([]byte(body))
	return body + "." + enc.EncodeToString(mac.Sum(nil)), nil
}

// SetCapacity must run before the first Create.
func (c *Client) SetCapacity(n int) {
	if n >= 2 && n <= 20 {
		c.capacity = n
	}
}

func (c *Client) Token(room, identity, name string) (string, error) {
	return c.sign(room, identity, name, "roomJoin")
}

func (c *Client) rpc(ctx context.Context, method, room string, output any) error {
	args := map[string]any{"room": room}
	grant := "roomCreate"
	switch method {
	case "CreateRoom":
		args = map[string]any{"name": room, "max_participants": c.capacity, "empty_timeout": 90, "departure_timeout": 60}
	case "ListParticipants":
		grant = "roomAdmin"
	case "DeleteRoom":
	default:
		return errors.New("unknown RoomService method")
	}
	token, err := c.sign(room, "", "", grant)
	if err != nil {
		return err
	}
	data, err := json.Marshal(args)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.endpoint+"/twirp/livekit.RoomService/"+method, bytes.NewReader(data))
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", "application/json")
	res, err := c.client.Do(req)
	if err != nil {
		return fmt.Errorf("livekit %s: %w", method, err)
	}
	defer res.Body.Close()
	if res.StatusCode == http.StatusNotFound && method == "DeleteRoom" {
		return nil
	}
	if res.StatusCode != http.StatusOK {
		return fmt.Errorf("livekit %s: status %d", method, res.StatusCode)
	}
	if output == nil {
		_, err = io.Copy(io.Discard, io.LimitReader(res.Body, 1<<16))
		return err
	}
	return json.NewDecoder(io.LimitReader(res.Body, 1<<20)).Decode(output)
}
func (c *Client) Create(ctx context.Context, room string) error {
	return c.rpc(ctx, "CreateRoom", room, nil)
}
func (c *Client) Delete(ctx context.Context, room string) error {
	return c.rpc(ctx, "DeleteRoom", room, nil)
}
func (c *Client) Participants(ctx context.Context, room string) ([]string, error) {
	var response struct {
		Participants []struct {
			Identity string          `json:"identity"`
			State    json.RawMessage `json:"state"`
		} `json:"participants"`
	}
	if err := c.rpc(ctx, "ListParticipants", room, &response); err != nil {
		return nil, err
	}
	ids := make([]string, 0, len(response.Participants))
	for _, p := range response.Participants {
		if p.Identity != "" && (string(p.State) == `"ACTIVE"` || string(p.State) == "2") {
			ids = append(ids, p.Identity)
		}
	}
	return ids, nil
}
