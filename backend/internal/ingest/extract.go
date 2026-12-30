// Package ingest turns an uploaded shipping document (packing list, mill
// specification, bill of lading, waybill) into structured data, using
// Claude to read the PDF. See docs/INGESTION.md.
//
// The model's output is never trusted as-is: check.go validates it, and a
// person reviews it before anything reaches the database.
package ingest

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/anthropics/anthropic-sdk-go/v2"
	"github.com/anthropics/anthropic-sdk-go/v2/shared/constant"
)

// DefaultModel reads documents. docs/INGESTION.md records why.
const DefaultModel = "claude-opus-5-5"

// Structured output allows only a few nullable fields and a compact
// schema, so values are plain and nothing is nullable: a value the
// document doesn't show is "" for text and 0 for numbers. Every quantity
// on these documents (weights, volumes, dimensions, counts) is positive,
// so 0 is never a real value. Where each value was read is listed
// separately in Evidence.

// Extraction is everything read from one document.
type Extraction struct {
	DocType      string      `json:"doc_type"`
	BOLNumber    string      `json:"bol_number"`
	Mill         string      `json:"mill"`
	DocumentDate string      `json:"document_date"`
	ETA          string      `json:"eta"`
	Vessel       string      `json:"vessel"`
	Containers   []Container `json:"containers"`
	Totals       Totals      `json:"document_totals"`
	Evidence     []Evidence  `json:"evidence"`
}

// Container is one container (or truck/railcar) on the document.
type Container struct {
	ContainerNumber string  `json:"container_number"`
	GrossWeightKg   float64 `json:"gross_weight_kg"`
	NetWeightKg     float64 `json:"net_weight_kg"`
	VolumeM3        float64 `json:"volume_m3"`
	Lines           []Line  `json:"lines"`
}

// Line is one row of a packing list: PackCount identical packs. A
// pack-by-pack list gives one line per pack (PackCount 1, PackNumber
// set); a grouped list gives "40 packs" as one line.
type Line struct {
	PackNumber    string  `json:"pack_number"`
	Product       string  `json:"product"`
	Grade         string  `json:"grade"`
	Surface       string  `json:"surface"`
	ThicknessMM   float64 `json:"thickness_mm"`
	WidthMM       float64 `json:"width_mm"`
	LengthMM      float64 `json:"length_mm"`
	SheetsPerPack int     `json:"sheets_per_pack"`
	PackCount     int     `json:"pack_count"`
	// VolumeM3 and WeightKg are for the whole line (all its packs).
	VolumeM3   float64 `json:"volume_m3"`
	WeightKg   float64 `json:"weight_kg"`
	SourceText string  `json:"source_text"`
	Page       int     `json:"page"`
}

// Totals are the document's own printed totals, used to check the lines.
type Totals struct {
	Packs         float64 `json:"packs"`
	Sheets        float64 `json:"sheets"`
	VolumeM3      float64 `json:"volume_m3"`
	GrossWeightKg float64 `json:"gross_weight_kg"`
	NetWeightKg   float64 `json:"net_weight_kg"`
}

// Evidence is where one header, container or total value was read. Field
// is its path, e.g. "bol_number", "containers[0].gross_weight_kg" or
// "document_totals.volume_m3".
type Evidence struct {
	Field      string `json:"field"`
	SourceText string `json:"source_text"`
	Page       int    `json:"page"`
}

// Result is an extraction plus what it cost.
type Result struct {
	Extraction   Extraction
	Model        string // the model that answered (differs after a refusal fallback)
	InputTokens  int64
	OutputTokens int64 // includes thinking
	Duration     time.Duration
}

// Extractor calls the Claude API.
type Extractor struct {
	Client anthropic.Client
	Model  string
	Effort anthropic.BetaOutputConfigEffort
}

// ErrNotExtracted means the model returned no usable extraction: it
// declined (refusal) or ran out of output tokens.
var ErrNotExtracted = errors.New("document was not extracted")

// Extract reads one PDF.
func (e *Extractor) Extract(ctx context.Context, pdf []byte) (Result, error) {
	start := time.Now()
	params := anthropic.BetaMessageNewParams{
		Model: e.Model,
		// Streaming, so a long pack-by-pack list can't hit an HTTP timeout.
		MaxTokens: 64000,
		System:    []anthropic.BetaTextBlockParam{{Text: systemPrompt}},
		Messages: []anthropic.BetaMessageParam{anthropic.NewBetaUserMessage(
			anthropic.NewBetaDocumentBlock(anthropic.BetaBase64PDFSourceParam{
				Data: base64.StdEncoding.EncodeToString(pdf),
			}),
			anthropic.NewBetaTextBlock("Extract this document."),
		)},
		OutputConfig: anthropic.BetaOutputConfigParam{
			Effort: e.Effort,
			Format: anthropic.BetaJSONOutputFormatParam{Schema: schema},
		},
	}
	if hasServerFallback(e.Model) {
		// If a safety classifier declines (unlikely for shipping
		// paperwork), the API re-serves the request on a fallback model
		// chosen for the refusal category.
		params.Fallbacks = anthropic.BetaFallbacksParamUnion{OfDefault: constant.ValueOf[constant.Default]()}
		params.Betas = []anthropic.AnthropicBeta{anthropic.AnthropicBetaServerSideFallback2026_07_01}
	}
	stream := e.Client.Beta.Messages.NewStreaming(ctx, params)
	msg := anthropic.BetaMessage{}
	for stream.Next() {
		if err := msg.Accumulate(stream.Current()); err != nil {
			return Result{}, fmt.Errorf("accumulate: %w", err)
		}
	}
	if err := stream.Err(); err != nil {
		return Result{}, err
	}

	res := Result{
		Model:        string(msg.Model),
		InputTokens:  msg.Usage.InputTokens,
		OutputTokens: msg.Usage.OutputTokens,
		Duration:     time.Since(start),
	}
	switch msg.StopReason {
	case anthropic.BetaStopReasonRefusal:
		return res, fmt.Errorf("%w: refused (%s)", ErrNotExtracted, msg.StopDetails.Category)
	case anthropic.BetaStopReasonMaxTokens:
		return res, fmt.Errorf("%w: output limit reached", ErrNotExtracted)
	}
	var text string
	for _, block := range msg.Content {
		if t, ok := block.AsAny().(anthropic.BetaTextBlock); ok {
			text += t.Text
		}
	}
	if err := json.Unmarshal([]byte(text), &res.Extraction); err != nil {
		return res, fmt.Errorf("%w: invalid JSON: %v", ErrNotExtracted, err)
	}
	return res, nil
}

// hasServerFallback reports whether model accepts the server-side
// refusal fallback (Haiku has none).
func hasServerFallback(model string) bool {
	return strings.HasPrefix(model, "claude-opus-") || strings.HasPrefix(model, "claude-fable-") ||
		model == "claude-sonnet-5-5"
}

// prices are USD list prices per million input / output tokens. Haiku's
// apply to prompts up to 100K tokens; a document is well under that.
var prices = map[string][2]float64{
	"claude-opus-5-5":   {4, 20},
	"claude-sonnet-5-5": {2, 10},
	"claude-haiku-5-5":  {0.10, 0.50},
}

// Cost returns the USD list price of a result, or 0 for a model without a
// known price.
func (r Result) Cost() float64 {
	p := prices[r.Model]
	return float64(r.InputTokens)*p[0]/1e6 + float64(r.OutputTokens)*p[1]/1e6
}

// systemPrompt defines every field by meaning, not position, so one prompt
// covers any mill's or forwarder's layout and language.
const systemPrompt = `You extract data from shipping documents for a company that imports plywood by sea. Documents come from many mills and forwarders, in any layout and language (often English, Russian or Chinese). Read the whole PDF, including tables and scanned or image-only pages.

Return JSON matching the schema. The rule that matters most: if a value is not shown in the document, leave it empty: "" for text, 0 for numbers. Never guess, infer from other fields, or compute a value the document doesn't print, except where a rule below says to.

doc_type:
- packing_list: lists the packs or bundles in one or more containers. Mill specifications ("Спецификация", "Specification") count as packing lists.
- bill_of_lading: a carrier or forwarder B/L, house B/L or sea waybill covering one booking.
- waybill: a road or rail consignment note (CMR, railway bill).
- other: anything else, including blank templates. Still fill whatever fields it does show.

Header fields:
- bol_number: the bill of lading number ("B/L No", "Bill of Lading Number", "HBL No"). Not a booking, invoice, contract or order number.
- mill: the manufacturer or shipper of the goods (the mill, "Shipper", "Seller", "Поставщик"). Not the carrier, forwarder or consignee.
- document_date: the date the document was issued.
- eta: the estimated arrival date at the destination port, only if printed as an ETA or arrival date.
- vessel: the ocean vessel name, with voyage if printed together.
Dates are YYYY-MM-DD. Documents often print DD.MM.YYYY or DD/MM/YYYY; read them that way unless the document clearly uses another order.

containers: one entry per container (or truck or railcar) on the document. Its number may be labelled "Container No", "CNTR", "Carriage №", "Wagon №", "Truck/CMR №". Write container numbers without spaces or dashes, as letters plus digits (e.g. "ABCU1234560"). Per container, its gross and net weight in kg and volume in m³, when printed for that container.

lines (packing lists only; empty for other document types): one line per printed row of goods in that container.
- If the document lists each pack separately, give one line per pack with pack_count 1 and its pack number (also called bundle, crate, pallet or package number).
- If it groups identical packs ("40 packs", "40 bundles"), give one line with pack_count 40 and pack_number "". Never expand a group into separate lines.
- product: e.g. "Birch plywood". grade: exactly as printed (e.g. "B/BB", "II/II (BB/BB)"). surface: e.g. "S2S", "S2".
- thickness_mm, width_mm, length_mm: in millimetres. A format like "2440Х1220" or "1525x1525" is length x width. When a size code like "X5X5" sits next to explicit dimensions, use the explicit dimensions.
- sheets_per_pack: sheets (pcs) in one pack. If only a total per line is printed, divide by pack_count only when it divides exactly; otherwise 0.
- volume_m3 and weight_kg: the totals for the whole line, as printed. If the document prints them per pack and the line has one pack, that is the line total.
- source_text: the row as printed, compact. page: the 1-based PDF page.

document_totals: the totals the document itself prints (e.g. "TOTAL: 40 pack / 1200 pcs / 34,567 m3"). Do not compute them from the lines; 0 when not printed.

evidence: one entry for every non-empty header, container and document_totals value (not for line fields, which carry their own source_text). field is the value's path: "bol_number", "containers[0].container_number", "containers[1].gross_weight_kg", "document_totals.volume_m3". source_text is the shortest printed text that shows it (label and value, e.g. "B/L No: ABCD123456"), and page is its 1-based page.

Numbers: return plain numbers. Normalize decimal commas ("1,161" is 1.161 when it is a volume or a decimal; "23 456" with a space is 23456; "23,456.5" is 23456.5). Use context: a plywood pack is about 0.5 to 3 m³ and 300 to 2000 kg. Convert tonnes to kg when the unit is t or MT.

Look-alike characters: Cyrillic letters in Latin-alphabet codes (А, В, С, Е, Н, К, М, О, Р, Т, Х, У) are their Latin look-alikes. Write container numbers and grades with Latin letters.`

// schema is the JSON schema for Extraction. Structured output guarantees
// the response parses into it; correctness is checked separately.
var schema = func() map[string]any {
	str := map[string]any{"type": "string"}
	num := map[string]any{"type": "number"}
	integer := map[string]any{"type": "integer"}
	array := func(items map[string]any) map[string]any {
		return map[string]any{"type": "array", "items": items}
	}
	line := object(map[string]any{
		"pack_number": str, "product": str, "grade": str, "surface": str,
		"thickness_mm": num, "width_mm": num, "length_mm": num,
		"sheets_per_pack": integer, "pack_count": integer,
		"volume_m3": num, "weight_kg": num,
		"source_text": str, "page": integer,
	})
	return object(map[string]any{
		"doc_type": map[string]any{
			"type": "string",
			"enum": []string{"packing_list", "bill_of_lading", "waybill", "other"},
		},
		"bol_number": str, "mill": str, "document_date": str, "eta": str, "vessel": str,
		"containers": array(object(map[string]any{
			"container_number": str,
			"gross_weight_kg":  num, "net_weight_kg": num, "volume_m3": num,
			"lines": array(line),
		})),
		"document_totals": object(map[string]any{
			"packs": num, "sheets": num, "volume_m3": num,
			"gross_weight_kg": num, "net_weight_kg": num,
		}),
		"evidence": array(object(map[string]any{
			"field": str, "source_text": str, "page": integer,
		})),
	})
}()

// object is a closed JSON schema object whose properties are all required,
// as structured output requires.
func object(props map[string]any) map[string]any {
	required := make([]string, 0, len(props))
	for k := range props {
		required = append(required, k)
	}
	sort.Strings(required)
	return map[string]any{
		"type":                 "object",
		"properties":           props,
		"required":             required,
		"additionalProperties": false,
	}
}
