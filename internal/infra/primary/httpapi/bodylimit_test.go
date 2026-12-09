package httpapi

import (
	"bytes"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"
)

func limitStatus(t *testing.T, method, path string, size int) int {
	t.Helper()
	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.Use(LimitRequestBody(DefaultMaxBodyBytes, IsLargeUpload))
	h := func(c *gin.Context) {
		if _, err := io.Copy(io.Discard, c.Request.Body); err != nil {
			c.Status(http.StatusRequestEntityTooLarge)
			return
		}
		c.Status(http.StatusNoContent)
	}
	r.Any("/*any", h)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(method, path, bytes.NewReader(make([]byte, size))))
	return w.Code
}

func TestLimitRequestBodyExemptsOnlyLargeUploads(t *testing.T) {
	const big = 2 << 20
	cert := "/v1/pets/p1/vaccines/v1/certificate"
	cases := []struct {
		method, path string
		want         int
	}{
		{http.MethodPut, cert, http.StatusNoContent},
		{http.MethodPut, "/v1/shared/pets/p1/vaccines/v1/certificate", http.StatusNoContent},
		{http.MethodPut, "/v1/shared/pets/p1/vaccines/v1/photo", http.StatusRequestEntityTooLarge},
		{http.MethodPut, "/v1/other/pets/p1/vaccines/v1/certificate", http.StatusRequestEntityTooLarge},
		{http.MethodPost, cert, http.StatusRequestEntityTooLarge},
		{http.MethodGet, cert, http.StatusRequestEntityTooLarge},
		{http.MethodPut, "/v1/pets/p1/vaccines/v1/photo", http.StatusRequestEntityTooLarge},
		{http.MethodPut, "/v1/pets/p1/vaccines/v1/certificate/x", http.StatusRequestEntityTooLarge},
		{http.MethodPut, "/v1/pets/p1/photo", http.StatusRequestEntityTooLarge},
		{http.MethodPut, "/v1/pets/p1/dewormings/d1/certificate", http.StatusRequestEntityTooLarge},
		{http.MethodPut, "/v1/shared/pets/p1/dewormings/d1/certificate", http.StatusRequestEntityTooLarge},
		{http.MethodPost, "/v1/pets", http.StatusRequestEntityTooLarge},
		// Consultation attachments: the upload only, owner and vet.
		{http.MethodPost, "/v1/pets/p1/consultations/c1/attachments", http.StatusNoContent},
		{http.MethodPost, "/v1/shared/pets/p1/consultations/c1/attachments", http.StatusNoContent},
		{http.MethodPut, "/v1/pets/p1/consultations/c1/attachments", http.StatusRequestEntityTooLarge},
		{http.MethodPost, "/v1/pets/p1/consultations/c1/attachments/a1", http.StatusRequestEntityTooLarge},
		{http.MethodPost, "/v1/pets/p1/consultations", http.StatusRequestEntityTooLarge},
		{http.MethodPut, "/v1/pets/p1/consultations/c1", http.StatusRequestEntityTooLarge},
		{http.MethodPost, "/v1/other/pets/p1/consultations/c1/attachments", http.StatusRequestEntityTooLarge},
		{http.MethodPost, "/v1/pets/p1/consultations/c1/attachments/", http.StatusRequestEntityTooLarge},
	}
	for _, tc := range cases {
		if got := limitStatus(t, tc.method, tc.path, big); got != tc.want {
			t.Errorf("%s %s: status=%d want %d", tc.method, tc.path, got, tc.want)
		}
	}
}

func TestLimitRequestBodyNilExemptLimitsEverything(t *testing.T) {
	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.Use(LimitRequestBody(10, nil))
	r.PUT("/x", func(c *gin.Context) {
		_, err := io.Copy(io.Discard, c.Request.Body)
		if err != nil {
			c.Status(http.StatusRequestEntityTooLarge)
			return
		}
		c.Status(http.StatusNoContent)
	})
	w := httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodPut, "/x", bytes.NewReader(make([]byte, 11))))
	if w.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("status=%d", w.Code)
	}
}

// The vaccine certificate predicate alone does not exempt attachments.
func TestIsVaccineCertificateUploadIgnoresAttachments(t *testing.T) {
	r := httptest.NewRequest(http.MethodPost, "/v1/pets/p1/consultations/c1/attachments", nil)
	if IsVaccineCertificateUpload(r) || !IsConsultationAttachmentUpload(r) {
		t.Fatal("predicates mixed up")
	}
}
