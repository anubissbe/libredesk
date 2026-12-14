package calls

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"time"
)

// All seat and lifecycle mutations serialize on the call row. Revision also
// protects against stale provider snapshots obtained outside this lock.
type liveCall struct {
	id, room, thread, kind, state string
	host                          int
	revision                      int64
	now                           time.Time
	ringUntil, aloneSince         *time.Time
}

func lockCall(ctx context.Context, tx *sql.Tx, id string) (liveCall, error) {
	var c liveCall
	err := tx.QueryRowContext(ctx, `
        SELECT c.id,COALESCE(r.room::text,''),COALESCE(c.thread_id::text,''),COALESCE(t.kind,'ticket'),
            c.state,COALESCE(c.host_id,0),c.revision,clock_timestamp(),c.ring_until,c.alone_since
        FROM calls c LEFT JOIN chat_threads t ON t.id=c.thread_id
        LEFT JOIN call_rooms r ON r.call_id=c.id WHERE c.id=$1 FOR UPDATE OF c`, id).
		Scan(&c.id, &c.room, &c.thread, &c.kind, &c.state, &c.host, &c.revision, &c.now, &c.ringUntil, &c.aloneSince)
	if errors.Is(err, sql.ErrNoRows) {
		return c, ErrNotFound
	}
	return c, err
}

func (c liveCall) authorize(ctx context.Context, tx *sql.Tx, actor int) (string, bool, error) {
	var name string
	var guest bool
	var err error
	if c.thread != "" {
		err = tx.QueryRowContext(ctx, `
            SELECT trim(concat_ws(' ',u.first_name,u.last_name))
            FROM chat_memberships m JOIN users u ON u.id=m.user_id
            WHERE m.thread_id=$1 AND m.user_id=$2 AND m.left_at IS NULL
              AND u.enabled AND u.type='agent' AND u.deleted_at IS NULL FOR SHARE OF m,u`, c.thread, actor).Scan(&name)
	} else {
		err = tx.QueryRowContext(ctx, `
            SELECT trim(concat_ws(' ',u.first_name,u.last_name)),u.id=c.contact_id
            FROM calls c JOIN conversations v ON v.id=c.conversation_id AND v.contact_id=c.contact_id
            JOIN users u ON u.id=$2 AND u.enabled AND u.deleted_at IS NULL
            LEFT JOIN call_seats p ON p.call_id=c.id AND p.user_id=u.id
            WHERE c.id=$1 AND ((u.type='agent' AND p.staff) OR
                (u.type IN ('contact','visitor') AND u.id=c.contact_id)) FOR SHARE OF u`, c.id, actor).Scan(&name, &guest)
	}
	if errors.Is(err, sql.ErrNoRows) {
		return "", false, ErrForbidden
	}
	return name, guest, err
}

func (s *Store) Join(ctx context.Context, actor int, callID, sessionID string) (string, error) {
	if !uuid.MatchString(callID) || !uuid.MatchString(sessionID) {
		return "", ErrInvalid
	}
	if s.media == nil {
		return "", ErrUnavailable
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return "", err
	}
	defer tx.Rollback()
	c, err := lockCall(ctx, tx, callID)
	if err != nil {
		return "", err
	}
	name, guest, err := c.authorize(ctx, tx, actor)
	if err != nil {
		return "", err
	}
	if c.state != "ringing" && c.state != "active" {
		return "", ErrConflict
	}
	var occupied int
	var hasStaff bool
	var session, identity string
	err = tx.QueryRowContext(ctx, `
        SELECT count(*),COALESCE(bool_or(staff),false),
            COALESCE(max(session_id::text) FILTER(WHERE user_id=$2),''),
            COALESCE(max(identity::text) FILTER(WHERE user_id=$2),'')
        FROM call_seats WHERE call_id=$1 AND session_id IS NOT NULL`, callID, actor).
		Scan(&occupied, &hasStaff, &session, &identity)
	if err != nil {
		return "", err
	}
	if guest && !hasStaff {
		return "", ErrConflict
	}
	if session != "" && !strings.EqualFold(session, sessionID) {
		return "", ErrBusy
	}
	if session == "" {
		if occupied >= s.capacity {
			return "", ErrFull
		}
		if c.state == "ringing" && !c.now.Before(*c.ringUntil) {
			return "", ErrConflict
		}
		err = tx.QueryRowContext(ctx, `
            INSERT INTO call_seats(call_id,user_id,session_id,identity,reserved_at,expires_at)
            VALUES($1,$2,$3,gen_random_uuid(),clock_timestamp(),clock_timestamp()+interval '30 seconds')
            ON CONFLICT(call_id,user_id) DO UPDATE SET session_id=excluded.session_id,
                identity=excluded.identity,reserved_at=excluded.reserved_at,expires_at=excluded.expires_at,declined=false
            RETURNING identity`, callID, actor, sessionID).Scan(&identity)
		if duplicate(err) {
			return "", ErrBusy
		}
		if err != nil {
			return "", err
		}
		if _, err = tx.ExecContext(ctx, `UPDATE calls SET revision=revision+1 WHERE id=$1`, callID); err != nil {
			return "", err
		}
	}
	token, err := s.media.Token(c.room, identity, name)
	if err != nil || token == "" {
		return "", ErrUnavailable
	}
	if err = tx.Commit(); err != nil {
		return "", err
	}
	return token, nil
}

func (s *Store) Action(ctx context.Context, actor int, callID, action, sessionID string) error {
	if !uuid.MatchString(callID) || (action == "leave" && !uuid.MatchString(sessionID)) {
		return ErrInvalid
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	c, err := lockCall(ctx, tx, callID)
	if err != nil {
		return err
	}
	_, guest, err := c.authorize(ctx, tx, actor)
	if err != nil {
		return err
	}
	if c.state == "ended" || c.state == "failed" {
		return nil
	}
	switch action {
	case "end", "cancel":
		if c.host != actor {
			return ErrForbidden
		}
		if action == "cancel" {
			if c.state == "active" {
				return ErrConflict
			}
			return s.finish(ctx, tx, c, "cancelled")
		}
		return s.finish(ctx, tx, c, "ended")
	case "decline":
		if c.host == actor || c.state != "ringing" {
			return ErrConflict
		}
		result, err := tx.ExecContext(ctx, `
            INSERT INTO call_seats(call_id,user_id,declined) VALUES($1,$2,true)
            ON CONFLICT(call_id,user_id) DO UPDATE SET declined=true WHERE call_seats.session_id IS NULL`, callID, actor)
		if err != nil {
			return err
		}
		if n, err := result.RowsAffected(); err != nil {
			return err
		} else if n == 0 {
			return ErrBusy
		}
		if c.kind == "direct" || guest {
			return s.finish(ctx, tx, c, "declined")
		}
		return s.publish(ctx, tx, c)
	case "leave":
		result, err := tx.ExecContext(ctx, `
            UPDATE call_seats SET session_id=NULL,expires_at=NULL,present=false,declined=true
            WHERE call_id=$1 AND user_id=$2 AND session_id=$3`, callID, actor, sessionID)
		if err != nil {
			return err
		}
		if n, err := result.RowsAffected(); err != nil {
			return err
		} else if n == 0 {
			return nil
		}
		if c.kind == "direct" {
			return s.finish(ctx, tx, c, "left")
		}
		return s.evaluate(ctx, tx, c, actor == c.host, true)
	default:
		return ErrInvalid
	}
}

// Evict closes the entire room if a removed member could hold a room token.
// This also covers a previous seat whose token may still be valid.
func (s *Store) Evict(ctx context.Context, threadID string, userID int) error {
	if !uuid.MatchString(threadID) || userID <= 0 {
		return ErrInvalid
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var id string
	err = tx.QueryRowContext(ctx, `
        SELECT c.id FROM calls c WHERE c.thread_id=$1 AND c.ended_at IS NULL
        AND (c.host_id=$2 OR EXISTS(SELECT 1 FROM call_seats p
             WHERE p.call_id=c.id AND p.user_id=$2 AND p.identity IS NOT NULL)) FOR UPDATE`, threadID, userID).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	c, err := lockCall(ctx, tx, id)
	if err != nil {
		return err
	}
	return s.finish(ctx, tx, c, "membership_changed")
}

// finish commits the end and durable cleanup intent before touching media.
func (s *Store) finish(ctx context.Context, tx *sql.Tx, c liveCall, reason string) error {
	state := "ended"
	if reason == "media_unavailable" {
		state = "failed"
	}
	if _, err := tx.ExecContext(ctx, `
        UPDATE calls SET state=$2,ended_at=clock_timestamp(),reason=$3,
            revision=revision+1 WHERE id=$1`, c.id, state, reason); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `
        UPDATE call_seats SET session_id=NULL,expires_at=NULL,present=false
        WHERE call_id=$1 AND session_id IS NOT NULL`, c.id); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	s.broadcast(ctx, c.id)
	return s.cleanup(ctx, c.room)
}

func (s *Store) cleanup(ctx context.Context, room string) error {
	if s.media == nil || s.media.Delete(ctx, room) != nil {
		return ErrUnavailable
	}
	_, err := s.db.ExecContext(ctx, `DELETE FROM call_rooms WHERE room=$1`, room)
	return err
}

func (s *Store) publish(ctx context.Context, tx *sql.Tx, c liveCall) error {
	if _, err := tx.ExecContext(ctx, `
        UPDATE calls SET revision=revision+1,host_id=$2,state=$3,alone_since=$4,
            connected_at=CASE WHEN $3='active' THEN COALESCE(connected_at,clock_timestamp()) ELSE connected_at END
        WHERE id=$1`, c.id, c.host, c.state, c.aloneSince); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	s.broadcast(ctx, c.id)
	return nil
}
