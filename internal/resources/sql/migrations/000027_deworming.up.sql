-- Sección de desparasitantes. Dewormings reuse the vaccine tables (historical
-- names kept): pet_vaccines.kind tells them apart, and a series is now
-- (pet_id, kind, series_key), so a vaccine and a deworming with the same name
-- never share one. Existing rows stay vaccines. A deworming always repeats.

ALTER TABLE public.pet_vaccines
    ADD COLUMN kind varchar(12) NOT NULL DEFAULT 'vaccine',
    ADD CONSTRAINT pet_vaccines_kind_chk CHECK (kind IN ('vaccine', 'deworming')),
    ADD CONSTRAINT pet_vaccines_deworming_period_chk CHECK (kind <> 'deworming' OR period_kind <> 'single');

DROP INDEX IF EXISTS public.pet_vaccines_series_idx;
CREATE INDEX pet_vaccines_series_idx ON public.pet_vaccines (pet_id, kind, series_key, applied_on DESC, id DESC);

-- Deworming reminders point at a dose like vaccine reminders do.
ALTER TABLE public.notifications DROP CONSTRAINT notifications_target_chk;
ALTER TABLE public.notifications DROP CONSTRAINT notifications_kind_chk;
ALTER TABLE public.notifications
    ADD CONSTRAINT notifications_kind_chk CHECK (kind IN (
        'tag_scanned', 'location_shared', 'finder_message', 'phone_revealed',
        'vaccine_due_soon', 'vaccine_due', 'vaccine_overdue',
        'deworming_due_soon', 'deworming_due', 'deworming_overdue',
        'access_requested', 'access_decided', 'walker_comment'
    ));
ALTER TABLE public.notifications
    ADD CONSTRAINT notifications_target_chk CHECK (
        (kind IN ('vaccine_due_soon', 'vaccine_due', 'vaccine_overdue',
                  'deworming_due_soon', 'deworming_due', 'deworming_overdue') AND vaccine_id IS NOT NULL)
        OR (kind IN ('tag_scanned', 'location_shared', 'finder_message', 'phone_revealed') AND tag_id IS NOT NULL)
        OR kind IN ('access_requested', 'access_decided', 'walker_comment')
    );
