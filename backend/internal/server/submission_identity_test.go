package server

import (
	"bytes"
	"fmt"
	"testing"

	"github.com/myonku/lens-qs-api/internal/ledger"
)

func TestBlankBatchSubmissionsKeepDistinctIDs(t *testing.T) {
	f := newAPI(t)
	lot := f.register("QS-BLANK-BATCH", sample05, 100)
	group := f.group(lot.ID, f.op("A"), f.token)

	const path = "/api/v2/submissions"
	const originalRemark = "初次填报"
	body := fmt.Sprintf(`{"operation_group_id":%q,"content":{"remark":%q}}`, group.ID, originalRemark)
	firstResponse := f.request("POST", path, body, f.token, "blank-first", 201)
	secondResponse := f.request("POST", path, body, f.token, "blank-second", 201)
	replay := f.request("POST", path, body, f.token, "blank-first", 201)
	if !replay.Replay || !bytes.Equal(replay.Data, firstResponse.Data) {
		t.Fatalf("retry changed the first submission: %s", replay.Data)
	}

	var first, second ledger.Detail
	decode(t, firstResponse.Data, &first)
	decode(t, secondResponse.Data, &second)

	item := func(batchValue string) string {
		return fmt.Sprintf(`{"operation_group_id":%q,"batch_no":%s,"content":{"remark":%q}}`, group.ID, batchValue, originalRemark)
	}
	bulkBody := fmt.Sprintf(`{"items":[%s,%s,%s]}`, item("null"), item(`""`), item(`" \t "`))
	var bulk struct {
		Items []ledger.Detail `json:"items"`
	}
	decode(t, f.call("POST", "/submissions/batch", bulkBody, 201).Data, &bulk)
	if len(bulk.Items) != 3 {
		t.Fatalf("bulk create returned %d submissions, want 3", len(bulk.Items))
	}

	created := append([]ledger.Detail{first, second}, bulk.Items...)
	type expectedSubmission struct {
		version int64
		remark  string
	}
	expected := make(map[string]expectedSubmission, len(created))
	for _, detail := range created {
		submission := detail.Submission
		if submission.ID == "" || submission.BatchNo != nil || submission.Scope != "WHOLE" || submission.Version != 1 || detail.Revision.No != 1 {
			t.Fatalf("unexpected new blank-batch submission: %+v", submission)
		}
		if _, exists := expected[submission.ID]; exists {
			t.Fatalf("new blank-batch submission reused ID %q", submission.ID)
		}
		expected[submission.ID] = expectedSubmission{version: 1, remark: originalRemark}
	}

	const editedRemark = "更正第一张单"
	editBody := fmt.Sprintf(`{"expected_version":1,"patch":{"remark":%q}}`, editedRemark)
	f.call("PATCH", "/submissions/"+first.Submission.ID, editBody, 200)
	expected[first.Submission.ID] = expectedSubmission{version: 2, remark: editedRemark}

	var list ledger.ListResult
	query := "/submissions?operation_group_id=" + group.ID + "&scope=WHOLE&state=ACTIVE"
	decode(t, f.call("GET", query, "", 200).Data, &list)
	if list.Total != len(created) || len(list.Items) != len(created) {
		t.Fatalf("listed %d of %d submissions, want %d", len(list.Items), list.Total, len(created))
	}
	for _, detail := range list.Items {
		submission := detail.Submission
		want, exists := expected[submission.ID]
		remark := detail.Revision.Content.Remark
		if !exists || submission.BatchNo != nil || submission.Version != want.version ||
			detail.Revision.No != want.version || remark == nil || *remark != want.remark {
			t.Fatalf("unexpected current version for %q: %+v", submission.ID, detail)
		}
		delete(expected, submission.ID)
	}
}
