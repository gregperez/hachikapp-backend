package domain

import (
	"strings"
	"time"
	"unicode/utf8"
)

const icsMaxLineOctets = 75

// VaccineICS renders an RFC 5545 all-day event for the next dose, with alarms
// 7 days before at 09:00 and on the day at 09:00. It returns ErrNotFound when
// the dose has no next date. A deworming gets its own title, PRODID and a UID
// that never matches a vaccine's.
func VaccineICS(v Vaccine, petName string, now time.Time) ([]byte, error) {
	if v.NextDueOn == nil {
		return nil, ErrNotFound
	}
	due := dateOnly(*v.NextDueOn)
	prodID := "-//Hachikapp//Vacunas//ES"
	uid := "vaccine-" + v.ID + "@hachikapp"
	summary := "Vacuna " + v.Name + " de " + petName
	description := "Próxima dosis. Última aplicación: " + dateOnly(v.AppliedOn).Format(vaccineDateLayout)
	if v.Kind.OrDefault() == DoseDeworming {
		prodID = "-//Hachikapp//Desparasitantes//ES"
		uid = "deworming-" + v.ID + "@hachikapp"
		summary = "Desparasitar a " + petName + ": " + v.Name
		description = "Próxima desparasitación. Última aplicación: " + dateOnly(v.AppliedOn).Format(vaccineDateLayout)
	}
	if v.Place != "" {
		description += ", " + v.Place
	}
	lines := []string{
		"BEGIN:VCALENDAR",
		"VERSION:2.0",
		"PRODID:" + prodID,
		"CALSCALE:GREGORIAN",
		"BEGIN:VEVENT",
		"UID:" + uid,
		"DTSTAMP:" + now.UTC().Format("20060102T150405Z"),
		"DTSTART;VALUE=DATE:" + due.Format("20060102"),
		"DTEND;VALUE=DATE:" + due.AddDate(0, 0, 1).Format("20060102"),
		"SUMMARY:" + icsEscape(summary),
		"DESCRIPTION:" + icsEscape(description),
		"BEGIN:VALARM",
		"ACTION:DISPLAY",
		"DESCRIPTION:" + icsEscape(summary),
		"TRIGGER:-P6DT15H",
		"END:VALARM",
		"BEGIN:VALARM",
		"ACTION:DISPLAY",
		"DESCRIPTION:" + icsEscape(summary),
		"TRIGGER:PT9H",
		"END:VALARM",
		"END:VEVENT",
		"END:VCALENDAR",
	}
	var b strings.Builder
	for _, line := range lines {
		foldICSLine(&b, line)
	}
	return []byte(b.String()), nil
}

func icsEscape(s string) string {
	s = strings.ReplaceAll(s, `\`, `\\`)
	s = strings.ReplaceAll(s, ";", `\;`)
	s = strings.ReplaceAll(s, ",", `\,`)
	s = strings.ReplaceAll(s, "\r\n", `\n`)
	s = strings.ReplaceAll(s, "\n", `\n`)
	s = strings.ReplaceAll(s, "\r", "")
	return s
}

// foldICSLine writes line with CRLF, folding at 75 octets (continuations start
// with one space) and never splitting a UTF-8 rune.
func foldICSLine(b *strings.Builder, line string) {
	limit := icsMaxLineOctets
	for len(line) > limit {
		cut := limit
		for cut > 0 && !utf8.RuneStart(line[cut]) {
			cut--
		}
		b.WriteString(line[:cut])
		b.WriteString("\r\n ")
		line = line[cut:]
		limit = icsMaxLineOctets - 1
	}
	b.WriteString(line)
	b.WriteString("\r\n")
}
