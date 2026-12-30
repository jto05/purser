// Integration tests for the document endpoints, over an in-memory fake of
// S3. Skipped unless TEST_DATABASE_URL is set.

package httpapi

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"
)

// fakeFiles is an in-memory FileStore. Its presigned URLs aren't
// fetchable; they just show which key and filename were signed.
type fakeFiles struct {
	mu      sync.Mutex
	objects map[string][]byte
	// onUpload, when set, runs after each stored object.
	onUpload func(key string)
}

func newFakeFiles() *fakeFiles { return &fakeFiles{objects: map[string][]byte{}} }

func (f *fakeFiles) Upload(_ context.Context, key, _ string, body io.Reader) error {
	b, err := io.ReadAll(body)
	if err != nil {
		return err
	}
	f.mu.Lock()
	f.objects[key] = b
	f.mu.Unlock()
	if f.onUpload != nil {
		f.onUpload(key)
	}
	return nil
}

func (f *fakeFiles) Delete(_ context.Context, key string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	delete(f.objects, key)
	return nil
}

func (f *fakeFiles) PresignedDownloadURL(_ context.Context, key, filename string, _ time.Duration) (string, error) {
	return "https://files.test/" + key + "?filename=" + url.QueryEscape(filename), nil
}

// count returns how many objects are stored.
func (f *fakeFiles) count() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.objects)
}

// formField is one multipart field: a file when filename is set.
type formField struct {
	name, filename, value string
}

// upload POSTs fields to /api/documents as multipart/form-data.
func (a *testAPI) upload(fields ...formField) (*http.Response, []byte) {
	a.t.Helper()
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	for _, f := range fields {
		var w io.Writer
		var err error
		if f.filename != "" {
			w, err = mw.CreateFormFile(f.name, f.filename)
		} else {
			w, err = mw.CreateFormField(f.name)
		}
		if err != nil {
			a.t.Fatal(err)
		}
		_, _ = io.WriteString(w, f.value)
	}
	_ = mw.Close()
	return a.do("POST", "/api/documents", buf.String(), "Content-Type", mw.FormDataContentType())
}

// file and link build the two kinds of upload field.
func file(name, content string) formField { return formField{"file", name, content} }
func link(shipmentID string) formField    { return formField{name: "shipment_id", value: shipmentID} }

// document decodes a document response.
func document(t *testing.T, b []byte) map[string]any {
	t.Helper()
	var d map[string]any
	if err := json.Unmarshal(b, &d); err != nil {
		t.Fatalf("decode %s: %v", b, err)
	}
	return d
}

// linked returns a document's shipment_ids as strings.
func linked(d map[string]any) []string {
	var out []string
	for _, v := range d["shipment_ids"].([]any) {
		out = append(out, v.(string))
	}
	return out
}

const (
	pdf1 = "%PDF-1.4 packing list one"
	pdf2 = "%PDF-1.7 bill of lading"
)

// TestDocuments covers upload with deduplication, validation and cleanup
// of the stored file on failure, listing, download redirects, linking and
// unlinking, and what deletes cascade to.
func TestDocuments(t *testing.T) {
	files := newFakeFiles()
	a := newTestAPIWithFiles(t, files)
	boxA := a.create(seedA)["id"].(string)
	boxB := a.create(seedB)["id"].(string)

	// New file: stored, linked, 201.
	resp, b := a.upload(file("PL XYZU1111113.pdf", pdf1), link(boxA))
	a.mustStatus(resp, b, http.StatusCreated)
	doc := document(t, b)
	docID := doc["id"].(string)
	if doc["original_filename"] != "PL XYZU1111113.pdf" || doc["content_type"] != "application/pdf" ||
		doc["size_bytes"] != float64(len(pdf1)) || len(doc["sha256"].(string)) != 64 {
		t.Errorf("created document: %v", doc)
	}
	if _, ok := doc["s3_key"]; ok {
		t.Error("s3_key must not be exposed")
	}
	if got := linked(doc); len(got) != 1 || got[0] != boxA {
		t.Errorf("shipment_ids = %v, want [%s]", got, boxA)
	}
	if files.count() != 1 {
		t.Errorf("stored objects = %d, want 1", files.count())
	}

	// Same bytes under another name: the existing document, now also
	// linked to B, and nothing stored twice.
	resp, b = a.upload(file("copy.pdf", pdf1), link(boxB), link(boxA))
	a.mustStatus(resp, b, http.StatusOK)
	again := document(t, b)
	if again["id"] != docID || again["original_filename"] != "PL XYZU1111113.pdf" {
		t.Errorf("re-upload returned %v, want document %s", again, docID)
	}
	if got := linked(again); len(got) != 2 || got[0] != boxA || got[1] != boxB {
		t.Errorf("shipment_ids after re-upload = %v, want [A B]", got)
	}
	if files.count() != 1 {
		t.Errorf("stored objects after re-upload = %d, want 1", files.count())
	}

	// Client errors, and a failed link must not leave the file behind.
	big := "%PDF-" + strings.Repeat("x", maxDocumentBytes)
	for name, tc := range map[string]struct {
		fields []formField
		want   int
	}{
		"not a PDF":        {[]formField{file("a.pdf", "PK\x03\x04 zip")}, http.StatusUnsupportedMediaType},
		"empty":            {[]formField{file("a.pdf", "")}, http.StatusBadRequest},
		"no file":          {[]formField{link(boxA)}, http.StatusBadRequest},
		"two files":        {[]formField{file("a.pdf", pdf2), file("b.pdf", pdf2)}, http.StatusBadRequest},
		"bad shipment_id":  {[]formField{file("a.pdf", pdf2), link("nope")}, http.StatusBadRequest},
		"unknown field":    {[]formField{file("a.pdf", pdf2), {name: "status", value: "x"}}, http.StatusBadRequest},
		"too large":        {[]formField{file("a.pdf", big)}, http.StatusRequestEntityTooLarge},
		"unknown shipment": {[]formField{file("a.pdf", pdf2), link("00000000-0000-0000-0000-000000000000")}, http.StatusNotFound},
	} {
		resp, b := a.upload(tc.fields...)
		if resp.StatusCode != tc.want {
			t.Errorf("%s: status %d, want %d; body %s", name, resp.StatusCode, tc.want, b)
		}
	}
	resp, b = a.do("POST", "/api/documents", `{"file":"x"}`, "Content-Type", "application/json")
	a.mustStatus(resp, b, http.StatusBadRequest)
	if files.count() != 1 {
		t.Errorf("stored objects after rejected uploads = %d, want 1", files.count())
	}

	// A Windows-style path is cut to the file name.
	resp, b = a.upload(file(`C:\Users\client\Desktop\HBL ABC123.pdf`, pdf2))
	a.mustStatus(resp, b, http.StatusCreated)
	bol := document(t, b)
	bolID := bol["id"].(string)
	if bol["original_filename"] != "HBL ABC123.pdf" || len(linked(bol)) != 0 {
		t.Errorf("unlinked upload: %v", bol)
	}

	// Listing.
	list := a.getJSON("/api/documents?page_size=1")
	if list["total"] != float64(2) || len(list["items"].([]any)) != 1 ||
		list["items"].([]any)[0].(map[string]any)["id"] != bolID {
		t.Errorf("list page 1: %v", list)
	}
	resp, b = a.do("GET", "/api/documents?page_size=0", "")
	a.mustStatus(resp, b, http.StatusBadRequest)
	resp, b = a.do("GET", "/api/shipments/"+boxA+"/documents", "")
	a.mustStatus(resp, b, http.StatusOK)
	if !strings.Contains(string(b), docID) || strings.Contains(string(b), bolID) {
		t.Errorf("container A documents: %s", b)
	}
	resp, b = a.do("GET", "/api/shipments/00000000-0000-0000-0000-000000000000/documents", "")
	a.mustStatus(resp, b, http.StatusNotFound)

	// Download: a redirect to a fresh presigned URL, never cached.
	noFollow := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error {
		return http.ErrUseLastResponse
	}}
	dl, err := noFollow.Get(a.srv.URL + "/api/documents/" + docID + "/download")
	if err != nil {
		t.Fatal(err)
	}
	dl.Body.Close()
	loc := dl.Header.Get("Location")
	if dl.StatusCode != http.StatusFound || dl.Header.Get("Cache-Control") != "no-store" ||
		!strings.HasPrefix(loc, "https://files.test/documents/"+docID+".pdf?") ||
		!strings.Contains(loc, url.QueryEscape("PL XYZU1111113.pdf")) {
		t.Errorf("download: status %d, Location %q, Cache-Control %q",
			dl.StatusCode, loc, dl.Header.Get("Cache-Control"))
	}

	// Linking is idempotent; unlinking twice is a 404 the second time.
	for range 2 {
		resp, b = a.do("PUT", "/api/documents/"+bolID+"/shipments/"+boxB, "")
		a.mustStatus(resp, b, http.StatusNoContent)
	}
	if got := linked(a.getJSON("/api/documents/" + bolID)); len(got) != 1 || got[0] != boxB {
		t.Errorf("after link: %v", got)
	}
	for path, want := range map[string]int{
		"/api/documents/" + bolID + "/shipments/00000000-0000-0000-0000-000000000000": http.StatusNotFound,
		"/api/documents/00000000-0000-0000-0000-000000000000/shipments/" + boxB:       http.StatusNotFound,
		"/api/documents/nope/shipments/" + boxB:                                       http.StatusBadRequest,
	} {
		resp, b = a.do("PUT", path, "")
		if resp.StatusCode != want {
			t.Errorf("PUT %s: status %d, want %d; body %s", path, resp.StatusCode, want, b)
		}
	}
	resp, b = a.do("DELETE", "/api/documents/"+bolID+"/shipments/"+boxB, "")
	a.mustStatus(resp, b, http.StatusNoContent)
	resp, b = a.do("DELETE", "/api/documents/"+bolID+"/shipments/"+boxB, "")
	a.mustStatus(resp, b, http.StatusNotFound)

	// Deleting a container removes only its links.
	resp, b = a.do("DELETE", "/api/shipments/"+boxA, "")
	a.mustStatus(resp, b, http.StatusNoContent)
	if got := linked(a.getJSON("/api/documents/" + docID)); len(got) != 1 || got[0] != boxB {
		t.Errorf("after deleting container A: %v", got)
	}

	// Deleting a document removes the stored file too.
	resp, b = a.do("DELETE", "/api/documents/"+docID, "")
	a.mustStatus(resp, b, http.StatusNoContent)
	resp, b = a.do("GET", "/api/documents/"+docID, "")
	a.mustStatus(resp, b, http.StatusNotFound)
	resp, b = a.do("DELETE", "/api/documents/"+docID, "")
	a.mustStatus(resp, b, http.StatusNotFound)
	if files.count() != 1 {
		t.Errorf("stored objects after delete = %d, want 1 (the BoL)", files.count())
	}
	if a.getJSON("/api/shipments/" + boxB)["id"] != boxB {
		t.Error("deleting a document must not touch its containers")
	}
}

// TestUploadKeepsFileOfSavedDocument checks that when saving reports an
// error although the row exists, as after a lost commit reply, the stored
// file is kept.
func TestUploadKeepsFileOfSavedDocument(t *testing.T) {
	files := newFakeFiles()
	a := newTestAPIWithFiles(t, files)
	// Writing the row first makes the handler's own insert fail on the
	// duplicate id.
	files.onUpload = func(key string) {
		id := strings.TrimSuffix(strings.TrimPrefix(key, "documents/"), ".pdf")
		if _, err := a.pool.Exec(context.Background(), `
			INSERT INTO documents (id, sha256, s3_key, original_filename, content_type, size_bytes)
			VALUES ($1, $2, $3, 'a.pdf', 'application/pdf', 1)`, id, strings.Repeat("0", 64), key); err != nil {
			t.Errorf("insert row: %v", err)
		}
	}
	resp, b := a.upload(file("a.pdf", pdf1))
	a.mustStatus(resp, b, http.StatusInternalServerError)
	if files.count() != 1 {
		t.Errorf("stored objects = %d, want 1: the saved document lost its file", files.count())
	}
}

// TestReuploadRestoresMissingFile checks that uploading a known file again
// puts back a stored object that went missing.
func TestReuploadRestoresMissingFile(t *testing.T) {
	files := newFakeFiles()
	a := newTestAPIWithFiles(t, files)
	resp, b := a.upload(file("a.pdf", pdf1))
	a.mustStatus(resp, b, http.StatusCreated)
	key := "documents/" + document(t, b)["id"].(string) + ".pdf"
	_ = files.Delete(context.Background(), key)

	resp, b = a.upload(file("a.pdf", pdf1))
	a.mustStatus(resp, b, http.StatusOK)
	files.mu.Lock()
	defer files.mu.Unlock()
	if string(files.objects[key]) != pdf1 {
		t.Errorf("stored file not restored: %q", files.objects[key])
	}
}

// TestDocumentsWithoutStorage checks that without S3 the endpoints needing
// the file answer 503, and the metadata endpoints still work.
func TestDocumentsWithoutStorage(t *testing.T) {
	a := newTestAPI(t)
	resp, b := a.upload(file("a.pdf", pdf1))
	a.mustStatus(resp, b, http.StatusServiceUnavailable)
	resp, b = a.do("GET", "/api/documents/00000000-0000-0000-0000-000000000000/download", "")
	a.mustStatus(resp, b, http.StatusServiceUnavailable)
	resp, b = a.do("GET", "/api/documents", "")
	a.mustStatus(resp, b, http.StatusOK)
}

// TestSlowUploadIsSaved checks that a file still gets saved when receiving
// it used up the router's request timeout.
func TestSlowUploadIsSaved(t *testing.T) {
	files := newFakeFiles()
	a := newTestAPIWithFiles(t, files)

	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	w, err := mw.CreateFormFile("file", "slow.pdf")
	if err != nil {
		t.Fatal(err)
	}
	_, _ = io.WriteString(w, pdf1)
	_ = mw.Close()

	expired, cancel := context.WithDeadline(context.Background(), time.Now().Add(-time.Second))
	defer cancel()
	req := httptest.NewRequestWithContext(expired, "POST", "/api/documents", &buf)
	req.Header.Set("Content-Type", mw.FormDataContentType())
	rec := httptest.NewRecorder()
	NewServer(a.pool, files, slog.New(slog.DiscardHandler)).handleUploadDocument(rec, req)
	if rec.Code != http.StatusCreated {
		t.Fatalf("status %d, want 201; body %s", rec.Code, rec.Body)
	}
	if files.count() != 1 {
		t.Errorf("stored objects = %d, want 1", files.count())
	}
}
