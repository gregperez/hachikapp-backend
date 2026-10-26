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
}

var emailTemplate = template.Must(template.New("email").Parse(`<!doctype html>
<html lang="es"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width, initial-scale=1"></head>
<body style="margin:0;padding:24px 12px;background:#faf5e9;color:#2f3933;font-family:Helvetica,Arial,sans-serif;font-size:16px;line-height:1.5;">
<div style="max-width:560px;margin:0 auto;background:#ffffff;border-radius:12px;padding:24px;">
<p style="margin:0 0 12px;">{{.Greeting}}</p>
<p style="margin:0 0 12px;">{{.Intro}}</p>
<p style="margin:0 0 12px;color:#624536;">Fue {{.When}}{{if .Device}}, desde {{.Device}}{{end}}.</p>
{{if .HasLocation}}<p style="margin:0 0 12px;">{{.LocationLine}} <a href="{{.MapsURL}}" style="color:#385d50;">Ver en el mapa</a></p>
{{end}}{{if .HasMessage}}<div style="margin:0 0 12px;padding:12px;background:#faf5e9;border-radius:8px;">
<p style="margin:0 0 8px;">{{.Body}}</p>
{{if .FinderName}}<p style="margin:0;color:#624536;">Nombre: {{.FinderName}}</p>
{{end}}{{if .FinderPhone}}<p style="margin:0;color:#624536;">Teléfono: {{.FinderPhone}}</p>
{{end}}
</div>
{{end}}{{if .PhoneLine}}<p style="margin:0 0 12px;">{{.PhoneLine}}</p>
{{end}}<p style="margin:16px 0;"><a href="{{.PetURL}}" style="display:inline-block;background:#385d50;color:#ffffff;text-decoration:none;padding:12px 20px;border-radius:8px;">{{.ButtonLabel}}</a></p>
{{if .Closing}}<p style="margin:0;color:#624536;font-size:14px;">{{.Closing}}</p>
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

func emailSubject(kind domain.NotificationKind, pet, vaccine string) string {
	switch kind {
	case domain.NotificationVaccineDueSoon:
		return pet + ": en 7 días le toca la vacuna " + vaccine
	case domain.NotificationVaccineDue:
		return pet + ": hoy le toca la vacuna " + vaccine
	case domain.NotificationVaccineOverdue:
		return pet + ": la vacuna " + vaccine + " está pendiente"
	case domain.NotificationFinderMessage:
		return pet + ": te dejaron un mensaje"
	case domain.NotificationLocationShared:
		return pet + ": compartieron su ubicación"
	case domain.NotificationPhoneRevealed:
		return pet + ": alguien vio tu número"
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
	if d.Notification.Kind.IsVaccine() {
		return renderVaccineEmail(d, baseURL)
	}
	greeting := "Hola:"
	if first := domain.FirstName(d.OwnerName); first != "" {
		greeting = "Hola " + first + ":"
	}
	v := emailView{
		Greeting:    greeting,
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

	text := renderText(v)
	return domain.Email{
		To:      d.ToEmail,
		Subject: emailSubject(d.Notification.Kind, p.PetName, p.VaccineName),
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

type vaccineEmailView struct {
	Greeting    string
	Main        string
	LastDose    string
	Tip         string
	PetURL      string
	ButtonLabel string
}

var vaccineEmailTemplate = template.Must(template.New("vaccine-email").Parse(`<!doctype html>
<html lang="es"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width, initial-scale=1"></head>
<body style="margin:0;padding:24px 12px;background:#faf5e9;color:#2f3933;font-family:Helvetica,Arial,sans-serif;font-size:16px;line-height:1.5;">
<div style="max-width:560px;margin:0 auto;background:#ffffff;border-radius:12px;padding:24px;">
<p style="margin:0 0 12px;">{{.Greeting}}</p>
<p style="margin:0 0 12px;">{{.Main}}</p>
<p style="margin:0 0 12px;color:#624536;">{{.LastDose}}</p>
<p style="margin:0 0 12px;">{{.Tip}}</p>
<p style="margin:16px 0;"><a href="{{.PetURL}}" style="display:inline-block;background:#385d50;color:#ffffff;text-decoration:none;padding:12px 20px;border-radius:8px;">{{.ButtonLabel}}</a></p>
</div></body></html>
`))

func renderVaccineEmail(d domain.Delivery, baseURL string) domain.Email {
	p := d.Notification.Payload
	greeting := "Hola:"
	if first := domain.FirstName(d.OwnerName); first != "" {
		greeting = "Hola " + first + ":"
	}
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
	last := "Última dosis: " + longDateES(p.AppliedOn)
	if p.Place != "" {
		last += " en " + p.Place
	}
	if p.VetName != "" {
		last += " con " + p.VetName
	}
	v := vaccineEmailView{
		Greeting:    greeting,
		Main:        main,
		LastDose:    last,
		Tip:         "Recuerda agendar la hora con su veterinario.",
		PetURL:      baseURL + "/dashboard/pets/" + d.Notification.PetID + "#vacunas",
		ButtonLabel: "Ver vacunas",
	}
	text := v.Greeting + "\n\n" + v.Main + "\n\n" + v.LastDose + "\n\n" + v.Tip + "\n\n" + v.ButtonLabel + ": " + v.PetURL + "\n"
	var buf bytes.Buffer
	html := ""
	if err := vaccineEmailTemplate.Execute(&buf, v); err != nil || buf.Len() == 0 {
		html = `<pre style="font-family:inherit;white-space:pre-wrap">` + template.HTMLEscapeString(text) + `</pre>`
	} else {
		html = buf.String()
	}
	return domain.Email{
		To:      d.ToEmail,
		Subject: emailSubject(d.Notification.Kind, p.PetName, p.VaccineName),
		Text:    text,
		HTML:    html,
	}
}
