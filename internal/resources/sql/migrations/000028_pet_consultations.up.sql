-- Historial médico. One row per consultation of a pet; vaccines and
-- dewormings stay in pet_vaccines and are merged into the timeline on read.
-- A consultation signed by a vet carries the vet's account and a copy of its
-- signature, like a signed dose. attachment_count is kept by the store in the
-- same transaction that adds or removes a file, with the pet row locked.

CREATE TABLE public.pet_consultations (
    id uuid PRIMARY KEY DEFAULT uuid_generate_v4(),
    pet_id uuid NOT NULL REFERENCES public.pets (id) ON DELETE CASCADE,
    owner_id uuid NOT NULL REFERENCES public.users (id) ON DELETE CASCADE,
    kind varchar(16) NOT NULL,
    occurred_on date NOT NULL,
    occurred_time time,
    doctor_name varchar(80) NOT NULL DEFAULT '',
    place varchar(120) NOT NULL DEFAULT '',
    weight_kg numeric(5,2),
    temperature_c numeric(3,1),
    observations varchar(2000) NOT NULL DEFAULT '',
    diagnosis varchar(1000) NOT NULL DEFAULT '',
    medical_order varchar(2000) NOT NULL DEFAULT '',
    recorded_by uuid REFERENCES public.users (id) ON DELETE SET NULL,
    recorded_by_label varchar(160) NOT NULL DEFAULT '',
    attachment_count integer NOT NULL DEFAULT 0,
    version bigint NOT NULL DEFAULT 1,
    created_at timestamptz NOT NULL DEFAULT now(),
    updated_at timestamptz NOT NULL DEFAULT now(),
    CONSTRAINT pet_consultations_kind_chk CHECK (kind IN (
        'control', 'illness', 'emergency', 'surgery', 'exams', 'dental', 'grooming'
    )),
    CONSTRAINT pet_consultations_time_chk CHECK (extract(second FROM occurred_time) = 0),
    CONSTRAINT pet_consultations_weight_chk CHECK (weight_kg BETWEEN 0.01 AND 150),
    CONSTRAINT pet_consultations_temperature_chk CHECK (temperature_c BETWEEN 30.0 AND 45.0),
    CONSTRAINT pet_consultations_attachment_count_chk CHECK (attachment_count BETWEEN 0 AND 10),
    CONSTRAINT pet_consultations_version_chk CHECK (version > 0)
);

-- Timeline order of one pet (the store's history query and its cursor).
CREATE INDEX pet_consultations_timeline_idx
    ON public.pet_consultations (pet_id, occurred_on DESC, occurred_time DESC NULLS LAST, id DESC);
CREATE INDEX pet_consultations_owner_idx ON public.pet_consultations (owner_id);

CREATE TRIGGER pet_consultations_entity_timestamps
    BEFORE INSERT OR UPDATE ON public.pet_consultations
    FOR EACH ROW
EXECUTE FUNCTION public.set_entity_timestamps();

-- Up to 10 files per consultation: JPEG/PNG images (<= 1 MiB, enforced by the
-- service) or PDFs (<= 5 MiB).
CREATE TABLE public.pet_consultation_files (
    id uuid PRIMARY KEY DEFAULT uuid_generate_v4(),
    consultation_id uuid NOT NULL REFERENCES public.pet_consultations (id) ON DELETE CASCADE,
    content_type varchar(32) NOT NULL,
    filename varchar(120) NOT NULL DEFAULT '',
    data bytea NOT NULL,
    created_at timestamptz NOT NULL DEFAULT now(),
    CONSTRAINT pet_consultation_files_content_type_chk CHECK (content_type IN ('image/jpeg', 'image/png', 'application/pdf')),
    CONSTRAINT pet_consultation_files_size_chk CHECK (octet_length(data) BETWEEN 1 AND 5242880)
);

CREATE INDEX pet_consultation_files_consultation_idx ON public.pet_consultation_files (consultation_id, created_at, id);
