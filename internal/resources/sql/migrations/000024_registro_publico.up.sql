-- Registro publico: self-registered accounts verify their email before they
-- can log in, and any active account can reset its password by email.

-- signup_state is NULL for accounts not created by self-registration (admin
-- created, invited walkers). pending_email marks a self-registered account
-- whose email is not verified yet: only such an account is activated by a
-- verification link, so one an administrator deactivated stays deactivated.
ALTER TABLE public.user_profiles
    ADD COLUMN signup_state text,
    ADD COLUMN email_verified_at timestamptz,
    ADD CONSTRAINT user_profiles_signup_state_chk CHECK (signup_state IN ('pending_email', 'verified'));

-- Single-use email verification and password reset links; only the SHA-256
-- of the token is stored. Issuing a token revokes the open ones of the same
-- user and purpose.
CREATE TABLE public.account_tokens (
    id uuid PRIMARY KEY DEFAULT uuid_generate_v4(),
    user_id uuid NOT NULL REFERENCES public.users (id) ON DELETE CASCADE,
    purpose text NOT NULL,
    token_hash text NOT NULL,
    expires_at timestamptz NOT NULL,
    used_at timestamptz,
    revoked_at timestamptz,
    created_at timestamptz NOT NULL DEFAULT now(),
    CONSTRAINT account_tokens_purpose_chk CHECK (purpose IN ('verify_email', 'reset_password'))
);

CREATE UNIQUE INDEX account_tokens_hash_uq ON public.account_tokens (token_hash);
CREATE INDEX account_tokens_user_idx ON public.account_tokens (user_id, purpose);

-- Public signup and recovery look accounts up by lower(email).
CREATE INDEX users_email_lower_idx ON public.users (lower(email));
