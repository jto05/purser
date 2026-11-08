// Unit tests for Date's JSON handling and ShipmentInput.Normalize. They
// need no database.

package domain

import (
	"encoding/json"
	"testing"

	"github.com/shopspring/decimal"
)

// TestDateJSONRoundTrip checks that a date survives a JSON round trip, that
// null and "" decode to a null Date, and that timestamps, US-style dates
// and bare numbers are rejected.
func TestDateJSONRoundTrip(t *testing.T) {
	var d Date
	if err := json.Unmarshal([]byte(`"2026-02-10"`), &d); err != nil {
		t.Fatal(err)
	}
	out, _ := json.Marshal(d)
	if string(out) != `"2026-02-10"` {
		t.Errorf("got %s", out)
	}

	for _, null := range []string{`null`, `""`} {
		var n Date
		if err := json.Unmarshal([]byte(null), &n); err != nil || n.Valid {
			t.Errorf("%s: valid=%v err=%v", null, n.Valid, err)
		}
	}

	for _, bad := range []string{`"2026-02-10T00:00:00Z"`, `"02/10/2026"`, `20260210`} {
		var b Date
		if err := json.Unmarshal([]byte(bad), &b); err == nil {
			t.Errorf("%s: expected error", bad)
		}
	}
}

// TestNormalizeDefaults checks that Normalize cleans up the container
// number, trims the BoL number, and fills
// in the default status, fulfillment type and (uppercased) currency.
func TestNormalizeDefaults(t *testing.T) {
	in := ShipmentInput{ContainerNumber: " abcu 123456 0 ", BolNumber: "  ABC123 ", PriceCurrency: "usd"}
	if err := in.Normalize(); err != nil {
		t.Fatal(err)
	}
	if in.ContainerNumber != "ABCU1234560" || in.BolNumber != "ABC123" || in.Status != StatusOrdered ||
		in.FulfillmentType != FulfillmentClientPickup || in.PriceCurrency != "USD" {
		t.Errorf("defaults not applied: %+v", in)
	}
}

// TestNormalizeRejects checks that each invalid payload yields a
// ValidationError, which the API turns into a 400.
func TestNormalizeRejects(t *testing.T) {
	blank := "   "
	neg := -1.0
	cases := map[string]ShipmentInput{
		"missing container": {BolNumber: "X"},
		"missing bol":       {ContainerNumber: "C"},
		"bad status":        {ContainerNumber: "C", BolNumber: "X", Status: "lost"},
		"bad fulfillment":   {ContainerNumber: "C", BolNumber: "X", FulfillmentType: "drone"},
		"warehouse unnamed": {ContainerNumber: "C", BolNumber: "X", FulfillmentType: FulfillmentWarehouseStorage, WarehouseName: &blank},
		"bad currency":      {ContainerNumber: "C", BolNumber: "X", PriceCurrency: "DOLLARS"},
		"negative price":    {ContainerNumber: "C", BolNumber: "X", Price: decimal.NewNullDecimal(decimal.RequireFromString("-1"))},
		"huge price":        {ContainerNumber: "C", BolNumber: "X", Price: decimal.NewNullDecimal(decimal.RequireFromString("10000000000"))},
		"negative weight":   {ContainerNumber: "C", BolNumber: "X", GrossWeightKg: &neg},
	}
	for name, in := range cases {
		err := in.Normalize()
		if !IsValidationError(err) {
			t.Errorf("%s: expected ValidationError, got %v", name, err)
		}
	}
}

// TestPriceKeepsExactDecimal checks that prices decode without float
// rounding, from both JSON strings and JSON numbers.
func TestPriceKeepsExactDecimal(t *testing.T) {
	var in ShipmentInput
	if err := json.Unmarshal([]byte(`{"container_number":"C","bol_number":"X","price":"45000.10"}`), &in); err != nil {
		t.Fatal(err)
	}
	if err := in.Normalize(); err != nil {
		t.Fatal(err)
	}
	if got := in.Price.Decimal.StringFixed(2); got != "45000.10" {
		t.Errorf("price = %s", got)
	}
	// Plain JSON numbers are accepted too.
	if err := json.Unmarshal([]byte(`{"container_number":"C","bol_number":"X","price":0.1}`), &in); err != nil {
		t.Fatal(err)
	}
	if !in.Price.Decimal.Equal(decimal.RequireFromString("0.1")) {
		t.Errorf("price = %s", in.Price.Decimal)
	}
}

// TestPackageNormalize checks trimming, blank-to-null for pack number and
// PO, and rejection of non-positive quantity and measurements.
func TestPackageNormalize(t *testing.T) {
	blank, po := "  ", " PO-7 "
	in := PackageInput{Quantity: 26, Grade: " B/BB ", PackNumber: &blank, CustomerPONumber: &po}
	if err := in.Normalize(); err != nil {
		t.Fatal(err)
	}
	if in.Grade != "B/BB" || in.PackNumber != nil || in.CustomerPONumber == nil || *in.CustomerPONumber != "PO-7" {
		t.Errorf("not normalized: %+v", in)
	}

	zero := 0.0
	for name, bad := range map[string]PackageInput{
		"no sheets":      {},
		"zero thickness": {Quantity: 1, ThicknessMM: &zero},
		"zero volume":    {Quantity: 1, VolumeM3: &zero},
	} {
		if err := bad.Normalize(); !IsValidationError(err) {
			t.Errorf("%s: expected ValidationError, got %v", name, err)
		}
	}
}
