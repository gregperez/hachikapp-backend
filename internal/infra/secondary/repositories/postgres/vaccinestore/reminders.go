package vaccinestore

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/gregperez/hachikapp-backend/internal/core/domain"
	"github.com/gregperez/hachikapp-backend/internal/infra/config/database"
	"github.com/jackc/pgx/v5"
)

var reminderKinds = [...]domain.ReminderKind{domain.ReminderDueSoon, domain.ReminderDueToday, domain.ReminderOverdue}

// recomputeSeries leaves pending reminders only on the latest dose of the
// series (applied_on DESC, created_at DESC, id DESC). The latest dose with a
// next due date gets its three reminders upserted: pending when the fire time
// is after now, cancelled otherwise. A pending reminder whose fire time does
// not change stays pending even if it is already late, so an unrelated edit
// never takes it from the dispatcher's grace window; a cancelled one is
// re-derived so a dose that becomes latest again regains its future
// reminders. Sent reminders are never modified. The caller must hold the pet
// lock.
func recomputeSeries(ctx context.Context, tx database.DBTX, petID, seriesKey string, loc *time.Location, now time.Time) error {
	var (
		latestID string
		nextDue  *time.Time
	)
	err := tx.QueryRow(ctx, `SELECT id::text, next_due_on FROM public.pet_vaccines
WHERE pet_id = $1::uuid AND series_key = $2
ORDER BY applied_on DESC, created_at DESC, id DESC
LIMIT 1`, petID, seriesKey).Scan(&latestID, &nextDue)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil // the series is now empty; its reminders went with the doses
	}
	if err != nil {
		return fmt.Errorf("latest dose: %w", err)
	}

	if _, err := tx.Exec(ctx, `UPDATE public.vaccine_reminders r SET status = 'cancelled'
FROM public.pet_vaccines v
WHERE r.vaccine_id = v.id AND v.pet_id = $1::uuid AND v.series_key = $2
  AND v.id <> $3::uuid AND r.status = 'pending'`, petID, seriesKey, latestID); err != nil {
		return fmt.Errorf("cancel superseded reminders: %w", err)
	}

	if nextDue == nil {
		if _, err := tx.Exec(ctx, `UPDATE public.vaccine_reminders SET status = 'cancelled'
WHERE vaccine_id = $1::uuid AND status = 'pending'`, latestID); err != nil {
			return fmt.Errorf("cancel reminders: %w", err)
		}
		return nil
	}

	times := domain.ReminderTimes(*nextDue, loc)
	args := []any{latestID}
	for _, kind := range reminderKinds {
		at := times[kind]
		status := "cancelled"
		if at.After(now) {
			status = "pending"
		}
		args = append(args, string(kind), at, status)
	}
	if _, err := tx.Exec(ctx, `INSERT INTO public.vaccine_reminders AS r (vaccine_id, kind, fire_at, status)
VALUES ($1::uuid, $2, $3, $4), ($1::uuid, $5, $6, $7), ($1::uuid, $8, $9, $10)
ON CONFLICT (vaccine_id, kind) DO UPDATE
SET fire_at = EXCLUDED.fire_at,
    status = CASE WHEN r.status = 'pending' AND r.fire_at = EXCLUDED.fire_at THEN 'pending' ELSE EXCLUDED.status END
WHERE r.status <> 'sent'`, args...); err != nil {
		return fmt.Errorf("schedule reminders: %w", err)
	}
	return nil
}
