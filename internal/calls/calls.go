// Package calls coordinates LibreDesk call history, access and media rooms.
package calls

import (
	"context"
	"database/sql"
	_ "embed"
	"encoding/json"
	"errors"
	"regexp"
	"time"
)

//go:embed schema.sql
var Schema string

const MaxCapacity = 20

var (
	ErrForbidden   = errors.New("not_allowed")
	ErrInvalid     = errors.New("invalid_request")
	ErrNotFound    = errors.New("not_found")
	ErrConflict    = errors.New("conflict")
	ErrFull        = errors.New("full")
	ErrBusy        = errors.New("busy")
	ErrUnavailable = errors.New("media_unavailable")
	uuid           = regexp.MustCompile(`^[a-fA-F0-9]{8}-[a-fA-F0-9]{4}-[a-fA-F0-9]{4}-[a-fA-F0-9]{4}-[a-fA-F0-9]{12}$`)
)

// Media must report only connected identities. Delete is idempotent and
// Token signs locally, without network I/O.
type Media interface {
	Create(ctx context.Context, room string) error
	Delete(ctx context.Context, room string) error
	Token(room, identity, name string) (string, error)
	Participants(ctx context.Context, room string) ([]string, error)
}

type Store struct {
	capacity     int
	db           *sql.DB
	media        Media
	notify       func([]int, string, string)
	ticketAccess func(int, string) bool
}

func New(db *sql.DB, media Media, notify func(userIDs []int, threadID, callID string)) *Store {
	return &Store{db: db, media: media, notify: notify, capacity: MaxCapacity}
}

// SetCapacity must run before serving any requests.
func (s *Store) SetCapacity(n int) {
	if n >= 2 && n <= MaxCapacity {
		s.capacity = n
	}
}

// SetTicketAccess installs a current staff ACL check. Configure once before
// starting reconciliation. The callback may run concurrently for different rooms.
func (s *Store) SetTicketAccess(allowed func(actor int, ticket string) bool) {
	s.ticketAccess = allowed
}

type Participant struct {
	ID   int    `json:"id"`
	Name string `json:"name"`
}

type Call struct {
	ID               string        `json:"id"`
	ThreadID         string        `json:"thread_id"`
	ConversationUUID string        `json:"conversation_uuid"`
	Title            string        `json:"title"`
	HostID           int           `json:"host_id"`
	HostName         string        `json:"host_name"`
	Kind             string        `json:"kind"`
	Mode             string        `json:"mode"`
	State            string        `json:"state"`
	CreatedAt        time.Time     `json:"created_at"`
	RingUntil        *time.Time    `json:"ring_until"`
	ConnectedAt      *time.Time    `json:"connected_at"`
	EndedAt          *time.Time    `json:"ended_at"`
	Reason           string        `json:"reason"`
	Participants     []Participant `json:"participants"`
	Count            int           `json:"count"`
	Capacity         int           `json:"capacity"`
	Declined         bool          `json:"declined"`
}

func (s *Store) Get(ctx context.Context, actor int, callID string) (Call, error) {
	if !uuid.MatchString(callID) {
		return Call{}, ErrInvalid
	}
	items, err := s.read(ctx, actor, callID)
	if err != nil {
		return Call{}, err
	}
	if len(items) == 0 {
		return Call{}, ErrNotFound
	}
	return items[0], nil
}

func (s *Store) List(ctx context.Context, actor int) ([]Call, error) {
	return s.read(ctx, actor, "")
}

// Apply access before limiting history. Late members see the current roster
// of an open call, but never a historical card predating their membership.
func (s *Store) read(ctx context.Context, actor int, callID string) ([]Call, error) {
	rows, err := s.db.QueryContext(ctx, `
        WITH visible AS (
            SELECT c.*, t.kind, t.title, v.uuid AS ticket, COALESCE(me.declined,false) AS declined
            FROM calls c
            JOIN users u ON u.id=$1 AND u.deleted_at IS NULL AND u.enabled
            LEFT JOIN chat_threads t ON t.id=c.thread_id
            LEFT JOIN chat_memberships m ON m.thread_id=t.id AND m.user_id=u.id AND m.left_at IS NULL
            LEFT JOIN conversations v ON v.id=c.conversation_id
            LEFT JOIN call_seats me ON me.call_id=c.id AND me.user_id=u.id
            WHERE (NULLIF($2,'') IS NULL OR c.id=NULLIF($2,'')::uuid)
              AND c.state <> 'creating'
              AND ((u.type='agent' AND (
                (m.user_id IS NOT NULL AND (c.ended_at IS NULL OR c.created_at >= m.joined_at))
                OR (v.id IS NOT NULL AND me.staff)))
                OR ($2<>'' AND u.type IN ('contact','visitor') AND u.id=c.contact_id AND u.id=v.contact_id))
        ), selected AS (
            SELECT * FROM visible WHERE ended_at IS NULL
            UNION ALL
            (SELECT * FROM visible WHERE ended_at IS NOT NULL ORDER BY created_at DESC LIMIT 100)
        )
        SELECT c.id, COALESCE(c.thread_id::text,''), COALESCE(c.ticket::text,''),
            CASE WHEN c.kind='direct' THEN COALESCE((
                SELECT trim(concat_ws(' ',u.first_name,u.last_name)) FROM chat_memberships m
                JOIN users u ON u.id=m.user_id WHERE m.thread_id=c.thread_id
                AND m.left_at IS NULL AND m.user_id<>$1 LIMIT 1
            ),'Private call') WHEN c.kind='group' THEN c.title ELSE 'Customer call' END,
            COALESCE(c.host_id,0), trim(concat_ws(' ',h.first_name,h.last_name)),
            COALESCE(c.kind,'ticket'), c.mode, c.state, c.created_at, c.ring_until, c.connected_at,
            c.ended_at,c.reason,c.declined,
            COALESCE((SELECT json_agg(json_build_object('id',p.user_id,'name',
                trim(concat_ws(' ',u.first_name,u.last_name))) ORDER BY p.joined_at,p.user_id)
                FROM call_seats p JOIN users u ON u.id=p.user_id WHERE p.call_id=c.id
                AND p.joined_at IS NOT NULL AND (c.ended_at IS NOT NULL OR p.present)), '[]')
        FROM selected c LEFT JOIN users h ON h.id=c.host_id
        ORDER BY c.created_at DESC`, actor, callID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	items := []Call{}
	for rows.Next() {
		c := Call{Capacity: s.capacity}
		var participants []byte
		if err := rows.Scan(&c.ID, &c.ThreadID, &c.ConversationUUID, &c.Title, &c.HostID, &c.HostName,
			&c.Kind, &c.Mode, &c.State, &c.CreatedAt, &c.RingUntil, &c.ConnectedAt, &c.EndedAt, &c.Reason,
			&c.Declined, &participants); err != nil {
			return nil, err
		}
		if err := json.Unmarshal(participants, &c.Participants); err != nil {
			return nil, err
		}
		c.Count = len(c.Participants)
		items = append(items, c)
	}
	return items, rows.Err()
}

// broadcast runs after commit. Delivery is best effort, clients also resync.
func (s *Store) broadcast(ctx context.Context, id string) {
	if s.notify == nil {
		return
	}
	rows, err := s.db.QueryContext(ctx, `
        SELECT COALESCE(c.thread_id::text,''),u.id FROM calls c
        LEFT JOIN chat_memberships m ON m.thread_id=c.thread_id AND m.left_at IS NULL
        LEFT JOIN call_seats p ON c.conversation_id IS NOT NULL AND p.call_id=c.id AND p.staff
        JOIN users u ON u.id=COALESCE(m.user_id,p.user_id)
        WHERE c.id=$1 AND u.enabled AND u.type='agent' AND u.deleted_at IS NULL`, id)
	if err != nil {
		return
	}
	defer rows.Close()
	var thread string
	var ids []int
	for rows.Next() {
		var user int
		if rows.Scan(&thread, &user) != nil {
			return
		}
		ids = append(ids, user)
	}
	if rows.Err() == nil && len(ids) > 0 {
		s.notify(ids, thread, id)
	}
}
