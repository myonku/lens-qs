package ledger

import (
	"database/sql"
	"fmt"
	"math"
	"slices"
	"strings"

	"github.com/myonku/lens-qs-api/internal/pkg/httpx"
)

const activeGroupRevisions = ` FROM inspection_submissions s
	JOIN submission_revisions r ON r.id=s.current_revision_id AND r.submission_id=s.id
	WHERE s.operation_group_id=? AND s.state='ACTIVE'`

type normalOperation struct {
	ID      string  `db:"id"`
	Label   string  `db:"label"`
	GroupID *string `db:"group_id"`
}

func (r *Repository) normalRoute(group Group) ([]normalOperation, int, error) {
	w := r.w
	var route []normalOperation
	err := w.SelectContext(w.Context, &route, w.Rebind(`SELECT d.id,d.label,g.id AS group_id
		FROM dict_items d LEFT JOIN operation_groups g
		  ON g.operation_id=d.id AND g.product_lot_id=? AND g.inspection_kind='NORMAL'
		WHERE d.category='inspection_operation' AND d.active=1 AND d.code<>'GENERAL'
		ORDER BY d.sort_no,d.code`), group.LotID)
	if err != nil {
		return nil, 0, err
	}
	at := slices.IndexFunc(route, func(op normalOperation) bool { return op.ID == group.OperationID })
	if at == -1 {
		return nil, 0, invalid("operation_outside_normal_route", "operation_id")
	}
	return route, at, nil
}

func previousOperationRequired(operation normalOperation) error {
	return httpx.Conflict(fmt.Sprintf("请先填报上一道工序「%s」", operation.Label), map[string]any{
		"reason": "previous_operation_required", "previous_operation_id": operation.ID,
		"previous_operation_label": operation.Label, "previous_operation_group_id": operation.GroupID,
	})
}

type operationQuantities struct {
	active, totalsKnown, qualifiedKnown int
	total, qualified                    int64
}

func (q operationQuantities) allTotalsKnown() bool {
	return q.active > 0 && q.active == q.totalsKnown
}

func (r *Repository) operationQuantities(groupID string) (operationQuantities, error) {
	w := r.w
	rows, err := w.QueryxContext(w.Context, w.Rebind(`SELECT r.total_qty,r.qualified_qty`+activeGroupRevisions), groupID)
	if err != nil {
		return operationQuantities{}, err
	}
	defer rows.Close()
	var q operationQuantities
	for rows.Next() {
		var total, qualified sql.NullInt64
		if err := rows.Scan(&total, &qualified); err != nil {
			return q, err
		}
		q.active++
		if total.Valid {
			q.totalsKnown++
			q.total += min(total.Int64, math.MaxInt64-q.total)
		}
		if qualified.Valid && (!total.Valid || qualified.Int64 <= total.Int64) {
			q.qualifiedKnown++
			q.qualified += min(qualified.Int64, math.MaxInt64-q.qualified)
		}
	}
	return q, rows.Err()
}

type operationOutput struct {
	state string
	operationQuantities
}

func (o operationOutput) final() bool {
	return o.state == "CLOSED" && o.allTotalsKnown() && o.active == o.qualifiedKnown
}

func (r *Repository) previousOutput(op normalOperation) (operationOutput, error) {
	if op.GroupID == nil {
		return operationOutput{}, nil
	}
	w := r.w
	var out operationOutput
	if err := w.GetContext(w.Context, &out.state, w.Rebind(`SELECT reporting_state FROM operation_groups WHERE id=?`), *op.GroupID); err != nil {
		return out, err
	}
	var err error
	out.operationQuantities, err = r.operationQuantities(*op.GroupID)
	return out, err
}

func checkNormalQuantity(group Group, q operationQuantities, initial int64, previous *normalOperation, output operationOutput) error {
	if q.total > initial {
		return httpx.Validation(fmt.Sprintf("工序「%s」累计检验总数 %d 片不能超过初始生产批数量 %d 片", group.OperationLabel, q.total, initial), map[string]any{
			"reason": "total_qty_exceeds_initial_qty", "path": "counts.total_qty",
			"operation_group_id": group.ID, "operation_id": group.OperationID, "operation_label": group.OperationLabel,
			"total_qty": q.total, "initial_qty": initial,
		})
	}
	if previous == nil || q.active == 0 {
		return nil
	}
	if output.active == 0 {
		return previousOperationRequired(*previous)
	}
	if q.total > output.qualified {
		return httpx.Validation(fmt.Sprintf("工序「%s」累计检验总数 %d 片不能超过上一道工序「%s」已提交的累计合格数 %d 片",
			group.OperationLabel, q.total, previous.Label, output.qualified), map[string]any{
			"reason": "total_qty_exceeds_previous_operation_qualified_qty", "path": "counts.total_qty",
			"operation_group_id": group.ID, "operation_label": group.OperationLabel, "total_qty": q.total,
			"previous_operation_group_id": previous.GroupID, "previous_operation_label": previous.Label,
			"previous_operation_qualified_qty": output.qualified,
		})
	}
	return nil
}

// Reconcile after publishing the pending revision or cancellation in the write
// transaction. A downstream conflict rolls back the initiating change as well.
func (r *Repository) reconcileNormal(group Group, initial int64, batchMode string, resetManual, touch bool) error {
	route, start, err := r.normalRoute(group)
	if err != nil {
		return err
	}
	var output operationOutput
	if start > 0 {
		output, err = r.previousOutput(route[start-1])
		if err != nil {
			return err
		}
	}
	for i := start; i < len(route) && route[i].GroupID != nil; i++ {
		current := group
		if i != start {
			current, err = readOne[Group](r.w.Context, r.w, `SELECT * FROM operation_groups WHERE id=?`, *route[i].GroupID)
			if err != nil {
				return err
			}
		}
		q, err := r.operationQuantities(current.ID)
		if err != nil {
			return err
		}
		var previous *normalOperation
		target, final := initial, true
		if i > 0 {
			previous = &route[i-1]
			target, final = min(initial, output.qualified), output.final()
		}
		if err = checkNormalQuantity(current, q, initial, previous, output); err != nil {
			return err
		}
		next := current
		if i == start {
			next.Mode = batchMode
		}
		next.State, next.CloseKind = "OPEN", ""
		if final && q.allTotalsKnown() {
			switch {
			case q.total == target:
				next.State, next.CloseKind = "CLOSED", "AUTO"
			case i > 0 && current.CloseKind == "MANUAL" && !(resetManual && i == start):
				next.State, next.CloseKind = "CLOSED", current.CloseKind
			}
		}
		action := "submissions_changed"
		if current.State != next.State || current.CloseKind != next.CloseKind {
			action = "auto_reopen"
			if next.State == "CLOSED" {
				action = "auto_close"
			}
		}
		if action != "submissions_changed" || (i == start && touch) {
			if _, err = r.recordGroupChange(current, next, action, nil); err != nil {
				return err
			}
		}
		output = operationOutput{next.State, q}
	}
	return nil
}

func (r *Repository) recordGroupChange(before, after Group, action string, reason *string) (Group, error) {
	w := r.w
	after.Version++
	_, err := w.ExecContext(w.Context, w.Rebind(`UPDATE operation_groups
		SET reporting_state=?,close_kind=?,batch_mode=?,version=? WHERE id=? AND version=?`),
		after.State, after.CloseKind, after.Mode, after.Version, after.ID, before.Version)
	if err == nil {
		err = w.Event(action, "operation_group", after.ID, before, after, reason)
	}
	return after, err
}

func (r *Repository) submissionChanged(group Group, initial *int64, quantitiesChanged, resetManual, batchChanged bool) error {
	mode := group.Mode
	if batchChanged {
		var counts struct {
			Active int `db:"active"`
			Named  int `db:"named"`
		}
		w := r.w
		if err := w.GetContext(w.Context, &counts, w.Rebind(`SELECT COUNT(*) active,COUNT(batch_no) named
			FROM inspection_submissions WHERE operation_group_id=? AND state='ACTIVE'`), group.ID); err != nil {
			return err
		}
		mode = "EMPTY"
		if counts.Named > 0 {
			mode = "SPLIT"
		} else if counts.Active > 0 {
			mode = "WHOLE"
		}
	}
	if group.Kind == "NORMAL" && initial != nil && quantitiesChanged {
		return r.reconcileNormal(group, *initial, mode, resetManual, true)
	}
	if batchChanged {
		after := group
		after.Mode = mode
		if after.Kind == "SAMPLING" {
			after.State = "OPEN"
		}
		_, err := r.recordGroupChange(group, after, "submissions_changed", nil)
		return err
	}
	return nil
}

// The manual endpoint confirms a shortage against finalized predecessor output.
// Reopening is reserved for a manual confirmation. Quantity changes also
// recompute the automatic state through the ordinary submission path.
func (r *Repository) GroupState(id string, expected int64, closed bool, reason string) (Group, error) {
	if err := checkExpectedVersion(expected); err != nil {
		return Group{}, err
	}
	g, err := r.group(id)
	if err != nil {
		return g, err
	}
	if expected != g.Version {
		return g, versionConflict(g.ID, g.Version)
	}
	if strings.TrimSpace(reason) == "" {
		return g, invalid("reason_required", "reason")
	}
	if g.Kind != "NORMAL" {
		return g, reasonConflict("operation_completion_not_applicable")
	}
	if (g.State == "CLOSED") == closed {
		return g, reasonConflict("group_state_conflict")
	}
	lot, err := registeredLot(r.w.Context, r.w, g.LotID, "operation_group_id")
	if err != nil {
		return g, err
	}
	next, action := g, "manual_reopen"
	if closed {
		route, at, err := r.normalRoute(g)
		if err != nil {
			return g, err
		}
		if at == 0 {
			return g, reasonConflict("manual_short_close_requires_predecessor")
		}
		output, err := r.previousOutput(route[at-1])
		if err != nil {
			return g, err
		}
		q, err := r.operationQuantities(g.ID)
		if err != nil {
			return g, err
		}
		if !output.final() || !q.allTotalsKnown() || q.total >= min(*lot.InitialQty, output.qualified) {
			return g, reasonConflict("manual_short_close_not_available")
		}
		next.State, next.CloseKind, action = "CLOSED", "MANUAL", "manual_close"
	} else {
		if g.CloseKind != "MANUAL" {
			return g, reasonConflict("manual_reopen_requires_manual_close")
		}
		next.State, next.CloseKind = "OPEN", ""
	}
	next, err = r.recordGroupChange(g, next, action, &reason)
	if err != nil {
		return g, err
	}
	if err := r.reconcileNormal(next, *lot.InitialQty, next.Mode, false, false); err != nil {
		return g, err
	}
	return next, nil
}
