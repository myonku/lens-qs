package server

import (
	"fmt"
	"net/http/httptest"
	"testing"

	"github.com/myonku/lens-qs-api/internal/users"
)

func TestReadOnlySubmissionPermissions(t *testing.T) {
	f := newAPI(t)
	op := f.op("A")
	lot := f.lot()
	group := f.group(lot.ID, op, f.token)
	created := f.save(group.ID, "batch-1", "{}")

	var staff, admin users.User
	decode(t, f.call("POST", "/users", fmt.Sprintf(`{"username":"staff","password":"staff-password","operation_ids":[%q]}`, op), 201).Data, &staff)
	decode(t, f.call("POST", "/users", `{"username":"reviewer","password":"reviewer-password","is_admin":true,"is_read_only":true}`, 201).Data, &admin)
	if staff.IsReadOnly || !admin.IsReadOnly || !admin.IsAdmin {
		t.Fatal("unexpected flags from user creation")
	}
	login := func(username string, readOnly bool) string {
		t.Helper()
		type authResponse struct {
			Token      string     `json:"token"`
			IsReadOnly *bool      `json:"is_read_only"`
			User       users.User `json:"user"`
		}
		var res, me authResponse
		decode(t, f.call("POST", "/auth/login", fmt.Sprintf(`{"username":%q,"password":%q}`, username, username+"-password"), 200).Data, &res)
		if res.IsReadOnly == nil || *res.IsReadOnly != readOnly || res.User.IsReadOnly != readOnly {
			t.Fatal("login returned incorrect read-only flags")
		}
		decode(t, f.request("GET", "/api/v2/auth/me", "", res.Token, "", 200).Data, &me)
		if me.IsReadOnly == nil || *me.IsReadOnly != readOnly || me.User.IsReadOnly != readOnly {
			t.Fatal("current user returned incorrect read-only flags")
		}
		return res.Token
	}

	token := login(staff.Username, false)
	newBatch := fmt.Sprintf(`{"operation_group_id":%q,"batch_no":"batch-2","content":{}}`, group.ID)
	f.request("POST", "/api/v2/submissions", newBatch, token, "staff-save", 201)
	draft := f.legacySubmission(staff.ID, "legacy", `{}`)
	f.request("PATCH", "/api/v2/users/"+staff.ID, `{"is_read_only":true}`, token, "", 403)
	f.call("PATCH", "/users/"+staff.ID, `{"is_read_only":null}`, 400)
	f.call("PATCH", "/users/"+staff.ID, `{"is_read_only":true}`, 200)
	f.request("GET", "/api/v2/auth/me", "", token, "", 401)
	var cached int
	if err := f.db.Get(&cached, f.db.Rebind(`SELECT COUNT(*) FROM v2_idempotency_requests WHERE actor_id=?`), staff.ID); err != nil || cached != 0 {
		t.Fatalf("prior idempotency results remain: %d (%v)", cached, err)
	}
	token = login(staff.Username, true)
	adminToken := login(admin.Username, true)
	for _, account := range []string{token, adminToken} {
		const action = `{"expected_version":1,"reason":"testing"}`
		groupPath := "/api/v2/operation-groups/" + group.ID
		submissionPath := "/api/v2/submissions/" + created.Submission.ID
		for i, item := range []struct{ method, path, body string }{
			{"POST", "/api/v2/product-lots", `{"shared_form_no":"new","sample_identity":"model"}`},
			{"POST", "/api/v2/product-lots/" + lot.ID + "/operation-groups", fmt.Sprintf(`{"operation_id":%q}`, op)},
			{"POST", groupPath + "/close", action},
			{"POST", groupPath + "/reopen", action},
			{"POST", "/api/v2/submissions", fmt.Sprintf(`{"operation_group_id":%q,"content":{}}`, group.ID)},
			{"POST", "/api/v2/submissions", newBatch},
			{"POST", "/api/v2/submissions/batch", `{"items":[` + newBatch + `]}`},
			{"PATCH", submissionPath, `{"expected_version":1,"patch":{"remark":"blocked"}}`},
			{"PATCH", "/api/v2/submissions/" + draft.Submission.ID, fmt.Sprintf(`{"expected_version":1,"operation_group_id":%q}`, group.ID)},
			{"POST", submissionPath + "/cancel", action},
		} {
			r := f.request(item.method, item.path, item.body, account, fmt.Sprintf("denied-%d", i), 403)
			if r.Code != "forbidden" || r.Details["reason"] != "read_only" || r.Replay {
				t.Fatalf("%s %s returned incorrect error: %+v", item.method, item.path, r)
			}
		}
		f.request("GET", submissionPath, "", account, "", 200)
	}
	f.request("POST", "/api/v2/submissions", newBatch, token, "staff-save", 403)
	exportReq := httptest.NewRequest("GET", "/api/v2/submissions/export", nil)
	exportReq.Header.Set("Authorization", "Bearer "+token)
	w := httptest.NewRecorder()
	f.r.ServeHTTP(w, exportReq)
	if w.Code != 200 || w.Header().Get("Content-Disposition") == "" {
		t.Fatalf("read-only account could not export: %d", w.Code)
	}

	var restored users.User
	decode(t, f.request("PATCH", "/api/v2/users/"+staff.ID, `{"is_read_only":false}`, adminToken, "", 200).Data, &restored)
	if restored.IsReadOnly || len(restored.OperationIDs) != 1 || restored.OperationIDs[0] != op {
		t.Fatal("clearing read-only did not restore the existing operation assignment")
	}
	f.request("GET", "/api/v2/auth/me", "", token, "", 401)
	token = login(staff.Username, false)
	f.request("PATCH", "/api/v2/submissions/"+created.Submission.ID, `{"expected_version":1,"patch":{"remark":"allowed"}}`, token, "save", 200)
}
