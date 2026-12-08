package mailer

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gregperez/hachikapp-backend/internal/core/domain"
	"github.com/gregperez/hachikapp-backend/internal/infra/config/appconfig"
)

const testResendKey = "re_test_key_not_real_0123456789"

func TestResendSendPostsEmail(t *testing.T) {
	var (
		method, path, auth, ctype string
		body                      map[string]any
	)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		method, path = r.Method, r.URL.Path
		auth, ctype = r.Header.Get("Authorization"), r.Header.Get("Content-Type")
		raw, _ := io.ReadAll(r.Body)
		if err := json.Unmarshal(raw, &body); err != nil {
			t.Errorf("body not JSON: %v", err)
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"id":"email_123"}`))
	}))
	defer srv.Close()

	m := newResend(appconfig.ResendConfig{APIKey: testResendKey, From: "Hachikapp <no-reply@example.test>"}, srv.URL, srv.Client())
	err := m.Send(context.Background(), domain.Email{
		To: "owner@example.test", Subject: "Verifica tu correo", Text: "hola", HTML: "<p>hola</p>",
	})
	if err != nil {
		t.Fatalf("Send: %v", err)
	}
	if method != http.MethodPost || path != "/emails" {
		t.Fatalf("request=%s %s", method, path)
	}
	if auth != "Bearer "+testResendKey {
		t.Fatalf("authorization=%q", auth)
	}
	if !strings.HasPrefix(ctype, "application/json") {
		t.Fatalf("content-type=%q", ctype)
	}
	to, _ := body["to"].([]any)
	if body["from"] != "Hachikapp <no-reply@example.test>" || len(to) != 1 || to[0] != "owner@example.test" ||
		body["subject"] != "Verifica tu correo" || body["html"] != "<p>hola</p>" || body["text"] != "hola" {
		t.Fatalf("body=%v", body)
	}
}

func TestResendAPIErrorDoesNotLeakKey(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusUnauthorized)
		// A hostile or buggy upstream echoing the key must not surface it.
		_, _ = w.Write([]byte(`{"statusCode":401,"name":"validation_error","message":"API key ` + testResendKey + ` is invalid"}`))
	}))
	defer srv.Close()

	m := newResend(appconfig.ResendConfig{APIKey: testResendKey, From: "no-reply@example.test"}, srv.URL, srv.Client())
	err := m.Send(context.Background(), domain.Email{To: "owner@example.test", Subject: "s", Text: "t", HTML: "h"})
	if err == nil {
		t.Fatal("expected error for 401")
	}
	if strings.Contains(err.Error(), testResendKey) {
		t.Fatalf("error leaks the API key: %v", err)
	}
	if !strings.Contains(err.Error(), "401") {
		t.Fatalf("error should carry the status: %v", err)
	}
}

func TestResendTransportErrorDoesNotLeakKey(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	url := srv.URL
	srv.Close() // connection refused

	m := newResend(appconfig.ResendConfig{APIKey: testResendKey, From: "no-reply@example.test"}, url, http.DefaultClient)
	err := m.Send(context.Background(), domain.Email{To: "owner@example.test", Subject: "s", Text: "t", HTML: "h"})
	if err == nil || strings.Contains(err.Error(), testResendKey) {
		t.Fatalf("err=%v", err)
	}
}

func TestResendConfigFormattingRedactsKey(t *testing.T) {
	cfg := appconfig.ResendConfig{APIKey: testResendKey, From: "no-reply@example.test"}
	m := NewResend(cfg)
	for _, s := range []string{
		formatAll(cfg), formatAll(m),
	} {
		if strings.Contains(s, testResendKey) {
			t.Fatalf("formatting leaks the key: %s", s)
		}
	}
}

func formatAll(v any) string {
	var b strings.Builder
	for _, f := range []string{"%v", "%+v", "%#v", "%s"} {
		b.WriteString(fmt.Sprintf(f, v))
	}
	return b.String()
}

func TestFromConfigPrecedence(t *testing.T) {
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	base := appconfig.Defaults()

	cfg := base
	cfg.Notifications.Resend = appconfig.ResendConfig{APIKey: testResendKey, From: "no-reply@example.test"}
	cfg.Notifications.SMTP = appconfig.SMTPConfig{Host: "smtp.example.test", Port: 587, From: "no-reply@example.test"}
	if _, ok := FromConfig(cfg, logger).(*Resend); !ok {
		t.Fatalf("with RESEND_API_KEY and SMTP_HOST: got %T, want *Resend", FromConfig(cfg, logger))
	}

	cfg.Notifications.Resend.APIKey = ""
	if _, ok := FromConfig(cfg, logger).(*SMTP); !ok {
		t.Fatalf("with SMTP_HOST only: got %T, want *SMTP", FromConfig(cfg, logger))
	}

	cfg.Notifications.SMTP.Host = ""
	if _, ok := FromConfig(cfg, logger).(*Log); !ok {
		t.Fatalf("with nothing: got %T, want *Log", FromConfig(cfg, logger))
	}
}
