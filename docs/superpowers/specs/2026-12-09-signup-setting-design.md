# Interruptor de registro público en Ajustes — diseño corto

Aprobado por el usuario el 2026-12-09.

## Por qué
Hoy `SIGNUP_ENABLED` se lee una vez al arrancar: abrir o cerrar el registro exige cambiar una variable de entorno y redeployar. El administrador quiere un check en Ajustes → General.

## Objetivos
- Un check "Permitir que cualquiera cree su cuenta" en `/dashboard/settings/general`; el cambio rige de inmediato (sin redeploy).
- Reutilizar la fila única `app_settings` (versionada, permiso `SETTINGS`, auditoría).
## No-objetivos
- Nada de Resend/dominio en pantalla; otros ajustes sin cambios; no se toca forgot/reset-password (siguen siempre activas).

## Enfoque elegido (único razonable)
- Columna `app_settings.signup_enabled boolean NULL` (migración 000025). `NULL` = "sigue `SIGNUP_ENABLED`" (despliegues actuales no cambian). Una vez que un admin guarda, la base manda. La variable de entorno queda como valor inicial por defecto.
- Valor efectivo = columna si no es NULL, si no `SIGNUP_ENABLED`. El admin ve (`GET /v1/settings`) y envía (`PUT`) un `signupEnabled` booleano efectivo. `PUT` sin la clave conserva el valor actual (clientes antiguos no lo pisan). Nunca vuelve a NULL por la API.
- Las rutas de registro/verificación/reenvío y `GET /v1/public/config` consultan el valor efectivo en cada petición (una fila). Si la lectura falla, falla cerrado (false).
- Auditoría: el campo `signupEnabled` aparece en la lista de campos cambiados (nunca valores), solo si el valor efectivo cambió.
- Quién puede cambiarlo: quien ya puede actualizar ajustes (guard existente).
- Frontend: check en la pantalla General con nota: "Sin un dominio verificado en Resend, solo recibe correos el dueño de la cuenta de Resend."

## Decisiones mías (revisables)
- Falla cerrado ante error de lectura; `NULL` sigue la variable de entorno; `PUT` sin clave conserva.
