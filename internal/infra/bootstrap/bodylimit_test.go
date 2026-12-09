package bootstrap_test

import (
	"bytes"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/gregperez/hachikapp-backend/internal/infra/bootstrap"
	"github.com/gregperez/hachikapp-backend/internal/infra/config/appconfig"
)

// The engine must exempt only the certificate and attachment uploads from
// the 1 MiB limit.
func TestEngineBodyLimitExemptsOnlyLargeUploads(t *testing.T) {
	gin.SetMode(gin.TestMode)
	cfg := appconfig.Defaults()
	cfg.Database.Password = "secret-password-value"
	cfg.Database.SSLMode = "disable"
	cfg.CORS.AllowedOrigins = []string{"http://allowed.example"}
	cfg.Docs.SwaggerEnabled = false
	r := bootstrap.NewEngine(bootstrap.HTTPDeps{
		Config: cfg, Gate: bootstrap.NewReadyGate(nil), Logger: discardLogger(),
		Register: func(eng *gin.Engine) {
			eng.Any("/v1/*any", func(c *gin.Context) {
				if _, err := io.Copy(io.Discard, c.Request.Body); err != nil {
					c.Status(http.StatusRequestEntityTooLarge)
					return
				}
				c.Status(http.StatusNoContent)
			})
		},
	})
	body := make([]byte, 2<<20)
	for path, want := range map[string]int{
		"/v1/pets/p/consultations/c/attachments":        http.StatusNoContent,
		"/v1/shared/pets/p/consultations/c/attachments": http.StatusNoContent,
		"/v1/pets/p/consultations":                      http.StatusRequestEntityTooLarge,
		"/v1/pets/p/consultations/c/attachments/a":      http.StatusRequestEntityTooLarge,
	} {
		w := httptest.NewRecorder()
		r.ServeHTTP(w, httptest.NewRequest(http.MethodPost, path, bytes.NewReader(body)))
		if w.Code != want {
			t.Errorf("POST %s status=%d want %d", path, w.Code, want)
		}
	}
	for path, want := range map[string]int{
		"/v1/pets/p/vaccines/v/certificate": http.StatusNoContent,
		"/v1/pets/p/vaccines/v/photo":       http.StatusRequestEntityTooLarge,
		"/v1/pets/p/dewormings/d/photo":     http.StatusRequestEntityTooLarge,
		// Dewormings have no certificate: no exemption either.
		"/v1/pets/p/dewormings/d/certificate":        http.StatusRequestEntityTooLarge,
		"/v1/shared/pets/p/dewormings/d/certificate": http.StatusRequestEntityTooLarge,
		"/v1/pets": http.StatusRequestEntityTooLarge,
	} {
		w := httptest.NewRecorder()
		r.ServeHTTP(w, httptest.NewRequest(http.MethodPut, path, bytes.NewReader(body)))
		if w.Code != want {
			t.Errorf("PUT %s status=%d want %d", path, w.Code, want)
		}
	}
}
