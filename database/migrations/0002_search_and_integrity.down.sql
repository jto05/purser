-- Reverts 0002: removes the updated_at trigger and the warehouse_name
-- check, and restores the original, narrower search index.

DROP TRIGGER IF EXISTS shipments_set_updated_at ON shipments;
DROP FUNCTION IF EXISTS set_updated_at();

ALTER TABLE shipments DROP CONSTRAINT IF EXISTS shipments_warehouse_name_required;

DROP INDEX IF EXISTS idx_shipments_search;
CREATE INDEX idx_shipments_search ON shipments USING gin (
    (item_product || ' ' || notes || ' ' || coalesce(customer_po_number, '')) gin_trgm_ops
);
