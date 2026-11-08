-- Documents: uploaded PDFs (packing lists, BoLs, waybills) stored in S3 and
-- linked to the containers they describe. Replaces attachments, which tied
-- a file to one shipment; a BoL covers several containers, and a container
-- has several documents. Ingestion (docs/INGESTION.md) adds its
-- status/extraction columns in a later migration.

DROP TABLE attachments;

CREATE TABLE documents (
    id                uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    -- Hex SHA-256 of the file: re-uploading the same file returns the
    -- existing document instead of storing it twice.
    sha256            text NOT NULL CHECK (sha256 ~ '^[0-9a-f]{64}$'),
    s3_key            text NOT NULL,
    original_filename text NOT NULL CHECK (original_filename <> ''),
    content_type      text NOT NULL,
    size_bytes        bigint NOT NULL CHECK (size_bytes > 0),
    uploaded_at       timestamptz NOT NULL DEFAULT now(),
    CONSTRAINT documents_sha256_key UNIQUE (sha256)
);

CREATE INDEX idx_documents_uploaded_at ON documents (uploaded_at DESC);

-- Deleting either side removes only the link: a document outlives the
-- containers it describes, and the reverse.
CREATE TABLE document_shipments (
    document_id uuid NOT NULL REFERENCES documents (id) ON DELETE CASCADE,
    shipment_id uuid NOT NULL REFERENCES shipments (id) ON DELETE CASCADE,
    linked_at   timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (document_id, shipment_id)
);

CREATE INDEX idx_document_shipments_shipment_id ON document_shipments (shipment_id);
