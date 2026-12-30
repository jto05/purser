package ingest

import "testing"

func TestValidContainerNumber(t *testing.T) {
	// CSQU3054383 is the ISO 6346 standard's own example.
	for n, want := range map[string]bool{
		"CSQU3054383": true,
		"CSQU3054384": false, // wrong check digit
		"csqu3054383": false, // lowercase
		"CSQU305438":  false, // too short
		"CS1U3054383": false, // digit in the letter part
		"":            false,
	} {
		if got := ValidContainerNumber(n); got != want {
			t.Errorf("ValidContainerNumber(%q) = %v, want %v", n, got, want)
		}
	}
}

func TestCheck(t *testing.T) {
	// 40 packs of 1525×1525×12 mm, 33 sheets: 0.921 m³ each, 36.84 total.
	line := Line{ThicknessMM: 12, WidthMM: 1525, LengthMM: 1525,
		SheetsPerPack: 33, PackCount: 40, VolumeM3: 36.84, WeightKg: 24500}
	good := Extraction{
		DocType:    "packing_list",
		Containers: []Container{{ContainerNumber: "CSQU3054383", Lines: []Line{line}}},
		Totals:     Totals{Packs: 40, Sheets: 1320, VolumeM3: 36.84},
	}
	if w := Check(good); len(w) != 0 {
		t.Errorf("good extraction: warnings %v", w)
	}

	bad := good
	bad.Containers = []Container{{ContainerNumber: "CSQU3054384", Lines: []Line{line}}}
	bad.Totals.VolumeM3 = 35.9
	bad.Totals.Packs = 41
	if w := Check(bad); len(w) != 3 {
		t.Errorf("bad extraction: want 3 warnings (check digit, packs, volume), got %v", w)
	}
}
