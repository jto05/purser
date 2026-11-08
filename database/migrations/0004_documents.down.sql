-- Reverts 0004: documents and their links are lost, and attachments comes
-- back empty, as 0001 created it. Stored S3 objects are not touched.

DROP TABLE document_shipments;
DROP TABLE documents;

CREATE TABLE attachments (
    id                uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    shipment_id       uuid NOT NULL REFERENCES shipments (id) ON DELETE CASCADE,
    s3_key            text NOT NULL,
    original_filename text NOT NULL,
    content_type      text NOT NULL,
    size_bytes        bigint NOT NULL,
    uploaded_at       timestamptz NOT NULL DEFAULT now()
);

CREATE INDEX idx_attachments_shipment_id ON attachments (shipment_id);
