-- Dev-only sample data, taken from the two real BoLs in docs/reference/.
-- Idempotent: safe to run repeatedly. Never run against production.

INSERT INTO shipments (
    bol_number, item_product, mill, price, price_currency, destination,
    order_date, eta, status, client_purchased, customer_po_number,
    fulfillment_type, warehouse_name, notes,
    total_containers, total_gross_weight_kg, total_cbm
) VALUES
(
    'BOL00000010900', 'Birch Plywood', 'Example Mill A', 45000.00, 'USD', 'Long Beach, CA',
    '2026-01-15', '2026-02-10', 'in_transit', false, NULL,
    'warehouse_storage', 'Warehouse A', '4x40 HC containers, HTS 4412.33.0000',
    4, 105753.000, 149.184
),
(
    'BOL0000002', 'Birch Plywood', 'Example Mill B', 38000.00, 'USD', 'Baltimore, MD',
    '2026-01-05', '2026-02-20', 'ordered', true, 'PO-2026-0042',
    'client_pickup', NULL, '4x40 HC containers, St Petersburg to Baltimore',
    4, 120272.000, 149.013
)
ON CONFLICT (bol_number) DO NOTHING;
