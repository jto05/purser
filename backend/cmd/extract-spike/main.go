// Command extract-spike runs document extraction over a folder of sample
// PDFs and reports cost, time and check warnings per document, so accuracy
// and cost can be judged before the ingestion pipeline is built
// (docs/INGESTION.md, "Spike first").
//
//	ANTHROPIC_API_KEY=... go run ./cmd/extract-spike -dir ../docs/reference/transitlog_reference -out /tmp/spike
//
// Each extraction is written to -out as JSON, for checking by hand against
// the PDF. Keep -out outside the repository: the samples are client data.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/anthropics/anthropic-sdk-go/v2"

	"transitlog/backend/internal/ingest"
)

func main() {
	dir := flag.String("dir", "", "folder of PDFs to extract")
	out := flag.String("out", "", "folder for the extraction JSON (outside the repo)")
	model := flag.String("model", ingest.DefaultModel, "model id")
	effort := flag.String("effort", "medium", "low, medium, high, xhigh or max")
	only := flag.String("only", "", "only files whose name contains this")
	budget := flag.Float64("budget", 3, "stop once this many USD are spent")
	flag.Parse()
	if *dir == "" || *out == "" {
		flag.Usage()
		os.Exit(2)
	}
	if err := run(*dir, *out, *model, *effort, *only, *budget); err != nil {
		fmt.Fprintln(os.Stderr, "error:", err)
		os.Exit(1)
	}
}

type report struct {
	File       string            `json:"file"`
	Model      string            `json:"model"`
	Effort     string            `json:"effort"`
	Input      int64             `json:"input_tokens"`
	Output     int64             `json:"output_tokens"`
	CostUSD    float64           `json:"cost_usd"`
	Seconds    float64           `json:"seconds"`
	Error      string            `json:"error,omitempty"`
	Warnings   []string          `json:"warnings"`
	Extraction ingest.Extraction `json:"extraction"`
}

func run(dir, out, model, effort, only string, budget float64) error {
	files, err := filepath.Glob(filepath.Join(dir, "*.pdf"))
	if err != nil {
		return err
	}
	sort.Strings(files)
	if err := os.MkdirAll(out, 0o700); err != nil {
		return err
	}
	ex := &ingest.Extractor{
		Client: anthropic.NewClient(),
		Model:  model,
		Effort: anthropic.BetaOutputConfigEffort(effort),
	}
	var total float64
	var done int
	for _, path := range files {
		name := filepath.Base(path)
		if only != "" && !strings.Contains(name, only) {
			continue
		}
		if total >= budget {
			fmt.Printf("budget of $%.2f reached, stopping\n", budget)
			break
		}
		pdf, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
		res, err := ex.Extract(ctx, pdf)
		cancel()
		rep := report{
			File: name, Model: res.Model, Effort: effort,
			Input: res.InputTokens, Output: res.OutputTokens,
			CostUSD: res.Cost(), Seconds: res.Duration.Seconds(),
			Extraction: res.Extraction, Warnings: []string{},
		}
		total += rep.CostUSD
		done++
		var status string
		switch {
		case errors.Is(err, ingest.ErrNotExtracted):
			rep.Error = err.Error()
			status = "NOT EXTRACTED: " + err.Error()
		case err != nil:
			return fmt.Errorf("%s: %w", name, err)
		default:
			rep.Warnings = ingest.Check(res.Extraction)
			status = res.Extraction.Summary()
			if len(rep.Warnings) > 0 {
				status += fmt.Sprintf(", %d warnings", len(rep.Warnings))
			}
		}
		fmt.Printf("%-48s %6d in %6d out  $%.3f  %4.0fs  %s\n",
			trim(name, 48), rep.Input, rep.Output, rep.CostUSD, rep.Seconds, status)
		for _, w := range rep.Warnings {
			fmt.Println("    warning:", w)
		}
		b, _ := json.MarshalIndent(rep, "", "  ")
		if err := os.WriteFile(filepath.Join(out, strings.TrimSuffix(name, ".pdf")+".json"), b, 0o600); err != nil {
			return err
		}
	}
	if done > 0 {
		fmt.Printf("\n%d documents, $%.3f total, $%.3f average\n", done, total, total/float64(done))
	}
	return nil
}

func trim(s string, n int) string {
	if r := []rune(s); len(r) > n {
		return string(r[:n-1]) + "…"
	}
	return s
}
