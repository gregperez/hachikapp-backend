package services

import (
	"errors"
	"html/template"
	"strings"
	"testing"
	"time"

	"github.com/gregperez/hachikapp-backend/internal/core/domain"
)

func santiago(t *testing.T) *time.Location {
	t.Helper()
	loc, err := time.LoadLocation("America/Santiago")
	if err != nil {
		t.Fatalf("load tz: %v", err)
	}
	return loc
}

func baseDelivery(kind domain.NotificationKind) domain.Delivery {
	return domain.Delivery{
		ID:        "d1",
		ToEmail:   "ana@example.com",
		OwnerName: "Ana María Pérez",
		Notification: domain.Notification{
			ID:    "n1",
			PetID: "pet-9",
			Kind:  kind,
			Payload: domain.NotificationPayload{
				PetName:   "Luna",
				TagCode:   "ABC123",
				ScannedAt: time.Date(2026, 10, 23, 15, 4, 0, 0, time.UTC),
				Device:    "ios",
			},
		},
	}
}

func TestRenderScanEmail(t *testing.T) {
	d := baseDelivery(domain.NotificationTagScanned)
	d.Notification.Payload.Location = &domain.ScanLocation{Lat: -33.45, Lng: -70.66, AccuracyM: 20, At: d.Notification.Payload.ScannedAt}
	d.Notification.Payload.Message = &domain.TagMessageSummary{Body: "La encontré en la plaza", FinderName: "Pedro", FinderPhone: "+56912345678"}
	d.Notification.Payload.PhoneRevealed = true

	m := RenderNotificationEmail(d, "https://app.hachikapp.cl", santiago(t))

	if m.To != "ana@example.com" {
		t.Fatalf("To = %q", m.To)
	}
	if m.Subject != "Alguien escaneó el Hachikapp Tag de Luna" {
		t.Fatalf("Subject = %q", m.Subject)
	}
	link := "https://app.hachikapp.cl/dashboard/pets/pet-9"
	maps := "https://maps.google.com/?q=-33.450000,-70.660000"
	for name, body := range map[string]string{"text": m.Text, "html": m.HTML} {
		for _, want := range []string{
			"Hola Ana:", "Luna", "23/10/2026 a las 12:04", "un iPhone o iPad", maps,
			"La encontré en la plaza", "Pedro", "56912345678", "Compartieron su ubicación (precisión aproximada de 20 m).",
			"También vio tu número de teléfono.", link, "Si fuiste tú, puedes ignorar este correo.",
		} {
			if !strings.Contains(body, want) {
				t.Errorf("%s missing %q\n%s", name, want, body)
			}
		}
	}
	if strings.Contains(m.Text, "María") || strings.Contains(m.HTML, "María") {
		t.Error("greeting must use first name only")
	}
	if !strings.Contains(m.HTML, "Ver en Hachikapp") {
		t.Error("html missing button text")
	}
	if strings.Contains(m.HTML, "tel:") {
		t.Error("finder phone must not be a link")
	}
	for _, c := range []string{"#faf5e9", "#2f3933", "#385d50", "#624536", "560px"} {
		if !strings.Contains(m.HTML, c) {
			t.Errorf("html missing style %s", c)
		}
	}
}

func TestRenderScanEmailMinimal(t *testing.T) {
	d := baseDelivery(domain.NotificationTagScanned)
	d.OwnerName = "  "
	d.Notification.Payload.Device = "other"
	m := RenderNotificationEmail(d, "https://x.test", santiago(t))
	if !strings.Contains(m.Text, "Hola:") || !strings.Contains(m.HTML, "Hola:") {
		t.Errorf("empty name greeting wrong: %q", m.Text)
	}
	if strings.Contains(m.Text, "maps.google.com") || strings.Contains(m.Text, "teléfono") {
		t.Error("must not render absent location/phone")
	}
	if !strings.Contains(m.Text, "otro dispositivo") {
		t.Error("device other missing")
	}
	for dev, want := range map[string]string{"android": "un Android", "desktop": "un computador"} {
		d.Notification.Payload.Device = dev
		if got := RenderNotificationEmail(d, "https://x.test", santiago(t)).Text; !strings.Contains(got, want) {
			t.Errorf("%s: missing %q", dev, want)
		}
	}
}

func TestRenderEscapesFinderContent(t *testing.T) {
	d := baseDelivery(domain.NotificationFinderMessage)
	d.Notification.Payload.Message = &domain.TagMessageSummary{
		Body: "<script>alert(1)</script>", FinderName: "<b>Eve</b>", FinderPhone: "\"><img src=x>",
	}
	d.Notification.Payload.PetName = "<i>Luna</i>"
	m := RenderNotificationEmail(d, "https://x.test", santiago(t))
	if !strings.Contains(m.HTML, "&lt;script&gt;") {
		t.Errorf("html not escaped: %s", m.HTML)
	}
	for _, bad := range []string{"<script>", "<b>Eve", "<img", "<i>Luna"} {
		if strings.Contains(m.HTML, bad) {
			t.Errorf("html contains raw %q", bad)
		}
	}
}

func TestRenderSubjectsByKind(t *testing.T) {
	cases := map[domain.NotificationKind]string{
		domain.NotificationTagScanned:     "Alguien escaneó el Hachikapp Tag de Luna",
		domain.NotificationFinderMessage:  "Luna: te dejaron un mensaje",
		domain.NotificationLocationShared: "Luna: compartieron su ubicación",
		domain.NotificationPhoneRevealed:  "Luna: alguien vio tu número",
	}
	for kind, want := range cases {
		m := RenderNotificationEmail(baseDelivery(kind), "https://x.test", santiago(t))
		if m.Subject != want {
			t.Errorf("%s: subject = %q, want %q", kind, m.Subject, want)
		}
		if !strings.Contains(m.Text, "23/10/2026 a las 12:04") {
			t.Errorf("%s: missing scan time", kind)
		}
	}
}

func TestRenderNilLocationFallsBackToUTC(t *testing.T) {
	m := RenderNotificationEmail(baseDelivery(domain.NotificationTagScanned), "https://x.test", nil)
	if !strings.Contains(m.Text, "23/10/2026 a las 15:04") {
		t.Errorf("text = %s", m.Text)
	}
}

func TestRenderHTMLFallbackOnTemplateError(t *testing.T) {
	bad := template.Must(template.New("bad").Funcs(template.FuncMap{"boom": func() (string, error) { return "", errors.New("boom") }}).Parse(`{{boom}}`))
	text := "Hola <Ana>: & más"
	got := renderHTML(bad, emailView{}, text)
	if !strings.Contains(got, "Hola &lt;Ana&gt;: &amp; más") || !strings.Contains(got, "<pre") {
		t.Errorf("fallback = %q", got)
	}
}

func TestRenderOmitsEmptyFinderFieldsAndZeroAccuracy(t *testing.T) {
	d := baseDelivery(domain.NotificationFinderMessage)
	d.Notification.Payload.Message = &domain.TagMessageSummary{Body: "Hola"}
	d.Notification.Payload.Location = &domain.ScanLocation{Lat: 1, Lng: 2}
	m := RenderNotificationEmail(d, "https://x.test", santiago(t))
	for name, s := range map[string]string{"text": m.Text, "html": m.HTML} {
		for _, bad := range []string{"Nombre:", "Teléfono:", "precisión"} {
			if strings.Contains(s, bad) {
				t.Errorf("%s contains %q", name, bad)
			}
		}
	}
}

func TestRenderNeutralLocationAndClosingOnlyForScan(t *testing.T) {
	for kind, wantClosing := range map[domain.NotificationKind]bool{
		domain.NotificationTagScanned:     true,
		domain.NotificationFinderMessage:  false,
		domain.NotificationLocationShared: false,
		domain.NotificationPhoneRevealed:  false,
	} {
		d := baseDelivery(kind)
		d.Notification.Payload.Location = &domain.ScanLocation{Lat: 1, Lng: 2}
		m := RenderNotificationEmail(d, "https://x.test", santiago(t))
		for name, s := range map[string]string{"subject": m.Subject, "text": m.Text, "html": m.HTML} {
			for _, bad := range []string{"la encontraron", "encontrarla"} {
				if strings.Contains(s, bad) {
					t.Errorf("%s %s contains gendered %q", kind, name, bad)
				}
			}
		}
		if !strings.Contains(m.Text, "Compartieron su ubicación.") || !strings.Contains(m.HTML, "Compartieron su ubicación.") {
			t.Errorf("%s: missing neutral location line\n%s", kind, m.Text)
		}
		for name, s := range map[string]string{"text": m.Text, "html": m.HTML} {
			if got := strings.Contains(s, "Si fuiste tú, puedes ignorar este correo."); got != wantClosing {
				t.Errorf("%s %s: closing present=%v want %v", kind, name, got, wantClosing)
			}
		}
	}
}

func vaccineDelivery(kind domain.NotificationKind) domain.Delivery {
	return domain.Delivery{
		ID:        "d2",
		ToEmail:   "ana@example.com",
		OwnerName: "Ana María Pérez",
		Notification: domain.Notification{
			ID:    "n2",
			PetID: "pet-9",
			Kind:  kind,
			Payload: domain.NotificationPayload{
				PetName:     "Luna",
				VaccineName: "Antirrábica",
				DueOn:       "2027-03-15",
				AppliedOn:   "2026-03-15",
				Place:       "Clínica Sur",
				VetName:     "Dra. Rojas",
			},
		},
	}
}

func TestRenderVaccineEmails(t *testing.T) {
	cases := []struct {
		kind    domain.NotificationKind
		subject string
		main    string
	}{
		{domain.NotificationVaccineDueSoon, "Luna: en 7 días le toca la vacuna Antirrábica", "En 7 días, el 15 de marzo de 2027, le toca la vacuna Antirrábica a Luna."},
		{domain.NotificationVaccineDue, "Luna: hoy le toca la vacuna Antirrábica", "Hoy, 15 de marzo de 2027, le toca la vacuna Antirrábica a Luna."},
		{domain.NotificationVaccineOverdue, "Luna: la vacuna Antirrábica está pendiente", "La vacuna Antirrábica de Luna estaba programada para el 15 de marzo de 2027 y aún no registras la nueva dosis."},
	}
	for _, tc := range cases {
		m := RenderNotificationEmail(vaccineDelivery(tc.kind), "https://app.hachikapp.cl", santiago(t))
		if m.Subject != tc.subject {
			t.Fatalf("%s subject = %q", tc.kind, m.Subject)
		}
		for name, body := range map[string]string{"text": m.Text, "html": m.HTML} {
			for _, want := range []string{
				"Hola Ana:", tc.main, "Última dosis: 15 de marzo de 2026 en Clínica Sur con Dra. Rojas",
				"Recuerda agendar la hora con su veterinario.", "Ver vacunas", "https://app.hachikapp.cl/dashboard/pets/pet-9#vacunas",
			} {
				if !strings.Contains(body, want) {
					t.Errorf("%s %s missing %q in:\n%s", tc.kind, name, want, body)
				}
			}
			for _, bad := range []string{"Si fuiste tú", "escane", "0001"} {
				if strings.Contains(body, bad) {
					t.Errorf("%s %s should not contain %q", tc.kind, name, bad)
				}
			}
		}
	}
}

func TestRenderVaccineEmailOptionalAndEscaped(t *testing.T) {
	d := vaccineDelivery(domain.NotificationVaccineDue)
	d.Notification.Payload.Place = ""
	d.Notification.Payload.VetName = ""
	m := RenderNotificationEmail(d, "https://app.hachikapp.cl", nil)
	if !strings.Contains(m.Text, "Última dosis: 15 de marzo de 2026\n") {
		t.Fatalf("text = %q", m.Text)
	}
	d.Notification.Payload.VaccineName = "<script>alert(1)</script>"
	d.Notification.Payload.Place = "<b>x</b>"
	m = RenderNotificationEmail(d, "https://app.hachikapp.cl", nil)
	if strings.Contains(m.HTML, "<script>") || strings.Contains(m.HTML, "<b>x</b>") {
		t.Fatalf("html not escaped: %s", m.HTML)
	}
}

func TestRenderVaccineEmailOmitsLastDoseWithoutAppliedOn(t *testing.T) {
	d := vaccineDelivery(domain.NotificationVaccineDue)
	d.Notification.Payload.AppliedOn = ""
	m := RenderNotificationEmail(d, "https://app.hachikapp.cl", nil)
	if strings.Contains(m.Text, "Última dosis") || strings.Contains(m.HTML, "Última dosis") {
		t.Fatalf("unexpected last dose line: %s", m.Text)
	}
}

func accessDelivery(kind domain.NotificationKind, p domain.NotificationPayload) domain.Delivery {
	return domain.Delivery{
		ID: "d1", ToEmail: "to@example.com", OwnerName: "Ana María Pérez",
		Notification: domain.Notification{ID: "n1", PetID: "pet-9", Kind: kind, Payload: p},
	}
}

func TestAccessRequestedEmail_ShowsVetAndClinic(t *testing.T) {
	d := accessDelivery(domain.NotificationAccessRequested, domain.NotificationPayload{
		PetName: "Luna", VetName: "Dra. Vera <Soto>", Clinic: "Clínica Sur",
	})
	m := RenderNotificationEmail(d, "https://app.hachikapp.cl", nil)

	if m.To != "to@example.com" {
		t.Fatalf("To = %q", m.To)
	}
	if m.Subject != "Luna: Dra. Vera <Soto> pide acceso a su ficha" {
		t.Fatalf("Subject = %q", m.Subject)
	}
	link := "https://app.hachikapp.cl/dashboard/pets/pet-9#accesos"
	for name, body := range map[string]string{"text": m.Text, "html": m.HTML} {
		for _, want := range []string{"Hola Ana:", "Luna", "Clínica Sur", "aprobar o rechazar", link, "Revisar solicitud",
			// The owner learns what an approved vet sees.
			"El acceso incluye sus vacunas, desparasitantes e historial médico."} {
			if !strings.Contains(body, want) {
				t.Errorf("%s lacks %q:\n%s", name, want, body)
			}
		}
		// Nothing of the reminder templates.
		for _, unwanted := range []string{"escaneó", "Fue el", "Ver vacunas", "#vacunas", "Última dosis"} {
			if strings.Contains(body, unwanted) {
				t.Errorf("%s has %q:\n%s", name, unwanted, body)
			}
		}
	}
	if !strings.Contains(m.Text, "Dra. Vera <Soto>") {
		t.Errorf("text lacks the vet name:\n%s", m.Text)
	}
	if !strings.Contains(m.HTML, "Dra. Vera &lt;Soto&gt;") || strings.Contains(m.HTML, "<Soto>") {
		t.Errorf("html must escape the vet name:\n%s", m.HTML)
	}
}

func TestAccessRequestedEmail_WithoutClinic(t *testing.T) {
	d := accessDelivery(domain.NotificationAccessRequested, domain.NotificationPayload{PetName: "Luna", VetName: "Dr. Leo"})
	m := RenderNotificationEmail(d, "https://app.hachikapp.cl", nil)
	if strings.Contains(m.Text, " de .") || strings.Contains(m.Text, "()") || !strings.Contains(m.Text, "Dr. Leo pidió acceso") {
		t.Fatalf("text = %s", m.Text)
	}
}

func TestAccessDecidedEmail_ToVet(t *testing.T) {
	approved := RenderNotificationEmail(accessDelivery(domain.NotificationAccessDecided, domain.NotificationPayload{
		PetName: "Luna", Decision: domain.AccessDecisionApproved,
	}), "https://app.hachikapp.cl", nil)
	if approved.Subject != "Aprobaron tu acceso a la ficha de Luna" {
		t.Fatalf("approved subject = %q", approved.Subject)
	}
	for name, body := range map[string]string{"text": approved.Text, "html": approved.HTML} {
		for _, want := range []string{"Hola Ana:", "aprobó tu solicitud de acceso a la ficha de Luna", "https://app.hachikapp.cl/dashboard"} {
			if !strings.Contains(body, want) {
				t.Errorf("approved %s lacks %q:\n%s", name, want, body)
			}
		}
	}

	// A rejection names no pet: the vet learns nothing about a pet it got no access to.
	rejected := RenderNotificationEmail(accessDelivery(domain.NotificationAccessDecided, domain.NotificationPayload{
		Decision: domain.AccessDecisionRejected,
	}), "https://app.hachikapp.cl", nil)
	if rejected.Subject != "Respondieron tu solicitud de acceso" {
		t.Fatalf("rejected subject = %q", rejected.Subject)
	}
	for name, body := range map[string]string{"text": rejected.Text, "html": rejected.HTML} {
		if !strings.Contains(body, "rechazó tu solicitud de acceso") || !strings.Contains(body, "https://app.hachikapp.cl/dashboard") {
			t.Errorf("rejected %s:\n%s", name, body)
		}
		if strings.Contains(body, "/pets/") {
			t.Errorf("rejected %s links a pet:\n%s", name, body)
		}
	}
}

func TestNotificationKindsSendingEmail(t *testing.T) {
	for _, k := range []domain.NotificationKind{
		domain.NotificationTagScanned, domain.NotificationLocationShared, domain.NotificationFinderMessage,
		domain.NotificationPhoneRevealed, domain.NotificationVaccineDueSoon, domain.NotificationVaccineDue,
		domain.NotificationVaccineOverdue, domain.NotificationAccessRequested, domain.NotificationAccessDecided,
	} {
		if !k.SendsEmail() {
			t.Errorf("%s must send email", k)
		}
	}
	if domain.NotificationWalkerComment.SendsEmail() {
		t.Error("walker_comment must be bell only")
	}
}

func dewormingDelivery(kind domain.NotificationKind) domain.Delivery {
	d := vaccineDelivery(kind)
	d.Notification.Payload.VaccineName = ""
	d.Notification.Payload.ProductName = "Antiparasitario interno"
	return d
}

func TestRenderDewormingEmails(t *testing.T) {
	cases := []struct {
		kind    domain.NotificationKind
		subject string
		main    string
	}{
		{domain.NotificationDewormingDueSoon, "Luna: en 7 días le toca desparasitar (Antiparasitario interno)",
			"En 7 días, el 15 de marzo de 2027, le toca desparasitar a Luna con Antiparasitario interno."},
		{domain.NotificationDewormingDue, "Luna: hoy le toca desparasitar (Antiparasitario interno)",
			"Hoy, 15 de marzo de 2027, le toca desparasitar a Luna con Antiparasitario interno."},
		{domain.NotificationDewormingOverdue, "Luna: la desparasitación (Antiparasitario interno) está pendiente",
			"La desparasitación de Luna con Antiparasitario interno estaba programada para el 15 de marzo de 2027 y aún no registras la siguiente."},
	}
	for _, tc := range cases {
		m := RenderNotificationEmail(dewormingDelivery(tc.kind), "https://app.hachikapp.cl", santiago(t))
		if m.Subject != tc.subject {
			t.Fatalf("%s subject = %q", tc.kind, m.Subject)
		}
		if m.To != "ana@example.com" {
			t.Fatalf("%s to = %q", tc.kind, m.To)
		}
		for name, body := range map[string]string{"text": m.Text, "html": m.HTML} {
			for _, want := range []string{
				"Hola Ana:", tc.main, "Última aplicación: 15 de marzo de 2026 en Clínica Sur con Dra. Rojas",
				"Ver desparasitantes", "https://app.hachikapp.cl/dashboard/pets/pet-9#desparasitantes",
			} {
				if !strings.Contains(body, want) {
					t.Errorf("%s %s missing %q in:\n%s", tc.kind, name, want, body)
				}
			}
			for _, bad := range []string{"vacuna", "Vacuna", "#vacunas", "escane", "Si fuiste tú"} {
				if strings.Contains(body, bad) {
					t.Errorf("%s %s should not contain %q:\n%s", tc.kind, name, bad, body)
				}
			}
		}
	}
}

func TestRenderDewormingEmailEscapedAndOptional(t *testing.T) {
	d := dewormingDelivery(domain.NotificationDewormingDue)
	d.Notification.Payload.AppliedOn = ""
	d.Notification.Payload.ProductName = "<script>alert(1)</script>"
	m := RenderNotificationEmail(d, "https://app.hachikapp.cl", nil)
	if strings.Contains(m.HTML, "<script>") {
		t.Fatalf("html not escaped: %s", m.HTML)
	}
	if strings.Contains(m.Text, "Última aplicación") || strings.Contains(m.HTML, "Última aplicación") {
		t.Fatalf("unexpected last application line: %s", m.Text)
	}
}

func TestDewormingNotificationKindsSendEmail(t *testing.T) {
	for _, k := range []domain.NotificationKind{
		domain.NotificationDewormingDueSoon, domain.NotificationDewormingDue, domain.NotificationDewormingOverdue,
	} {
		if !k.SendsEmail() {
			t.Errorf("%s must send email", k)
		}
	}
}
