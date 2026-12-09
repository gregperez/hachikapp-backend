# Largo mínimo de contraseña configurable — diseño corto

Aprobado por el usuario el 2026-12-09 (con el valor por defecto fijado por él en 8).

## Por qué
El largo mínimo (15) está fijo en código, en backend y frontend. El administrador quiere cambiarlo desde Ajustes y que todo lugar donde se crean contraseñas se adapte.

## Objetivos
- Ajuste "Largo mínimo de contraseña" en Ajustes → General, rige de inmediato (sin redeploy).
- Todo lugar donde se crea/cambia una contraseña usa el valor: registro, restablecer, aceptar invitación, admin crea usuario, cambio de contraseña en el perfil, primer admin. Frontend: `/registro`, `/restablecer`, `/invitacion`, perfil, usuarios.
## No-objetivos
Otras reglas (mayúsculas, símbolos), lista de bloqueo, máximo (128 fijo).

## Enfoque
- Columna `app_settings.password_min_length smallint NULL` (migración 000026), CHECK entre 8 y 64. `NULL` = valor por defecto **8 (decisión del usuario; hoy es 15)**. Rango permitido 8–64.
- Mismo patrón que el interruptor de registro: valor efectivo en `GET /v1/settings` (siempre presente), `PUT` sin la clave conserva el valor guardado, la API nunca vuelve a NULL, auditoría con el nombre `passwordMinLength` cada vez que cambia el valor guardado, versión/permiso existentes.
- Backend: `domain.ValidatePasswordMin(ctx, password, minRunes, blocklist, terms...)`; los 6 puntos de creación leen el mínimo en cada petición vía `ports.PasswordPolicy{ MinLength(ctx) int }` (implementado por `SettingsService`; ante error de lectura usa el valor por defecto 8).
- `GET /v1/public/config` suma `passwordMinLength` (entero efectivo; sigue `no-store`). Frontend: `PasswordPolicy`/`visiblePasswordChecks` reciben el mínimo (no más 15 fijo); las páginas lo leen de la config pública (si no se puede leer, usan 8; el servidor igual decide con un 422).
- Cuentas existentes: sin cambio; el nuevo largo aplica solo al crear/cambiar contraseña.
## Decisiones mías (revisables)
Rango 8–64; fallback 8 ante error de lectura; `PUT` omite la clave si no cambió (frontend envía solo si cambió).
## Riesgo señalado al usuario
Bajar el valor por defecto de 15 a 8 reduce la política actual para todos al desplegar (hasta que un admin suba el valor).
