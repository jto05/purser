-- Reverts 0003: back to one shipments row per BoL. Pack rows are lost.
-- Fails if several containers share a bol_number, since the unique
-- constraint comes back; dev-only, delete the extra rows first.

DROP TABLE packages;

DROP INDEX idx_shipments_search;
ALTER TABLE shipments RENAME COLUMN gross_weight_kg TO total_gross_weight_kg;
ALTER TABLE shipments RENAME COLUMN cbm TO total_cbm;
ALTER TABLE shipments
    ADD COLUMN item_product text NOT NULL DEFAULT '',
    ADD COLUMN client_purchased boolean NOT NULL DEFAULT false,
    ADD COLUMN customer_po_number text,
    ADD COLUMN total_containers integer;

-- 0002's search index.
CREATE INDEX idx_shipments_search ON shipments USING gin (
    (bol_number || ' ' || item_product || ' ' || mill || ' ' || destination || ' ' ||
     notes || ' ' || coalesce(customer_po_number, '')) gin_trgm_ops
);

DROP INDEX idx_shipments_bol_number;
ALTER TABLE shipments ADD CONSTRAINT shipments_bol_number_key UNIQUE (bol_number);

ALTER TABLE shipments DROP COLUMN container_number;
