# Sección de desparasitantes: diseño

- **Fecha:** 2026-12-09
- **Tarjeta Trello:** "seccion de desparacitantes" (App Pets)
- **Repos:** `hachikapp-backend` (Go) y `hachikapp-frontend` (Next.js)
- **Estado:** enfoque aprobado en conversación (opción B); pendiente la revisión de este documento.
- **Base:** `2026-10-26-seccion-vacunas-design.md` (vacunas) y `2026-12-08-perfiles-design.md` (firma del veterinario). Todo lo que este documento no cambia funciona como en vacunas.

## 1. Objetivo

El dueño registra cada desparasitación de su mascota (producto, fecha y periodicidad) y la app le recuerda la próxima por correo, en la campana y en el calendario del celular. El veterinario con acceso activo también puede registrarlas, firmadas y bloqueadas para el dueño, igual que las vacunas.

Criterios de éxito:

- Registrar una desparasitación toma menos de un minuto, con el producto elegido de una lista sugerida.
- La próxima fecha se calcula sola según la periodicidad y se puede ajustar.
- Cada recordatorio llega una sola vez a las 9:00 de Chile; registrar la siguiente cancela los pendientes de la anterior.
- Vacunas y desparasitantes no se mezclan en listas, series, recordatorios ni avisos, y el comportamiento actual de vacunas no cambia.

## 2. Enfoque (aprobado por el usuario) y decisiones

**Enfoque B: generalizar lo existente.** Las tablas, el servicio, la firma del veterinario, los recordatorios, el despachador, los avisos y los archivos de vacunas se reutilizan con un nuevo atributo `kind` (`vaccine` | `deworming`). Alternativas descartadas: copia paralela (duplica unas 2.600 líneas de lógica sensible) y módulo genérico nuevo (refactor grande no pedido).

| Tema | Decisión |
|---|---|
| Campos | Producto, fecha de aplicación, periodicidad, próxima fecha (calculada y ajustable), veterinario y lugar opcionales, foto opcional |
| Periodicidad | Cada N semanas, cada N meses o anual. **Sin "dosis única"** (un desparasitante que no se repite no genera recordatorio) |
| Recordatorios | Igual que vacunas: 7 días antes, el mismo día y 7 días después, a las 09:00 de `America/Santiago`; correo + campana |
| Calendario | Botón "Agregar al calendario" (`.ics`, mismas alarmas que vacunas) |
| Quién registra | Dueño, y veterinario con acceso activo y verificado (firma y bloqueo como en vacunas) |
| Archivos | Solo foto opcional (JPEG/PNG hasta 1 MB, reprocesada sin EXIF). **Sin certificado** |
| Visibilidad | Dueño y veterinarios con acceso. No aparece en la ficha pública ni para el paseador |
| Tablas | Se reutilizan `pet_vaccines`, `pet_vaccine_files`, `vaccine_reminders` y `notifications.vaccine_id`; el nombre histórico se mantiene en la base (nota en ADR/ARCHITECTURE) |
| Series | La serie pasa a ser (mascota, `kind`, `series_key`). Un "Antirrábica" y un producto con el mismo nombre nunca comparten serie |
| Límite | 200 registros por mascota **y por tipo** |

Fuera de alcance: dosis por peso, mostrar desparasitantes en la ficha pública o al paseador, notificaciones push, calendario suscrito, certificado de desparasitación, y renombrar tablas existentes.

## 3. Modelo de datos (migración 000027)

- `pet_vaccines.kind varchar(12) NOT NULL DEFAULT 'vaccine' CHECK (kind IN ('vaccine','deworming'))`. Las filas existentes quedan como `vaccine` sin tocar sus datos.
- `CHECK` adicional: si `kind = 'deworming'`, `period_kind <> 'single'`.
- Nuevo índice de serie `(pet_id, kind, series_key, applied_on DESC, id DESC)` que reemplaza al actual si éste no incluye `kind`.
- `pet_vaccine_files`: para `kind = 'deworming'` solo se permite el archivo `photo` (lo valida el servicio; sin cambio de esquema).
- `notifications.kind`: suma `deworming_due_soon`, `deworming_due` y `deworming_overdue`. El `CHECK` que exige `vaccine_id` para los tipos de vacuna se extiende a estos tres. El `payload` es `{petName, productName, dueOn, appliedOn, place?, vetName?}`.
- La migración debe ser reversible (down) y no perder datos de vacunas. Backend y frontend se despliegan juntos (el backend primero).

## 4. Reglas de dominio

- Cálculo de la próxima fecha, validaciones, estado mostrado (`superseded`, `overdue`, `due_soon`, `up_to_date`; sin `single`), regla de serie y horas de recordatorio: iguales a vacunas, pero toda consulta de serie, cancelación y recálculo filtra por `kind`.
- Validación: `name` (producto) obligatorio de 1 a 80 caracteres; `periodKind` ∈ {`weeks`,`months`,`yearly`}; los demás campos como en vacunas.
- Bloqueo por firma, bloqueo optimista con `version`, ajena → 404: igual que vacunas.

## 5. API

Rutas del dueño (`AuthorizeJWT`), paralelas a las de vacunas:

| Método y ruta | Respuesta |
|---|---|
| `GET/POST /v1/pets/{id}/dewormings` | Lista (más reciente primero, con `status` y `nextDueOn`) / 201 |
| `PUT/DELETE /v1/pets/{id}/dewormings/{did}` | 200 con `version` / 204 |
| `PUT/GET/DELETE /v1/pets/{id}/dewormings/{did}/photo` | Igual que la foto de vacunas |
| `GET /v1/pets/{id}/dewormings/{did}/calendar.ics` | `text/calendar`; sin próxima fecha → 404 |

- Las rutas de `certificate` no existen para desparasitantes (404).
- Rutas del veterinario sobre un paciente: las mismas que usa hoy para vacunas, en su variante de desparasitantes, con DTO de lista blanca y los mismos permisos. El veterinario no ve dirección, comuna ni teléfonos.
- Los endpoints de vacunas siguen respondiendo igual; `GET .../vaccines` nunca devuelve desparasitantes ni al revés.
- Errores y límites: como vacunas; límite de 200 → 409 "The pet already has 200 deworming records".

## 6. Permisos

En `internal/core/access/policy.go`: nuevas capacidades `ViewDewormings` y `RegisterSignedDeworming` (y las de editar dosis firmadas/propias aplicadas por tipo) con las **mismas asignaciones** que sus equivalentes de vacunas: dueño ve y edita las propias sin firma; veterinario (verificado, acceso activo) ve y registra firmadas y edita solo las suyas; paseador no tiene ninguna. Los DTO de vista de veterinario y paseador agregan el flag correspondiente con lista blanca.

## 7. Recordatorios y avisos

El `VaccineReminderDispatcher` procesa ambos tipos sin cambio de horario ni de atraso máximo (3 días). Al crear el aviso, el tipo de recordatorio y el `kind` de la dosis determinan el tipo de aviso (`deworming_*`).

Correo (mismo diseño y tono que vacunas):

| Tipo | Asunto |
|---|---|
| `deworming_due_soon` | "{nombre}: en 7 días le toca desparasitar ({producto})" |
| `deworming_due` | "{nombre}: hoy le toca desparasitar ({producto})" |
| `deworming_overdue` | "{nombre}: la desparasitación ({producto}) está pendiente" |

Botón "Ver desparasitantes" hacia `{PUBLIC_BASE_URL}/dashboard/pets/{petId}#desparasitantes`. En la campana y en `/dashboard/avisos` se muestran con su texto y llevan a `#desparasitantes`. El `.ics` titula el evento "Desparasitar a {mascota}: {producto}" y usa un `UID` estable distinto del de vacunas.

## 8. Frontend

Los componentes de vacunas (`vaccine-form`, `pet-vaccines`, `patient-vaccines` y la lógica de `lib/vaccines`) se parametrizan por tipo en vez de copiarse: textos, lista sugerida, periodicidades permitidas y presencia del certificado cambian según el tipo. Vacunas debe verse y comportarse exactamente igual que hoy.

- **Sección "Desparasitantes" (`id="desparasitantes"`)** en la ficha de la mascota y en la vista del paciente del veterinario. Insignias: "Al día", "Vence en N días" o "Vence hoy", "Vencida hace N días". Botones: "Registrar desparasitante", "Editar", "Eliminar" (confirmación en línea), "Agregar al calendario" (solo con próxima fecha), "Ver foto". Vacía: "Aún no registras desparasitantes. Agrega el primero para que te avisemos cuando toque el siguiente."
- **Formulario:** producto (lista sugerida o "Otro"), fecha (hoy por defecto), periodicidad (semanas, meses, anual), próxima fecha calculada en vivo con "Cambiar fecha"/"Usar fecha calculada", veterinario, lugar, foto. Sin certificado y sin "Dosis única".
- **Lista sugerida (decisión mía, ajustable):** perros y gatos: "Antiparasitario interno (comprimido o jarabe)" cada 3 meses, "Antiparasitario externo (pipeta o comprimido)" cada 1 mes, "Collar antipulgas y garrapatas" cada 6 meses, "Interno y externo combinado" cada 1 mes. Otras especies: solo "Otro". Son nombres genéricos, sin marcas, y no constituyen indicación veterinaria.
- La vista del veterinario usa el mismo formulario con la firma puesta por el sistema.
- Textos de avisos para los tres tipos nuevos y navegación a `#desparasitantes`.

## 9. Pruebas (TDD)

- **Regresión de vacunas:** toda la suite actual de vacunas debe seguir pasando sin cambios de comportamiento; una dosis `vaccine` y otra `deworming` con el mismo nombre no comparten serie ni se cancelan entre sí.
- **Dominio:** `single` rechazado para `deworming`; cálculo, validación y estado por tipo.
- **Servicio y almacenamiento (PostgreSQL):** recordatorios y cancelación por serie y tipo; límite de 200 por tipo; foto sí y certificado no; migración 000027 sobre datos existentes y su down.
- **Firma y permisos:** veterinario con y sin acceso activo, no verificado, dosis firmada bloqueada para el dueño, paseador sin acceso, mascota ajena 404, tabla de permisos.
- **Despachador y correo:** un aviso por recordatorio, asuntos y enlace correctos, tipo de aviso según `kind`.
- **HTTP:** rutas, `.ics` (CRLF, escapes, `UID` distinto de vacunas), ausencia de rutas de certificado, DTO de veterinario sin campos prohibidos, contrato OpenAPI actualizado.
- **Frontend:** formulario sin "Dosis única" ni certificado, lista sugerida, cálculo idéntico al backend, lista con insignias, eliminar con confirmación, sección en la vista del veterinario, textos de avisos; pruebas de vacunas existentes sin cambios.

## 10. Entrega

Una sola parte, rama `feature/desparasitantes` en cada repo, revisión de código por tarea y revisión final antes del merge local a `main` (sin push). Docs: CHANGELOG, ARCHITECTURE (nota sobre `kind` y los nombres históricos de tablas), swagger regenerado.

## 11. Decisiones de detalle (mías, tras la revisión del diseño)

- **Cambiar de producto:** cada producto es su propia serie, igual que cada vacuna. Quien cambia de producto elimina el último registro del anterior (eso cancela sus recordatorios) o deja que venza. No se agrega "archivar serie" en esta parte; si hace falta, es una tarjeta aparte.
- **Datos existentes:** la migración 000027 no reclasifica nada. Los registros que alguien haya guardado como vacuna siguen siendo vacunas.
- **Frecuencia de avisos:** si el ciclo dura 4 semanas o menos (1 mes cuenta como 4 semanas), no se crea el aviso "7 días antes"; solo "el mismo día" y "7 días después". Así un producto mensual no manda tres correos por mes. Es un parámetro del cálculo de recordatorios y se prueba para semanas y meses en el borde (4 semanas y 1 mes mandan 2; 5 semanas y 2 meses mandan 3).
- **Especie:** la lista sugerida aplica a `dog` y `cat`; `other` (y cualquier valor distinto) solo ve "Otro".
- **Límites de N:** los de vacunas (semanas 1 a 52, meses 1 a 36).
- **Foto:** el límite de 1 MiB es el mismo que ya tienen las fotos de vacunas; no cambia.

## 12. Lo que queda al implementador

Nombres exactos de rutas del veterinario y de las capacidades nuevas (siguiendo los de vacunas), forma de parametrizar el servicio y los componentes, y el detalle del `CHECK` de notificaciones.
