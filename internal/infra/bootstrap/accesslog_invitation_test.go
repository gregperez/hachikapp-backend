package bootstrap_test

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/gregperez/hachikapp-backend/internal/core/domain"
	"github.com/gregperez/hachikapp-backend/internal/infra/bootstrap"
	"github.com/gregperez/hachikapp-backend/internal/infra/config/appconfig"
	"github.com/gregperez/hachikapp-backend/internal/infra/primary/controller"
)

// acceptOnly accepts one token and refuses every other.
type acceptOnly struct{ valid string }

func (a acceptOnly) Accept(_ context.Context, token, _ string) error {
	if token == a.valid {
		return nil
	}
	return domain.ErrInvitationInvalid
}

func TestAccessLogNeverHoldsInvitationTokens(t *testing.T) {
	gin.SetMode(gin.TestMode)
	var buf bytes.Buffer
	lg := slog.New(slog.NewJSONHandler(&buf, &slog.HandlerOptions{Level: slog.LevelDebug}))
	cfg := appconfig.Defaults()
	cfg.Database.SSLMode = "disable"
	cfg.Runtime.Environment = "development"
	cfg.CORS.AllowedOrigins = []string{"http://localhost:3000"}
	cfg.Docs.SwaggerEnabled = false

	good, _ := domain.NewInvitationToken(rand.Reader)
	bad, _ := domain.NewInvitationToken(rand.Reader)
	r := bootstrap.NewEngine(bootstrap.HTTPDeps{
		Config: cfg,
		Gate:   bootstrap.NewReadyGate(nil),
		Logger: lg,
		Register: func(eng *gin.Engine) {
			controller.NewInvitationController(acceptOnly{valid: good}, nil, nil, []byte("pepper"), eng).RunController()
		},
	})
	for _, tc := range []struct {
		token string
		want  int
	}{{bad, http.StatusNotFound}, {good, http.StatusNoContent}} {
		w := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodPost, "/v1/invitations/accept",
			strings.NewReader(`{"token":"`+tc.token+`","password":"Paseos-Largos-2026"}`))
		req.Header.Set("Content-Type", "application/json")
		r.ServeHTTP(w, req)
		if w.Code != tc.want {
			t.Fatalf("status=%d want %d body=%s", w.Code, tc.want, w.Body.String())
		}
	}

	lines := 0
	dec := json.NewDecoder(bytes.NewReader(buf.Bytes()))
	for dec.More() {
		var m map[string]any
		if err := dec.Decode(&m); err != nil {
			t.Fatal(err)
		}
		if m["msg"] == "http" {
			lines++
			if m["path"] != "/v1/invitations/accept" {
				t.Fatalf("path=%v", m["path"])
			}
		}
	}
	if lines != 2 {
		t.Fatalf("access log lines=%d in %s", lines, buf.String())
	}
	logged := buf.String()
	for _, secret := range []string{good, bad, domain.InvitationTokenHash(good), domain.InvitationTokenHash(bad), "Paseos-Largos-2026"} {
		if strings.Contains(logged, secret) {
			t.Fatalf("log holds token-derived or secret data %q: %s", secret, logged)
		}
	}
}
