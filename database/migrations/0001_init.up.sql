CREATE EXTENSION IF NOT EXISTS pg_trgm;
CREATE EXTENSION IF NOT EXISTS pgcrypto; -- gen_random_uuid()

CREATE TABLE shipments (
    id                    uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    container_number      text NOT NULL UNIQUE,
    bol_number            text NOT NULL UNIQUE,
    item_product          text NOT NULL DEFAULT '',
    mill                  text NOT NULL DEFAULT '',
    price                 numeric(12, 2),
    price_currency        char(3) NOT NULL DEFAULT 'USD',
    destination           text NOT NULL DEFAULT '',
    order_date            date,
    eta                   date,
    status                text NOT NULL DEFAULT 'ordered'
                          CHECK (status IN ('ordered', 'in_transit', 'arrived_port', 'delivered')),
    customer_po_number    text,
    fulfillment_type      text NOT NULL DEFAULT 'client_pickup'
                          CHECK (fulfillment_type IN ('client_pickup', 'warehouse_storage')),
    warehouse_name        text,
    notes                 text NOT NULL DEFAULT '',
    total_containers      integer,
    total_gross_weight_kg numeric(12, 3),
    total_cbm             numeric(12, 3),
    created_at            timestamptz NOT NULL DEFAULT now(),
    updated_at            timestamptz NOT NULL DEFAULT now()
);

CREATE INDEX idx_shipments_eta ON shipments (eta);
CREATE INDEX idx_shipments_order_date ON shipments (order_date);
CREATE INDEX idx_shipments_status ON shipments (status);
CREATE INDEX idx_shipments_search ON shipments USING gin (
    (item_product || ' ' || notes || ' ' || coalesce(customer_po_number, '')) gin_trgm_ops
);

CREATE TABLE package_items (
    id            uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    shipment_id  uuid NOT NULL REFERENCES shipments (id) ON DELETE CASCADE,
    size           text NOT NULL,
    grade          text NOT NULL,
    thickness       numeric(12, 3) NOT NULL,
    quantity       integer NOT NULL,
    client_purchased      boolean NOT NULL DEFAULT false,
    customer_po_number    text
);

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

CREATE TABLE users (
    id            uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    email         text NOT NULL UNIQUE,
    password_hash text NOT NULL,
    created_at    timestamptz NOT NULL DEFAULT now()
);

CREATE TABLE sessions (
    id            text PRIMARY KEY, -- hash of the opaque token, not the token itself
    user_id       uuid NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    created_at    timestamptz NOT NULL DEFAULT now(),
    expires_at    timestamptz NOT NULL,
    last_seen_at  timestamptz NOT NULL DEFAULT now()
);
