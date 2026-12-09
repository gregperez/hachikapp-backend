# Changelog

## Unreleased

### Added

- Medical history ("Historial médico"). Migration `000028` adds
  `pet_consultations` and `pet_consultation_files`.
  - Owner routes: `GET /v1/pets/{id}/history?cursor=&limit=` (consultations,
    vaccines and dewormings in one timeline, newest first; `limit` 1 to 50,
    default 20; a non-integer, `0` or out-of-range `limit` and a bad cursor
    are 422), `GET/POST /v1/pets/{id}/consultations`,
    `GET/PUT/DELETE /v1/pets/{id}/consultations/{cid}`,
    `POST /v1/pets/{id}/consultations/{cid}/attachments` (multipart, field
    `file`, 201) and `GET/DELETE .../attachments/{aid}` (downloads with
    `Content-Disposition: attachment`, `nosniff`, `private, no-store`).
  - Only `kind` and `occurredOn` are required; `occurredTime` (HH:MM) is
    optional. Every consultation response lists its `attachments` (id,
    filename, contentType, createdAt) besides `attachmentCount`; the owner's
    carries `locked` and `deletable`, the vet's `signedByMe`.
  - Attachments: JPEG/PNG up to 1 MiB (re-encoded without metadata) or PDF up
    to 5 MiB, detected from the bytes (422 otherwise, 413 when too large); at
    most 10 per consultation (409) and 500 consultations per pet (409 "The
    pet already has 500 consultations"). The upload route is the only new
    one exempt from the global 1 MiB body limit.
  - A consultation signed by a vet is locked for its owner (409
    `CONSULTATION_LOCKED`); once that vet loses its active, verified access,
    the owner may delete it (not edit it).
  - Vets with an active access see the history: the same routes under
    `/v1/shared/pets/{id}/…` with whitelist DTOs (doses with the fields of
    their vaccine and deworming sections); they read everything and change
    only what they signed. Walkers and strangers get 404. The access request
    email now says that the access includes "vacunas, desparasitantes e
    historial médico".
  - Deploy the backend before the frontend (migration `000028` and these
    routes).

- Deworming records ("Sección de desparasitantes"). Migration `000027` adds
  `pet_vaccines.kind` (`vaccine` | `deworming`); existing rows stay vaccines
  and the historical table names are kept.
  - Owner routes under `/v1/pets/{id}/dewormings`: `GET`, `POST`,
    `PUT/DELETE /{did}`, `PUT/GET/DELETE /{did}/photo` and
    `GET /{did}/calendar.ics` ("Desparasitar a {pet}: {product}", its own
    `UID` and PRODID, the vaccine alarms). No certificate routes.
    `periodKind` is `weeks`, `months` or `yearly`; `single` is a 422. At most
    200 dewormings per pet (409 "The pet already has 200 deworming
    records"), counted apart from vaccines.
  - Vet routes under `/v1/shared/pets/{id}/dewormings` (list, create, edit
    and delete signed dewormings, photo), same rules and whitelist DTO as the
    vet's vaccine routes. A deworming signed by a vet is locked for its owner
    (409 `VACCINE_LOCKED`).
  - Vaccine and deworming routes never mix: `GET .../vaccines` returns no
    dewormings and a deworming id on a vaccine route is 404 (and the other
    way round).
  - Notices `deworming_due_soon`, `deworming_due` and `deworming_overdue`
    (payload `productName`), by email and in the bell. The email links
    `{PUBLIC_BASE_URL}/dashboard/pets/{petId}#desparasitantes` ("Ver
    desparasitantes").
  - Notices: dewormings with a cycle of 4 weeks or less (1 month counts as
    4 weeks) skip the 7-days-before notice; they get only the same-day and
    the 7-days-after ones. Vaccines keep the three.
  - Deploy the backend before the frontend: the frontend's deworming section
    needs these routes and notice kinds.

- Configurable minimum password length in Ajustes ("Largo mínimo de
  contraseña"). Migration `000026` (nullable
  `app_settings.password_min_length`, CHECK 8 to 64; `NULL` means the
  default of 8). `GET/PUT /v1/settings` carry the effective integer
  `passwordMinLength`; `PUT` without the key keeps the stored value. A value
  outside 8 to 64, or not a JSON integer (`"12"`, `12.5`), is a 422, and so
  is `"passwordMinLength": null`: unlike `"signupEnabled": null`, which is
  treated as if the key were omitted, the minimum cannot be sent back to
  unset. The settings audit lists `passwordMinLength` whenever the stored
  value changes (names only).
- Every place that creates or changes a password reads the minimum on each
  request, so a change applies without a restart: signup, reset password,
  accepting a walker invitation, an admin creating a user, changing one's
  own password and the first-admin tool (`cmd/bootstrap-admin`). If the
  settings cannot be read, the minimum is 8. The maximum stays 128
  characters. Existing passwords are not checked again: a user whose
  password is shorter than a raised minimum still logs in.
- `GET /v1/public/config` also returns `passwordMinLength` (effective
  integer, still `Cache-Control: no-store`), so the web front end shows the
  same minimum the server applies.
- Public signup switch in Ajustes. Migration `000025` (nullable
  `app_settings.signup_enabled`). `GET/PUT /v1/settings` carry the effective
  `signupEnabled`; `PUT` without the key keeps the stored value. The signup,
  verify-email and resend-verification routes and `GET /v1/public/config`
  (now `Cache-Control: no-store`) ask the switch on every request, so a
  change applies without a restart; if the settings cannot be read, signup
  stays closed. The settings audit lists `signupEnabled` whenever the stored
  value changes (names only).
- `SIGNUP_ENABLED` is now only the default until an admin saves the switch
  from Ajustes. From then on the database value decides and the variable is
  ignored: to close signup afterwards, even in an emergency, use Ajustes, not
  the environment variable.

- Public signup and password recovery ("Registro público"). Migration
  `000024`. Public routes: `POST /v1/auth/signup`, `/verify-email`,
  `/resend-verification`, `/forgot-password`, `/reset-password` and
  `GET /v1/public/config` (`signupEnabled`). Login of an account pending its
  email verification with the right password answers `EMAIL_NOT_VERIFIED`.
  Login now finds an account whatever the letter case of the email.
- New environment variables:
  - `RESEND_API_KEY` (secret, empty by default): sends email through Resend,
    taking precedence over SMTP.
  - `RESEND_FROM` (default `onboarding@resend.dev`): Resend sender. The
    default only delivers to the Resend account owner until a domain is
    verified; production logs a warning while it is used.
  - `SIGNUP_ENABLED` (default `false`): off, the signup, verify-email and
    resend-verification routes answer 404; password recovery works either way.

- Vaccine records ("Sección de vacunas"). Migration `000022`.
  - Owner routes under `/v1/pets/{id}/vaccines`: `GET` (all doses, newest
    first, with `status` and `nextDueOn`), `POST`, `PUT /{vid}` (needs
    `version`; stale version is 409), `DELETE /{vid}`, `PUT/GET/DELETE
    /{vid}/photo`, `PUT/GET/DELETE /{vid}/certificate` and `GET
    /{vid}/calendar.ics` (all-day event with reminders 7 days before and on
    the day at 09:00; 404 without a next date). Another account's pet is 404.
    Dates are `YYYY-MM-DD`; at most 200 doses per pet (409).
  - Uploads send the raw file as body and the URL-encoded name in the
    `X-Filename` header; the type is detected from the bytes (not the
    `Content-Type` header). Photos: JPEG/PNG up to 1 MiB, re-encoded without
    metadata. Certificates: PDF/JPEG/PNG up to 5 MiB. Unsupported format is
    422, too large is 413. Downloads are `Content-Disposition: attachment`,
    `X-Content-Type-Options: nosniff` and `Cache-Control: private, no-store`.
  - Body limit: only `PUT /v1/pets/{id}/vaccines/{vid}/certificate` may exceed
    the global 1 MiB request limit (5 MiB, enforced by its handler); every
    other route keeps 1 MiB. `httpapi.LimitRequestBody` now takes an optional
    exemption function.
- Pet records ("Ficha Mascota"): `GET/POST /v1/pets`, `GET/PUT/DELETE
  /v1/pets/{id}` and `GET/PUT/DELETE /v1/pets/{id}/photo` for the
  authenticated account. Records store identification, health conditions,
  the chip-registered owner and an optional second owner as contact data,
  and per-field public visibility (`hidden` / `lost_only` / `always`) with
  defaults from the brand manual. Exact address, chip number and phone
  numbers are never public fields. Migration `000017_pets`.
- A chip number is unique per account (migration `000018`), so nobody can
  squat another owner's chip or probe whether a chip is registered.
  Updates keep the stored visibility of keys the request omits.
- Pet photos (JPEG/PNG up to 1 MiB and 2048 px per side, type sniffed from
  bytes) are re-encoded on the server: EXIF orientation is applied and every
  metadata block (EXIF/GPS, comments, ICC color profiles) is dropped so a
  photo cannot reveal the owner's location. JPEG quality steps down from 88
  until the result fits in 1 MiB. They are stored in PostgreSQL behind `PetPhotoPort`, ready
  to move to object storage.
- Pet tags ("Ficha pública", part 1). Migrations `000019_pet_tags` (tags,
  batches, scans and finder messages) and `000020_tags_permission`, which
  gives the `admin` role the new `TAGS` route and permission (create, read)
  additively: other routes and permissions of the role are kept, and down
  removes only the `TAGS` entries.
  - Public routes without login: `GET /v1/public/tags/{code}` and its
    `/photo`, `POST /v1/public/tags/{code}/scans {visitorId}`, and
    `POST /v1/public/scans/{scanId}/messages` and `/contact` with the
    `X-Scan-Token` header. The profile only carries the fields the owner made
    public (first names only, `ageMonths` instead of the birth date, comuna
    never with digits). Address, chip number, surnames and phone numbers are
    never returned; `/contact` returns only the main phone and only when the
    contact button is visible (else 404). Unknown tags, scans and invalid
    tokens are the same 404. Every public response is `Cache-Control:
    no-store` and `X-Robots-Tag: noindex`. A filled `website` honeypot is
    answered 202 and dropped.
  - Per-IP quotas (429 with `Retry-After`): profile and photo 60/min, scans
    20/h, messages 5/h, contact 3/h. The limiter is in memory; with more than
    one instance it must move to Redis.
  - `AUTH_TRUSTED_PROXY_CIDRS` must include the frontend (Next) server's
    address: public tag calls and login arrive from it, and it forwards the
    visitor's IP in `X-Forwarded-For` (frontend `CLIENT_IP_HEADER`). With the
    list empty, every visitor shares one quota; production now logs a startup
    warning in that case.
  - Owner routes: `GET/POST /v1/pets/{id}/tags` (POST creates a digital tag),
    `POST /v1/pets/{id}/tags/{tagId}/disable`, `POST /v1/tags/{code}/activate
    {petId}` (409 when the tag is already linked or the pet has 5 active tags)
    and `GET /v1/pets/{id}/scans` (keyset paginated, with finder messages).
  - Admin routes (`TAGS`): `GET/POST /v1/admin/tag-batches` (1 to 1000 codes)
    and `GET /v1/admin/tag-batches/{id}/codes.csv` (`code,url` with
    `PUBLIC_BASE_URL/t/<code>`).
  - New configuration: `PUBLIC_BASE_URL` (public site origin for tag links)
    and `TAG_VISITOR_PEPPER` (keys visitor, scan-token and rate-limit hashes).
    Production requires an `https://` base URL and a pepper of at least 32
    characters other than the development default.
- Owner notifications ("Ficha pública", part 2). Migrations up to `000021`.
  - API for the authenticated owner: `GET /v1/notifications` (keyset
    paginated, newest first; each item carries `kind`, `petId`, `tagId`,
    `scanId`, a camelCase `payload`, `readAt` and `createdAt`),
    `GET /v1/notifications/unread-count` (`{data:{count}}`),
    `POST /v1/notifications/{id}/read` (204; foreign or unknown is 404) and
    `POST /v1/notifications/read-all` (`{data:{updated}}`). `userId` is never
    returned.
  - Email notifications to the tag owner (`users.email`) for `tag_scanned`,
    `location_shared`, `finder_message` and `phone_revealed`. The first email
    waits 60 s so events of the same scan are grouped in one email. Delivery
    retries at 1 min, 5 min, 30 min, 2 h and 6 h and is `failed` after the
    sixth attempt. Delivery is at least once.
  - Location sharing route: `PUT /v1/public/scans/{scanId}/location` (once
    per scan, 409 if it already exists; 10 per hour per IP).
  - Retention purge: coordinates are set to `NULL` after 30 days (in
    `tag_scans` and in notification payloads); scans, messages and
    notifications are deleted after 180 days.
  - New configuration: `NOTIFICATIONS_ENABLED` (default `true`; when `false`
    in-app notices are still created but no emails are queued and the
    dispatcher does not start), `SMTP_HOST`, `SMTP_PORT` (default 587),
    `SMTP_USER`, `SMTP_PASSWORD` (secret) and `SMTP_FROM`. The mailer is
    chosen as Resend (`RESEND_API_KEY`) > SMTP (`SMTP_HOST`) > log (subject
    only; development and tests). Production always requires Resend or SMTP
    (see Changed). SMTP supports STARTTLS on ports 587/25 only; implicit TLS
    on port 465 is not supported.

### Changed

- **The default minimum password length drops from 15 to 8 characters.**
  Until an admin saves a value in Ajustes, every new or changed password
  needs only 8 characters (the rest of the policy is unchanged: at most 128,
  not containing the name or email, not in the blocklist). To keep the old
  policy after deploying, set "Largo mínimo de contraseña" to 15 in Ajustes.
  `domain.MinPasswordRunes` (15) is gone: use `domain.ValidatePasswordMin`
  with the live value, or `domain.ValidatePasswordContext`, which applies
  `domain.DefaultMinPasswordRunes` (8).
- The built-in offline password blocklist now holds a few hundred of the
  most common 8–14 character passwords (`12345678`, `password1`, `qwertyui`,
  `iloveyou`, `p@ssw0rd`, ...), so they stay rejected at the new default
  minimum. `AUTH_PASSWORD_BLOCKLIST` now adds entries to the built-in list
  instead of replacing it; production should add a larger list there.
- **Production now requires a mailer**: `RESEND_API_KEY` (+ `RESEND_FROM`),
  or `SMTP_HOST` and `SMTP_FROM`, whatever `NOTIFICATIONS_ENABLED` and
  `SIGNUP_ENABLED` say (password recovery is always on). Without one the
  process refuses to start.
- The log mailer no longer logs the recipient, only the subject.
- The production warning for an empty `AUTH_TRUSTED_PROXY_CIDRS` now also
  says that signup, verify-email, resend-verification, forgot-password and
  reset-password share one IP bucket for the whole site.

### Breaking

- HTTP error responses now use `application/problem+json` with stable `code`
  fields instead of the previous `ResponseDto` envelope on 4xx/5xx
  (plan 008 / O-023). Successful 2xx responses still use `ResponseDto`.
- User and role listings now use forward-only cursor pagination ordered by
  `(created_at, id)` descending; page numbers and exact totals were removed.

### Security / reliability

- Optional Ed25519 JWT signing with local `kid` lookup, HMAC overlap, and a
  public access-only JWKS endpoint. Typed security events go to slog without
  tokens or secrets.

- Optional Google Sign-In uses OpenID Connect Authorization Code + PKCE.
  Identities bind by `(issuer, subject)` after an explicit authenticated link.
  The callback never places local or Google tokens in the redirect URL.

- Privileged boolean request fields (`active`, `isAdmin`) require an explicit
  value; omitted fields return 422 instead of defaulting to `false` (O-024).
- Unique conflicts map to HTTP 409 (O-025).
- Logout returns 5xx when refresh-family revocation fails operationally (O-004).
- Production validation applies TLS/placeholder rules to `DATABASE_URL` (O-012).
- Config parse errors for ints/durations/bools abort startup (O-013).
- Go minimum raised to 1.26.6 (O-029).
- Depend on `authBase/v4@v4.3.1` for isolated access/refresh key material,
  JWT key agility, typed security events, session lifecycle contracts,
  equalized login verification, and Argon2id hashing, and on
  `initModules/v2@v2.0.1`.
- Password changes and account deactivation now revoke all refresh families in
  the same PostgreSQL transaction as the account mutation.
- Added bounded, retention-aware expired-session cleanup prepared for lifecycle
  registration in plan 015.
- New passwords use a length-first Unicode policy (15–128 code points at the
  time; the minimum is now set in Ajustes with a default of 8, see Changed),
  an injected offline blocklist, and contextual-term rejection.
- Login and refresh endpoints enforce bounded account, trusted-origin, and
  verified refresh-family quotas with RFC 9457 `429` responses.
- New credential hashes use Argon2id through authBase v4.2; bcrypt remains
  verify-only for existing rows.
- Process composition uses an isolated `Application` with `initModules.NewApp`
  lifecycles (DB, translations, session purge, HTTP). Production paths no
  longer install a global logger or database singleton.
- Process logging migrated from Logrus to `log/slog` (O-027 / plan 011).
