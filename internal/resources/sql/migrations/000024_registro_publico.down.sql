DROP INDEX IF EXISTS public.users_email_lower_idx;

DROP TABLE IF EXISTS public.account_tokens;

ALTER TABLE public.user_profiles
    DROP CONSTRAINT IF EXISTS user_profiles_signup_state_chk,
    DROP COLUMN IF EXISTS email_verified_at,
    DROP COLUMN IF EXISTS signup_state;
