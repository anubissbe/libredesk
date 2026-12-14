package calls

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"slices"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/abhinavxd/libredesk/internal/chat"
	"github.com/abhinavxd/libredesk/internal/testutil"
)

// Keep the provider boundary deterministic. All application queries, locks,
// constraints, notifications and transactions use the real database.
type testMedia struct {
	creates                       atomic.Int32
	deletes                       atomic.Int32
	identities                    []string
	createErr, deleteErr, pollErr error
}

func (m *testMedia) Create(context.Context, string) error { m.creates.Add(1); return m.createErr }
func (m *testMedia) Delete(context.Context, string) error { m.deletes.Add(1); return m.deleteErr }
func (m *testMedia) Token(room, identity, name string) (string, error) {
	if !uuid.MatchString(room) || !uuid.MatchString(identity) || room == identity || name == "" {
		return "", errors.New("invalid grant")
	}
	return identity, nil
}
func (m *testMedia) Participants(context.Context, string) ([]string, error) {
	return m.identities, m.pollErr
}

func check(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func request(i int) string { return fmt.Sprintf("550e8400-e29b-41d4-a716-%012d", i) }

func fixture(t *testing.T, name string) (*Store, *chat.Store, *testMedia) {
	t.Helper()
	if dsn := os.Getenv("LIBREDESK_TEST_DB_DSN"); dsn != "" {
		admin, err := sql.Open("postgres", dsn)
		check(t, err)
		defer admin.Close()
		check(t, admin.PingContext(t.Context()))
	}
	db := testutil.NewDB(t, name)
	db.MustExec(chat.Schema)
	db.MustExec(Schema)
	db.MustExec(Schema)
	db.MustExec(`INSERT INTO users (id,type,first_name)
        SELECT n,'agent','Agent '||n FROM generate_series(101,125) n`)
	db.MustExec(`INSERT INTO users (id,type,first_name) VALUES(201,'visitor','Guest'),(202,'contact','Customer')`)
	m := new(testMedia)
	return New(db.DB, m, nil), chat.New(db.DB, nil), m
}

func TestPostgresGroup(t *testing.T) {
	ctx := t.Context()
	s, ch, m := fixture(t, "calls_group")
	thread, err := ch.Create(ctx, 101, "group", "Support", []int{102, 103, 104})
	check(t, err)
	var events atomic.Int32
	s.notify = func(users []int, threadID, id string) {
		if len(users) == 0 || slices.Contains(users, 125) || threadID != thread.ID || !uuid.MatchString(id) {
			t.Errorf("unexpected event: %v %s", users, id)
		}
		events.Add(1)
	}
	if _, err := s.Start(ctx, 125, thread.ID, "", "video", request(0)); err != ErrForbidden {
		t.Fatal(err)
	}

	var starts [2]Call
	var errs [2]error
	var wg sync.WaitGroup
	start := make(chan struct{})
	for i := range starts {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			starts[i], errs[i] = s.Start(ctx, 101+i, thread.ID, "", "video", request(1+i))
		}()
	}
	close(start)
	wg.Wait()
	for _, err := range errs {
		check(t, err)
	}
	c := starts[0]
	if c.State != "ringing" || c.ID != starts[1].ID || m.creates.Load() != 1 || events.Load() != 1 {
		t.Fatalf("concurrent starts %+v", starts)
	}
	if _, err := s.Join(ctx, 125, c.ID, request(0)); err != ErrForbidden {
		t.Fatal(err)
	}
	check(t, s.Action(ctx, 103, c.ID, "decline", ""))
	view, err := s.Get(ctx, 103, c.ID)
	check(t, err)
	if !view.Declined || view.State != "ringing" {
		t.Fatal(view)
	}
	if err := s.Action(ctx, 103, c.ID, "end", ""); err != ErrForbidden {
		t.Fatal(err)
	}

	host, err := s.Join(ctx, c.HostID, c.ID, request(3))
	check(t, err)
	replay, err := s.Join(ctx, c.HostID, c.ID, request(3))
	check(t, err)
	if replay != host {
		t.Fatal("identity changed on retry")
	}
	if _, err := s.Join(ctx, c.HostID, c.ID, request(4)); err != ErrBusy {
		t.Fatal(err)
	}
	other, err := s.Join(ctx, 103, c.ID, request(5))
	check(t, err)
	m.identities = []string{host}
	check(t, s.Reconcile(ctx))
	view, err = s.Get(ctx, 103, c.ID)
	check(t, err)
	if view.State != "ringing" || view.Declined || view.Count != 1 || view.ConnectedAt != nil {
		t.Fatal(view)
	}
	m.identities = []string{host, other}
	check(t, s.Reconcile(ctx))
	view, err = s.Get(ctx, 103, c.ID)
	check(t, err)
	if view.State != "active" || view.Count != 2 || view.ConnectedAt == nil {
		t.Fatal(view)
	}
	m.pollErr = errors.New("unavailable")
	if !errors.Is(s.Reconcile(ctx), ErrUnavailable) {
		t.Fatal("provider failure ignored")
	}
	view, err = s.Get(ctx, 103, c.ID)
	check(t, err)
	if view.Count != 2 {
		t.Fatal("provider outage treated as empty")
	}
	m.pollErr = nil

	check(t, ch.Manage(ctx, 101, thread.ID, "add", 105, ""))
	if _, err = s.Get(ctx, 105, c.ID); err != nil {
		t.Fatal(err)
	}
	check(t, s.Action(ctx, c.HostID, c.ID, "leave", request(3)))
	view, err = s.Get(ctx, 103, c.ID)
	check(t, err)
	if view.HostID != 103 || view.State != "active" {
		t.Fatal(view)
	}
	check(t, ch.Manage(ctx, 101, thread.ID, "remove", 103, ""))
	if _, err = s.Join(ctx, 103, c.ID, request(5)); err != ErrForbidden {
		t.Fatal(err)
	}
	m.deleteErr = errors.New("retry")
	if err := s.Evict(ctx, thread.ID, 103); err != ErrUnavailable {
		t.Fatal(err)
	}
	m.deleteErr = nil
	check(t, s.Reconcile(ctx))
	if m.deletes.Load() != 2 {
		t.Fatal("cleanup not retried")
	}
	view, err = s.Get(ctx, 101, c.ID)
	check(t, err)
	if view.Reason != "membership_changed" || view.Count != 2 || view.EndedAt == nil {
		t.Fatal(view)
	}
	for _, actor := range []int{103, 105, 125} {
		items, err := s.List(ctx, actor)
		check(t, err)
		if len(items) != 0 {
			t.Fatalf("actor %d saw history", actor)
		}
	}
	replayCall, err := s.Start(ctx, 101, thread.ID, "", "video", request(1))
	check(t, err)
	if replayCall.ID != c.ID || replayCall.State != "ended" || m.creates.Load() != 1 {
		t.Fatal("retry reopened a call")
	}
}

func TestPostgresCapacityAndBusy(t *testing.T) {
	ctx := t.Context()
	s, ch, _ := fixture(t, "calls_capacity")
	s.SetCapacity(3)
	members := make([]int, 3)
	for i := range members {
		members[i] = 102 + i
	}
	group, err := ch.Create(ctx, 101, "group", "Support", members)
	check(t, err)
	direct, err := ch.Create(ctx, 122, "direct", "", []int{101})
	check(t, err)
	one, err := s.Start(ctx, 101, group.ID, "", "audio", request(1))
	check(t, err)
	two, err := s.Start(ctx, 122, direct.ID, "", "video", request(2))
	check(t, err)
	_, err = s.Join(ctx, 101, one.ID, request(101))
	check(t, err)
	if _, err = s.Join(ctx, 101, two.ID, request(3)); err != ErrBusy {
		t.Fatal(err)
	}
	check(t, s.Action(ctx, 101, two.ID, "decline", ""))
	var wg sync.WaitGroup
	var errs [3]error
	for i, actor := range members {
		wg.Add(1)
		go func() { defer wg.Done(); _, errs[i] = s.Join(ctx, actor, one.ID, request(actor)) }()
	}
	wg.Wait()
	rejected := 0
	for _, err := range errs {
		if err == ErrFull {
			rejected++
			continue
		}
		check(t, err)
	}
	if rejected != 1 {
		t.Fatalf("4 contenders, %d rejected", rejected)
	}
	check(t, s.Action(ctx, 101, one.ID, "cancel", ""))
	var occupied int
	check(t, s.db.QueryRow(`SELECT count(*) FROM call_seats WHERE session_id IS NOT NULL`).Scan(&occupied))
	if occupied != 0 {
		t.Fatalf("%d seats leaked", occupied)
	}
}

func TestPostgresTicket(t *testing.T) {
	ctx := t.Context()
	s, _, m := fixture(t, "calls_ticket")
	var ticket string
	check(t, s.db.QueryRow(`
        WITH box AS (INSERT INTO inboxes(name,channel) VALUES('Support','livechat') RETURNING id)
        INSERT INTO conversations(contact_id,inbox_id,status_id,subject)
        SELECT 201,box.id,(SELECT min(id) FROM conversation_statuses),'Private subject' FROM box RETURNING uuid`).Scan(&ticket))
	m.createErr = errors.New("outage")
	if _, err := s.Start(ctx, 101, "", ticket, "video", request(1)); err != ErrUnavailable {
		t.Fatal(err)
	}
	m.createErr = nil
	c, err := s.Start(ctx, 101, "", ticket, "video", request(2))
	check(t, err)
	if c.RingUntil == nil || c.RingUntil.Sub(c.CreatedAt) < 120*time.Second {
		t.Fatal("missing ticket invite window")
	}
	if c.Kind != "ticket" || c.ThreadID != "" || c.Title == "Private subject" {
		t.Fatal(c)
	}
	if _, err = s.Join(ctx, 201, c.ID, request(3)); err != ErrConflict {
		t.Fatal(err)
	}
	host, err := s.Join(ctx, 101, c.ID, request(4))
	check(t, err)
	for _, actor := range []int{102, 202} {
		if _, err = s.Join(ctx, actor, c.ID, request(5)); err != ErrForbidden {
			t.Fatal(err)
		}
	}
	guest, err := s.Join(ctx, 201, c.ID, request(6))
	check(t, err)
	m.identities = []string{host, guest}
	check(t, s.Reconcile(ctx))
	if items, err := s.List(ctx, 201); err != nil || len(items) != 0 {
		t.Fatalf("guest history %v %v", items, err)
	}
	staff, err := s.Start(ctx, 102, "", ticket, "video", request(7))
	check(t, err)
	if staff.ID != c.ID || staff.State != "active" {
		t.Fatal(staff)
	}
	check(t, s.Action(ctx, 101, c.ID, "leave", request(4)))
	view, err := s.Get(ctx, 201, c.ID)
	check(t, err)
	if view.State != "ended" || view.Count != 2 {
		t.Fatal(view)
	}

	// Recheck the staff ACL even if no client calls an application endpoint.
	s.SetTicketAccess(func(actor int, id string) bool { return actor != 101 || id != ticket })
	revoked, err := s.Start(ctx, 101, "", ticket, "video", request(8))
	check(t, err)
	check(t, s.Reconcile(ctx))
	view, err = s.Get(ctx, 101, revoked.ID)
	check(t, err)
	if view.State != "ended" || view.Reason != "membership_changed" {
		t.Fatal(view)
	}

	// Even when a hard delete cascades, retain the provider cleanup task.
	_, err = s.Start(ctx, 102, "", ticket, "video", request(9))
	check(t, err)
	_, err = s.db.ExecContext(ctx, `DELETE FROM conversations WHERE uuid=$1`, ticket)
	check(t, err)
	before := m.deletes.Load()
	check(t, s.Reconcile(ctx))
	check(t, s.Reconcile(ctx))
	if m.deletes.Load() != before+1 {
		t.Fatal("orphaned room not cleaned exactly once")
	}
}
