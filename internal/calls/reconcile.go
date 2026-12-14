package calls

import (
	"context"
	"database/sql"
	"errors"
	"sync"
	"time"
)

// Reconcile polls the media provider without holding any database lock. Failed
// reads are never interpreted as an empty room. A stale snapshot is discarded
// if another operation changed this call while the request was in flight.
func (s *Store) Reconcile(ctx context.Context) error {
	if s.media == nil {
		return ErrUnavailable
	}
	rows, err := s.db.QueryContext(ctx, `
        SELECT COALESCE(c.id::text,''),r.room,COALESCE(c.revision,0),
               c.id IS NULL OR c.ended_at IS NOT NULL,COALESCE(c.state='creating',false),
               COALESCE(v.uuid::text,'')
        FROM call_rooms r LEFT JOIN calls c ON c.id=r.call_id
        LEFT JOIN conversations v ON v.id=c.conversation_id
        WHERE c.id IS NULL OR c.state<>'creating' OR c.created_at < clock_timestamp()-interval '30 seconds'
        ORDER BY c.ended_at NULLS LAST,c.created_at`)
	if err != nil {
		return err
	}
	defer rows.Close()
	var jobs []job
	for rows.Next() {
		var j job
		if err := rows.Scan(&j.id, &j.room, &j.revision, &j.cleanup, &j.stale, &j.ticket); err != nil {
			return err
		}
		jobs = append(jobs, j)
	}
	if err := rows.Err(); err != nil {
		return err
	}
	slots := make(chan struct{}, 8)
	failures := make([]error, len(jobs))
	var wg sync.WaitGroup
	for i, j := range jobs {
		if ctx.Err() != nil {
			break
		}
		slots <- struct{}{}
		wg.Add(1)
		go func() {
			defer wg.Done()
			defer func() { <-slots }()
			failures[i] = s.reconcile(ctx, j)
		}()
	}
	wg.Wait()
	return errors.Join(ctx.Err(), errors.Join(failures...))
}

type job struct {
	id, room, ticket string
	revision         int64
	cleanup, stale   bool
}

func (s *Store) reconcile(ctx context.Context, j job) error {
	if j.cleanup {
		return s.cleanup(ctx, j.room)
	}
	denied, err := s.staffRevoked(ctx, j)
	if err != nil {
		return err
	}
	var ids []string
	var mediaErr error
	if !j.stale && !denied {
		ids, mediaErr = s.media.Participants(ctx, j.room)
	}

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	c, err := lockCall(ctx, tx, j.id)
	if errors.Is(err, ErrNotFound) {
		_ = tx.Rollback()
		return s.cleanup(ctx, j.room)
	}
	if err != nil {
		return err
	}
	if c.revision != j.revision || c.state == "ended" || c.state == "failed" {
		return nil
	}
	if j.stale {
		if c.state != "creating" {
			return nil
		}
		return s.finish(ctx, tx, c, "media_unavailable")
	}
	revoked, err := c.revoked(ctx, tx)
	if err != nil {
		return err
	}
	if denied || revoked {
		return s.finish(ctx, tx, c, "membership_changed")
	}
	if mediaErr != nil {
		var expired bool
		if err = tx.QueryRowContext(ctx, `
            UPDATE calls SET failure_since=COALESCE(failure_since,clock_timestamp())
            WHERE id=$1 RETURNING failure_since<=clock_timestamp()-interval '60 seconds'`, c.id).Scan(&expired); err != nil {
			return err
		}
		if expired {
			return errors.Join(ErrUnavailable, s.finish(ctx, tx, c, "media_unavailable"))
		}
		return errors.Join(ErrUnavailable, tx.Commit())
	}

	live := make(map[string]bool, len(ids))
	for _, id := range ids {
		live[id] = true
	}
	hostLeft, changed, err := c.observe(ctx, tx, live)
	if err != nil {
		return err
	}
	// An explicit leave can precede the provider disconnect by a few seconds.
	// Persistent unknown identities cannot be mapped to an authorized seat.
	var unknown bool
	if err = tx.QueryRowContext(ctx, `
        UPDATE calls SET failure_since=NULL, unknown_since=CASE WHEN $2
            THEN COALESCE(unknown_since,clock_timestamp()) ELSE NULL END
        WHERE id=$1 RETURNING COALESCE(unknown_since<=clock_timestamp()-interval '10 seconds',false)`,
		c.id, len(live) > 0).Scan(&unknown); err != nil {
		return err
	}
	if unknown {
		return s.finish(ctx, tx, c, "membership_changed")
	}
	return s.evaluate(ctx, tx, c, hostLeft, changed)
}

// ACL callbacks may use their own pool connections, so check outside the
// transaction. Concurrent seat changes invalidate this job via revision.
func (s *Store) staffRevoked(ctx context.Context, j job) (bool, error) {
	if s.ticketAccess == nil || j.ticket == "" || j.stale {
		return false, nil
	}
	rows, err := s.db.QueryContext(ctx, `
        SELECT host_id FROM calls WHERE id=$1 AND host_id IS NOT NULL
        UNION SELECT user_id FROM call_seats WHERE call_id=$1 AND staff AND session_id IS NOT NULL`, j.id)
	if err != nil {
		return false, err
	}
	defer rows.Close()
	var ids []int
	for rows.Next() {
		var id int
		if err := rows.Scan(&id); err != nil {
			return false, err
		}
		ids = append(ids, id)
	}
	if err := rows.Err(); err != nil {
		return false, err
	}
	for _, id := range ids {
		if !s.ticketAccess(id, j.ticket) {
			return true, nil
		}
	}
	return false, nil
}

// Revocation also covers a missed Evict callback and a changed ticket contact.
func (c liveCall) revoked(ctx context.Context, tx *sql.Tx) (bool, error) {
	if c.host == 0 {
		return true, nil
	}
	var revoked bool
	err := tx.QueryRowContext(ctx, `
        SELECT EXISTS (
            SELECT 1 FROM calls c
            LEFT JOIN conversations v ON v.id=c.conversation_id
            LEFT JOIN users g ON g.id=c.contact_id AND g.enabled AND g.deleted_at IS NULL AND g.type IN ('contact','visitor')
            WHERE c.id=$1 AND c.conversation_id IS NOT NULL AND (g.id IS NULL OR v.contact_id<>g.id)
        ) OR EXISTS (
            SELECT 1 FROM (
                SELECT $2::bigint AS uid UNION
                SELECT user_id FROM call_seats WHERE call_id=$1 AND identity IS NOT NULL
            ) issued
            JOIN calls c ON c.id=$1
            LEFT JOIN users u ON u.id=issued.uid AND u.deleted_at IS NULL AND u.enabled
            LEFT JOIN chat_memberships m ON m.thread_id=c.thread_id AND m.user_id=issued.uid AND m.left_at IS NULL
            LEFT JOIN call_seats p ON p.call_id=c.id AND p.user_id=issued.uid
            WHERE u.id IS NULL
                OR (c.thread_id IS NOT NULL AND (m.user_id IS NULL OR u.type<>'agent'))
                OR (c.conversation_id IS NOT NULL AND issued.uid<>c.contact_id
                    AND (u.type<>'agent' OR NOT COALESCE(p.staff,false)))
        )`, c.id, c.host).Scan(&revoked)
	return revoked, err
}

type seat struct {
	user     int
	identity string
	present  bool
	expires  *time.Time
}

func (c liveCall) observe(ctx context.Context, tx *sql.Tx, live map[string]bool) (bool, bool, error) {
	rows, err := tx.QueryContext(ctx, `
        SELECT user_id,identity,present,expires_at FROM call_seats WHERE call_id=$1 AND session_id IS NOT NULL`, c.id)
	if err != nil {
		return false, false, err
	}
	defer rows.Close()
	var seats []seat
	for rows.Next() {
		var p seat
		if err := rows.Scan(&p.user, &p.identity, &p.present, &p.expires); err != nil {
			return false, false, err
		}
		seats = append(seats, p)
	}
	if err := rows.Err(); err != nil {
		return false, false, err
	}
	var hostLeft, changed bool
	for _, p := range seats {
		here := live[p.identity]
		delete(live, p.identity)
		switch {
		case here && !p.present:
			_, err = tx.ExecContext(ctx, `
                UPDATE call_seats SET present=true,joined_at=COALESCE(joined_at,clock_timestamp()),expires_at=NULL
                WHERE call_id=$1 AND user_id=$2`, c.id, p.user)
		case !here && p.present:
			_, err = tx.ExecContext(ctx, `
                UPDATE call_seats SET present=false,expires_at=clock_timestamp()+interval '30 seconds'
                WHERE call_id=$1 AND user_id=$2`, c.id, p.user)
		case !here && p.expires != nil && !c.now.Before(*p.expires):
			_, err = tx.ExecContext(ctx, `UPDATE call_seats SET session_id=NULL, expires_at=NULL
                WHERE call_id=$1 AND user_id=$2`, c.id, p.user)
			if p.user == c.host {
				hostLeft = true
			}
		default:
			continue
		}
		if err != nil {
			return false, false, err
		}
		changed = true
	}
	return hostLeft, changed, nil
}

type roster struct {
	seats, present, staff, presentStaff, successor int
	hostSeated                                     bool
}

func (s *Store) evaluate(ctx context.Context, tx *sql.Tx, c liveCall, hostLeft, changed bool) error {
	var r roster
	err := tx.QueryRowContext(ctx, `
        SELECT count(*),count(*) FILTER(WHERE p.present),count(*) FILTER(WHERE p.staff),
            count(*) FILTER(WHERE p.staff AND p.present),
            COALESCE((array_agg(p.user_id ORDER BY p.present DESC,
                COALESCE(m.role='admin',false) DESC,p.reserved_at,p.user_id)
                FILTER(WHERE c.thread_id IS NOT NULL OR p.staff))[1],0),
            COALESCE(bool_or(p.user_id=c.host_id),false)
        FROM call_seats p JOIN calls c ON c.id=p.call_id
        LEFT JOIN chat_memberships m ON m.thread_id=c.thread_id AND m.user_id=p.user_id AND m.left_at IS NULL
        WHERE p.call_id=$1 AND p.session_id IS NOT NULL`, c.id).
		Scan(&r.seats, &r.present, &r.staff, &r.presentStaff, &r.successor, &r.hostSeated)
	if err != nil {
		return err
	}
	before := c
	if reason := c.advance(r, hostLeft, changed); reason != "" {
		return s.finish(ctx, tx, c, reason)
	}
	if changed || c != before {
		return s.publish(ctx, tx, c)
	}
	return tx.Commit()
}

// advance starts duration only on two distinct confirmed connections. An
// unanswered ring can be extended only by an already reserved second seat.
func (c *liveCall) advance(r roster, hostLeft, changed bool) string {
	if r.seats == 0 && changed && c.state == "active" {
		return "left"
	}
	if c.kind == "ticket" && ((r.seats > 0 && r.staff == 0) || (c.state == "active" && r.presentStaff == 0 && r.present > 0)) {
		return "left"
	}
	if hostLeft || (!r.hostSeated && r.present >= 2) {
		if r.successor == 0 {
			if c.state == "ringing" {
				return "missed"
			}
			return "left"
		}
		c.host = r.successor
	}
	if r.present >= 2 {
		c.state = "active"
		c.aloneSince = nil
		return ""
	}
	if c.state == "ringing" {
		if !c.now.Before(*c.ringUntil) && r.seats < 2 {
			return "missed"
		}
		return ""
	}
	if c.aloneSince == nil {
		now := c.now
		c.aloneSince = &now
	}
	if c.now.Sub(*c.aloneSince) >= time.Minute {
		return "timeout"
	}
	return ""
}
