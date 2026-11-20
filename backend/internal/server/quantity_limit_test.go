package server

import (
	"fmt"
	"strings"
	"testing"

	"github.com/myonku/lens-qs-api/internal/dictionary"
	"github.com/myonku/lens-qs-api/internal/ledger"
)

func TestPreviousOperationQuantityLimit(t *testing.T) {
	f := newAPI(t)
	lot := f.lot()
	operation := func(code string, order int) string {
		var item dictionary.Item
		decode(t, f.call("POST", "/dict/items", fmt.Sprintf(`{"category":"inspection_operation","code":%q,"label":%q,"sort_no":%d}`, code, code, order), 200).Data, &item)
		return item.ID
	}
	first := f.group(lot.ID, operation("前处理", 10), f.token)
	previous := f.group(lot.ID, operation("一次检验", 20), f.token)
	operation("可选工序", 30)
	downstreamOp := operation("二次检验", 40)
	target := f.group(lot.ID, downstreamOp, f.token)
	setGroupState := func(group ledger.Group, action, token string) {
		var current struct {
			Group ledger.Group `json:"group"`
		}
		decode(t, f.call("GET", "/operation-groups/"+group.ID, "", 200).Data, &current)
		f.n++
		f.request("POST", "/api/v2/operation-groups/"+group.ID+"/"+action, fmt.Sprintf(`{"expected_version":%d,"reason":"测试"}`, current.Group.Version), token, fmt.Sprint(f.n), 200)
	}
	upstream := f.save(previous.ID, "1", `{"counts":{"total_qty":55,"qualified_qty":45}}`)
	f.save(previous.ID, "2", `{"counts":{"total_qty":60,"qualified_qty":50}}`)
	cancelled := f.save(previous.ID, "3", `{"counts":{"total_qty":70,"qualified_qty":70}}`)
	f.call("POST", "/submissions/"+cancelled.Submission.ID+"/cancel", `{"expected_version":1,"reason":"测试"}`, 200)
	f.call("PATCH", "/submissions/"+upstream.Submission.ID, `{"expected_version":1,"patch":{"counts":{"qualified_qty":40}}}`, 200)
	setGroupState(first, "close", f.token)
	f.save(target.ID, "1", `{"counts":{"total_qty":40}}`)
	f.save(target.ID, "待补", `{}`)
	setGroupState(previous, "close", f.token)

	item := func(batch string, qty int) string {
		return fmt.Sprintf(`{"operation_group_id":%q,"batch_no":%q,"content":{"counts":{"total_qty":%d}}}`, target.ID, batch, qty)
	}
	checkLimit := func(resp apiResponse) {
		t.Helper()
		if resp.Code != "validation_failed" ||
			resp.Details["reason"] != "total_qty_exceeds_previous_operation_qualified_qty" ||
			resp.Details["previous_operation_group_id"] != previous.ID ||
			resp.Details["previous_operation_qualified_qty"] != float64(90) ||
			resp.Details["total_qty"] != float64(91) ||
			!strings.Contains(resp.Message, "累计检验总数 91 片不能超过上一道工序「一次检验」累计合格数 90 片") {
			t.Fatalf("unexpected limit response: %+v", resp)
		}
	}
	batch := f.call("POST", "/submissions/batch", fmt.Sprintf(`{"items":[%s,%s]}`, item("2", 30), item("3", 21)), 422)
	checkLimit(batch)
	if batch.Details["index"] != float64(1) {
		t.Fatal("expected the second item to exceed the limit", batch.Details)
	}
	var atLimit ledger.Detail
	decode(t, f.call("POST", "/submissions", item("2", 50), 201).Data, &atLimit)
	checkLimit(f.call("POST", "/submissions", item("3", 1), 422))
	checkLimit(f.call("PATCH", "/submissions/"+atLimit.Submission.ID, `{"expected_version":1,"patch":{"counts":{"total_qty":51}}}`, 422))
	draft := f.save("", "3", `{"counts":{"total_qty":1}}`)
	bind := fmt.Sprintf(`{"expected_version":1,"operation_group_id":%q}`, target.ID)
	checkLimit(f.call("PATCH", "/submissions/"+draft.Submission.ID, bind, 422))
	f.call("POST", "/submissions/"+atLimit.Submission.ID+"/cancel", `{"expected_version":1,"reason":"测试"}`, 200)
	f.call("PATCH", "/submissions/"+draft.Submission.ID, bind, 200)

	samplingPrevious := f.group(lot.ID, previous.OperationID, f.sampling)
	sampling := f.group(lot.ID, downstreamOp, f.sampling)
	f.request("POST", "/api/v2/submissions", fmt.Sprintf(`{"operation_group_id":%q,"content":{"counts":{"total_qty":10,"qualified_qty":8}}}`, samplingPrevious.ID), f.sampling, "sampling-previous", 201)
	setGroupState(samplingPrevious, "close", f.sampling)
	var samplingDetail ledger.Detail
	decode(t, f.request("POST", "/api/v2/submissions", fmt.Sprintf(`{"operation_group_id":%q,"content":{"counts":{"total_qty":20}}}`, sampling.ID), f.sampling, "sampling-create", 201).Data, &samplingDetail)
	f.request("PATCH", "/api/v2/submissions/"+samplingDetail.Submission.ID, `{"expected_version":1,"patch":{"counts":{"total_qty":30}}}`, f.sampling, "sampling-update", 200)
	f.call("PATCH", "/submissions/"+upstream.Submission.ID, `{"expected_version":2,"patch":{"counts":{"qualified_qty":null}}}`, 200)
	pending := f.save(target.ID, "4", `{"counts":{"total_qty":100}}`)
	f.call("PATCH", "/submissions/"+upstream.Submission.ID, `{"expected_version":3,"patch":{"counts":{"qualified_qty":40}}}`, 200)
	f.call("PATCH", "/submissions/"+pending.Submission.ID, `{"expected_version":1,"patch":{"remark":"补充说明"}}`, 200)
	setGroupState(previous, "reopen", f.token)
	f.save(target.ID, "5", `{"counts":{"total_qty":100}}`)
}
