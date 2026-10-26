package vaccinestore_test

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gregperez/hachikapp-backend/internal/core/domain"
)

const stale = 72 * time.Hour

func (f fixture) dueSoonAt(due string) time.Time {
	return domain.ReminderTimes(date(due), f.loc)[domain.ReminderDueSoon]
}

func (f fixture) notices(t *testing.T) []struct{ kind, payload string } {
	t.Helper()
	rows, err := f.pool.Query(context.Background(), `SELECT kind, payload::text FROM public.notifications WHERE user_id = $1::uuid ORDER BY kind`, f.ownerID)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var out []struct{ kind, payload string }
	for rows.Next() {
		var n struct{ kind, payload string }
		if err := rows.Scan(&n.kind, &n.payload); err != nil {
			t.Fatal(err)
		}
		out = append(out, n)
	}
	return out
}

func (f fixture) deliveries(t *testing.T) int {
	t.Helper()
	var n int
	if err := f.pool.QueryRow(context.Background(), `SELECT count(*) FROM public.notification_deliveries d
JOIN public.notifications n ON n.id = d.notification_id WHERE n.user_id = $1::uuid`, f.ownerID).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

func (f fixture) status(t *testing.T, vaccineID string, kind domain.ReminderKind) (string, *time.Time) {
	t.Helper()
	var s string
	var sent *time.Time
	if err := f.pool.QueryRow(context.Background(), `SELECT status, sent_at FROM public.vaccine_reminders WHERE vaccine_id = $1::uuid AND kind = $2`, vaccineID, string(kind)).Scan(&s, &sent); err != nil {
		t.Fatal(err)
	}
	return s, sent
}

func TestFireDueCreatesOneNotificationEach(t *testing.T) {
	f := newFixture(t, "vaccine-fire@example.test")
	ctx := context.Background()
	a := f.create(t, f.dose("Antirrábica", "2026-01-10", domain.PeriodYearly, nil))
	f.create(t, f.dose("Óctuple", "2026-01-10", domain.PeriodYearly, nil))
	at := f.dueSoonAt("2027-01-10").Add(time.Hour)

	fired, cancelled, err := f.store.FireDue(ctx, at, 50, true, stale)
	if err != nil {
		t.Fatal(err)
	}
	if fired != 2 || cancelled != 0 {
		t.Fatalf("fired=%d cancelled=%d", fired, cancelled)
	}
	ns := f.notices(t)
	if len(ns) != 2 || ns[0].kind != "vaccine_due_soon" || ns[1].kind != "vaccine_due_soon" {
		t.Fatalf("notices=%v", ns)
	}
	st, sent := f.status(t, a.ID, domain.ReminderDueSoon)
	if st != "sent" || sent == nil || !sent.Equal(at) {
		t.Fatalf("status=%s sent=%v", st, sent)
	}
	if f.deliveries(t) != 2 {
		t.Fatalf("deliveries=%d", f.deliveries(t))
	}
	var payload string
	if err := f.pool.QueryRow(ctx, `SELECT payload::text FROM public.notifications WHERE vaccine_id = $1::uuid`, a.ID).Scan(&payload); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{`"petName": "Luna"`, `"vaccineName": "Antirrábica"`, `"dueOn": "2027-01-10"`, `"appliedOn": "2026-01-10"`, `"place": "Clínica Norte"`, `"vetName": "Dra. Soto"`} {
		if !strings.Contains(payload, want) {
			t.Fatalf("payload %s lacks %s", payload, want)
		}
	}
	// A second cycle must not repeat anything.
	if _, _, err := f.store.FireDue(ctx, at, 50, true, stale); err != nil {
		t.Fatal(err)
	}
	if got := len(f.notices(t)); got != 2 {
		t.Fatalf("notices after second cycle=%d", got)
	}
	// Later kinds map to their own notification kinds.
	if _, _, err := f.store.FireDue(ctx, domain.ReminderTimes(date("2027-01-10"), f.loc)[domain.ReminderDueToday].Add(time.Hour), 50, true, stale); err != nil {
		t.Fatal(err)
	}
	if _, _, err := f.store.FireDue(ctx, domain.ReminderTimes(date("2027-01-10"), f.loc)[domain.ReminderOverdue].Add(time.Hour), 50, true, stale); err != nil {
		t.Fatal(err)
	}
	counts := map[string]int{}
	for _, n := range f.notices(t) {
		counts[n.kind]++
	}
	if counts["vaccine_due_soon"] != 2 || counts["vaccine_due"] != 2 || counts["vaccine_overdue"] != 2 {
		t.Fatalf("counts=%v", counts)
	}
}

func TestFireDueSkipLocked(t *testing.T) {
	f := newFixture(t, "vaccine-skip@example.test")
	for i := 0; i < 30; i++ {
		f.create(t, f.dose(fmt.Sprintf("Vacuna %02d", i), "2026-01-10", domain.PeriodYearly, nil))
	}
	at := f.dueSoonAt("2027-01-10").Add(time.Hour)
	var wg sync.WaitGroup
	errs := make(chan error, 2)
	for w := 0; w < 2; w++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for {
				fired, _, err := f.store.FireDue(context.Background(), at, 4, false, stale)
				if err != nil {
					errs <- err
					return
				}
				if fired == 0 {
					return
				}
			}
		}()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Fatal(err)
	}
	if got := len(f.notices(t)); got != 30 {
		t.Fatalf("notices=%d, want exactly 30", got)
	}
}

func TestFireDueCancelsStale(t *testing.T) {
	f := newFixture(t, "vaccine-stale@example.test")
	v := f.create(t, f.dose("Antirrábica", "2026-01-10", domain.PeriodYearly, nil))
	at := f.dueSoonAt("2027-01-10").Add(stale + time.Hour)
	if _, _, err := f.store.FireDue(context.Background(), at, 50, true, stale); err != nil {
		t.Fatal(err)
	}
	if st, _ := f.status(t, v.ID, domain.ReminderDueSoon); st != "cancelled" {
		t.Fatalf("status=%s", st)
	}
	if st, _ := f.status(t, v.ID, domain.ReminderDueToday); st != "pending" {
		t.Fatalf("due_today status=%s", st)
	}
	if got := len(f.notices(t)); got != 0 {
		t.Fatalf("notices=%d", got)
	}
}

func TestFireDueEmailFlag(t *testing.T) {
	f := newFixture(t, "vaccine-email@example.test")
	f.create(t, f.dose("Antirrábica", "2026-01-10", domain.PeriodYearly, nil))
	at := f.dueSoonAt("2027-01-10").Add(time.Hour)
	if _, _, err := f.store.FireDue(context.Background(), at, 50, false, stale); err != nil {
		t.Fatal(err)
	}
	if len(f.notices(t)) != 1 || f.deliveries(t) != 0 {
		t.Fatalf("notices=%d deliveries=%d", len(f.notices(t)), f.deliveries(t))
	}
}

func TestSupersededNeverFires(t *testing.T) {
	f := newFixture(t, "vaccine-superseded@example.test")
	ctx := context.Background()
	old := f.create(t, f.dose("Antirrábica", "2026-01-10", domain.PeriodYearly, nil))
	latest := f.create(t, f.dose("Antirrábica", "2026-03-01", domain.PeriodYearly, nil))
	// Leave a reminder of the superseded dose pending by mistake.
	if _, err := f.pool.Exec(ctx, `UPDATE public.vaccine_reminders SET status = 'pending' WHERE vaccine_id = $1::uuid AND kind = 'due_soon'`, old.ID); err != nil {
		t.Fatal(err)
	}
	at := f.dueSoonAt("2027-01-10").Add(time.Hour)
	fired, cancelled, err := f.store.FireDue(ctx, at, 50, true, stale)
	if err != nil {
		t.Fatal(err)
	}
	if fired != 0 || cancelled < 1 {
		t.Fatalf("fired=%d cancelled=%d", fired, cancelled)
	}
	if st, _ := f.status(t, old.ID, domain.ReminderDueSoon); st != "cancelled" {
		t.Fatalf("status=%s", st)
	}
	if len(f.notices(t)) != 0 {
		t.Fatalf("superseded dose notified: %v", f.notices(t))
	}

	// A latest dose whose due date drifted from its reminder does not fire either.
	if _, err := f.pool.Exec(ctx, `UPDATE public.pet_vaccines SET next_due_on = next_due_on + 30 WHERE id = $1::uuid`, latest.ID); err != nil {
		t.Fatal(err)
	}
	at = f.dueSoonAt("2027-03-01").Add(time.Hour)
	if fired, _, err = f.store.FireDue(ctx, at, 50, true, stale); err != nil || fired != 0 {
		t.Fatalf("fired=%d err=%v", fired, err)
	}
	if st, _ := f.status(t, latest.ID, domain.ReminderDueSoon); st != "cancelled" {
		t.Fatalf("drifted status=%s", st)
	}
}

// A dose being edited (row locked) is skipped, not waited on: FireDue returns
// promptly with the reminder still pending and fires it once the lock is gone.
func TestFireDueSkipsDoseLockedByEditor(t *testing.T) {
	f := newFixture(t, "vaccine-doselock@example.test")
	bg := context.Background()
	v := f.create(t, f.dose("Antirrábica", "2026-01-10", domain.PeriodYearly, nil))
	at := f.dueSoonAt("2027-01-10").Add(time.Hour)

	tx, err := f.pool.Begin(bg)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(bg) //nolint:errcheck
	var one int
	if err := tx.QueryRow(bg, `SELECT 1 FROM public.pet_vaccines WHERE id = $1::uuid FOR UPDATE`, v.ID).Scan(&one); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(bg, 3*time.Second)
	defer cancel()
	fired, _, err := f.store.FireDue(ctx, at, 50, true, stale)
	if err != nil {
		t.Fatalf("FireDue while dose locked: %v", err)
	}
	if fired != 0 {
		t.Fatalf("fired=%d while dose locked", fired)
	}
	if st, _ := f.status(t, v.ID, domain.ReminderDueSoon); st != "pending" {
		t.Fatalf("status=%s", st)
	}
	if err := tx.Rollback(bg); err != nil {
		t.Fatal(err)
	}
	if fired, _, err = f.store.FireDue(bg, at, 50, true, stale); err != nil || fired < 1 {
		t.Fatalf("fired=%d err=%v after unlock", fired, err)
	}
	if st, _ := f.status(t, v.ID, domain.ReminderDueSoon); st != "sent" {
		t.Fatalf("status=%s", st)
	}
}
