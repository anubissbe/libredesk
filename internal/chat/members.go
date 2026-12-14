package chat

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"slices"
	"strings"
)

func initialMembers(actor int, kind, title string, others []int) ([]int, error) {
	ids := append([]int{actor}, others...)
	slices.Sort(ids)
	ids = slices.Compact(ids)
	if ids[0] <= 0 || len(ids) < 2 {
		return nil, ErrInvalid
	}
	switch kind {
	case "direct":
		if len(ids) != 2 {
			return nil, ErrInvalid
		}
	case "group":
		if !validText(title, 120) {
			return nil, ErrInvalid
		}
	default:
		return nil, ErrInvalid
	}
	return ids, nil
}

// addMembers inserts one new period per agent, starting after the last
// committed message. The caller rolls back the entire set on any failure.
func addMembers(ctx context.Context, tx *sql.Tx, id string, ids []int, admin int, last int64) error {
	data, err := json.Marshal(ids)
	if err != nil {
		return err
	}
	res, err := tx.ExecContext(ctx, `
        INSERT INTO chat_memberships (thread_id, user_id, role, joined_seq, read_seq)
        SELECT $1::uuid, u.id, CASE WHEN u.id = $2 THEN 'admin' ELSE 'member' END, $3::bigint, $4::bigint
        FROM users u JOIN jsonb_array_elements_text($5::jsonb) AS ids(value) ON ids.value::bigint = u.id
        WHERE `+activeAgent+`
        ON CONFLICT (thread_id, user_id) WHERE left_at IS NULL DO NOTHING`, id, admin, last+1, last, string(data))
	if err != nil {
		return err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if n != int64(len(ids)) {
		return ErrInvalid
	}
	return nil
}

func (s *Store) Create(ctx context.Context, actor int, kind, title string, memberIDs []int) (Thread, error) {
	title = strings.TrimSpace(title)
	ids, err := initialMembers(actor, kind, title, memberIDs)
	if err != nil {
		return Thread{}, err
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return Thread{}, err
	}
	defer tx.Rollback()

	var id string
	admin := actor
	created := true
	if kind == "direct" {
		admin = 0 // Neither peer can change a direct chat's membership.
		err = tx.QueryRowContext(ctx, `
            INSERT INTO chat_threads (kind,direct_low,direct_high)
            SELECT 'direct', $1::bigint, $2::bigint
            WHERE (SELECT count(*) FROM users u WHERE u.id IN ($1,$2) AND `+activeAgent+`) = 2
            ON CONFLICT (direct_low,direct_high) DO NOTHING RETURNING id`, ids[0], ids[1]).Scan(&id)
		if errors.Is(err, sql.ErrNoRows) {
			// A simultaneous opener may have just committed the pair.
			created = false
			err = tx.QueryRowContext(ctx, `
                SELECT id FROM chat_threads WHERE direct_low = $1 AND direct_high = $2`, ids[0], ids[1]).Scan(&id)
			if errors.Is(err, sql.ErrNoRows) {
				return Thread{}, ErrInvalid
			}
		}
	} else {
		err = tx.QueryRowContext(ctx, `INSERT INTO chat_threads (kind,title) VALUES ('group',$1) RETURNING id`, title).Scan(&id)
	}
	if err != nil {
		return Thread{}, err
	}
	if created {
		if err := addMembers(ctx, tx, id, ids, admin, 0); err != nil {
			return Thread{}, err
		}
	}
	result, err := list(ctx, tx, actor, id)
	if err != nil {
		return Thread{}, err
	}
	if len(result) != 1 || len(result[0].Members) != len(ids) {
		return Thread{}, ErrInvalid
	}
	if created {
		err = s.commit(ctx, tx, id)
	} else {
		err = tx.Commit()
	}
	if err != nil {
		return Thread{}, err
	}
	return result[0], nil
}

func (m membership) authorize(actor int, action string, userID int, title string) error {
	if m.kind != "group" || (m.role != "admin" && action != "leave") {
		return ErrForbidden
	}
	switch action {
	case "rename":
		if !validText(title, 120) {
			return ErrInvalid
		}
	case "add", "remove", "promote":
		if userID <= 0 || actor == userID {
			return ErrInvalid
		}
	case "leave":
		// Always targets the caller, including when a user_id was supplied.
	default:
		return ErrInvalid
	}
	return nil
}

func (s *Store) Manage(ctx context.Context, actor int, threadID, action string, userID int, title string) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	m, err := access(ctx, tx, actor, threadID, true)
	if err != nil {
		return err
	}
	title = strings.TrimSpace(title)
	if err := m.authorize(actor, action, userID, title); err != nil {
		return err
	}

	var res sql.Result
	switch action {
	case "add":
		err = addMembers(ctx, tx, threadID, []int{userID}, 0, m.last)
	case "promote":
		res, err = tx.ExecContext(ctx, `
            UPDATE chat_memberships m SET role = 'admin' FROM users u
            WHERE m.thread_id = $1 AND m.user_id = $2 AND m.left_at IS NULL
                AND u.id = m.user_id AND `+activeAgent, threadID, userID)
	case "leave", "remove":
		if action == "leave" {
			userID = actor
			if m.role == "admin" {
				var needsAdmin bool
				err = tx.QueryRowContext(ctx, `
                    SELECT count(*) > 0 AND count(*) FILTER (WHERE m.role = 'admin') = 0
                    FROM chat_memberships m JOIN users u ON u.id = m.user_id
                    WHERE m.thread_id = $1 AND m.user_id <> $2 AND m.left_at IS NULL AND `+activeAgent,
					threadID, actor).Scan(&needsAdmin)
				if err != nil {
					return err
				}
				if needsAdmin {
					return ErrConflict
				}
			}
		}
		res, err = tx.ExecContext(ctx, `
            UPDATE chat_memberships SET left_at = clock_timestamp(), left_seq = $3
            WHERE thread_id = $1 AND user_id = $2 AND left_at IS NULL`, threadID, userID, m.last)
	}
	if err != nil {
		return err
	}
	if res != nil {
		n, err := res.RowsAffected()
		if err != nil {
			return err
		}
		if n == 0 {
			return ErrNotFound
		}
	}
	_, err = tx.ExecContext(ctx, `
        UPDATE chat_threads SET updated_at = clock_timestamp(),
            title = CASE WHEN $2 = 'rename' THEN $3 ELSE title END WHERE id = $1`, threadID, action, title)
	if err != nil {
		return err
	}
	return s.commit(ctx, tx, threadID)
}
