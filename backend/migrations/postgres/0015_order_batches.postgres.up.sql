CREATE TABLE form_registrations (
 id TEXT PRIMARY KEY,
 shared_form_no TEXT NOT NULL UNIQUE,
 sample_type_id TEXT NOT NULL REFERENCES sample_types(id),
 sample_raw TEXT, sample_project TEXT,
 form_total_qty BIGINT NOT NULL CHECK(form_total_qty BETWEEN 0 AND 9007199254740991),
 order_batch_counter TEXT NOT NULL DEFAULT '0',
 version INTEGER NOT NULL CHECK(version > 0),
 created_by TEXT NOT NULL REFERENCES users(id), created_at TEXT NOT NULL
);
CREATE INDEX ix_form_registrations_sample_type ON form_registrations(sample_type_id);

ALTER TABLE operation_groups DROP CONSTRAINT operation_groups_product_lot_id_fkey;
ALTER TABLE normal_route_steps DROP CONSTRAINT normal_route_steps_product_lot_id_fkey;
DROP TABLE product_lots;
CREATE TABLE product_lots (
 id TEXT PRIMARY KEY,
 form_registration_id TEXT NOT NULL REFERENCES form_registrations(id),
 order_batch_no TEXT NOT NULL,
 order_batch_qty BIGINT NOT NULL CHECK(order_batch_qty BETWEEN 0 AND 9007199254740991),
 normal_route_version INTEGER NOT NULL DEFAULT 0 CHECK(normal_route_version IN (0,2)),
 version INTEGER NOT NULL CHECK(version > 0),
 created_by TEXT NOT NULL REFERENCES users(id), created_at TEXT NOT NULL,
 UNIQUE(form_registration_id,order_batch_no)
);
ALTER TABLE operation_groups ADD FOREIGN KEY(product_lot_id) REFERENCES product_lots(id);
ALTER TABLE normal_route_steps ADD FOREIGN KEY(product_lot_id) REFERENCES product_lots(id) ON DELETE CASCADE;
