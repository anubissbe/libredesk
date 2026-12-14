package chat

import (
	"context"
	"database/sql"
	"errors"
	"slices"
	"strings"
)

// Messages returns the newest page by default. A positive after cursor
// fetches the next page instead. Both cursor types are exclusive.
func (s *Store) Messages(ctx context.Context, actor int, threadID string, after, before int64) ([]Message, error) {
	if after < 0 || before < 0 || (after > 0 && before > 0) {
		return nil, ErrInvalid
	}
	tx, err := s.db.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelRepeatableRead, ReadOnly: true})
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	m, err := access(ctx, tx, actor, threadID, false)
	if err != nil {
		return nil, err
	}

	order := "DESC"
	if after > 0 {
		order = "ASC"
	}
	rows, err := tx.QueryContext(ctx, `
        SELECT msg.seq, COALESCE(msg.author_id,0), `+displayName+`, msg.body, msg.created_at, msg.client_msg_id
        FROM chat_messages msg LEFT JOIN users u ON u.id = msg.author_id
        WHERE msg.thread_id = $1 AND msg.seq > $2 AND ($3::bigint = 0 OR msg.seq < $3)
        ORDER BY msg.seq `+order+` LIMIT 100`, threadID, max(after, m.joined-1), before)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	messages := make([]Message, 0)
	for rows.Next() {
		var msg Message
		if err := rows.Scan(&msg.Seq, &msg.AuthorID, &msg.AuthorName, &msg.Text, &msg.CreatedAt, &msg.ClientMsgID); err != nil {
			return nil, err
		}
		messages = append(messages, msg)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if after == 0 {
		slices.Reverse(messages)
	}
	return messages, tx.Commit()
}

func (s *Store) Send(ctx context.Context, actor int, threadID, clientMsgID, text string) (Message, error) {
	text = strings.TrimSpace(text)
	if !validText(text, 8000) || !uuid.MatchString(clientMsgID) {
		return Message{}, ErrInvalid
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return Message{}, err
	}
	defer tx.Rollback()
	m, err := access(ctx, tx, actor, threadID, true)
	if err != nil {
		return Message{}, err
	}

	msg := Message{AuthorID: actor, AuthorName: m.name}
	err = tx.QueryRowContext(ctx, `
        INSERT INTO chat_messages (thread_id,seq,author_id,client_msg_id,body) VALUES ($1,$2,$3,$4,$5)
        ON CONFLICT (thread_id,author_id,client_msg_id) DO NOTHING
        RETURNING seq,client_msg_id,body,created_at`, threadID, m.last+1, actor, clientMsgID, text).
		Scan(&msg.Seq, &msg.ClientMsgID, &msg.Text, &msg.CreatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		// Only replay identical retries from this membership period.
		err = tx.QueryRowContext(ctx, `
            SELECT seq,client_msg_id,body,created_at FROM chat_messages
            WHERE thread_id = $1 AND author_id = $2 AND client_msg_id = $3 AND seq >= $4 AND body = $5`,
			threadID, actor, clientMsgID, m.joined, text).Scan(&msg.Seq, &msg.ClientMsgID, &msg.Text, &msg.CreatedAt)
		if errors.Is(err, sql.ErrNoRows) {
			return Message{}, ErrConflict
		}
		if err != nil {
			return Message{}, err
		}
		return msg, tx.Commit()
	}
	if err != nil {
		return Message{}, err
	}
	if _, err := tx.ExecContext(ctx, `UPDATE chat_threads SET last_seq = $2, updated_at = clock_timestamp() WHERE id = $1`, threadID, msg.Seq); err != nil {
		return Message{}, err
	}
	if err := s.commit(ctx, tx, threadID); err != nil {
		return Message{}, err
	}
	return msg, nil
}

func (s *Store) Read(ctx context.Context, actor int, threadID string, seq int64) error {
	if seq < 0 {
		return ErrInvalid
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	m, err := access(ctx, tx, actor, threadID, true)
	if err != nil {
		return err
	}
	if seq > m.last {
		return ErrInvalid
	}
	if seq <= m.read {
		return tx.Commit()
	}
	if _, err := tx.ExecContext(ctx, `
        UPDATE chat_memberships SET read_seq = $3
        WHERE thread_id = $1 AND user_id = $2 AND left_at IS NULL`, threadID, actor, seq); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	if s.notify != nil {
		s.notify([]int{actor}, threadID)
	}
	return nil
}
