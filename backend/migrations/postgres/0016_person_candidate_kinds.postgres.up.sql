ALTER TABLE person_candidates ADD COLUMN inspection_kind TEXT NOT NULL DEFAULT 'NORMAL'
 CHECK(inspection_kind IN ('NORMAL','SAMPLING'));
ALTER TABLE person_candidates ALTER COLUMN inspection_kind DROP DEFAULT;
ALTER TABLE person_candidates DROP CONSTRAINT person_candidates_operation_id_field_combination_key_key;
ALTER TABLE person_candidates ADD UNIQUE(operation_id,inspection_kind,field,combination_key);
