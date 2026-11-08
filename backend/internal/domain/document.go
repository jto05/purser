// Document types: an uploaded PDF (packing list, BoL, waybill) and the
// containers it is linked to.

package domain

import (
	"path"
	"strings"
	"time"
	"unicode"

	"github.com/google/uuid"
)

// Document is an uploaded file. The bytes live in object storage under
// S3Key; this is the metadata kept in Postgres.
type Document struct {
	ID               uuid.UUID `json:"id"`
	OriginalFilename string    `json:"original_filename"`
	ContentType      string    `json:"content_type"`
	SizeBytes        int64     `json:"size_bytes"`
	// SHA256 is the hex digest of the file, used to recognize re-uploads.
	SHA256     string    `json:"sha256"`
	UploadedAt time.Time `json:"uploaded_at"`
	// ShipmentIDs are the containers the document is linked to, oldest
	// link first. Never nil, so it encodes as [] rather than null.
	ShipmentIDs []uuid.UUID `json:"shipment_ids"`
	// S3Key is internal: clients download through the API, which signs a
	// short-lived URL.
	S3Key string `json:"-"`
}

// maxFilenameRunes bounds a stored filename. Longer names are cut, not
// rejected: the name is only shown to people and used for downloads.
const maxFilenameRunes = 255

// NormalizeFilename turns the filename a browser sent into one that is safe
// to store and to put in a Content-Disposition header: it drops any
// directory part (browsers on Windows may send C:\...\file.pdf), removes
// control characters, trims spaces and caps the length. An empty result
// becomes "document.pdf".
func NormalizeFilename(name string) string {
	name = path.Base(strings.ReplaceAll(name, `\`, "/"))
	name = strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return -1
		}
		return r
	}, name)
	name = strings.TrimSpace(name)
	if r := []rune(name); len(r) > maxFilenameRunes {
		name = strings.TrimSpace(string(r[:maxFilenameRunes]))
	}
	if name == "" || name == "." || name == "/" {
		return "document.pdf"
	}
	return name
}
