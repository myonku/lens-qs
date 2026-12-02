CREATE TABLE person_candidates_v16 (
 id TEXT PRIMARY KEY,
 operation_id TEXT NOT NULL REFERENCES dict_items(id),
 inspection_kind TEXT NOT NULL CHECK(inspection_kind IN ('NORMAL','SAMPLING')),
 field TEXT NOT NULL CHECK(field IN ('paper_submitter','paper_inspector','paper_machine_operator','paper_handover_by')),
 combination_key TEXT NOT NULL,
 text TEXT NOT NULL,
 frozen INTEGER NOT NULL DEFAULT 0 CHECK(frozen IN (0,1)),
 UNIQUE(operation_id,inspection_kind,field,combination_key)
);
INSERT INTO person_candidates_v16(id,operation_id,inspection_kind,field,combination_key,text,frozen)
 SELECT id,operation_id,'NORMAL',field,combination_key,text,frozen FROM person_candidates;
DROP TABLE person_candidates;
ALTER TABLE person_candidates_v16 RENAME TO person_candidates;
