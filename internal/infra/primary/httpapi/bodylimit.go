package httpapi

import (
	"net/http"
	"regexp"

	"github.com/gin-gonic/gin"
)

// LimitRequestBody wraps the request body with MaxBytesReader.
// Oversized bodies fail at read time; BindJSON maps that to 413.
// Requests for which exempt returns true are left untouched: their handler
// must apply its own limit. exempt may be nil.
func LimitRequestBody(maxBytes int64, exempt func(*http.Request) bool) gin.HandlerFunc {
	if maxBytes <= 0 {
		maxBytes = DefaultMaxBodyBytes
	}
	return func(c *gin.Context) {
		if c.Request != nil && c.Request.Body != nil && (exempt == nil || !exempt(c.Request)) {
			c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, maxBytes)
		}
		c.Next()
	}
}

var vaccineCertificatePath = regexp.MustCompile(`^/v1/(shared/)?pets/[^/]+/vaccines/[^/]+/certificate$`)

// IsVaccineCertificateUpload reports whether r is
// PUT /v1/pets/{id}/vaccines/{vid}/certificate or its vet twin under
// /v1/shared/pets, the only routes allowed to exceed the global body limit.
// Their handlers apply their own 5 MiB limit.
func IsVaccineCertificateUpload(r *http.Request) bool {
	return r.Method == http.MethodPut && vaccineCertificatePath.MatchString(r.URL.Path)
}

var consultationAttachmentPath = regexp.MustCompile(`^/v1/(shared/)?pets/[^/]+/consultations/[^/]+/attachments$`)

// IsConsultationAttachmentUpload reports whether r is
// POST /v1/pets/{id}/consultations/{cid}/attachments or its vet twin under
// /v1/shared/pets. Their handlers apply their own limit (a 5 MiB file).
func IsConsultationAttachmentUpload(r *http.Request) bool {
	return r.Method == http.MethodPost && consultationAttachmentPath.MatchString(r.URL.Path)
}

// IsLargeUpload reports whether r is one of the only routes allowed to
// exceed the global body limit: a vaccine certificate or a consultation
// attachment upload.
func IsLargeUpload(r *http.Request) bool {
	return IsVaccineCertificateUpload(r) || IsConsultationAttachmentUpload(r)
}
