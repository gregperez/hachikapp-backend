# Sección de vacunas: plan de implementación

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** El dueño registra las vacunas de su mascota (con foto y certificado) y la app le recuerda la próxima dosis por correo, en la campana y en su calendario.

**Architecture:**
- **Backend:**
  - Dominio puro en `vaccine.go` (fechas, validación, estado, horas de recordatorio, `.ics`).
  - `vaccinestore` para PostgreSQL: dosis, archivos y recordatorios, con recálculo de la serie en la misma transacción.
  - `VaccineService` para la lógica de negocio.
  - Controller del dueño.
  - Proceso `VaccineReminderDispatcher`, que convierte los recordatorios vencidos en avisos con `notifystore.InsertEvent`; los avisos usan el correo y la campana que ya existen.
- **Frontend:** helpers en `src/lib/vaccines.ts`, el formulario y la sección "Vacunas" en la ficha.

**Tech Stack:** Go 1.27, Gin, pgx, golang-migrate, swag; Next.js 15, React 19, TypeScript.

**Spec:** `docs/superpowers/specs/2026-10-26-seccion-vacunas-design.md`

## Global Constraints

- **Dependencias:** ninguna nueva en Go ni en npm.
- **Migraciones:** solo hacia adelante. La última existente es la 000021; esta usa la 000022.
- **Datos de una dosis:**
  - `name`: 1 a 80 caracteres;
  - `vet_name`: hasta 80; `place`: hasta 120;
  - `period_kind`: `single` | `weeks` (1–52) | `months` (1–36) | `yearly`;
  - fecha manual: posterior a la aplicación y como máximo 5 años después;
  - fecha de aplicación: no puede ser futura, usando la fecha de hoy en `America/Santiago`;
  - máximo 200 dosis por mascota.
- **Recordatorios:**
  - `due_soon` (−7 días), `due_today` (el día) y `overdue` (+7 días), todos a las 09:00 en `America/Santiago`;
  - el proceso corre cada 15 minutos y toma hasta 50 por ciclo;
  - los que llevan más de 3 días de atraso se cancelan sin avisar.
- **Estado mostrado:** `superseded` | `single` | `overdue` | `due_soon` (de hoy a hoy + 14 días) | `up_to_date`.
- **Archivos:**
  - Foto: JPEG/PNG de hasta 1 MiB, reprocesada con `SanitizePetPhoto`.
  - Certificado: PDF (empieza con `%PDF-`), JPEG o PNG, de hasta 5 MiB. Solo la ruta del certificado puede superar el límite global de 1 MiB.
  - Al descargar: `Content-Disposition: attachment`, `X-Content-Type-Options: nosniff` y `Cache-Control: private, no-store`.
- **Asuntos de los correos:**
  - "{nombre}: en 7 días le toca la vacuna {vacuna}";
  - "{nombre}: hoy le toca la vacuna {vacuna}";
  - "{nombre}: la vacuna {vacuna} está pendiente".
- **Botón del correo:** "Ver vacunas", con el enlace `{PUBLIC_BASE_URL}/dashboard/pets/{petId}#vacunas`.
- **Lista sugerida:**
  - Perro: Antirrábica, Óctuple, Séxtuple y "KC (tos de las perreras)", todas anuales.
  - Gato: Antirrábica, "Triple felina" y "Leucemia felina", todas anuales.
  - Además, "Otra".
- **Textos de cara al usuario:** en español, copiados de la especificación (secciones 6 a 8).
- **Commits:** autor del usuario y el trailer `Co-Authored-By` de siempre. Rama `feature/vacunas` en ambos repos.

## Review Focus

1. **El dueño corrige la fecha de una dosis y queda anterior a otra de la misma vacuna:** los recordatorios pasan a la dosis que ahora es la más reciente. Lo cubre `TestSeriesRecomputeOnEdit` en la tarea 2.
2. **Dos pestañas registran dosis de la misma vacuna a la vez:** la serie termina con una sola dosis con recordatorios vigentes. Lo cubre `TestConcurrentCreatesKeepOneActiveSeries` en la tarea 2.
3. **Chile cambia de horario (abril y septiembre):** los recordatorios igual salen a las 09:00 hora local. Lo cubre `TestReminderTimesAcrossDST` en la tarea 1.
4. **Alguien sube un HTML renombrado como `.pdf`:** se rechaza. Si un archivo raro llegara a guardarse, se descarga como adjunto y nunca se muestra en el navegador. Lo cubren `TestDetectCertificate` en la tarea 1 y `TestFileDownloadHeaders` en la tarea 4.
5. **El certificado pesa 6 MB:** el navegador lo rechaza antes de subirlo con el mensaje de la especificación, y el servidor responde 413 si llega igual. Lo cubren `TestCertificateTooLarge413` en la tarea 4 y el test del formulario en la tarea 8.

---

### Task 1: Dominio de vacunas

**Files:**
- Create: `internal/core/domain/vaccine.go` (+ `vaccine_test.go`), `internal/core/domain/vaccinefile.go` (+ test), `internal/core/domain/vaccineics.go` (+ test)

**Interfaces:**
- Produces:
  - Tipos:
    - `type VaccinePeriodKind string`, con las constantes `PeriodSingle`, `PeriodWeeks`, `PeriodMonths` y `PeriodYearly`;
    - `type VaccineStatus string`, con `StatusSuperseded`, `StatusSingle`, `StatusOverdue`, `StatusDueSoon` y `StatusUpToDate`;
    - `type ReminderKind string`, con `ReminderDueSoon`, `ReminderDueToday` y `ReminderOverdue`;
    - `type VaccineInput struct { Name string; AppliedOn string; PeriodKind VaccinePeriodKind; PeriodValue *int; NextDueOn string; VetName, Place string; Version int64 }`;
    - `type Vaccine struct { ID, PetID, OwnerID, Name, SeriesKey string; AppliedOn time.Time; PeriodKind VaccinePeriodKind; PeriodValue *int; NextDueOn *time.Time; NextDueManual bool; VetName, Place string; HasPhoto, HasCertificate bool; Version int64; CreatedAt, UpdatedAt time.Time }`.
  - Funciones:
    - `func NormalizeVaccineInput(in VaccineInput) VaccineInput`: recorta espacios y colapsa los internos del nombre, el veterinario y el lugar.
    - `func ValidateVaccineInput(in VaccineInput, today time.Time) error`: devuelve un `*PetValidationError` con los campos `name`, `appliedOn`, `periodKind`, `periodValue`, `nextDueOn`, `vetName` y `place`; códigos `required`, `max`, `future`, `range`, `invalid` y `control`.
    - `func SeriesKey(name string) string`.
    - `func ComputeNextDue(applied time.Time, kind VaccinePeriodKind, value *int) *time.Time`: suma con tope al último día del mes.
    - `func VaccineStatusOf(v Vaccine, latestInSeries bool, today time.Time) VaccineStatus`.
    - `func ReminderTimes(nextDue time.Time, loc *time.Location) map[ReminderKind]time.Time`.
    - `func TodayIn(loc *time.Location, now time.Time) time.Time`.
  - Archivos:
    - `func DetectCertificate(data []byte) (contentType string, err error)`: `application/pdf`, `image/jpeg` o `image/png`; si no, `ErrInvalidVaccineFile`.
    - `func SanitizeFilename(name, fallback string) string`.
    - Constantes `MaxVaccineCertificateBytes = 5 << 20` y `MaxVaccinesPerPet = 200`.
  - Errores: `ErrVaccineLimitReached` y `ErrInvalidVaccineFile`.
  - Calendario: `func VaccineICS(v Vaccine, petName string, now time.Time) ([]byte, error)`. Devuelve `ErrNotFound` si no hay próxima fecha.

- [ ] **Step 1: Write the failing tests.**
  - `TestComputeNextDue` (tabla):
    - single → nil;
    - weeks 3: 2026-01-01 → 2026-01-22;
    - months 1: 2026-01-31 → 2026-02-28;
    - months 1: 2028-01-31 → 2028-02-29;
    - yearly: 2028-02-29 → 2029-02-28;
    - months 12: 2026-03-15 → 2027-03-15.
  - `TestValidateVaccineInput`:
    - nombre vacío → `required`; 81 caracteres → `max`; con `\x07` → `control`;
    - aplicación mañana → `future`; fecha mal formada → `invalid`;
    - weeks 0 o 53 → `periodValue` `range`; months 37 → `range`;
    - `nextDueOn` igual a la aplicación o 6 años después → `range`;
    - veterinario de 81 y lugar de 121 → `max`;
    - entrada válida → nil.
  - `TestSeriesKey`: `"  Antirrábica  "` y `"antirrábica"` dan la misma clave; `"Triple  felina"` → `"triple felina"`.
  - `TestVaccineStatusOf`: los cinco estados. El límite de 14 días es inclusivo; vence hoy → `due_soon`; ayer → `overdue`.
  - `TestReminderTimesAcrossDST` (Review Focus 3): con próxima dosis en 2026-04-08 y en 2026-09-10, los tres recordatorios caen a las 09:00 hora de Santiago, cada uno en el offset que corresponde a su fecha.
  - `TestDetectCertificate` (Review Focus 4):
    - un PDF mínimo (`%PDF-1.4…`) → `application/pdf`;
    - JPEG y PNG generados con `image/png` y `image/jpeg` → su tipo;
    - `<html>` → `ErrInvalidVaccineFile`; vacío → error.
  - `TestSanitizeFilename`: `"../../etc/passwd"` → `"passwd"`; `"a\r\nb.pdf"` → `"ab.pdf"`; vacío → fallback; 200 caracteres → recorte a 120 conservando la extensión.
  - `TestVaccineICS`:
    - incluye `BEGIN:VCALENDAR`, `VERSION:2.0`, `PRODID`, `UID:vaccine-{id}@hachikapp`, `DTSTART;VALUE=DATE:20270315` y dos `BEGIN:VALARM`, con disparadores `-P7DT-9H` (7 días antes a las 09:00) y `PT9H` (el día a las 09:00);
    - todas las líneas terminan en `\r\n`;
    - comas y punto y coma escapados en el título "Vacuna Antirrábica, refuerzo de Luna";
    - sin próxima fecha → `ErrNotFound`.
- [ ] **Step 2:** Run `go test ./internal/core/domain/` → FAIL.
- [ ] **Step 3: Implement.**
  - **Fechas con tope:** `AddMonthsClamped(t, n)` toma año, mes y día; suma los meses; si el día supera el último día del mes destino, usa ese último día.
  - **`.ics`:** el título es "Vacuna {nombre} de {mascota}" y la descripción "Próxima dosis. Última aplicación: {fecha}{, lugar}". Las líneas de más de 75 octetos se pliegan.
- [ ] **Step 4:** Run → PASS.
- [ ] **Step 5: Commit** `feat: add vaccine domain rules`.

### Task 2: Migración 000022 y `vaccinestore`

**Files:**
- Create:
  - `internal/resources/sql/migrations/000022_pet_vaccines.up.sql` / `.down.sql`;
  - `internal/core/ports/vaccine.go`;
  - `internal/infra/secondary/repositories/postgres/vaccinestore/{store.go,files.go,reminders.go,store_test.go}`.
- Modify: `Makefile` (agrega `vaccinestore` a `test-db`).

**Interfaces:**
- Consumes: los tipos de la tarea 1.
- Produces: `ports.VaccinePort` con estos métodos:
  - `List(ctx, ownerID, petID string) ([]domain.Vaccine, error)`;
  - `Get(ctx, ownerID, petID, id string) (domain.Vaccine, error)`;
  - `Create(ctx, v domain.Vaccine, loc *time.Location, now time.Time) (domain.Vaccine, error)`, que devuelve `ErrVaccineLimitReached` si la mascota ya tiene 200;
  - `Update(ctx, v domain.Vaccine, expectedVersion int64, loc *time.Location, now time.Time) (domain.Vaccine, error)`, que devuelve `ErrStaleVersion` (reutiliza el de `petstore` o un equivalente de dominio);
  - `Delete(ctx, ownerID, petID, id string, loc *time.Location, now time.Time) error`;
  - `PutFile(ctx, ownerID, petID, id string, f domain.VaccineFile) error`, `GetFile(ctx, ownerID, petID, id string, kind domain.VaccineFileKind) (domain.VaccineFile, error)` y `DeleteFile(...)`.

  Con `type VaccineFile struct { Kind VaccineFileKind; ContentType, Filename string; Data []byte; UpdatedAt time.Time }`.

- [ ] **Step 1: Write the migration.**
  - Tablas `pet_vaccines`, `pet_vaccine_files` y `vaccine_reminders` según la sección 3 de la especificación, con sus `CHECK`, índices y el trigger de timestamps.
  - Cambios en `notifications`:
    - `tag_id` pasa a admitir NULL;
    - se agrega la columna `vaccine_id` (FK con `ON DELETE CASCADE`);
    - se reemplaza `notifications_kind_chk` por uno con los siete tipos;
    - se agrega `CHECK ((kind LIKE 'vaccine_%' AND vaccine_id IS NOT NULL) OR (kind NOT LIKE 'vaccine_%' AND tag_id IS NOT NULL))`.
  - El `down` revierte todo. Antes borra las notificaciones de vacunas, y después restaura el `NOT NULL` y el `CHECK` original.
- [ ] **Step 2: Write the failing integration tests:**
  - `TestCreateSchedulesThreeReminders`: con próxima dosis en 30 días, quedan 3 recordatorios `pending` con sus horas.
  - `TestRemindersInPastAreCancelled`: con próxima dosis en 3 días, `due_soon` nace `cancelled` y los otros dos quedan `pending`.
  - `TestNewDoseSupersedesPrevious`: la segunda dosis de la serie deja `cancelled` los recordatorios pendientes de la primera, y la nueva tiene 3.
  - `TestSeriesRecomputeOnEdit` (Review Focus 1): al mover la segunda dosis a una fecha anterior a la primera, los recordatorios vuelven a la primera.
  - `TestRenameMovesSeries`.
  - `TestDeleteLatestRestoresPrevious`.
  - `TestSentRemindersUntouched`: un recordatorio `sent` sigue `sent` después de recalcular.
  - `TestSingleHasNoReminders`.
  - `TestLimit200`.
  - `TestStaleVersion`.
  - `TestForeignOwnerNotFound`.
  - `TestConcurrentCreatesKeepOneActiveSeries` (Review Focus 2): 4 goroutines crean dosis de "Antirrábica" con fechas distintas, y al final solo la de fecha mayor tiene recordatorios `pending`.
  - `TestFilesRoundTripAndCascade`: foto y certificado se guardan y leen; `has_photo` y `has_certificate` se actualizan; al borrar la dosis se borran sus archivos.
- [ ] **Step 3:** Run `go run ./.tmp/migratecheck && go test -p 1 ./internal/infra/secondary/repositories/postgres/vaccinestore/` → FAIL.
- [ ] **Step 4: Implement.**
  - Cada operación de escritura corre en una transacción que:
    1. bloquea la mascota del dueño con `SELECT … FROM pets WHERE id AND owner_id FOR UPDATE`;
    2. escribe la dosis;
    3. llama a `recomputeSeries(tx, petID, seriesKey, loc, now)` para la serie afectada, y para la anterior si cambió el nombre.
  - `recomputeSeries`: cancela los `pending` de la serie que no pertenecen a la más reciente; luego, para la más reciente con próxima fecha, hace un `upsert` de los 3 tipos con `ON CONFLICT (vaccine_id, kind) DO UPDATE SET fire_at, status = CASE WHEN status = 'sent' THEN 'sent' ELSE <pending|cancelled por hora> END`.
  - El orden de la serie es `applied_on DESC, created_at DESC, id DESC`.
- [ ] **Step 5:** Run → PASS. Migraciones up, down y up hasta la 22. Los tests de `notifystore` y `tagstore` siguen pasando.
- [ ] **Step 6: Commit** `feat: add vaccines schema and store`.

### Task 3: `VaccineService`

**Files:**
- Create: `internal/core/vaccine_usecase.go`, `internal/core/services/vaccine_service.go` (+ test)

**Interfaces:**
- Consumes: `ports.VaccinePort` (tarea 2), `ports.PetPort.GetForOwner` y las funciones de la tarea 1.
- Produces: `core.VaccineUseCase` con:
  - `List(ctx, ownerID, petID) ([]domain.VaccineView, error)`, con `VaccineView{Vaccine; Status VaccineStatus}`, donde el estado se calcula con "hoy" en Santiago;
  - `Create(ctx, ownerID, petID, in) (VaccineView, error)`, `Update(ctx, ownerID, petID, id, in) (VaccineView, error)` y `Delete(ctx, ownerID, petID, id) error`;
  - `PutPhoto(ctx, ownerID, petID, id string, data []byte, filename string) error`, `PutCertificate(ctx, ownerID, petID, id string, data []byte, filename string) error`, `GetFile(ctx, ownerID, petID, id string, kind) (VaccineFile, error)` y `DeleteFile(ctx, ownerID, petID, id string, kind) error`;
  - `Calendar(ctx, ownerID, petID, id) ([]byte, error)`.
- Constructor: `NewVaccineService(store ports.VaccinePort, pets ports.PetPort, loc *time.Location)`, con un campo `now`.

- [ ] **Step 1: Write the failing tests** (con fakes):
  - `TestCreateComputesNextDue`: sin `nextDueOn`, `NextDueManual=false` y la próxima fecha calculada.
  - `TestCreateManualNextDue`.
  - `TestValidationErrorsReturned`: devuelve un `*PetValidationError` y no llama al store.
  - `TestForeignPetNotFound`.
  - `TestPhotoSanitized`: una foto JPEG con EXIF sale sin EXIF; un PNG sigue siendo PNG.
  - `TestCertificateDetectedAndNamed`: con el PDF, el `ContentType` es `application/pdf` y el nombre queda saneado; con HTML → `ErrInvalidVaccineFile`.
  - `TestStatusComputedOnList`: con dos dosis de la misma serie, la vieja queda `superseded`.
  - `TestCalendarUsesPetName`.
- [ ] **Step 2:** Run → FAIL.
- [ ] **Step 3: Implement.** Valida los UUID con el helper que ya existe. Una identidad vacía da el mismo error que en los demás servicios.
- [ ] **Step 4:** Run → PASS.
- [ ] **Step 5: Commit** `feat: add vaccine use cases`.

### Task 4: HTTP, límite de cuerpo del certificado y OpenAPI

**Files:**
- Create: `internal/infra/primary/controller/vaccine_controller.go` (+ `_http_test.go`), DTOs `dto/inputs/vaccines` y `dto/outputs/vaccines`
- Modify:
  - `internal/infra/primary/httpapi/bodylimit.go` (+ test): permite eximir rutas del límite global;
  - `internal/infra/bootstrap/{http.go,application.go}`;
  - docs OpenAPI, `docs/CHANGELOG.md` y `docs/ARCHITECTURE.md`.

**Interfaces:**
- Produces:
  - Las rutas de la sección 5 de la especificación.
  - JSON de una dosis: `{id, petId, name, appliedOn, periodKind, periodValue?, nextDueOn?, nextDueManual, vetName?, place?, hasPhoto, hasCertificate, status, version, createdAt, updatedAt}`.
  - Lista: `{data: VaccineResponse[]}`, con el mismo envoltorio que las otras respuestas 2xx.
  - Errores:
    - `ErrVaccineLimitReached` → 409 "The pet already has 200 vaccine records";
    - versión distinta → 409 "The vaccine was updated by someone else";
    - `ErrInvalidVaccineFile` → 422 "The file must be a PDF, JPEG or PNG";
    - archivo demasiado grande → 413.
  - `httpapi.LimitRequestBody(max int64, exempt func(*http.Request) bool)`: la ruta exenta del certificado aplica su propio `MaxBytesReader` de 5 MiB.

- [ ] **Step 1: Write the failing tests:**
  - `TestVaccineCRUD` (201, 200, 204, lista con `status`).
  - `TestVaccineValidation422` (errores por campo).
  - `TestVaccineStaleVersion409`.
  - `TestVaccineLimit409`.
  - `TestForeignPet404`.
  - `TestCertificateAcceptsPDFUpTo5MiB`: 4,9 MiB → 204.
  - `TestCertificateTooLarge413` (Review Focus 5): 5 MiB + 1 → 413.
  - `TestOtherRoutesStillLimited1MiB`: un JSON de 2 MiB a otra ruta → 413.
  - `TestPhotoRejectsPDF422`.
  - `TestFileDownloadHeaders` (Review Focus 4): `Content-Type`, `Content-Disposition: attachment; filename="…"`, `nosniff` y `private, no-store`.
  - `TestCalendarICS`: `text/calendar; charset=utf-8`, `Content-Disposition: attachment; filename="vacuna-….ics"`; sin próxima fecha → 404.
  - `TestVaccineRoutesRequireAuth`.
- [ ] **Step 2:** Run → FAIL.
- [ ] **Step 3: Implement.**
  - El nombre del archivo viene en la cabecera `X-Filename` (codificado con `encodeURIComponent`) y el cuerpo es binario, igual que la subida de la foto de la mascota.
  - Regenera OpenAPI (corre swag directamente si el `make` falla sin red) y actualiza el test de contrato.
  - CHANGELOG y ARCHITECTURE: la sección de vacunas, los recordatorios y el límite del certificado.
- [ ] **Step 4:** Run `go build ./... && go vet ./... && go test ./internal/... ./docs` (sin `dao`) → PASS.
- [ ] **Step 5: Commit** `feat: add vaccine endpoints`.

### Task 5: Avisos de vacuna (dominio, `InsertEvent` y correo)

**Files:**
- Modify:
  - `internal/core/domain/notification.go` (+ test): los tipos `NotificationVaccineDueSoon`, `NotificationVaccineDue` y `NotificationVaccineOverdue`; `NotificationPayload` suma `VaccineName`, `DueOn`, `AppliedOn`, `Place` y `VetName` (`omitempty`); `TagCode` pasa a `omitempty`; `NotificationDraft` y `Notification` suman `VaccineID`.
  - `notifystore/events.go` y `store.go` (+ tests): insertan y leen `vaccine_id`; los tipos de vacuna nunca se agrupan y su envío por correo sale con `next_attempt_at = now`.
  - `internal/core/services/notification_email.go` (+ test): los asuntos de la sección de Global Constraints, el cuerpo con la próxima dosis y los datos de la última, y el botón "Ver vacunas" con el enlace `#vacunas`.
  - El DTO de notificaciones de la API expone `vaccineId?` y no cambia nada más.

- [ ] **Step 1: Write the failing tests:**
  - `TestRenderVaccineEmails`: los 3 asuntos exactos, la fecha en español, el enlace `…/dashboard/pets/{id}#vacunas`, lugar y veterinario cuando existen, y el contenido escapado.
  - `TestInsertEventVaccineNoGrouping`: una notificación de vacuna crea su envío con `next_attempt_at = now` aunque haya un escaneo pendiente.
  - `TestVaccineNotificationRequiresVaccineID`: sin `vaccine_id`, el `CHECK` de la base la rechaza.
  - `TestListIncludesVaccineID`.
- [ ] **Step 2:** Run → FAIL.
- [ ] **Step 3: Implement.**
- [ ] **Step 4:** Run las suites de `core`, `notifystore`, `tagstore` y la API de notificaciones → PASS.
- [ ] **Step 5: Commit** `feat: support vaccine notifications`.

### Task 6: `VaccineReminderDispatcher`

**Files:**
- Create: `internal/infra/lifecycle/vaccine_reminder_dispatcher.go` (+ `_test.go`), `vaccinestore/claim.go` (+ integración)
- Modify: `internal/core/ports/vaccine.go` y `internal/infra/bootstrap/application.go` (lo registra cuando no está `SkipPurger`)

**Interfaces:**
- Produces:
  - `ports.VaccineReminderPort.FireDue(ctx, now time.Time, limit int, emailEnabled bool, staleAfter time.Duration) (fired, cancelled int, err error)`, que hace todo en una transacción:
    1. `SELECT r.*, v.*, p.name, p.owner_id … FROM vaccine_reminders r JOIN pet_vaccines v JOIN pets p WHERE r.status = 'pending' AND r.fire_at <= $now ORDER BY fire_at LIMIT $n FOR UPDATE OF r SKIP LOCKED`;
    2. si `fire_at < now − staleAfter`, marca `cancelled`;
    3. si no, construye el borrador (`UserID = owner`, `PetID`, `VaccineID`, el tipo que corresponde, el payload con la dosis y `Email = emailEnabled`), llama a `notifystore.InsertEvent` en la misma transacción y marca `sent` con `sent_at = now`.
  - `NewVaccineReminderDispatcher(store, cfg{Interval: 15 min, BatchSize: 50, StaleAfter: 72 h, EmailEnabled bool}, logger)`, con el mismo patrón que `TagRetentionPurger`: `Start` no bloquea, reloj inyectable y errores registrados en el log.

- [ ] **Step 1: Write the failing tests.**
  - Integración:
    - `TestFireDueCreatesOneNotificationEach`;
    - `TestFireDueSkipLocked`: dos llamadas concurrentes sobre 30 recordatorios vencidos dan exactamente 30 avisos;
    - `TestFireDueCancelsStale`: con más de 3 días de atraso queda `cancelled` y sin aviso;
    - `TestFireDueEmailFlag`: con `emailEnabled = false` se crea el aviso sin envío por correo;
    - `TestSupersededNeverFires`.
  - Unitario: el ciclo con un fake y que el proceso se detenga bien.
- [ ] **Step 2:** Run → FAIL.
- [ ] **Step 3: Implement.**
- [ ] **Step 4:** Run `go build`, `go vet`, las suites, `go test -race ./internal/infra/lifecycle/...`, la integración de `vaccinestore`, `notifystore` e `internal/test`, y las migraciones (hasta la 22) → PASS.
- [ ] **Step 5: Commit** `feat: send vaccine reminders`.

### Task 7: Frontend: tipos, lista sugerida, fechas y cliente

**Files:**
- Create: `src/lib/vaccines.ts` (+ test)
- Modify: `src/lib/types.ts`, `src/lib/api.ts` (traducciones), `src/lib/notifications.ts` (+ test)

**Interfaces:**
- Produces:
  - Tipos `Vaccine`, `VaccineStatus`, `VaccinePeriodKind` y `VaccineInput`.
  - `VACCINE_CATALOG: Record<"dog" | "cat", Array<{ name: string; periodKind: "yearly" }>>`.
  - `computeNextDue(appliedOn: string, kind, value?): string | null`, con los mismos casos que `TestComputeNextDue`.
  - `vaccineStatusLabel(v, today = new Date()): string`: "Al día", "Vence en N días", "Vence hoy", "Vencida hace N días" o "Dosis única".
  - `groupBySeries(list): Array<{ latest: Vaccine; history: Vaccine[] }>`.
  - Cliente: `listVaccines(petId)`, `createVaccine`, `updateVaccine`, `deleteVaccine`, `uploadVaccineFile(petId, id, kind, file)` (envía `X-Filename`), `vaccineFileUrl(petId, id, kind)` y `vaccineCalendarUrl(petId, id)`, todos con `dataOf()` donde corresponde.
  - `MAX_CERTIFICATE_BYTES = 5 * 1024 * 1024`.
  - Traducciones: los 409 y el 422 de la tarea 4, y el 413 → "El archivo supera el tamaño máximo (5 MB)."
  - `notificationText` para los 3 tipos de vacuna, con títulos iguales a los asuntos de los correos y cuerpo "Próxima dosis: {fecha}". `notificationHref(n)` devuelve `/dashboard/pets/{petId}#vacunas` para los de vacuna y la ficha para los demás.

- [ ] **Step 1: Write the failing tests:** cada función, con las respuestas en el envoltorio real. Incluye fin de mes, bisiestos y `vaccineStatusLabel` en el límite de 14 días.
- [ ] **Step 2:** Run → FAIL.
- [ ] **Step 3: Implement.** `notifications-list.tsx` navega con `notificationHref`.
- [ ] **Step 4:** Run → PASS. También pasan typecheck y lint.
- [ ] **Step 5: Commit** `feat: add vaccine client helpers`.

### Task 8: Frontend: formulario de vacuna

**Files:**
- Create: `src/components/vaccine-form.tsx` (+ test)
- Modify: `src/app/globals.css`

**Interfaces:**
- Produces: `VaccineForm({ petId, species, vaccine?, onSaved, onCancel })`.

- [ ] **Step 1: Write the failing tests:**
  - elegir "Antirrábica" deja la periodicidad en "Anual" y calcula la próxima dosis;
  - "Otra" muestra el campo de texto;
  - "Cambiar fecha" fija la fecha manual y "Usar fecha calculada" la quita;
  - los 422 se muestran junto a cada campo;
  - un certificado de 6 MB muestra el error y no hace POST (Review Focus 5);
  - al guardar: primero POST y después la subida de los archivos;
  - si la subida falla, aparece el aviso de la especificación y se llama a `onSaved` igual;
  - al editar se envía la `version`.
- [ ] **Step 2:** Run → FAIL.
- [ ] **Step 3: Implement.** La foto se prepara con `preparePetPhoto`, que ya existe.
- [ ] **Step 4:** Run → PASS. También pasan typecheck y lint.
- [ ] **Step 5: Commit** `feat: add vaccine form`.

### Task 9: Frontend: sección "Vacunas" en la ficha

**Files:**
- Create: `src/components/pet-vaccines.tsx` (+ test)
- Modify: `src/app/dashboard/pets/[id]/page.tsx`, `src/app/globals.css`

**Interfaces:**
- Produces: `PetVaccines({ petId, species })`, con `id="vacunas"`. Al cargar con `#vacunas` en la URL se desplaza hasta la sección.

- [ ] **Step 1: Write the failing tests:**
  - el texto de la lista vacía;
  - agrupada por vacuna, con la dosis más reciente y su insignia;
  - historial plegado ("Ver dosis anteriores (N)");
  - eliminar con confirmación en línea, y "Cancelar";
  - "Agregar al calendario" solo con próxima fecha, con `href` igual a `vaccineCalendarUrl`;
  - "Ver foto" y "Ver certificado" solo cuando existen;
  - "Registrar vacuna" abre el formulario y al guardar recarga.
- [ ] **Step 2:** Run → FAIL.
- [ ] **Step 3: Implement.**
- [ ] **Step 4:** Run → PASS. También pasan typecheck y lint, y el test de la página de la mascota sigue pasando.
- [ ] **Step 5: Commit** `feat: add vaccines section to the pet page`.

### Task 10: Verificación final

- [ ] **Step 1:** Backend:
  - `go build` y `go vet`;
  - todas las suites unitarias;
  - integración de `vaccinestore`, `notifystore`, `tagstore`, `petstore` e `internal/test`;
  - migraciones up, down y up hasta la 22.

  Todo debe quedar en verde.
- [ ] **Step 2:** Frontend: typecheck, lint y el runner local en todos los archivos nuevos o tocados. Pide al dueño que corra `npm test`.
- [ ] **Step 3:** Prueba manual guiada para el dueño, con el correo en modo Log:
  - registrar una dosis antigua con próxima fecha en 2 días; quedan `due_soon` cancelado y `due_today` y `overdue` pendientes;
  - forzar un recordatorio vencido (fecha de próxima dosis = hoy y esperar el ciclo, o ajustar `fire_at` en la base): aparece en la campana y en el log de correo;
  - "Agregar al calendario" en el celular.
- [ ] **Step 4:** `superpowers:requesting-code-review` sobre la rama completa de ambos repos.
