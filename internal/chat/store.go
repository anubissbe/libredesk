// Package chat stores private agent conversations independently of tickets.
package chat

import (
	"context"
	"database/sql"
	_ "embed"
	"encoding/json"
	"errors"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"
)

// Schema is safe to apply on both upgrades and fresh installations.
//
//go:embed schema.sql
var Schema string

var (
	ErrForbidden = errors.New("chat: forbidden")
	ErrInvalid   = errors.New("chat: invalid input")
	ErrNotFound  = errors.New("chat: not found")
	ErrConflict  = errors.New("chat: conflict")
)

type Thread struct {
	ID                 string    `json:"id"`
	MembershipID       string    `json:"membership_id"`
	MembershipJoinedAt time.Time `json:"membership_joined_at"`
	Kind               string    `json:"kind"`
	Title              string    `json:"title"`
	Members            []Member  `json:"members"`
	Unread             int64     `json:"unread"`
	LastSeq            int64     `json:"last_seq"`
	LastMessage        string    `json:"last_message"`
	UpdatedAt          time.Time `json:"updated_at"`
}

type Member struct {
	ID   int    `json:"id"`
	Name string `json:"name"`
	Role string `json:"role"`
}

type Message struct {
	Seq         int64     `json:"seq"`
	AuthorID    int       `json:"author_id"`
	AuthorName  string    `json:"author_name"`
	Text        string    `json:"text"`
	CreatedAt   time.Time `json:"created_at"`
	ClientMsgID string    `json:"client_msg_id"`
}

type Store struct {
	db     *sql.DB
	notify func([]int, string)
}

func New(db *sql.DB, notify func(userIDs []int, threadID string)) *Store {
	return &Store{db: db, notify: notify}
}

var uuid = regexp.MustCompile(`(?i)^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`)

func validText(text string, limit int) bool {
	return text != "" && utf8.ValidString(text) && !strings.ContainsRune(text, 0) && utf8.RuneCountInString(text) <= limit
}

const activeAgent = "u.type = 'agent' AND u.enabled AND u.deleted_at IS NULL"
const displayName = "btrim(concat_ws(' ', u.first_name, u.last_name))"

type membership struct {
	kind, role, name   string
	joined, read, last int64
}

// Writers serialize on the thread. Check membership in a separate statement
// after waiting for the lock so a concurrent leave or rejoin takes effect.
func access(ctx context.Context, tx *sql.Tx, actor int, id string, write bool) (membership, error) {
	var m membership
	if !uuid.MatchString(id) {
		return m, ErrInvalid
	}
	if write {
		var locked string
		err := tx.QueryRowContext(ctx, `
            SELECT id FROM chat_threads WHERE id = $1 AND EXISTS (
                SELECT 1 FROM chat_memberships WHERE thread_id = $1 AND user_id = $2 AND left_at IS NULL
            ) FOR UPDATE`, id, actor).Scan(&locked)
		if errors.Is(err, sql.ErrNoRows) {
			return m, ErrForbidden
		}
		if err != nil {
			return m, err
		}
	}
	err := tx.QueryRowContext(ctx, `
        SELECT t.kind, m.role, `+displayName+`, m.joined_seq, m.read_seq, t.last_seq
        FROM chat_memberships m JOIN chat_threads t ON t.id = m.thread_id
        JOIN users u ON u.id = m.user_id
        WHERE m.thread_id = $1 AND m.user_id = $2 AND m.left_at IS NULL AND `+activeAgent,
		id, actor).Scan(&m.kind, &m.role, &m.name, &m.joined, &m.read, &m.last)
	if errors.Is(err, sql.ErrNoRows) {
		return m, ErrForbidden
	}
	return m, err
}

func (s *Store) commit(ctx context.Context, tx *sql.Tx, id string) error {
	if s.notify == nil {
		return tx.Commit()
	}
	rows, err := tx.QueryContext(ctx, `
        SELECT m.user_id FROM chat_memberships m JOIN users u ON u.id = m.user_id
        WHERE m.thread_id = $1 AND m.left_at IS NULL AND `+activeAgent+` ORDER BY m.user_id`, id)
	if err != nil {
		return err
	}
	defer rows.Close()
	var ids []int
	for rows.Next() {
		var user int
		if err := rows.Scan(&user); err != nil {
			return err
		}
		ids = append(ids, user)
	}
	if err := rows.Err(); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	if len(ids) > 0 {
		s.notify(ids, id)
	}
	return nil
}

type queryer interface {
	QueryContext(context.Context, string, ...any) (*sql.Rows, error)
}

func (s *Store) List(ctx context.Context, actor int) ([]Thread, error) {
	return list(ctx, s.db, actor, "")
}

// Use one snapshot for the member list, latest visible message and unread
// count. Sending a message never implicitly marks other messages as read.
func list(ctx context.Context, db queryer, actor int, id string) ([]Thread, error) {
	query := `
        SELECT t.id, me.id, me.joined_at, t.kind, t.title, t.updated_at,
            COALESCE(last.seq, 0), COALESCE(last.body, ''),
            (SELECT count(*) FROM chat_messages msg
                WHERE msg.thread_id = t.id AND msg.seq > me.read_seq AND msg.author_id IS DISTINCT FROM $1),
            (SELECT json_agg(json_build_object('id', u.id, 'name', ` + displayName + `, 'role', m.role) ORDER BY u.id)
                FROM chat_memberships m JOIN users u ON u.id = m.user_id
                WHERE m.thread_id = t.id AND m.left_at IS NULL AND ` + activeAgent + `)
        FROM chat_memberships me
        JOIN users u ON u.id = me.user_id
        JOIN chat_threads t ON t.id = me.thread_id
        LEFT JOIN chat_messages last ON last.thread_id = t.id AND last.seq = t.last_seq AND last.seq >= me.joined_seq
        WHERE me.user_id = $1 AND me.left_at IS NULL AND ` + activeAgent
	args := []any{actor}
	if id != "" {
		query += " AND t.id = $2"
		args = append(args, id)
	}
	rows, err := db.QueryContext(ctx, query+" ORDER BY t.updated_at DESC, t.id", args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	threads := make([]Thread, 0)
	for rows.Next() {
		var t Thread
		var members []byte
		if err := rows.Scan(&t.ID, &t.MembershipID, &t.MembershipJoinedAt, &t.Kind, &t.Title, &t.UpdatedAt, &t.LastSeq, &t.LastMessage, &t.Unread, &members); err != nil {
			return nil, err
		}
		if err := json.Unmarshal(members, &t.Members); err != nil {
			return nil, err
		}
		if t.Kind == "direct" {
			for _, member := range t.Members {
				if member.ID != actor {
					t.Title = member.Name
				}
			}
		}
		threads = append(threads, t)
	}
	return threads, rows.Err()
}
