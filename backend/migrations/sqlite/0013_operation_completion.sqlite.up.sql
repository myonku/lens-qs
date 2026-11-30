ALTER TABLE operation_groups ADD COLUMN close_kind TEXT NOT NULL DEFAULT ''
 CHECK(close_kind='' OR (close_kind IN ('AUTO','MANUAL') AND reporting_state='CLOSED' AND inspection_kind='NORMAL'));

ALTER TABLE revision_lines ADD COLUMN cnc_defect_concave BIGINT CHECK(cnc_defect_concave >= 0);
ALTER TABLE revision_lines ADD COLUMN cnc_defect_convex BIGINT CHECK(cnc_defect_convex >= 0);
ALTER TABLE revision_lines ADD COLUMN cnc_defect_both BIGINT CHECK(cnc_defect_both >= 0);
ALTER TABLE revision_lines ADD COLUMN dmc_concave BIGINT CHECK(dmc_concave >= 0);
ALTER TABLE revision_lines ADD COLUMN dmc_convex BIGINT CHECK(dmc_convex >= 0);
ALTER TABLE revision_lines ADD COLUMN dmc_both BIGINT CHECK(dmc_both >= 0);

DELETE FROM submission_slots;
DELETE FROM v2_idempotency_requests;
