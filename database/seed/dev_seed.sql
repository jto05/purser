-- Dev-only sample data (made-up values).
-- Idempotent: safe to run repeatedly. Never run against production.

INSERT INTO shipments (
    container_number, bol_number, mill, price, price_currency, destination,
    order_date, eta, status, fulfillment_type, warehouse_name, notes,
    gross_weight_kg, cbm
) VALUES
(
    'ABCU1234560', 'BOL0000001', 'Example Mill A', 45000.00, 'USD', 'Long Beach, CA',
    '2026-01-15', '2026-02-10', 'in_transit', 'warehouse_storage', 'Warehouse A',
    '40 HC container, HTS 4412.33.0000', 26438.250, 37.296
),
(
    'XYZU7654323', 'BOL0000002', 'Example Mill B', 38000.00, 'USD', 'Baltimore, MD',
    '2026-01-05', '2026-02-20', 'ordered', 'client_pickup', NULL,
    '40 HC container', 30068.000, 37.253
)
ON CONFLICT (container_number) DO NOTHING;
