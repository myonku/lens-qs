package ledger

import (
	"context"
	"database/sql"
	"encoding/json"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/gin-gonic/gin"
	"github.com/myonku/lens-qs-api/data"
	"github.com/myonku/lens-qs-api/internal/pkg/httpx"
	"github.com/myonku/lens-qs-api/internal/pkg/id"
	"github.com/myonku/lens-qs-api/internal/store"
)

type PassRateTarget struct {
	ID            string            `db:"id" json:"id"`
	Kind          string            `db:"inspection_kind" json:"inspection_kind"`
	OperationID   string            `db:"operation_id" json:"operation_id"`
	SampleTypes   []data.SampleType `json:"sample_types"`
	TargetPercent float64           `json:"target_percent"`
	Version       int64             `db:"version" json:"version"`
	Actual        *targetActual     `json:"actual,omitempty"`
}

type targetActual struct {
	SubmissionCount int        `json:"submission_count"`
	Total           *CountUnit `json:"total_qty,omitempty"`
	Qualified       *CountUnit `json:"qualified_qty,omitempty"`
	PassRate        *float64   `json:"pass_rate"`
	PassRateReason  *string    `json:"pass_rate_reason"`
}

type operationTargets struct {
	ID      string           `db:"id" json:"operation_id"`
	Code    string           `db:"code" json:"operation_code"`
	Label   string           `db:"label" json:"operation_label"`
	Active  bool             `db:"active" json:"active"`
	Targets []PassRateTarget `json:"targets"`
}

type targetRow struct {
	PassRateTarget
	Hundredths int `db:"target_hundredths"`
}

type targetInput struct {
	Kind          httpx.Optional[string]   `json:"inspection_kind"`
	OperationID   httpx.Optional[string]   `json:"operation_id"`
	SampleTypeIDs httpx.Optional[[]string] `json:"sample_type_ids"`
	Percent       json.RawMessage          `json:"target_percent"`
	Reason        *string                  `json:"reason"`
}

const targetColumns = `id,inspection_kind,operation_id,target_hundredths,version`
const targetMemberColumns = `st.id,st.seq_no,st.drawing_no,st.sample_model,st.sample_spec,st.sample_size,st.sample_side`
const targetMembersFrom = ` FROM pass_rate_target_members m JOIN sample_types st ON st.id=m.sample_type_id`

func (h HTTP) createPassRateTarget(c *gin.Context) {
	var in targetInput
	raw, err := body(c, &in)
	if err != nil {
		httpx.Fail(c, err)
		return
	}
	h.write(c, raw, 201, targetWrite, func(r *Repository) (Mutation, error) {
		target, err := r.savePassRateTarget("", 0, in)
		return Mutation{Target: &target}, err
	}, func(m Mutation) any { return m.Target })
}

func (h HTTP) updatePassRateTarget(c *gin.Context) {
	var in struct {
		targetInput
		ExpectedVersion int64 `json:"expected_version"`
	}
	raw, err := body(c, &in)
	if err != nil {
		httpx.Fail(c, err)
		return
	}
	h.write(c, raw, 200, targetWrite, func(r *Repository) (Mutation, error) {
		target, err := r.savePassRateTarget(c.Param("id"), in.ExpectedVersion, in.targetInput)
		return Mutation{Target: &target}, err
	}, func(m Mutation) any { return m.Target })
}

var targetDecimal = regexp.MustCompile(`^(0|[1-9][0-9]{0,2})(\.[0-9]{1,2})?$`)

func targetHundredths(raw json.RawMessage) (int, error) {
	value := string(raw)
	if !targetDecimal.MatchString(value) {
		return 0, invalid("invalid_target_percent", "target_percent")
	}
	whole, fraction, _ := strings.Cut(value, ".")
	percent, _ := strconv.Atoi(whole)
	decimal, _ := strconv.Atoi((fraction + "00")[:2])
	hundredths := percent*100 + decimal
	if hundredths > 10000 {
		return 0, invalid("invalid_target_percent", "target_percent")
	}
	return hundredths, nil
}

func (r *Repository) savePassRateTarget(targetID string, expected int64, in targetInput) (PassRateTarget, error) {
	w := r.w
	var row targetRow
	var before PassRateTarget
	create := targetID == ""
	if create {
		row.ID = id.New()
		row.Version = 1
	} else {
		if err := checkExpectedVersion(expected); err != nil {
			return PassRateTarget{}, err
		}
		var err error
		row, err = readOne[targetRow](w.Context, w, `SELECT `+targetColumns+` FROM pass_rate_targets WHERE id=?`, targetID)
		if err != nil {
			return PassRateTarget{}, err
		}
		if expected != row.Version {
			return PassRateTarget{}, versionConflict(row.ID, row.Version)
		}
		if err = w.SelectContext(w.Context, &row.SampleTypes, w.Rebind(`SELECT `+targetMemberColumns+targetMembersFrom+` WHERE m.target_id=? ORDER BY st.id`), row.ID); err != nil {
			return PassRateTarget{}, err
		}
		row.TargetPercent = float64(row.Hundredths) / 100
		before = row.PassRateTarget
		row.Version++
	}
	if in.Kind.Set {
		if in.Kind.Value == nil {
			return PassRateTarget{}, invalid("invalid_inspection_kind", "inspection_kind")
		}
		row.Kind = *in.Kind.Value
	}
	if row.Kind != "NORMAL" && row.Kind != "SAMPLING" {
		return PassRateTarget{}, invalid("invalid_inspection_kind", "inspection_kind")
	}
	if in.OperationID.Set {
		if in.OperationID.Value == nil {
			return PassRateTarget{}, invalid("invalid_operation", "operation_id")
		}
		row.OperationID = *in.OperationID.Value
	}
	var operationID string
	err := w.GetContext(w.Context, &operationID, w.Rebind(`SELECT id FROM dict_items WHERE id=? AND category='inspection_operation' AND active=1`), row.OperationID)
	if err == sql.ErrNoRows {
		return PassRateTarget{}, invalid("invalid_operation", "operation_id")
	}
	if err != nil {
		return PassRateTarget{}, err
	}
	if create || in.SampleTypeIDs.Set {
		if in.SampleTypeIDs.Value == nil || len(*in.SampleTypeIDs.Value) == 0 {
			return PassRateTarget{}, invalid("sample_types_required", "sample_type_ids")
		}
		row.SampleTypes, err = resolveTargetMembers(w.Context, w, *in.SampleTypeIDs.Value)
		if err != nil {
			return PassRateTarget{}, err
		}
	}
	if create || len(in.Percent) > 0 {
		row.Hundredths, err = targetHundredths(in.Percent)
		if err != nil {
			return PassRateTarget{}, err
		}
	}
	row.TargetPercent = float64(row.Hundredths) / 100
	memberIDs := make([]string, 0, len(row.SampleTypes))
	for _, member := range row.SampleTypes {
		memberIDs = append(memberIDs, member.ID)
	}
	memberKey, _ := json.Marshal(memberIDs)
	var existing string
	err = w.GetContext(w.Context, &existing, w.Rebind(`SELECT id FROM pass_rate_targets WHERE inspection_kind=? AND operation_id=? AND member_key=? AND id<>?`), row.Kind, row.OperationID, string(memberKey), row.ID)
	if err == nil {
		return PassRateTarget{}, httpx.Conflict("该工序已配置相同样品类型组合", gin.H{"reason": "pass_rate_target_exists", "target_id": existing})
	}
	if err != sql.ErrNoRows {
		return PassRateTarget{}, err
	}
	if create {
		_, err = w.ExecContext(w.Context, w.Rebind(`INSERT INTO pass_rate_targets(id,inspection_kind,operation_id,member_key,target_hundredths,version) VALUES(?,?,?,?,?,?)`),
			row.ID, row.Kind, row.OperationID, string(memberKey), row.Hundredths, row.Version)
	} else {
		_, err = w.ExecContext(w.Context, w.Rebind(`UPDATE pass_rate_targets SET inspection_kind=?,operation_id=?,member_key=?,target_hundredths=?,version=? WHERE id=?`),
			row.Kind, row.OperationID, string(memberKey), row.Hundredths, row.Version, row.ID)
	}
	if err != nil {
		return PassRateTarget{}, err
	}
	if create || in.SampleTypeIDs.Set {
		if !create {
			if _, err = w.ExecContext(w.Context, w.Rebind(`DELETE FROM pass_rate_target_members WHERE target_id=?`), row.ID); err != nil {
				return PassRateTarget{}, err
			}
		}
		for _, memberID := range memberIDs {
			if _, err = w.ExecContext(w.Context, w.Rebind(`INSERT INTO pass_rate_target_members(target_id,sample_type_id) VALUES(?,?)`), row.ID, memberID); err != nil {
				return PassRateTarget{}, err
			}
		}
	}
	if create {
		return row.PassRateTarget, w.Event("create", "pass_rate_target", row.ID, nil, row.PassRateTarget, in.Reason)
	}
	return row.PassRateTarget, w.Event("update", "pass_rate_target", row.ID, before, row.PassRateTarget, in.Reason)
}

func resolveTargetMembers(ctx context.Context, q store.Reader, ids []string) ([]data.SampleType, error) {
	var types []data.SampleType
	if err := q.SelectContext(ctx, &types, `SELECT `+sampleTypeColumns+` FROM sample_types`); err != nil {
		return nil, err
	}
	if len(ids) > len(types) {
		return nil, invalid("invalid_sample_type_combination", "sample_type_ids")
	}
	byID := make(map[string]data.SampleType, len(types))
	for _, sample := range types {
		byID[sample.ID] = sample
	}
	sorted := slices.Clone(ids)
	slices.Sort(sorted)
	members := make([]data.SampleType, 0, len(sorted))
	for i, id := range sorted {
		if i > 0 && sorted[i-1] == id {
			return nil, invalid("duplicate_sample_type", "sample_type_ids")
		}
		sample, ok := byID[id]
		if !ok {
			return nil, invalid("invalid_sample_type", "sample_type_ids")
		}
		members = append(members, sample)
	}
	return members, nil
}

func (h HTTP) passRateTargets(c *gin.Context) {
	if !query(c, "inspection_kind") {
		return
	}
	kind := c.Query("inspection_kind")
	if kind != "NORMAL" && kind != "SAMPLING" {
		httpx.Fail(c, httpx.BadRequest("inspection_kind 必须为 NORMAL 或 SAMPLING"))
		return
	}
	h.read(c, func(ctx context.Context, q store.Reader, _ store.Snapshot) (any, error) {
		operations, err := selectPassRateTargets(ctx, q, kind)
		return gin.H{"inspection_kind": kind, "items": operations, "total": len(operations)}, err
	})
}

func selectPassRateTargets(ctx context.Context, q store.Reader, kind string) ([]operationTargets, error) {
	operations := []operationTargets{}
	if err := q.SelectContext(ctx, &operations, `SELECT id,code,label,active FROM dict_items WHERE category='inspection_operation' ORDER BY sort_no,code,id`); err != nil {
		return nil, err
	}
	byID := make(map[string]*operationTargets, len(operations))
	for i := range operations {
		operation := &operations[i]
		operation.Targets = []PassRateTarget{}
		byID[operation.ID] = operation
	}
	var rows []targetRow
	if err := q.SelectContext(ctx, &rows, q.Rebind(`SELECT `+targetColumns+` FROM pass_rate_targets WHERE inspection_kind=? ORDER BY member_key,id`), kind); err != nil {
		return nil, err
	}
	if len(rows) == 0 {
		return operations, nil
	}
	var members []struct {
		TargetID string `db:"target_id"`
		data.SampleType
	}
	if err := q.SelectContext(ctx, &members, q.Rebind(`SELECT m.target_id,`+targetMemberColumns+targetMembersFrom+`
		JOIN pass_rate_targets t ON t.id=m.target_id WHERE t.inspection_kind=? ORDER BY st.id`), kind); err != nil {
		return nil, err
	}
	byTarget := map[string][]data.SampleType{}
	for _, member := range members {
		byTarget[member.TargetID] = append(byTarget[member.TargetID], member.SampleType)
	}
	buckets, err := targetCountBuckets(ctx, q, kind)
	if err != nil {
		return nil, err
	}
	for _, row := range rows {
		target := row.PassRateTarget
		target.TargetPercent = float64(row.Hundredths) / 100
		target.SampleTypes = byTarget[row.ID]
		counts := []Counts{}
		for _, sample := range target.SampleTypes {
			counts = append(counts, buckets[targetBucket{row.OperationID, sample.ID}]...)
		}
		target.Actual = &targetActual{SubmissionCount: len(counts)}
		actual, err := aggregateCountValues(len(counts), func(i int) Counts { return counts[i] })
		if err == nil {
			target.Actual.Total = &actual.Total
			target.Actual.Qualified = &actual.Qualified
			target.Actual.PassRate = actual.PassRate
			target.Actual.PassRateReason = actual.Reason
		} else {
			// An out-of-range aggregate should not hide the configured target.
			reason := "quantity_overflow"
			target.Actual.PassRateReason = &reason
		}
		operation := byID[row.OperationID]
		operation.Targets = append(operation.Targets, target)
	}
	return operations, nil
}

type targetBucket struct {
	OperationID  string `db:"operation_id"`
	SampleTypeID string `db:"sample_type_id"`
}

func targetCountBuckets(ctx context.Context, q store.Reader, kind string) (map[targetBucket][]Counts, error) {
	var rows []struct {
		targetBucket
		Total     *int64 `db:"total_qty"`
		Qualified *int64 `db:"qualified_qty"`
	}
	query := `SELECT g.operation_id,f.sample_type_id,r.total_qty,r.qualified_qty` + joined + `
		WHERE s.state='ACTIVE' AND s.inspection_kind=? AND g.inspection_kind=s.inspection_kind
		AND EXISTS (SELECT 1 FROM pass_rate_targets t JOIN pass_rate_target_members m ON m.target_id=t.id
			WHERE t.inspection_kind=g.inspection_kind AND t.operation_id=g.operation_id AND m.sample_type_id=f.sample_type_id)`
	if err := q.SelectContext(ctx, &rows, q.Rebind(query), kind); err != nil {
		return nil, err
	}
	buckets := map[targetBucket][]Counts{}
	for _, row := range rows {
		buckets[row.targetBucket] = append(buckets[row.targetBucket], Counts{Total: row.Total, Qualified: row.Qualified})
	}
	return buckets, nil
}
