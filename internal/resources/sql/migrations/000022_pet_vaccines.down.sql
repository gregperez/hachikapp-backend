-- Vaccine notifications have no tag, so they must go before tag_id is NOT NULL again.
DELETE FROM public.notifications
WHERE kind IN ('vaccine_due_soon', 'vaccine_due', 'vaccine_overdue') OR vaccine_id IS NOT NULL;

DROP INDEX IF EXISTS public.notifications_vaccine_idx;
ALTER TABLE public.notifications DROP CONSTRAINT IF EXISTS notifications_target_chk;
ALTER TABLE public.notifications DROP CONSTRAINT IF EXISTS notifications_kind_chk;
ALTER TABLE public.notifications
    ADD CONSTRAINT notifications_kind_chk CHECK (kind IN ('tag_scanned', 'location_shared', 'finder_message', 'phone_revealed'));
ALTER TABLE public.notifications DROP COLUMN IF EXISTS vaccine_id;
ALTER TABLE public.notifications ALTER COLUMN tag_id SET NOT NULL;

DROP TABLE IF EXISTS public.vaccine_reminders;
DROP TABLE IF EXISTS public.pet_vaccine_files;
DROP TABLE IF EXISTS public.pet_vaccines;
