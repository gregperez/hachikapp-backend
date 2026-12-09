package services

import (
	"bytes"
	"fmt"
	"html/template"
	"strings"
	"time"

	"github.com/gregperez/hachikapp-backend/internal/core/domain"
)

type emailView struct {
	Greeting     string
	Intro        string
	When         string
	Device       string
	HasLocation  bool
	MapsURL      string
	HasMessage   bool
	Body         string
	FinderName   string
	FinderPhone  string
	PhoneLine    string
	PetURL       string
	Closing      string
	ButtonLabel  string
	LocationLine string

	// Simple selects the short layout (Main, optional LastDose and Tip) used by
	// vaccine and deworming reminders, access notices and account emails. An empty PetURL
	// omits the button.
	Simple   bool
	Main     string
	LastDose string
	Tip      string
}

var emailTemplate = template.Must(template.New("email").Parse(`<!doctype html>
<html lang="es"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width, initial-scale=1"></head>
<body style="margin:0;padding:24px 12px;background:#faf5e9;color:#2f3933;font-family:Helvetica,Arial,sans-serif;font-size:16px;line-height:1.5;">
<div style="max-width:560px;margin:0 auto;background:#ffffff;border-radius:12px;padding:24px;">
<p style="margin:0 0 12px;">{{.Greeting}}</p>
{{if .Simple}}<p style="margin:0 0 12px;">{{.Main}}</p>
{{if .LastDose}}<p style="margin:0 0 12px;color:#624536;">{{.LastDose}}</p>
{{end}}{{if .Tip}}<p style="margin:0 0 12px;">{{.Tip}}</p>
{{end}}{{else}}<p style="margin:0 0 12px;">{{.Intro}}</p>
<p style="margin:0 0 12px;color:#624536;">Fue {{.When}}{{if .Device}}, desde {{.Device}}{{end}}.</p>
{{if .HasLocation}}<p style="margin:0 0 12px;">{{.LocationLine}} <a href="{{.MapsURL}}" style="color:#385d50;">Ver en el mapa</a></p>
{{end}}{{if .HasMessage}}<div style="margin:0 0 12px;padding:12px;background:#faf5e9;border-radius:8px;">
<p style="margin:0 0 8px;">{{.Body}}</p>
{{if .FinderName}}<p style="margin:0;color:#624536;">Nombre: {{.FinderName}}</p>
{{end}}{{if .FinderPhone}}<p style="margin:0;color:#624536;">Teléfono: {{.FinderPhone}}</p>
{{end}}
</div>
{{end}}{{if .PhoneLine}}<p style="margin:0 0 12px;">{{.PhoneLine}}</p>
{{end}}{{end}}{{if .PetURL}}<p style="margin:16px 0;"><a href="{{.PetURL}}" style="display:inline-block;background:#385d50;color:#ffffff;text-decoration:none;padding:12px 20px;border-radius:8px;">{{.ButtonLabel}}</a></p>
{{end}}{{if .Closing}}<p style="margin:0;color:#624536;font-size:14px;">{{.Closing}}</p>
{{end}}</div></body></html>
`))

func deviceLabel(code string) string {
	switch code {
	case "ios":
		return "un iPhone o iPad"
	case "android":
		return "un Android"
	case "desktop":
		return "un computador"
	case "other":
		return "otro dispositivo"
	}
	return ""
}

func emailSubject(kind domain.NotificationKind, p domain.NotificationPayload) string {
	pet, vaccine, vet, decision := p.PetName, p.VaccineName, p.VetName, p.Decision
	switch kind {
	case domain.NotificationVaccineDueSoon:
		return pet + ": en 7 días le toca la vacuna " + vaccine
	case domain.NotificationVaccineDue:
		return pet + ": hoy le toca la vacuna " + vaccine
	case domain.NotificationVaccineOverdue:
		return pet + ": la vacuna " + vaccine + " está pendiente"
	case domain.NotificationDewormingDueSoon:
		return pet + ": en 7 días le toca desparasitar (" + p.ProductName + ")"
	case domain.NotificationDewormingDue:
		return pet + ": hoy le toca desparasitar (" + p.ProductName + ")"
	case domain.NotificationDewormingOverdue:
		return pet + ": la desparasitación (" + p.ProductName + ") está pendiente"
	case domain.NotificationFinderMessage:
		return pet + ": te dejaron un mensaje"
	case domain.NotificationLocationShared:
		return pet + ": compartieron su ubicación"
	case domain.NotificationPhoneRevealed:
		return pet + ": alguien vio tu número"
	case domain.NotificationAccessRequested:
		return pet + ": " + vet + " pide acceso a su ficha"
	case domain.NotificationAccessDecided:
		if decision == domain.AccessDecisionRejected {
			return "Respondieron tu solicitud de acceso"
		}
		return "Aprobaron tu acceso a la ficha de " + pet
	default:
		return "Alguien escaneó el Hachikapp Tag de " + pet
	}
}

// RenderNotificationEmail builds the plain text and HTML email for a delivery.
// baseURL must not end with a slash; a nil loc renders times in UTC.
func RenderNotificationEmail(d domain.Delivery, baseURL string, loc *time.Location) domain.Email {
	if loc == nil {
		loc = time.UTC
	}
	p := d.Notification.Payload
	switch {
	case d.Notification.Kind.IsVaccine():
		return renderVaccineEmail(d, baseURL)
	case d.Notification.Kind.IsDeworming():
		return renderDewormingEmail(d, baseURL)
	case d.Notification.Kind == domain.NotificationAccessRequested, d.Notification.Kind == domain.NotificationAccessDecided:
		return renderAccessEmail(d, baseURL)
	}
	v := emailView{
		Greeting:    greetingFor(d.OwnerName),
		Intro:       fmt.Sprintf("alguien encontró a %s y escaneó su placa.", p.PetName),
		When:        "el " + p.ScannedAt.In(loc).Format("02/01/2006") + " a las " + p.ScannedAt.In(loc).Format("15:04"),
		Device:      deviceLabel(p.Device),
		PetURL:      baseURL + "/dashboard/pets/" + d.Notification.PetID,
		ButtonLabel: "Ver en Hachikapp",
	}
	v.Intro = capitalizeFirst(v.Intro)
	if d.Notification.Kind == domain.NotificationTagScanned {
		v.Closing = "Si fuiste tú, puedes ignorar este correo."
	}
	if p.Location != nil {
		v.HasLocation = true
		v.MapsURL = fmt.Sprintf("https://maps.google.com/?q=%.6f,%.6f", p.Location.Lat, p.Location.Lng)
		v.LocationLine = "Compartieron su ubicación."
		if p.Location.AccuracyM > 0 {
			v.LocationLine = fmt.Sprintf("Compartieron su ubicación (precisión aproximada de %d m).", p.Location.AccuracyM)
		}
	}
	if p.Message != nil {
		v.HasMessage = true
		v.Body = p.Message.Body
		v.FinderName = p.Message.FinderName
		v.FinderPhone = p.Message.FinderPhone
	}
	if p.PhoneRevealed {
		v.PhoneLine = "También vio tu número de teléfono."
	}

	return assembleEmail(d, v, renderText(v))
}

func greetingFor(ownerName string) string {
	if first := domain.FirstName(ownerName); first != "" {
		return "Hola " + first + ":"
	}
	return "Hola:"
}

// assembleEmail renders the shared layout for v and wraps it with the
// recipient and subject.
func assembleEmail(d domain.Delivery, v emailView, text string) domain.Email {
	p := d.Notification.Payload
	return domain.Email{
		To:      d.ToEmail,
		Subject: emailSubject(d.Notification.Kind, p),
		Text:    text,
		HTML:    renderHTML(emailTemplate, v, text),
	}
}

// renderHTML executes tpl; if that fails or yields nothing it falls back to
// the escaped text part so the email always carries its content.
func renderHTML(tpl *template.Template, v emailView, text string) string {
	var buf bytes.Buffer
	if err := tpl.Execute(&buf, v); err != nil || buf.Len() == 0 {
		return `<pre style="font-family:inherit;white-space:pre-wrap">` + template.HTMLEscapeString(text) + `</pre>`
	}
	return buf.String()
}

func capitalizeFirst(s string) string {
	if s == "" {
		return s
	}
	r := []rune(s)
	return strings.ToUpper(string(r[0])) + string(r[1:])
}

func renderText(v emailView) string {
	var b strings.Builder
	b.WriteString(v.Greeting + " " + lowerFirst(v.Intro) + "\n\n")
	b.WriteString("Fue " + v.When)
	if v.Device != "" {
		b.WriteString(", desde " + v.Device)
	}
	b.WriteString(".\n\n")
	if v.HasLocation {
		b.WriteString(v.LocationLine + "\n" + v.MapsURL + "\n\n")
	}
	if v.HasMessage {
		b.WriteString(v.Body + "\n")
		if v.FinderName != "" {
			b.WriteString("Nombre: " + v.FinderName + "\n")
		}
		if v.FinderPhone != "" {
			b.WriteString("Teléfono: " + v.FinderPhone + "\n")
		}
		b.WriteString("\n")
	}
	if v.PhoneLine != "" {
		b.WriteString(v.PhoneLine + "\n\n")
	}
	b.WriteString(v.ButtonLabel + ": " + v.PetURL + "\n")
	if v.Closing != "" {
		b.WriteString("\n" + v.Closing + "\n")
	}
	return b.String()
}

func lowerFirst(s string) string {
	if s == "" {
		return s
	}
	r := []rune(s)
	return strings.ToLower(string(r[0])) + string(r[1:])
}

var spanishMonths = [...]string{"enero", "febrero", "marzo", "abril", "mayo", "junio", "julio",
	"agosto", "septiembre", "octubre", "noviembre", "diciembre"}

// longDateES turns "YYYY-MM-DD" into "15 de marzo de 2027". Unparseable input
// is returned unchanged.
func longDateES(iso string) string {
	t, err := time.Parse("2006-01-02", iso)
	if err != nil {
		return iso
	}
	return fmt.Sprintf("%d de %s de %d", t.Day(), spanishMonths[t.Month()-1], t.Year())
}

func renderVaccineEmail(d domain.Delivery, baseURL string) domain.Email {
	p := d.Notification.Payload
	due := longDateES(p.DueOn)
	var main string
	switch d.Notification.Kind {
	case domain.NotificationVaccineDueSoon:
		main = fmt.Sprintf("En 7 días, el %s, le toca la vacuna %s a %s.", due, p.VaccineName, p.PetName)
	case domain.NotificationVaccineDue:
		main = fmt.Sprintf("Hoy, %s, le toca la vacuna %s a %s.", due, p.VaccineName, p.PetName)
	default:
		main = fmt.Sprintf("La vacuna %s de %s estaba programada para el %s y aún no registras la nueva dosis.", p.VaccineName, p.PetName, due)
	}
	last := ""
	if p.AppliedOn != "" {
		last = "Última dosis: " + longDateES(p.AppliedOn)
		if p.Place != "" {
			last += " en " + p.Place
		}
		if p.VetName != "" {
			last += " con " + p.VetName
		}
	}
	v := emailView{
		Greeting:    greetingFor(d.OwnerName),
		Simple:      true,
		Main:        main,
		LastDose:    last,
		Tip:         "Recuerda agendar la hora con su veterinario.",
		PetURL:      baseURL + "/dashboard/pets/" + d.Notification.PetID + "#vacunas",
		ButtonLabel: "Ver vacunas",
	}
	return assembleEmail(d, v, renderSimpleText(v))
}

// renderDewormingEmail is the vaccine reminder's twin for a deworming: it
// names the product and links the pet's #desparasitantes section.
func renderDewormingEmail(d domain.Delivery, baseURL string) domain.Email {
	p := d.Notification.Payload
	due := longDateES(p.DueOn)
	var main string
	switch d.Notification.Kind {
	case domain.NotificationDewormingDueSoon:
		main = fmt.Sprintf("En 7 días, el %s, le toca desparasitar a %s con %s.", due, p.PetName, p.ProductName)
	case domain.NotificationDewormingDue:
		main = fmt.Sprintf("Hoy, %s, le toca desparasitar a %s con %s.", due, p.PetName, p.ProductName)
	default:
		main = fmt.Sprintf("La desparasitación de %s con %s estaba programada para el %s y aún no registras la siguiente.", p.PetName, p.ProductName, due)
	}
	v := emailView{
		Greeting:    greetingFor(d.OwnerName),
		Simple:      true,
		Main:        main,
		LastDose:    lastApplication(p),
		Tip:         "Cuando la apliques, regístrala en su ficha para que te avisemos de la siguiente.",
		PetURL:      baseURL + "/dashboard/pets/" + d.Notification.PetID + "#desparasitantes",
		ButtonLabel: "Ver desparasitantes",
	}
	return assembleEmail(d, v, renderSimpleText(v))
}

// lastApplication is the "Última aplicación" line of a deworming reminder,
// empty without an application date.
func lastApplication(p domain.NotificationPayload) string {
	if p.AppliedOn == "" {
		return ""
	}
	last := "Última aplicación: " + longDateES(p.AppliedOn)
	if p.Place != "" {
		last += " en " + p.Place
	}
	if p.VetName != "" {
		last += " con " + p.VetName
	}
	return last
}

// renderAccessEmail tells an owner about a vet's request (with the vet's name
// and clinic, so the owner can judge it, spec 12.2, and what the access lets
// the vet see) or a vet about the owner's answer. A rejection names no pet: the vet got no access to it.
func renderAccessEmail(d domain.Delivery, baseURL string) domain.Email {
	p := d.Notification.Payload
	v := emailView{Greeting: greetingFor(d.OwnerName), Simple: true}
	if d.Notification.Kind == domain.NotificationAccessRequested {
		who := p.VetName
		if p.Clinic != "" {
			who += " de " + p.Clinic
		}
		v.Main = fmt.Sprintf("%s pidió acceso a la ficha de %s. El acceso incluye sus vacunas, desparasitantes e historial médico.", who, p.PetName)
		v.Tip = "Desde la ficha puedes aprobar o rechazar la solicitud. Si no conoces a este veterinario, recházala."
		v.PetURL = baseURL + "/dashboard/pets/" + d.Notification.PetID + "#accesos"
		v.ButtonLabel = "Revisar solicitud"
		return assembleEmail(d, v, renderSimpleText(v))
	}
	if p.Decision == domain.AccessDecisionRejected {
		v.Main = "El dueño de la mascota rechazó tu solicitud de acceso."
	} else {
		v.Main = fmt.Sprintf("Su dueño aprobó tu solicitud de acceso a la ficha de %s.", p.PetName)
		v.Tip = "Ya la encuentras en Mis pacientes."
	}
	v.PetURL = baseURL + "/dashboard"
	v.ButtonLabel = "Ir a Hachikapp"
	return assembleEmail(d, v, renderSimpleText(v))
}

func renderSimpleText(v emailView) string {
	text := v.Greeting + "\n\n" + v.Main + "\n\n"
	if v.LastDose != "" {
		text += v.LastDose + "\n\n"
	}
	if v.Tip != "" {
		text += v.Tip + "\n\n"
	}
	if v.PetURL == "" {
		return text
	}
	return text + v.ButtonLabel + ": " + v.PetURL + "\n"
}
