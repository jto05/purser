-- Dev-only sample data (made-up values). Covers the shapes real packing
-- lists come in:
--   BOL0000001  one BoL, three containers of grouped packs (no pack numbers)
--   BOL0000002  one container of itemized packs (pack numbers, per-pack weight),
--               six of them sold to a customer PO
--   BOL0000003  one mixed container: three thicknesses in one box
-- Idempotent: safe to run repeatedly. Never run against production.

INSERT INTO shipments (
    container_number, bol_number, mill, price, price_currency, destination,
    order_date, eta, status, fulfillment_type, warehouse_name, notes,
    gross_weight_kg, cbm
) VALUES
    ('ABCU1234560', 'BOL0000001', 'Example Mill A', 45000.00, 'USD', 'Long Beach, CA',
     '2026-01-15', '2026-02-10', 'in_transit', 'warehouse_storage', 'Warehouse A',
     '40 HC, HTS 4412.33.0000', 24880.000, 36.840),
    ('XYZU1111118', 'BOL0000001', 'Example Mill A', 45000.00, 'USD', 'Long Beach, CA',
     '2026-01-15', '2026-02-10', 'in_transit', 'warehouse_storage', 'Warehouse A',
     '40 HC, HTS 4412.33.0000', 24880.000, 36.840),
    ('XYZU2222224', 'BOL0000001', 'Example Mill A', 45000.00, 'USD', 'Long Beach, CA',
     '2026-01-15', '2026-02-10', 'in_transit', 'warehouse_storage', 'Warehouse A',
     '40 HC, HTS 4412.33.0000', 24880.000, 36.840),
    ('XYZU7654323', 'BOL0000002', 'Example Mill B', 38000.00, 'USD', 'Baltimore, MD',
     '2026-01-05', '2026-02-20', 'ordered', 'client_pickup', NULL,
     '40 HC', 25979.000, 37.152),
    ('XYZU3333330', 'BOL0000003', 'Example Mill A', 41000.00, 'USD', 'Long Beach, CA',
     '2026-01-20', '2026-02-25', 'ordered', 'client_pickup', NULL,
     '40 HC, mixed thicknesses', 25382.000, 41.371)
ON CONFLICT (container_number) DO NOTHING;

-- Packs are only added to containers that have none yet, so re-running
-- the seed never duplicates them. Each statement inserts all of one
-- container's packs at once, so the NOT EXISTS check sees the same state
-- for every line.

-- BOL0000001: 40 identical packs per container (grouped packing list).
INSERT INTO packages (shipment_id, product, grade, surface, width_mm, length_mm, thickness_mm,
                      quantity, volume_m3)
SELECT s.id, 'Birch Plywood', 'B/BB', 'S2S', 1525, 1525, 12, 33, 0.921
FROM shipments s
CROSS JOIN generate_series(1, 40)
WHERE s.bol_number = 'BOL0000001'
  AND NOT EXISTS (SELECT 1 FROM packages p WHERE p.shipment_id = s.id);

-- BOL0000002: 32 numbered packs with individual weights; packs 1-6 sold.
INSERT INTO packages (shipment_id, pack_number, product, grade, surface, width_mm, length_mm,
                      thickness_mm, quantity, volume_m3, weight_kg, customer_po_number)
SELECT s.id, 'P' || lpad(n::text, 7, '0'), 'Birch Plywood', 'III/IV (CP/C)', 'S2', 2440, 1220,
       15, 26, 1.161, 790 + (n * 7) % 35,
       CASE WHEN n <= 6 THEN 'PO-2026-0042' END
FROM shipments s
CROSS JOIN generate_series(1, 32) AS n
WHERE s.container_number = 'XYZU7654323'
  AND NOT EXISTS (SELECT 1 FROM packages p WHERE p.shipment_id = s.id);

-- BOL0000003: one container, three lines (thickness mm, sheets, m3, packs).
INSERT INTO packages (shipment_id, product, grade, surface, width_mm, length_mm, thickness_mm,
                      quantity, volume_m3)
SELECT s.id, 'Birch Plywood', 'B/BB', 'S2S', 1525, 1525, line.thickness, line.sheets, line.m3
FROM shipments s
CROSS JOIN (VALUES (3, 130, 0.907, 5), (6, 65, 0.907, 5), (12, 33, 0.921, 31))
    AS line (thickness, sheets, m3, packs)
CROSS JOIN LATERAL generate_series(1, line.packs)
WHERE s.container_number = 'XYZU3333330'
  AND NOT EXISTS (SELECT 1 FROM packages p WHERE p.shipment_id = s.id);
