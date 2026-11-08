-- Search and data-integrity fixes: a wider search index, a required
-- warehouse_name for warehouse shipments, and an updated_at trigger.

-- Widen free-text search to the fields people actually type (BoL number,
-- mill, destination). The backend's search predicate must match this
-- expression exactly, or Postgres can't use the index.
DROP INDEX IF EXISTS idx_shipments_search;
CREATE INDEX idx_shipments_search ON shipments USING gin (
    (bol_number || ' ' || item_product || ' ' || mill || ' ' || destination || ' ' ||
     notes || ' ' || coalesce(customer_po_number, '')) gin_trgm_ops
);

-- A shipment stored at a warehouse must say which one.
ALTER TABLE shipments ADD CONSTRAINT shipments_warehouse_name_required
    CHECK (fulfillment_type <> 'warehouse_storage' OR coalesce(warehouse_name, '') <> '');

-- Keep updated_at correct no matter which code path writes the row.
CREATE FUNCTION set_updated_at() RETURNS trigger AS $$
BEGIN
    NEW.updated_at = now();
    RETURN NEW;
END;
$$ LANGUAGE plpgsql;

CREATE TRIGGER shipments_set_updated_at
    BEFORE UPDATE ON shipments
    FOR EACH ROW EXECUTE FUNCTION set_updated_at();
