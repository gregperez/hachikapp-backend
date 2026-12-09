-- Minimum password length set from Ajustes. NULL uses the compiled-in default (8).

ALTER TABLE public.app_settings
    ADD COLUMN password_min_length smallint NULL
    CONSTRAINT app_settings_password_min_chk
    CHECK (password_min_length IS NULL OR password_min_length BETWEEN 8 AND 64);
