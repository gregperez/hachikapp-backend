# Signup setting in admin Settings — Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development to implement this plan task-by-task.

**Goal:** Let an admin turn public signup on/off from Ajustes → General, effective immediately, replacing the redeploy-only `SIGNUP_ENABLED` switch.
**Architecture:** New nullable `app_settings.signup_enabled`; `SettingsService` resolves the effective value (column, else env default) and exposes `SignupEnabled(ctx) bool`; `AccountController` asks that switch per request. Frontend adds a checkbox.
**Tech Stack:** Go (hexagonal, Gin, pgx, golang-migrate, swag), Next.js 15/React 19.
**Spec:** docs/superpowers/specs/2026-12-09-signup-setting-design.md (backend repo).

## Global Constraints
- Commits: author `WilsonSayago <sayagowilson92@gmail.com>` (`git -c user.name=WilsonSayago -c user.email=sayagowilson92@gmail.com commit`), trailers `Co-Authored-By: Claude Sonnet 5.5 <noreply@anthropic.com>` and `Claude-Session: https://claude.ai/code/session_012gE22NPAuPwVyDs1QwuKE2`. Never push; never rewrite history.
- JSON key is exactly `signupEnabled` (boolean). Settings audit lists only the field name `signupEnabled`, never values.
- `PUT /v1/settings` without `signupEnabled` keeps the current effective value; protected/unknown key rules stay as they are (`signupEnabled` becomes an allowed key).
- Effective value = column if not NULL else `Signup.Enabled` from config; read error → false (fail closed). The API never writes NULL back.
- Disabled signup still answers exactly as today (404 via `core.ErrSignupDisabled`); forgot/reset routes unchanged.
- No secrets, real emails or tokens in code/tests; use example.test.
- Existing tests keep passing; known baseline failures: internal/test migrate tests, notifystore varchar(300), dao `TestSaveFirstAdminConcurrentExactlyOne`.

## Review Focus
- Old client `PUT` without `signupEnabled` must not change the stored value (test).
- Settings read failure must close signup, not open it (test).
- Setting saved true while env is false (and the reverse) → DB wins; NULL → env wins (tests).
- Stale `version` on PUT still returns the stale-version error and does not flip the switch.
- A user without `SETTINGS` update permission cannot flip it (existing guard test extended).

### Task S1: Persist and expose the setting (backend settings stack)
**Files:** Create `internal/resources/sql/migrations/000025_signup_setting.{up,down}.sql`. Modify `internal/core/domain/settings.go` (+test), `internal/core/services/settings_service.go` (+test), `internal/infra/secondary/repositories/postgres/settingsstore/store.go` (+test), `internal/infra/primary/controller/settings_controller.go`, `dto/outputs/settings/settingsresponse.go`, `settings_http_test.go`, regenerated `docs/` (swag, binary /tmp/swag).
**Interfaces:**
- Produces: `domain.AppSettings.SignupEnabled *bool` (stored; nil = follow default), `domain.AppSettingsPatch.SignupEnabled *bool`, `func (s AppSettings) SignupOn(envDefault bool) bool`, `services.NewSettingsService(store, audit, signupDefault bool)`, `(*SettingsService).SignupEnabled(ctx context.Context) bool` (Get + `SignupOn`; any error → false), `core.SettingsUseCase` unchanged except nothing required; response/request field `signupEnabled bool` (response = effective value; request pointer so absence keeps current).
- [ ] Migration up: `ALTER TABLE public.app_settings ADD COLUMN signup_enabled boolean NULL;` down drops it. Store reads/writes it (nil-safe), `RETURNING` includes it.
- [ ] Domain: `IsAllowedSettingKey("signupEnabled")` true; `ChangedSettingFields(before, after)` takes effective values: add `signupEnabled` when `before.SignupOn(d) != after.SignupOn(d)` — give the function the default (`ChangedSettingFields(before, after AppSettings, signupDefault bool)`) and update callers/tests.
- [ ] Service Update: patch nil → keep `current.SignupEnabled`; non-nil → pin to that value (stored even when unchanged vs effective); version/stale/validation behaviour as today.
- [ ] Controller: `decodeSettingsPatch` passes `SignupEnabled`; `toSettingsResponse` needs the default → response carries the effective value (service returns effective via a helper or controller receives the default; choose the smallest wiring, keep `toSettingsResponse` pure-testable).
- Tests: the Review Focus items 1, 3, 4, 5 at service/http level; store round-trip of NULL/true/false (DB tests need `bash /home/claude/migrate.sh` first).
- Verify: `source /home/claude/goenv.sh && go build ./... && go vet ./... && go test -p 1 -count=1 ./internal/core/... ./internal/infra/primary/... ./internal/infra/secondary/repositories/postgres/settingsstore/...` all ok. Commit.

### Task S2: Live switch for the account routes and public config
**Files:** Modify `internal/core/ports/` (new small port or existing file) , `internal/infra/primary/controller/account_controller.go` (+tests in account_http_test.go), `internal/infra/bootstrap/application.go` (+account_wiring_test.go), `.env.example`, `docs/CHANGELOG.md`, `docs/ARCHITECTURE.md` mention, regenerated `docs/` if annotations change.
**Interfaces:**
- Consumes: `(*SettingsService).SignupEnabled(ctx) bool` from S1.
- Produces: `ports.SignupSwitch interface{ SignupEnabled(ctx context.Context) bool }`; `NewAccountController(..., signup ports.SignupSwitch, ...)` replaces the `signupEnabled bool` parameter; `signupOnly` and `PublicConfig` call it per request with `c.Request.Context()`.
- [ ] Wire the same `SettingsService` instance (built with `Config.Signup.Enabled` as default) into the account controller; keep one construction of the service.
- [ ] Tests: switch flips between requests without restarting (a fake switch toggled mid-test): signup 404 → works; `/v1/public/config` reflects it; a switch whose lookup yields false (fail closed) keeps routes 404; bootstrap wiring test: with env `SIGNUP_ENABLED=false` and DB value true the public config says true (DB test).
- [ ] Docs: `.env.example` comment says env is only the initial default, an admin can change it in Ajustes; CHANGELOG entry.
- Verify: go build/vet and `go test -p 1 -count=1 ./internal/infra/primary/... ./internal/infra/bootstrap/... ./internal/core/...` ok. Commit.

### Task F1: Checkbox in Ajustes → General (frontend repo)
**Files:** Modify `src/lib/types.ts` (AppSettings gets `signupEnabled: boolean`), `src/lib/settings.ts` (+`settings.test.ts`: default false in `emptyAppSettings`, `settingsEqual` compares it), `src/app/dashboard/settings/general/page.tsx` (+`page.test.tsx`).
**Interfaces:** Consumes `GET/PUT /v1/settings` with `signupEnabled`. Produces nothing.
- [ ] Checkbox labeled "Permitir que cualquiera cree su cuenta" with the Resend note text from the spec; included in the dirty check and in the PUT body (always sent); loaded from the GET; field errors for `signupEnabled` rendered where other unknown fields are.
- [ ] Tests (stub fetch, `bash .claude-tmp/test.sh <file>`, one file per run): toggling marks the form dirty and the PUT body contains `signupEnabled: true`; initial load reflects the server value; save success shows the new state; stale-version error path unchanged.
- Env: see frontend `.superpowers/sdd/<plan>/env.md` (copy of the earlier env with the new email). Commit.

### Task S3: Final verification, merge, Trello
Whole-branch opus review of both repos, one fix wave, merge locally to main in both repos (no push), sync to the Mac via bundles (Mac main has extra empty deploy commits: merge, don't fast-forward), comment on Trello card "Registro publico" (Spanish) and mention the new setting.
