# Sección de desparasitantes Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** El dueño y el veterinario con acceso registran desparasitaciones (producto, fecha, periodicidad, foto opcional) y el dueño recibe recordatorios por correo, campana y `.ics`, reutilizando la maquinaria de vacunas con un `kind`.

**Architecture:** `pet_vaccines` (y sus archivos, recordatorios y `notifications.vaccine_id`) ganan `kind` (`vaccine`|`deworming`). `VaccineService`, `Store` y `VaccinePort` reciben el tipo; `ForKind` produce una vista del servicio para desparasitantes. Los controladores de vacunas se parametrizan por tipo y se registran dos veces. El frontend parametriza los componentes de vacunas por tipo.

**Tech Stack:** Go (Gin, pgx, golang-migrate, swag), PostgreSQL, Next.js 15/React 19, Vitest.

**Spec:** `docs/superpowers/specs/2026-12-09-desparasitantes-design.md` (backend repo). Base: `2026-10-26-seccion-vacunas-design.md`, `2026-12-08-perfiles-design.md`.

## Global Constraints

- Todo lo no cambiado por la spec funciona exactamente como vacunas; la suite actual de vacunas pasa sin modificar sus expectativas.
- Migración `000027_deworming` (up y down, reversible, sin perder datos de vacunas).
- Series por (mascota, `kind`, `series_key`); límite 200 registros por mascota y por tipo (409 "The pet already has 200 deworming records").
- Desparasitantes: `period_kind` ∈ {`weeks`,`months`,`yearly`} (semanas 1–52, meses 1–36); `single` → 422. Solo foto (JPEG/PNG ≤ 1 MiB, sin EXIF); rutas de certificado inexistentes (404).
- Recordatorios a las 09:00 `America/Santiago`; ciclo ≤ 4 semanas (semanas N ≤ 4, o meses = 1) no crea `due_soon`; 5 semanas y 2 meses sí. Solo para `deworming`; vacunas sin cambio.
- Avisos: `deworming_due_soon`, `deworming_due`, `deworming_overdue`; payload `{petName, productName, dueOn, appliedOn, place?, vetName?}`; enlace `{PUBLIC_BASE_URL}/dashboard/pets/{petId}#desparasitantes`. Asuntos: "{nombre}: en 7 días le toca desparasitar ({producto})", "{nombre}: hoy le toca desparasitar ({producto})", "{nombre}: la desparasitación ({producto}) está pendiente".
- `.ics`: título "Desparasitar a {mascota}: {producto}", `UID` estable distinto del de vacunas.
- Permisos en `internal/core/access/policy.go`: capacidades nuevas `ViewDewormings`, `RegisterSignedDeworming` (y edición de dosis propias/firmadas por tipo) con las mismas asignaciones que sus equivalentes de vacunas; paseador ninguna. DTO de veterinario con lista blanca (sin dirección, comuna ni teléfonos).
- No aparece en la ficha pública ni para el paseador. Sin dependencias nuevas.
- Lista sugerida (perro y gato; `other` solo "Otro"): "Antiparasitario interno (comprimido o jarabe)" 3 meses; "Antiparasitario externo (pipeta o comprimido)" 1 mes; "Collar antipulgas y garrapatas" 6 meses; "Interno y externo combinado" 1 mes. Sin marcas.
- Textos de UI en español. Commits con el correo del usuario y los trailers de `env.md`. Sin push.

## Review Focus

- Un registro `deworming` y otro `vaccine` con el mismo nombre no comparten serie: crear uno nunca cancela los recordatorios del otro (probar en el almacén con PostgreSQL).
- El id de una dosis de un tipo usado en las rutas del otro tipo (p. ej. `/vaccines/{id}` con un id de desparasitante) responde 404, también en las rutas del veterinario.
- Registro del veterinario sin acceso activo, o no verificado, sobre desparasitantes: 404/denegado igual que en vacunas; la dosis firmada queda bloqueada para el dueño (409).
- Migración sobre una base con vacunas, recordatorios y avisos existentes: todo queda `vaccine` y sigue funcionando; el down restaura el esquema anterior.
- Ciclos en el borde: 4 semanas y 1 mes → 2 recordatorios; 5 semanas y 2 meses → 3; fin de mes y bisiestos en el cálculo de próxima fecha.

---

### Task D1: Dominio y migración 000027

**Files:**
- Create: `internal/resources/sql/migrations/000027_deworming.up.sql`, `000027_deworming.down.sql`
- Modify: `internal/core/domain/vaccine.go`, `internal/core/domain/notification.go`, `internal/core/access/policy.go`
- Test: `internal/core/domain/vaccine_test.go` (o el archivo de pruebas de dominio existente), `internal/core/access/policy_test.go`

**Interfaces:**
- Produces:
  - `type DoseKind string` con `DoseVaccine DoseKind = "vaccine"` y `DoseDeworming DoseKind = "deworming"`.
  - `Vaccine.Kind DoseKind` (cero = `DoseVaccine` donde se lea).
  - `const MaxDosesPerPetKind = 200` (se mantiene `MaxVaccinesPerPet` como alias) y `var ErrDewormingLimitReached`; el almacén devuelve `ErrVaccineLimitReached` o `ErrDewormingLimitReached` según el tipo.
  - `func ValidateDoseInput(kind DoseKind, in VaccineInput, today time.Time) error` (envuelve `ValidateVaccineInput`; para `deworming` rechaza `PeriodSingle` con error de campo `periodKind`).
  - `func ReminderTimesFor(v Vaccine, loc *time.Location) map[ReminderKind]time.Time` (vacunas: igual que `ReminderTimes`; desparasitantes: sin `ReminderDueSoon` cuando el ciclo es ≤ 4 semanas).
  - `func DoseStatusOf(v Vaccine, latestInSeries bool, today time.Time) VaccineStatus` o reutilizar `VaccineStatusOf` (desparasitantes nunca devuelven `single`).
  - Notificaciones: `NotificationKind` nuevos `deworming_due_soon`, `deworming_due`, `deworming_overdue`.
  - Policy: capacidades `ViewDewormings`, `RegisterSignedDeworming`, y las de edición equivalentes; banderas de vista con lista blanca `Dewormings bool` junto a `Vaccines bool`.

- [ ] **Step 1: Pruebas de dominio (fallan).** Casos: `ValidateDoseInput(DoseDeworming, periodKind single)` → error en `periodKind`; mismos 7 casos de validación válidos para ambos tipos; `ReminderTimesFor` con desparasitante de 4 semanas y de 1 mes → solo `due_today` y `overdue`; 5 semanas y 2 meses y anual → los tres; vacuna de 1 mes → los tres (sin cambio); horas 09:00 en el cambio de horario de Chile. Policy: tabla de capacidades para dueño/veterinario/paseador igual a la de vacunas.
- [ ] **Step 2: Migración 000027.** `up`: `pet_vaccines.kind varchar(12) NOT NULL DEFAULT 'vaccine' CHECK (kind IN ('vaccine','deworming'))`; `CHECK (kind <> 'deworming' OR period_kind <> 'single')`; reemplazar el índice de serie por `(pet_id, kind, series_key, applied_on DESC, id DESC)`; extender el CHECK de `notifications.kind`/`vaccine_id` a los tres tipos nuevos. `down`: invertir (borrando antes avisos, recordatorios y filas `deworming`). Verificar con el script de migración local que up/down/up funciona sobre datos existentes.
- [ ] **Step 3: Implementar** los tipos, validación, `ReminderTimesFor` y capacidades de la lista de Interfaces. La regla "≤ 4 semanas" vive solo en `ReminderTimesFor`.
- [ ] **Step 4: Ejecutar** `go test ./internal/core/... -count=1` con PostgreSQL migrado; todas las pruebas de vacunas existentes siguen verdes.
- [ ] **Step 5: Commit** `feat(deworming): kind, validation, reminder rules and permissions`.

### Task D2: Almacén, servicio y recordatorios por tipo

**Files:**
- Modify: `internal/core/ports/vaccine.go`, `internal/core/services/vaccine_service.go`, `internal/core/services/vaccine_vet_service.go`, `internal/core/vaccine_usecase.go` (solo si hace falta), `internal/infra/secondary/repositories/postgres/vaccinestore/{store,reminders,claim,files}.go`, `internal/infra/secondary/repositories/postgres/notifystore/` (insert del aviso con el nuevo tipo y payload)
- Test: `vaccinestore/*_test.go`, `internal/core/services/vaccine_service_test.go`, `vaccine_vet_service_test.go`

**Interfaces:**
- Consumes: Task D1 (`DoseKind`, `ValidateDoseInput`, `ReminderTimesFor`, capacidades, errores de límite).
- Produces:
  - `VaccinePort`: `List(ctx, ownerID, petID string, kind domain.DoseKind)`, y `kind domain.DoseKind` justo después de `petID` en `Get`, `Delete`, `PutFile`, `GetFile`, `DeleteFile`; `Create`/`Update` leen `v.Kind`. Toda consulta filtra por `kind`; un id de otro tipo es `domain.ErrNotFound`.
  - `func (s *VaccineService) ForKind(kind domain.DoseKind) *VaccineService` (copia superficial con el tipo fijado; por defecto `DoseVaccine`). Con `DoseDeworming`: `PutCertificate`/certificado → `domain.ErrNotFound`; `Create`/`Update` rechazan `single`; `build` fija `Kind`; `Calendar` usa título y `UID` propios (ver Global Constraints). Los métodos `*AsVet` respetan el tipo y las capacidades `*Deworming*`.
  - `recomputeSeries(ctx, tx, petID, kind, seriesKey, loc, now)` y la serie por `(pet_id, kind, series_key)`; `FireDue` crea avisos `deworming_*` para dosis `deworming` con el payload `productName`.
  - El límite de 200 se cuenta por mascota y tipo.

- [ ] **Step 1: Pruebas de almacén (PostgreSQL, fallan).** Mismo nombre en `vaccine` y `deworming`: dos series independientes (crear una no cancela la otra); `List(..., DoseDeworming)` no devuelve vacunas y viceversa; `Get` con id de otro tipo → `ErrNotFound`; límite 200 por tipo con el error correcto; recordatorio de ciclo de 1 mes sin `due_soon`; `FireDue` genera `deworming_due_today` etc. con payload `productName`; los casos de series, bloqueo y firma de vacunas siguen pasando.
- [ ] **Step 2: Pruebas de servicio (fallan).** `ForKind(DoseDeworming)`: crear con `single` → 422 por campo `periodKind`; certificado → `ErrNotFound`; foto OK; veterinario con acceso activo crea dosis firmada que el dueño no puede editar ni borrar (`ErrVaccineLocked`); veterinario sin acceso/no verificado denegado; mascota ajena 404; `Calendar` con título y `UID` de desparasitante.
- [ ] **Step 3: Implementar** el paso del tipo por puerto, almacén, servicio y vet service con las firmas de Interfaces. `FireDue` obtiene el tipo de aviso de `(kind, reminderKind)` (`noticeKind(kind, rk)`).
- [ ] **Step 4: Ejecutar** `go test -p 1 -count=1 ./internal/core/... ./internal/infra/secondary/...` (tras `migrate.sh`); suite de vacunas intacta.
- [ ] **Step 5: Commit** `feat(deworming): kind-aware store, service and reminder firing`.

### Task D3: API HTTP, avisos por correo y documentación

**Files:**
- Modify: `internal/infra/primary/controller/vaccine_controller.go`, `shared_vaccine_controller.go`, `shared_controller.go`, `dto/outputs/{vaccines,shared}/…`, `internal/infra/primary/httpapi/problem.go` (mensaje del límite), `internal/core/services/notification_email.go`, `internal/infra/bootstrap/{application,http}.go`, `docs/{CHANGELOG.md,ARCHITECTURE.md}`, swagger (`swag`) y `docs/openapi_contract_test.go` si lista rutas
- Test: `vaccine_http_test.go` (parametrizado), pruebas de notificación/correo

**Interfaces:**
- Consumes: Task D2 (`VaccineService.ForKind`, puerto con tipo).
- Produces: `controller.NewVaccineControllerFor(kind domain.DoseKind, authz, uc core.VaccineUseCase, r)`; con `DoseDeworming` registra `/v1/pets/{id}/dewormings`, `/{did}`, `/{did}/photo` (PUT/GET/DELETE) y `/{did}/calendar.ics`, sin rutas de certificado. `SharedController.WithDewormings(uc core.VetVaccineUseCase)` registra las rutas del veterinario equivalentes (mismo prefijo de pacientes que vacunas, segmento `dewormings`). `NewVaccineController` sigue existiendo para vacunas. El bootstrap crea `vaccineUseCase.ForKind(domain.DoseDeworming)` y lo conecta en ambos controladores.

- [ ] **Step 1: Pruebas HTTP (fallan).** Para el dueño: CRUD de `/dewormings` con `periodKind` válidos, `single` → 422, límite → 409 con mensaje de desparasitantes, foto (413 sobre 1 MiB, EXIF eliminado), `/dewormings/{id}/certificate` → 404, `.ics` con CRLF/escapes/`UID` distinto, `GET /vaccines` no incluye desparasitantes y `/vaccines/{id}` con id de desparasitante → 404. Veterinario: lista/crea/edita/borra con DTO de lista blanca, dosis firmada bloqueada para el dueño, sin acceso → 404. Correo y campana: asuntos y enlace `#desparasitantes` de los tres avisos.
- [ ] **Step 2: Implementar** controladores parametrizados por tipo y su registro; correo (`notification_email.go`) con los tres asuntos y botón "Ver desparasitantes"; límite de cuerpo del certificado solo en vacunas.
- [ ] **Step 3: Docs.** Regenerar swagger con `swag`; entradas en CHANGELOG (incluye "avisos: ciclos ≤ 4 semanas omiten el aviso de 7 días", "backend antes que frontend") y nota en ARCHITECTURE sobre `kind` y los nombres históricos de las tablas.
- [ ] **Step 4: Ejecutar** `go build ./... && go vet ./...` y `go test -p 1 -count=1 ./...` (con `migrate.sh`; fijar temporalmente x/net v0.58.0 si no hay red y restaurar `go.mod`/`go.sum` antes del commit).
- [ ] **Step 5: Commit** `feat(deworming): HTTP routes, emails and docs`.

### Task F1: Frontend

**Files:**
- Modify: `src/lib/vaccines.ts` (o nuevo `src/lib/doses.ts` que lo parametriza), `src/lib/notifications.ts`, `src/lib/types.ts`, `src/components/{vaccine-form,pet-vaccines,patient-vaccines}.tsx`, `src/app/dashboard/pets/[id]/page.tsx`, `src/app/dashboard/pacientes/[id]/page.tsx`
- Create: `src/components/pet-dewormings.tsx`, `src/components/patient-dewormings.tsx` (o los mismos componentes con prop `kind`)
- Test: `src/lib/vaccines.test.ts`, `src/lib/notifications.test.ts`, pruebas de componentes existentes y nuevas

**Interfaces:**
- Consumes: API de Task D3 (`/v1/pets/{id}/dewormings…`; vista del veterinario con la misma forma que la de vacunas).
- Produces: `type DoseKind = "vaccine" | "deworming"`; API de lib con parámetro `kind` (p. ej. `listDoses(kind, petId)`, `createDose`, `updateDose`, `deleteDose`, `uploadDoseFile`, `doseFileUrl`, `doseCalendarUrl`) con los nombres actuales de vacunas conservados como envoltorios; `DEWORMER_CATALOG` según la lista sugerida; `NotificationKind` y textos nuevos (`deworming_*` con `productName`).

- [ ] **Step 1: Pruebas (fallan).** `notificationText` para los tres avisos y navegación a `#desparasitantes`; catálogo por especie (`other` solo "Otro"); cálculo de próxima fecha idéntico al backend; formulario de desparasitante sin "Dosis única" ni certificado, elegir producto propone periodicidad, fecha manual y vuelta a la calculada, validación y subida de foto; lista con insignias ("Al día", "Vence en N días"/"hoy", "Vencida hace N días"), historial plegado, eliminar con confirmación, vacío con el texto de la spec; sección `#desparasitantes` en la ficha del dueño y en la del veterinario (firma puesta por el sistema, sin editar dosis ajenas ni firmadas por otro); las pruebas de vacunas existentes siguen sin cambios.
- [ ] **Step 2: Implementar** la parametrización por tipo (textos, catálogo, periodicidades, certificado) y las dos secciones; vacunas debe verse igual.
- [ ] **Step 3: Ejecutar** cada archivo de prueba tocado y los de vacunas por separado (`bash .claude-tmp/test.sh <archivo>`), más `tsc`/lint como el proyecto.
- [ ] **Step 4: Commit** `feat(deworming): frontend section, form, avisos and vet view`.
