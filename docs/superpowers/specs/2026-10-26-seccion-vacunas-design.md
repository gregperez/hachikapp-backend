# Sección de vacunas: diseño

- **Fecha:** 2026-10-26
- **Tarjeta Trello:** "Seccion de vacunas" (App Pets)
- **Repos:** `hachikapp-backend` (Go) y `hachikapp-frontend` (Next.js)
- **Estado:** aprobado por partes en conversación; pendiente la revisión de este documento.

## 1. Objetivo

El dueño registra cada vacuna aplicada a su mascota y la app le recuerda la próxima dosis por correo, en la campana del panel y en el calendario de su celular.

Criterios de éxito:

- Registrar una dosis toma menos de un minuto desde el celular, con la vacuna elegida de una lista sugerida.
- La próxima dosis se calcula sola a partir de la periodicidad, y el dueño puede ajustarla.
- Cada recordatorio llega una sola vez, a las 9:00 de Chile. Registrar la siguiente dosis cancela los recordatorios pendientes de la anterior, así que nunca llega un "vencida" falso.
- Los archivos (foto y certificado) solo los ve el dueño y no llevan metadatos de ubicación.

## 2. Decisiones tomadas

| Tema | Decisión |
|---|---|
| Recordatorio | Correo + campana (sistema de avisos existente) + botón "Agregar al calendario" (`.ics`) |
| Nombre de la vacuna | Lista sugerida por especie que propone periodicidad, más "Otra" en texto libre |
| Periodicidad | Dosis única, cada N semanas, cada N meses o anual; próxima fecha calculada y ajustable |
| Anticipación | 7 días antes, el mismo día y 7 días después si no se registró la nueva dosis |
| Página pública | Las vacunas no se muestran por ahora |
| Archivos | Foto JPEG/PNG de hasta 1 MB (reprocesada) y certificado PDF/JPEG/PNG de hasta 5 MB |
| Programación | Enfoque A: recordatorios agendados al guardar y un proceso que los dispara |

Fuera de alcance:

- Perfil veterinario y registro por parte del veterinario (tarjeta "Perfiles").
- Mostrar vacunas en la página pública (tarjeta "ver historial médico pagando en ficha pública").
- Calendario suscrito (feed que se actualiza solo) y notificaciones push.
- Desparasitantes (tarjeta propia; reutilizará este diseño).

## 3. Modelo de datos (migración 000022 en adelante)

### `pet_vaccines`
Una fila por dosis aplicada.

| Columna | Notas |
|---|---|
| `id uuid` | PK |
| `pet_id uuid → pets ON DELETE CASCADE` | |
| `owner_id uuid → users ON DELETE CASCADE` | Solo el dueño la ve y la edita |
| `name varchar(80)` | De la lista sugerida o escrito a mano |
| `series_key varchar(80)` | `name` en minúsculas y con espacios colapsados; agrupa las dosis de una misma vacuna |
| `applied_on date` | No puede ser futura (fecha de hoy en `America/Santiago`) |
| `period_kind` | `single` \| `weeks` \| `months` \| `yearly` |
| `period_value int null` | Semanas: 1 a 52. Meses: 1 a 36. Nulo en `single` y `yearly` |
| `next_due_on date null` | Calculada; nula en `single` |
| `next_due_manual bool` | Verdadero si el dueño fijó la fecha a mano; entonces no se recalcula |
| `vet_name varchar(80)`, `place varchar(120)` | Opcionales |
| `has_photo`, `has_certificate bool` | |
| `version bigint` | Bloqueo optimista, igual que la ficha |
| `created_at`, `updated_at` | Trigger `set_entity_timestamps` |

Índice `(pet_id, series_key, applied_on DESC, id DESC)`. Máximo 200 dosis por mascota (lo valida el servicio).

### `pet_vaccine_files`
`vaccine_id → pet_vaccines ON DELETE CASCADE`, `kind` (`photo` \| `certificate`), `content_type`, `filename varchar(120)`, `data bytea`, `updated_at`. PK `(vaccine_id, kind)`.

### `vaccine_reminders`
`id uuid`, `vaccine_id → pet_vaccines ON DELETE CASCADE`, `kind` (`due_soon` \| `due_today` \| `overdue`), `fire_at timestamptz`, `status` (`pending` \| `sent` \| `cancelled`), `sent_at null`, `created_at`, `updated_at`. Único `(vaccine_id, kind)`. Índice parcial `(fire_at) WHERE status = 'pending'`.

### Cambios en `notifications`
- `tag_id` pasa a ser opcional.
- Se agrega `vaccine_id uuid null → pet_vaccines ON DELETE CASCADE`.
- `kind` suma `vaccine_due_soon`, `vaccine_due` y `vaccine_overdue`.
- `CHECK`: los tipos de placa exigen `tag_id`; los de vacuna exigen `vaccine_id`.
- `payload` de vacuna: `{petName, vaccineName, dueOn, appliedOn, place?, vetName?}`.

## 4. Reglas de dominio

### Próxima fecha
- `single`: sin próxima fecha.
- `weeks`: `applied_on + 7·N días`.
- `months`: `applied_on + N meses`. Si el día no existe en el mes destino, se usa el último día de ese mes (31 de enero + 1 mes = 28 o 29 de febrero).
- `yearly`: `applied_on + 1 año`, con la misma regla (29 de febrero + 1 año = 28 de febrero).
- Con `next_due_manual`, se guarda la fecha que dio el dueño, que debe ser posterior a `applied_on` y como máximo 5 años después.

### Serie
Las dosis de una mascota con el mismo `series_key` forman una serie. Solo la dosis más reciente de la serie (mayor `applied_on`; en empate, mayor `created_at` e `id`) tiene recordatorios vigentes. Al crear, editar o borrar una dosis, en la misma transacción:

1. se bloquea la mascota (`FOR UPDATE`) para serializar cambios concurrentes;
2. los recordatorios `pending` de las demás dosis de la serie (y de la serie anterior, si la edición cambió el nombre) pasan a `cancelled`;
3. la dosis más reciente recibe sus tres recordatorios recalculados (`upsert` por `(vaccine_id, kind)`; los que ya están `sent` no se tocan; los que quedarían en el pasado se crean `cancelled`).

### Hora de los recordatorios
- `due_soon`: `next_due_on − 7 días`, a las 09:00 en `America/Santiago`.
- `due_today`: `next_due_on`, a las 09:00.
- `overdue`: `next_due_on + 7 días`, a las 09:00.

Sin `next_due_on`, no hay recordatorios vigentes.

### Estado mostrado
Se calcula al leer, con "hoy" en `America/Santiago`:

| Estado | Condición |
|---|---|
| `superseded` | No es la dosis más reciente de su serie |
| `single` | Dosis única |
| `overdue` | `next_due_on` < hoy |
| `due_soon` | `next_due_on` entre hoy y hoy + 14 días |
| `up_to_date` | En cualquier otro caso |

## 5. API (dueño, con `AuthorizeJWT`; ajena → 404)

| Método y ruta | Respuesta |
|---|---|
| `GET /v1/pets/{id}/vaccines` | Lista completa (máximo 200), la más reciente primero, con `status` y `nextDueOn` |
| `POST /v1/pets/{id}/vaccines` | 201 con la dosis |
| `PUT /v1/pets/{id}/vaccines/{vid}` | 200; exige `version`. Si no coincide → 409 "The vaccine was updated by someone else" |
| `DELETE /v1/pets/{id}/vaccines/{vid}` | 204 |
| `PUT /v1/pets/{id}/vaccines/{vid}/photo` | 204. JPEG/PNG ≤ 1 MiB; se reprocesa con `SanitizePetPhoto` (sin EXIF/GPS) |
| `PUT /v1/pets/{id}/vaccines/{vid}/certificate` | 204. PDF/JPEG/PNG ≤ 5 MiB; solo esta ruta sube el límite de cuerpo |
| `GET …/photo`, `GET …/certificate` | El archivo, con `Content-Disposition: attachment; filename="…"`, `X-Content-Type-Options: nosniff` y `Cache-Control: private, no-store` |
| `DELETE …/photo`, `DELETE …/certificate` | 204 |
| `GET /v1/pets/{id}/vaccines/{vid}/calendar.ics` | `text/calendar`; un `VEVENT` de día completo en `next_due_on` con dos `VALARM`: 7 días antes y el mismo día a las 09:00. Sin próxima fecha → 404 |

Cuerpo de crear y editar: `{name, appliedOn (YYYY-MM-DD), periodKind, periodValue?, nextDueOn?, vetName?, place?, version?}`. Si viene `nextDueOn`, se interpreta como fecha manual.

Validación (422 con errores por campo):
- `name`: obligatorio, de 1 a 80 caracteres, sin caracteres de control.
- `appliedOn`: obligatorio, no futura.
- `periodKind`: uno de los cuatro valores.
- `periodValue`: dentro de su rango.
- `nextDueOn`: posterior a `appliedOn` y como máximo 5 años después.
- `vetName`: hasta 80 caracteres. `place`: hasta 120.

Archivos:
- El tipo se detecta por contenido: JPEG/PNG con `DecodeConfig`; el PDF debe empezar con `%PDF-`.
- Formato no válido → 422 "The file must be a PDF, JPEG or PNG".
- Tamaño excedido → 413.
- Nombre de archivo: solo la base, sin rutas ni caracteres de control, hasta 120 caracteres, con valor por defecto `certificado.pdf` o `foto.jpg`.

Límite de 200 dosis → 409 "The pet already has 200 vaccine records".

## 6. Recordatorios y avisos

### Proceso `VaccineReminderDispatcher`
- Es un proceso de fondo como los purgers: se registra si no está `SkipPurger` y corre cada 15 minutos.
- En una transacción toma hasta 50 recordatorios `pending` con `fire_at <= now()` usando `FOR UPDATE SKIP LOCKED`.
- Para cada uno:
  - si `fire_at` tiene más de 3 días de atraso, lo marca `cancelled`;
  - si no, crea la notificación con `notifystore.InsertEvent` (con correo si `NOTIFICATIONS_ENABLED`) y lo marca `sent`.
- Ambas escrituras ocurren en la misma transacción, así que cada recordatorio genera exactamente un aviso.
- Los avisos de vacuna no se agrupan con otros. Su envío por correo sale de inmediato (`next_attempt_at = now`) por el despachador existente, con sus reintentos.

### Correo
| Tipo | Asunto |
|---|---|
| `vaccine_due_soon` | "{nombre}: en 7 días le toca la vacuna {vacuna}" |
| `vaccine_due` | "{nombre}: hoy le toca la vacuna {vacuna}" |
| `vaccine_overdue` | "{nombre}: la vacuna {vacuna} está pendiente" |

- Cuerpo: fecha de la próxima dosis, fecha, lugar y veterinario de la última dosis (si existen), y un botón "Ver vacunas" que lleva a `{PUBLIC_BASE_URL}/dashboard/pets/{petId}#vacunas`. Va en texto plano y HTML con la misma plantilla y paleta de los avisos de escaneo.
- Tono: cálido y práctico ("Recuerda agendar la hora con su veterinario").

### Panel
- `/dashboard/avisos` y la campana muestran estos avisos con su propio texto.
- Al tocarlos se va a `/dashboard/pets/{petId}#vacunas`.

## 7. Frontend

### Sección "Vacunas" en la ficha de la mascota (`id="vacunas"`)
- Agrupada por vacuna: arriba la dosis más reciente de cada serie con su insignia; debajo, plegado, el historial de dosis anteriores.
- Insignias: "Al día", "Vence en N días" o "Vence hoy", "Vencida hace N días" y "Dosis única".
- Botones:
  - "Registrar vacuna";
  - "Editar";
  - "Eliminar", con confirmación en línea: "¿Eliminar este registro? No se puede deshacer.";
  - "Agregar al calendario", que descarga el `.ics` (solo si hay próxima fecha);
  - "Ver foto" y "Ver certificado".
- Vacía: "Aún no registras vacunas. Agrega la primera para que te avisemos cuando toque la siguiente."

### Formulario (crear y editar)
- **Vacuna:** lista sugerida según la especie, más "Otra" (campo de texto).
  - Perro: Antirrábica, Óctuple, Séxtuple y KC (tos de las perreras), todas anuales.
  - Gato: Antirrábica, Triple felina y Leucemia felina, todas anuales.
  - Otras especies: solo "Otra".
- **Fecha de aplicación:** por defecto, hoy.
- **Periodicidad:** "Dosis única", "Cada N semanas", "Cada N meses" o "Anual". Elegir una vacuna de la lista propone su periodicidad sin bloquear el cambio.
- **Próxima dosis:** calculada en vivo con la misma regla del backend; "Cambiar fecha" permite fijarla a mano y "Usar fecha calculada" vuelve atrás.
- **Veterinario y lugar.**
- **Foto:** se reduce en el celular como la foto de la mascota.
- **Certificado:** PDF/JPEG/PNG de hasta 5 MB; si pesa más, se rechaza en el navegador con un mensaje claro.
- Los archivos se suben después de guardar la dosis. Si la subida falla, la dosis queda guardada y se muestra "La vacuna quedó guardada, pero no pudimos subir el archivo. Inténtalo de nuevo desde Editar".

### Avisos
`notificationText` suma los tres tipos nuevos, y la lista de avisos navega a `#vacunas`.

## 8. Errores

- Formulario: errores por campo en español, en el paso correcto, como en la ficha.
- 409 por `version` distinta: "Alguien más actualizó esta vacuna. Recarga para ver los cambios."
- 413 al subir: "El archivo supera el tamaño máximo (5 MB)."
- Mascota o dosis ajena: 404 ("No encontramos esta vacuna").

## 9. Pruebas (TDD)

- **Dominio:**
  - cálculo de la próxima fecha en cada periodicidad, con fin de mes (31 de enero + 1 mes) y bisiestos (29 de febrero + 1 año);
  - validación de cada campo;
  - estado mostrado en sus cinco valores;
  - horas de recordatorio en el cambio de horario de Chile;
  - detección de PDF y saneamiento del nombre de archivo;
  - contenido del `.ics`: CRLF, escape de comas y punto y coma, `VALARM` y `UID` estable.
- **Servicio y almacenamiento** (integración con PostgreSQL):
  - la nueva dosis cancela los recordatorios de la anterior;
  - editar la fecha recalcula;
  - cambiar el nombre mueve la serie;
  - borrar la última dosis devuelve los recordatorios a la anterior;
  - los recordatorios en el pasado nacen `cancelled`;
  - el límite de 200 dosis;
  - el bloqueo optimista con `version`;
  - una mascota ajena da 404.
- **Proceso:**
  - dos procesos a la vez generan exactamente un aviso por recordatorio (`SKIP LOCKED`);
  - un atraso de más de 3 días se cancela;
  - con `NOTIFICATIONS_ENABLED=false` se crea el aviso sin correo.
- **HTTP:**
  - rutas y estados;
  - límite de 5 MiB solo en el certificado;
  - cabeceras de descarga;
  - el `.ics` con el tipo correcto;
  - 404 si la mascota es ajena.
- **Frontend:**
  - cálculo de la próxima fecha idéntico al del backend (mismos casos);
  - formulario: lista sugerida, periodicidad, fecha manual, validación, archivos y archivo demasiado grande;
  - lista con sus insignias y el historial plegado;
  - eliminar con confirmación;
  - textos de los avisos de vacuna.

## 10. Dependencias y configuración

- **Dependencias:** ninguna nueva. El backend genera el `.ics` y valida los archivos con la biblioteca estándar (`time`, `image`, `bytes`).
- **Retención:** los avisos de vacuna se borran a los 180 días junto con los demás avisos (proceso de limpieza existente). Las dosis y sus archivos se conservan mientras exista la mascota.
- **Configuración:** ninguna nueva; se reutilizan `NOTIFICATIONS_ENABLED`, `SMTP_*` y `PUBLIC_BASE_URL`.

## 11. Entrega

Una sola parte, con la rama `feature/vacunas` en cada repo y revisión de código antes de `main`.
