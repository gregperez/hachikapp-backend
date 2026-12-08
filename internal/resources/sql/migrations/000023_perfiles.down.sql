-- New notification kinds do not fit the previous constraints.
DELETE FROM public.notifications WHERE kind IN ('access_requested', 'access_decided', 'walker_comment');

ALTER TABLE public.notifications DROP CONSTRAINT IF EXISTS notifications_target_chk;
ALTER TABLE public.notifications DROP CONSTRAINT IF EXISTS notifications_kind_chk;
ALTER TABLE public.notifications
    ADD CONSTRAINT notifications_kind_chk CHECK (kind IN (
        'tag_scanned', 'location_shared', 'finder_message', 'phone_revealed',
        'vaccine_due_soon', 'vaccine_due', 'vaccine_overdue'
    ));
ALTER TABLE public.notifications
    ADD CONSTRAINT notifications_target_chk CHECK (
        (kind IN ('vaccine_due_soon', 'vaccine_due', 'vaccine_overdue') AND vaccine_id IS NOT NULL)
        OR (kind NOT IN ('vaccine_due_soon', 'vaccine_due', 'vaccine_overdue') AND tag_id IS NOT NULL)
    );

ALTER TABLE public.pet_vaccines
    DROP COLUMN IF EXISTS recorded_by_label,
    DROP COLUMN IF EXISTS recorded_by;

DROP TABLE IF EXISTS public.account_invitations;
DROP TABLE IF EXISTS public.pet_walker_comments;
DROP TABLE IF EXISTS public.pet_access;
DROP TABLE IF EXISTS public.user_profiles;

DROP INDEX IF EXISTS public.pets_chip_number_idx;
