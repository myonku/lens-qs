ALTER TABLE inspection_submissions ADD COLUMN batch_no_source TEXT NOT NULL DEFAULT 'LEGACY'
 CHECK(batch_no_source='LEGACY' OR (batch_no_source='AUTO' AND batch_no IS NOT NULL AND operation_group_id IS NOT NULL));
CREATE UNIQUE INDEX uq_automatic_batch_no ON inspection_submissions(operation_group_id,batch_no) WHERE batch_no_source='AUTO';
ALTER TABLE operation_groups ADD COLUMN batch_no_counter TEXT NOT NULL DEFAULT '0';

CREATE TABLE person_candidates (
 id TEXT PRIMARY KEY,
 operation_id TEXT NOT NULL REFERENCES dict_items(id),
 field TEXT NOT NULL CHECK(field IN ('paper_submitter','paper_inspector','paper_machine_operator','paper_handover_by')),
 combination_key TEXT NOT NULL,
 text TEXT NOT NULL,
 frozen INTEGER NOT NULL DEFAULT 0 CHECK(frozen IN (0,1)),
 UNIQUE(operation_id,field,combination_key)
);

ALTER TABLE product_lots ADD COLUMN normal_route_version INTEGER NOT NULL DEFAULT 0 CHECK(normal_route_version IN (0,1,2));
CREATE TABLE normal_route_steps (
 product_lot_id TEXT NOT NULL REFERENCES product_lots(id) ON DELETE CASCADE,
 operation_id TEXT NOT NULL REFERENCES dict_items(id),
 position INTEGER NOT NULL,
 previous_operation_id TEXT REFERENCES dict_items(id),
 PRIMARY KEY(product_lot_id,operation_id),
 UNIQUE(product_lot_id,position)
);

UPDATE product_lots SET normal_route_version=1 WHERE EXISTS (
 SELECT 1 FROM operation_groups g WHERE g.product_lot_id=product_lots.id AND g.inspection_kind='NORMAL'
);
INSERT INTO normal_route_steps(product_lot_id,operation_id,position,previous_operation_id)
 SELECT p.id,d.id,d.position,d.previous_operation_id
 FROM product_lots p CROSS JOIN (
  SELECT id,ROW_NUMBER() OVER (ORDER BY sort_no,code) AS position,LAG(id) OVER (ORDER BY sort_no,code) AS previous_operation_id
  FROM dict_items WHERE category='inspection_operation' AND active=1 AND code<>'GENERAL'
 ) d
 WHERE p.normal_route_version=1;
