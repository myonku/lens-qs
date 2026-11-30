CREATE TABLE sample_types (
 id TEXT PRIMARY KEY, seq_no TEXT NOT NULL UNIQUE, drawing_no TEXT NOT NULL UNIQUE,
 sample_model TEXT, sample_spec TEXT, sample_size TEXT, sample_side TEXT
);

ALTER TABLE product_lots ADD COLUMN sample_type_id TEXT REFERENCES sample_types(id);
ALTER TABLE product_lots ADD COLUMN initial_qty BIGINT CHECK(initial_qty BETWEEN 0 AND 9007199254740991);
ALTER TABLE product_lots ADD COLUMN initial_qty_locked INTEGER NOT NULL DEFAULT 0
 CHECK((sample_type_id IS NULL AND initial_qty IS NULL AND initial_qty_locked=0)
    OR (sample_type_id IS NOT NULL AND initial_qty IS NOT NULL AND initial_qty_locked IN (0,1)));
CREATE UNIQUE INDEX uq_product_lots_form_no ON product_lots(shared_form_no);
CREATE INDEX ix_product_lots_sample_type ON product_lots(sample_type_id);

-- Responses from the former admission rules cannot be replayed after the upgrade.
DELETE FROM v2_idempotency_requests;

CREATE TABLE pass_rate_targets (
 id TEXT PRIMARY KEY, inspection_kind TEXT NOT NULL CHECK(inspection_kind IN ('NORMAL','SAMPLING')),
 operation_id TEXT NOT NULL REFERENCES dict_items(id), member_key TEXT NOT NULL,
 target_hundredths INTEGER NOT NULL CHECK(target_hundredths BETWEEN 0 AND 10000),
 version BIGINT NOT NULL CHECK(version > 0), UNIQUE(inspection_kind,operation_id,member_key)
);
CREATE TABLE pass_rate_target_members (
 target_id TEXT NOT NULL REFERENCES pass_rate_targets(id) ON DELETE CASCADE,
 sample_type_id TEXT NOT NULL REFERENCES sample_types(id), PRIMARY KEY(target_id,sample_type_id)
);
