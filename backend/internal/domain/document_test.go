package domain

import (
	"strings"
	"testing"
)

func TestNormalizeFilename(t *testing.T) {
	for in, want := range map[string]string{
		"PL ABCU1234560.pdf":                "PL ABCU1234560.pdf",
		`C:\Users\client\Desktop\HBL 1.pdf`: "HBL 1.pdf",
		"../../etc/passwd":                  "passwd",
		"  spaced.pdf  ":                    "spaced.pdf",
		"bad\r\nname\x00.pdf":               "badname.pdf",
		"Спецификация №50.pdf":              "Спецификация №50.pdf",
		"":                                  "document.pdf",
		"/":                                 "document.pdf",
		strings.Repeat("я", 300) + ".pdf":   strings.Repeat("я", 255),
	} {
		if got := NormalizeFilename(in); got != want {
			t.Errorf("NormalizeFilename(%q) = %q, want %q", in, got, want)
		}
	}
}
