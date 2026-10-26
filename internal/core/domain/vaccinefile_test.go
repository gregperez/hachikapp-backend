package domain

import (
	"bytes"
	"errors"
	"image"
	"image/jpeg"
	"image/png"
	"strings"
	"testing"
)

func TestDetectCertificate(t *testing.T) {
	img := image.NewRGBA(image.Rect(0, 0, 2, 2))
	var pngBuf, jpgBuf bytes.Buffer
	if err := png.Encode(&pngBuf, img); err != nil {
		t.Fatal(err)
	}
	if err := jpeg.Encode(&jpgBuf, img, nil); err != nil {
		t.Fatal(err)
	}
	cases := []struct {
		name string
		data []byte
		want string
	}{
		{"pdf", []byte("%PDF-1.4\n1 0 obj\n<<>>\nendobj\n%%EOF"), "application/pdf"},
		{"jpeg", jpgBuf.Bytes(), "image/jpeg"},
		{"png", pngBuf.Bytes(), "image/png"},
	}
	for _, tc := range cases {
		got, err := DetectCertificate(tc.data)
		if err != nil || got != tc.want {
			t.Fatalf("%s: got %q err %v", tc.name, got, err)
		}
	}
	if _, err := DetectCertificate(append([]byte("%PDF-"), make([]byte, MaxVaccineCertificateBytes)...)); !errors.Is(err, ErrVaccineFileTooLarge) || errors.Is(err, ErrInvalidVaccineFile) {
		t.Fatalf("large: err %v", err)
	}
	for name, data := range map[string][]byte{
		"html":          []byte("<html><body>x</body></html>"),
		"empty":         nil,
		"jpeg magic":    append([]byte{0xFF, 0xD8, 0xFF}, []byte("garbage garbage garbage")...),
		"png truncated": append([]byte("\x89PNG\r\n\x1a\n"), []byte("garbage")...),
		"png short sig": []byte("\x89PNG"),
	} {
		if _, err := DetectCertificate(data); !errors.Is(err, ErrInvalidVaccineFile) {
			t.Fatalf("%s: err %v", name, err)
		}
	}
}

func TestSanitizeFilename(t *testing.T) {
	long := strings.Repeat("ñ", 200) + ".pdf"
	got := SanitizeFilename(long, "certificado")
	if n := len([]rune(got)); n != 120 || !strings.HasSuffix(got, ".pdf") {
		t.Fatalf("long: %d runes %q", n, got)
	}
	cases := map[string]string{
		"../../etc/passwd":   "passwd",
		`C:\docs\carnet.pdf`: "carnet.pdf",
		"a\r\nb.pdf":         "ab.pdf",
		`"quoted".pdf`:       "quoted.pdf",
		"  spaced.png  ":     "spaced.png",
		"":                   "fb",
		"..":                 "fb",
		"dir/":               "fb",
		"\x00\x01":           "fb",
	}
	for in, want := range cases {
		if got := SanitizeFilename(in, "fb"); got != want {
			t.Errorf("%q: got %q want %q", in, got, want)
		}
	}
}

func TestSanitizeFilenameTruncationTrimsTrailingSpaces(t *testing.T) {
	name := strings.Repeat("a", 115) + " " + strings.Repeat("b", 30) + ".pdf"
	got := SanitizeFilename(name, "fb")
	if strings.Contains(got, " .pdf") || len([]rune(got)) != 119 || !strings.HasSuffix(got, ".pdf") || len([]rune(got)) > 120 {
		t.Fatalf("got %q", got)
	}
}

func TestSanitizeFilenameStripsFormatCharacters(t *testing.T) {
	for in, want := range map[string]string{
		"invoice\u202Efdp.exe": "invoicefdp.exe",
		"a\u200Bb.pdf":         "ab.pdf",
	} {
		got := SanitizeFilename(in, "fb")
		if got != want || strings.ContainsAny(got, "\u202E\u200B") {
			t.Errorf("%q: got %q want %q", in, got, want)
		}
	}
}
