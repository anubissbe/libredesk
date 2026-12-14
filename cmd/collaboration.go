package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"time"

	amodels "github.com/abhinavxd/libredesk/internal/auth/models"
	"github.com/abhinavxd/libredesk/internal/calls"
	"github.com/abhinavxd/libredesk/internal/chat"
	"github.com/abhinavxd/libredesk/internal/envelope"
	"github.com/abhinavxd/libredesk/internal/rtc"
	wsmodels "github.com/abhinavxd/libredesk/internal/ws/models"
	"github.com/zerodha/fastglue"
)

type collaboration struct {
	chat      *chat.Store
	calls     *calls.Store
	publicURL string
	guests    bool
	wake      chan struct{}
}

func initCollaboration(app *App) *collaboration {
	if !ko.Bool("collaboration.enabled") {
		return nil
	}
	service := &collaboration{wake: make(chan struct{}, 1)}
	service.chat = chat.New(app.db.DB, func(users []int, thread string) {
		notifyCollaboration(app, users, "chat.updated", thread, "")
	})
	if !ko.Bool("calls.enabled") {
		return service
	}
	service.publicURL = ko.String("calls.public_url")
	media, err := rtc.New(ko.String("calls.service_url"), service.publicURL, ko.String("calls.api_key"), ko.String("calls.api_secret"))
	if err != nil {
		app.lo.Error("calls disabled due to invalid config", "error", err)
		return service
	}
	service.guests = ko.Bool("calls.guests")
	service.calls = calls.New(app.db.DB, media, func(users []int, thread, call string) {
		notifyCollaboration(app, users, "call.updated", thread, call)
	})
	n := ko.Int("calls.max_participants")
	if n == 0 {
		n = calls.MaxCapacity
	}
	if n < 2 || n > calls.MaxCapacity {
		app.lo.Error("invalid calls.max_participants, calls disabled")
		service.calls = nil
		service.guests = false
		return service
	}
	service.calls.SetCapacity(n)
	media.SetCapacity(n)
	service.calls.SetTicketAccess(func(actor int, ticket string) bool { return ticketAccess(app, actor, ticket) })
	return service
}

// The existing WS hub interprets an empty target list as a broadcast.
// Use invalidations only. Each client refetches through normal access checks.
func notifyCollaboration(app *App, users []int, kind, thread, call string) {
	if len(users) == 0 {
		return
	}
	data, err := json.Marshal(wsmodels.Message{Type: kind, Data: map[string]string{"thread_id": thread, "call_id": call}})
	if err == nil {
		app.wsHub.BroadcastMessage(wsmodels.BroadcastMessage{Users: users, Data: data})
	}
}

func (s *collaboration) reconcile(app *App) {
	ticker := time.NewTicker(4 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-app.ctx.Done():
			return
		case <-ticker.C:
		case <-s.wake:
		}
		ctx, cancel := context.WithTimeout(app.ctx, 15*time.Second)
		if err := s.calls.Reconcile(ctx); err != nil && app.ctx.Err() == nil {
			app.lo.Error("call reconciliation failed", "error", err)
		}
		cancel()
	}
}

func initCollaborationRoutes(g *fastglue.Fastglue) {
	g.GET("/chats", authPage(serveIndexPage))
	g.GET("/chats/{all:*}", authPage(serveIndexPage))
	g.GET("/calls", authPage(serveIndexPage))
	g.GET("/guest/call", rateLimit(serveIndexPage, "public"))
	g.GET("/api/v1/chats", agentCollab("list"))
	g.GET("/api/v1/chats/agents", agentCollab("agents"))
	g.POST("/api/v1/chats", agentCollab("create"))
	g.POST("/api/v1/chats/{thread}/manage", agentCollab("manage"))
	g.GET("/api/v1/chats/{thread}/messages", agentCollab("messages"))
	g.POST("/api/v1/chats/{thread}/messages", agentCollab("send"))
	g.POST("/api/v1/chats/{thread}/read", agentCollab("read"))
	g.POST("/api/v1/chats/{thread}/calls", agentCollab("start"))
	g.GET("/api/v1/calls", agentCollab("calls"))
	g.GET("/api/v1/calls/{call}", agentCollab("get"))
	g.POST("/api/v1/calls/{call}/{action}", agentCollab("action"))
	g.POST("/api/v1/conversations/{uuid}/calls", agentCollab("ticket"))
	g.GET("/api/v1/conversations/{uuid}/call-status", agentCollab("ticketStatus"))
	g.POST("/api/v1/conversations/{uuid}/call-decline", agentCollab("ticketDecline"))
	g.GET("/api/v1/widget/chat/conversations/{uuid}/call", rateLimit(widgetAuth(widgetCall("status")), "widget"))
	g.POST("/api/v1/widget/chat/conversations/{uuid}/call/{action}", rateLimit(widgetAuth(widgetCall("action")), "widget"))
	g.POST("/api/v1/guest/calls/{action}", rateLimit(guestCall, "public"))
	g.POST("/api/v1/integrations/livekit/events", livekitEvent)
}

type collaborationBody struct {
	Kind      string `json:"kind"`
	Title     string `json:"title"`
	Members   []int  `json:"member_ids"`
	Action    string `json:"action"`
	UserID    int    `json:"user_id"`
	Text      string `json:"text"`
	ClientID  string `json:"client_msg_id"`
	Seq       int64  `json:"seq"`
	Mode      string `json:"mode"`
	RequestID string `json:"request_id"`
	SessionID string `json:"session_id"`
}

func collabErr(r *fastglue.Request, err error) error {
	status, msg := http.StatusInternalServerError, "internal_error"
	switch {
	case errors.Is(err, chat.ErrForbidden), errors.Is(err, calls.ErrForbidden):
		status, msg = 403, "not_allowed"
	case errors.Is(err, chat.ErrInvalid), errors.Is(err, calls.ErrInvalid):
		status, msg = 400, "invalid_request"
	case errors.Is(err, chat.ErrNotFound), errors.Is(err, calls.ErrNotFound), errors.Is(err, sql.ErrNoRows):
		status, msg = 404, "not_found"
	case errors.Is(err, chat.ErrConflict), errors.Is(err, calls.ErrConflict):
		status, msg = 409, "conflict"
	case errors.Is(err, calls.ErrFull):
		status, msg = 409, "full"
	case errors.Is(err, calls.ErrBusy):
		status, msg = 409, "busy"
	case errors.Is(err, calls.ErrUnavailable), errors.Is(err, context.DeadlineExceeded):
		status, msg = 503, "media_unavailable"
	default:
		r.Context.(*App).lo.Error("collaboration operation failed", "error", err)
	}
	return r.SendErrorEnvelope(status, msg, nil, envelope.GeneralError)
}

func collabParam(r *fastglue.Request, key string) string {
	value, _ := r.RequestCtx.UserValue(key).(string)
	return value
}

func collabQuery(r *fastglue.Request, key string) (int64, error) {
	v := r.RequestCtx.QueryArgs().Peek(key)
	if len(v) == 0 {
		return 0, nil
	}
	n, err := strconv.ParseInt(string(v), 10, 64)
	if err != nil || n < 0 {
		return 0, chat.ErrInvalid
	}
	return n, nil
}

func agentCollab(op string) fastglue.FastRequestHandler {
	return auth(func(r *fastglue.Request) error {
		app := r.Context.(*App)
		s := app.collab
		if s == nil {
			return collabErr(r, chat.ErrNotFound)
		}
		actor := r.RequestCtx.UserValue("user").(amodels.User).ID
		r.RequestCtx.Response.Header.Set("Cache-Control", "no-store")
		body := collaborationBody{}
		if r.RequestCtx.IsPost() {
			if len(r.RequestCtx.PostBody()) > 65536 {
				return collabErr(r, chat.ErrInvalid)
			}
			if len(r.RequestCtx.PostBody()) > 0 && r.Decode(&body, "json") != nil {
				return collabErr(r, chat.ErrInvalid)
			}
		}
		thread := collabParam(r, "thread")
		ctx, cancel := context.WithTimeout(app.ctx, 9*time.Second)
		defer cancel()
		var result any = true
		var err error
		switch op {
		case "agents":
			result, err = directory(ctx, app, actor)
		case "list":
			result, err = s.chat.List(ctx, actor)
		case "create":
			result, err = s.chat.Create(ctx, actor, body.Kind, body.Title, body.Members)
		case "manage":
			err = s.chat.Manage(ctx, actor, thread, body.Action, body.UserID, body.Title)
			if err == nil && s.calls != nil && (body.Action == "remove" || body.Action == "leave") {
				target := body.UserID
				if body.Action == "leave" {
					target = actor
				}
				err = s.calls.Evict(ctx, thread, target)
			}
		case "messages":
			after, e := collabQuery(r, "after_seq")
			if e != nil {
				return collabErr(r, e)
			}
			before, e := collabQuery(r, "before_seq")
			if e != nil {
				return collabErr(r, e)
			}
			result, err = s.chat.Messages(ctx, actor, thread, after, before)
		case "send":
			result, err = s.chat.Send(ctx, actor, thread, body.ClientID, body.Text)
		case "read":
			err = s.chat.Read(ctx, actor, thread, body.Seq)
		default:
			if s.calls == nil {
				return collabErr(r, calls.ErrUnavailable)
			}
			result, err = agentCall(ctx, r, op, actor, body)
		}
		if err != nil {
			return collabErr(r, err)
		}
		return r.SendEnvelope(result)
	})
}

type directoryAgent struct {
	ID           int             `json:"id"`
	Name         string          `json:"name"`
	Availability string          `json:"availability_status"`
	Teams        json.RawMessage `json:"teams"`
}

func directory(ctx context.Context, app *App, actor int) ([]directoryAgent, error) {
	rows, err := app.db.QueryContext(ctx, `SELECT u.id,trim(concat_ws(' ',u.first_name,u.last_name)),u.availability_status,
  COALESCE((SELECT json_agg(json_build_object('id',t.id,'name',t.name) ORDER BY t.name)
    FROM team_members m JOIN teams t ON t.id=m.team_id WHERE m.user_id=u.id),'[]')
  FROM users u WHERE u.type='agent' AND u.enabled AND u.deleted_at IS NULL AND u.id<>$1 ORDER BY 2,u.id`, actor)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	result := []directoryAgent{}
	for rows.Next() {
		var u directoryAgent
		var teams []byte
		if err := rows.Scan(&u.ID, &u.Name, &u.Availability, &teams); err != nil {
			return nil, err
		}
		u.Teams = teams
		result = append(result, u)
	}
	return result, rows.Err()
}

func ticketAccess(app *App, actor int, ticket string) bool {
	if !app.collab.guests || ticket == "" {
		return false
	}
	user, err := app.user.GetAgentCachedOrLoad(actor)
	if err != nil || !user.Enabled {
		return false
	}
	if _, err := enforceConversationAccess(app, ticket, user); err != nil {
		return false
	}
	allowed, err := app.authz.Enforce(user, "messages", "write")
	return err == nil && allowed
}

func agentCall(ctx context.Context, r *fastglue.Request, op string, actor int, b collaborationBody) (any, error) {
	app := r.Context.(*App)
	svc := app.collab
	s := svc.calls
	switch op {
	case "start":
		return s.Start(ctx, actor, collabParam(r, "thread"), "", b.Mode, b.RequestID)
	case "ticket", "ticketStatus", "ticketDecline":
		ticket := collabParam(r, "uuid")
		if !ticketAccess(app, actor, ticket) {
			return nil, calls.ErrForbidden
		}
		if op != "ticket" {
			return ticketStatus(ctx, app, ticket, op == "ticketDecline")
		}
		call, err := s.Start(ctx, actor, "", ticket, b.Mode, b.RequestID)
		if err == nil {
			app.redis.Del(ctx, requestKey(ticket))
		}
		return call, err
	case "calls":
		list, err := s.List(ctx, actor)
		if err != nil {
			return nil, err
		}
		output := make([]calls.Call, 0, len(list))
		for _, c := range list {
			if c.ConversationUUID == "" || ticketAccess(app, actor, c.ConversationUUID) {
				output = append(output, c)
			}
		}
		return output, nil
	}
	id := collabParam(r, "call")
	c, err := s.Get(ctx, actor, id)
	if err != nil {
		return nil, err
	}
	if c.ConversationUUID != "" && !ticketAccess(app, actor, c.ConversationUUID) {
		return nil, calls.ErrForbidden
	}
	if op == "get" {
		return c, nil
	}
	action := collabParam(r, "action")
	switch action {
	case "join":
		token, err := s.Join(ctx, actor, id, b.SessionID)
		if err != nil {
			return nil, err
		}
		return map[string]string{"token": token, "url": svc.publicURL}, nil
	case "decline", "leave", "end", "cancel":
		return true, s.Action(ctx, actor, id, action, b.SessionID)
	case "admit", "refuse":
		if c.ConversationUUID == "" || c.HostID != actor || (c.State != "ringing" && c.State != "active") {
			return nil, calls.ErrForbidden
		}
		return decideGuest(ctx, app, c, b.RequestID, action)
	case "invites":
		if c.ConversationUUID == "" || c.HostID != actor {
			return nil, calls.ErrForbidden
		}
		return newTicketInvite(ctx, app, c)
	default:
		return nil, calls.ErrNotFound
	}
}
