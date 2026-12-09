package httpapi

import "net/http"

// Problem is an RFC 9457 problem-details payload (application/problem+json).
// It never includes stack traces, SQL, DSN, hashes, or tokens.
type Problem struct {
	Type      string       `json:"type"`
	Title     string       `json:"title"`
	Status    int          `json:"status"`
	Code      string       `json:"code"`
	Detail    string       `json:"detail,omitempty"`
	RequestID string       `json:"requestId,omitempty"`
	Errors    []FieldError `json:"errors,omitempty"`
}

// FieldError describes a single invalid request field.
type FieldError struct {
	Field string `json:"field"`
	Code  string `json:"code"`
}

// Stable problem codes.
const (
	CodeBadRequest         = "BAD_REQUEST"
	CodeUnauthorized       = "UNAUTHORIZED"
	CodeForbidden          = "FORBIDDEN"
	CodeNotFound           = "NOT_FOUND"
	CodeConflict           = "CONFLICT"
	CodeValidation         = "VALIDATION_ERROR"
	CodeInternal           = "INTERNAL_ERROR"
	CodePayloadTooLarge    = "PAYLOAD_TOO_LARGE"
	CodeTooManyRequests    = "TOO_MANY_REQUESTS"
	CodeServiceUnavailable = "SERVICE_UNAVAILABLE"
	CodeVaccineLocked      = "VACCINE_LOCKED"
	// CodeConsultationLocked is an owner changing a consultation signed by
	// a vet (or deleting it while the vet keeps its access).
	CodeConsultationLocked = "CONSULTATION_LOCKED"
	// CodeEmailNotVerified is a login with the right password for an
	// account whose email is not verified yet.
	CodeEmailNotVerified = "EMAIL_NOT_VERIFIED"
)

const (
	typeBase = "https://example.invalid/problems/"

	TypeBadRequest         = typeBase + "bad-request"
	TypeUnauthorized       = typeBase + "unauthorized"
	TypeForbidden          = typeBase + "forbidden"
	TypeNotFound           = typeBase + "not-found"
	TypeConflict           = typeBase + "conflict"
	TypeValidation         = typeBase + "validation"
	TypeInternal           = typeBase + "internal"
	TypePayloadTooLarge    = typeBase + "payload-too-large"
	TypeTooManyRequests    = typeBase + "too-many-requests"
	TypeServiceUnavailable = typeBase + "service-unavailable"
	TypeVaccineLocked      = typeBase + "vaccine-locked"
	TypeConsultationLocked = typeBase + "consultation-locked"
	TypeEmailNotVerified   = typeBase + "email-not-verified"
)

const ContentTypeProblemJSON = "application/problem+json"

func newProblem(status int, code, typ, title, detail, requestID string, fields []FieldError) Problem {
	return Problem{
		Type:      typ,
		Title:     title,
		Status:    status,
		Code:      code,
		Detail:    detail,
		RequestID: requestID,
		Errors:    fields,
	}
}

func BadRequest(detail, requestID string) Problem {
	return newProblem(http.StatusBadRequest, CodeBadRequest, TypeBadRequest, "Bad request", detail, requestID, nil)
}

func Unauthorized(detail, requestID string) Problem {
	return newProblem(http.StatusUnauthorized, CodeUnauthorized, TypeUnauthorized, "Unauthorized", detail, requestID, nil)
}

func Forbidden(detail, requestID string) Problem {
	return newProblem(http.StatusForbidden, CodeForbidden, TypeForbidden, "Forbidden", detail, requestID, nil)
}

func NotFound(detail, requestID string) Problem {
	return newProblem(http.StatusNotFound, CodeNotFound, TypeNotFound, "Not found", detail, requestID, nil)
}

func Conflict(detail, requestID string) Problem {
	return newProblem(http.StatusConflict, CodeConflict, TypeConflict, "Conflict", detail, requestID, nil)
}

func Validation(detail, requestID string, fields []FieldError) Problem {
	return newProblem(http.StatusUnprocessableEntity, CodeValidation, TypeValidation, "Validation failed", detail, requestID, fields)
}

func Internal(requestID string) Problem {
	return newProblem(http.StatusInternalServerError, CodeInternal, TypeInternal, "Internal server error", "An unexpected error occurred", requestID, nil)
}

func PayloadTooLarge(requestID string) Problem {
	return newProblem(http.StatusRequestEntityTooLarge, CodePayloadTooLarge, TypePayloadTooLarge, "Payload too large", "Request body exceeds the allowed size", requestID, nil)
}

func TooManyRequests(requestID string) Problem {
	return newProblem(http.StatusTooManyRequests, CodeTooManyRequests, TypeTooManyRequests, "Too many requests", "Too many authentication attempts", requestID, nil)
}

func ServiceUnavailable(detail, requestID string) Problem {
	if detail == "" {
		detail = "The authentication provider is unavailable"
	}
	return newProblem(http.StatusServiceUnavailable, CodeServiceUnavailable, TypeServiceUnavailable, "Service unavailable", detail, requestID, nil)
}

// VaccineLocked is the 409 for an owner changing a dose signed by a vet.
func VaccineLocked(requestID string) Problem {
	return newProblem(http.StatusConflict, CodeVaccineLocked, TypeVaccineLocked, "Vaccine locked",
		"The dose was signed by a vet and cannot be changed or deleted", requestID, nil)
}

// ConsultationLocked is the 409 for an owner changing a consultation signed
// by a vet, its attachments, or deleting it while the vet keeps its access.
func ConsultationLocked(requestID string) Problem {
	return newProblem(http.StatusConflict, CodeConsultationLocked, TypeConsultationLocked, "Consultation locked",
		"The consultation was signed by a vet and cannot be changed", requestID, nil)
}

// EmailNotVerified is the 401 for a login with the right password on an
// account whose email is not verified yet.
func EmailNotVerified(requestID string) Problem {
	return newProblem(http.StatusUnauthorized, CodeEmailNotVerified, TypeEmailNotVerified, "Email not verified",
		"Confirm your email address before signing in", requestID, nil)
}
