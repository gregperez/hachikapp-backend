package services

import "github.com/gregperez/hachikapp-backend/internal/core/domain"

// Account emails for self-registration and password recovery. The link only
// travels in the body (never the subject), and the shared layout escapes the
// user's name in the HTML part.

// RenderVerifyEmail asks a new account to confirm its email address.
func RenderVerifyEmail(to, name, link string) domain.Email {
	return renderAccountEmail(to, "Confirma tu correo en Hachikapp", emailView{
		Greeting:    greetingFor(name),
		Main:        "Gracias por crear tu cuenta en Hachikapp. Confirma tu correo para activarla.",
		Tip:         "El enlace vence en 24 horas y sirve una sola vez. Si no creaste esta cuenta, ignora este correo.",
		PetURL:      link,
		ButtonLabel: "Confirmar mi correo",
	})
}

// RenderAccountExists tells the owner of an existing account that someone
// tried to sign up with their email, pointing to password recovery.
func RenderAccountExists(to, name, recoverLink string) domain.Email {
	return renderAccountEmail(to, "Ya tienes una cuenta en Hachikapp", emailView{
		Greeting:    greetingFor(name),
		Main:        "Alguien intentó crear una cuenta con este correo, pero ya tienes una cuenta en Hachikapp.",
		Tip:         "Si fuiste tú y no recuerdas tu contraseña, puedes restablecerla. Si no fuiste tú, ignora este correo: tu cuenta sigue segura.",
		PetURL:      recoverLink,
		ButtonLabel: "Recuperar mi contraseña",
	})
}

// RenderPasswordReset sends the password reset link.
func RenderPasswordReset(to, name, link string) domain.Email {
	return renderAccountEmail(to, "Restablece tu contraseña de Hachikapp", emailView{
		Greeting:    greetingFor(name),
		Main:        "Recibimos una solicitud para restablecer la contraseña de tu cuenta de Hachikapp.",
		Tip:         "El enlace vence en 1 hora y sirve una sola vez. Si no lo pediste, ignora este correo: tu contraseña no cambiará.",
		PetURL:      link,
		ButtonLabel: "Crear nueva contraseña",
	})
}

// RenderPasswordChanged is the security notice sent after a password change.
// It carries no link, so it cannot be used for phishing look-alikes.
func RenderPasswordChanged(to, name string) domain.Email {
	return renderAccountEmail(to, "Tu contraseña de Hachikapp cambió", emailView{
		Greeting: greetingFor(name),
		Main:     "La contraseña de tu cuenta de Hachikapp acaba de cambiar y cerramos las sesiones abiertas.",
		Tip:      "Si fuiste tú, no necesitas hacer nada. Si no fuiste tú, usa \"Olvidé mi contraseña\" en la página de inicio de sesión para recuperar tu cuenta.",
	})
}

func renderAccountEmail(to, subject string, v emailView) domain.Email {
	v.Simple = true
	text := renderSimpleText(v)
	return domain.Email{
		To:      to,
		Subject: subject,
		Text:    text,
		HTML:    renderHTML(emailTemplate, v, text),
	}
}
