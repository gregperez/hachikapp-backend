# Registro público — diseño

Fecha: 2026-12-08. Tarjeta Trello: "Registro publico". Se apoya en la tarjeta "Perfiles" (tipos de cuenta owner/vet/walker, `user_profiles`, verificación de veterinarios, `account_invitations`).

## 1. Intención
Hoy las cuentas las crea un admin y el login con Google solo entra a cuentas existentes. Cualquier persona debe poder crearse una cuenta sola ("Crear cuenta"), con el tipo que corresponde, sin que un admin intervenga, y poder recuperar su contraseña. Una sola vez, para todos los tipos de cuenta.

## 2. Metas
- Crear cuenta como Dueño, Veterinario o Paseador desde la app.
- Correo verificado antes de poder entrar.
- "Olvidé mi contraseña" con enlace de un solo uso.
- Defensa contra registros falsos o masivos (límites por IP y por correo).
- Envío de correos con Resend (reemplazable por SMTP o log según configuración).

## 3. No metas / anti-metas
- Tipo "Comercio": no existe como tipo de cuenta (la tarjeta "Tienda" quedó fuera de Perfiles). Su registro se hace con su propia tarjeta cuando exista el tipo.
- Registro con Google de cuentas nuevas: no en esta tarjeta (el login con Google sigue solo para cuentas existentes).
- Captcha: no ahora; queda como mejora si los límites no bastan.
- Anti-meta: que el registro revele si un correo ya tiene cuenta, que un enlace sirva dos veces, o que un usuario desactivado por un admin se reactive solo.

## 4. Decisiones (las del usuario van marcadas; el resto son mis llamadas)
| # | Decisión | Origen |
|---|---|---|
| 1 | Tipos que se pueden elegir al registrarse: Dueño, Veterinario, Paseador | Mi llamada (el usuario no objetó) |
| 2 | Correos con Resend, configurados por `RESEND_API_KEY` y `RESEND_FROM` (por defecto `onboarding@resend.dev`); sin API key se usa SMTP o log como hoy | Usuario (Resend) / mi llamada (variables) |
| 3 | Verificación y recuperación por enlace de un solo uso (no código) | Mi llamada (el usuario no eligió) |
| 4 | La API key nunca va en el código, commits ni logs | Usuario (secretos) |

## 5. Modelo de datos (migración 000024, única, editable mientras no se publique)
- `user_profiles` (ya existe): se agrega `signup_state text` con valores `pending_email` o `verified`, y `email_verified_at timestamptz null`. Las cuentas existentes no tienen fila o quedan `verified`.
- `account_tokens`: `id uuid`, `user_id`, `purpose` (`verify_email` | `reset_password`), `token_hash` (SHA-256, nunca el token), `expires_at`, `used_at`, `created_at`. Índice por `token_hash` único. Máximo un token vigente por (usuario, propósito): pedir otro revoca el anterior.
- Cuentas autoregistradas se crean `active = false` con `signup_state = pending_email`. Al verificar el correo pasan a `active = true`. Solo se activa si el estado es `pending_email`: una cuenta desactivada por un admin NO se reactiva con un enlace viejo.
- Veterinario autoregistrado: `verified = false` (como hoy) hasta que un admin lo verifique; puede entrar pero no ve pacientes. Pide nombre profesional y clínica.
- Paseador autoregistrado: entra a "Mis paseos" vacío hasta que un dueño lo invite.

## 6. API (todas públicas, sin sesión, con límites)
- `POST /v1/auth/signup {name, email, password, accountType, professionalName?, clinic?}` → siempre `202` con el mismo mensaje, exista o no el correo. Valida contraseña con la política actual (mín. 15, no contener nombre/correo). `accountType` solo owner|vet|walker; vet exige `professionalName` y `clinic` (máx. 120).
  - Correo nuevo: crea usuario pendiente + envía enlace de verificación.
  - Correo ya registrado: no crea nada y envía un aviso "ya tienes cuenta" (con enlace a recuperar contraseña). Si la cuenta está pendiente, reenvía el enlace de verificación (con enfriamiento).
- `POST /v1/auth/verify-email {token}` → activa la cuenta. Token inválido, usado o vencido: mismo `404`. Vence en 24 h, un solo uso.
- `POST /v1/auth/resend-verification {email}` → siempre `202`; enfriamiento de 60 s por correo.
- `POST /v1/auth/forgot-password {email}` → siempre `202`. Solo envía si la cuenta existe y está activa. Vence en 1 h, un solo uso.
- `POST /v1/auth/reset-password {token, password}` → cambia la contraseña con la política actual, marca el token usado y revoca todas las sesiones (refresh tokens) de ese usuario. Token inválido/usado/vencido: `404`. Contraseña débil: `422`.
- Los tokens viajan en el cuerpo (POST), nunca en la URL de la API; el enlace del correo apunta a la página del frontend.
- Límites (reusando `ratelimit`): signup 5/hora por IP y 3/hora por correo; forgot/resend 5/hora por IP y 3/hora por correo; verify/reset 20/hora por IP. Superar el límite **por IP** responde `429`. Superar el límite **por correo** no responde `429`: se responde el mismo `202` pero no se envía nada, para que un tercero no pueda bloquear a la víctima ni distinguir si el correo existe.
- Login de una cuenta pendiente de verificación: mismo error de credenciales que hoy (no revela estado), salvo que la contraseña sea correcta, caso en que se responde con un código distinto `EMAIL_NOT_VERIFIED` para poder ofrecer "Reenviar correo". (Decisión mía: la contraseña correcta ya prueba que es el dueño de la cuenta, así que no hay filtración.)
- Auditoría: `signup`, `email_verified`, `password_reset_requested`, `password_reset` (sin tokens ni contraseñas).

## 7. Frontend
- `/registro`: formulario (nombre, correo, contraseña con la guía de requisitos existente, tipo de cuenta como tres opciones; para veterinario aparecen nombre profesional y clínica). Al enviar: pantalla "Revisa tu correo".
- `/verificar/[token]`: página pública que hace el POST y muestra "Cuenta activada" con enlace a login, o "Enlace inválido o vencido" con opción de pedir otro.
- `/olvide-contrasena` (pide correo, mensaje neutro) y `/restablecer/[token]` (contraseña nueva + confirmación).
- Login: enlaces "Crear cuenta" y "Olvidé mi contraseña"; si llega `EMAIL_NOT_VERIFIED`, botón "Reenviar correo".
- Las cuatro rutas son públicas (no están en el matcher del middleware), con `referrer: no-referrer` y `noindex` como la página de invitación.
- Un veterinario sin verificar ve un aviso "Tu cuenta está en revisión" en "Mis pacientes" (hoy muestra "suspendida").

## 8. Correos (Resend)
- Adaptador nuevo `mailer.Resend` (librería `resend-go/v4`), elegido en `mailer.FromConfig` cuando hay `RESEND_API_KEY`; si no, SMTP o log. `RESEND_FROM` por defecto `onboarding@resend.dev`.
- Con el remitente de prueba solo se entrega a `sayagowilson92@gmail.com` hasta verificar un dominio en Resend; pasar a un dominio propio cambia solo `RESEND_FROM`.
- Enlaces con `FRONTEND_BASE_URL` (misma variable que ya usan las invitaciones).
- Cuatro correos: verificar correo, "ya tienes cuenta", restablecer contraseña, contraseña cambiada (aviso de seguridad). Texto y HTML en español, sin el token en logs.

## 8b. Cuentas inactivas que no son autoregistradas (llamada mía)
`signup_state = pending_email` identifica solo las cuentas autoregistradas sin verificar. Cualquier otra cuenta inactiva (paseador invitado que no aceptó, o cuenta desactivada por un admin) es "inactiva ajena":
- `signup` y `forgot-password` con ese correo: responden el mismo `202` y **no envían nada** (ni "ya tienes cuenta", ni reenvío de invitación). El paseador invitado sigue usando su enlace de invitación (o pide al dueño que lo renueve).
- "Ya tienes cuenta" y el reenvío de verificación solo salen para cuentas activas o `pending_email`.
- La renovación de invitaciones (`RenewPendingInvitation`) solo aplica a paseadores inactivos con `signup_state` distinto de `pending_email`.

## 8c. Lanzamiento sin dominio (llamada mía)
Se agrega `SIGNUP_ENABLED` (variable de entorno del backend, por defecto `false`). Apagado: los endpoints `signup`, `verify-email` y `resend-verification` responden 404 y el frontend oculta "Crear cuenta" (lee un campo público `signupEnabled` de `GET /v1/public/config`, o el que ya exista para ajustes públicos). `forgot-password`/`reset-password` no dependen del flag. Se enciende al verificar un dominio en Resend. Ningún correo real va en código ni en pruebas.

## 9. Choque con invitaciones de paseador
Si un dueño invita a un correo que ya tiene cuenta de paseador (autoregistrada o no), se usa esa cuenta y se le da el acceso directamente (aviso en campana), sin crear otra ni enviar enlace de contraseña. Si la cuenta es de paseador pero está pendiente de verificación, la invitación espera: el acceso queda concedido y el paseador lo verá al activar la cuenta. Si el correo es de otro tipo, 409 como hoy.

## 10. Restricciones
- Cuentas existentes y flujos del admin ("Nuevo usuario") no cambian.
- Un correo = un tipo de cuenta; el registro nunca crea cuentas de admin ni asigna roles.
- Los secretos (API key) solo por entorno.
- Un solo cambio de esquema (migración 000024).

## 11. Enfoques considerados
1. Enlace de un solo uso (elegido por defecto): reutiliza el patrón de invitaciones, sin pantallas extra para teclear códigos.
2. Código de 6 dígitos: cómodo en móvil pero exige limitar intentos y más pantallas.
3. Verificación solo para algunos tipos: descartado, riesgo de cuentas falsas en todos los tipos.

## 12. Para quien construya
- Hash del token, expiración, un solo uso y revocación del anterior: copiar el patrón de `account_invitations`/`invitationstore`.
- La cuenta pendiente reutiliza `active=false`; el cuidado está en no reactivar cuentas desactivadas por un admin (por eso `signup_state`).
- Respuestas idénticas y de tiempo parecido exista o no el correo (enviar el correo de forma asíncrona o con el mismo camino de código).
- El orden de pruebas debe cubrir: correo existente (mismo 202), token reutilizado, token vencido, usuario desactivado por admin que usa un enlace viejo, contraseña débil, 429.
