package store

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/myonku/lens-qs-api/internal/pkg/database"
)

func TestUpgradeFromThirteenPreservesInspectionData(t *testing.T) {
	source, driver := FixtureDB(t, false)
	ctx := context.Background()
	if _, err := migrate(ctx, source, driver, 13, true); err != nil {
		t.Fatal(err)
	}
	setup, err := BeginWrite(ctx, source, "", true, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer setup.Close()
	const oldEvent = `{"id":"blank","operation_group_id":"arc","scope":"WHOLE","batch_no":null}`
	for _, stmt := range []string{
		`INSERT INTO users(id,username,password_hash,created_at,updated_at)
			VALUES('legacy','legacy','test-hash','2026-11-27T00:00:00Z','2026-11-27T00:00:00Z')`,
		`INSERT INTO dict_items(id,category,code,label,sort_no,active,created_at,updated_at) VALUES
			('arc','inspection_operation','ARC镀膜','ARC镀膜',80,1,'2026-11-27T00:00:00Z','2026-11-27T00:00:00Z'),
			('dmc','inspection_operation','DMC+CNC+LOGO','DMC+CNC+LOGO',90,1,'2026-11-27T00:00:00Z','2026-11-27T00:00:00Z'),
			('oqc','inspection_operation','OQC+包装','OQC+包装',130,1,'2026-11-27T00:00:00Z','2026-11-27T00:00:00Z')`,
		`INSERT INTO product_lots(id,shared_form_no,sample_identity,sample_identity_key,version,created_by,created_at,sample_type_id,initial_qty)
			VALUES('work','WORK','X','X',1,'legacy','2026-11-27T00:00:00Z','sample-type-05',100),
			('empty','EMPTY','X','X',1,'legacy','2026-11-27T00:00:00Z','sample-type-05',100),
			('sampling','SAMPLED','X','X',1,'legacy','2026-11-27T00:00:00Z','sample-type-05',100),
			('registered','REGISTERED','X','X',1,'legacy','2026-11-27T00:00:00Z','sample-type-05',100)`,
		`INSERT INTO operation_groups(id,product_lot_id,operation_id,operation_code,operation_label,inspection_kind,template_version,reporting_state,batch_mode,version,created_by,created_at)
			VALUES('arc','work','arc','ARC镀膜','ARC镀膜','NORMAL','general-2','OPEN','SPLIT',5,'legacy','2026-11-27T00:00:00Z'),
			('empty-arc','empty','arc','ARC镀膜','ARC镀膜','NORMAL','general-2','OPEN','EMPTY',1,'legacy','2026-11-27T00:00:00Z'),
			('sampling-dmc','sampling','dmc','DMC+CNC+LOGO','DMC+CNC+LOGO','SAMPLING','general-2','OPEN','EMPTY',1,'legacy','2026-11-27T00:00:00Z')`,
		`INSERT INTO inspection_submissions(id,operation_group_id,batch_no,scope,inspection_kind,state,version,current_revision_id,created_by,created_at,last_saved_by,last_saved_at)
			VALUES('blank','arc',NULL,'WHOLE','NORMAL','ACTIVE',1,'rev-blank','legacy','2026-11-27T00:00:00Z','legacy','2026-11-27T00:00:00Z'),
			('a','arc','1','SPLIT','NORMAL','ACTIVE',1,'rev-a','legacy','2026-11-27T00:00:00Z','legacy','2026-11-27T00:00:00Z'),
			('b','arc','1','SPLIT','NORMAL','ACTIVE',1,'rev-b','legacy','2026-11-27T00:00:00Z','legacy','2026-11-27T00:00:00Z'),
			('cancelled','arc','已作废','SPLIT','NORMAL','CANCELLED',2,'rev-cancelled','legacy','2026-11-27T00:00:00Z','legacy','2026-11-27T00:00:00Z'),
			('unbound',NULL,'旧标签','SPLIT','NORMAL','ACTIVE',1,'rev-unbound','legacy','2026-11-27T00:00:00Z','legacy','2026-11-27T00:00:00Z')`,
		`INSERT INTO submission_revisions(id,submission_id,revision_no,template_version,content_schema_version,content_json,saved_by,saved_actor_name,saved_at,is_complete,missing_fields)
			SELECT current_revision_id,id,1,'general-2','3','{}','legacy','旧检验员',created_at,0,'[]' FROM inspection_submissions`,
	} {
		if _, err = setup.Exec(stmt); err != nil {
			t.Fatal(err)
		}
	}
	if err = setup.Event("content_saved", "submission", "blank", nil, json.RawMessage(oldEvent), nil); err != nil {
		t.Fatal(err)
	}
	if err = setup.Commit(); err != nil {
		t.Fatal(err)
	}

	before, err := Inspect(ctx, source, driver)
	if err != nil || before.Version != 13 {
		t.Fatal("expected a populated 0013 database", before.Version, err)
	}
	target := source
	if driver == "sqlite" {
		receipt, err := BackupSQLite(ctx, before.Target, filepath.Join(t.TempDir(), "v13-restored.db"))
		if err != nil || receipt.SourceDigest != before.DataDigest || receipt.RestoredDigest != before.DataDigest {
			t.Fatal("SQLite backup differs from 0013 source", err)
		}
		target, err = database.Open(driver, receipt.BackupPath, 1, 1)
		if err != nil {
			t.Fatal(err)
		}
		defer target.Close()
	} else if container := os.Getenv("LENS_TEST_PG_DOCKER_CONTAINER"); container != "" {
		target = restorePostgresFixture(t, source, container)
	}
	restored, err := Inspect(ctx, target, driver)
	if err != nil || restored.DataDigest != before.DataDigest {
		t.Fatal("restored v13 data differs", err)
	}
	if _, err = migrate(ctx, target, driver, 14, true, restored.DataDigest); err != nil {
		t.Fatal(err)
	}
	if target != source {
		unchanged, err := Inspect(ctx, source, driver)
		if err != nil || unchanged.Fingerprint != before.Fingerprint {
			t.Fatal("upgrade changed the backup source", err)
		}
	}

	after, err := Inspect(ctx, target, driver)
	if err != nil || len(after.Migrations) != 14 || !slices.Equal(before.Migrations, after.Migrations[:13]) {
		t.Fatal("changed historical migration receipts", err)
	}
	var preserved []string
	if err = target.Select(&preserved, `SELECT id||':'||COALESCE(operation_group_id,'-')||':'||COALESCE(batch_no,'-')||':'||
		batch_no_source||':'||state||':'||current_revision_id FROM inspection_submissions ORDER BY id`); err != nil || !slices.Equal(preserved, []string{
		"a:arc:1:LEGACY:ACTIVE:rev-a", "b:arc:1:LEGACY:ACTIVE:rev-b", "blank:arc:-:LEGACY:ACTIVE:rev-blank",
		"cancelled:arc:已作废:LEGACY:CANCELLED:rev-cancelled", "unbound:-:旧标签:LEGACY:ACTIVE:rev-unbound",
	}) {
		t.Fatal("legacy submissions changed", preserved, err)
	}
	var evidence string
	if err = target.Get(&evidence, `SELECT after_json FROM business_events WHERE entity='submission' AND entity_id='blank'`); err != nil || evidence != oldEvent {
		t.Fatal("legacy event changed", evidence, err)
	}
	var routeVersions []int
	if err = target.Select(&routeVersions, `SELECT normal_route_version FROM product_lots ORDER BY id`); err != nil || !slices.Equal(routeVersions, []int{1, 0, 0, 1}) {
		t.Fatal("wrong cutover route versions", routeVersions, err)
	}
	var routes []string
	if err = target.Select(&routes, `SELECT product_lot_id||':'||operation_id||':'||COALESCE(previous_operation_id,'-')
		FROM normal_route_steps ORDER BY product_lot_id,position`); err != nil || !slices.Equal(routes, []string{
		"empty:arc:-", "empty:dmc:arc", "empty:oqc:dmc", "work:arc:-", "work:dmc:arc", "work:oqc:dmc",
	}) {
		t.Fatal("unsaved legacy route order", routes, err)
	}
	var counter string
	if err = target.Get(&counter, `SELECT batch_no_counter FROM operation_groups WHERE id='arc'`); err != nil || counter != "0" {
		t.Fatal("legacy labels should start a fresh counter", counter, err)
	}
	if err = Upgrade(ctx, target, driver, after.Fingerprint); err == nil {
		t.Fatal("order batch schema upgrade accepted a populated inspection database")
	}
	if kept, err := Inspect(ctx, target, driver); err != nil || kept.Fingerprint != after.Fingerprint {
		t.Fatal("rejected order batch upgrade changed the database", err)
	}
}

func TestUpgradeFromFifteenScopesPersonCandidates(t *testing.T) {
	db, driver := FixtureDB(t, false)
	ctx := context.Background()
	if _, err := migrate(ctx, db, driver, 15, true); err != nil {
		t.Fatal(err)
	}
	for _, stmt := range []string{
		`INSERT INTO users(id,username,password_hash,created_at,updated_at)
			VALUES('legacy','legacy','test-hash','2026-12-01T00:00:00Z','2026-12-01T00:00:00Z')`,
		`INSERT INTO dict_items(id,category,code,label,sort_no,active,created_at,updated_at)
			VALUES('op','inspection_operation','OP','工序',10,1,'2026-12-01T00:00:00Z','2026-12-01T00:00:00Z')`,
		`INSERT INTO form_registrations(id,shared_form_no,sample_type_id,form_total_qty,version,created_by,created_at)
			VALUES('form','FORM-1','sample-type-05',10,1,'legacy','2026-12-01T00:00:00Z')`,
		`INSERT INTO product_lots(id,form_registration_id,order_batch_no,order_batch_qty,version,created_by,created_at)
			VALUES('order','form','1',10,1,'legacy','2026-12-01T00:00:00Z')`,
		`INSERT INTO person_candidates(id,operation_id,field,combination_key,text,frozen)
			VALUES('existing','op','paper_submitter','key','原有候选',1)`,
	} {
		if _, err := db.Exec(stmt); err != nil {
			t.Fatal(err)
		}
	}
	before, err := Inspect(ctx, db, driver)
	if err != nil {
		t.Fatal(err)
	}
	if err := Upgrade(ctx, db, driver, before.Fingerprint); err != nil {
		t.Fatal(err)
	}
	if err := CheckReady(ctx, db, driver); err != nil {
		t.Fatal(err)
	}
	var candidates []string
	if err := db.Select(&candidates, `SELECT id||':'||inspection_kind||':'||text||':'||CAST(frozen AS TEXT) FROM person_candidates`); err != nil ||
		!slices.Equal(candidates, []string{"existing:NORMAL:原有候选:1"}) {
		t.Fatal("legacy candidates did not retain their IDs and freeze state in the normal list", candidates, err)
	}
	var number string
	if err := db.Get(&number, `SELECT order_batch_no FROM product_lots WHERE id='order'`); err != nil || number != "1" {
		t.Fatal("candidate migration altered saved orders", number, err)
	}
	var active bool
	if err := db.Get(&active, `SELECT f.archived_at IS NULL AND p.archived_at IS NULL
		FROM product_lots p JOIN form_registrations f ON f.id=p.form_registration_id WHERE p.id='order'`); err != nil || !active {
		t.Fatal("existing registrations should remain unarchived", err)
	}
}
