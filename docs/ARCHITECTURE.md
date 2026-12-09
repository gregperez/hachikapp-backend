# Arquitectura de base-golang

`base-golang` es una API HTTP de autenticación, usuarios y roles construida con
arquitectura hexagonal. El núcleo depende de contratos; Gin, PostgreSQL,
`authBase/v4` e `initModules/v2` se conectan en los adaptadores y el bootstrap.

## Capas y dependencias

- `cmd/`: entrypoints del servidor y del bootstrap administrativo.
- `internal/core/domain/`: modelo de usuario, errores y reglas puras.
- `internal/core/ports/`: contratos propios de persistencia y auditoría.
- `internal/core/services/`: casos de uso de usuario y bootstrap de
  administrador.
- `internal/infra/primary/`: controllers Gin, DTOs, middleware y traducción del
  contrato HTTP.
- `internal/infra/secondary/repositories/`: implementación de ports,
  PostgreSQL DAOs y `RefreshTokenStore`.
- `internal/infra/bootstrap/`: composition root aislado (`Application`),
  engine HTTP, health probes y adapters `Lifecycle`.
- `internal/resources/sql/migrations/`: evolución incremental del esquema.

La dirección principal es:

```text
HTTP/Gin → controllers → use cases/ports → repositories/DAO → PostgreSQL
```

El dominio no conoce Gin, pgx ni detalles de JWT. Los controllers dependen de
interfaces de casos de uso y traducen errores a `application/problem+json`.

## Arranque y apagado

`cmd/main.go` carga configuración, crea un logger y construye un
`bootstrap.Application` aislado. El `initModules.App` de esa instancia registra
lifecycles en este orden:

1. Base de datos: ping al iniciar, close al detener.
2. Traducciones: carga de locales.
3. Limpieza de sesiones expiradas del plan 013.
4. Limpieza de transacciones/grants OIDC (si el login federado está habilitado).
5. HTTP: listen al iniciar; readiness false y `Shutdown` al detener.

`RunWithSignals` bloquea hasta una señal y detiene en orden inverso
(HTTP → workers → DB) con un contexto de stop independiente del contexto
cancelado. La decisión vigente está en
[ADR 001](adr/001-initmodules-lifecycle.md).

## Autenticación y autorización

`authBase/v4` aporta contratos y servicios; la aplicación aporta los
adaptadores:

- `UserRepository` implementa lectura de identidad y credenciales.
- `refreshstore.Store` persiste hashes, rota atómicamente, revoca por usuario y
  purga expiradas en lotes limitados.
- `ginadapter.Context` adapta Gin al contexto esperado por autorización.
- `AuthenticationService` implementa login, emisión privilegiada, refresh y
  revocación de familia/usuario.
- El login federado OIDC vive en `base-golang`: un adaptador provider-neutral
  verifica Authorization Code + PKCE, resuelve `(issuer, subject)` y llama
  `EstablishSession`. No hay auto-registro ni auto-enlace por email. El
  callback redirige con un grant opaco; los JWT locales salen solo de
  `POST /v1/auth/oidc/google/exchange`.
- `Authorization` aplica `AuthorizeJWT` y `PoliciesGuard`.
- `RoleService` usa el `RolePort` PostgreSQL de la aplicación.
- El signing HMAC sigue siendo el default. Ed25519 se activa solo con
  `JWT_ALG=ed25519` y claves de archivo; `/.well-known/jwks.json` publica
  únicamente claves públicas de access. Los eventos tipados de authBase se
  escriben a slog sin JWT, secretos ni PII cruda.

Rutas públicas:

- `POST /v1/auth/login`
- `POST /v1/auth/refresh-token`
- `POST /v1/auth/logout`
- `GET /v1/auth/oidc/google/login`
- `GET /v1/auth/oidc/google/callback`
- `POST /v1/auth/oidc/google/exchange`
- `GET /health/live`
- `GET /health/ready`
- `GET /.well-known/jwks.json` — solo si hay claves públicas de access
- `GET /v1/public/tags/{code}` y `GET /v1/public/tags/{code}/photo`
- `POST /v1/public/tags/{code}/scans`
- `POST /v1/public/scans/{scanId}/messages` y `.../contact` (cabecera
  `X-Scan-Token`)

Las rutas de usuarios y roles requieren access token; las operaciones
administrativas además requieren permisos por entidad y acción. `base-agent`
puede llamar `GET /v1/roles` con el access token del usuario; Go no confía en
el modelo y vuelve a aplicar `PoliciesGuard`.

## Fichas de mascotas

`/v1/pets` expone las fichas de la cuenta autenticada. No usa `PoliciesGuard`
por entidad: como `/v1/users/me/sessions`, el recurso pertenece al usuario y
`PetService` filtra siempre por `owner_id`; una ficha ajena responde 404.

- `domain/pet.go` normaliza y valida (errores por campo con código estable) y
  define la visibilidad pública por campo con los valores por defecto del
  manual de marca. Dirección exacta, chip, teléfonos y fecha de nacimiento no
  son campos públicos.
- `PetPort` (`petstore.Store`) persiste la ficha con versión optimista.
  El número de chip es único por cuenta (no global) para evitar que alguien
  registre el chip ajeno y para no revelar si un chip existe; los duplicados
  entre cuentas quedarán para un flujo de transferencia.
- Las fotos se re-codifican en el servidor (`domain.SanitizePetPhoto`): se
  aplica la orientación EXIF y se descartan todos los metadatos (GPS incluido).
- `PetPhotoPort` (`petstore.PhotoStore`) guarda los bytes en `pet_photos`; la
  ficha solo conoce `photo_updated_at`, así que la foto puede migrar a S3/GCS
  cambiando el adaptador.

## Vacunas

`/v1/pets/{id}/vaccines` guarda las dosis aplicadas de una mascota. Como las
fichas, el recurso pertenece al dueño: `VaccineService` valida que la mascota
sea de la cuenta (ajena responde 404).

- Una serie agrupa las dosis por `series_key` (nombre en minúsculas). Al
  crear, editar o borrar se recalcula en la misma transacción qué dosis es la
  última de su serie y su próxima fecha (`domain.ComputeNextDue`, o la fecha
  manual). `status` se calcula al leer con la fecha de hoy en
  `America/Santiago`.
- La tabla de recordatorios (`vaccine_reminders`) tiene una fila por tipo
  (`due_soon`, `due_today`, `overdue`) de la última dosis de cada serie; el
  recálculo la mantiene al día y el proceso de avisos solo la consume.
- Foto y certificado se guardan en PostgreSQL junto a la dosis. El certificado
  (hasta 5 MiB) y los adjuntos de consultas son las únicas rutas eximidas del
  límite global de 1 MiB (`httpapi.IsLargeUpload`); sus handlers aplican
  `MaxBytesReader`.

### Desparasitantes (`kind`)

Los desparasitantes reutilizan todo lo de vacunas con un atributo
`kind` (`vaccine` | `deworming`, migración `000027`), en vez de copiar el
módulo:

- **Tablas con nombre histórico.** `pet_vaccines`, `pet_vaccine_files`,
  `vaccine_reminders` y `notifications.vaccine_id` guardan ambos tipos; la
  columna `pet_vaccines.kind` los separa (las filas anteriores quedaron como
  `vaccine`). No se renombran: el nombre "vaccine" en tablas, puertos, DTO y
  en el código `VACCINE_LOCKED` significa "dosis" de cualquier tipo.
- **Toda consulta filtra por `kind`.** `VaccinePort` recibe el tipo después
  del `petID`; una dosis del otro tipo es 404. La serie es
  (mascota, `kind`, `series_key`) y el límite de 200 es por mascota y tipo.
- **Servicio por tipo.** `VaccineService.ForKind(domain.DoseDeworming)` es
  una copia del servicio de vacunas (sin dosis única, sin certificado, con
  sus capacidades de veterinario y su título y `UID` de calendario). En el
  bootstrap `newDoseUseCases` aplica `WithVetAccess` antes de `ForKind`,
  porque la copia no ve opciones aplicadas después.
- **Rutas.** `NewVaccineControllerFor(kind, ...)` y
  `SharedController.WithDewormings` registran `/v1/pets/{id}/dewormings` y
  `/v1/shared/pets/{id}/dewormings` (foto y calendario, sin certificado) con
  los mismos handlers y DTO que vacunas.
- **Avisos.** El despachador mapea (`kind`, recordatorio) a
  `vaccine_*` o `deworming_*`; el correo de desparasitantes lleva a
  `#desparasitantes`. Un desparasitante con ciclo de 4 semanas o menos
  (1 mes cuenta como 4 semanas) no tiene aviso de 7 días antes
  (`domain.ReminderTimesFor`).

## Historial médico

Consultas propias más una línea de tiempo que las mezcla con las dosis
(migración `000028`, tablas `pet_consultations` y `pet_consultation_files`):

- **Puertos y almacén.** `ports.ConsultationPort` (consultas y adjuntos) y
  `ports.HistoryPort` (línea de tiempo) los implementa `consultationstore`.
  Toda lectura de consultas (`List`, `Get`, `Update` y cada página del
  historial) trae `Consultation.Attachments`: id, nombre, tipo y fecha de cada
  archivo, sin los bytes, en una consulta por lote (`consultation_id =
  ANY(...)`) dentro de la misma instantánea. `attachment_count` se mantiene
  aparte. Las escrituras bloquean la fila de la mascota, como las dosis, para
  que los límites (500 consultas por mascota, 10 adjuntos por consulta)
  aguanten la concurrencia.
- **Línea de tiempo.** Orden `fecha DESC, hora DESC (sin hora al final del
  día), fuente, id DESC` (`domain.CompareHistory`), paginada por cursor
  keyset opaco (`limit` 1 a 50, 20 por defecto; un `limit` no entero, `0` o
  fuera de rango y un cursor inválido responden 422). Las dosis superseded
  también aparecen; su estado lo calcula `HistoryService` con la fecha de hoy.
- **Firma y bloqueo.** Como en vacunas: una consulta firmada por un
  veterinario es de solo lectura para el dueño (409 `CONSULTATION_LOCKED`).
  Si el firmante perdió el acceso activo o la verificación, el dueño puede
  eliminarla, pero no editarla ni tocar sus adjuntos. La vista del dueño
  lleva `locked` y `deletable`; la del veterinario, `signedByMe`.
- **Acceso.** Los veterinarios con acceso activo y verificado ven el
  historial completo (también lo que cargó el dueño) sin permiso aparte
  (`access.ViewHistory`); paseadores y extraños reciben 404. Por eso el correo
  de solicitud de acceso dice que el acceso incluye vacunas, desparasitantes
  e historial médico.
- **Rutas.** `ConsultationController` (`/v1/pets/{id}/consultations…`),
  `HistoryController` (`/v1/pets/{id}/history`) y
  `SharedController.WithConsultations`/`WithHistory` (mismas rutas bajo
  `/v1/shared/pets/{id}`, DTO de lista blanca de `dto/outputs/shared`). Los
  adjuntos se suben como `multipart/form-data` (campo `file`, 201); el
  handler lee la parte sin archivos temporales hasta 5 MiB y pasa al servicio
  el `Content-Type` declarado de la parte, que debe coincidir con el
  detectado. En el bootstrap `newHistoryUseCases` aplica `WithVetAccess` a
  ambos servicios antes de entregarlos.

## Placas y ficha pública

Una placa (`pet_tags`, física o digital) enlaza a `PUBLIC_BASE_URL/t/<code>`.
`TagService` genera lotes (admin) y activa, crea y desactiva placas (dueño);
`PublicTagService` atiende la página pública sin login y el historial de
escaneos del dueño. `tagstore.Store` implementa `TagPort` y `TagScanPort`.

- **Rutas públicas** (`PublicTagController`): sin JWT. Responden con
  `Cache-Control: no-store` y `X-Robots-Tag: noindex`, incluso en errores y
  429. El perfil sale solo de `domain.PublicProfileOf`: nunca lleva teléfono,
  dirección, número de chip ni apellidos. `/contact` es la única ruta que
  devuelve un teléfono (solo el principal y solo si el botón de contacto es
  visible). Placa, escaneo o token desconocidos responden el mismo 404.
- **Límites por IP**: un `ratelimit.Memory` propio (`ratelimit.PublicTagScopes`),
  separado del de login para que el tráfico anónimo no desaloje esas
  entradas. La clave es `KeyedHash(pepper, ip)`. Es memoria del proceso: **con
  varias instancias hay que reemplazarlo por Redis**.
- **IP del visitante**: las rutas públicas y el login llegan a través del
  servidor Next, que reenvía la IP del visitante en `X-Forwarded-For` (en el
  frontend, `CLIENT_IP_HEADER`). El backend solo lee esa cabecera si la
  conexión viene de `AUTH_TRUSTED_PROXY_CIDRS`, así que **esa lista debe
  incluir la dirección del servidor Next**; si está vacía, todos los
  visitantes comparten la misma cuota y en producción se registra un aviso al
  arrancar.
- **Dueño** (`TagController`): `/v1/pets/{id}/tags`, `/v1/tags/{code}/activate`
  y `/v1/pets/{id}/scans`, solo con JWT; la propiedad la valida el caso de uso.
  El historial nunca expone los hashes de visitante y token ni el prefijo IP.
- **Admin** (`TagAdminController`): `/v1/admin/tag-batches` con
  `PoliciesGuard` sobre la entidad `TAGS` (crear para POST, leer para GET).
  La migración `000020_tags_permission` da ese permiso al rol `admin`.

## Avisos al dueño

Cada evento de una placa (escaneo, ubicación compartida, mensaje, contacto
revelado) crea un aviso del panel y, si `NOTIFICATIONS_ENABLED`, un envío de
correo, **en la misma transacción** que el evento (`notifystore`, `events.go`).
Así no hay aviso sin evento ni evento sin aviso.

- **Flujo**: evento (tx) -> `notifications` + `notification_deliveries`
  (`pending`, `next_attempt_at = now + 60 s`) -> `NotificationDispatcher`
  (ciclo cada 5 s, hasta 20 envíos) -> `Mailer`. Ubicación, mensaje y contacto
  que llegan mientras el envío del escaneo sigue `pending` con `attempts = 0`
  y `next_attempt_at > now()` se combinan en el `payload` del aviso del
  escaneo y solo crean el aviso del panel: sale un solo correo.
- **Despachador**: reclama los envíos vencidos en una transacción corta
  (`FOR UPDATE SKIP LOCKED`, `next_attempt_at = now + 2 min` como lease) y
  envía fuera de ella. Si el proceso muere, otra instancia retoma el envío al
  vencer el lease. La entrega es **al menos una vez**: un fallo entre el envío
  y `MarkSent` puede duplicar un correo. Reintentos a 1 min, 5 min, 30 min,
  2 h y 6 h; tras el sexto intento fallido queda `failed`.
- **Mailer** (`mailer.FromConfig`), en este orden de precedencia:
  1. **Resend** (`mailer.Resend`, `resend-go/v4`) si hay `RESEND_API_KEY`;
     remitente `RESEND_FROM` (por defecto `onboarding@resend.dev`, que solo
     entrega al dueño de la cuenta de Resend hasta verificar un dominio; en
     producción se avisa al arrancar).
  2. **SMTP** con STARTTLS en 587/25 (no TLS implícito en 465) si hay
     `SMTP_HOST`.
  3. **Log** en otro caso: registra solo el asunto, nunca el destinatario ni
     el cuerpo. Solo desarrollo y pruebas: en producción la configuración
     exige Resend o SMTP (la recuperación de contraseña siempre está activa).

  El correo de escaneo usa la hora de `America/Santiago`.
- **Correos de cuenta** (registro, verificación, recuperación de
  contraseña): una vez conocido el estado de la cuenta del correo, el resto
  del trabajo (crear o actualizar la cuenta, el enlace, la auditoría y el
  envío) corre en segundo plano en `mailer.Async` (cola acotada, 2
  trabajadores, 30 s por tarea, contexto separado de la petición, pánicos
  recuperados), para que todas las respuestas tarden lo mismo. Sus
  trabajadores arrancan y se drenan con el ciclo de vida `account-jobs`
  (se detiene después de `http`). Con el adaptador Log el trabajo corre en
  línea.
- **Interruptor de registro público** (`ports.SignupSwitch`, implementado por
  `SettingsService.SignupEnabled`): `AccountController` lo consulta en cada
  petición de registro, verificación, reenvío y `GET /v1/public/config`
  (`Cache-Control: no-store`); es la única compuerta (`SignupService` no
  decide). Mientras `app_settings.signup_enabled` es `NULL` vale
  `SIGNUP_ENABLED`; en cuanto un admin envía el interruptor desde Ajustes, la
  base manda y la variable de entorno deja de importar: para cerrar el
  registro, incluso en una emergencia, hay que hacerlo desde Ajustes. La
  auditoría lista `signupEnabled` cada vez que cambia el valor guardado
  (también `NULL` → valor). Un error de lectura cierra el registro.
- **Largo mínimo de contraseña** (`ports.PasswordPolicy`, implementado por
  `SettingsService.MinLength`): la misma instancia de `SettingsService` se
  inyecta (`WithPasswordPolicy`) en `SignupService`, `PasswordRecoveryService`,
  `InvitationService`, `UserService` (crear usuario y cambiar contraseña),
  `AdminBootstrap` (vía `bootstrap.NewPasswordPolicy` en
  `cmd/bootstrap-admin`) y `AccountController` (`passwordMinLength` en
  `GET /v1/public/config`). Cada uno lo consulta en cada petición y valida con
  `domain.ValidatePasswordMin`, así que un cambio en Ajustes rige sin
  reiniciar. `app_settings.password_min_length` `NULL` vale 8
  (`domain.DefaultMinPasswordRunes`); el rango permitido es 8–64 y un valor
  menor que 8 nunca se aplica. Un error de lectura o un servicio sin política
  usa 8. Solo se valida al crear o cambiar una contraseña: el login no mira
  el largo, así que subir el mínimo no deja fuera a nadie.
- **Retención** (`TagRetentionPurger`): a los 30 días pone las coordenadas en
  `NULL` en `tag_scans` y en el `payload` de los avisos; a los 180 días borra
  escaneos, mensajes y avisos.
- **API del dueño** (`NotificationController`): `/v1/notifications`,
  `/unread-count`, `/{id}/read` y `/read-all`, solo con JWT y acotadas al
  usuario (`NotificationService`); un aviso ajeno responde 404.

## Paginación keyset

Los listados `GET /v1/users` y `GET /v1/roles` aceptan `limit` y un `cursor`
opaco. El adaptador HTTP:

1. valida `limit` entre 1 y 100;
2. decodifica el cursor a `authBase/domain.CursorKey`;
3. llama al caso de uso con `PageRequest`;
4. consulta por `(created_at, id) DESC` usando `LIMIT + 1`;
5. devuelve `hasNext` y codifica `nextCursor` desde el último elemento.

No se usan offset, número de página ni conteos exactos.

## Persistencia y migraciones

PostgreSQL es la fuente de verdad para usuarios, roles, permisos, asociaciones
y sesiones refresh. Las migraciones se aplican en orden y no deben reescribirse
después de llegar a un entorno persistente. Los cambios correctivos se agregan
como migraciones forward-only; [ADR 002](adr/002-migration-baseline.md) explica
la política de baseline.

Los timestamps `created_at` y `updated_at` se administran en base de datos, lo
que mantiene consistente el keyset entre procesos.

Cambiar contraseña o desactivar una cuenta actualiza `users` y revoca sus
sesiones en una única transacción. El componente
`infra/lifecycle.ExpiredSessionPurger` ejecuta limpieza inicial y periódica con
retención configurable; su registro en `initModules.App` se difiere al plan 015
para preservar el orden de apagado antes de cerrar PostgreSQL.

## Observabilidad y límites operativos

- Logs estructurados JSON mediante `log/slog`.
- `X-Request-ID` se conserva o genera y se incluye en access logs/problemas.
- `/health/live` informa vida del proceso.
- `/health/ready` exige gate activo y `Ping` PostgreSQL con timeout.
- CORS, límites de body, recovery y timeouts HTTP se configuran antes de rutas.
- Swagger puede deshabilitarse por configuración.

## Diagramas

- [Mapa de arquitectura](diagrams/base-golang-architecture.html)
- [Arranque y apagado](diagrams/base-golang-startup.html)
- [Listado protegido con cursor](diagrams/base-golang-paginated-request.html)
- [Índice y regeneración](diagrams/README.md)

Los JSON Archify versionados junto a los HTML son la fuente editable de cada
diagrama.
