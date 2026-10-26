package domain

import (
	"bytes"
	"errors"
	"image"
	_ "image/jpeg" // register decoders for image.DecodeConfig
	_ "image/png"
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

// ErrVaccineFileTooLarge is returned when a file exceeds its size limit (maps to HTTP 413).
var ErrVaccineFileTooLarge = errors.New("vaccine file too large")

// ErrInvalidVaccineFile is returned for empty or unsupported vaccine files (maps to HTTP 422).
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

// DetectCertificate verifies a certificate: a PDF (starts with %PDF-) or a
// JPEG/PNG whose header decodes, up to MaxVaccineCertificateBytes. Oversized
// data yields ErrVaccineFileTooLarge; empty or unsupported data yields
// ErrInvalidVaccineFile.
func DetectCertificate(data []byte) (string, error) {
	if len(data) > MaxVaccineCertificateBytes {
		return "", ErrVaccineFileTooLarge
	}
	if len(data) == 0 {
		return "", ErrInvalidVaccineFile
	}
	if bytes.HasPrefix(data, []byte("%PDF-")) {
		return "application/pdf", nil
	}
	_, format, err := image.DecodeConfig(bytes.NewReader(data))
	if err != nil {
		return "", ErrInvalidVaccineFile
	}
	switch format {
	case "jpeg":
		return "image/jpeg", nil
	case "png":
		return "image/png", nil
	}
	return "", ErrInvalidVaccineFile
}

// SanitizeFilename keeps only a safe base name: no directories, control or
// Unicode format characters (bidi overrides, zero-width) or quotes. Names over 120 runes are shortened keeping the extension.
func SanitizeFilename(name, fallback string) string {
	name = strings.ReplaceAll(name, `\`, "/")
	if i := strings.LastIndex(name, "/"); i >= 0 {
		name = name[i+1:]
	}
	name = strings.Map(func(r rune) rune {
		if r == '"' || unicode.IsControl(r) || unicode.Is(unicode.Cf, r) {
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
	trimmed := strings.TrimRightFunc(string(stem[:maxVaccineFilenameRunes-len(ext)]), unicode.IsSpace)
	return trimmed + string(ext)
}
