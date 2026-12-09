package testdb_test

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/gregperez/hachikapp-backend/internal/test/testdb"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
)

const (
	dwOwner     = "00000000-0000-0000-0000-000000000001"
	dwPet       = "00000000-0000-0000-0000-0000000000a1"
	dwYearly    = "00000000-0000-0000-0000-0000000000b1"
	dwSingle    = "00000000-0000-0000-0000-0000000000b2"
	dwDeworming = "00000000-0000-0000-0000-0000000000c1"
)

// scratchDB creates an empty database next to DATABASE_TEST_URL and drops it
// when the test ends, so migrations can go up and down without touching the
// shared test schema.
func scratchDB(t *testing.T) *pgxpool.Pool {
	t.Helper()
	dsn, err := testdb.RequireURL()
	if err != nil {
		t.Skip(err.Error())
	}
	ctx := context.Background()
	admin, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Fatalf("connect: %v", err)
	}
	t.Cleanup(admin.Close)

	name := fmt.Sprintf("mig000027_test_%d", time.Now().UnixNano())
	if _, err := admin.Exec(ctx, "CREATE DATABASE "+name); err != nil {
		t.Fatalf("create scratch database: %v", err)
	}
	u, err := url.Parse(dsn)
	if err != nil {
		t.Fatal(err)
	}
	u.Path = "/" + name
	pool, err := pgxpool.New(ctx, u.String())
	if err != nil {
		t.Fatalf("connect scratch: %v", err)
	}
	// Cleanups run last-in first-out: close the scratch pool, then drop it.
	t.Cleanup(func() {
		if _, err := admin.Exec(context.Background(), "DROP DATABASE IF EXISTS "+name+" WITH (FORCE)"); err != nil {
			t.Errorf("drop scratch database: %v", err)
		}
	})
	t.Cleanup(pool.Close)
	if _, err := pool.Exec(ctx, `CREATE EXTENSION IF NOT EXISTS "uuid-ossp"`); err != nil {
		t.Fatalf("uuid-ossp: %v", err)
	}
	return pool
}

// applyUpTo runs every *.up.sql file whose version is <= last, in order.
func applyUpTo(t *testing.T, pool *pgxpool.Pool, last string) {
	t.Helper()
	files, err := filepath.Glob(filepath.Join(migrationsPath(t), "*.up.sql"))
	if err != nil {
		t.Fatal(err)
	}
	sort.Strings(files)
	for _, f := range files {
		if filepath.Base(f)[:6] > last {
			break
		}
		runSQLFile(t, pool, filepath.Base(f))
	}
}

func runSQLFile(t *testing.T, pool *pgxpool.Pool, name string) {
	t.Helper()
	sqlText, err := os.ReadFile(filepath.Join(migrationsPath(t), name))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(context.Background(), string(sqlText)); err != nil {
		t.Fatalf("apply %s: %v", name, err)
	}
}

func mustExec(t *testing.T, pool *pgxpool.Pool, sql string, args ...any) {
	t.Helper()
	if _, err := pool.Exec(context.Background(), sql, args...); err != nil {
		t.Fatalf("%s: %v", sql, err)
	}
}

func mustReject(t *testing.T, pool *pgxpool.Pool, constraint, sql string, args ...any) {
	t.Helper()
	_, err := pool.Exec(context.Background(), sql, args...)
	var pgErr *pgconn.PgError
	if !errors.As(err, &pgErr) || pgErr.Code != "23514" || pgErr.ConstraintName != constraint {
		t.Fatalf("want check_violation on %s, got %v", constraint, err)
	}
}

func queryString(t *testing.T, pool *pgxpool.Pool, sql string) string {
	t.Helper()
	var s *string
	if err := pool.QueryRow(context.Background(), sql).Scan(&s); err != nil {
		t.Fatalf("%s: %v", sql, err)
	}
	if s == nil {
		return ""
	}
	return *s
}

// vaccineData is every vaccine row with its files, reminders and notices,
// without the kind column so it compares across 000027 up and down.
func vaccineData(t *testing.T, pool *pgxpool.Pool) string {
	t.Helper()
	return strings.Join([]string{
		queryString(t, pool, `SELECT string_agg((to_jsonb(v) - 'kind')::text, E'\n' ORDER BY id) FROM public.pet_vaccines v WHERE id <> '`+dwDeworming+`'`),
		queryString(t, pool, `SELECT string_agg(vaccine_id || kind || content_type || md5(data), E'\n' ORDER BY vaccine_id, kind) FROM public.pet_vaccine_files WHERE vaccine_id <> '`+dwDeworming+`'`),
		queryString(t, pool, `SELECT string_agg(to_jsonb(r)::text, E'\n' ORDER BY id) FROM public.vaccine_reminders r WHERE vaccine_id <> '`+dwDeworming+`'`),
		queryString(t, pool, `SELECT string_agg(to_jsonb(n)::text, E'\n' ORDER BY id) FROM public.notifications n WHERE kind LIKE 'vaccine%'`),
	}, "\n--\n")
}

// schemaDefs is the definition of every object 000027 changes.
func schemaDefs(t *testing.T, pool *pgxpool.Pool) string {
	t.Helper()
	return strings.Join([]string{
		queryString(t, pool, `SELECT string_agg(conname || ': ' || pg_get_constraintdef(oid), E'\n' ORDER BY conname)
			FROM pg_constraint WHERE conrelid IN ('public.notifications'::regclass, 'public.pet_vaccines'::regclass) AND contype = 'c'`),
		queryString(t, pool, `SELECT indexdef FROM pg_indexes WHERE indexname = 'pet_vaccines_series_idx'`),
		queryString(t, pool, `SELECT string_agg(column_name, ',' ORDER BY ordinal_position) FROM information_schema.columns WHERE table_name = 'pet_vaccines'`),
	}, "\n--\n")
}

func countRows(t *testing.T, pool *pgxpool.Pool, sql string) int {
	t.Helper()
	var n int
	if err := pool.QueryRow(context.Background(), sql).Scan(&n); err != nil {
		t.Fatalf("%s: %v", sql, err)
	}
	return n
}

func seedVaccines(t *testing.T, pool *pgxpool.Pool) {
	t.Helper()
	mustExec(t, pool, `INSERT INTO public.users (id, name, email, password) VALUES ($1, 'o', 'o-000027@example.com', 'x')`, dwOwner)
	mustExec(t, pool, `INSERT INTO public.pets (id, owner_id, name, species, owner_full_name, owner_phone)
		VALUES ($1, $2, 'Hachi', 'dog', 'O', '+56911111111')`, dwPet, dwOwner)
	mustExec(t, pool, `INSERT INTO public.pet_vaccines (id, pet_id, owner_id, name, series_key, applied_on, period_kind, next_due_on, vet_name, place)
		VALUES ($1, $3, $4, 'Antirrábica', 'antirrábica', '2026-01-10', 'yearly', '2027-01-10', 'Dra. Vera', 'Clínica Sur'),
		       ($2, $3, $4, 'Pipeta', 'pipeta', '2026-02-01', 'single', NULL, '', '')`, dwYearly, dwSingle, dwPet, dwOwner)
	mustExec(t, pool, `INSERT INTO public.pet_vaccine_files (vaccine_id, kind, content_type, data) VALUES ($1, 'photo', 'image/jpeg', '\xffd8ff')`, dwYearly)
	mustExec(t, pool, `INSERT INTO public.vaccine_reminders (vaccine_id, kind, fire_at) VALUES ($1, 'due_today', '2027-01-10 12:00Z')`, dwYearly)
	mustExec(t, pool, `INSERT INTO public.notifications (user_id, pet_id, vaccine_id, kind, payload)
		VALUES ($1, $2, $3, 'vaccine_due', '{"petName":"Hachi"}')`, dwOwner, dwPet, dwYearly)
}

func seedDeworming(t *testing.T, pool *pgxpool.Pool) {
	t.Helper()
	// Same name as the existing single vaccine: a different kind is a different series.
	mustExec(t, pool, `INSERT INTO public.pet_vaccines (id, pet_id, owner_id, name, series_key, applied_on, period_kind, period_value, next_due_on, kind)
		VALUES ($1, $2, $3, 'Pipeta', 'pipeta', '2026-12-01', 'months', 1, '2027-01-01', 'deworming')`, dwDeworming, dwPet, dwOwner)
	mustExec(t, pool, `INSERT INTO public.pet_vaccine_files (vaccine_id, kind, content_type, data) VALUES ($1, 'photo', 'image/png', '\x89504e47')`, dwDeworming)
	mustExec(t, pool, `INSERT INTO public.vaccine_reminders (vaccine_id, kind, fire_at) VALUES ($1, 'due_today', '2027-01-01 12:00Z')`, dwDeworming)
	mustExec(t, pool, `INSERT INTO public.notifications (user_id, pet_id, vaccine_id, kind, payload)
		VALUES ($1, $2, $3, 'deworming_due', '{"petName":"Hachi"}')`, dwOwner, dwPet, dwDeworming)
}

// 000027 must keep vaccine data as is (read back as kind 'vaccine'), accept
// dewormings under its new checks, and its down must remove only deworming
// data and restore the schema left by 000023 (000024-000026 do not touch it).
func TestDewormingMigrationOverExistingData(t *testing.T) {
	pool := scratchDB(t)
	applyUpTo(t, pool, "000026")
	seedVaccines(t, pool)
	before := vaccineData(t, pool)
	schemaBefore := schemaDefs(t, pool)

	runSQLFile(t, pool, "000027_deworming.up.sql")
	if got := vaccineData(t, pool); got != before {
		t.Fatalf("vaccine data changed by up:\n%s\nwant\n%s", got, before)
	}
	if got := queryString(t, pool, `SELECT string_agg(DISTINCT kind, ',') FROM public.pet_vaccines`); got != "vaccine" {
		t.Fatalf("existing rows read kind %q, want vaccine", got)
	}
	if got := queryString(t, pool, `SELECT indexdef FROM pg_indexes WHERE indexname = 'pet_vaccines_series_idx'`); !strings.Contains(got, "(pet_id, kind, series_key, applied_on DESC, id DESC)") {
		t.Fatalf("series index: %s", got)
	}

	seedDeworming(t, pool)
	mustReject(t, pool, "pet_vaccines_deworming_period_chk",
		`INSERT INTO public.pet_vaccines (pet_id, owner_id, name, series_key, applied_on, period_kind, kind)
		 VALUES ($1, $2, 'Collar', 'collar', '2026-12-01', 'single', 'deworming')`, dwPet, dwOwner)
	mustReject(t, pool, "pet_vaccines_kind_chk",
		`INSERT INTO public.pet_vaccines (pet_id, owner_id, name, series_key, applied_on, period_kind, kind)
		 VALUES ($1, $2, 'Collar', 'collar', '2026-12-01', 'yearly', 'other')`, dwPet, dwOwner)
	mustReject(t, pool, "notifications_target_chk",
		`INSERT INTO public.notifications (user_id, pet_id, kind, payload) VALUES ($1, $2, 'deworming_due_soon', '{}')`, dwOwner, dwPet)
	if got := vaccineData(t, pool); got != before {
		t.Fatalf("vaccine data changed by deworming rows:\n%s\nwant\n%s", got, before)
	}

	runSQLFile(t, pool, "000027_deworming.down.sql")
	if got := vaccineData(t, pool); got != before {
		t.Fatalf("vaccine data changed by down:\n%s\nwant\n%s", got, before)
	}
	if n := countRows(t, pool, `SELECT count(*) FROM public.pet_vaccines WHERE id = '`+dwDeworming+`'`); n != 0 {
		t.Fatalf("deworming dose survived down")
	}
	for _, sql := range []string{
		`SELECT count(*) FROM public.pet_vaccine_files WHERE vaccine_id = '` + dwDeworming + `'`,
		`SELECT count(*) FROM public.vaccine_reminders WHERE vaccine_id = '` + dwDeworming + `'`,
		`SELECT count(*) FROM public.notifications WHERE kind LIKE 'deworming%' OR vaccine_id = '` + dwDeworming + `'`,
	} {
		if n := countRows(t, pool, sql); n != 0 {
			t.Fatalf("%s = %d after down", sql, n)
		}
	}
	if got := schemaDefs(t, pool); got != schemaBefore {
		t.Fatalf("schema after down:\n%s\nwant\n%s", got, schemaBefore)
	}

	runSQLFile(t, pool, "000027_deworming.up.sql")
	seedDeworming(t, pool)
	if got := vaccineData(t, pool); got != before {
		t.Fatalf("vaccine data changed by second up:\n%s\nwant\n%s", got, before)
	}
}
