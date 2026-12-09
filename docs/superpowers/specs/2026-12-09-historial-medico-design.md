# Historial médico: diseño

- **Fecha:** 2026-12-09
- **Tarjeta Trello:** "Historial medico" (App Pets)
- **Repos:** `hachikapp-backend` (Go) y `hachikapp-frontend` (Next.js)
- **Estado:** enfoque A aprobado en conversación; pendiente la revisión de este documento.
- **Base:** `2026-10-26-seccion-vacunas-design.md`, `2026-12-08-perfiles-design.md` (acceso y firma del veterinario) y `2026-12-09-desparasitantes-design.md`.

## 1. Objetivo

Cada mascota tiene un historial médico: una línea de tiempo con todas sus consultas, incluidas las antiguas. El dueño y los veterinarios con acceso activo lo ven; ambos pueden registrar consultas. Las del veterinario quedan firmadas y bloqueadas para el dueño, igual que sus vacunas. Las vacunas y desparasitantes ya registrados aparecen en la misma línea de tiempo sin duplicarse.

Criterios de éxito:

- Registrar una consulta con papeles viejos toma un minuto: basta la fecha, el tipo y fotos de la ficha.
- Dueño y veterinario ven la misma lista, ordenada y paginada, con consultas, vacunas y desparasitantes mezclados.
- Los datos médicos solo los ve quien es dueño de la mascota o tiene acceso activo; un veterinario sin acceso, un paseador o un extraño no ven nada.
- Las vacunas y desparasitantes no cambian su comportamiento.

## 2. Enfoque (aprobado) y decisiones

**Enfoque A:** tablas propias para las consultas, servicio y rutas propios, y un endpoint de historial que mezcla en el servidor consultas, vacunas y desparasitantes. Descartados: mezcla en el navegador (tres llamadas, orden y paginación en el cliente) y reutilizar `pet_vaccines` como registro genérico (campos y reglas no calzan).

| Tema | Decisión |
|---|---|
| Quién ve | Dueño y veterinario con acceso activo y verificado. Paseador y público: nada |
| Quién registra | Dueño (consultas propias, editables) y veterinario (firmadas, bloqueadas para el dueño) |
| Vacunas y desparasitantes | Entradas de solo lectura en la línea de tiempo con enlace a su sección; no se pueden crear como consulta |
| Fecha | Obligatoria, no futura (`America/Santiago`). La hora es opcional ("sin hora" para papeles antiguos) |
| Campos | Tipo, fecha, hora, doctor, lugar, peso, temperatura, observaciones, diagnóstico, orden médica |
| Obligatorios | Solo fecha y tipo; todo lo demás es opcional (la ficha pide que se pueda cargar solo una foto) |
| Adjuntos | Hasta 10 por consulta: imágenes JPEG/PNG (≤ 1 MiB, reprocesadas sin EXIF) y PDF (≤ 5 MiB) |
| Peso | El peso de una consulta queda en el historial y **no** modifica el peso de la ficha |
| Límite | 500 consultas por mascota |
| Aviso al dueño | Ninguno cuando un veterinario registra (fuera de alcance) |
| Página pública | No se muestra. El acceso de pago a la ficha pública es otra tarjeta |

Fuera de alcance: acceso de pago, mostrar historial en la ficha pública, avisos al dueño por entradas del veterinario, recordatorios de control, búsqueda y filtros, exportar a PDF, actualizar el peso de la ficha desde una consulta, y editar vacunas/desparasitantes desde el historial.

## 3. Modelo de datos (migración 000028)

### `pet_consultations`
| Columna | Notas |
|---|---|
| `id uuid` | PK |
| `pet_id uuid → pets ON DELETE CASCADE` | |
| `owner_id uuid → users ON DELETE CASCADE` | Dueño de la mascota; no la persona que firma |
| `kind varchar(16)` | `control` \| `illness` \| `emergency` \| `surgery` \| `exams` \| `dental` \| `grooming` |
| `occurred_on date` | No futura |
| `occurred_time time null` | Sin zona horaria; nula si no se sabe la hora |
| `doctor_name varchar(80)`, `place varchar(120)` | Opcionales; en entradas firmadas los pone el sistema desde el perfil del veterinario |
| `weight_kg numeric(5,2) null` | 0,01 a 150 |
| `temperature_c numeric(3,1) null` | 30,0 a 45,0 |
| `observations varchar(2000)`, `diagnosis varchar(1000)`, `medical_order varchar(2000)` | Opcionales, sin caracteres de control salvo saltos de línea |
| `recorded_by uuid null → users ON DELETE SET NULL`, `recorded_by_label varchar(160)` | Firma, como en vacunas; con firma = bloqueada para el dueño |
| `attachment_count int` | Mantenido por el almacén |
| `version bigint`, `created_at`, `updated_at` | Bloqueo optimista; trigger `set_entity_timestamps` |

Índice `(pet_id, occurred_on DESC, occurred_time DESC NULLS LAST, id DESC)`.

### `pet_consultation_files`
`id uuid`, `consultation_id → pet_consultations ON DELETE CASCADE`, `content_type`, `filename varchar(120)`, `data bytea`, `created_at`. Máximo 10 por consulta (lo valida el almacén en la misma transacción que lo cuenta).

## 4. Reglas de dominio

- Validación (422 con errores por campo): `kind` en la lista; `occurredOn` obligatoria, válida y no futura; `occurredTime` `HH:MM` opcional; textos con sus largos y sin caracteres de control; peso y temperatura en rango.
- **Línea de tiempo:** cada entrada tiene `source` (`consultation` | `vaccine` | `deworming`), `id`, fecha y hora de orden (`occurred_on`/`occurred_time`; para dosis, `applied_on` sin hora) y, según el tipo, sus datos. Orden `fecha DESC, hora DESC (sin hora al final del día), tipo, id DESC`. Las dosis `superseded` también aparecen (son historia).
- Una entrada firmada por veterinario es de solo lectura para el dueño (409 al editar o borrar). Solo el veterinario que firmó, y mientras tenga acceso activo y verificado, la edita o elimina; la firma se conserva si pierde el acceso.
- **Si el veterinario que firmó ya no tiene acceso activo** (revocado, rechazado o con verificación retirada), el dueño puede **eliminar** esa consulta firmada, pero no editarla. Mientras el acceso sigue activo, está bloqueada para el dueño. (Distinto de vacunas, donde el dueño no puede borrar dosis firmadas; decisión mía para que un error firmado no quede para siempre ni cuente contra el límite de 500.)
- Una consulta de la que el dueño es autor la edita y borra solo el dueño. El veterinario nunca modifica entradas ajenas.

## 5. API

Dueño (`AuthorizeJWT`; mascota ajena → 404):

| Método y ruta | Respuesta |
|---|---|
| `GET /v1/pets/{id}/history?cursor=&limit=` | Línea de tiempo mezclada, paginada por cursor (`limit` 1–50, por defecto 20) |
| `GET/POST /v1/pets/{id}/consultations` | Lista de consultas / 201 |
| `GET/PUT/DELETE /v1/pets/{id}/consultations/{cid}` | Detalle / 200 con `version` (409 si no coincide) / 204 |
| `POST /v1/pets/{id}/consultations/{cid}/attachments` | 201 (multipart, un archivo) |
| `GET/DELETE /v1/pets/{id}/consultations/{cid}/attachments/{aid}` | Archivo con `Content-Disposition: attachment`, `nosniff`, `private, no-store` / 204 |

Veterinario con acceso activo: las mismas rutas bajo `/v1/shared/pets/{id}/…`, con DTO de lista blanca (sin dirección, comuna ni teléfonos), solo lectura de lo ajeno y escritura de lo propio firmado. El proxy del frontend debe permitir las subidas de adjuntos (hoy solo conoce las de vacunas).

Errores: tipos de archivo no válidos → 422; tamaño → 413; más de 10 adjuntos → 409; más de 500 consultas → 409 "The pet already has 500 consultations".

## 6. Permisos

**Acceso existente (decisión del usuario):** los veterinarios que ya tienen acceso activo a una mascota ven automáticamente su historial médico completo, incluido lo que cargó el dueño; no hay permiso aparte ni cambios en el flujo de aprobación. Para que el dueño lo sepa, el texto de "Quién tiene acceso" y el mensaje de la solicitud de acceso pasan a decir que el acceso incluye vacunas, desparasitantes e historial médico.

En `internal/core/access/policy.go`: capacidades nuevas `ViewHistory`, `RegisterSignedConsultation`, `EditOwnUnsignedConsultations`, `EditSignedConsultations`, con las mismas asignaciones que sus equivalentes de vacunas (dueño ve y edita lo propio sin firma; veterinario ve, registra y edita lo propio firmado; paseador ninguna). Los DTO de vista usan lista blanca y suman la bandera `History`.

## 7. Frontend

- **Sección "Historial médico" (`id="historial"`)** en la ficha de la mascota y en la ficha del paciente del veterinario, bajo las secciones de vacunas y desparasitantes. Línea de tiempo con "Ver más" (paginación), cada entrada con tipo, fecha (y hora si existe), doctor, lugar y un resumen; al tocarla se despliega el detalle completo (peso, temperatura, observaciones, diagnóstico, orden médica y adjuntos).
- Las vacunas y desparasitantes aparecen con su insignia y el botón "Ver en Vacunas" / "Ver en Desparasitantes" (ancla a su sección); no tienen acciones de editar.
- **Botón "Registrar consulta"** y formulario con los campos de la sección 3. Texto de ayuda: "Si no quieres llenar todo, sube fotos de la ficha o los exámenes." Los adjuntos se suben después de guardar (como en vacunas); si falla uno, la consulta queda guardada y se muestra el motivo. Las imágenes se reducen en el celular antes de subir, como la foto de la mascota.
- Entradas firmadas: insignia "Registrada por Dra. X" sin editar ni eliminar para el dueño; el veterinario ve Editar/Eliminar solo en las suyas. Eliminar con confirmación en línea.
- Vacía: "Aún no hay consultas registradas. Agrega la primera o sube los papeles antiguos."
- Los avisos y la campana no cambian.

## 8. Pruebas (TDD)

- **Dominio:** validación de cada campo, rango de peso y temperatura, fecha no futura, orden de la línea de tiempo (hora ausente al final del día, empates, dosis superseded).
- **Almacén (PostgreSQL):** CRUD con `version`, firma y bloqueo, límite de 10 adjuntos y de 500 consultas, cascada al borrar la mascota, línea de tiempo mezclada con paginación por cursor (sin duplicados ni saltos al cambiar de página, incluso con empates), migración 000028 up y down sobre datos existentes.
- **Permisos y privacidad:** dueño, veterinario con acceso activo, pendiente, rechazado, revocado y no verificado, paseador, extraño y mascota ajena (404); el veterinario no ve campos prohibidos; una consulta ajena no se edita; un id de otra mascota o de otro dueño responde 404 en detalle y adjuntos.
- **Adjuntos:** detección por contenido, EXIF eliminado, límites de 1 MiB y 5 MiB, descarga con cabeceras, ruta de adjunto inexistente de otra consulta → 404.
- **HTTP y contrato:** rutas y estados, OpenAPI actualizado.
- **Frontend:** formulario (campos, hora opcional, validación, adjuntos y falla de subida), línea de tiempo con las tres fuentes, paginación, estados vacío y de error, vista del veterinario, enlaces a vacunas y desparasitantes, entradas firmadas de solo lectura; pruebas de vacunas y desparasitantes sin cambios.

## 9. Entrega

Una sola parte, rama `feature/historial-medico` en cada repo, revisión por tarea y revisión final antes del merge local a `main` (sin push). Documentación: CHANGELOG, ARCHITECTURE y swagger. Desplegar el backend antes o junto con el frontend (migración 000028).

## 10. Decisiones de detalle (mías, tras la revisión del diseño)

- **Fecha de hoy con hora:** si `occurredOn` es hoy y hay `occurredTime`, no puede ser posterior a la hora actual de `America/Santiago`.
- **Quién adjunta:** quien puede editar la consulta (el dueño en las suyas; el veterinario en las que él firmó). Con la consulta bloqueada, el dueño no agrega ni quita adjuntos; si el veterinario perdió el acceso, el dueño solo puede eliminar la consulta completa.
- **Límite de 500:** cuenta todas las consultas de la mascota, también las firmadas; una escritura del veterinario que lo excede responde 409.
- **Vista del veterinario:** las entradas de vacuna y desparasitante llevan los mismos campos que ya ve en esas secciones (sin campos extra); las consultas ajenas (del dueño) las ve completas con adjuntos.

## 11. Lo que queda al implementador

Nombres exactos de rutas y capacidades siguiendo los de vacunas, forma de la consulta SQL de la línea de tiempo y del cursor, y el detalle de los límites de cuerpo para adjuntos PDF.
