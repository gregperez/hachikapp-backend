package consultationstore

import (
	"context"
	"fmt"

	"github.com/gregperez/hachikapp-backend/internal/core/domain"
	"github.com/gregperez/hachikapp-backend/internal/infra/config/database"
	"github.com/jackc/pgx/v5"
)

// historyKeys lists the sort keys of one pet's timeline after an optional
// cursor ($2 date, $3 time, $4 source, $5 id; all NULL for the first page).
// The ORDER BY and the keyset condition follow domain.CompareHistory: date
// DESC, time DESC with untimed entries last in their day, source ASC (byte
// order, hence COLLATE "C"), id DESC. Dose sources are their kind, which
// spells the same as domain.HistoryVaccine and domain.HistoryDeworming.
const historyKeys = `SELECT e.source, e.id::text, e.occurred_on, to_char(e.occurred_time, 'HH24:MI')
FROM (
    SELECT 'consultation'::text AS source, c.id, c.occurred_on, c.occurred_time
    FROM public.pet_consultations c
    WHERE c.pet_id = $1::uuid
    UNION ALL
    SELECT v.kind::text, v.id, v.applied_on, NULL::time
    FROM public.pet_vaccines v
    WHERE v.pet_id = $1::uuid
) e
WHERE $2::date IS NULL
   OR e.occurred_on < $2::date
   OR (e.occurred_on = $2::date AND (
        ($3::time IS NOT NULL AND (e.occurred_time IS NULL OR e.occurred_time < $3::time))
        OR (e.occurred_time IS NOT DISTINCT FROM $3::time AND (
            e.source COLLATE "C" > $4::text COLLATE "C"
            OR (e.source = $4::text AND e.id < $5::uuid)))))
ORDER BY e.occurred_on DESC, e.occurred_time DESC NULLS LAST, e.source COLLATE "C" ASC, e.id DESC
LIMIT $6`

// doseColumns mirrors the dose store's columns, plus whether the dose is the
// latest of its series (the dose store's order: applied_on, created_at, id).
const doseColumns = `v.id::text, v.pet_id::text, v.owner_id::text, v.name, v.series_key, v.applied_on,
v.period_kind, v.period_value, v.next_due_on, v.next_due_manual, v.vet_name, v.place,
v.has_photo, v.has_certificate, coalesce(v.recorded_by::text, ''), v.recorded_by_label,
v.version, v.created_at, v.updated_at, v.kind,
NOT EXISTS (
    SELECT 1 FROM public.pet_vaccines n
    WHERE n.pet_id = v.pet_id AND n.kind = v.kind AND n.series_key = v.series_key
      AND (n.applied_on, n.created_at, n.id) > (v.applied_on, v.created_at, v.id)
)`

type historyKey struct {
	source domain.HistorySource
	id     string
}

func (s *Store) Page(ctx context.Context, ownerID, petID string, cursor *domain.HistoryCursor, limit int) ([]domain.HistoryEntry, *domain.HistoryCursor, error) {
	if limit < 1 {
		limit = 1
	}
	var (
		entries []domain.HistoryEntry
		next    *domain.HistoryCursor
	)
	// One snapshot for the keys and their rows, so a page never mixes states.
	err := s.inTx(ctx, "history page", func(tx database.Transaction) error {
		if _, err := tx.Exec(ctx, `SET TRANSACTION ISOLATION LEVEL REPEATABLE READ, READ ONLY`); err != nil {
			return err
		}
		if err := checkOwned(ctx, tx, ownerID, petID); err != nil {
			return err
		}
		keys, err := pageKeys(ctx, tx, petID, cursor, limit+1)
		if err != nil {
			return err
		}
		if len(keys) > limit {
			keys = keys[:limit]
			last := keys[limit-1].Cursor()
			next = &last
		}
		entries, err = loadEntries(ctx, tx, petID, keys)
		return err
	})
	if err != nil {
		return nil, nil, err
	}
	return entries, next, nil
}

// pageKeys returns the sort keys of up to limit entries after cursor, as
// data-less entries.
func pageKeys(ctx context.Context, tx database.DBTX, petID string, cursor *domain.HistoryCursor, limit int) ([]domain.HistoryEntry, error) {
	var on, at, source, id any
	if cursor != nil {
		on, source, id = cursor.OccurredOn, string(cursor.Source), cursor.ID
		if cursor.OccurredTime != nil {
			at = *cursor.OccurredTime
		}
	}
	rows, err := tx.Query(ctx, historyKeys, petID, on, at, source, id, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	keys := make([]domain.HistoryEntry, 0, limit)
	for rows.Next() {
		var (
			e   domain.HistoryEntry
			src string
		)
		if err := rows.Scan(&src, &e.ID, &e.OccurredOn, &e.OccurredTime); err != nil {
			return nil, fmt.Errorf("scan history key: %w", err)
		}
		e.Source = domain.HistorySource(src)
		e.OccurredOn = e.OccurredOn.UTC()
		keys = append(keys, e)
	}
	return keys, rows.Err()
}

// loadEntries reads the consultations and doses named by keys and returns
// them as entries in the keys' order.
func loadEntries(ctx context.Context, tx database.DBTX, petID string, keys []domain.HistoryEntry) ([]domain.HistoryEntry, error) {
	var consultationIDs, doseIDs []string
	for _, k := range keys {
		if k.Source == domain.HistoryConsultation {
			consultationIDs = append(consultationIDs, k.ID)
		} else {
			doseIDs = append(doseIDs, k.ID)
		}
	}
	found := make(map[historyKey]domain.HistoryEntry, len(keys))
	if len(consultationIDs) > 0 {
		rows, err := tx.Query(ctx, `SELECT `+consultationColumns+`
FROM public.pet_consultations c
WHERE c.pet_id = $1::uuid AND c.id = ANY($2::uuid[])`, petID, consultationIDs)
		if err != nil {
			return nil, err
		}
		consultations := make([]domain.Consultation, 0, len(consultationIDs))
		err = collect(rows, func(row pgx.Rows) error {
			c, err := scanConsultation(row)
			if err != nil {
				return fmt.Errorf("scan consultation: %w", err)
			}
			consultations = append(consultations, c)
			return nil
		})
		if err != nil {
			return nil, err
		}
		if err := loadAttachments(ctx, tx, consultations); err != nil {
			return nil, err
		}
		for _, c := range consultations {
			found[historyKey{domain.HistoryConsultation, c.ID}] = domain.NewConsultationHistoryEntry(c)
		}
	}
	if len(doseIDs) > 0 {
		rows, err := tx.Query(ctx, `SELECT `+doseColumns+`
FROM public.pet_vaccines v
WHERE v.pet_id = $1::uuid AND v.id = ANY($2::uuid[])`, petID, doseIDs)
		if err != nil {
			return nil, err
		}
		err = collect(rows, func(row pgx.Rows) error {
			v, latest, err := scanDose(row)
			if err != nil {
				return fmt.Errorf("scan dose: %w", err)
			}
			var status domain.VaccineStatus
			if !latest {
				status = domain.StatusSuperseded
			}
			e := domain.NewDoseHistoryEntry(domain.NewVaccineView(v, status))
			found[historyKey{e.Source, v.ID}] = e
			return nil
		})
		if err != nil {
			return nil, err
		}
	}
	entries := make([]domain.HistoryEntry, 0, len(keys))
	for _, k := range keys {
		e, ok := found[historyKey{k.Source, k.ID}]
		if !ok {
			return nil, fmt.Errorf("history entry %s/%s vanished from its snapshot", k.Source, k.ID)
		}
		entries = append(entries, e)
	}
	return entries, nil
}

func collect(rows pgx.Rows, each func(pgx.Rows) error) error {
	defer rows.Close()
	for rows.Next() {
		if err := each(rows); err != nil {
			return err
		}
	}
	return rows.Err()
}

func scanDose(row pgx.Row) (domain.Vaccine, bool, error) {
	var (
		v                    domain.Vaccine
		periodKind, doseKind string
		latest               bool
	)
	if err := row.Scan(&v.ID, &v.PetID, &v.OwnerID, &v.Name, &v.SeriesKey, &v.AppliedOn,
		&periodKind, &v.PeriodValue, &v.NextDueOn, &v.NextDueManual, &v.VetName, &v.Place,
		&v.HasPhoto, &v.HasCertificate, &v.RecordedBy, &v.RecordedByLabel, &v.Version, &v.CreatedAt, &v.UpdatedAt,
		&doseKind, &latest); err != nil {
		return domain.Vaccine{}, false, err
	}
	v.PeriodKind = domain.VaccinePeriodKind(periodKind)
	v.Kind = domain.DoseKind(doseKind)
	v.AppliedOn = v.AppliedOn.UTC()
	if v.NextDueOn != nil {
		due := v.NextDueOn.UTC()
		v.NextDueOn = &due
	}
	v.CreatedAt = v.CreatedAt.UTC()
	v.UpdatedAt = v.UpdatedAt.UTC()
	return v, latest, nil
}
