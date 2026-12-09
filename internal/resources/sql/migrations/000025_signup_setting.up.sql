-- Public signup switch set from Ajustes. NULL follows the SIGNUP_ENABLED default.

ALTER TABLE public.app_settings ADD COLUMN signup_enabled boolean NULL;
