// Integration tests for the pack endpoints. Skipped unless
// TEST_DATABASE_URL is set.

package httpapi

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
)

// createPacks POSTs body to a container's packs, requires 201, and returns
// the created packs.
func (a *testAPI) createPacks(shipmentID, body string) []map[string]any {
	a.t.Helper()
	resp, b := a.do("POST", "/api/shipments/"+shipmentID+"/packages", body)
	a.mustStatus(resp, b, http.StatusCreated)
	var out []map[string]any
	_ = json.Unmarshal(b, &out)
	return out
}

// getJSON GETs path, requires 200, and decodes the body into a map.
func (a *testAPI) getJSON(path string) map[string]any {
	a.t.Helper()
	resp, b := a.do("GET", path, "")
	a.mustStatus(resp, b, http.StatusOK)
	var out map[string]any
	_ = json.Unmarshal(b, &out)
	return out
}

// TestPackages covers creating grouped and itemized packs, the pack counts
// on the container, validation and conflict errors, editing (including
// setting a PO and moving a pack), search by PO, and delete/cascade.
func TestPackages(t *testing.T) {
	a := newTestAPI(t)
	box := a.create(seedA)["id"].(string)
	other := a.create(seedB)["id"].(string)

	// A grouped packing-list line: 3 identical packs in one call.
	grouped := a.createPacks(box, `{"product":"Birch Plywood","grade":"B/BB","surface":"S2S",
		"width_mm":1525,"length_mm":1525,"thickness_mm":12,"quantity":33,"volume_m3":0.921,"count":3}`)
	if len(grouped) != 3 || grouped[0]["purchased"] != false || grouped[0]["quantity"] != float64(33) {
		t.Fatalf("grouped create: %v", grouped)
	}

	// An itemized pack with its own pack number and weight.
	numbered := a.createPacks(box, `{"pack_number":"P-0001","product":"Birch Plywood","grade":"II/II (BB/BB)",
		"thickness_mm":15,"quantity":26,"weight_kg":810}`)
	if len(numbered) != 1 || numbered[0]["pack_number"] != "P-0001" {
		t.Fatalf("numbered create: %v", numbered)
	}

	sh := a.getJSON("/api/shipments/" + box)
	if sh["package_count"] != float64(4) || sh["purchased_count"] != float64(0) {
		t.Errorf("counts after create: %v / %v", sh["package_count"], sh["purchased_count"])
	}

	// Errors.
	for body, want := range map[string]int{
		`{"pack_number":"P-0001","quantity":26}`:           http.StatusConflict,   // duplicate pack number
		`{"pack_number":"P-0002","quantity":26,"count":2}`: http.StatusBadRequest, // count>1 with a number
		`{"quantity":0}`:                      http.StatusBadRequest, // no sheets
		`{"quantity":5,"thickness_mm":-1}`:    http.StatusBadRequest,
		`{"quantity":5,"count":0}`:            http.StatusBadRequest,
		`{"quantity":5,"weight_kg":1e9}`:      http.StatusBadRequest, // overflows numeric(8,1)
		`{"quantity":5,"purchased":true}`:     http.StatusBadRequest, // read-only, not accepted on create
		`{"quantity":5,"customer_po":"typo"}`: http.StatusBadRequest,
	} {
		resp, b := a.do("POST", "/api/shipments/"+box+"/packages", body)
		if resp.StatusCode != want {
			t.Errorf("%s: status %d, want %d; body %s", body, resp.StatusCode, want, b)
		}
	}
	resp, b := a.do("POST", "/api/shipments/00000000-0000-0000-0000-000000000000/packages", `{"quantity":5}`)
	a.mustStatus(resp, b, http.StatusNotFound)
	resp, b = a.do("GET", "/api/shipments/00000000-0000-0000-0000-000000000000/packages", "")
	a.mustStatus(resp, b, http.StatusNotFound)

	// List.
	resp, b = a.do("GET", "/api/shipments/"+box+"/packages", "")
	a.mustStatus(resp, b, http.StatusOK)
	var listed []map[string]any
	_ = json.Unmarshal(b, &listed)
	if len(listed) != 4 {
		t.Errorf("listed %d packs, want 4", len(listed))
	}

	// PUT the fetched pack back with a PO: it becomes purchased.
	packID := grouped[0]["id"].(string)
	resp, b = a.do("GET", "/api/packages/"+packID, "")
	a.mustStatus(resp, b, http.StatusOK)
	firstTag := resp.Header.Get("ETag")
	var pack map[string]any
	_ = json.Unmarshal(b, &pack)
	pack["customer_po_number"] = "  PO-1001 "
	body, _ := json.Marshal(pack)
	resp, b = a.do("PUT", "/api/packages/"+packID, string(body), "If-Match", firstTag)
	a.mustStatus(resp, b, http.StatusOK)
	soldTag := resp.Header.Get("ETag")
	var updated map[string]any
	_ = json.Unmarshal(b, &updated)
	if updated["customer_po_number"] != "PO-1001" || updated["purchased"] != true {
		t.Errorf("PO not applied: %v", updated)
	}
	if got := a.getJSON("/api/shipments/" + box)["purchased_count"]; got != float64(1) {
		t.Errorf("purchased_count = %v, want 1", got)
	}

	// A PUT without If-Match, or from a copy read before the sale, can't
	// erase the PO.
	resp, b = a.do("PUT", "/api/packages/"+packID, `{"quantity":33}`)
	a.mustStatus(resp, b, http.StatusPreconditionRequired)
	resp, b = a.do("PUT", "/api/packages/"+packID, `{"quantity":33}`, "If-Match", firstTag)
	a.mustStatus(resp, b, http.StatusPreconditionFailed)
	if got := a.getJSON("/api/packages/" + packID)["customer_po_number"]; got != "PO-1001" {
		t.Errorf("stale PUT changed the PO to %v", got)
	}
	resp, b = a.do("PUT", "/api/packages/00000000-0000-0000-0000-000000000000",
		`{"shipment_id":"`+box+`","quantity":33}`, "If-Match", soldTag)
	a.mustStatus(resp, b, http.StatusNotFound)

	// Search finds the container by a pack's PO and by a pack number.
	for _, q := range []string{"q=po-1001", "q=P-0001"} {
		if got := containers(a.list(q)); len(got) != 1 || got[0] != "ABCU1234560" {
			t.Errorf("%s: got %v", q, got)
		}
	}

	// Move the pack to another container.
	resp, b = a.do("PUT", "/api/packages/"+packID,
		`{"shipment_id":"`+other+`","quantity":33,"customer_po_number":"PO-1001"}`, "If-Match", soldTag)
	a.mustStatus(resp, b, http.StatusOK)
	movedTag := resp.Header.Get("ETag")
	if got := a.getJSON("/api/shipments/" + other)["purchased_count"]; got != float64(1) {
		t.Errorf("moved pack not counted in target container: %v", got)
	}
	resp, b = a.do("PUT", "/api/packages/"+packID,
		`{"shipment_id":"00000000-0000-0000-0000-000000000000","quantity":33}`, "If-Match", movedTag)
	a.mustStatus(resp, b, http.StatusNotFound)

	// Delete one pack, then the container: its packs go with it.
	resp, b = a.do("DELETE", "/api/packages/"+packID, "")
	a.mustStatus(resp, b, http.StatusNoContent)
	resp, b = a.do("DELETE", "/api/packages/"+packID, "")
	a.mustStatus(resp, b, http.StatusNotFound)

	resp, b = a.do("DELETE", "/api/shipments/"+box, "")
	a.mustStatus(resp, b, http.StatusNoContent)
	resp, b = a.do("GET", "/api/packages/"+numbered[0]["id"].(string), "")
	a.mustStatus(resp, b, http.StatusNotFound)
	resp, b = a.do("GET", "/api/packages/not-a-uuid", "")
	a.mustStatus(resp, b, http.StatusBadRequest)
}

// TestAssignPO sells 10 of a container's 40 packs, then checks the counts,
// the all-or-nothing rule for unknown ids and packs sold to someone else
// (including two sales racing for the same packs), un-assigning with null, and the
// request validation.
func TestAssignPO(t *testing.T) {
	a := newTestAPI(t)
	box := a.create(seedA)["id"].(string)
	packs := a.createPacks(box, `{"quantity":33,"thickness_mm":12,"count":40}`)

	ids := []string{}
	for _, p := range packs[:10] {
		ids = append(ids, `"`+p["id"].(string)+`"`)
	}
	sold := "[" + strings.Join(ids, ",") + "]"

	assign := func(body string) (*http.Response, map[string]any) {
		resp, b := a.do("POST", "/api/packages/assign-po", body)
		var out map[string]any
		_ = json.Unmarshal(b, &out)
		return resp, out
	}

	// Duplicate ids count once.
	resp, out := assign(`{"package_ids":` + sold[:len(sold)-1] + `,` + ids[0] + `],"customer_po_number":" PO-2001 "}`)
	if resp.StatusCode != http.StatusOK || out["updated"] != float64(10) {
		t.Fatalf("assign: %d %v", resp.StatusCode, out)
	}
	sh := a.getJSON("/api/shipments/" + box)
	if sh["package_count"] != float64(40) || sh["purchased_count"] != float64(10) {
		t.Errorf("counts = %v / %v, want 40 / 10", sh["package_count"], sh["purchased_count"])
	}
	if p := a.getJSON("/api/packages/" + packs[0]["id"].(string)); p["customer_po_number"] != "PO-2001" {
		t.Errorf("PO not trimmed/applied: %v", p["customer_po_number"])
	}

	// One unknown id: nothing changes.
	unknown := `["` + packs[10]["id"].(string) + `","00000000-0000-0000-0000-000000000000"]`
	resp, _ = assign(`{"package_ids":` + unknown + `,"customer_po_number":"PO-9"}`)
	if resp.StatusCode != http.StatusNotFound {
		t.Errorf("unknown id: status %d, want 404", resp.StatusCode)
	}
	if got := a.getJSON("/api/shipments/" + box)["purchased_count"]; got != float64(10) {
		t.Errorf("partial update leaked through: purchased_count %v", got)
	}

	// One pack already sold under another PO: 409 names it, nothing changes.
	soldID, freeID := packs[0]["id"].(string), packs[10]["id"].(string)
	mixed := `["` + freeID + `","` + soldID + `"]`
	resp, out = assign(`{"package_ids":` + mixed + `,"customer_po_number":"PO-9"}`)
	if resp.StatusCode != http.StatusConflict {
		t.Fatalf("already sold: status %d, want 409", resp.StatusCode)
	}
	if got, _ := out["package_ids"].([]any); len(got) != 1 || got[0] != soldID {
		t.Errorf("conflicting packs = %v, want [%s]", out["package_ids"], soldID)
	}
	if got := a.getJSON("/api/packages/" + soldID)["customer_po_number"]; got != "PO-2001" {
		t.Errorf("sold pack's PO became %v", got)
	}
	if got := a.getJSON("/api/packages/" + freeID)["customer_po_number"]; got != nil {
		t.Errorf("free pack was sold by a refused request: %v", got)
	}

	// Repeating the same PO is fine.
	if resp, _ = assign(`{"package_ids":` + sold + `,"customer_po_number":"PO-2001"}`); resp.StatusCode != http.StatusOK {
		t.Errorf("same PO again: status %d, want 200", resp.StatusCode)
	}

	// Two sales race for the same free packs: exactly one wins.
	raceIDs := `["` + packs[20]["id"].(string) + `","` + packs[21]["id"].(string) + `"]`
	statuses := make(chan int, 2)
	for _, po := range []string{"PO-A", "PO-B"} {
		go func() {
			resp, err := http.Post(a.srv.URL+"/api/packages/assign-po", "application/json",
				strings.NewReader(`{"package_ids":`+raceIDs+`,"customer_po_number":"`+po+`"}`))
			if err != nil {
				statuses <- 0
				return
			}
			resp.Body.Close()
			statuses <- resp.StatusCode
		}()
	}
	if x, y := <-statuses, <-statuses; min(x, y) != http.StatusOK || max(x, y) != http.StatusConflict {
		t.Errorf("racing sales: statuses %d and %d, want 200 and 409", x, y)
	}
	if resp, _ = assign(`{"package_ids":` + raceIDs + `,"customer_po_number":null}`); resp.StatusCode != http.StatusOK {
		t.Fatalf("clear raced packs: status %d", resp.StatusCode)
	}

	// null un-assigns.
	resp, out = assign(`{"package_ids":` + sold + `,"customer_po_number":null}`)
	if resp.StatusCode != http.StatusOK || out["updated"] != float64(10) {
		t.Fatalf("unassign: %d %v", resp.StatusCode, out)
	}
	if got := a.getJSON("/api/shipments/" + box)["purchased_count"]; got != float64(0) {
		t.Errorf("purchased_count after unassign = %v", got)
	}

	for _, bad := range []string{
		`{"package_ids":[],"customer_po_number":"PO-1"}`,
		`{"package_ids":` + sold + `}`, // missing PO key
		`{"package_ids":` + sold + `,"customer_po_number":42}`,
		`{"package_ids":["nope"],"customer_po_number":"PO-1"}`,
	} {
		if resp, _ := assign(bad); resp.StatusCode != http.StatusBadRequest {
			t.Errorf("%s: status %d, want 400", bad, resp.StatusCode)
		}
	}
}

// TestCreateShipmentWithPackages records a whole packing list in one
// request, checks it rolls back completely when any pack fails, and that
// packages are refused on replace/patch.
func TestCreateShipmentWithPackages(t *testing.T) {
	a := newTestAPI(t)

	// A mixed container: three grouped lines plus two numbered packs.
	resp, b := a.do("POST", "/api/shipments", `{"container_number":"XYZU1111118","bol_number":"BOL0000003",
		"packages":[
			{"thickness_mm":3,"width_mm":1525,"length_mm":1525,"quantity":130,"count":5},
			{"thickness_mm":6,"width_mm":1525,"length_mm":1525,"quantity":65,"count":5},
			{"thickness_mm":12,"width_mm":1525,"length_mm":1525,"quantity":33,"count":31},
			{"pack_number":"N-1","quantity":26},
			{"pack_number":"N-2","quantity":26,"customer_po_number":"PO-3001"}
		]}`)
	a.mustStatus(resp, b, http.StatusCreated)
	if resp.Header.Get("ETag") == "" || resp.Header.Get("Location") == "" {
		t.Error("missing ETag or Location")
	}
	var created struct {
		ID             string           `json:"id"`
		PackageCount   int              `json:"package_count"`
		PurchasedCount int              `json:"purchased_count"`
		Packages       []map[string]any `json:"packages"`
	}
	_ = json.Unmarshal(b, &created)
	if created.PackageCount != 43 || created.PurchasedCount != 1 || len(created.Packages) != 43 {
		t.Errorf("counts %d/%d, %d packs returned; want 43/1, 43",
			created.PackageCount, created.PurchasedCount, len(created.Packages))
	}

	// A duplicate pack number in the last line: nothing is created, not
	// even the container.
	resp, b = a.do("POST", "/api/shipments", `{"container_number":"XYZU2222224","bol_number":"BOL0000003",
		"packages":[{"quantity":10,"count":3},{"pack_number":"D","quantity":1},{"pack_number":"D","quantity":1}]}`)
	a.mustStatus(resp, b, http.StatusConflict)
	if got := a.list("q=XYZU2222224"); got.Total != 0 {
		t.Errorf("failed create left a container behind: %v", containers(got))
	}

	// Validation errors name the offending line.
	resp, b = a.do("POST", "/api/shipments", `{"container_number":"XYZU2222224","bol_number":"B",
		"packages":[{"quantity":1},{"quantity":0}]}`)
	a.mustStatus(resp, b, http.StatusBadRequest)
	if !strings.Contains(string(b), "packages[1]") {
		t.Errorf("error should name packages[1]: %s", b)
	}

	// An empty list is a valid packing list with no packs yet.
	resp, b = a.do("POST", "/api/shipments", `{"container_number":"XYZU3333330","bol_number":"B","packages":[]}`)
	a.mustStatus(resp, b, http.StatusCreated)

	// Packages can't be sent on replace or patch.
	for _, method := range []string{"PUT", "PATCH"} {
		resp, b = a.do(method, "/api/shipments/"+created.ID,
			`{"container_number":"XYZU1111118","bol_number":"BOL0000003","packages":[]}`)
		a.mustStatus(resp, b, http.StatusBadRequest)
	}
}
