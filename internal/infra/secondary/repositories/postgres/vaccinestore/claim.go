package vaccinestore

import (
	"context"
	"fmt"
	"time"

	"github.com/gregperez/hachikapp-backend/internal/core/domain"
	"github.com/gregperez/hachikapp-backend/internal/core/ports"
	"github.com/gregperez/hachikapp-backend/internal/infra/secondary/repositories/postgres/notifystore"
)

var _ ports.VaccineReminderPort = (*Store)(nil)

// claimedReminder is a locked pending reminder with what its notice needs.
type claimedReminder struct {
	id        string
	kind      domain.ReminderKind
	fireAt    time.Time
	vaccineID string
	doseKind  domain.DoseKind
	name      string
	appliedOn time.Time
	nextDueOn *time.Time
	vetName   string
	place     string
	petID     string
	petName   string
	ownerID   string
	// current is true when the dose is still the latest of its series and its
	// due date still matches the reminder's fire time.
	current bool
}

// claimDueSQL locks due pending reminders and their dose rows. Locking the dose
// too (skipping any being edited or deleted) keeps the lock order the same as
// Update/Delete, which hold the dose row before touching its reminders; without
// it, InsertEvent's FK check on the dose would invert that order and deadlock.
// A skipped reminder is simply picked up by the next cycle. The current flag double-checks in
// SQL what recomputeSeries maintains: the dose is the latest of its series and
// the fire date is next_due_on shifted by the reminder's offset (-7/0/+7 days)
// in Santiago time. A series is (pet, kind, series key).
const claimDueSQL = `SELECT r.id::text, r.kind, r.fire_at, v.id::text, v.kind, v.name, v.applied_on, v.next_due_on,
       v.vet_name, v.place, p.id::text, p.name, p.owner_id::text,
       (v.next_due_on IS NOT NULL
        AND v.id = (SELECT l.id FROM public.pet_vaccines l
                    WHERE l.pet_id = v.pet_id AND l.kind = v.kind AND l.series_key = v.series_key
                    ORDER BY l.applied_on DESC, l.created_at DESC, l.id DESC LIMIT 1)
        AND (r.fire_at AT TIME ZONE 'America/Santiago')::date =
            v.next_due_on + CASE r.kind WHEN 'due_soon' THEN -7 WHEN 'overdue' THEN 7 ELSE 0 END) AS current
FROM public.vaccine_reminders r
JOIN public.pet_vaccines v ON v.id = r.vaccine_id
JOIN public.pets p ON p.id = v.pet_id
WHERE r.status = 'pending' AND r.fire_at <= $1
ORDER BY r.fire_at, r.id
LIMIT $2
FOR UPDATE OF r, v SKIP LOCKED`

// noticeKind is the notification kind of a reminder of a dose of that kind.
func noticeKind(kind domain.DoseKind, rk domain.ReminderKind) (domain.NotificationKind, bool) {
	var soon, due, overdue domain.NotificationKind
	switch kind.OrDefault() {
	case domain.DoseVaccine:
		soon, due, overdue = domain.NotificationVaccineDueSoon, domain.NotificationVaccineDue, domain.NotificationVaccineOverdue
	case domain.DoseDeworming:
		soon, due, overdue = domain.NotificationDewormingDueSoon, domain.NotificationDewormingDue, domain.NotificationDewormingOverdue
	default:
		return "", false
	}
	switch rk {
	case domain.ReminderDueSoon:
		return soon, true
	case domain.ReminderDueToday:
		return due, true
	case domain.ReminderOverdue:
		return overdue, true
	}
	return "", false
}

// noticePayload is the payload of a reminder notice: a vaccine carries its
// name as vaccineName, a deworming as productName.
func noticePayload(c claimedReminder) domain.NotificationPayload {
	p := domain.NotificationPayload{
		PetName:   c.petName,
		DueOn:     c.nextDueOn.Format("2006-01-02"),
		AppliedOn: c.appliedOn.Format("2006-01-02"),
		Place:     c.place,
		VetName:   c.vetName,
	}
	if c.doseKind == domain.DoseDeworming {
		p.ProductName = c.name
	} else {
		p.VaccineName = c.name
	}
	return p
}

// FireDue implements ports.VaccineReminderPort.
func (s *Store) FireDue(ctx context.Context, now time.Time, limit int, emailEnabled bool, staleAfter time.Duration) (int, int, error) {
	if limit <= 0 {
		return 0, 0, nil
	}
	tx, err := s.db.BeginTx(ctx)
	if err != nil {
		return 0, 0, fmt.Errorf("begin fire vaccine reminders: %w", err)
	}
	committed := false
	defer func() {
		if !committed {
			_ = tx.Rollback(context.WithoutCancel(ctx))
		}
	}()

	rows, err := tx.Query(ctx, claimDueSQL, now, limit)
	if err != nil {
		return 0, 0, fmt.Errorf("claim vaccine reminders: %w", err)
	}
	var claimed []claimedReminder
	for rows.Next() {
		var c claimedReminder
		var kind, doseKind string
		if err := rows.Scan(&c.id, &kind, &c.fireAt, &c.vaccineID, &doseKind, &c.name, &c.appliedOn, &c.nextDueOn,
			&c.vetName, &c.place, &c.petID, &c.petName, &c.ownerID, &c.current); err != nil {
			rows.Close()
			return 0, 0, fmt.Errorf("scan vaccine reminder: %w", err)
		}
		c.kind = domain.ReminderKind(kind)
		c.doseKind = domain.DoseKind(doseKind)
		claimed = append(claimed, c)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return 0, 0, fmt.Errorf("claim vaccine reminders: %w", err)
	}

	fired, cancelled := 0, 0
	for _, c := range claimed {
		nk, known := noticeKind(c.doseKind, c.kind)
		if !known || !c.current || c.fireAt.Before(now.Add(-staleAfter)) {
			if _, err := tx.Exec(ctx, `UPDATE public.vaccine_reminders SET status = 'cancelled' WHERE id = $1::uuid`, c.id); err != nil {
				return 0, 0, fmt.Errorf("cancel vaccine reminder %s: %w", c.id, err)
			}
			cancelled++
			continue
		}
		draft := domain.NotificationDraft{
			UserID: c.ownerID, PetID: c.petID, VaccineID: c.vaccineID, Kind: nk, Email: emailEnabled,
			Payload: noticePayload(c),
		}
		if err := notifystore.InsertEvent(ctx, tx, draft, "", "", now); err != nil {
			return 0, 0, fmt.Errorf("notify vaccine reminder %s: %w", c.id, err)
		}
		if _, err := tx.Exec(ctx, `UPDATE public.vaccine_reminders SET status = 'sent', sent_at = $2 WHERE id = $1::uuid`, c.id, now); err != nil {
			return 0, 0, fmt.Errorf("mark vaccine reminder %s sent: %w", c.id, err)
		}
		fired++
	}
	if err := tx.Commit(ctx); err != nil {
		return 0, 0, fmt.Errorf("commit vaccine reminders: %w", err)
	}
	committed = true
	return fired, cancelled, nil
}
