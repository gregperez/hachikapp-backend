# Historial médico Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Cada mascota tiene un historial médico (consultas con adjuntos + vacunas y desparasitantes en una línea de tiempo) que ven el dueño y los veterinarios con acceso activo, y que ambos pueden alimentar (las del veterinario firmadas y bloqueadas para el dueño).

**Architecture:** Tablas nuevas `pet_consultations` y `pet_consultation_files` con su propio puerto, almacén (`consultationstore`) y servicio; un puerto de historial que mezcla en SQL consultas con `pet_vaccines` (ambos `kind`) en una lista paginada por cursor. Firma, bloqueo y acceso del veterinario siguen el patrón de vacunas (`access.Can`, `VaccineSignature`). El frontend agrega una sección `#historial`.

**Tech Stack:** Go (Gin, pgx, golang-migrate, swag), PostgreSQL, Next.js 15/React 19, Vitest.

**Spec:** `docs/superpowers/specs/2026-12-09-historial-medico-design.md` (backend repo). Base: vacunas, perfiles y desparasitantes (misma carpeta).

## Global Constraints

- Migración `000028_pet_consultations` (up y down reversibles). Las vacunas y desparasitantes no cambian de comportamiento; sus pruebas pasan sin modificar expectativas.
- Consulta: `kind` ∈ {`control`,`illness`,`emergency`,`surgery`,`exams`,`dental`,`grooming`} (no existen `vaccine` ni `deworming` como tipo de consulta); `occurredOn` obligatoria, válida y no futura (hora de `America/Santiago`); `occurredTime` `HH:MM` opcional (si `occurredOn` es hoy, no posterior a la hora actual de Santiago); `doctorName` ≤ 80, `place` ≤ 120, `weightKg` 0,01–150 (2 decimales), `temperatureC` 30,0–45,0 (1 decimal), `observations` ≤ 2000, `diagnosis` ≤ 1000, `medicalOrder` ≤ 2000 (sin caracteres de control salvo salto de línea). Solo fecha y tipo son obligatorios.
- Límites: 500 consultas por mascota (409 "The pet already has 500 consultations"); 10 adjuntos por consulta (409); adjuntos: JPEG/PNG ≤ 1 MiB reprocesados sin EXIF con `SanitizePetPhoto`, o PDF ≤ 5 MiB (`%PDF-`), tipo detectado por contenido; no válido → 422, tamaño → 413; nombre de archivo saneado (base, ≤ 120). Descarga con `Content-Disposition: attachment`, `X-Content-Type-Options: nosniff`, `Cache-Control: private, no-store`.
- Firma y bloqueo como en vacunas: consulta firmada por veterinario = solo lectura para el dueño (409 al editar/borrar) **salvo** que el veterinario firmante ya no tenga acceso activo y verificado: entonces el dueño puede eliminarla (no editarla). El veterinario solo edita/borra las que firmó, mientras tenga acceso activo y verificado; nunca modifica las del dueño; el límite de 500 cuenta todas.
- Acceso: los veterinarios con acceso activo (incluidos los anteriores a esta función) ven el historial completo sin permiso aparte. Paseador, público y extraños: nada; mascota ajena → 404.
- Línea de tiempo: orden `fecha DESC, hora DESC (sin hora al final del día), fuente, id DESC`; fuentes `consultation` | `vaccine` | `deworming`; las dosis `superseded` también aparecen; paginación por cursor (`limit` 1–50, defecto 20) sin duplicados ni saltos.
- Permisos solo en `internal/core/access/policy.go`: capacidades `ViewHistory`, `RegisterSignedConsultation`, `EditOwnUnsignedConsultations`, `EditSignedConsultations` con las mismas asignaciones que las de vacunas; DTO de veterinario con lista blanca (sin dirección, comuna ni teléfonos).
- El peso de una consulta no modifica el de la ficha. Sin avisos al dueño, sin cambios en la ficha pública ni en avisos/campana. Sin dependencias nuevas. Textos de UI en español.
- Textos de acceso: "Quién tiene acceso" y el mensaje de la solicitud de acceso del veterinario dicen que el acceso incluye vacunas, desparasitantes e historial médico.
- Commits con el correo del usuario y los trailers verbatim de `env.md`. Sin push.

## Review Focus

- Un veterinario con acceso `pending`, `rejected`, `revoked` o sin verificación (y un paseador) no obtiene ni el historial ni las consultas ni los adjuntos; un id de consulta/adjunto de otra mascota o de otro dueño responde 404 en todas las rutas (incluido `attachments/{aid}` con una consulta que no es la suya).
- Paginación del historial con empates de fecha y hora, entradas sin hora y mezcla de las tres fuentes: recorrer todas las páginas devuelve cada entrada exactamente una vez y en orden, también si entre páginas se crea una consulta.
- Bloqueo/firma: el dueño no edita ni borra una consulta firmada con el veterinario activo (409), sí puede eliminarla (no editarla) cuando ese veterinario perdió el acceso; el veterinario no toca consultas del dueño ni de otro veterinario; adjuntos siguen la misma regla.
- Migración 000028 up/down/up con datos de vacunas, desparasitantes y avisos existentes sin pérdidas, con prueba commiteada que crea su propia base.
- Adjuntos: EXIF/GPS eliminado de imágenes, contenido que no coincide con el tipo declarado rechazado, 11.º adjunto → 409, 501.ª consulta → 409, y borrar una consulta o la mascota borra sus adjuntos.

---

### Task H1: Dominio, migración 000028 y permisos

**Files:**
- Create: `internal/resources/sql/migrations/000028_pet_consultations.up.sql`, `000028_pet_consultations.down.sql`, `internal/core/domain/consultation.go`, `internal/core/domain/history.go`
- Modify: `internal/core/access/policy.go`
- Test: `internal/core/domain/consultation_test.go`, `internal/core/domain/history_test.go`, `internal/core/access/policy_test.go`, `internal/test/consultation_migration_test.go` (crea su propia base como `deworming_migration_test.go`)

**Interfaces:**
- Produces:
  - `type ConsultationKind string` con `ConsultationControl`, `ConsultationIllness`, `ConsultationEmergency`, `ConsultationSurgery`, `ConsultationExams`, `ConsultationDental`, `ConsultationGrooming`.
  - `type ConsultationInput struct { Kind ConsultationKind; OccurredOn string; OccurredTime string; DoctorName, Place string; WeightKg *float64; TemperatureC *float64; Observations, Diagnosis, MedicalOrder string; Version int64 }`.
  - `type Consultation struct { ID, PetID, OwnerID string; Kind ConsultationKind; OccurredOn time.Time; OccurredTime *string; DoctorName, Place string; WeightKg, TemperatureC *float64; Observations, Diagnosis, MedicalOrder string; AttachmentCount int; RecordedBy, RecordedByLabel string; Version int64; CreatedAt, UpdatedAt time.Time }` con `Signed() bool`.
  - `type ConsultationAttachment struct { ID, ConsultationID, ContentType, Filename string; Data []byte; CreatedAt time.Time }`; límites como constantes (`MaxConsultationsPerPet = 500`, `MaxAttachmentsPerConsultation = 10`, `MaxConsultationImageBytes = 1 << 20`, `MaxConsultationPDFBytes = 5 << 20`); errores `ErrConsultationLimitReached`, `ErrAttachmentLimitReached`, `ErrConsultationLocked`.
  - `func NormalizeConsultationInput(in ConsultationInput) ConsultationInput`, `func ValidateConsultationInput(in ConsultationInput, now time.Time, loc *time.Location) error` (errores por campo como `ValidateVaccineInput`).
  - `type HistorySource string` (`HistoryConsultation`, `HistoryVaccine`, `HistoryDeworming`); `type HistoryEntry struct { Source HistorySource; ID string; OccurredOn time.Time; OccurredTime *string; Consultation *Consultation; Dose *VaccineView }`; `type HistoryCursor struct{...}` con `func EncodeHistoryCursor(HistoryCursor) string` y `func DecodeHistoryCursor(string) (HistoryCursor, error)`; `func CompareHistory(a, b HistoryEntry) int` (el orden de Global Constraints).
  - Policy: `ViewHistory`, `RegisterSignedConsultation`, `EditOwnUnsignedConsultations`, `EditSignedConsultations`, bandera de vista `History bool` en la lista blanca.

- [ ] **Step 1: Pruebas (fallan).** Validación de cada campo y rango (peso 0,01/150/150,01, temperatura 30/45/45,1), fecha futura, hoy con hora futura, tipo `vaccine` rechazado, solo fecha+tipo válido; `CompareHistory` con empates, entradas sin hora (al final del día), tres fuentes y `superseded`; cursor ida y vuelta y cursor corrupto → error; tabla de capacidades por rol idéntica a vacunas, paseador sin ninguna.
- [ ] **Step 2: Migración 000028.** `pet_consultations` y `pet_consultation_files` como en la spec §3 (CHECKs de rango, `kind`, índice de orden, cascadas, trigger de timestamps); `down` borra las tablas. Prueba que crea su propia base: migra a 27, siembra vacunas/desparasitantes/avisos, up, inserta consulta y adjunto, verifica CHECKs, down (datos previos idénticos), up de nuevo.
- [ ] **Step 3: Implementar** tipos, validación, orden/cursor y capacidades.
- [ ] **Step 4: Ejecutar** `go test ./internal/core/... -count=1` tras `migrate.sh` y la prueba de migración; las de vacunas y desparasitantes siguen verdes.
- [ ] **Step 5: Commit** `feat(history): consultation domain, timeline ordering and permissions`.

### Task H2: Almacén y servicios (consultas, adjuntos, historial)

**Files:**
- Create: `internal/core/ports/consultation.go`, `internal/core/services/consultation_service.go`, `internal/core/services/consultation_vet_service.go`, `internal/core/services/history_service.go`, `internal/core/consultation_usecase.go`, `internal/infra/secondary/repositories/postgres/consultationstore/{store.go,files.go,history.go}`
- Test: `consultationstore/*_test.go`, `internal/core/services/consultation_service_test.go`, `consultation_vet_service_test.go`, `history_service_test.go`

**Interfaces:**
- Consumes: Task H1.
- Produces:
  - `ports.ConsultationPort` con `List(ctx, ownerID, petID string) ([]domain.Consultation, error)`, `Get(ctx, ownerID, petID, id string)`, `Create(ctx, c domain.Consultation) (domain.Consultation, error)` (aplica 500), `Update(ctx, c domain.Consultation, expectedVersion int64)`, `Delete(ctx, ownerID, petID, id string)`, `PutAttachment(ctx, ownerID, petID, id string, a domain.ConsultationAttachment) (domain.ConsultationAttachment, error)` (aplica 10 y actualiza `attachment_count`), `GetAttachment(ctx, ownerID, petID, id, aid string)`, `DeleteAttachment(ctx, ownerID, petID, id, aid string)`; todas acotadas por dueño y mascota (ajeno o de otra mascota → `domain.ErrNotFound`).
  - `ports.HistoryPort.Page(ctx, ownerID, petID string, cursor *domain.HistoryCursor, limit int) ([]domain.HistoryEntry, *domain.HistoryCursor, error)` implementado con un `UNION ALL` de `pet_consultations` y `pet_vaccines` (incluyendo `kind`) ordenado como `CompareHistory`, con cursor por clave compuesta (sin `OFFSET`).
  - `services.ConsultationService` (`List/Get/Create/Update/Delete/PutAttachment/GetAttachment/DeleteAttachment` del dueño, con la regla de bloqueo/eliminación tras pérdida de acceso) y sus variantes `*AsVet(ctx, vetID, petID, …)` con las capacidades del policy; `services.HistoryService` con `Page` (dueño) y `PageAsVet`. Las firmas de veterinario salen de `domain.VaccineSignature(profile)`; doctor y lugar de una entrada firmada los pone el sistema.

- [ ] **Step 1: Pruebas de almacén (PostgreSQL, fallan).** CRUD con `version` (409 obsoleto), límite 500 y 10, cascada al borrar consulta y mascota, adjunto de otra consulta/mascota/dueño → NotFound, orden y paginación del historial: empates, sin hora, tres fuentes, `superseded`, recorrer páginas = cada entrada una vez, nueva consulta entre páginas no duplica ni rompe el cursor.
- [ ] **Step 2: Pruebas de servicio (fallan).** Validación 422 por campo, hoy con hora futura, adjuntos (EXIF eliminado, PDF por `%PDF-`, contenido no coincide, 1 MiB/5 MiB, 11.º), dueño vs firmada con vet activo (409) y vet sin acceso (puede eliminar, no editar), veterinario: acceso activo y verificado, `pending`/`rejected`/`revoked`/no verificado denegados, no toca consultas ajenas, paseador y extraño denegados, mascota ajena 404.
- [ ] **Step 3: Implementar** puertos, almacén (transacciones que bloquean la mascota para los límites, igual que `vaccinestore`), servicios y casos de uso.
- [ ] **Step 4: Ejecutar** `go test -p 1 -count=1 ./internal/core/... ./internal/infra/secondary/...` tras `migrate.sh`; vacunas y desparasitantes intactas.
- [ ] **Step 5: Commit** `feat(history): consultation store, services and timeline`.

### Task H3: API HTTP, textos de acceso y documentación

**Files:**
- Create: `internal/infra/primary/controller/consultation_controller.go`, `shared_consultation_controller.go`, `history_controller.go`, DTOs en `dto/{inputs,outputs}/{consultations,history,shared}/`
- Modify: `internal/infra/bootstrap/{application,http}.go`, `internal/infra/primary/httpapi/{problem,bodylimit}.go`, textos del correo/solicitud de acceso en `internal/core/services/notification_email.go` y donde se redacte la solicitud, `docs/{CHANGELOG.md,ARCHITECTURE.md}`, swagger y `docs/openapi_contract_test.go`
- Test: `consultation_http_test.go`, `shared_consultation_http_test.go`, `history_http_test.go`, pruebas de límite de cuerpo y de texto

**Interfaces:**
- Consumes: Task H2.
- Produces: rutas del dueño `GET /v1/pets/{id}/history`, `GET/POST /v1/pets/{id}/consultations`, `GET/PUT/DELETE /v1/pets/{id}/consultations/{cid}`, `POST /v1/pets/{id}/consultations/{cid}/attachments` (multipart `file`, 201), `GET/DELETE /v1/pets/{id}/consultations/{cid}/attachments/{aid}`; rutas del veterinario bajo `/v1/shared/pets/{id}/…` con los mismos segmentos y DTO de lista blanca (entradas de vacuna/desparasitante con los mismos campos que ya ve en esas secciones); el límite de cuerpo de 5 MiB solo en `…/attachments`. La respuesta de una consulta al dueño incluye `locked bool` (firmada con el veterinario activo) y `deletable bool` (el dueño puede eliminarla: propia sin firma, o firmada cuyo firmante ya no tiene acceso); al veterinario, `signedByMe bool`.

- [ ] **Step 1: Pruebas HTTP (fallan).** Estados y mensajes de cada error (422 por campo, 409 versión/límites/bloqueo, 413, 404 por mascota/consulta/adjunto ajenos), descarga con cabeceras, historial con `cursor`/`limit` inválidos → 422, DTO de veterinario sin campos prohibidos, límite de cuerpo solo en adjuntos, textos de acceso con "vacunas, desparasitantes e historial médico", contrato OpenAPI.
- [ ] **Step 2: Implementar** controladores y cableado (`WithVetAccess` antes de crear los casos de uso, con prueba de cableado como en `dose_wiring_test.go`).
- [ ] **Step 3: Docs.** swagger regenerado, CHANGELOG ("backend antes que frontend"; "los veterinarios con acceso ven el historial"), ARCHITECTURE.
- [ ] **Step 4: Ejecutar** `go build ./... && go vet ./...` y `go test -p 1 -count=1 ./...` (pin temporal de x/net v0.58.0, restaurar `go.mod`/`go.sum` antes del commit).
- [ ] **Step 5: Commit** `feat(history): HTTP routes, access wording and docs`.

### Task F1: Frontend

**Files:**
- Create: `src/lib/history.ts`, `src/components/{pet-history,patient-history,consultation-form}.tsx`
- Modify: `src/lib/{api,session-proxy,access,types}.ts` (rutas de consultas y subidas de adjuntos), `src/components/pet-access.tsx`, `src/app/dashboard/pets/[id]/page.tsx`, `src/app/dashboard/pacientes/[id]/page.tsx`, textos de la solicitud de acceso del veterinario (`request-access-button.tsx`/página pública si los menciona)
- Test: pruebas junto a cada archivo nuevo o tocado

**Interfaces:**
- Consumes: API de Task H3 (`/v1/pets/{id}/history`, `/consultations…`; vista del veterinario bajo `/v1/shared/pets/{id}/…`).
- Produces: tipos `HistoryEntry`/`Consultation`, funciones `listHistory(petId, cursor?)`, `createConsultation`, `updateConsultation`, `deleteConsultation`, `uploadAttachment`, `attachmentUrl` (y variantes de veterinario); sección `id="historial"`.

- [ ] **Step 1: Pruebas (fallan).** Línea de tiempo con las tres fuentes (enlace "Ver en Vacunas"/"Ver en Desparasitantes" a `#vacunas`/`#desparasitantes`), orden y "Ver más" (paginación), estado vacío "Aún no hay consultas registradas. Agrega la primera o sube los papeles antiguos.", detalle desplegable con adjuntos; formulario (solo fecha y tipo obligatorios, hora opcional, rangos de peso y temperatura, ayuda "Si no quieres llenar todo, sube fotos de la ficha o los exámenes.", subida de varios adjuntos después de guardar, falla de un archivo deja la consulta guardada con el motivo, imágenes reducidas antes de subir); firmadas de solo lectura para el dueño con insignia "Registrada por …" y Eliminar disponible solo si el backend marca que el firmante perdió el acceso; vista del veterinario: Editar/Eliminar solo en las suyas; texto de "Quién tiene acceso" y de la solicitud de acceso con "vacunas, desparasitantes e historial médico"; rutas de subida de adjuntos en el proxy; vacunas y desparasitantes sin cambios.
- [ ] **Step 2: Implementar** lib, componentes y páginas; ids de formulario con prefijo propio.
- [ ] **Step 3: Ejecutar** cada archivo de prueba tocado por separado (`bash .claude-tmp/test.sh <archivo>`) y los de vacunas/desparasitantes.
- [ ] **Step 4: Commit** `feat(history): frontend timeline, consultation form and vet view`.
