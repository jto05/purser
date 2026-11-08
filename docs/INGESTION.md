# Document Ingestion

**Status: planned.** Upload and storage (step 1) are built; see [`backend/README.md`](../backend/README.md#documents). How uploaded packing lists, BoLs and waybills become container and pack rows. [`ARCHITECTURE.md`](ARCHITECTURE.md) §3.2 and §7 cover the data model and the summary.

**Decision:** documents are read by **Claude Opus 5.5** (`claude-opus-5-5`) through the Claude API. It reads each PDF as page images plus text, so one extractor handles every mill and forwarder layout, in any language, including PDFs with no text layer. Correctness doesn't depend on trusting the model: Go validation and a mandatory human review sit between the model and the database.

## Client workflow

The example is one BoL covering 3 containers, which arrives as 4 PDFs: 3 packing lists and 1 BoL. All identifiers are made up.

1. **Upload.** The client drags the PDFs onto the Documents page, any number at once and in any order. Each appears straight away as *Processing*.
   - Each file is fingerprinted (sha256). A file that was already uploaded shows its existing document instead of being processed again.
   - The PDF is stored in S3, so the original is always viewable.

2. **Reading** (automatic, ~10–30 s per file). Claude returns the data in our format: document type, BoL #, containers and pack lines, with a quoted snippet for every value.
   - Example: `PL ABCU1234560.pdf` → container ABCU1234560, BoL BOL0000001, the mill name, and one line of 40 packs (12 mm, B/BB, 1525×1525, 33 sheets each).

3. **Checking** (automatic, instant):
   - The container number's check digit is valid.
   - 40 packs × 0.921 m³ = 36.84 m³, which matches the printed total.
   - The weight is plausible for plywood.
   - Every value appears in its quoted snippet and in the PDF's own text where there is one.

   The document moves to *Ready for review*: green with no warnings, amber with warnings such as "printed total 36.84 m³ ≠ lines 35.9 m³".

4. **Matching** (automatic). The app compares the result with what's already in the database and drafts the changes:
   - ABCU1234560 doesn't exist yet, so the draft is **create container + 40 packs**.
   - If the BoL was uploaded first, the container already exists without packs, so the draft is **add 40 packs**.
   - If the container already has packs, it's a **conflict**, and the client picks *Replace* or *Skip*.
   - The BoL's draft is **set BoL #, ETA and status on these 3 containers**.

5. **Review** (the client's only real task, about 1 minute per document). The PDF is shown beside the pre-filled fields, each with the quoted text it came from, and warnings are highlighted. The client fixes anything wrong by editing the field. Each correction is recorded.

6. **Apply.** The client clicks **Apply**. Everything is written in one transaction (all or nothing), and the document is linked to its containers.
   - The containers appear on the Containers page with their packs, all *Available*.
   - The PDF can be opened from any of its containers.

7. **Selling** (later, manual). When a customer buys, the client selects packs in a container (e.g. 10 of the 40) and enters the customer PO. Those 10 show *Purchased* and the other 30 stay *Available*. Customer POs never come from documents; a person always enters them.

8. **Status updates** (ongoing). When the forwarder sends an updated BoL or arrival notice with a new ETA, the client uploads it too. The draft is just "update ETA on 3 containers", approved and applied the same way. Status and ETA can also be changed by hand for a whole BoL at once.

**If a document can't be read** (corrupted, unknown type, or a model error), it shows *Failed* or *Unrecognized* with the reason. The client can retry, or enter the data by hand while keeping the PDF attached.

## How it works

```mermaid
sequenceDiagram
    actor U as Client
    participant API as Go API
    participant S3
    participant DB as Postgres
    participant W as Worker
    participant C as Claude Opus 5.5

    U->>API: POST /api/documents (PDF)
    API->>S3: store PDF (skip if sha256 known)
    API->>DB: documents row, status uploaded
    W->>DB: claim job (FOR UPDATE SKIP LOCKED)
    W->>C: PDF + JSON schema
    C-->>W: fields + source snippets
    W->>DB: validate, merge plan, status needs_review
    U->>API: review, edit, POST /apply
    API->>DB: one transaction: containers + pack rows
```

- **Worker:** a goroutine in the API process that uses Postgres as its queue. No Redis or SQS.
- **Model call:**
  - Uses the official Go SDK (`github.com/anthropics/anthropic-sdk-go`).
  - Sends the PDF as a base64 document block, with structured output against a JSON schema.
  - Enables the server-side refusal fallback.
  - Limits: 32 MB and 600 pages per request.
  - The model comes from `EXTRACTION_MODEL` (default `claude-opus-5-5`) and the key from `ANTHROPIC_API_KEY`.
- **Prompt:** defines each field by meaning, not page position, and lists common labels: container № ≈ *Container No / Carriage № / Truck/CMR №*; pack ≈ *bundle / crate / pallet*; sheets ≈ *pcs*. Rule: return null when a value is absent; never guess.
- **Normalization:** the prompt asks the model to normalize, and Go checks the result.
  - Cyrillic `Х` in `2440Х1220`
  - decimal commas (`1,161`)
  - space thousands separators (`25 979`)
  - `DD.MM.YYYY` dates
  - size codes resolved from explicit length/width
  - grades kept verbatim
- **Output is lines, not packs.** A pack-by-pack list returns `pack_count = 1` with a pack number; a grouped list returns `pack_count = 40`. Apply expands each line into one row per pack.
- **Warnings, never silent rejection:** snippet evidence, the ISO 6346 check digit, lines vs printed totals, volume ≈ L×W×T×sheets, density 550–750 kg/m³, and BoL vs packing-list weight.

## Cost and accuracy

- **Estimated cost:** ~$0.05–0.15 per document on Opus 5.5 ($4 / $20 per million input/output tokens). That's ~$10–30/month at 200 documents, against ~$6–12 of manual entry labour per container.
- **Spike first:** before building the pipeline, run the sample documents through a throwaway `backend/cmd/extract-spike` to measure real cost and field accuracy. It costs under $1, and the result is go/no-go. A cheaper model only replaces Opus 5.5 if this data shows it's accurate enough.
- **Ongoing:**
  - Reviewer corrections are stored as the diff between the extraction and what was applied.
  - Corrected documents become eval fixtures, kept outside the repo because they're real client data.
  - Accuracy is tracked per vendor. Auto-apply for zero-warning documents is enabled per vendor only after a clean record.
- **Data:** supplier documents are sent to the Claude API. Confirm with the client before production.
