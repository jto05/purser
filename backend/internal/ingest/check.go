// Deterministic checks on an extraction. Failures become warnings for the
// reviewer; nothing is rejected silently. Zero values mean "not printed"
// (see Extraction), so checks skip them.

package ingest

import (
	"fmt"
	"math"
	"strings"
)

// ValidContainerNumber reports whether n is an ISO 6346 container number
// (4 letters, 6 digits, check digit) with a correct check digit.
func ValidContainerNumber(n string) bool {
	if len(n) != 11 {
		return false
	}
	sum := 0
	for i := 0; i < 10; i++ {
		c := n[i]
		var v int
		switch {
		case i < 4 && c >= 'A' && c <= 'Z':
			// A=10, skipping multiples of 11 (11, 22, 33).
			v = int(c-'A') + 10
			v += (v - 1) / 10
		case i >= 4 && c >= '0' && c <= '9':
			v = int(c - '0')
		default:
			return false
		}
		sum += v << i
	}
	check := sum % 11 % 10
	return n[10] == byte('0'+check)
}

// Check returns warnings about ex: container check digits, lines that
// don't add up to the printed totals, volumes that don't match the
// dimensions, and implausible densities.
func Check(ex Extraction) []string {
	var w []string
	var packs, sheets, volume float64
	sheetsKnown, volumeKnown := true, true
	for ci, c := range ex.Containers {
		name := c.ContainerNumber
		if name == "" {
			name = fmt.Sprintf("container %d", ci+1)
			w = append(w, name+": no container number")
		} else if !ValidContainerNumber(name) {
			w = append(w, fmt.Sprintf("%s: not a valid ISO 6346 container number", name))
		}
		var cVolume float64
		cVolumeKnown := true
		for li, l := range c.Lines {
			where := fmt.Sprintf("%s line %d", name, li+1)
			n := float64(max(l.PackCount, 1))
			packs += n
			if l.SheetsPerPack > 0 {
				sheets += n * float64(l.SheetsPerPack)
			} else {
				sheetsKnown = false
			}
			if l.VolumeM3 <= 0 {
				volumeKnown, cVolumeKnown = false, false
				continue
			}
			volume += l.VolumeM3
			cVolume += l.VolumeM3
			if l.ThicknessMM > 0 && l.WidthMM > 0 && l.LengthMM > 0 && l.SheetsPerPack > 0 {
				calc := l.ThicknessMM * l.WidthMM * l.LengthMM / 1e9 * float64(l.SheetsPerPack) * n
				if !near(calc, l.VolumeM3, 0.03) {
					w = append(w, fmt.Sprintf("%s: %.3f m³ printed, dimensions give %.3f m³", where, l.VolumeM3, calc))
				}
			}
			if l.WeightKg > 0 {
				if d := l.WeightKg / l.VolumeM3; d < 550 || d > 750 {
					w = append(w, fmt.Sprintf("%s: density %.0f kg/m³ is outside 550–750", where, d))
				}
			}
		}
		if cv := c.VolumeM3; cv > 0 && len(c.Lines) > 0 && cVolumeKnown && !near(cVolume, cv, 0.005) {
			w = append(w, fmt.Sprintf("%s: lines total %.3f m³, container shows %.3f m³", name, cVolume, cv))
		}
	}
	if !hasLines(ex) {
		return w
	}
	t := ex.Totals
	if v := t.Packs; v > 0 && packs != v {
		w = append(w, fmt.Sprintf("lines total %.0f packs, document shows %.0f", packs, v))
	}
	if v := t.Sheets; v > 0 && sheetsKnown && sheets != v {
		w = append(w, fmt.Sprintf("lines total %.0f sheets, document shows %.0f", sheets, v))
	}
	if v := t.VolumeM3; v > 0 && volumeKnown && !near(volume, v, 0.005) {
		w = append(w, fmt.Sprintf("lines total %.3f m³, document shows %.3f m³", volume, v))
	}
	return w
}

func hasLines(ex Extraction) bool {
	for _, c := range ex.Containers {
		if len(c.Lines) > 0 {
			return true
		}
	}
	return false
}

// near reports whether a and b differ by at most frac of b (or 0.001,
// for rounding of tiny values).
func near(a, b, frac float64) bool {
	return math.Abs(a-b) <= math.Max(frac*math.Abs(b), 0.001)
}

// Summary is a one-line description, for logs.
func (ex Extraction) Summary() string {
	var names []string
	packs := 0
	for _, c := range ex.Containers {
		if c.ContainerNumber != "" {
			names = append(names, c.ContainerNumber)
		}
		for _, l := range c.Lines {
			packs += max(l.PackCount, 1)
		}
	}
	return fmt.Sprintf("%s, %d containers [%s], %d packs", ex.DocType, len(ex.Containers), strings.Join(names, " "), packs)
}
