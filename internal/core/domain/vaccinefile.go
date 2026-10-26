package domain

import (
	"bytes"
	"errors"
	"net/http"
	"path"
	"strings"
	"time"
	"unicode"
)

const (
	MaxVaccineCertificateBytes = 5 << 20
	maxVaccineFilenameRunes    = 120
	maxFilenameExtRunes        = 16
)

// ErrInvalidVaccineFile is returned for empty, oversized or unsupported vaccine files (maps to HTTP 422).
var ErrInvalidVaccineFile = errors.New("invalid vaccine file")

type VaccineFileKind string

const (
	VaccineFilePhoto       VaccineFileKind = "photo"
	VaccineFileCertificate VaccineFileKind = "certificate"
)

// VaccineFile is a photo or certificate attached to a dose.
type VaccineFile struct {
	Kind        VaccineFileKind
	ContentType string
	Filename    string
	Data        []byte
	UpdatedAt   time.Time
}

// DetectCertificate sniffs the content type of a certificate: PDF, JPEG or PNG
// up to MaxVaccineCertificateBytes.
func DetectCertificate(data []byte) (string, error) {
	if len(data) == 0 || len(data) > MaxVaccineCertificateBytes {
		return "", ErrInvalidVaccineFile
	}
	if bytes.HasPrefix(data, []byte("%PDF-")) {
		return "application/pdf", nil
	}
	switch ct := http.DetectContentType(data); ct {
	case "image/jpeg", "image/png":
		return ct, nil
	}
	return "", ErrInvalidVaccineFile
}

// SanitizeFilename keeps only a safe base name: no directories, control
// characters or quotes. Names over 120 runes are shortened keeping the extension.
func SanitizeFilename(name, fallback string) string {
	name = strings.ReplaceAll(name, `\`, "/")
	if i := strings.LastIndex(name, "/"); i >= 0 {
		name = name[i+1:]
	}
	name = strings.Map(func(r rune) rune {
		if r == '"' || unicode.IsControl(r) {
			return -1
		}
		return r
	}, name)
	name = strings.TrimSpace(name)
	if name == "" || name == "." || name == ".." {
		return fallback
	}
	runes := []rune(name)
	if len(runes) <= maxVaccineFilenameRunes {
		return name
	}
	ext := []rune(path.Ext(name))
	if len(ext) > maxFilenameExtRunes {
		ext = nil
	}
	stem := runes[:len(runes)-len(ext)]
	return string(stem[:maxVaccineFilenameRunes-len(ext)]) + string(ext)
}
