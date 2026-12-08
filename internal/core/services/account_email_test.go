package services

import (
	"strings"
	"testing"

	"github.com/gregperez/hachikapp-backend/internal/core/domain"
)

const accountEmailTo = "persona@example.test"

func checkAccountEmail(t *testing.T, name string, e domain.Email, link string) {
	t.Helper()
	if e.To != accountEmailTo {
		t.Fatalf("%s: to=%q", name, e.To)
	}
	if e.Subject == "" || e.Text == "" || e.HTML == "" {
		t.Fatalf("%s: empty part %+v", name, e)
	}
	if link != "" {
		if strings.Contains(e.Subject, link) {
			t.Fatalf("%s: link in subject", name)
		}
		if !strings.Contains(e.Text, link) || !strings.Contains(e.HTML, `href="`+link+`"`) {
			t.Fatalf("%s: link missing\ntext=%s\nhtml=%s", name, e.Text, e.HTML)
		}
	}
	if strings.Contains(e.HTML, "<b>x</b>") {
		t.Fatalf("%s: name not escaped in HTML: %s", name, e.HTML)
	}
	if strings.Contains(e.Subject, "<b>") {
		t.Fatalf("%s: user input in subject: %q", name, e.Subject)
	}
	if !strings.Contains(e.HTML, `lang="es"`) {
		t.Fatalf("%s: html not in Spanish layout", name)
	}
}

func TestRenderVerifyEmail(t *testing.T) {
	link := "https://app.example.test/verificar/tok123"
	e := RenderVerifyEmail(accountEmailTo, "<b>x</b> Pérez", link)
	checkAccountEmail(t, "verify", e, link)
	if !strings.Contains(e.HTML, "&lt;b&gt;x&lt;/b&gt;") || !strings.Contains(e.Text, "Hola <b>x</b>:") {
		t.Fatalf("greeting: text=%q html=%q", e.Text, e.HTML)
	}
	if !strings.Contains(e.Text, "24 horas") {
		t.Fatalf("verify should state expiry: %q", e.Text)
	}
}

func TestRenderAccountExists(t *testing.T) {
	link := "https://app.example.test/olvide-contrasena"
	e := RenderAccountExists(accountEmailTo, "<b>x</b>", link)
	checkAccountEmail(t, "exists", e, link)
	if !strings.Contains(e.Text, "ya tienes una cuenta") {
		t.Fatalf("text=%q", e.Text)
	}
}

func TestRenderPasswordReset(t *testing.T) {
	link := "https://app.example.test/restablecer/tok456"
	e := RenderPasswordReset(accountEmailTo, "<b>x</b>", link)
	checkAccountEmail(t, "reset", e, link)
	if !strings.Contains(e.Text, "1 hora") {
		t.Fatalf("reset should state expiry: %q", e.Text)
	}
}

func TestRenderPasswordChangedHasNoLink(t *testing.T) {
	e := RenderPasswordChanged(accountEmailTo, "<b>x</b>")
	checkAccountEmail(t, "changed", e, "")
	if strings.Contains(e.HTML, "href=") || strings.Contains(e.Text, "http") {
		t.Fatalf("password changed email must carry no link\ntext=%s\nhtml=%s", e.Text, e.HTML)
	}
}

func TestRenderAccountEmailsWithoutName(t *testing.T) {
	e := RenderVerifyEmail(accountEmailTo, "  ", "https://app.example.test/verificar/t")
	if !strings.HasPrefix(e.Text, "Hola:") {
		t.Fatalf("text=%q", e.Text)
	}
}
