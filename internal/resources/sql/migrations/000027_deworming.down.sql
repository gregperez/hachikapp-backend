-- Dewormings do not fit the previous schema: drop their notices, then the
-- doses (their files and reminders cascade). Vaccine data is untouched.
DELETE FROM public.notifications WHERE kind IN ('deworming_due_soon', 'deworming_due', 'deworming_overdue');
DELETE FROM public.vaccine_reminders
WHERE vaccine_id IN (SELECT id FROM public.pet_vaccines WHERE kind = 'deworming');
DELETE FROM public.pet_vaccines WHERE kind = 'deworming';

ALTER TABLE public.notifications DROP CONSTRAINT IF EXISTS notifications_target_chk;
ALTER TABLE public.notifications DROP CONSTRAINT IF EXISTS notifications_kind_chk;
ALTER TABLE public.notifications
    ADD CONSTRAINT notifications_kind_chk CHECK (kind IN (
        'tag_scanned', 'location_shared', 'finder_message', 'phone_revealed',
        'vaccine_due_soon', 'vaccine_due', 'vaccine_overdue',
        'access_requested', 'access_decided', 'walker_comment'
    ));
ALTER TABLE public.notifications
    ADD CONSTRAINT notifications_target_chk CHECK (
        (kind IN ('vaccine_due_soon', 'vaccine_due', 'vaccine_overdue') AND vaccine_id IS NOT NULL)
        OR (kind IN ('tag_scanned', 'location_shared', 'finder_message', 'phone_revealed') AND tag_id IS NOT NULL)
        OR kind IN ('access_requested', 'access_decided', 'walker_comment')
    );

DROP INDEX IF EXISTS public.pet_vaccines_series_idx;
CREATE INDEX pet_vaccines_series_idx ON public.pet_vaccines (pet_id, series_key, applied_on DESC, id DESC);

ALTER TABLE public.pet_vaccines
    DROP CONSTRAINT IF EXISTS pet_vaccines_deworming_period_chk,
    DROP CONSTRAINT IF EXISTS pet_vaccines_kind_chk,
    DROP COLUMN IF EXISTS kind;
