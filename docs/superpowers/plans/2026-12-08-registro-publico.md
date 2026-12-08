# Registro público Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Anyone can create an account (owner, vet, walker), verify the email, and recover a forgotten password; emails go out through Resend.

**Architecture:** Hexagonal like Perfiles. New migration 000024 (`account_tokens`, `user_profiles.signup_state/email_verified_at`), a store (`accounttokenstore`), `SignupService` and `PasswordRecoveryService` in `internal/core/services`, a `mailer.Resend` adapter, a public `AccountController`. Frontend: `/registro`, `/verificar/[token]`, `/olvide-contrasena`, `/restablecer/[token]` and login links.

**Tech Stack:** Go (Gin, pgx, golang-migrate, swag), `github.com/resend/resend-go/v4`, Next.js 15 / React 19.

**Spec:** `docs/superpowers/specs/2026-12-08-registro-publico-design.md` (binding sections 4-10). Pattern references: `internal/core/services/invitation_service.go`, `internal/infra/secondary/repositories/postgres/invitationstore`, `internal/infra/primary/controller/invitation_controller.go`, `internal/infra/secondary/ratelimit/invitation.go`.

## Global Constraints

- The Resend API key only comes from the env var `RESEND_API_KEY`; sender from `RESEND_FROM` (default `onboarding@resend.dev`). Never put the key, a real email address or a token in code, tests, logs, docs or commits.
- Without `RESEND_API_KEY`, `mailer.FromConfig` keeps today's behaviour (SMTP if `SMTP_HOST`, else log mailer).
- `SIGNUP_ENABLED` (default `false`): off => `POST /v1/auth/signup`, `/verify-email`, `/resend-verification` answer 404 and `GET /v1/public/config` returns `signupEnabled:false`; `forgot-password` and `reset-password` work regardless.
- Tokens: 256 random bits, only the SHA-256 hash stored, single use, travel in POST bodies; verify_email expires in 24 h, reset_password in 1 h; a new token for the same (user, purpose) revokes the previous open one.
- Signup, forgot-password and resend-verification always answer the same `202` body whatever the email state; per-IP limit exceeded => 429; per-email limit exceeded => same 202 but nothing is sent. Limits: signup 5/h per IP and 3/h per email; forgot and resend 5/h per IP and 3/h per email; verify and reset 20/h per IP.
- Self-registered accounts are created `active=false`, profile `signup_state='pending_email'`; verification activates only when `signup_state='pending_email'` (an account an admin deactivated is never reactivated by a token). "Inactive foreign" accounts (invited walker not accepted, admin-deactivated) get a 202 and no email from signup and forgot-password.
- Account types allowed at signup: owner, vet, walker only. Never admin, never roles. A vet needs `professionalName` and `clinic` (max 120 each) and starts `verified=false`.
- Password policy is the existing one (min 15, not containing name/email; reuse `passwordcheck`). Reset revokes all refresh sessions of the user.
- Login of a `pending_email` account with the correct password answers a distinct error code `EMAIL_NOT_VERIFIED`; wrong password keeps the generic credentials error.
- Audit events (no secrets): `signup`, `email_verified`, `password_reset_requested`, `password_reset`.
- Existing flows (admin creates users, invitations, Google login) do not change behaviour.
- Go modules cannot be downloaded in the cloud: `resend-go/v4` must come from the Mac module cache (see the previous plan's `env.md` approach: file:// GOPROXY). Frontend tests: `bash .claude-tmp/test.sh <one test file>`, one file per run, stub `fetch` (`vi.mock` is inert).
- Commit trailers: `Co-Authored-By: Claude Sonnet 5.5 <noreply@anthropic.com>` and `Claude-Session: https://claude.ai/code/session_012gE22NPAuPwVyDs1QwuKE2`. Never rewrite history, never push.

## Review Focus

- Existing email on signup: same 202, same body, no account created, no error, no timing-visible extra work beyond sending the notice.
- Token reuse, expired token, token of another purpose (a verify token must not reset a password and vice versa).
- Admin-deactivated user with an old verify/reset link stays inactive; invited-not-accepted walker gets no email from signup/forgot.
- Per-email limit cannot be used to block the victim (still 202) and per-IP gives 429.
- Reset invalidates every refresh session; the "password changed" email is sent.
- `SIGNUP_ENABLED=false` hides signup but not password recovery; frontend hides "Crear cuenta".

---

### Task R1: Migration 000024, domain and account token store

**Files:**
- Create: `internal/resources/sql/migrations/000024_registro_publico.up.sql` and `.down.sql`
- Create: `internal/core/domain/account_token.go`, `internal/core/ports/account_token.go`
- Create: `internal/infra/secondary/repositories/postgres/accounttokenstore/store.go` + `store_test.go`
- Modify: `internal/core/domain/profile*.go` (add `SignupState`), `internal/infra/secondary/repositories/postgres/accessstore` profile read/write to carry `signup_state`

**Interfaces:**
- Produces: `domain.AccountTokenPurpose` (`TokenVerifyEmail`, `TokenResetPassword`); `domain.SignupState` (`SignupPendingEmail`, `SignupVerified`); `domain.AccountToken{ID, UserID, Purpose, ExpiresAt}`; `ports.AccountTokenPort`:
  - `CreateSelfRegistered(ctx, name, email, passwordHash string, accountType domain.AccountType, professionalName, clinic, tokenHash string, expiresAt time.Time) (userID string, err error)` — one tx: inactive user, profile with `signup_state='pending_email'` (vet `verified=false`), verify token; `domain.ErrConflict` if the email exists.
  - `IssueToken(ctx, userID string, purpose domain.AccountTokenPurpose, tokenHash string, expiresAt, now time.Time) error` — revokes open tokens of that (user, purpose), stores the new one.
  - `Consume(ctx, purpose domain.AccountTokenPurpose, tokenHash string, now time.Time) (domain.AccountToken, error)` — marks used atomically; `domain.ErrInvitationInvalid`-style `domain.ErrAccountTokenInvalid` when unknown, used, expired or other purpose.
  - `ActivateVerified(ctx, userID string, now time.Time) (bool, error)` — sets `active=true`, `signup_state='verified'`, `email_verified_at` only when state is `pending_email`; false otherwise.
  - `SetPassword(ctx, userID, passwordHash string) error`.
  - `StateOf(ctx, email string) (AccountState, error)` where `AccountState{UserID string; Exists, Active, PendingEmail bool; Type domain.AccountType}` for the signup/forgot branching (lookup by lower(email)).

- [ ] **Step 1: Write failing store tests** (DB tests like `invitationstore/store_test.go`): create self-registered owner and vet (profile and token rows exist, user inactive, vet unverified); duplicate email (also different case) => `ErrConflict`; `IssueToken` revokes the previous open token of the same purpose; `Consume` works once, fails on reuse, on expiry and with the other purpose; `ActivateVerified` activates a `pending_email` user and returns false (changing nothing) for an admin-deactivated verified user; `StateOf` returns the right flags for active, pending, deactivated and missing.
- [ ] **Step 2: Write migration 000024** (up and down): `account_tokens(id uuid pk default uuid_generate_v4(), user_id uuid references users on delete cascade, purpose text check in ('verify_email','reset_password'), token_hash text unique, expires_at, used_at null, revoked_at null, created_at)`; `user_profiles` add `signup_state text null check in ('pending_email','verified')` and `email_verified_at timestamptz null`. Down drops them. Run `/home/claude/migrate.sh`-style apply before tests.
- [ ] **Step 3: Implement** domain types, port and store per the interfaces above (follow `invitationstore` transaction style; hash comparison by unique index lookup).
- [ ] **Step 4: Run** `go test -p 1 ./internal/infra/secondary/repositories/postgres/accounttokenstore/...` => PASS; `go build ./... && go vet ./...`.
- [ ] **Step 5: Commit** `feat(registro): account tokens store and migration`.

### Task R2: Resend mailer, config and email templates

**Files:**
- Create: `internal/infra/secondary/mailer/resend.go` + `resend_test.go`
- Modify: `internal/infra/secondary/mailer/log.go` (`FromConfig`), `internal/infra/config/appconfig/load.go` + config structs (`Notifications.Resend{APIKey, From}`, `Signup{Enabled bool}`), `go.mod`/`go.sum`
- Create: `internal/core/services/account_email.go` + `account_email_test.go`

**Interfaces:**
- Produces: `mailer.NewResend(cfg appconfig.ResendConfig) ports.Mailer` (sends `domain.Email{To,Subject,Text,HTML}` with `resend-go/v4`; the HTTP base URL is injectable for tests; never logs the key or body); `FromConfig` picks Resend when `RESEND_API_KEY` is set; config keys `RESEND_API_KEY`, `RESEND_FROM` (default `onboarding@resend.dev`), `SIGNUP_ENABLED` (bool, default false), `appconfig.Config.Signup.Enabled`.
- Produces in services: `RenderVerifyEmail(to, name, link string) domain.Email`, `RenderAccountExists(to, name, recoverLink string) domain.Email`, `RenderPasswordReset(to, name, link string) domain.Email`, `RenderPasswordChanged(to, name string) domain.Email` (Spanish, text + HTML, HTML escapes user input, link only in the body).

- [ ] **Step 1: Failing tests:** Resend adapter against an `httptest` server asserts method/path/JSON (`from`, `to`, `subject`, `html`, `text`) and `Authorization: Bearer <key>`; an API error status returns an error that does not contain the key; `FromConfig` returns Resend/SMTP/Log in that precedence; config loader reads the three env vars and defaults; each renderer contains the link, escapes a name like `<b>x</b>`, and the password-changed email has no link.
- [ ] **Step 2: Add dependency** `github.com/resend/resend-go/v4` (from the Mac module cache) and implement the adapter (use the SDK with a custom base URL for tests) plus the config and renderers.
- [ ] **Step 3: Run** `go test -p 1 ./internal/infra/secondary/mailer/... ./internal/infra/config/... ./internal/core/services/ -run 'Email|Resend|Config'`; `go build ./... && go vet ./...`.
- [ ] **Step 4: Commit** `feat(registro): resend mailer, signup config and email templates`.

### Task R3: SignupService (signup, verify, resend)

**Files:**
- Create: `internal/core/services/signup_service.go` + `signup_service_test.go`
- Modify: `internal/core/usecase*.go` (add `core.SignupUseCase`), `internal/infra/secondary/ratelimit/` (new scopes file `account.go`), `internal/core/ports/login_limiter.go` (new scopes)

**Interfaces:**
- Consumes: R1 `ports.AccountTokenPort`, R2 renderers, `ports.Mailer`, `ports.AuditPort` (as in `invitation_service.go`), the existing password hasher and `passwordcheck`, `ports.LoginLimiter` for IP scopes plus a per-email counter.
- Produces: `SignupService` with `Signup(ctx, in SignupInput) error`, `VerifyEmail(ctx, token string) error`, `ResendVerification(ctx, email string) error`, `WithClock`; `SignupInput{Name, Email, Password string; AccountType domain.AccountType; ProfessionalName, Clinic string; IP string}`; errors `core.ErrSignupDisabled`, `core.ErrWeakPassword`/validation errors already used by the user service, `domain.ErrAccountTokenInvalid`, `core.ErrTooManyRequests` (IP limit only); scopes `SignupIPLimit, SignupEmailLimit, ResendIPLimit, ResendEmailLimit, VerifyIPLimit`.
- Behaviour (spec 6, 8b): `Signup` lower-cases and trims the email; validates type and fields and password policy (validation errors are the only non-202 results besides 429/disabled); `StateOf` branch: missing => create + verify email; active, or `pending_email` (within cooldown rules) => account-exists notice / resend verification; inactive foreign => silently nothing. Per-email limit exceeded => return nil and send nothing.

- [ ] **Step 1: Failing tests** (fake port, fake mailer, memory limiter): new owner/vet/walker creates pending account and sends one verify email with the link `<baseURL>/verificar/<token>` (assert the token appears only in the email); vet without professionalName/clinic => validation error; type `admin` rejected; weak password rejected; existing active email => no account, one "account exists" email, returns nil; pending email => verification re-sent, previous token revoked; invited-not-accepted and admin-deactivated emails => nil, zero emails; per-email limit => nil and zero emails; IP limit => `ErrTooManyRequests`; `SIGNUP_ENABLED` false => `ErrSignupDisabled`; `VerifyEmail` activates and audits, fails on reuse/expiry/wrong purpose and never activates an admin-deactivated account; `ResendVerification` always nil.
- [ ] **Step 2: Implement** `SignupService` and the limiter scopes (copy `InvitationScopes` shape; per-email counter keyed by a hash of the lower-cased email, not the raw email).
- [ ] **Step 3: Run** `go test -p 1 ./internal/core/services/ -run 'Signup'` => PASS; `go build ./... && go vet ./...`.
- [ ] **Step 4: Commit** `feat(registro): signup and email verification service`.

### Task R4: Password recovery and login for unverified accounts

**Files:**
- Create: `internal/core/services/password_recovery_service.go` + `_test.go`
- Modify: the login path (`internal/infra/primary/controller/auth_controller.go` and the credential lookup it uses) to return `EMAIL_NOT_VERIFIED`; `ports.SessionPort`/refresh store revoke-all-for-user (reuse what `ChangePassword` or `SetActive(false)` uses)

**Interfaces:**
- Consumes: R1 port (`IssueToken`, `Consume`, `SetPassword`, `StateOf`), R2 renderers, session revocation used by `UserService.SetActive`/`ChangePassword`, password hasher/policy.
- Produces: `PasswordRecoveryService` with `Forgot(ctx, email, ip string) error`, `Reset(ctx, token, newPassword string) error`; `core.PasswordRecoveryUseCase`.
- Behaviour: `Forgot` sends the reset email only for an existing **active** account (inactive foreign and pending accounts get nothing; same nil result; per-email limit silent; IP limit => `ErrTooManyRequests`); `Reset` validates policy, consumes a `reset_password` token, sets the hash, revokes every refresh session, audits `password_reset`, sends `RenderPasswordChanged`. Login: correct password on a `pending_email` account => problem code `EMAIL_NOT_VERIFIED` (401, distinct); wrong password => the existing generic error.

- [ ] **Step 1: Failing tests:** active user gets one reset email; unknown, pending, deactivated and invited emails get none and return nil; reset with valid token changes the hash, revokes sessions and emails the notice; reused/expired/verify-purpose token => `ErrAccountTokenInvalid`; weak password => validation error and the token is NOT consumed; second `Forgot` revokes the first token; per-email limit silent, IP limit 429; login of pending account with right password => `EMAIL_NOT_VERIFIED`, with wrong password => generic.
- [ ] **Step 2: Implement** the service and the login branch (look up pending state only after the password check succeeds so nothing leaks).
- [ ] **Step 2b: Invitation interplay (spec 9):** add a test in `access_service_test.go`/`invitation_service_test.go` that inviting an email that belongs to a self-registered walker (active, or `pending_email`) reuses that account, grants the access and sends no invitation link or password email (for a `pending_email` walker the access is granted and waits); inviting an inactive foreign walker keeps today's behaviour. Adjust `InvitationService.existingWalker`/`RenewPending` conditions only as far as this test needs (invited-not-accepted = inactive with no usable password; self-registered pending has a usable password).
- [ ] **Step 3: Run** `go test -p 1 ./internal/core/services/ -run 'Recovery|Login' ` and the controller auth tests; `go build ./... && go vet ./...`.
- [ ] **Step 4: Commit** `feat(registro): password recovery and unverified login`.

### Task R5: Controllers, DTOs, public config, wiring and OpenAPI

**Files:**
- Create: `internal/infra/primary/controller/account_controller.go` + `account_http_test.go`, DTO files under `internal/infra/primary/controller/dto/inputs/account/`
- Modify: `internal/infra/bootstrap/application.go` (wire stores, services, controller; pass `appconfig.Signup`), body-limit/route tables if routes are listed there, `docs/` (regenerate OpenAPI)

**Interfaces:**
- Produces routes (all public, no JWT): `POST /v1/auth/signup`, `POST /v1/auth/verify-email {token}`, `POST /v1/auth/resend-verification {email}`, `POST /v1/auth/forgot-password {email}`, `POST /v1/auth/reset-password {token, password}`, `GET /v1/public/config` => `{signupEnabled}`. Signup/forgot/resend answer `202` with `{message:"Si el correo es válido, te enviamos instrucciones."}` for every non-validation outcome. Error mapping: validation 422, `ErrSignupDisabled` 404, invalid token 404 (single message), limit 429 with `Retry-After` like the other limited routes. Client IP via the existing `ClientOriginResolver`/IP helper used by the invitation controller. Responses of token routes set `Cache-Control: no-store` and `Referrer-Policy: no-referrer`. DTO `binding` tags: email `required,email,max=254`, name `required,max=120`, password `required,max=128`, `accountType` `required,oneof=owner vet walker`, vet fields `required_if=AccountType vet,max=120`.

- [ ] **Step 1: Failing HTTP tests** (like `invitation_http_test.go`): every route happy path, identical 202 body for new/existing email, 422s, 404 when signup is disabled (and forgot/reset still work), 429 on IP exhaustion, `GET /v1/public/config` both values, no token or password in the access log.
- [ ] **Step 1b: Deactivation hook:** add an optional port on `UserService` (like `WithInvitations`) so `SetActive(false)` ALWAYS (even when the account is already inactive) calls `AccountTokenPort.ClearPendingSignup(userID)`; wire it in `application.go`; test that an admin deactivating a `pending_email` account makes its old verify link fail.
- [ ] **Step 2: Implement controller and DTOs, wire in `application.go`** (the Resend mailer comes from `mailer.FromConfig`), add swag annotations, regenerate `docs/` with the swag binary available (note version if it differs from the pinned one).
- [ ] **Step 3: Run** `go build ./... && go vet ./... && go test -p 1 ./...` (known baseline failures: `internal/test` migrate tests, notifystore varchar(300) test, a dao flake).
- [ ] **Step 4: Commit** `feat(registro): public signup and recovery endpoints`.

### Task F1: Frontend api helpers, signup page and login links

**Files:**
- Create: `src/lib/account.ts` + `account.test.ts`, `src/app/registro/page.tsx` + `page.test.tsx`
- Modify: `src/app/login/page.tsx` (+ its test) for links and `EMAIL_NOT_VERIFIED`

**Interfaces:**
- Produces: `getPublicConfig(): Promise<{signupEnabled:boolean}>` (GET `v1/public/config`, failure => `{signupEnabled:false}`), `signup(input)`, `verifyEmail(token)`, `resendVerification(email)`, `forgotPassword(email)`, `resetPassword(token, password)` in `src/lib/account.ts` using the existing `api()`/`post` helpers.

- [ ] **Step 1: Tests:** helpers send exact URLs/methods/bodies; `/registro` shows the form (name, email, password with the existing `PasswordPolicy` guide, type selector Dueño/Veterinario/Paseador, vet fields only for Veterinario, required), POSTs the exact body, then shows "Revisa tu correo"; the same message for any 2xx; 422 shows field/password errors; 429 shows the rate-limit text; when `signupEnabled` is false the page shows "El registro no está disponible por ahora" and the login page hides "Crear cuenta"; login shows "Olvidé mi contraseña" and, on `EMAIL_NOT_VERIFIED`, a "Reenviar correo de verificación" button that calls `resendVerification`.
- [ ] **Step 2: Implement** the helpers, `/registro` (public, not in the middleware matcher) and the login changes.
- [ ] **Step 3: Run** each touched test file separately => PASS.
- [ ] **Step 4: Commit** `feat(registro): signup page and login links`.

### Task F2: Verify, forgot and reset pages and vet review notice

**Files:**
- Create: `src/app/verificar/[token]/page.tsx`, `src/app/olvide-contrasena/page.tsx`, `src/app/restablecer/[token]/page.tsx` with tests, plus a shared public layout like `src/app/invitacion/layout.tsx` (`referrer: no-referrer`, `robots: noindex`)
- Modify: `src/app/dashboard/pacientes/page.tsx` (+ test): unverified vet notice

- [ ] **Step 1: Tests:** `/verificar/[token]` POSTs `{token}` once on load (guard against double effect), shows "Cuenta activada" with a link to `/login` on success and "Enlace inválido o vencido" with a "Pedir otro" link to login on 404; `/olvide-contrasena` sends `{email}` and always shows the neutral message (not for 429); `/restablecer/[token]` validates password rules and confirmation locally, POSTs `{token,password}`, success => link to login, 404 => "Enlace inválido o vencido", 422 => password error; none of them render or log the token; matcher test: none of the four routes is in `src/middleware.ts` matcher; the notice in "Mis pacientes" for `verified === false` becomes the neutral text "Tu cuenta de veterinario no está verificada. Un administrador debe verificarla." (a never-verified vet and a suspended one cannot be told apart, so one text serves both; update the existing test that expects the old "suspendida" text).
- [ ] **Step 2: Implement** pages and layout, reusing `PasswordPolicy`/`visiblePasswordChecks`.
- [ ] **Step 3: Run** each touched test file separately => PASS.
- [ ] **Step 4: Commit** `feat(registro): verification, forgot and reset pages`.

### Task F3: Final verification and merge

- [ ] **Step 1:** backend `go build ./... && go vet ./... && go test -p 1 ./...`; frontend per-file tests of every touched file.
- [ ] **Step 2:** whole-branch review of both repos, one fix wave.
- [ ] **Step 3:** merge locally to `main` in both repos (no push), sync to the Mac, update Trello card "Registro publico" with the Spanish manual (including the Resend env vars and `SIGNUP_ENABLED`) and move it to Done.
