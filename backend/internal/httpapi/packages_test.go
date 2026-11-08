// Integration tests for the pack endpoints. Skipped unless
// TEST_DATABASE_URL is set.

package httpapi

import (
	"encoding/json"
	"net/http"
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
	pack := a.getJSON("/api/packages/" + packID)
	pack["customer_po_number"] = "  PO-1001 "
	body, _ := json.Marshal(pack)
	resp, b = a.do("PUT", "/api/packages/"+packID, string(body))
	a.mustStatus(resp, b, http.StatusOK)
	var updated map[string]any
	_ = json.Unmarshal(b, &updated)
	if updated["customer_po_number"] != "PO-1001" || updated["purchased"] != true {
		t.Errorf("PO not applied: %v", updated)
	}
	if got := a.getJSON("/api/shipments/" + box)["purchased_count"]; got != float64(1) {
		t.Errorf("purchased_count = %v, want 1", got)
	}

	// Search finds the container by a pack's PO and by a pack number.
	for _, q := range []string{"q=po-1001", "q=P-0001"} {
		if got := containers(a.list(q)); len(got) != 1 || got[0] != "ABCU1234560" {
			t.Errorf("%s: got %v", q, got)
		}
	}

	// Move the pack to another container.
	resp, b = a.do("PUT", "/api/packages/"+packID,
		`{"shipment_id":"`+other+`","quantity":33,"customer_po_number":"PO-1001"}`)
	a.mustStatus(resp, b, http.StatusOK)
	if got := a.getJSON("/api/shipments/" + other)["purchased_count"]; got != float64(1) {
		t.Errorf("moved pack not counted in target container: %v", got)
	}
	resp, b = a.do("PUT", "/api/packages/"+packID,
		`{"shipment_id":"00000000-0000-0000-0000-000000000000","quantity":33}`)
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
