-- Pet vaccines ("Sección de vacunas"). One row per applied dose; doses with the
-- same series_key (normalized name) form a series and only the most recent one
-- (applied_on DESC, created_at DESC, id DESC) keeps active reminders. The
-- series is recomputed by the store inside the same transaction that locks the
-- pet row, so concurrent writes on one pet are serialized.

CREATE TABLE public.pet_vaccines (
    id uuid PRIMARY KEY DEFAULT uuid_generate_v4(),
    pet_id uuid NOT NULL REFERENCES public.pets (id) ON DELETE CASCADE,
    owner_id uuid NOT NULL REFERENCES public.users (id) ON DELETE CASCADE,
    name varchar(80) NOT NULL,
    series_key varchar(80) NOT NULL,
    applied_on date NOT NULL,
    period_kind varchar(16) NOT NULL,
    period_value integer,
    next_due_on date,
    next_due_manual boolean NOT NULL DEFAULT false,
    vet_name varchar(80) NOT NULL DEFAULT '',
    place varchar(120) NOT NULL DEFAULT '',
    has_photo boolean NOT NULL DEFAULT false,
    has_certificate boolean NOT NULL DEFAULT false,
    version bigint NOT NULL DEFAULT 1,
    created_at timestamptz NOT NULL DEFAULT now(),
    updated_at timestamptz NOT NULL DEFAULT now(),
    CONSTRAINT pet_vaccines_name_chk CHECK (char_length(btrim(name)) BETWEEN 1 AND 80),
    CONSTRAINT pet_vaccines_series_key_chk CHECK (char_length(btrim(series_key)) BETWEEN 1 AND 80),
    CONSTRAINT pet_vaccines_period_kind_chk CHECK (period_kind IN ('single', 'weeks', 'months', 'yearly')),
    CONSTRAINT pet_vaccines_period_value_chk CHECK (
        (period_kind = 'weeks' AND period_value BETWEEN 1 AND 52)
        OR (period_kind = 'months' AND period_value BETWEEN 1 AND 36)
        OR (period_kind IN ('single', 'yearly') AND period_value IS NULL)
    ),
    CONSTRAINT pet_vaccines_next_due_chk CHECK (
        (period_kind = 'single' AND next_due_on IS NULL AND NOT next_due_manual)
        OR (period_kind <> 'single' AND next_due_on IS NOT NULL AND next_due_on > applied_on)
    ),
    CONSTRAINT pet_vaccines_version_chk CHECK (version > 0)
);

CREATE INDEX pet_vaccines_series_idx ON public.pet_vaccines (pet_id, series_key, applied_on DESC, id DESC);
CREATE INDEX pet_vaccines_owner_idx ON public.pet_vaccines (owner_id);

CREATE TRIGGER pet_vaccines_entity_timestamps
    BEFORE INSERT OR UPDATE ON public.pet_vaccines
    FOR EACH ROW
EXECUTE FUNCTION public.set_entity_timestamps();

CREATE TABLE public.pet_vaccine_files (
    vaccine_id uuid NOT NULL REFERENCES public.pet_vaccines (id) ON DELETE CASCADE,
    kind varchar(16) NOT NULL,
    content_type varchar(32) NOT NULL,
    filename varchar(120) NOT NULL DEFAULT '',
    data bytea NOT NULL,
    updated_at timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (vaccine_id, kind),
    CONSTRAINT pet_vaccine_files_kind_chk CHECK (kind IN ('photo', 'certificate')),
    CONSTRAINT pet_vaccine_files_content_type_chk CHECK (content_type IN ('image/jpeg', 'image/png', 'application/pdf')),
    CONSTRAINT pet_vaccine_files_size_chk CHECK (octet_length(data) BETWEEN 1 AND 5242880)
);

CREATE TABLE public.vaccine_reminders (
    id uuid PRIMARY KEY DEFAULT uuid_generate_v4(),
    vaccine_id uuid NOT NULL REFERENCES public.pet_vaccines (id) ON DELETE CASCADE,
    kind varchar(16) NOT NULL,
    fire_at timestamptz NOT NULL,
    status varchar(16) NOT NULL DEFAULT 'pending',
    sent_at timestamptz,
    created_at timestamptz NOT NULL DEFAULT now(),
    updated_at timestamptz NOT NULL DEFAULT now(),
    CONSTRAINT vaccine_reminders_kind_chk CHECK (kind IN ('due_soon', 'due_today', 'overdue')),
    CONSTRAINT vaccine_reminders_status_chk CHECK (status IN ('pending', 'sent', 'cancelled'))
);

CREATE UNIQUE INDEX vaccine_reminders_vaccine_kind_uq ON public.vaccine_reminders (vaccine_id, kind);
CREATE INDEX vaccine_reminders_due_idx ON public.vaccine_reminders (fire_at) WHERE status = 'pending';

CREATE TRIGGER vaccine_reminders_entity_timestamps
    BEFORE INSERT OR UPDATE ON public.vaccine_reminders
    FOR EACH ROW
EXECUTE FUNCTION public.set_entity_timestamps();

-- Notifications can now point at a vaccine dose instead of a tag.
ALTER TABLE public.notifications ALTER COLUMN tag_id DROP NOT NULL;
ALTER TABLE public.notifications
    ADD COLUMN vaccine_id uuid REFERENCES public.pet_vaccines (id) ON DELETE CASCADE;
ALTER TABLE public.notifications DROP CONSTRAINT notifications_kind_chk;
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

CREATE INDEX notifications_vaccine_idx ON public.notifications (vaccine_id) WHERE vaccine_id IS NOT NULL;
