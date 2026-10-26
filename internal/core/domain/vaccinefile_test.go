package domain

import (
	"bytes"
	"encoding/binary"
	"errors"
	"hash/crc32"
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

func encodePNG(t *testing.T, img image.Image) []byte {
	t.Helper()
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

// pngChunk builds a PNG chunk with a valid CRC.
func pngChunk(kind string, data []byte) []byte {
	out := make([]byte, 4, 12+len(data))
	binary.BigEndian.PutUint32(out, uint32(len(data)))
	out = append(out, kind...)
	out = append(out, data...)
	crc := crc32.NewIEEE()
	crc.Write([]byte(kind))
	crc.Write(data)
	return binary.BigEndian.AppendUint32(out, crc.Sum32())
}

// withPNGMetadata inserts tEXt and eXIf chunks right after IHDR (8-byte
// signature + 25-byte IHDR chunk).
func withPNGMetadata(pngBytes []byte) []byte {
	const afterIHDR = 8 + 25
	out := append([]byte{}, pngBytes[:afterIHDR]...)
	out = append(out, pngChunk("tEXt", []byte("Comment\x00GPS-33.4489,-70.6693"))...)
	out = append(out, pngChunk("eXIf", exifSegment(1)[10:])...)
	return append(out, pngBytes[afterIHDR:]...)
}

func TestSanitizeCertificateStripsJPEGMetadata(t *testing.T) {
	raw := withExif(encodeJPEG(t, testImage()), 1)
	if !bytes.Contains(raw, []byte("GPS-33.4489")) {
		t.Fatal("fixture must carry location metadata")
	}
	contentType, out, err := SanitizeCertificate(raw)
	if err != nil || contentType != "image/jpeg" {
		t.Fatalf("type=%q err=%v", contentType, err)
	}
	if bytes.Contains(out, []byte("Exif")) || bytes.Contains(out, []byte("GPS-33.4489")) {
		t.Fatal("sanitized certificate still carries EXIF/GPS metadata")
	}
	for i := 2; i+4 <= len(out) && out[i] == 0xFF && out[i+1] != 0xDA; {
		if out[i+1] == 0xE1 {
			t.Fatal("sanitized certificate still has an APP1 segment")
		}
		i += 2 + int(binary.BigEndian.Uint16(out[i+2:i+4]))
	}
	img, err := jpeg.Decode(bytes.NewReader(out))
	if err != nil || img.Bounds().Dx() != 40 || img.Bounds().Dy() != 20 {
		t.Fatalf("decoded=%v err=%v", img, err)
	}
}

func TestSanitizeCertificateStripsPNGMetadata(t *testing.T) {
	raw := withPNGMetadata(encodePNG(t, testImage()))
	if _, err := png.Decode(bytes.NewReader(raw)); err != nil {
		t.Fatalf("fixture must be a valid PNG: %v", err)
	}
	if !bytes.Contains(raw, []byte("tEXt")) || !bytes.Contains(raw, []byte("eXIf")) {
		t.Fatal("fixture must carry metadata chunks")
	}
	contentType, out, err := SanitizeCertificate(raw)
	if err != nil || contentType != "image/png" {
		t.Fatalf("type=%q err=%v", contentType, err)
	}
	for _, needle := range []string{"tEXt", "eXIf", "GPS-33.4489"} {
		if bytes.Contains(out, []byte(needle)) {
			t.Fatalf("sanitized PNG still contains %q", needle)
		}
	}
	img, err := png.Decode(bytes.NewReader(out))
	if err != nil || img.Bounds().Dx() != 40 || img.Bounds().Dy() != 20 {
		t.Fatalf("decoded=%v err=%v", img, err)
	}
}

func TestSanitizeCertificateAppliesExifOrientation(t *testing.T) {
	// Orientation 6: viewers turn the stored image 90° clockwise.
	_, out, err := SanitizeCertificate(withExif(encodeJPEG(t, testImage()), 6))
	if err != nil {
		t.Fatal(err)
	}
	img, err := jpeg.Decode(bytes.NewReader(out))
	if err != nil {
		t.Fatal(err)
	}
	if img.Bounds().Dx() != 20 || img.Bounds().Dy() != 40 {
		t.Fatalf("expected 20x40 after rotating, got %v", img.Bounds())
	}
	if r, _, b, _ := img.At(10, 5).RGBA(); r < b {
		t.Fatalf("top of the rotated image should be red, got r=%d b=%d", r, b)
	}
}

func TestSanitizeCertificateRejectsTooManyPixels(t *testing.T) {
	// 7000x7000 = 49M pixels, above the 40M cap; rejected from the header
	// alone (the fixture has no image data to decode).
	var buf bytes.Buffer
	buf.WriteString("\x89PNG\r\n\x1a\n")
	ihdr := make([]byte, 13)
	binary.BigEndian.PutUint32(ihdr[0:], 7000)
	binary.BigEndian.PutUint32(ihdr[4:], 7000)
	ihdr[8], ihdr[9] = 8, 2
	buf.Write(pngChunk("IHDR", ihdr))
	if _, _, err := SanitizeCertificate(buf.Bytes()); !errors.Is(err, ErrInvalidVaccineFile) {
		t.Fatalf("expected ErrInvalidVaccineFile, got %v", err)
	}
}

func TestSanitizeCertificateKeepsPDFUnchanged(t *testing.T) {
	pdf := []byte("%PDF-1.4\n1 0 obj\n<<>>\nendobj\n%%EOF")
	contentType, out, err := SanitizeCertificate(pdf)
	if err != nil || contentType != "application/pdf" || !bytes.Equal(out, pdf) {
		t.Fatalf("type=%q equal=%v err=%v", contentType, bytes.Equal(out, pdf), err)
	}
}

func TestSanitizeCertificateErrorPrecedence(t *testing.T) {
	big := append([]byte("%PDF-"), make([]byte, MaxVaccineCertificateBytes)...)
	if _, _, err := SanitizeCertificate(big); !errors.Is(err, ErrVaccineFileTooLarge) || errors.Is(err, ErrInvalidVaccineFile) {
		t.Fatalf("large: %v", err)
	}
	for name, data := range map[string][]byte{
		"empty":          nil,
		"html":           []byte("<html>"),
		"truncated jpeg": encodeJPEG(t, testImage())[:40],
	} {
		if _, _, err := SanitizeCertificate(data); !errors.Is(err, ErrInvalidVaccineFile) {
			t.Fatalf("%s: %v", name, err)
		}
	}
}

func TestEncodeCertificateJPEGStepsQualityDown(t *testing.T) {
	img := noisyImage(200, 200)
	sizeAt := func(q int) int {
		var buf bytes.Buffer
		if err := jpeg.Encode(&buf, img, &jpeg.Options{Quality: q}); err != nil {
			t.Fatal(err)
		}
		return buf.Len()
	}
	q90, q60 := sizeAt(90), sizeAt(60)
	if q60 >= q90 {
		t.Fatalf("fixture: q60=%d should be smaller than q90=%d", q60, q90)
	}
	out, err := encodeCertificateJPEG(img, q60)
	if err != nil || len(out) > q60 {
		t.Fatalf("len=%d limit=%d err=%v", len(out), q60, err)
	}
	if _, err := encodeCertificateJPEG(img, q60-1); !errors.Is(err, ErrVaccineFileTooLarge) {
		t.Fatalf("below q60 size: %v", err)
	}
}

func noisyImage(w, h int) *image.RGBA {
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	seed := uint32(1)
	for i := range img.Pix {
		seed = seed*1664525 + 1013904223
		img.Pix[i] = byte(seed >> 24)
	}
	return img
}
