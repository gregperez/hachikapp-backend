-- Perfiles: vet and walker accounts with per-pet shared access. A user without
-- a user_profiles row is an owner, so existing accounts do not change.

CREATE TABLE public.user_profiles (
    user_id uuid PRIMARY KEY REFERENCES public.users (id) ON DELETE CASCADE,
    account_type varchar(16) NOT NULL DEFAULT 'owner',
    professional_name varchar(120) NOT NULL DEFAULT '',
    clinic varchar(120) NOT NULL DEFAULT '',
    verified_at timestamptz,
    verified_by uuid REFERENCES public.users (id) ON DELETE SET NULL,
    created_at timestamptz NOT NULL DEFAULT now(),
    updated_at timestamptz NOT NULL DEFAULT now(),
    CONSTRAINT user_profiles_account_type_chk CHECK (account_type IN ('owner', 'vet', 'walker'))
);

CREATE TRIGGER user_profiles_entity_timestamps
    BEFORE INSERT OR UPDATE ON public.user_profiles
    FOR EACH ROW
EXECUTE FUNCTION public.set_entity_timestamps();

CREATE TABLE public.pet_access (
    id uuid PRIMARY KEY DEFAULT uuid_generate_v4(),
    pet_id uuid NOT NULL REFERENCES public.pets (id) ON DELETE CASCADE,
    user_id uuid NOT NULL REFERENCES public.users (id) ON DELETE CASCADE,
    kind varchar(16) NOT NULL,
    status varchar(16) NOT NULL,
    requested_at timestamptz NOT NULL DEFAULT now(),
    decided_at timestamptz,
    revoked_at timestamptz,
    CONSTRAINT pet_access_kind_chk CHECK (kind IN ('vet', 'walker')),
    CONSTRAINT pet_access_status_chk CHECK (status IN ('pending', 'active', 'rejected', 'revoked'))
);

-- At most one open (pending or active) access per pet and person.
CREATE UNIQUE INDEX pet_access_open_uq ON public.pet_access (pet_id, user_id) WHERE status IN ('pending', 'active');
CREATE INDEX pet_access_user_idx ON public.pet_access (user_id, status);
CREATE INDEX pet_access_pet_idx ON public.pet_access (pet_id, requested_at DESC);

CREATE TABLE public.pet_walker_comments (
    id uuid PRIMARY KEY DEFAULT uuid_generate_v4(),
    pet_id uuid NOT NULL REFERENCES public.pets (id) ON DELETE CASCADE,
    walker_id uuid REFERENCES public.users (id) ON DELETE SET NULL,
    walker_name varchar(120) NOT NULL,
    body varchar(500) NOT NULL,
    created_at timestamptz NOT NULL DEFAULT now(),
    CONSTRAINT pet_walker_comments_body_chk CHECK (char_length(btrim(body)) BETWEEN 1 AND 500)
);

CREATE INDEX pet_walker_comments_pet_idx ON public.pet_walker_comments (pet_id, created_at DESC, id DESC);
CREATE INDEX pet_walker_comments_walker_idx ON public.pet_walker_comments (walker_id, pet_id, created_at) WHERE walker_id IS NOT NULL;
CREATE INDEX pet_walker_comments_created_idx ON public.pet_walker_comments (created_at);

-- One-use walker invitation; only the hash of the token is stored.
-- revoked_at is set when an administrator deactivates the invited account:
-- the invitation can no longer be accepted nor renewed.
CREATE TABLE public.account_invitations (
    id uuid PRIMARY KEY DEFAULT uuid_generate_v4(),
    user_id uuid NOT NULL REFERENCES public.users (id) ON DELETE CASCADE,
    token_hash varchar(64) NOT NULL,
    expires_at timestamptz NOT NULL,
    used_at timestamptz,
    revoked_at timestamptz,
    created_at timestamptz NOT NULL DEFAULT now()
);

CREATE UNIQUE INDEX account_invitations_hash_uq ON public.account_invitations (token_hash);
CREATE INDEX account_invitations_user_idx ON public.account_invitations (user_id);

-- Doses signed by a vet: who signed and a copy of the signature.
ALTER TABLE public.pet_vaccines
    ADD COLUMN recorded_by uuid REFERENCES public.users (id) ON DELETE SET NULL,
    ADD COLUMN recorded_by_label varchar(160) NOT NULL DEFAULT '';

-- Access and comment notifications have a pet but no tag or vaccine.
ALTER TABLE public.notifications DROP CONSTRAINT notifications_target_chk;
ALTER TABLE public.notifications DROP CONSTRAINT notifications_kind_chk;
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

-- Vet chip lookup (FindPetsByChip) is an exact match on chip_number; the
-- per-owner unique index leads with owner_id and cannot serve it.
CREATE INDEX pets_chip_number_idx ON public.pets (chip_number) WHERE chip_number IS NOT NULL;
