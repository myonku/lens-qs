package server

import (
	"bytes"
	"fmt"
	"slices"
	"testing"

	"github.com/myonku/lens-qs-api/internal/formfields"
	"github.com/myonku/lens-qs-api/internal/ledger"
	"github.com/myonku/lens-qs-api/internal/store"
)

func TestAutomaticBatchNumbers(t *testing.T) {
	f := newAPI(t)
	lot := f.register("QS-AUTO-NUMBERS", sample05, 100)
	op := f.op("A")
	group := f.group(lot.ID, op, f.token)
	sampling := f.group(lot.ID, op, f.sampling)

	const path = "/api/v2/submissions"
	body := fmt.Sprintf(`{"operation_group_id":%q,"content":{"remark":"初次填报"}}`, group.ID)
	firstResponse := f.request("POST", path, body, f.token, "first-number", 201)
	var first ledger.Detail
	decode(t, firstResponse.Data, &first)
	assertBatchNumber(t, first, "1")

	bulkBody := fmt.Sprintf(`{"items":[%s,%s]}`, body, body)
	var bulk struct {
		Items []ledger.Detail `json:"items"`
	}
	decode(t, f.call("POST", "/submissions/batch", bulkBody, 201).Data, &bulk)
	if len(bulk.Items) != 2 {
		t.Fatal("unexpected batch results", bulk.Items)
	}
	for i, detail := range bulk.Items {
		assertBatchNumber(t, detail, fmt.Sprint(i+2))
		if detail.Submission.ID == first.Submission.ID || detail.Revision.No != 1 {
			t.Fatal("batch reused a single create", detail.Submission)
		}
	}
	if bulk.Items[0].Submission.ID == bulk.Items[1].Submission.ID {
		t.Fatal("batch reused a submission ID")
	}

	edit := "/submissions/" + first.Submission.ID
	var corrected ledger.Detail
	decode(t, f.call("PATCH", edit, `{"expected_version":1,"patch":{"remark":"更正第一张单"}}`, 200).Data, &corrected)
	assertBatchNumber(t, corrected, "1")
	replay := f.request("POST", path, body, f.token, "first-number", 201)
	if !replay.Replay || !bytes.Equal(firstResponse.Data, replay.Data) {
		t.Fatal("retry changed the first submission", string(replay.Data))
	}
	f.call("POST", "/submissions/"+bulk.Items[1].Submission.ID+"/cancel", `{"expected_version":1,"reason":"重复录入"}`, 200)
	assertBatchNumber(t, f.save(group.ID, `{}`), "4")

	var sampled ledger.Detail
	decode(t, f.request("POST", path, fmt.Sprintf(`{"operation_group_id":%q,"content":{}}`, sampling.ID), f.sampling, "sample-number", 201).Data, &sampled)
	assertBatchNumber(t, sampled, "1")

	for _, value := range []string{`null`, `""`, `"8"`, `1`, `{}`, `true`} {
		withNumber := fmt.Sprintf(`{"operation_group_id":%q,"batch_no":%s,"content":{}}`, group.ID, value)
		requireReason(t, f.call("POST", "/submissions", withNumber, 400), "batch_no_read_only")
		batchFailure := f.call("POST", "/submissions/batch", fmt.Sprintf(`{"items":[%s,%s]}`, body, withNumber), 400)
		requireReason(t, batchFailure, "batch_no_read_only")
		if batchFailure.Details["index"] != float64(1) {
			t.Fatal("missing failing index", batchFailure)
		}
		requireReason(t, f.call("PATCH", edit, fmt.Sprintf(`{"expected_version":2,"batch_no":%s}`, value), 400), "batch_no_read_only")
	}
	assertBatchNumber(t, f.save(group.ID, `{}`), "5")

	if _, err := f.db.Exec(f.db.Rebind(`UPDATE operation_groups SET batch_no_counter=? WHERE id=?`), "9223372036854775807", group.ID); err != nil {
		t.Fatal(err)
	}
	assertBatchNumber(t, f.save(group.ID, `{}`), "9223372036854775808")
	var list ledger.ListResult
	decode(t, f.call("GET", "/submissions?operation_group_id="+group.ID+"&batch_no=9223372036854775808&batch_no_source=AUTO", "", 200).Data, &list)
	if list.Total != 1 {
		t.Fatal("could not query the decimal string", list)
	}
	f.call("GET", "/submissions?scope=WHOLE", "", 400)
	f.call("GET", "/stats/summary?group_by=scope", "", 400)
	f.call("GET", "/submissions/export?scope=WHOLE", "", 400)
}

func assertBatchNumber(t *testing.T, d ledger.Detail, want string) {
	t.Helper()
	if d.Submission.ID == "" || d.Submission.BatchNo == nil || *d.Submission.BatchNo != want || d.Submission.BatchNoSource != "AUTO" {
		t.Fatalf("expected automatic batch number %q, got %+v", want, d.Submission)
	}
}

func TestPreviousSchemaIsReadableAfterNumberingCutover(t *testing.T) {
	f := newAPI(t)
	op := f.op("A")
	old := f.legacySubmission(f.uid, "1", `{"paper_inspector":"旧人\t旧人"}`)
	if _, err := f.db.Exec(f.db.Rebind(`UPDATE submission_revisions SET template_version=?,content_schema_version=? WHERE id=?`),
		formfields.PreviousTemplateVersion, formfields.PreviousSchemaVersion, old.Revision.ID); err != nil {
		t.Fatal(err)
	}
	oldPath := "/submissions/" + old.Submission.ID
	var list ledger.ListResult
	decode(t, f.call("GET", "/submissions?unassigned=true&batch_no=1&batch_no_source=LEGACY", "", 200).Data, &list)
	if list.Total != 1 || list.Items[0].Revision.Schema != formfields.PreviousSchemaVersion {
		t.Fatal("could not read current revision saved with schema 3", list)
	}
	lot := f.register("QS-OLD-SCHEMA", sample05, 100)
	group := f.group(lot.ID, op, f.token)
	var bound ledger.Detail
	decode(t, f.call("PATCH", oldPath, fmt.Sprintf(`{"expected_version":1,"operation_group_id":%q}`, group.ID), 200).Data, &bound)
	if bound.Submission.BatchNoSource != "LEGACY" || *bound.Submission.BatchNo != "1" || bound.Revision.Schema != formfields.CurrentSchemaVersion {
		t.Fatal("binding changed the original label or used the wrong schema", bound)
	}
	assertBatchNumber(t, f.save(group.ID, `{}`), "1")
	var oldRevision struct{ Revision ledger.Revision }
	decode(t, f.call("GET", oldPath+"/revisions/"+old.Revision.ID, "", 200).Data, &oldRevision)
	if oldRevision.Revision.Schema != formfields.PreviousSchemaVersion || *oldRevision.Revision.Content.PaperInspector != "旧人\t旧人" {
		t.Fatal("old revision lost its template or original text", oldRevision)
	}
	var template store.Template
	decode(t, f.call("GET", "/form-templates/"+op+"?template_version=general-2", "", 200).Data, &template)
	if template.Schema != formfields.PreviousSchemaVersion || !slices.Contains(template.Layout, "scope") {
		t.Fatal("old layout was rewritten", template)
	}
	decode(t, f.call("GET", "/form-templates/"+op, "", 200).Data, &template)
	if template.Schema != formfields.CurrentSchemaVersion || slices.Contains(template.Layout, "scope") || !slices.Contains(template.Layout, "batch_no_source") {
		t.Fatal("current layout does not reflect automatic numbering", template)
	}
}
