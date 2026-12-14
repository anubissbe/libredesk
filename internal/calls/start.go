package calls

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"time"
)

// Start requires the caller to validate conversation access for each ticket
// start. A second authorized agent can explicitly join the same ticket call.
func (s *Store) Start(ctx context.Context, actor int, threadID, conversationUUID, mode, requestID string) (Call, error) {
	if (threadID == "") == (conversationUUID == "") || !uuid.MatchString(threadID+conversationUUID) ||
		!uuid.MatchString(requestID) || (mode != "audio" && mode != "video") {
		return Call{}, ErrInvalid
	}
	if s.media == nil {
		return Call{}, ErrUnavailable
	}
	id, room, err := s.reserveCall(ctx, actor, threadID, conversationUUID, mode, requestID)
	if err != nil {
		return Call{}, err
	}
	if room == "" {
		// The winner may still be creating the room outside the transaction.
		wait, cancel := context.WithTimeout(ctx, 10*time.Second)
		defer cancel()
		for {
			var state string
			if err := s.db.QueryRowContext(wait, `SELECT state FROM calls WHERE id=$1`, id).Scan(&state); err != nil {
				return Call{}, err
			}
			if state != "creating" {
				if state == "failed" {
					return Call{}, ErrUnavailable
				}
				if threadID == "" {
					s.broadcast(ctx, id)
				}
				return s.Get(ctx, actor, id)
			}
			select {
			case <-wait.Done():
				return Call{}, ErrUnavailable
			case <-time.After(100 * time.Millisecond):
			}
		}
	}

	createCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	createErr := s.media.Create(createCtx, room)
	// Settle our reservation even when the initiating client disconnected.
	settle, done := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
	defer done()
	if createErr != nil {
		if _, err = s.db.ExecContext(settle, `
            UPDATE calls SET state='failed', reason='media_unavailable',ended_at=clock_timestamp()
            WHERE id=$1 AND state='creating'`, id); err != nil {
			return Call{}, err
		}
		s.broadcast(settle, id)
		_ = s.cleanup(settle, room)
		return Call{}, ErrUnavailable
	}
	result, err := s.db.ExecContext(settle, `
        UPDATE calls SET state='ringing',ring_until=clock_timestamp()+
            CASE WHEN conversation_id IS NULL THEN interval '30 seconds' ELSE interval '120 seconds' END
        WHERE id=$1 AND state='creating'`, id)
	if err != nil {
		return Call{}, err
	}
	if n, err := result.RowsAffected(); err != nil {
		return Call{}, err
	} else if n == 0 {
		// A membership change or timeout won during Create.
		if err := s.cleanup(settle, room); err != nil {
			return Call{}, err
		}
		return Call{}, ErrConflict
	}
	s.broadcast(settle, id)
	return s.Get(ctx, actor, id)
}

// Serialize starts on the context row. Only the transaction that creates a
// new call gets its room name back. A replay never creates a replacement.
func (s *Store) reserveCall(ctx context.Context, actor int, thread, ticket, mode, request string) (string, string, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return "", "", err
	}
	defer tx.Rollback()

	var conversationID, contactID sql.NullInt64
	var ok bool
	if thread != "" {
		err = tx.QueryRowContext(ctx, `
            SELECT true FROM chat_threads t JOIN chat_memberships m ON m.thread_id=t.id
            JOIN users u ON u.id=m.user_id
            WHERE t.id=$1 AND m.user_id=$2 AND m.left_at IS NULL
              AND u.enabled AND u.type='agent' AND u.deleted_at IS NULL
            FOR UPDATE OF t FOR SHARE OF m,u`, thread, actor).Scan(&ok)
	} else {
		err = tx.QueryRowContext(ctx, `
            SELECT v.id, v.contact_id FROM conversations v
            JOIN users u ON u.id=$2 AND u.enabled AND u.type='agent' AND u.deleted_at IS NULL
            JOIN users g ON g.id=v.contact_id AND g.enabled AND g.deleted_at IS NULL AND g.type IN ('contact','visitor')
            WHERE v.uuid=$1 FOR UPDATE OF v FOR SHARE OF u,g`, ticket, actor).Scan(&conversationID, &contactID)
	}
	if errors.Is(err, sql.ErrNoRows) {
		return "", "", ErrForbidden
	}
	if err != nil {
		return "", "", err
	}

	var id, room, oldThread, oldTicket string
	err = tx.QueryRowContext(ctx, `
        SELECT c.id, COALESCE(c.thread_id::text,''), COALESCE(v.uuid::text,'')
        FROM call_requests r JOIN calls c ON c.id=r.call_id
        LEFT JOIN conversations v ON v.id=c.conversation_id WHERE r.user_id=$1 AND r.request_id=$2`,
		actor, request).Scan(&id, &oldThread, &oldTicket)
	if err == nil {
		if !strings.EqualFold(thread, oldThread) || !strings.EqualFold(ticket, oldTicket) {
			return "", "", ErrConflict
		}
		return id, "", tx.Commit()
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return "", "", err
	}

	var sameGuest bool
	err = tx.QueryRowContext(ctx, `
        SELECT id, contact_id IS NOT DISTINCT FROM $3::bigint FROM calls
        WHERE (thread_id=NULLIF($1,'')::uuid OR conversation_id=$2) AND ended_at IS NULL FOR UPDATE`,
		thread, conversationID, contactID).Scan(&id, &sameGuest)
	if err == nil && !sameGuest {
		return "", "", ErrConflict
	}
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return "", "", err
	}
	var busy bool
	if err = tx.QueryRowContext(ctx, `
        SELECT EXISTS(SELECT 1 FROM call_seats WHERE user_id=$1 AND session_id IS NOT NULL
                      AND call_id IS DISTINCT FROM NULLIF($2,'')::uuid)`, actor, id).Scan(&busy); err != nil {
		return "", "", err
	}
	if busy {
		return "", "", ErrBusy
	}
	if id == "" {
		if err = tx.QueryRowContext(ctx, `
            INSERT INTO calls(thread_id,conversation_id,contact_id,host_id,mode,state)
            VALUES(NULLIF($1,'')::uuid,$2,$3,$4,$5,'creating') RETURNING id`,
			thread, conversationID, contactID, actor, mode).Scan(&id); err != nil {
			return "", "", err
		}
		if err = tx.QueryRowContext(ctx, `INSERT INTO call_rooms(call_id) VALUES($1) RETURNING room`, id).Scan(&room); err != nil {
			return "", "", err
		}
	}
	if ticket != "" {
		if _, err = tx.ExecContext(ctx, `
            INSERT INTO call_seats(call_id,user_id,staff) VALUES($1,$2,true)
            ON CONFLICT(call_id,user_id) DO UPDATE SET staff=true`, id, actor); err != nil {
			return "", "", err
		}
	}
	if _, err = tx.ExecContext(ctx, `INSERT INTO call_requests(user_id,request_id,call_id) VALUES($1,$2,$3)`,
		actor, request, id); err != nil {
		if duplicate(err) {
			return "", "", ErrConflict
		}
		return "", "", err
	}
	return id, room, tx.Commit()
}

func duplicate(err error) bool {
	var pgErr interface{ SQLState() string }
	return errors.As(err, &pgErr) && pgErr.SQLState() == "23505"
}
