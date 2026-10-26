package domain

import (
	"bytes"
	"errors"
	"image"
	"image/jpeg"
	"image/png"
	"path"
	"strings"
	"time"
	"unicode"
)

const (
	MaxVaccineCertificateBytes = 5 << 20
	maxVaccineFilenameRunes    = 120
	maxFilenameExtRunes        = 16
	// MaxVaccineCertificatePixels caps an image certificate's decoded size
	// (decompression bomb guard): 40 MP is above any phone camera's output and
	// keeps the worst-case RGBA bitmap around 160 MiB.
	MaxVaccineCertificatePixels = 40_000_000
)

// certificateJPEGQualities are tried in order until the re-encoded JPEG fits
// in MaxVaccineCertificateBytes.
var certificateJPEGQualities = []int{90, 80, 70, 60}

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

// SanitizeCertificate validates a certificate and returns its content type
// and the bytes to store. PDFs are returned unchanged. JPEG/PNG images are
// decoded and re-encoded (same format) so no metadata survives: EXIF
// (including GPS coordinates), text chunks and color profiles are dropped;
// the JPEG EXIF orientation is applied to the pixels first. Images over
// MaxVaccineCertificatePixels are rejected from the header, before decoding.
// Errors follow DetectCertificate: ErrVaccineFileTooLarge, then
// ErrInvalidVaccineFile.
func SanitizeCertificate(data []byte) (string, []byte, error) {
	contentType, err := DetectCertificate(data)
	if err != nil {
		return "", nil, err
	}
	if contentType == "application/pdf" {
		return contentType, data, nil
	}
	config, _, err := image.DecodeConfig(bytes.NewReader(data))
	if err != nil || config.Width <= 0 || config.Height <= 0 ||
		int64(config.Width)*int64(config.Height) > MaxVaccineCertificatePixels {
		return "", nil, ErrInvalidVaccineFile
	}
	img, _, err := image.Decode(bytes.NewReader(data))
	if err != nil {
		return "", nil, ErrInvalidVaccineFile
	}
	if contentType == "image/png" {
		var out bytes.Buffer
		if err := png.Encode(&out, img); err != nil {
			return "", nil, ErrInvalidVaccineFile
		}
		if out.Len() > MaxVaccineCertificateBytes {
			return "", nil, ErrVaccineFileTooLarge
		}
		return contentType, out.Bytes(), nil
	}
	img = applyOrientation(img, jpegOrientation(data))
	out, err := encodeCertificateJPEG(img, MaxVaccineCertificateBytes)
	if err != nil {
		return "", nil, err
	}
	return contentType, out, nil
}

// encodeCertificateJPEG re-encodes img stepping the quality down until it
// fits in limit bytes; ErrVaccineFileTooLarge when even the lowest does not.
func encodeCertificateJPEG(img image.Image, limit int) ([]byte, error) {
	var out bytes.Buffer
	for _, quality := range certificateJPEGQualities {
		out.Reset()
		if err := jpeg.Encode(&out, img, &jpeg.Options{Quality: quality}); err != nil {
			return nil, ErrInvalidVaccineFile
		}
		if out.Len() <= limit {
			return out.Bytes(), nil
		}
	}
	return nil, ErrVaccineFileTooLarge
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
