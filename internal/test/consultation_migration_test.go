package testdb_test

import (
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"
)

const (
	csConsultation = "00000000-0000-0000-0000-0000000000d1"
	csVet          = "00000000-0000-0000-0000-000000000002"
	csOtherPet     = "00000000-0000-0000-0000-0000000000a2"
)

// existingData is every row 000028 must leave untouched: users, pets, both
// dose kinds with their files and reminders, and notices.
func existingData(t *testing.T, pool *pgxpool.Pool) string {
	t.Helper()
	return strings.Join([]string{
		queryString(t, pool, `SELECT string_agg(to_jsonb(u)::text, E'\n' ORDER BY id) FROM public.users u`),
		queryString(t, pool, `SELECT string_agg(to_jsonb(p)::text, E'\n' ORDER BY id) FROM public.pets p`),
		queryString(t, pool, `SELECT string_agg(to_jsonb(v)::text, E'\n' ORDER BY id) FROM public.pet_vaccines v`),
		queryString(t, pool, `SELECT string_agg(vaccine_id || kind || content_type || md5(data), E'\n' ORDER BY vaccine_id, kind) FROM public.pet_vaccine_files`),
		queryString(t, pool, `SELECT string_agg(to_jsonb(r)::text, E'\n' ORDER BY id) FROM public.vaccine_reminders r`),
		queryString(t, pool, `SELECT string_agg(to_jsonb(n)::text, E'\n' ORDER BY id) FROM public.notifications n`),
	}, "\n--\n")
}

func consultationTables(t *testing.T, pool *pgxpool.Pool) string {
	t.Helper()
	return queryString(t, pool, `SELECT string_agg(table_name, ',' ORDER BY table_name) FROM information_schema.tables
		WHERE table_schema = 'public' AND table_name LIKE 'pet_consultation%'`)
}

func insertConsultation(t *testing.T, pool *pgxpool.Pool, id, pet string) {
	t.Helper()
	mustExec(t, pool, `INSERT INTO public.pet_consultations
		(id, pet_id, owner_id, kind, occurred_on, occurred_time, doctor_name, place, weight_kg, temperature_c,
		 observations, diagnosis, medical_order)
		VALUES ($1, $2, $3, 'control', '2026-12-01', '10:30', 'Dra. Vera', 'Clínica Sur', 150, 45.0,
		 E'línea 1\nlínea 2', 'Sano', 'Nada')`, id, pet, dwOwner)
}

// 000028 adds the consultation tables without touching existing data, its
// checks reject out-of-range rows, deletes cascade, and its down drops only
// the new tables.
func TestConsultationMigrationOverExistingData(t *testing.T) {
	pool := scratchDB(t)
	applyUpTo(t, pool, "000027")
	seedVaccines(t, pool)
	seedDeworming(t, pool)
	before := existingData(t, pool)

	runSQLFile(t, pool, "000028_pet_consultations.up.sql")
	if got := existingData(t, pool); got != before {
		t.Fatalf("existing data changed by up:\n%s\nwant\n%s", got, before)
	}
	if got := consultationTables(t, pool); got != "pet_consultation_files,pet_consultations" {
		t.Fatalf("tables after up: %q", got)
	}
	if got := queryString(t, pool, `SELECT indexdef FROM pg_indexes WHERE indexname = 'pet_consultations_timeline_idx'`); !strings.Contains(got, "(pet_id, occurred_on DESC, occurred_time DESC NULLS LAST, id DESC)") {
		t.Fatalf("timeline index: %q", got)
	}

	// A full row and an attachment are accepted with defaults filled in.
	insertConsultation(t, pool, csConsultation, dwPet)
	mustExec(t, pool, `INSERT INTO public.pet_consultation_files (consultation_id, content_type, filename, data)
		VALUES ($1, 'application/pdf', 'ficha.pdf', '\x255044462d')`, csConsultation)
	if got := queryString(t, pool, `SELECT version || ',' || attachment_count || ',' || recorded_by_label || ',' || (recorded_by IS NULL)
		FROM public.pet_consultations WHERE id = '`+csConsultation+`'`); got != "1,0,,true" {
		t.Fatalf("defaults: %q", got)
	}
	// Only kind and date are required.
	mustExec(t, pool, `INSERT INTO public.pet_consultations (pet_id, owner_id, kind, occurred_on) VALUES ($1, $2, 'grooming', '2020-01-01')`, dwPet, dwOwner)

	// The timestamps trigger keeps created_at and moves updated_at.
	created := queryString(t, pool, `SELECT created_at::text FROM public.pet_consultations WHERE id = '`+csConsultation+`'`)
	mustExec(t, pool, `UPDATE public.pet_consultations SET created_at = '2000-01-01', updated_at = '2000-01-01', version = version + 1 WHERE id = $1`, csConsultation)
	if got := queryString(t, pool, `SELECT created_at::text FROM public.pet_consultations WHERE id = '`+csConsultation+`'`); got != created {
		t.Fatalf("created_at changed: %q want %q", got, created)
	}
	if got := queryString(t, pool, `SELECT (updated_at > '2000-01-02')::text FROM public.pet_consultations WHERE id = '`+csConsultation+`'`); got != "true" {
		t.Fatal("updated_at not managed by the trigger")
	}

	insertWith := func(column, value string) string {
		return `INSERT INTO public.pet_consultations (pet_id, owner_id, kind, occurred_on, ` + column + `)
			VALUES ('` + dwPet + `', '` + dwOwner + `', 'control', '2026-12-01', ` + value + `)`
	}
	mustReject(t, pool, "pet_consultations_kind_chk", `INSERT INTO public.pet_consultations (pet_id, owner_id, kind, occurred_on)
		VALUES ($1, $2, 'vaccine', '2026-12-01')`, dwPet, dwOwner)
	mustReject(t, pool, "pet_consultations_weight_chk", insertWith("weight_kg", "150.01"))
	mustReject(t, pool, "pet_consultations_weight_chk", insertWith("weight_kg", "0"))
	mustReject(t, pool, "pet_consultations_temperature_chk", insertWith("temperature_c", "45.1"))
	mustReject(t, pool, "pet_consultations_temperature_chk", insertWith("temperature_c", "29.9"))
	mustReject(t, pool, "pet_consultations_time_chk", insertWith("occurred_time", "'10:30:15'"))
	mustReject(t, pool, "pet_consultations_attachment_count_chk", insertWith("attachment_count", "11"))
	mustReject(t, pool, "pet_consultations_version_chk", insertWith("version", "0"))
	mustReject(t, pool, "pet_consultation_files_content_type_chk", `INSERT INTO public.pet_consultation_files (consultation_id, content_type, data)
		VALUES ($1, 'text/html', '\x3c')`, csConsultation)
	mustReject(t, pool, "pet_consultation_files_size_chk", `INSERT INTO public.pet_consultation_files (consultation_id, content_type, data)
		VALUES ($1, 'image/png', '\x')`, csConsultation)

	// A vet signature survives the vet's account; deleting a pet removes its
	// consultations and their files.
	mustExec(t, pool, `INSERT INTO public.users (id, name, email, password) VALUES ($1, 'v', 'v-000028@example.com', 'x')`, csVet)
	mustExec(t, pool, `UPDATE public.pet_consultations SET recorded_by = $1, recorded_by_label = 'Dra. Vera' WHERE id = $2`, csVet, csConsultation)
	mustExec(t, pool, `DELETE FROM public.users WHERE id = $1`, csVet)
	if got := queryString(t, pool, `SELECT (recorded_by IS NULL)::text || recorded_by_label FROM public.pet_consultations WHERE id = '`+csConsultation+`'`); got != "trueDra. Vera" {
		t.Fatalf("signature after vet deletion: %q", got)
	}
	mustExec(t, pool, `INSERT INTO public.pets (id, owner_id, name, species, owner_full_name, owner_phone)
		VALUES ($1, $2, 'Otro', 'cat', 'O', '+56911111111')`, csOtherPet, dwOwner)
	insertConsultation(t, pool, "00000000-0000-0000-0000-0000000000d2", csOtherPet)
	mustExec(t, pool, `INSERT INTO public.pet_consultation_files (consultation_id, content_type, data) VALUES ('00000000-0000-0000-0000-0000000000d2', 'image/jpeg', '\xffd8ff')`)
	mustExec(t, pool, `DELETE FROM public.pets WHERE id = $1`, csOtherPet)
	if n := countRows(t, pool, `SELECT count(*) FROM public.pet_consultations WHERE pet_id = '`+csOtherPet+`'`) +
		countRows(t, pool, `SELECT count(*) FROM public.pet_consultation_files WHERE consultation_id = '00000000-0000-0000-0000-0000000000d2'`); n != 0 {
		t.Fatalf("pet deletion left %d consultation rows", n)
	}
	mustExec(t, pool, `DELETE FROM public.pet_consultations WHERE id = $1`, csConsultation)
	if n := countRows(t, pool, `SELECT count(*) FROM public.pet_consultation_files WHERE consultation_id = '`+csConsultation+`'`); n != 0 {
		t.Fatal("consultation deletion left its files")
	}

	insertConsultation(t, pool, csConsultation, dwPet)
	runSQLFile(t, pool, "000028_pet_consultations.down.sql")
	if got := consultationTables(t, pool); got != "" {
		t.Fatalf("tables after down: %q", got)
	}
	if got := existingData(t, pool); got != before {
		t.Fatalf("existing data changed by down:\n%s\nwant\n%s", got, before)
	}

	runSQLFile(t, pool, "000028_pet_consultations.up.sql")
	insertConsultation(t, pool, csConsultation, dwPet)
	if got := existingData(t, pool); got != before {
		t.Fatalf("existing data changed by second up:\n%s\nwant\n%s", got, before)
	}
}
