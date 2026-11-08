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

// TestNormalizeDefaults checks that Normalize trims the BoL number and fills
// in the default status, fulfillment type and (uppercased) currency.
func TestNormalizeDefaults(t *testing.T) {
	in := ShipmentInput{BolNumber: "  ABC123 ", PriceCurrency: "usd"}
	if err := in.Normalize(); err != nil {
		t.Fatal(err)
	}
	if in.BolNumber != "ABC123" || in.Status != StatusOrdered ||
		in.FulfillmentType != FulfillmentClientPickup || in.PriceCurrency != "USD" {
		t.Errorf("defaults not applied: %+v", in)
	}
}

// TestNormalizeRejects checks that each invalid payload yields a
// ValidationError, which the API turns into a 400.
func TestNormalizeRejects(t *testing.T) {
	blank := "   "
	cases := map[string]ShipmentInput{
		"missing bol":       {},
		"bad status":        {BolNumber: "X", Status: "lost"},
		"bad fulfillment":   {BolNumber: "X", FulfillmentType: "drone"},
		"warehouse unnamed": {BolNumber: "X", FulfillmentType: FulfillmentWarehouseStorage, WarehouseName: &blank},
		"bad currency":      {BolNumber: "X", PriceCurrency: "DOLLARS"},
		"negative price":    {BolNumber: "X", Price: decimal.NewNullDecimal(decimal.RequireFromString("-1"))},
		"huge price":        {BolNumber: "X", Price: decimal.NewNullDecimal(decimal.RequireFromString("10000000000"))},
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
	if err := json.Unmarshal([]byte(`{"bol_number":"X","price":"45000.10"}`), &in); err != nil {
		t.Fatal(err)
	}
	if err := in.Normalize(); err != nil {
		t.Fatal(err)
	}
	if got := in.Price.Decimal.StringFixed(2); got != "45000.10" {
		t.Errorf("price = %s", got)
	}
	// Plain JSON numbers are accepted too.
	if err := json.Unmarshal([]byte(`{"bol_number":"X","price":0.1}`), &in); err != nil {
		t.Fatal(err)
	}
	if !in.Price.Decimal.Equal(decimal.RequireFromString("0.1")) {
		t.Errorf("price = %s", in.Price.Decimal)
	}
}
