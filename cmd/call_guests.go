package main

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"time"

	"github.com/abhinavxd/libredesk/internal/calls"
	"github.com/google/uuid"
	"github.com/redis/go-redis/v9"
	"github.com/zerodha/fastglue"
)

// Store only the hash of each short-lived capability. A link is redeemed
// once, never on a GET. Codes are confined to the URL fragment and POST body.
type guestPass struct {
	Call     string `json:"call"`
	Ticket   string `json:"ticket"`
	Contact  int    `json:"contact"`
	Session  string `json:"session,omitempty"`
	Approval string `json:"approval,omitempty"`
}

func requestKey(ticket string) string { return "ld:calls:request:" + ticket }
func waitingKey(id string) string     { return "ld:calls:waiting:" + id }
func decisionKey(id string) string    { return "ld:calls:decision:" + id }
func passKey(scope, code string) string {
	h := sha256.Sum256([]byte(code))
	return "ld:calls:" + scope + ":" + hex.EncodeToString(h[:])
}

func issuePass(ctx context.Context, app *App, scope string, p guestPass, ttl time.Duration) (string, error) {
	code := uuid.NewString()
	raw, err := json.Marshal(p)
	if err != nil {
		return "", err
	}
	if err = app.redis.Set(ctx, passKey(scope, code), raw, ttl).Err(); err != nil {
		return "", err
	}
	return code, nil
}
func readPass(ctx context.Context, app *App, scope, code string, consume bool) (guestPass, error) {
	var p guestPass
	if _, err := uuid.Parse(code); err != nil {
		return p, calls.ErrForbidden
	}
	var cmd *redis.StringCmd
	if consume {
		cmd = app.redis.GetDel(ctx, passKey(scope, code))
	} else {
		cmd = app.redis.Get(ctx, passKey(scope, code))
	}
	b, err := cmd.Bytes()
	if errors.Is(err, redis.Nil) {
		return p, calls.ErrForbidden
	}
	if err != nil {
		return p, err
	}
	if err = json.Unmarshal(b, &p); err != nil {
		return p, calls.ErrForbidden
	}
	return p, nil
}

type ticketCallStatus struct {
	Call      string `json:"call_id,omitempty"`
	Mode      string `json:"mode,omitempty"`
	Requested bool   `json:"requested"`
	Waiting   string `json:"waiting,omitempty"`
	Host      int    `json:"host_id,omitempty"`
}

func activeForTicket(ctx context.Context, app *App, ticket string, contact int) (ticketCallStatus, error) {
	var result ticketCallStatus
	err := app.db.QueryRowContext(ctx, `SELECT c.id,c.mode,COALESCE(c.host_id,0)
    FROM calls c JOIN conversations v ON v.id=c.conversation_id AND v.contact_id=c.contact_id
    WHERE v.uuid=$1 AND c.state IN ('ringing','active') AND ($2::bigint=0 OR c.contact_id=$2)`, ticket, contact).Scan(&result.Call, &result.Mode, &result.Host)
	if errors.Is(err, sql.ErrNoRows) {
		n, e := app.redis.Exists(ctx, requestKey(ticket)).Result()
		result.Requested = n == 1
		return result, e
	}
	return result, err
}

func ticketStatus(ctx context.Context, app *App, ticket string, decline bool) (any, error) {
	if decline {
		if err := app.redis.Del(ctx, requestKey(ticket)).Err(); err != nil {
			return nil, err
		}
	}
	s, err := activeForTicket(ctx, app, ticket, 0)
	if err != nil || s.Call == "" {
		return s, err
	}
	s.Waiting, err = app.redis.Get(ctx, waitingKey(s.Call)).Result()
	if errors.Is(err, redis.Nil) {
		err = nil
	}
	return s, err
}

func newTicketInvite(ctx context.Context, app *App, c calls.Call) (any, error) {
	if c.State != "active" && c.State != "ringing" {
		return nil, calls.ErrConflict
	}
	p := guestPass{Call: c.ID, Ticket: c.ConversationUUID, Approval: uuid.NewString()}
	err := app.db.QueryRowContext(ctx, `SELECT c.contact_id FROM calls c JOIN conversations v ON v.id=c.conversation_id
 WHERE c.id=$1 AND c.contact_id=v.contact_id AND c.ended_at IS NULL`, c.ID).Scan(&p.Contact)
	if err != nil {
		return nil, err
	}
	code, err := issuePass(ctx, app, "enter", p, 2*time.Minute)
	if err != nil {
		return nil, err
	}
	return map[string]string{"code": code}, nil
}

// Compare and clear the exact request seen by the host. A delayed click
// cannot approve a different visitor who requested access afterwards.
func decideGuest(ctx context.Context, app *App, c calls.Call, approval, decision string) (any, error) {
	if _, err := uuid.Parse(approval); err != nil {
		return nil, calls.ErrInvalid
	}
	n, err := app.redis.Eval(ctx, `if redis.call("GET", KEYS[1]) ~= ARGV[1] then return 0 end
 redis.call("SET", KEYS[2], ARGV[2], "EX", 60)
 redis.call("DEL", KEYS[1])
 return 1`, []string{waitingKey(c.ID), decisionKey(approval)}, approval, decision).Int()
	if err != nil {
		return nil, err
	}
	if n != 1 {
		return nil, calls.ErrConflict
	}
	return true, nil
}

func widgetCall(op string) fastglue.FastRequestHandler {
	return func(r *fastglue.Request) error {
		app := r.Context.(*App)
		r.RequestCtx.Response.Header.Set("Cache-Control", "no-store")
		if app.collab == nil || !app.collab.guests {
			return collabErr(r, calls.ErrNotFound)
		}
		ticket := collabParam(r, "uuid")
		contact, v, err := getContactConversation(r, ticket)
		if err != nil || canReply(r, v) != nil {
			return collabErr(r, calls.ErrForbidden)
		}
		ctx, cancel := context.WithTimeout(app.ctx, 9*time.Second)
		defer cancel()
		status, err := activeForTicket(ctx, app, ticket, contact)
		if err != nil {
			return collabErr(r, err)
		}
		if op == "status" {
			return r.SendEnvelope(map[string]any{"active": status.Call != "", "mode": status.Mode, "requested": status.Requested})
		}
		action := collabParam(r, "action")
		switch action {
		case "request":
			if status.Call != "" {
				return collabErr(r, calls.ErrConflict)
			}
			if _, err = app.redis.SetNX(ctx, requestKey(ticket), contact, 2*time.Minute).Result(); err != nil {
				return collabErr(r, err)
			}
			var assigned int
			if e := app.db.QueryRowContext(ctx, `SELECT COALESCE(assigned_user_id,0) FROM conversations WHERE uuid=$1`, ticket).Scan(&assigned); e == nil && assigned > 0 {
				notifyCollaboration(app, []int{assigned}, "call.updated", "", "")
			}
		case "decline":
			if status.Call == "" {
				err = app.redis.Del(ctx, requestKey(ticket)).Err()
			} else {
				err = app.collab.calls.Action(ctx, contact, status.Call, "decline", "")
			}
		case "handoff":
			if status.Call == "" {
				return collabErr(r, calls.ErrNotFound)
			}
			code, e := issuePass(ctx, app, "enter", guestPass{Call: status.Call, Ticket: ticket, Contact: contact}, time.Minute)
			if e != nil {
				return collabErr(r, e)
			}
			return r.SendEnvelope(map[string]string{"code": code})
		default:
			return collabErr(r, calls.ErrNotFound)
		}
		if err != nil {
			return collabErr(r, err)
		}
		return r.SendEnvelope(true)
	}
}

func guestCall(r *fastglue.Request) error {
	app := r.Context.(*App)
	r.RequestCtx.Response.Header.Set("Cache-Control", "no-store")
	if app.collab == nil || !app.collab.guests {
		return collabErr(r, calls.ErrNotFound)
	}
	var body struct {
		Code string `json:"code"`
	}
	if len(r.RequestCtx.PostBody()) > 512 || r.Decode(&body, "json") != nil {
		return collabErr(r, calls.ErrInvalid)
	}
	ctx, cancel := context.WithTimeout(app.ctx, 9*time.Second)
	defer cancel()
	scope := collabParam(r, "action")
	switch scope {
	case "enter", "poll", "leave":
	default:
		return collabErr(r, calls.ErrNotFound)
	}
	p, err := readPass(ctx, app, scope, body.Code, scope != "poll")
	if err != nil {
		return collabErr(r, err)
	}
	if scope == "leave" {
		if err := app.collab.calls.Action(ctx, p.Contact, p.Call, "leave", p.Session); err != nil {
			return collabErr(r, err)
		}
		return r.SendEnvelope(true)
	}
	if scope == "poll" {
		decision, e := app.redis.Get(ctx, decisionKey(p.Approval)).Result()
		if errors.Is(e, redis.Nil) {
			if waiting, _ := app.redis.Get(ctx, waitingKey(p.Call)).Result(); waiting != p.Approval {
				return collabErr(r, calls.ErrForbidden)
			}
			return r.SendEnvelope(map[string]any{"waiting": true})
		}
		if e != nil {
			return collabErr(r, e)
		}
		if decision != "admit" {
			return collabErr(r, calls.ErrForbidden)
		}
		if _, err = readPass(ctx, app, scope, body.Code, true); err != nil {
			return collabErr(r, err)
		}
	}
	c, err := app.collab.calls.Get(ctx, p.Contact, p.Call)
	if err != nil || p.Ticket != c.ConversationUUID || (c.State != "active" && c.State != "ringing") || !ticketAccess(app, c.HostID, p.Ticket) {
		return collabErr(r, calls.ErrForbidden)
	}
	if scope == "enter" && p.Approval != "" {
		ok, e := app.redis.SetNX(ctx, waitingKey(c.ID), p.Approval, 90*time.Second).Result()
		if e != nil {
			return collabErr(r, e)
		}
		if !ok {
			return collabErr(r, calls.ErrBusy)
		}
		code, e := issuePass(ctx, app, "poll", p, 2*time.Minute)
		if e != nil {
			return collabErr(r, e)
		}
		notifyCollaboration(app, []int{c.HostID}, "call.updated", "", c.ID)
		return r.SendEnvelope(map[string]any{"waiting": true, "code": code, "challenge": p.Approval[:6]})
	}
	p.Session = uuid.NewString()
	receipt, err := issuePass(ctx, app, "leave", p, 12*time.Hour)
	if err != nil {
		return collabErr(r, err)
	}
	token, err := app.collab.calls.Join(ctx, p.Contact, c.ID, p.Session)
	if err != nil {
		app.redis.Del(ctx, passKey("leave", receipt))
		return collabErr(r, err)
	}
	// No internal IDs, chat messages or ticket references in the guest view.
	return r.SendEnvelope(map[string]any{"call": map[string]string{"id": c.ID, "mode": c.Mode, "kind": "ticket", "title": "Support call"},
		"url": app.collab.publicURL, "token": token, "session_id": p.Session, "receipt": receipt})
}
