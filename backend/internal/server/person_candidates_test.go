package server

import (
	"bytes"
	"fmt"
	"slices"
	"testing"

	"github.com/myonku/lens-qs-api/internal/ledger"
)

func TestPersonCandidatesFormatPermissionsAndRollback(t *testing.T) {
	f := newAPI(t)
	lot := f.register("QS-PEOPLE", sample05, 100)
	op, other := f.op("A"), f.op("B")
	n := f.group(lot.ID, op, f.token)
	m := f.group(lot.ID, other, f.sampling)
	_, staff := f.newAccount("candidate-staff", fmt.Sprintf(`,"operation_ids":[%q]`, op))
	_, sampler := f.newAccount("candidate-sampler", fmt.Sprintf(`,"account_type":"SAMPLING","operation_ids":[%q]`, op))
	_, reviewer := f.newAccount("candidate-reviewer", `,"is_admin":true,"is_read_only":true`)
	path := "/inspection-operations/" + op + "/person-candidates"
	const submitter, inspector, operator, handover = "paper_submitter", "paper_inspector", "paper_machine_operator", "paper_handover_by"

	list := func(path, token string) map[string][]ledger.PersonCandidate {
		t.Helper()
		var people map[string][]ledger.PersonCandidate
		decode(t, f.request("GET", "/api/v2"+path, "", token, "", 200).Data, &people)
		if len(people) != 4 {
			t.Fatal("expected four arrays", people)
		}
		for _, field := range []string{submitter, inspector, operator, handover} {
			if people[field] == nil {
				t.Fatal("missing array", field)
			}
		}
		return people
	}
	for field, values := range list(path, staff) {
		if len(values) != 0 {
			t.Fatal("unexpected candidate", field, values)
		}
	}
	first := f.save(n.ID, `{"paper_submitter":" 张三 李四 ","paper_inspector":"张三 李四","paper_machine_operator":"王五","paper_handover_by":"  "}`)
	second := f.save(n.ID, `{"paper_submitter":"李四  张三 张三 李四","paper_handover_by":null}`)
	if *first.Revision.Content.PaperSubmitter != " 张三 李四 " || *second.Revision.Content.PaperSubmitter != "李四  张三 张三 李四" {
		t.Fatal("candidate matching changed the submission text")
	}
	var sampled ledger.Detail
	decode(t, f.request("POST", "/api/v2/submissions",
		fmt.Sprintf(`{"operation_group_id":%q,"content":{"paper_submitter":"李四 张三"}}`, m.ID),
		f.sampling, "sample-candidate", 201).Data, &sampled)
	assertBatchNumber(t, sampled, "1")

	people := list(path, f.token)
	if len(people[submitter]) != 1 || len(people[inspector]) != 1 || len(people[operator]) != 1 || len(people[handover]) != 0 {
		t.Fatal("combinations leaked across fields or created blanks", people)
	}
	candidate := people[submitter][0]
	independent := list("/inspection-operations/"+other+"/person-candidates", sampler)[submitter]
	if candidate.Text != "张三 李四" || *candidate.Frozen || candidate.ID == people[inspector][0].ID ||
		len(independent) != 1 || independent[0].ID == candidate.ID || independent[0].Text != "李四 张三" || independent[0].Kind != "SAMPLING" {
		t.Fatal("incorrect display, freeze state or operation scope", people, independent)
	}
	if len(list(path, sampler)[submitter]) != 0 || len(list("/inspection-operations/"+other+"/person-candidates", staff)[submitter]) != 0 {
		t.Fatal("candidate leaked across inspection kinds or operations")
	}
	samplingGroup := f.group(lot.ID, op, f.sampling)
	f.request("POST", "/api/v2/submissions", fmt.Sprintf(`{"operation_group_id":%q,"content":{"paper_submitter":"李四 张三"}}`, samplingGroup.ID),
		f.sampling, "same-operation-sampling", 201)
	samplingPath := path + "?inspection_kind=SAMPLING"
	samplingPeople := list(samplingPath, f.token)[submitter]
	if len(samplingPeople) != 1 || samplingPeople[0].Kind != "SAMPLING" || samplingPeople[0].ID == candidate.ID || samplingPeople[0].Text != "李四 张三" {
		t.Fatal("sampling did not remember its own combination", samplingPeople)
	}
	samplingItem := path + "/" + samplingPeople[0].ID
	requireReason(t, f.request("GET", "/api/v2"+samplingPath, "", staff, "", 403), "inspection_kind_forbidden")
	f.call("GET", path+"?inspection_kind=ALL", "", 400)
	f.call("PATCH", samplingItem, `{"frozen":true}`, 404)
	f.call("DELETE", samplingItem, "", 404)
	f.call("PATCH", samplingItem+"?inspection_kind=SAMPLING", `{"frozen":true}`, 200)
	if len(list(path, sampler)[submitter]) != 0 || len(list(path, staff)[submitter]) != 1 {
		t.Fatal("freezing a sampling candidate affected the wrong list")
	}
	f.call("PATCH", samplingItem+"?inspection_kind=SAMPLING", `{"frozen":false}`, 200)
	f.call("DELETE", samplingItem+"?inspection_kind=SAMPLING", "", 200)
	if len(list(path, sampler)[submitter]) != 0 || list(path, staff)[submitter][0].ID != candidate.ID {
		t.Fatal("deleting a sampling candidate affected the wrong list")
	}
	for _, test := range []struct{ value, field string }{{`"张三\t李四"`, inspector}, {`"张三\n李四"`, submitter}, {`"张三　李四"`, handover}} {
		r := f.call("POST", "/submissions", fmt.Sprintf(`{"operation_group_id":%q,"content":{%q:%s}}`, n.ID, test.field, test.value), 422)
		requireReason(t, r, "invalid_person_format")
		if r.Details["path"] != "content."+test.field {
			t.Fatal("missing person field path", r)
		}
	}

	create := `{"field":"paper_handover_by","text":" 陈六  赵七 陈六 赵七 "}`
	var handoverCandidate ledger.PersonCandidate
	decode(t, f.call("POST", path, create, 201).Data, &handoverCandidate)
	if handoverCandidate.Text != "陈六 赵七" || handoverCandidate.Kind != "NORMAL" {
		t.Fatal("incorrect candidate text", handoverCandidate)
	}
	var samplingHandover ledger.PersonCandidate
	created := f.request("POST", "/api/v2"+samplingPath, create, f.token, "sampling-handover", 201)
	decode(t, created.Data, &samplingHandover)
	replayed := f.request("POST", "/api/v2"+samplingPath, create, f.token, "sampling-handover", 201)
	if samplingHandover.ID == handoverCandidate.ID || samplingHandover.Kind != "SAMPLING" || !replayed.Replay || !bytes.Equal(created.Data, replayed.Data) {
		t.Fatal("sampling creation or same-kind replay", samplingHandover, replayed)
	}
	requireReason(t, f.request("POST", "/api/v2"+path, create, f.token, "sampling-handover", 409), "idempotency_key_reused")
	for i, account := range []string{staff, reviewer} {
		want := []string{"admin_required", "read_only"}[i]
		requireReason(t, f.request("POST", "/api/v2"+path, create, account, "denied-create", 403), want)
		requireReason(t, f.request("PATCH", "/api/v2"+path+"/"+candidate.ID, `{"frozen":true}`, account, "denied-freeze", 403), want)
	}
	f.call("PATCH", path+"/"+candidate.ID, `{"frozen":true}`, 200)
	if len(list(path, staff)[submitter]) != 0 || !*list(path, reviewer)[submitter][0].Frozen {
		t.Fatal("frozen candidate visibility")
	}
	submissionPath := "/api/v2/submissions/" + second.Submission.ID
	patch := `{"expected_version":1,"patch":{"paper_submitter":"  李四 张三 "}}`
	saved := f.request("PATCH", submissionPath, patch, staff, "manual-frozen", 200)
	retry := f.request("PATCH", submissionPath, patch, staff, "manual-frozen", 200)
	if !retry.Replay || !bytes.Equal(saved.Data, retry.Data) || !*list(path, f.token)[submitter][0].Frozen {
		t.Fatal("manual text or its replay revived the frozen candidate")
	}
	var duplicate ledger.PersonCandidate
	decode(t, f.call("POST", path, `{"field":"paper_submitter","text":"李四 张三 李四 张三"}`, 201).Data, &duplicate)
	if duplicate.ID != candidate.ID || !*duplicate.Frozen || len(list(path, f.token)[submitter]) != 1 {
		t.Fatal("duplicate creation did not reuse the frozen candidate", duplicate)
	}
	f.call("PATCH", path+"/"+candidate.ID, `{"frozen":false}`, 200)
	if restored := list(path, staff)[submitter]; len(restored) != 1 || restored[0].Frozen != nil {
		t.Fatal("restored candidate or ordinary response incorrect", restored)
	}
	var audit struct {
		Items []struct {
			Action string
			Actor  string                 `json:"actor_id"`
			Time   string                 `json:"created_at"`
			Before ledger.PersonCandidate `json:"before"`
			After  ledger.PersonCandidate `json:"after"`
		}
	}
	auditPath := "/audit-logs?entity=person_candidate&entity_id=" + candidate.ID
	decode(t, f.call("GET", auditPath, "", 200).Data, &audit)
	if len(audit.Items) != 3 || audit.Items[0].Action != "restore" || audit.Items[1].Action != "freeze" ||
		audit.Items[1].Actor != f.uid || audit.Items[1].Time == "" || *audit.Items[1].Before.Frozen || !*audit.Items[1].After.Frozen {
		t.Fatal("missing candidate audit evidence", audit)
	}
	f.request("GET", "/api/v2"+auditPath, "", staff, "", 403)

	state := func() []int {
		t.Helper()
		var counts []int
		for _, table := range []string{"person_candidates", "inspection_submissions", "submission_revisions", "business_events", "event_transactions", "v2_idempotency_requests"} {
			var count int
			if err := f.db.Get(&count, `SELECT COUNT(*) FROM `+table); err != nil {
				t.Fatal(err)
			}
			counts = append(counts, count)
		}
		return counts
	}
	before := state()
	failed := f.call("POST", "/submissions/batch", fmt.Sprintf(`{"items":[{"operation_group_id":%q,"content":{"paper_submitter":"回滚甲"}},{"operation_group_id":%q,"content":{"paper_inspector":"无效\t格式"}}]}`, n.ID, n.ID), 422)
	if failed.Details["index"] != float64(1) || failed.Details["path"] != "content.paper_inspector" || !slices.Equal(before, state()) {
		t.Fatal("failed batch changed candidate, submission, idempotency or event data", failed)
	}
	assertBatchNumber(t, f.save(n.ID, `{}`), "3")

	old := f.legacySubmission(f.uid, "历史批号", `{"paper_submitter":"旧名\t旧名"}`)
	var bound ledger.Detail
	decode(t, f.call("PATCH", "/submissions/"+old.Submission.ID, fmt.Sprintf(`{"expected_version":1,"operation_group_id":%q,"patch":{"paper_handover_by":"补填人"}}`, n.ID), 200).Data, &bound)
	if bound.Submission.BatchNoSource != "LEGACY" || *bound.Submission.BatchNo != "历史批号" || *bound.Revision.Content.PaperSubmitter != "旧名\t旧名" {
		t.Fatal("legacy binding changed saved evidence", bound)
	}
	assertBatchNumber(t, f.save(n.ID, `{}`), "4")
}

func TestDeletePersonCandidate(t *testing.T) {
	f := newAPI(t)
	op := f.op("A")
	lot := f.register("QS-DELETE-PEOPLE", sample05, 100)
	group := f.group(lot.ID, op, f.token)
	const person = "张三 李四"
	const content = `{"paper_submitter":"` + person + `"}`
	saved := f.save(group.ID, content)
	path := "/inspection-operations/" + op + "/person-candidates"
	list := func(token string) []ledger.PersonCandidate {
		t.Helper()
		var people map[string][]ledger.PersonCandidate
		decode(t, f.request("GET", "/api/v2"+path, "", token, "", 200).Data, &people)
		return people["paper_submitter"]
	}
	people := list(f.token)
	if len(people) != 1 {
		t.Fatal("expected one remembered candidate", people)
	}
	candidate := people[0]
	item := path + "/" + candidate.ID
	_, staff := f.newAccount("delete-candidate-staff", fmt.Sprintf(`,"operation_ids":[%q]`, op))
	_, reviewer := f.newAccount("delete-candidate-reviewer", `,"is_admin":true,"is_read_only":true`)
	requireReason(t, f.request("DELETE", "/api/v2"+item, "", staff, "denied-delete", 403), "admin_required")
	requireReason(t, f.request("DELETE", "/api/v2"+item, "", reviewer, "denied-delete", 403), "read_only")
	f.request("DELETE", "/api/v2"+item, "", f.token, "", 400)
	f.call("DELETE", item, `{}`, 400)
	f.call("DELETE", "/inspection-operations/"+f.op("B")+"/person-candidates/"+candidate.ID, "", 404)
	f.call("PATCH", item, `{"frozen":true}`, 200)
	deleted := f.request("DELETE", "/api/v2"+item, "", f.token, "delete-candidate", 200)
	var removed ledger.PersonCandidate
	decode(t, deleted.Data, &removed)
	if removed.ID != candidate.ID || removed.Text != person || removed.Frozen == nil || !*removed.Frozen {
		t.Fatal("unexpected deleted candidate", removed)
	}
	if people := list(f.token); len(people) != 0 {
		t.Fatal("deleted candidate remained in the list", people)
	}
	f.call("DELETE", item, "", 404)
	var detail ledger.Detail
	decode(t, f.call("GET", "/submissions/"+saved.Submission.ID, "", 200).Data, &detail)
	if detail.Revision.ID != saved.Revision.ID || detail.Revision.Content.PaperSubmitter == nil || *detail.Revision.Content.PaperSubmitter != person {
		t.Fatal("deleting the candidate changed the saved submission", detail)
	}
	f.save(group.ID, content)
	retry := f.request("DELETE", "/api/v2"+item, "", f.token, "delete-candidate", 200)
	if people := list(staff); len(people) != 1 || people[0].ID == candidate.ID || people[0].Text != person || !retry.Replay || !bytes.Equal(deleted.Data, retry.Data) {
		t.Fatal("re-collection or delete replay failed", people, retry)
	}
	var audit struct {
		Items []struct {
			Action string
			Actor  string                  `json:"actor_id"`
			Before *ledger.PersonCandidate `json:"before"`
			After  *ledger.PersonCandidate `json:"after"`
		}
	}
	decode(t, f.call("GET", "/audit-logs?entity=person_candidate&entity_id="+candidate.ID, "", 200).Data, &audit)
	if len(audit.Items) != 3 || audit.Items[0].Action != "delete" || audit.Items[0].Actor != f.uid ||
		audit.Items[0].Before == nil || audit.Items[0].Before.ID != candidate.ID || audit.Items[0].After != nil {
		t.Fatal("incorrect deletion audit", audit)
	}
}
