// Integration tests for the HTTP API, run against a real Postgres schema
// via internal/testdb. Skipped unless TEST_DATABASE_URL is set.

package httpapi

import (
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"

	"transitlog/backend/internal/store"
	"transitlog/backend/internal/testdb"
)

// testAPI is a running test server plus helpers for sending it requests.
type testAPI struct {
	t    *testing.T
	srv  *httptest.Server
	pool *pgxpool.Pool
}

// newTestAPI starts the full router over an empty, freshly migrated
// "httpapi_test" schema, with no file storage configured. The server is
// closed when the test ends.
func newTestAPI(t *testing.T) *testAPI {
	return newTestAPIWithFiles(t, nil)
}

// newTestAPIWithFiles is newTestAPI with files as the object storage.
func newTestAPIWithFiles(t *testing.T, files FileStore) *testAPI {
	pool := testdb.New(t, "httpapi_test")
	testdb.Truncate(t, pool)
	srv := httptest.NewServer(NewServer(pool, files, slog.New(slog.DiscardHandler)).Router())
	t.Cleanup(srv.Close)
	return &testAPI{t: t, srv: srv, pool: pool}
}

// do sends a request to the test server and returns the response with its
// body fully read. header is a list of alternating name/value pairs.
func (a *testAPI) do(method, path, body string, header ...string) (*http.Response, []byte) {
	a.t.Helper()
	var rdr io.Reader
	if body != "" {
		rdr = strings.NewReader(body)
	}
	req, _ := http.NewRequest(method, a.srv.URL+path, rdr)
	for i := 0; i+1 < len(header); i += 2 {
		req.Header.Set(header[i], header[i+1])
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		a.t.Fatal(err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	return resp, b
}

// mustStatus stops the test if resp's status code is not want, printing
// the body to help debugging.
func (a *testAPI) mustStatus(resp *http.Response, body []byte, want int) {
	a.t.Helper()
	if resp.StatusCode != want {
		a.t.Fatalf("%s %s: status %d, want %d; body: %s",
			resp.Request.Method, resp.Request.URL.Path, resp.StatusCode, want, body)
	}
}

// create POSTs body as a new shipment, requires 201, and returns the
// decoded response.
func (a *testAPI) create(body string) map[string]any {
	a.t.Helper()
	resp, b := a.do("POST", "/api/shipments", body)
	a.mustStatus(resp, b, http.StatusCreated)
	var out map[string]any
	_ = json.Unmarshal(b, &out)
	return out
}

// list GETs /api/shipments with the raw query string, requires 200, and
// returns the decoded envelope.
func (a *testAPI) list(query string) store.ListResult {
	a.t.Helper()
	resp, b := a.do("GET", "/api/shipments?"+query, "")
	a.mustStatus(resp, b, http.StatusOK)
	var out store.ListResult
	if err := json.Unmarshal(b, &out); err != nil {
		a.t.Fatal(err)
	}
	return out
}

// containers returns the container numbers of res's items in order, for
// compact comparisons.
func containers(res store.ListResult) []string {
	out := []string{}
	for _, sh := range res.Items {
		out = append(out, sh.ContainerNumber)
	}
	return out
}

// seedA and seedB are realistic shipments shared by several tests.
const (
	seedA = `{"container_number":"ABCU1234560","bol_number":"BOL0000001","mill":"Example Mill A",
		"price":"45000.00","destination":"Long Beach, CA","order_date":"2026-01-15","eta":"2026-02-10",
		"status":"in_transit","fulfillment_type":"warehouse_storage","warehouse_name":"Warehouse A",
		"notes":"4x40 HC containers, 50% deposit paid"}`
	seedB = `{"container_number":"XYZU7654323","bol_number":"BOL0000002","mill":"Example Mill B",
		"price":38000,"destination":"Baltimore, MD","order_date":"2026-01-05","eta":"2026-02-20",
		"status":"ordered"}`
)

// TestShipmentCRUD walks one shipment through create, get, put, patch and
// delete, checking the 409 (duplicate container), 400 (validation), 412
// (stale ETag) and 404 paths along the way.
func TestShipmentCRUD(t *testing.T) {
	a := newTestAPI(t)

	created := a.create(seedA)
	id := created["id"].(string)
	if created["price"] != "45000" && created["price"] != "45000.00" {
		t.Errorf("price should round-trip as an exact decimal string, got %v", created["price"])
	}

	// Duplicate container -> 409, not 500.
	resp, b := a.do("POST", "/api/shipments", seedA)
	a.mustStatus(resp, b, http.StatusConflict)

	// Another container on the same BoL is fine: BoLs cover many containers.
	// The container number is normalized (spaces removed, uppercased).
	other := a.create(`{"container_number":"abcu 999999 9","bol_number":"BOL0000001"}`)
	if other["container_number"] != "ABCU9999999" {
		t.Errorf("container_number not normalized: %v", other["container_number"])
	}
	if other["package_count"] != float64(0) || other["purchased_count"] != float64(0) {
		t.Errorf("new container should have no packs: %v", other)
	}

	// Validation failures -> 400.
	for _, body := range []string{
		`{"bol_number":"X"}`,
		`{"container_number":"C1"}`,
		`{"container_number":"C1","bol_number":"X","fulfillment_type":"warehouse_storage"}`,
		`{"container_number":"C1","bol_number":"X","bol_numbr":"typo"}`,
		`{"container_number":"C1","bol_number":"X","order_date":"02/10/2026"}`,
		`{"container_number":"C1","bol_number":"X","price":"-5"}`,
		`{"container_number":"C1","bol_number":"X","item_product":"removed field"}`,
	} {
		resp, b := a.do("POST", "/api/shipments", body)
		a.mustStatus(resp, b, http.StatusBadRequest)
	}

	// GET returns an ETag; sending the fetched object straight back via PUT
	// works even though it includes id/created_at/updated_at.
	resp, b = a.do("GET", "/api/shipments/"+id, "")
	a.mustStatus(resp, b, http.StatusOK)
	etag := resp.Header.Get("ETag")
	if etag == "" {
		t.Fatal("missing ETag")
	}
	resp, b = a.do("PUT", "/api/shipments/"+id, string(b), "If-Match", etag)
	a.mustStatus(resp, b, http.StatusOK)
	newETag := resp.Header.Get("ETag")
	if newETag == etag {
		t.Error("updated_at trigger did not bump the ETag")
	}

	// Reusing the old ETag is now stale -> 412.
	resp, b = a.do("PATCH", "/api/shipments/"+id, `{"status":"delivered"}`, "If-Match", etag)
	a.mustStatus(resp, b, http.StatusPreconditionFailed)

	// PATCH changes only what it names.
	resp, b = a.do("PATCH", "/api/shipments/"+id, `{"status":"arrived_port","notes":"at port"}`)
	a.mustStatus(resp, b, http.StatusOK)
	var patched map[string]any
	_ = json.Unmarshal(b, &patched)
	if patched["status"] != "arrived_port" || patched["mill"] != "Example Mill A" ||
		patched["warehouse_name"] != "Warehouse A" {
		t.Errorf("PATCH clobbered unrelated fields: %v", patched)
	}

	// Not found vs. bad id.
	resp, b = a.do("GET", "/api/shipments/00000000-0000-0000-0000-000000000000", "")
	a.mustStatus(resp, b, http.StatusNotFound)
	resp, b = a.do("GET", "/api/shipments/not-a-uuid", "")
	a.mustStatus(resp, b, http.StatusBadRequest)

	resp, b = a.do("DELETE", "/api/shipments/"+id, "")
	a.mustStatus(resp, b, http.StatusNoContent)
	resp, b = a.do("DELETE", "/api/shipments/"+id, "")
	a.mustStatus(resp, b, http.StatusNotFound)
}

// TestListSearchFilterSort checks the list endpoint: default ordering (null
// ETAs last), free-text search across every indexed field, LIKE escaping,
// multi-value and case-insensitive filters, date ranges, pagination, and
// 400s for bad parameters.
func TestListSearchFilterSort(t *testing.T) {
	a := newTestAPI(t)
	a.create(seedA)
	a.create(seedB)
	a.create(`{"container_number":"NODATE1","bol_number":"NODATE-1","mill":"Other Mill","status":"arrived_port"}`)

	res := a.list("")
	if res.Total != 3 || res.Page != 1 || res.PageSize != 50 {
		t.Errorf("envelope = total %d page %d size %d", res.Total, res.Page, res.PageSize)
	}
	// Default sort eta ASC, null ETAs last.
	if got := containers(res); strings.Join(got, ",") != "ABCU1234560,XYZU7654323,NODATE1" {
		t.Errorf("default order = %v", got)
	}
	if got := containers(a.list("sort=eta&dir=desc")); got[len(got)-1] != "NODATE1" {
		t.Errorf("nulls should sort last in DESC too: %v", got)
	}

	const (
		ca = "ABCU1234560"
		cb = "XYZU7654323"
	)
	cases := map[string][]string{
		"q=mill%20b":                      {cb}, // mill is searchable
		"q=BOL0000001":                    {ca}, // so is bol_number
		"q=abcu1234":                      {ca}, // and container_number
		"q=baltimore":                     {cb},
		"q=50%25":                         {ca}, // literal "50%", not a wildcard
		"q=5_%25":                         {},
		"bol_number=BOL0000002":           {cb},
		"status=ordered,in_transit":       {ca, cb},
		"status=ordered&status=delivered": {cb},
		"mill=example%20mill%20a":         {ca}, // case-insensitive
		"destination=Long%20Beach,%20CA":  {ca}, // the comma is part of the value
		"destination=Long%20Beach,%20CA&destination=Baltimore,%20MD": {ca, cb},
		"eta_from=2026-02-15": {cb},
		"eta_to=2026-02-15":   {ca},
		"order_date_from=2026-01-01&order_date_to=2026-01-10": {cb},
		"sort=container_number":                               {ca, "NODATE1", cb},
	}
	for q, want := range cases {
		if got := containers(a.list(q)); strings.Join(got, ",") != strings.Join(want, ",") {
			t.Errorf("%s: got %v, want %v", q, got, want)
		}
	}

	// Pagination: total reflects all matches, items only the page.
	page2 := a.list("page=2&page_size=2")
	if page2.Total != 3 || len(page2.Items) != 1 {
		t.Errorf("page 2: total %d, items %d", page2.Total, len(page2.Items))
	}

	for _, bad := range []string{"sort=price%3BDROP", "dir=sideways", "page=0", "page_size=500", "eta_from=yesterday"} {
		resp, b := a.do("GET", "/api/shipments?"+bad, "")
		a.mustStatus(resp, b, http.StatusBadRequest)
	}
}

// TestExportCSV checks that the CSV export honours filters, sets a text/csv
// content type, and prints prices with two decimals.
func TestExportCSV(t *testing.T) {
	a := newTestAPI(t)
	a.create(seedA)
	a.create(seedB)

	resp, b := a.do("GET", "/api/shipments/export.csv?status=ordered", "")
	a.mustStatus(resp, b, http.StatusOK)
	if ct := resp.Header.Get("Content-Type"); !strings.HasPrefix(ct, "text/csv") {
		t.Errorf("content type %q", ct)
	}
	lines := strings.Split(strings.TrimSpace(string(b)), "\n")
	if len(lines) != 2 || !strings.HasPrefix(lines[1], "XYZU7654323,BOL0000002,") || !strings.Contains(lines[1], ",38000.00,") {
		t.Errorf("unexpected CSV:\n%s", b)
	}
}

// TestExportCSVEscapesFormulas checks that text a spreadsheet would run as a
// formula is exported as plain text.
func TestExportCSVEscapesFormulas(t *testing.T) {
	a := newTestAPI(t)
	a.create(`{"container_number":"XYZU1111118","bol_number":"BOL0000003","mill":"=1+1",
		"destination":"@SUM(A1)","notes":"-5 days","fulfillment_type":"warehouse_storage","warehouse_name":"+A"}`)

	resp, b := a.do("GET", "/api/shipments/export.csv", "")
	a.mustStatus(resp, b, http.StatusOK)
	for _, want := range []string{",'=1+1,", ",'@SUM(A1),", ",'-5 days,", ",'+A,"} {
		if !strings.Contains(string(b), want) {
			t.Errorf("export lacks %q:\n%s", want, b)
		}
	}
}

// TestExportCSVDatabaseError checks that a failed export is a 500, not a
// 200 with an incomplete file.
func TestExportCSVDatabaseError(t *testing.T) {
	a := newTestAPI(t)
	a.pool.Close()
	resp, b := a.do("GET", "/api/shipments/export.csv", "")
	a.mustStatus(resp, b, http.StatusInternalServerError)
	if cd := resp.Header.Get("Content-Disposition"); cd != "" {
		t.Errorf("failed export still offers a download: %q", cd)
	}
}

// TestDatabaseErrorIsNot404 checks that a database failure surfaces as a
// 500 rather than a misleading 404, and that the underlying error text is
// not leaked to the client.
func TestDatabaseErrorIsNot404(t *testing.T) {
	a := newTestAPI(t)
	a.pool.Close()
	resp, b := a.do("GET", "/api/shipments/00000000-0000-0000-0000-000000000000", "")
	a.mustStatus(resp, b, http.StatusInternalServerError)
	if strings.Contains(string(b), "closed") {
		t.Errorf("internal error details leaked to client: %s", b)
	}
}

// TestPatchBOL updates status and ETA on every container of one BoL, and
// checks that other BoLs are untouched and bad requests are rejected.
func TestPatchBOL(t *testing.T) {
	a := newTestAPI(t)
	for _, c := range []string{"XYZU1111118", "XYZU2222224", "XYZU3333330"} {
		a.create(`{"container_number":"` + c + `","bol_number":"BOL0000003","status":"ordered"}`)
	}
	a.create(seedB) // BOL0000002, untouched

	resp, b := a.do("PATCH", "/api/shipments?bol_number=BOL0000003", `{"status":"in_transit","eta":"2026-03-01"}`)
	a.mustStatus(resp, b, http.StatusOK)
	if !strings.Contains(string(b), `"updated":3`) {
		t.Errorf("body = %s, want updated 3", b)
	}
	res := a.list("bol_number=BOL0000003")
	for _, sh := range res.Items {
		if sh.Status != "in_transit" || !sh.ETA.Valid || sh.ETA.Time.Format("2006-01-02") != "2026-03-01" {
			t.Errorf("%s not updated: %s %v", sh.ContainerNumber, sh.Status, sh.ETA)
		}
	}
	if got := a.list("bol_number=BOL0000002").Items[0]; got.Status != "ordered" {
		t.Errorf("other BoL changed: %s", got.Status)
	}

	// eta: null clears it; status is left alone when omitted.
	resp, b = a.do("PATCH", "/api/shipments?bol_number=BOL0000003", `{"eta":null}`)
	a.mustStatus(resp, b, http.StatusOK)
	if sh := a.list("bol_number=BOL0000003").Items[0]; sh.ETA.Valid || sh.Status != "in_transit" {
		t.Errorf("after clearing eta: %s %v", sh.Status, sh.ETA)
	}

	resp, b = a.do("PATCH", "/api/shipments?bol_number=NOPE", `{"status":"delivered"}`)
	a.mustStatus(resp, b, http.StatusNotFound)
	for _, c := range []struct{ query, body string }{
		{"", `{"status":"delivered"}`},                               // no bol_number
		{"?bol_number=BOL0000003", `{}`},                             // nothing to change
		{"?bol_number=BOL0000003", `{"status":"lost"}`},              // bad status
		{"?bol_number=BOL0000003", `{"eta":"03/01/2026"}`},           // bad date
		{"?bol_number=BOL0000003", `{"mill":"only status and eta"}`}, // unknown field
	} {
		resp, b := a.do("PATCH", "/api/shipments"+c.query, c.body)
		a.mustStatus(resp, b, http.StatusBadRequest)
	}
}
