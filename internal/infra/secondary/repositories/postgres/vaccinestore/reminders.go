package vaccinestore

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/gregperez/hachikapp-backend/internal/core/domain"
	"github.com/gregperez/hachikapp-backend/internal/infra/config/database"
	"github.com/jackc/pgx/v5"
)

var reminderKinds = [...]domain.ReminderKind{domain.ReminderDueSoon, domain.ReminderDueToday, domain.ReminderOverdue}

// recomputeSeries leaves pending reminders only on the latest dose of the
// series (pet, kind, series key), ordered applied_on DESC, created_at DESC,
// id DESC; doses of the other kind never take part. The latest dose with a
// next due date gets its reminders (domain.ReminderTimesFor) upserted:
// pending when the fire time is after now, cancelled otherwise; a pending
// reminder the dose no longer has (due_soon on a short deworming cycle) is
// cancelled. A pending reminder whose fire time does not change stays pending
// even if it is already late, so an unrelated edit never takes it from the
// dispatcher's grace window; a cancelled one is re-derived so a dose that
// becomes latest again regains its future reminders. Sent reminders are never
// modified. The caller must hold the pet lock.
func recomputeSeries(ctx context.Context, tx database.DBTX, petID string, kind domain.DoseKind, seriesKey string, loc *time.Location, now time.Time) error {
	latest := domain.Vaccine{Kind: kind.OrDefault()}
	var periodKind string
	err := tx.QueryRow(ctx, `SELECT id::text, period_kind, period_value, next_due_on FROM public.pet_vaccines
WHERE pet_id = $1::uuid AND kind = $2 AND series_key = $3
ORDER BY applied_on DESC, created_at DESC, id DESC
LIMIT 1`, petID, string(latest.Kind), seriesKey).Scan(&latest.ID, &periodKind, &latest.PeriodValue, &latest.NextDueOn)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil // the series is now empty; its reminders went with the doses
	}
	if err != nil {
		return fmt.Errorf("latest dose: %w", err)
	}
	latest.PeriodKind = domain.VaccinePeriodKind(periodKind)

	if _, err := tx.Exec(ctx, `UPDATE public.vaccine_reminders r SET status = 'cancelled'
FROM public.pet_vaccines v
WHERE r.vaccine_id = v.id AND v.pet_id = $1::uuid AND v.kind = $2 AND v.series_key = $3
  AND v.id <> $4::uuid AND r.status = 'pending'`, petID, string(latest.Kind), seriesKey, latest.ID); err != nil {
		return fmt.Errorf("cancel superseded reminders: %w", err)
	}

	times := domain.ReminderTimesFor(latest, loc)
	values := make([]string, 0, len(reminderKinds))
	scheduled := make([]string, 0, len(reminderKinds))
	args := []any{latest.ID}
	for _, rk := range reminderKinds {
		at, ok := times[rk]
		if !ok {
			continue
		}
		status := "cancelled"
		if at.After(now) {
			status = "pending"
		}
		n := len(args)
		values = append(values, fmt.Sprintf("($1::uuid, $%d, $%d, $%d)", n+1, n+2, n+3))
		scheduled = append(scheduled, string(rk))
		args = append(args, string(rk), at, status)
	}

	if _, err := tx.Exec(ctx, `UPDATE public.vaccine_reminders SET status = 'cancelled'
WHERE vaccine_id = $1::uuid AND status = 'pending' AND NOT (kind = ANY($2::text[]))`, latest.ID, scheduled); err != nil {
		return fmt.Errorf("cancel reminders: %w", err)
	}
	if len(values) == 0 {
		return nil
	}
	if _, err := tx.Exec(ctx, `INSERT INTO public.vaccine_reminders AS r (vaccine_id, kind, fire_at, status)
VALUES `+strings.Join(values, ", ")+`
ON CONFLICT (vaccine_id, kind) DO UPDATE
SET fire_at = EXCLUDED.fire_at,
    status = CASE WHEN r.status = 'pending' AND r.fire_at = EXCLUDED.fire_at THEN 'pending' ELSE EXCLUDED.status END
WHERE r.status <> 'sent'`, args...); err != nil {
		return fmt.Errorf("schedule reminders: %w", err)
	}
	return nil
}
