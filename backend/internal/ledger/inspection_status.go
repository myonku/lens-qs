package ledger

import (
	"cmp"
	"context"
	"slices"

	"github.com/gin-gonic/gin"
	"github.com/jmoiron/sqlx"
	"github.com/myonku/lens-qs-api/internal/pkg/httpx"
	"github.com/myonku/lens-qs-api/internal/store"
)

const (
	inspectionNotStarted = "NOT_STARTED"
	inspectionInProgress = "IN_PROGRESS"
	inspectionClosed     = "CLOSED"
)

type statusOperation struct {
	OperationID    string `db:"operation_id" json:"operation_id"`
	OperationLabel string `db:"operation_label" json:"operation_label"`
	Kind           string `db:"inspection_kind" json:"inspection_kind"`
}

type inspectionWork struct {
	ActiveCount       int   `db:"active_count" json:"active_submission_count"`
	PendingTotalCount int   `db:"pending_total_count" json:"pending_total_count"`
	RecordedQty       int64 `db:"-" json:"recorded_qty"`
}

type batchOperationStatus struct {
	statusOperation
	inspectionWork
	GroupID           *string `db:"operation_group_id" json:"operation_group_id"`
	ReportingState    string  `db:"reporting_state" json:"reporting_state"`
	PreviousOperation *string `db:"previous_operation_id" json:"previous_operation_id"`
}

type batchInspectionStatus struct {
	NormalState          string                 `json:"normal_state"`
	RouteOperationCount  int                    `json:"route_operation_count"`
	ClosedOperationCount int                    `json:"closed_operation_count"`
	Operations           []batchOperationStatus `json:"operations"`
}

type formOperationStatus struct {
	statusOperation
	inspectionWork
	BatchCount        int `json:"order_batch_count"`
	StartedBatchCount int `json:"started_order_batch_count"`
	ClosedBatchCount  int `json:"closed_order_batch_count"`
}

type formInspectionStatus struct {
	NormalState      string                `json:"normal_state"`
	BatchCount       int                   `json:"order_batch_count"`
	ClosedBatchCount int                   `json:"closed_order_batch_count"`
	Operations       []formOperationStatus `json:"operations"`
}

func statusRequested(c *gin.Context) (bool, bool) {
	return boolQuery(c, "include_status")
}

func boolQuery(c *gin.Context, name string) (bool, bool) {
	value, present := c.GetQuery(name)
	if !present || value == "false" {
		return false, true
	}
	if value == "true" {
		return true, true
	}
	httpx.Fail(c, httpx.BadRequest(name+" 只能为 true 或 false"))
	return false, false
}

type batchStatus struct {
	id, formID string
	batchInspectionStatus
}

// Start with the requested page's lots so a new lot with no route or groups
// still gets a status. Normal operations come from the pinned route.
func loadBatchStatuses(ctx context.Context, q store.Reader, ids []string, byForm bool) ([]batchStatus, error) {
	if len(ids) == 0 {
		return nil, nil
	}
	column := "id"
	if byForm {
		column = "form_registration_id"
	}
	// DOUBLE PRECISION avoids SQLite integer SUM overflow. Nonnegative
	// integer totals are exact up to MaxQuantity, which is checked below.
	statement, args, err := sqlx.In(`WITH lots AS (
		SELECT id,form_registration_id FROM product_lots WHERE `+column+` IN (?)
	), operations AS (
		SELECT p.id AS lot_id,d.id AS operation_id,COALESCE(g.operation_label,d.label) AS operation_label,
			'NORMAL' AS inspection_kind,route.position,route.previous_operation_id,g.id AS operation_group_id,
			COALESCE(g.reporting_state,'NOT_STARTED') AS reporting_state
		FROM lots p JOIN normal_route_steps route ON route.product_lot_id=p.id
		JOIN dict_items d ON d.id=route.operation_id
		LEFT JOIN operation_groups g ON g.product_lot_id=p.id AND g.operation_id=d.id AND g.inspection_kind='NORMAL'
		UNION ALL
		SELECT p.id,g.operation_id,g.operation_label,g.inspection_kind,NULL,NULL,g.id,g.reporting_state
		FROM lots p JOIN operation_groups g ON g.product_lot_id=p.id AND g.inspection_kind='SAMPLING'
	)
	SELECT p.id AS lot_id,p.form_registration_id,COALESCE(o.operation_id,'') AS operation_id,
		COALESCE(o.operation_label,'') AS operation_label,COALESCE(o.inspection_kind,'') AS inspection_kind,
		o.previous_operation_id,o.operation_group_id,COALESCE(o.reporting_state,'') AS reporting_state,
		COUNT(r.id) AS active_count,COUNT(r.id)-COUNT(r.total_qty) AS pending_total_count,
		COALESCE(SUM(CAST(r.total_qty AS DOUBLE PRECISION)),0) AS total
	FROM lots p LEFT JOIN operations o ON o.lot_id=p.id
	LEFT JOIN inspection_submissions s ON s.operation_group_id=o.operation_group_id AND s.state='ACTIVE'
	LEFT JOIN submission_revisions r ON r.id=s.current_revision_id AND r.submission_id=s.id
	GROUP BY p.id,p.form_registration_id,o.operation_id,o.operation_label,o.inspection_kind,o.position,
		o.previous_operation_id,o.operation_group_id,o.reporting_state
	ORDER BY p.id,o.inspection_kind,o.position,o.operation_id`, ids)
	if err != nil {
		return nil, err
	}
	var rows []struct {
		LotID  string  `db:"lot_id"`
		FormID string  `db:"form_registration_id"`
		Total  float64 `db:"total"`
		batchOperationStatus
	}
	if err = q.SelectContext(ctx, &rows, q.Rebind(statement), args...); err != nil {
		return nil, err
	}
	var batches []batchStatus
	for _, row := range rows {
		if len(batches) == 0 || batches[len(batches)-1].id != row.LotID {
			batches = append(batches, batchStatus{
				id: row.LotID, formID: row.FormID,
				batchInspectionStatus: batchInspectionStatus{NormalState: inspectionNotStarted, Operations: []batchOperationStatus{}},
			})
		}
		if row.OperationID == "" {
			continue
		}
		if row.Total < 0 || row.Total > float64(MaxQuantity) {
			return nil, invalid("quantity_overflow", "quantity")
		}
		batch := &batches[len(batches)-1]
		row.RecordedQty = int64(row.Total)
		batch.Operations = append(batch.Operations, row.batchOperationStatus)
		if row.Kind == "NORMAL" {
			batch.RouteOperationCount++
			if row.GroupID != nil {
				batch.NormalState = inspectionInProgress
			}
			if row.ReportingState == inspectionClosed {
				batch.ClosedOperationCount++
			}
		}
	}
	for i := range batches {
		batch := &batches[i]
		if batch.RouteOperationCount > 0 && batch.ClosedOperationCount == batch.RouteOperationCount {
			batch.NormalState = inspectionClosed
		}
	}
	return batches, nil
}

func attachBatchStatuses(ctx context.Context, q store.Reader, lots []ProductLot) error {
	ids := make([]string, len(lots))
	for i := range lots {
		ids[i] = lots[i].ID
	}
	batches, err := loadBatchStatuses(ctx, q, ids, false)
	if err != nil {
		return err
	}
	statuses := make(map[string]*batchInspectionStatus, len(batches))
	for i := range batches {
		statuses[batches[i].id] = &batches[i].batchInspectionStatus
	}
	for i := range lots {
		lots[i].InspectionStatus = statuses[lots[i].ID]
	}
	return nil
}

func attachFormStatuses(ctx context.Context, q store.Reader, forms []FormRegistration) error {
	ids := make([]string, len(forms))
	statuses := make(map[string]*formInspectionStatus, len(forms))
	for i := range forms {
		form := &forms[i]
		ids[i] = form.ID
		form.InspectionStatus = &formInspectionStatus{NormalState: inspectionNotStarted, Operations: []formOperationStatus{}}
		statuses[form.ID] = form.InspectionStatus
	}
	batches, err := loadBatchStatuses(ctx, q, ids, true)
	if err != nil {
		return err
	}
	for _, batch := range batches {
		status := statuses[batch.formID]
		status.BatchCount++
		if batch.NormalState != inspectionNotStarted {
			status.NormalState = inspectionInProgress
		}
		if batch.NormalState == inspectionClosed {
			status.ClosedBatchCount++
		}
		for _, step := range batch.Operations {
			index := slices.IndexFunc(status.Operations, func(op formOperationStatus) bool {
				return op.OperationID == step.OperationID && op.Kind == step.Kind
			})
			if index == -1 {
				index = len(status.Operations)
				status.Operations = append(status.Operations, formOperationStatus{statusOperation: step.statusOperation})
			}
			op := &status.Operations[index]
			op.BatchCount++
			if step.GroupID != nil {
				op.StartedBatchCount++
			}
			if step.ReportingState == inspectionClosed {
				op.ClosedBatchCount++
			}
			op.ActiveCount += step.ActiveCount
			op.PendingTotalCount += step.PendingTotalCount
			op.RecordedQty, err = Add(op.RecordedQty, step.RecordedQty)
			if err != nil {
				return err
			}
		}
	}
	for _, form := range forms {
		status := form.InspectionStatus
		if form.AllocationStatus == "CLOSED" && status.BatchCount > 0 && status.ClosedBatchCount == status.BatchCount {
			status.NormalState = inspectionClosed
		}
		slices.SortFunc(status.Operations, func(a, b formOperationStatus) int {
			if byKind := cmp.Compare(a.Kind, b.Kind); byKind != 0 {
				return byKind
			}
			return cmp.Compare(a.OperationID, b.OperationID)
		})
	}
	return nil
}
