-- Packing-list-first model: shipments becomes one row per container, and a
-- new packages table holds one row per physical pack (see
-- docs/ARCHITECTURE.md §3.2).
--
-- Breaking, and done in one step rather than the usual two-step rollout:
-- nothing is deployed yet, so there is no live API to keep compatible.
-- item_product, customer_po_number, client_purchased and total_containers
-- are dropped, not migrated: they described a whole BoL and have no pack
-- rows to move onto.

-- Container number is the new business key. Existing rows get a
-- placeholder so the column can be NOT NULL; replace it when editing them.
ALTER TABLE shipments ADD COLUMN container_number text;
UPDATE shipments SET container_number = 'UNKNOWN-' || id;
ALTER TABLE shipments ALTER COLUMN container_number SET NOT NULL;
ALTER TABLE shipments ADD CONSTRAINT shipments_container_number_key UNIQUE (container_number);

-- One BoL covers many containers.
ALTER TABLE shipments DROP CONSTRAINT shipments_bol_number_key;
CREATE INDEX idx_shipments_bol_number ON shipments (bol_number);

DROP INDEX idx_shipments_search;
ALTER TABLE shipments
    DROP COLUMN item_product,
    DROP COLUMN client_purchased,
    DROP COLUMN customer_po_number,
    DROP COLUMN total_containers;
ALTER TABLE shipments RENAME COLUMN total_gross_weight_kg TO gross_weight_kg;
ALTER TABLE shipments RENAME COLUMN total_cbm TO cbm;

-- store.searchExpr must match this expression exactly.
CREATE INDEX idx_shipments_search ON shipments USING gin (
    (container_number || ' ' || bol_number || ' ' || mill || ' ' || destination || ' ' ||
     notes) gin_trgm_ops
);

-- One row per physical pack. A pack is purchased iff customer_po_number is
-- set; there is deliberately no boolean that could disagree with it.
CREATE TABLE packages (
    id                 uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    shipment_id        uuid NOT NULL REFERENCES shipments (id) ON DELETE CASCADE,
    pack_number        text,
    product            text NOT NULL DEFAULT '',
    grade              text NOT NULL DEFAULT '',
    surface            text NOT NULL DEFAULT '',
    width_mm           numeric(8, 1) CHECK (width_mm > 0),
    length_mm          numeric(8, 1) CHECK (length_mm > 0),
    thickness_mm       numeric(6, 2) CHECK (thickness_mm > 0),
    quantity           integer NOT NULL CHECK (quantity > 0),
    volume_m3          numeric(8, 3) CHECK (volume_m3 > 0),
    weight_kg          numeric(8, 1) CHECK (weight_kg > 0),
    customer_po_number text,
    created_at         timestamptz NOT NULL DEFAULT now(),
    updated_at         timestamptz NOT NULL DEFAULT now(),
    -- NULL pack numbers (mills that don't number packs) never collide.
    CONSTRAINT packages_shipment_id_pack_number_key UNIQUE (shipment_id, pack_number)
);

CREATE INDEX idx_packages_shipment_id ON packages (shipment_id);
CREATE INDEX idx_packages_customer_po_number ON packages (customer_po_number)
    WHERE customer_po_number IS NOT NULL;
-- Free-text search over pack numbers and customer POs. store.packageSearchExpr
-- must match this expression exactly.
CREATE INDEX idx_packages_search ON packages USING gin (
    (coalesce(pack_number, '') || ' ' || coalesce(customer_po_number, '')) gin_trgm_ops
);

CREATE TRIGGER packages_set_updated_at
    BEFORE UPDATE ON packages
    FOR EACH ROW EXECUTE FUNCTION set_updated_at();
