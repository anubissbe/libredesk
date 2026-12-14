package rtc

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"reflect"
	"strings"
	"testing"
	"time"
)

type roundTrip func(*http.Request) (*http.Response, error)

func (f roundTrip) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func testClient(t *testing.T) *Client {
	t.Helper()
	c, err := New("http://livekit:7880/", "ws://localhost:7880", "test", strings.Repeat("x", 32))
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func inspectGrant(t *testing.T, token string) map[string]any {
	t.Helper()
	p := strings.Split(token, ".")
	if len(p) != 3 {
		t.Fatal("missing JWT")
	}
	mac := hmac.New(sha256.New, []byte(strings.Repeat("x", 32)))
	io.WriteString(mac, p[0]+"."+p[1])
	if base64.RawURLEncoding.EncodeToString(mac.Sum(nil)) != p[2] {
		t.Fatal("incorrect signature")
	}
	b, err := base64.RawURLEncoding.DecodeString(p[1])
	if err != nil {
		t.Fatal(err)
	}
	var claims map[string]any
	if err = json.Unmarshal(b, &claims); err != nil {
		t.Fatal(err)
	}
	if claims["iss"] != "test" || claims["exp"].(float64)-claims["iat"].(float64) != 30 || int64(claims["nbf"].(float64)) > time.Now().Unix() {
		t.Fatal("wrong issuer or lifetime")
	}
	return claims
}

func TestJoinGrant(t *testing.T) {
	c := testClient(t)
	tok, err := c.Token("room-a", "p1", "Participant")
	if err != nil {
		t.Fatal(err)
	}
	claims := inspectGrant(t, tok)
	v := claims["video"].(map[string]any)
	if claims["sub"] != "p1" || v["room"] != "room-a" || v["roomJoin"] != true || v["canPublishData"] != false || v["roomCreate"] != nil || v["roomAdmin"] != nil {
		t.Fatal("incorrect participant grant")
	}
	if _, err = c.Token("", "p", ""); err == nil {
		t.Fatal("missing room accepted")
	}
	if _, err = c.Token("room", "", ""); err == nil {
		t.Fatal("missing identity accepted")
	}
}

func TestRoomRPCs(t *testing.T) {
	c := testClient(t)
	c.client.Transport = roundTrip(func(req *http.Request) (*http.Response, error) {
		if req.Method != "POST" || req.URL.Host != "livekit:7880" || req.Header.Get("Content-Type") != "application/json" {
			t.Fatal("unexpected request")
		}
		var input map[string]any
		if err := json.NewDecoder(req.Body).Decode(&input); err != nil {
			t.Fatal(err)
		}
		grant := inspectGrant(t, strings.TrimPrefix(req.Header.Get("Authorization"), "Bearer "))["video"].(map[string]any)
		if grant["room"] != "r" || grant["roomJoin"] != nil {
			t.Fatal("unscoped RPC")
		}
		body, status := "{}", 200
		switch req.URL.Path {
		case "/twirp/livekit.RoomService/CreateRoom":
			if input["name"] != "r" || input["max_participants"] != float64(20) || grant["roomCreate"] != true {
				t.Fatal(input)
			}
		case "/twirp/livekit.RoomService/ListParticipants":
			if input["room"] != "r" || grant["roomAdmin"] != true {
				t.Fatal("expected scoped room admin")
			}
			body = `{"participants":[{"identity":"a","state":"ACTIVE"},{"identity":"b","state":2},{"identity":"c","state":"JOINING"},{"identity":"d","state":"DISCONNECTED"}]}`
		case "/twirp/livekit.RoomService/DeleteRoom":
			if grant["roomCreate"] != true || input["room"] != "r" {
				t.Fatal("delete")
			}
			status = 404
		default:
			t.Fatal("unexpected endpoint")
		}
		return &http.Response{StatusCode: status, Body: io.NopCloser(strings.NewReader(body))}, nil
	})
	ctx := context.Background()
	if err := c.Create(ctx, "r"); err != nil {
		t.Fatal(err)
	}
	got, err := c.Participants(ctx, "r")
	if err != nil || !reflect.DeepEqual(got, []string{"a", "b"}) {
		t.Fatalf("participants %v %v", got, err)
	}
	if err = c.Delete(ctx, "r"); err != nil {
		t.Fatal(err)
	}
}

func TestFailureIsNotAnEmptyRoom(t *testing.T) {
	c := testClient(t)
	for _, status := range []int{200, 401, 503} {
		c.client.Transport = roundTrip(func(*http.Request) (*http.Response, error) {
			return &http.Response{StatusCode: status, Body: io.NopCloser(strings.NewReader("unreadable"))}, nil
		})
		if _, err := c.Participants(context.Background(), "r"); err == nil {
			t.Fatal(fmt.Sprintf("failure ignored, status %v", status))
		}
	}
}
func TestRequiresValidEndpoints(t *testing.T) {
	for _, raw := range []string{"ws://example.org", "https://example.org", "wss://", "wss://example.org?x=y"} {
		if _, err := New("https://example.org", raw, "test", strings.Repeat("x", 32)); err == nil {
			t.Errorf("%q accepted", raw)
		}
	}
}
