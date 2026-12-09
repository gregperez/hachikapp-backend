# Configurable minimum password length — Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development to implement this plan task-by-task.

**Goal:** Admin-configurable minimum password length (default 8, range 8–64) applied to every place a password is created, in backend and frontend.
**Architecture:** Nullable `app_settings.password_min_length` (like `signup_enabled`); `SettingsService` resolves the effective value and implements `ports.PasswordPolicy`; services read it per request; public config publishes it; frontend reads it.
**Tech Stack:** Go (hexagonal, Gin, pgx, golang-migrate, swag), Next.js 15/React 19.
**Spec:** docs/superpowers/specs/2026-12-09-password-length-design.md

## Global Constraints
- Commits: `git -c user.name=WilsonSayago -c user.email=sayagowilson92@gmail.com commit`; trailers `Co-Authored-By: Claude Sonnet 5.5 <noreply@anthropic.com>` and `Claude-Session: https://claude.ai/code/session_012gE22NPAuPwVyDs1QwuKE2`. Never push, never rewrite history.
- JSON key exactly `passwordMinLength` (integer). Range 8–64 inclusive, default 8, max password stays 128 runes / 1024 bytes. Out-of-range or non-integer → existing invalid-settings error (422 via current mapping).
- Effective value = column if not NULL else 8. `GET /v1/settings` and `GET /v1/public/config` always carry the effective integer. `PUT` without the key keeps the stored value; the API never writes NULL back. Audit lists the field name `passwordMinLength` whenever the STORED value changes (names only). Stale version never changes it.
- Lookup failure → default 8 (documented). Public config keeps `Cache-Control: no-store`.
- Existing contextual checks (name/email tokens ≥3 chars, blocklist, max length) unchanged. Existing accounts untouched.
- Behaviour change must be documented: CHANGELOG states the default drops from 15 to 8, ARCHITECTURE/.env.example/docs mention the setting; grep for hard-coded 15 (MinPasswordRunes, "15 caracteres", swagger descriptions, tests, frontend MIN_PASSWORD_LENGTH) and update all deliberately.
- Example addresses `example.test` only; no secrets.
- Baseline failures (not yours): internal/test migrate tests (flaky with DB state), notifystore varchar(300), dao `TestSaveFirstAdminConcurrentExactlyOne`.

## Review Focus
- Each of the 6 creation paths enforces the live value (test per path: below min rejected, at min accepted, after raising the setting a previously valid length is rejected).
- Lowering/raising the setting changes behaviour without restart.
- PUT omitting `passwordMinLength` keeps it; frontend sends it only when changed; out-of-range 7 and 65 rejected; value `"12"` (string) and 12.5 rejected.
- Unreadable settings → 8 (not a panic, not a 500).
- Existing users with a shorter password can still log in after the minimum is raised.
- Frontend never hard-codes 15 anymore; `PasswordPolicy` text reflects the live minimum ("Entre N y 128 caracteres").

### Task P1: Persist and expose the setting
**Files:** Create `internal/resources/sql/migrations/000026_password_min_length.{up,down}.sql`. Modify `internal/core/domain/settings.go` (+test), `internal/core/services/settings_service.go` (+test), `internal/infra/secondary/repositories/postgres/settingsstore/store.go` (+test), `internal/infra/primary/controller/settings_controller.go`, `dto/outputs/settings/settingsresponse.go`, `settings_http_test.go`, regenerated `docs/` (swag /tmp/swag).
**Interfaces:**
- Produces: `domain.DefaultMinPasswordRunes = 8`, `domain.MinPasswordRunesFloor = 8`, `domain.MinPasswordRunesCeiling = 64`; `AppSettings.PasswordMinLength *int`; `AppSettingsPatch.PasswordMinLength *int`; `func (s AppSettings) PasswordMinOn() int`; `(*SettingsService).PasswordMinLength(ctx context.Context) int` (Get + effective; any error → 8); `ports.PasswordPolicy interface{ MinLength(ctx context.Context) int }` implemented by a method on SettingsService (name it `MinLength`, delegating); response field `passwordMinLength int` (effective), request `*int ,omitempty`.
- [ ] Migration up: `ADD COLUMN password_min_length smallint NULL CONSTRAINT app_settings_password_min_chk CHECK (password_min_length IS NULL OR password_min_length BETWEEN 8 AND 64)`; down drops column. Store reads/writes it.
- [ ] Domain: allowed settings key `passwordMinLength`; validation range 8–64 → `ErrInvalidSettings`; `ChangedSettingFields` lists `passwordMinLength` when the stored pointers differ (same rule as signupEnabled).
- [ ] Service Update: patch nil keeps current stored; non-nil pins; version/stale/no-op semantics as for signupEnabled.
- Tests: Review Focus bullets 2–5 at service/http/store level (DB tests need `bash /home/claude/migrate.sh`).
- Verify: `source /home/claude/goenv.sh` build/vet and `go test -p 1 -count=1` on core, primary, settingsstore, docs. Commit.

### Task P2: Apply the policy in every creation path and publish it
**Files:** Modify `internal/core/domain/password.go` (+test), services `signup_service.go`, `password_recovery_service.go`, `invitation_service.go`, `user_service.go` (create user + ChangePassword), `admin_bootstrap.go`, their tests, `internal/infra/primary/controller/account_controller.go` + `dto/outputs/publicconfig/responses.go`, `internal/infra/bootstrap/application.go` (+wiring test), docs (`CHANGELOG.md`, `ARCHITECTURE.md`, `.env.example` if relevant), regenerated `docs/`.
**Interfaces:**
- Consumes: `ports.PasswordPolicy` from P1.
- Produces: `domain.ValidatePasswordMin(ctx context.Context, password string, minRunes int, blocklist PasswordBlocklist, contextualTerms ...string) error` (min clamped to ≥ floor; length rules otherwise identical); `ValidatePasswordContext` keeps its signature and delegates with `DefaultMinPasswordRunes`; the 6 services call `ValidatePasswordMin` with the live value (inject `ports.PasswordPolicy` through constructors/options; nil → default 8); public config response gains `passwordMinLength int`.
- [ ] Wire the single `SettingsService` instance as the policy everywhere in bootstrap (admin bootstrap included).
- [ ] Tests per Review Focus bullets 1, 2, 4, 5 (all six paths, raise/lower without restart, unreadable → 8, public config carries the value, old short-password user still logs in).
- [ ] Update every hard-coded 15 in backend tests/docs deliberately; CHANGELOG flags the default change 15 → 8.
- Verify: build/vet and `go test -p 1 -count=1` on core, primary, bootstrap, docs. Commit.

### Task F1: Frontend — setting field and live policy (frontend repo)
**Files:** Modify `src/components/password-policy.tsx` (+test), `src/lib/account.ts` (getPublicConfig also returns `passwordMinLength`, default 8 when unreadable; +test), a small hook/provider or helper (e.g. `src/lib/password-policy.ts`) used by `src/app/registro/page.tsx`, `src/app/restablecer/[token]/page.tsx`, `src/app/invitacion/[token]/page.tsx`, `src/app/dashboard/profile/page.tsx`, `src/app/dashboard/users/page.tsx` (+their tests as needed); `src/lib/types.ts`, `src/lib/settings.ts` (+test), `src/app/dashboard/settings/general/page.tsx` (+test).
**Interfaces:** Consumes `GET /v1/public/config` → `{signupEnabled, passwordMinLength}` and `GET/PUT /v1/settings` with `passwordMinLength` (response = effective; PUT sends it only when changed).
- [ ] `visiblePasswordChecks(password, name, email, minLength = 8)` and `PasswordPolicy` accept `minLength`; copy "Entre {min} y 128 caracteres"; remove the hard-coded 15.
- [ ] Settings page: number input "Largo mínimo de contraseña" (8–64) with note "Aplica a registro, restablecer, invitaciones y cambios de contraseña."; local validation 8–64 integers; dirty tracking; PUT omits the key unless changed; error display for `passwordMinLength` 422.
- Tests (stub fetch; `bash .claude-tmp/test.sh <file>` one file per run): policy shows live min; each page gets min from config (at least registro and restablecer); settings omit/send behaviour; range validation 7 and 65 blocked locally.
- Commit.

### Task P3: Final verification, merge, Trello
Whole-branch opus review of both repos, one fix wave, merge locally to main (no push), delete old merged branches in both repos (local and the Mac's), sync to the Mac via bundles (merge, don't fast-forward; Mac main is ahead), Trello comment (Spanish) incl. the default-change warning.
