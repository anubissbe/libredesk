package chat

import (
	"database/sql"
	"fmt"
	"os"
	"slices"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/abhinavxd/libredesk/internal/testutil"
)

func check(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func chatDB(t *testing.T, name string) *sql.DB {
	t.Helper()
	// A configured CI database must be reachable. testutil normally skips
	// when the optional local test database is not running.
	if dsn := os.Getenv("LIBREDESK_TEST_DB_DSN"); dsn != "" {
		admin, err := sql.Open("postgres", dsn)
		check(t, err)
		defer admin.Close()
		check(t, admin.PingContext(t.Context()))
	}
	db := testutil.NewDB(t, name)
	db.MustExec(Schema)
	db.MustExec(Schema)
	db.MustExec(`INSERT INTO users (id,type,first_name,enabled,deleted_at) VALUES
        (101,'agent','Agent A',true,NULL),
        (102,'agent','Agent B',true,NULL),
        (103,'agent','Agent C',true,NULL),
        (104,'agent','Agent D',true,NULL),
        (105,'contact','Contact',true,NULL),
        (106,'agent','Disabled',false,NULL),
        (107,'agent','Deleted',true,now())`)
	return db.DB
}

// Release all contenders together. Report errors only after all transactions
// have finished so no worker can be left using a closed test database.
func concurrent[T any](t *testing.T, n int, fn func(int) (T, error)) []T {
	t.Helper()
	start := make(chan struct{})
	results, errs := make([]T, n), make([]error, n)
	var ready, done sync.WaitGroup
	ready.Add(n)
	done.Add(n)
	for i := range n {
		go func() {
			defer done.Done()
			ready.Done()
			<-start
			results[i], errs[i] = fn(i)
		}()
	}
	ready.Wait()
	close(start)
	done.Wait()
	for _, err := range errs {
		check(t, err)
	}
	return results
}

func clientID(i int) string {
	return fmt.Sprintf("550e8400-e29b-41d4-a716-%012d", i)
}

func singleThread(t *testing.T, s *Store, actor int) Thread {
	t.Helper()
	threads, err := s.List(t.Context(), actor)
	check(t, err)
	if len(threads) != 1 {
		t.Fatalf("expected one thread for %d, got %v", actor, threads)
	}
	return threads[0]
}

func TestPostgresDirect(t *testing.T) {
	ctx := t.Context()
	db := chatDB(t, "chat_direct")
	var events atomic.Int32
	s := New(db, func(ids []int, id string) {
		if !slices.Equal(ids, []int{101, 102}) || !uuid.MatchString(id) {
			t.Errorf("wrong recipients or thread: %v %q", ids, id)
		}
		events.Add(1)
	})
	threads := concurrent(t, 2, func(i int) (Thread, error) {
		return s.Create(ctx, 101+i, "direct", "", []int{102 - i})
	})
	id := threads[0].ID
	if threads[1].ID != id || threads[0].Title != "Agent B" || threads[1].Title != "Agent A" || events.Load() != 1 {
		t.Fatalf("opening the same pair yielded %+v (%d events)", threads, events.Load())
	}
	if err := s.Manage(ctx, 101, id, "add", 103, ""); err != ErrForbidden {
		t.Fatalf("changed direct membership: %v", err)
	}
	retries := concurrent(t, 8, func(int) (Message, error) {
		return s.Send(ctx, 101, id, clientID(1), "first")
	})
	for _, msg := range retries {
		if msg.Seq != 1 || msg.Text != "first" || !msg.CreatedAt.Equal(retries[0].CreatedAt) || events.Load() != 2 {
			t.Fatalf("retry was not idempotent: %+v (%d events)", retries, events.Load())
		}
	}
	if _, err := s.Send(ctx, 101, id, clientID(1), "different"); err != ErrConflict {
		t.Fatalf("different payload with the same ID: %v", err)
	}
	concurrent(t, 20, func(i int) (Message, error) {
		return s.Send(ctx, 101, id, clientID(i+2), "concurrent")
	})
	for i := 22; i <= 104; i++ {
		_, err := s.Send(ctx, 101, id, clientID(i), "next")
		check(t, err)
	}
	if singleThread(t, s, 101).Unread != 0 || singleThread(t, s, 102).Unread != 104 {
		t.Fatal("wrong unread counts")
	}
	for _, page := range []struct{ after, before, first, n int64 }{
		{0, 0, 5, 100}, {0, 5, 1, 4}, {1, 0, 2, 100}, {100, 0, 101, 4}, {0, 1, 0, 0},
	} {
		msgs, err := s.Messages(ctx, 102, id, page.after, page.before)
		check(t, err)
		if msgs == nil || int64(len(msgs)) != page.n {
			t.Fatalf("page %+v got %d messages", page, len(msgs))
		}
		for i, msg := range msgs {
			if msg.Seq != page.first+int64(i) || msg.AuthorID != 101 || msg.AuthorName != "Agent A" {
				t.Fatalf("page %+v, index %d: %+v", page, i, msg)
			}
		}
	}
	var readEvents int
	s = New(db, func(ids []int, threadID string) {
		if !slices.Equal(ids, []int{102}) || threadID != id {
			t.Errorf("misdirected read event: %v %q", ids, threadID)
		}
		readEvents++
	})
	check(t, s.Read(ctx, 102, id, 100))
	check(t, s.Read(ctx, 102, id, 50))
	if err := s.Read(ctx, 102, id, 105); err != ErrInvalid || singleThread(t, s, 102).Unread != 4 || readEvents != 1 {
		t.Fatalf("stale or future cursor changed state (%v, %d events)", err, readEvents)
	}
	s = New(db, nil)
	msg, err := s.Send(ctx, 102, id, clientID(1), "reply")
	check(t, err)
	if msg.Seq != 105 || singleThread(t, s, 102).Unread != 4 || singleThread(t, s, 101).Unread != 1 {
		t.Fatal("reply changed unread history or reused another author's client ID")
	}
}

func TestPostgresGroup(t *testing.T) {
	ctx := t.Context()
	db := chatDB(t, "chat_group")
	var recipients []int
	s := New(db, func(ids []int, id string) {
		recipients = ids
		// Another connection must already see the committed membership.
		var n int
		check(t, db.QueryRowContext(ctx, `
            SELECT count(*) FROM chat_memberships WHERE thread_id=$1 AND left_at IS NULL`, id).Scan(&n))
		if n != len(ids) || n == 0 {
			t.Errorf("membership event before commit or empty: %d / %v", n, ids)
		}
	})
	for _, other := range []int{105, 106, 107, 999} {
		if _, err := s.Create(ctx, 101, "group", "Group", []int{102, other}); err != ErrInvalid {
			t.Fatalf("invalid agent %d accepted: %v", other, err)
		}
		if _, err := s.Create(ctx, 101, "direct", "", []int{other}); err != ErrInvalid {
			t.Fatalf("invalid direct agent %d accepted: %v", other, err)
		}
	}
	group, err := s.Create(ctx, 101, "group", " Group ", []int{102})
	check(t, err)
	id := group.ID
	if group.Title != "Group" || group.Members[0].Role != "admin" || !slices.Equal(recipients, []int{101, 102}) {
		t.Fatalf("unexpected group: %+v, notified %v", group, recipients)
	}
	denied := func(actor int) {
		t.Helper()
		list, err := s.List(ctx, actor)
		check(t, err)
		if list == nil || len(list) != 0 {
			t.Fatalf("unexpected threads for %d: %+v", actor, list)
		}
		if _, err := s.Messages(ctx, actor, id, 0, 0); err != ErrForbidden {
			t.Fatalf("messages for %d: %v", actor, err)
		}
		if _, err := s.Send(ctx, actor, id, clientID(5), "test"); err != ErrForbidden {
			t.Fatalf("send for %d: %v", actor, err)
		}
		if err := s.Read(ctx, actor, id, 0); err != ErrForbidden {
			t.Fatalf("read for %d: %v", actor, err)
		}
		if err := s.Manage(ctx, actor, id, "leave", 101, ""); err != ErrForbidden {
			t.Fatalf("leave for %d: %v", actor, err)
		}
	}
	denied(104)
	denied(105)
	if err := s.Manage(ctx, 102, id, "rename", 0, "Renamed"); err != ErrForbidden {
		t.Fatalf("ordinary member renamed group: %v", err)
	}
	if err := s.Manage(ctx, 101, id, "leave", 0, ""); err != ErrConflict {
		t.Fatalf("last admin left before transfer: %v", err)
	}
	check(t, s.Manage(ctx, 101, id, "rename", 0, "Renamed"))
	_, err = s.Send(ctx, 101, id, clientID(1), "before")
	check(t, err)
	check(t, s.Manage(ctx, 101, id, "add", 103, ""))
	assertEmpty := func() {
		t.Helper()
		thread := singleThread(t, s, 103)
		if thread.Title != "Renamed" || thread.Unread != 0 || thread.LastMessage != "" || thread.LastSeq != 0 {
			t.Fatalf("leaked previous preview: %+v", thread)
		}
		msgs, err := s.Messages(ctx, 103, id, 0, 0)
		check(t, err)
		if len(msgs) != 0 {
			t.Fatalf("leaked previous messages: %+v", msgs)
		}
	}
	assertEmpty()
	firstPeriod := singleThread(t, s, 103).MembershipID
	_, err = s.Send(ctx, 103, id, clientID(2), "first period")
	check(t, err)
	check(t, s.Manage(ctx, 101, id, "remove", 103, ""))
	denied(103)
	_, err = s.Send(ctx, 102, id, clientID(3), "between")
	check(t, err)
	if !slices.Equal(recipients, []int{101, 102}) {
		t.Fatalf("notified removed user: %v", recipients)
	}
	check(t, s.Manage(ctx, 101, id, "add", 103, ""))
	assertEmpty()
	if current := singleThread(t, s, 103).MembershipID; current == firstPeriod || !uuid.MatchString(current) {
		t.Fatalf("membership period did not change: %q -> %q", firstPeriod, current)
	}
	if _, err := s.Send(ctx, 103, id, clientID(2), "first period"); err != ErrConflict {
		t.Fatalf("retry returned old message: %v", err)
	}
	_, err = s.Send(ctx, 101, id, clientID(4), "after")
	check(t, err)
	msgs, err := s.Messages(ctx, 103, id, 1, 0)
	check(t, err)
	if len(msgs) != 1 || msgs[0].Seq != 4 || singleThread(t, s, 103).Unread != 1 {
		t.Fatalf("wrong rejoin history: %+v", msgs)
	}
	var closed, current int
	check(t, db.QueryRowContext(ctx, `
        SELECT count(*) FILTER (WHERE joined_seq=2 AND left_seq=2 AND left_at IS NOT NULL),
               count(*) FILTER (WHERE joined_seq=4 AND left_at IS NULL)
        FROM chat_memberships WHERE thread_id=$1 AND user_id=103`, id).Scan(&closed, &current))
	if closed != 1 || current != 1 {
		t.Fatalf("expected two periods, got %d closed, %d current", closed, current)
	}
	check(t, s.Manage(ctx, 101, id, "promote", 102, ""))
	check(t, s.Manage(ctx, 101, id, "leave", 102, ""))
	denied(101)
	check(t, s.Manage(ctx, 102, id, "rename", 0, "New admin"))
	_, err = db.ExecContext(ctx, "UPDATE users SET enabled=false WHERE id=103")
	check(t, err)
	denied(103)
}
