# Perfiles: diseño

- **Fecha:** 2026-12-08
- **Tarjeta Trello:** "Perfiles" (App Pets)
- **Repos:** `hachikapp-backend` (Go) y `hachikapp-frontend` (Next.js)
- **Estado:** decisiones tomadas en conversación; pendiente la aprobación de este documento.

## 1. Objetivo

Hoy solo el dueño ve y edita la ficha de su mascota. Perfiles permite que otras personas (un veterinario, un paseador) vean o actualicen una parte de la información, **solo sobre las mascotas que el dueño les autorizó**, y solo lo que su tipo de cuenta permite.

Criterios de éxito:

- El dueño siempre sabe quién tiene acceso a cada mascota y puede quitarlo cuando quiera.
- Un veterinario no ve la dirección ni el teléfono del dueño. Un paseador no ve dirección ni chip.
- Una dosis registrada por un veterinario aparece firmada ("Registrada por Dra. X, verificada") y el dueño no puede cambiarla ni borrarla.
- Nadie accede a una mascota sin que el dueño lo haya aprobado o invitado.
- Un dueño que no usa nada de esto no nota ningún cambio.

## 2. Alcance

### Dentro de este proyecto (la base)

- Tipos de cuenta: dueño, veterinario, paseador.
- Alta de veterinarios y paseadores (el veterinario lo crea un administrador; el paseador llega por invitación).
- Solicitud de acceso del veterinario (por etiqueta o por número de chip) y aprobación del dueño.
- Invitación del dueño a un paseador, por correo.
- Lista de accesos en la ficha, con opción de quitar.
- Vista del paseador y sus comentarios opcionales.
- Vista del veterinario ("Mis pacientes") y registro de vacunas firmadas y bloqueadas.

### Fuera de alcance

- **Tienda / comercio** (descuentos, beneficios, escanear recetas): es otro mundo, sin acceso a mascotas. Queda sin cuenta propia por ahora, es decisión mía (sección 10).
- **Registro público** (que cualquiera cree su cuenta): tarjeta "Registro publico".
- **Historial médico, recetas y desparasitantes**: cada uno es su tarjeta. Las reglas de este proyecto (dosis firmadas y bloqueadas, acceso del veterinario) se reutilizarán ahí.
- Permisos configurables por persona (casillas). Ver Enfoques.
- Que una misma cuenta sea dueño y veterinario a la vez.
- Caducidad automática de accesos.
- Notificaciones push.

### Anti-objetivos (sería un fracaso aunque "funcione")

- Que un veterinario o paseador llegue a ver una mascota que el dueño no autorizó, o a ver un dato que su perfil no incluye.
- Que la consulta por chip revele si un chip existe en el sistema.
- Que el dueño quede sin poder dejar de compartir su mascota.
- Que el dueño pueda borrar o alterar lo que un veterinario firmó.

## 3. Enfoques considerados

1. **Perfiles fijos (elegido).** Cada tipo de cuenta trae permisos predefinidos, escritos en un solo lugar del código. Un acceso es "esta persona, esta mascota, estado". Cubre todo lo pedido y es simple de explicar al dueño. Cambiar lo que puede hacer un veterinario es un cambio pequeño.
2. **Permisos por acceso.** El dueño marca casillas en cada acceso. Da más libertad pero obliga al dueño a configurar cada caso y multiplica pantallas y casos borde, sin necesidad hoy: un veterinario casi siempre necesita lo mismo.
3. **Reusar los roles globales actuales.** Descartado: los roles de hoy son globales (un administrador ve todos los usuarios) y no pueden decir "solo esta mascota".

El enfoque 1 deja la puerta abierta al 2: se agregaría una capa de casillas sobre la misma tabla de accesos sin rehacer lo construido.

## 4. Decisiones tomadas

| Tema | Decisión |
|---|---|
| Objetivo | Acceso por persona: según quién sea, ve o actualiza distinta información de la mascota |
| Veterinario | Lo crea y verifica un administrador (nombre y clínica); se muestra como "veterinario verificado" |
| Paseador | No necesita verificación; lo invita el dueño por correo |
| Acceso del veterinario | Pide acceso escaneando la etiqueta (la ficha pública muestra "Solicitar acceso" si hay sesión) o escribiendo el número de chip en "Mis pacientes". Un chip puede coincidir con mascotas de distintos dueños: la solicitud va a cada dueño y cada uno decide por su mascota |
| Aviso al dueño | Campana y correo; el dueño aprueba o rechaza |
| Caducidad | Los accesos no vencen. El dueño ve quién tiene acceso y puede quitarlo cuando quiera |
| Paseador ve | Foto, rasgos característicos, alergias, condiciones especiales, temperamento y el teléfono del dueño (para emergencias). No ve dirección ni chip |
| Comentarios del paseador | Opcionales, "qué pasó hoy". El dueño los ve en la ficha y recibe aviso en la campana. Se conservan 180 días como los demás avisos |
| Veterinario ve | La ficha completa sin dirección y sin teléfono del dueño |
| Veterinario hace | Registra vacunas firmadas con su nombre |
| Dosis bloqueadas | Una dosis registrada por un veterinario muestra "Registrada por Dra. X (verificada)". El dueño no la edita ni la borra. Solo el veterinario que la creó la edita, y solo mientras tenga acceso. Las dosis del dueño siguen editables |
| Al quitar el acceso | Las dosis firmadas se quedan; el veterinario ya no puede editarlas |
| Dueño | Edita los datos base de la mascota (nombre, chip, dirección, etc.) y la elimina |
| Altas de cuenta | Sin registro público. El paseador recibe un correo con un enlace para crear su contraseña; veterinarios los crea un administrador desde Usuarios |
| Mis pacientes | Lista del veterinario con las mascotas a las que tiene acceso |

## 5. Modelo de datos (migraciones desde la 000023)

Los nombres y detalles de columnas son del builder; esto fija la forma.

- **`user_profiles`**: una fila por usuario con tipo de cuenta (`owner`, `vet`, `walker`), nombre profesional y clínica (veterinario), `verified_at` y quién verificó. **Sin fila = dueño**, así los usuarios existentes no cambian. Tabla aparte porque `User` incrusta un tipo de la librería authBase y no se le agregan columnas.
- **`pet_access`**: mascota, persona, tipo (`vet`/`walker`), estado y fechas. Estados: `pending` (solicitud del veterinario esperando al dueño), `active`, `rejected`, `revoked`. Máximo un acceso `pending` o `active` por (mascota, persona).
- **`pet_walker_comments`**: mascota, paseador, texto (máx. 500 caracteres), fecha. Se purgan a los 180 días junto con los avisos.
- **Invitación de paseador**: token de un solo uso (guardado como hash) que vence a los 7 días y permite crear la contraseña.
- **`pet_vaccines`**: se agregan la persona que registró la dosis y una copia de su firma (nombre profesional y clínica al momento de firmar, para que se conserve aunque cambie después). Dosis con firma = bloqueada para el dueño.
- **`notifications`**: hoy exige `tag_id` y una lista cerrada de tipos. Nuevos tipos: solicitud de acceso, respuesta a la solicitud y comentario del paseador. Hay que relajar `tag_id` y las restricciones sin romper los avisos actuales.

## 6. Reglas de permiso

Los permisos viven en **un solo archivo** del core (por ejemplo `internal/core/access/policy.go`): una tabla tipo de cuenta → capacidades. Ningún controlador decide permisos por su cuenta.

| Capacidad | Dueño | Veterinario | Paseador |
|---|---|---|---|
| Ver foto, rasgos, alergias, condiciones, temperamento | sí | sí | sí |
| Ver chip | sí | sí | no |
| Ver dirección | sí | no | no |
| Ver teléfono del dueño | sí | no | sí |
| Ver vacunas | sí | sí | no |
| Registrar vacuna firmada | no | sí | no |
| Editar/borrar dosis propias (sin firma) | sí | no | no |
| Editar/borrar dosis firmadas | no | solo las suyas, con acceso activo | no |
| Dejar comentario | no | no | sí |
| Editar datos base o eliminar la mascota | sí | no | no |

Reglas que acompañan la tabla:

- Las vistas de veterinario y paseador usan **DTO propios con lista blanca** de campos. Nunca se reutiliza el DTO del dueño, para que un campo nuevo no se filtre por descuido.
- Una mascota ajena sin acceso responde 404, igual que hoy.
- Un acceso `revoked`, `rejected` o `pending` no da ninguna visibilidad.
- Un veterinario cuya verificación un administrador retira pierde el efecto de todos sus accesos hasta que se restituya; sus firmas se conservan.
- Cada solicitud, aprobación, rechazo, invitación y revocación se registra en el sistema de auditoría existente.

## 7. Flujos

### Veterinario pide acceso

1. Por etiqueta: con sesión de veterinario, la ficha pública muestra "Solicitar acceso" y crea la solicitud de esa mascota.
2. Por chip: en "Mis pacientes" escribe el número y pulsa solicitar. Se crea una solicitud por cada mascota con ese chip.
3. La respuesta al veterinario es siempre la misma ("Si el chip existe, avisamos a sus dueños"), haya o no coincidencias. La consulta tiene límite de intentos y solo acepta chips con el formato válido.
4. Cada dueño recibe campana y correo, y aprueba o rechaza desde la app. El veterinario recibe campana con el resultado.
5. Si ya hay una solicitud pendiente o un acceso activo, no se duplica. Tras un rechazo, el mismo veterinario no puede volver a pedir esa mascota durante 30 días (decisión mía, para evitar insistencia).

### Dueño invita a un paseador

1. Desde la ficha, el dueño escribe el correo del paseador.
2. Si el correo no existe, se crea una cuenta de paseador sin contraseña y se envía el correo con el enlace para crearla. Si ya es paseador, se le da acceso y se le avisa. Si el correo pertenece a otro tipo de cuenta, se informa que ese correo ya tiene otro tipo de cuenta (decisión mía: un correo, un tipo).
3. El acceso nace `active`: lo invitó el dueño, no necesita otra aprobación.

### Dueño revisa y quita accesos

La ficha tiene la sección "Quién tiene acceso": cada persona con su tipo y fecha, solicitudes pendientes con aprobar/rechazar, y quitar acceso (con confirmación). Quitar es inmediato.

### Paseador

Entra con su correo y contraseña a "Mis paseos": las mascotas que le compartieron. En cada una ve su información permitida y un cuadro opcional para dejar un comentario (máximo 20 por día por mascota, decisión mía). El dueño recibe una campana por comentario, sin correo para no saturarlo.

### Veterinario registra una vacuna

Desde la ficha de su paciente usa el mismo formulario de vacuna del dueño. El nombre profesional y la clínica los pone el sistema (no se escriben). La dosis entra a la misma serie de la vacuna, por lo que los recordatorios al dueño siguen funcionando igual. Puede adjuntar los mismos archivos que el dueño.

## 8. Experiencia (frontend)

- El menú y la página de inicio dependen del tipo de cuenta: dueño igual que hoy; veterinario con "Mis pacientes"; paseador con "Mis paseos".
- Ficha del dueño: sección "Quién tiene acceso", formulario de invitación, comentarios del paseador, y en las vacunas la insignia "Registrada por Dra. X (verificada)" sin botones de editar ni borrar.
- Usuarios (administrador): al crear un usuario se elige el tipo; si es veterinario, nombre profesional y clínica.
- Textos en español, con el mismo estilo del resto de la app.

## 9. Restricciones

- Backend con arquitectura hexagonal (`internal/core`, `internal/infra`), Gin, pgx, golang-migrate, errores problem+json, OpenAPI con swag. Frontend Next.js 15 con el proxy `/api/backend`.
- Se respeta que la dirección, el teléfono y el número de chip nunca son públicos; esta feature solo los abre a quien lo indica la tabla de la sección 6.
- Los usuarios actuales (sin perfil) siguen siendo dueños sin migración de datos.
- Mismo método de trabajo de las tarjetas anteriores: ramas de feature en ambos repos, merge local a main al final, sin push.

## 10. Decisiones mías para que las revises

1. Tienda queda sin tipo de cuenta en este proyecto.
2. Un correo = un tipo de cuenta; un veterinario o paseador no puede ser dueño con la misma cuenta.
3. Bloqueo de 30 días tras un rechazo, límite de 20 comentarios diarios por mascota y 7 días de vigencia del enlace de invitación.
4. El comentario del paseador solo genera campana, no correo.
5. La respuesta de la consulta por chip no distingue si hubo coincidencias.
6. Dueño y veterinario ven distinto: el veterinario no ve el teléfono del dueño.
7. Si el dueño quita al veterinario, ya no puede corregir una dosis firmada por error (no hay "reportar error" en este proyecto).

## 11. Lo que queda para el builder

Nombres exactos de tablas, columnas y rutas; cómo se extiende la restricción de `notifications`; si el enlace de contraseña reutiliza un flujo de recuperación ya existente; cómo expone el login el tipo de cuenta al frontend; el orden de las tareas entre backend y frontend; las pruebas, que siguen las del resto del repo.

## 12. Precisiones tras la revisión del lector externo (todas son decisiones mías)

1. **Vacunas firmadas y recordatorios.** El veterinario usa el mismo formulario del dueño, incluidos periodicidad y próxima fecha manual. La dosis firmada compite en la serie como cualquier otra y los recordatorios siguen llegando al dueño. `owner_id` sigue siendo el dueño de la mascota; la persona que firma va en un campo aparte. Si el veterinario ya no tiene acceso y la dosis quedó mal, el dueño no puede corregirla; sí puede registrar una dosis nueva más reciente en la misma serie, que pasa a mandar los recordatorios.
2. **Chips repetidos entre dueños.** La solicitud muestra al dueño el nombre y la clínica del veterinario, para que juzgue. La solicitud es por mascota, nunca por chip, y el bloqueo de 30 días tras un rechazo es por (veterinario, mascota). Un dueño que registra el chip de otro solo recibe solicitudes de su propia mascota; no ve las de la otra.
3. **Campos por perfil (lista blanca).**
   - Veterinario: todo lo de la mascota (incluidos cirugías, peso, nacimiento y chip) y del dueño solo el nombre. Sin comuna, dirección ni teléfonos.
   - Paseador: foto, rasgos, alergias, condiciones, temperamento, nombre del dueño y sus teléfonos (principal y alternativo), y nombre y teléfono del segundo dueño si existe. Sin comuna, dirección, chip, cirugías, peso ni visibilidad pública.
4. **Roles y acceso.** Las cuentas de veterinario y paseador no reciben ningún rol administrativo y solo llegan a las rutas nuevas de acceso compartido; las rutas de mascotas del dueño siguen acotadas a su dueño. No pueden enlazar ni iniciar sesión con Google en este proyecto. La invitación es de un solo uso y vence a los 7 días; abrirla confirma el correo.
5. **Veterinario sin verificación.** El estado se calcula al leer, sin tocar los accesos. El dueño lo ve como "veterinario suspendido", sin permisos; sus solicitudes pendientes no se pueden aprobar mientras tanto. Al restituirlo todo vuelve a su estado.
6. **Borrados.** Eliminar una mascota borra todo lo suyo, también las dosis firmadas. Si se elimina la cuenta de un veterinario, sus dosis firmadas se conservan con la copia de su firma y el vínculo a la cuenta queda vacío; sus accesos se eliminan. Los comentarios de un paseador eliminado se conservan en la ficha con su nombre guardado.
7. **Varios paseadores.** Puede haber varios por mascota. Invitar de nuevo a quien tuvo un acceso quitado crea una fila nueva.
