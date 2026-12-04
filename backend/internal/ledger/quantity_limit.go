package ledger

import (
	"database/sql"
	"fmt"
	"math"
	"strings"

	"github.com/myonku/lens-qs-api/internal/pkg/httpx"
)

type operationQuantities struct {
	active, totalsKnown, qualifiedKnown int
	total, qualified                    int64
}

func (q *operationQuantities) add(total, qualified sql.NullInt64) {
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

func (q operationQuantities) allTotalsKnown() bool { return q.active == q.totalsKnown }

func (s *normalStep) groupID() *string {
	if s.group.ID == "" {
		return nil
	}
	return &s.group.ID
}

func previousOperationRequired(operation *normalStep) error {
	return httpx.Conflict(fmt.Sprintf("请先填报上一道工序「%s」", operation.Label), map[string]any{
		"reason": "previous_operation_required", "previous_operation_id": operation.ID,
		"previous_operation_label": operation.Label, "previous_operation_group_id": operation.groupID(),
	})
}

type quantityBasis struct {
	previous        *normalStep
	linked          *normalStep
	quantities      operationQuantities
	available       int64
	target          int64
	final           bool
	zeroOK          bool
	emptyPreviousOK bool
}

func (route normalRoute) basis(step *normalStep) quantityBasis {
	b := quantityBasis{previous: route.previous(step), linked: route.linked(step), quantities: step.quantities, available: route.lot.Quantity, final: true}
	if b.linked != nil {
		other := b.linked.quantities
		b.quantities.active += other.active
		b.quantities.totalsKnown += other.totalsKnown
		b.quantities.total += min(other.total, math.MaxInt64-b.quantities.total)
		b.zeroOK = true
	}
	if b.previous != nil {
		p := b.previous.quantities
		b.available = min(b.available, p.qualified)
		b.final = b.previous.group.State == "CLOSED" && p.allTotalsKnown() && p.active == p.qualifiedKnown
		if partner := route.linked(b.previous); partner != nil {
			// An empty, closed combined step has final output zero. The
			// measurement side must also have completed before OQC can finish.
			b.final = b.final && partner.group.State == "CLOSED"
			b.zeroOK = true
			b.emptyPreviousOK = true
		} else {
			b.final = b.final && p.active > 0
		}
	}
	b.target = b.available
	if step.Code == oqcCode && b.previous != nil && b.previous.Code == combinedCode {
		b.target = oqcCompletionTarget(b.available)
	}
	return b
}

func oqcCompletionTarget(qualified int64) int64 {
	switch {
	case qualified <= 100:
		return qualified
	case qualified <= 1_200:
		return 100
	case qualified <= 3_200:
		return 125
	case qualified <= 10_000:
		return 200
	case qualified <= 35_000:
		return 315
	case qualified <= 150_000:
		return 500
	case qualified <= 500_000:
		return 800
	default:
		return 1_250
	}
}

func (b quantityBasis) canCloseManually() bool {
	q := b.quantities
	return b.previous != nil && b.final && q.active > 0 && q.allTotalsKnown() && q.total < b.target
}

func (b quantityBasis) canCloseAutomatically() bool {
	q := b.quantities
	return b.final && q.allTotalsKnown() && q.total >= b.target && q.total <= b.available && (q.active > 0 || b.zeroOK)
}

type Completion struct {
	AvailableQty           int64   `json:"available_qty"`
	TargetQty              *int64  `json:"target_qty"`
	RecordedQty            int64   `json:"recorded_qty"`
	PendingTotalCount      int     `json:"pending_total_count"`
	LinkedOperationID      *string `json:"linked_operation_id,omitempty"`
	LinkedOperationGroupID *string `json:"linked_operation_group_id,omitempty"`
	CanClose               bool    `json:"can_close"`
	CanReopen              bool    `json:"can_reopen"`
}

func (route normalRoute) completion(group Group) *Completion {
	step := route.find(group.OperationID)
	if group.Kind != "NORMAL" || step == nil {
		return nil
	}
	b := route.basis(step)
	writable := route.lot.ArchivedAt == nil
	c := &Completion{
		AvailableQty: b.available, RecordedQty: b.quantities.total,
		PendingTotalCount: b.quantities.active - b.quantities.totalsKnown,
		CanClose:          writable && group.State == "OPEN" && b.canCloseManually(),
		CanReopen:         writable && group.CloseKind == "MANUAL",
	}
	if b.final {
		c.TargetQty = &b.target
	}
	if b.linked != nil {
		c.LinkedOperationID, c.LinkedOperationGroupID = &b.linked.ID, b.linked.groupID()
	}
	return c
}

func checkNormalQuantity(step *normalStep, basis quantityBasis, lot ProductLot) error {
	q := basis.quantities
	label := fmt.Sprintf("工序「%s」累计检验总数", step.Label)
	if basis.linked != nil {
		label = "DMC+CNC+LOGO 与量测两支路累计检验总数"
		if step.groupID() == nil {
			step = basis.linked
		}
	}
	if q.total > lot.Quantity {
		return httpx.Validation(fmt.Sprintf("%s %d 片不能超过订单批次数量 %d 片", label, q.total, lot.Quantity), map[string]any{
			"reason": "total_qty_exceeds_order_batch_qty", "path": "counts.total_qty",
			"operation_group_id": step.groupID(), "operation_id": step.ID, "operation_label": step.Label,
			"total_qty": q.total, "order_batch_id": lot.ID, "order_batch_qty": lot.Quantity,
		})
	}
	previous := basis.previous
	if previous == nil || q.active == 0 {
		return nil
	}
	if previous.quantities.active == 0 && !basis.emptyPreviousOK {
		return previousOperationRequired(previous)
	}
	if q.total > previous.quantities.qualified {
		return httpx.Validation(fmt.Sprintf("%s %d 片不能超过上一道工序「%s」已提交的累计合格数 %d 片",
			label, q.total, previous.Label, previous.quantities.qualified), map[string]any{
			"reason": "total_qty_exceeds_previous_operation_qualified_qty", "path": "counts.total_qty",
			"operation_group_id": step.groupID(), "operation_label": step.Label, "total_qty": q.total,
			"previous_operation_group_id": previous.groupID(), "previous_operation_label": previous.Label,
			"previous_operation_qualified_qty": previous.quantities.qualified,
		})
	}
	return nil
}

// Steps are ordered by dependency. Reachability follows the saved edges and
// treats the two ARC consumers as one quantity and completion calculation.
func (r *Repository) reconcileNormal(route normalRoute, start *normalStep, resetManual, touch bool) error {
	affected := map[string]bool{start.ID: true}
	arcStateChanged := false
	for i := range route.steps {
		step := &route.steps[i]
		if step == route.measure {
			continue
		}
		previous := route.previous(step)
		reached := affected[step.ID] || (previous != nil && affected[previous.ID])
		if partner := route.linked(step); partner != nil {
			if !reached && !affected[partner.ID] {
				continue
			}
			affected[step.ID], affected[partner.ID] = true, true
			pairTouched := (touch && (start == step || start == partner || start == previous)) || arcStateChanged
			if err := r.reconcileStep(route, step, (start == step || start == partner) && resetManual, pairTouched); err != nil {
				return err
			}
		} else if reached {
			affected[step.ID] = true
			oldState := step.group.State
			if err := r.reconcileStep(route, step, step == start && resetManual, step == start && touch); err != nil {
				return err
			}
			if step.Code == arcCode {
				arcStateChanged = oldState != step.group.State
			}
		}
	}
	return nil
}

func (r *Repository) reconcileStep(route normalRoute, step *normalStep, resetManual, touch bool) error {
	b := route.basis(step)
	if err := checkNormalQuantity(step, b, route.lot); err != nil {
		return err
	}
	closeKind := ""
	switch {
	case b.canCloseAutomatically():
		closeKind = "AUTO"
	case !resetManual && step.group.CloseKind == "MANUAL" && b.canCloseManually():
		closeKind = "MANUAL"
	}
	for _, member := range []*normalStep{step, b.linked} {
		if member == nil {
			continue
		}
		if member.groupID() == nil {
			// Only a coupled closure creates a missing zero-quantity group.
			if b.linked == nil || closeKind == "" {
				continue
			}
			if err := r.ensureNormalGroup(route.lot.ID, member); err != nil {
				return err
			}
		}
		action := "submissions_changed"
		if member.group.CloseKind != closeKind || (member.group.State == "CLOSED") != (closeKind != "") {
			action = "auto_close"
			if closeKind == "" {
				action = "auto_reopen"
			}
		}
		if action != "submissions_changed" || touch {
			if err := r.changeCompletion(member, closeKind, action, nil); err != nil {
				return err
			}
		}
	}
	return nil
}

func (r *Repository) changeCompletion(step *normalStep, closeKind, action string, reason *string) error {
	before, after := step.group, step.group
	after.State, after.CloseKind = "OPEN", closeKind
	if closeKind != "" {
		after.State = "CLOSED"
	}
	next, err := r.recordGroupChange(before, after, action, reason)
	if err == nil {
		step.group = next
	}
	return err
}

func (r *Repository) recordGroupChange(before, after Group, action string, reason *string) (Group, error) {
	w := r.w
	after.Version++
	res, err := w.ExecContext(w.Context, w.Rebind(`UPDATE operation_groups
		SET reporting_state=?,close_kind=?,version=?,batch_no_counter=? WHERE id=? AND version=?`),
		after.State, after.CloseKind, after.Version, after.BatchCounter, after.ID, before.Version)
	if err != nil {
		return after, err
	}
	rows, err := res.RowsAffected()
	if err != nil {
		return after, err
	}
	if rows != 1 {
		return after, reasonConflict("version_conflict")
	}
	return after, w.Event(action, "operation_group", after.ID, before, after, reason)
}

func (r *Repository) submissionChanged(group Group, lot ProductLot, quantitiesChanged, resetManual, membershipChanged bool) error {
	if group.Kind == "NORMAL" && quantitiesChanged {
		route, err := loadNormalRoute(r.w.Context, r.w, lot)
		if err != nil {
			return err
		}
		step := route.find(group.OperationID)
		if step == nil {
			return invalid("operation_outside_normal_route", "operation_id")
		}
		// New membership advances the group's version and counter together.
		step.group.BatchCounter = group.BatchCounter
		return r.reconcileNormal(route, step, resetManual, true)
	}
	if membershipChanged {
		_, err := r.recordGroupChange(group, group, "submissions_changed", nil)
		return err
	}
	return nil
}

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
	lot, err := getLot(r.w.Context, r.w, g.LotID)
	if err != nil {
		return g, err
	}
	route, err := loadNormalRoute(r.w.Context, r.w, lot)
	if err != nil {
		return g, err
	}
	step := route.find(g.OperationID)
	if step == nil {
		return g, invalid("operation_outside_normal_route", "operation_id")
	}
	b := route.basis(step)
	closeKind, action := "", "manual_reopen"
	if closed {
		if b.previous == nil {
			return g, reasonConflict("manual_short_close_requires_predecessor")
		}
		if !b.canCloseManually() {
			return g, reasonConflict("manual_short_close_not_available")
		}
		closeKind, action = "MANUAL", "manual_close"
	} else if g.CloseKind != "MANUAL" {
		return g, reasonConflict("manual_reopen_requires_manual_close")
	}
	for _, member := range []*normalStep{step, b.linked} {
		if member == nil {
			continue
		}
		if err := r.ensureNormalGroup(lot.ID, member); err != nil {
			return g, err
		}
		if err := r.changeCompletion(member, closeKind, action, &reason); err != nil {
			return g, err
		}
	}
	if err := r.reconcileNormal(route, step, false, false); err != nil {
		return g, err
	}
	return step.group, nil
}
