package ledger

import (
	"context"
	"database/sql"
	"slices"

	"github.com/myonku/lens-qs-api/internal/store"
)

const (
	arcCode      = "ARC镀膜"
	combinedCode = "DMC+CNC+LOGO"
	measureCode  = "量测"
	oqcCode      = "OQC+包装"
)

type routeOperation struct {
	ID    string `db:"id"`
	Code  string `db:"code"`
	Label string `db:"label"`
}

type normalStep struct {
	routeOperation
	PreviousID *string `db:"previous_operation_id"`
	group      Group
	quantities operationQuantities
}

type normalRoute struct {
	lot      ProductLot
	steps    []normalStep
	combined *normalStep
	measure  *normalStep
}

// Pin predecessor identities when the first normal group is created. Directory
// labels may change later. Neither sort order nor a later addition moves a step.
func (r *Repository) bindNormalRoute(lot *ProductLot) error {
	if lot.RouteVersion != 0 {
		return nil
	}
	w := r.w
	var active []routeOperation
	if err := w.SelectContext(w.Context, &active, `SELECT id,code,label FROM dict_items
		WHERE category='inspection_operation' AND active=1 AND code<>'GENERAL' ORDER BY code`); err != nil {
		return err
	}
	byCode := make(map[string]routeOperation, len(active))
	for _, op := range active {
		byCode[op.Code] = op
	}
	ops := active
	fork := byCode[arcCode].ID != "" || byCode[measureCode].ID != ""
	if fork {
		for _, code := range []string{arcCode, combinedCode, measureCode, oqcCode} {
			if byCode[code].ID == "" {
				return reasonConflict("normal_route_not_configured")
			}
		}
		ops = nil
		for _, code := range []string{"一次加硬", "PhCh旋涂变色", "二次加硬", arcCode, combinedCode, measureCode, oqcCode} {
			if op, ok := byCode[code]; ok {
				ops = append(ops, op)
			}
		}
	}
	var prior *string
	for i, op := range ops {
		previous := prior
		if fork {
			switch op.Code {
			case measureCode:
				previous = new(byCode[arcCode].ID)
			case oqcCode:
				previous = new(byCode[combinedCode].ID)
			}
		}
		if _, err := w.ExecContext(w.Context, w.Rebind(`INSERT INTO normal_route_steps
			(product_lot_id,operation_id,position,previous_operation_id) VALUES(?,?,?,?)`), lot.ID, op.ID, i+1, previous); err != nil {
			return err
		}
		prior = &op.ID
	}
	lot.RouteVersion = 2
	_, err := w.ExecContext(w.Context, w.Rebind(`UPDATE product_lots SET normal_route_version=? WHERE id=?`), lot.RouteVersion, lot.ID)
	return err
}

func loadRouteSteps(ctx context.Context, q store.Reader, lot ProductLot) (normalRoute, error) {
	route := normalRoute{lot: lot}
	if err := q.SelectContext(ctx, &route.steps, q.Rebind(`SELECT d.id,d.code,d.label,s.previous_operation_id
		FROM normal_route_steps s JOIN dict_items d ON d.id=s.operation_id
		WHERE s.product_lot_id=? ORDER BY s.position`), lot.ID); err != nil {
		return route, err
	}
	for i := range route.steps {
		step := &route.steps[i]
		switch step.Code {
		case combinedCode:
			route.combined = step
		case measureCode:
			route.measure = step
		}
	}
	return route, nil
}

func loadNormalRoute(ctx context.Context, q store.Reader, lot ProductLot) (normalRoute, error) {
	if lot.RouteVersion == 0 {
		return normalRoute{lot: lot}, nil
	}
	route, err := loadRouteSteps(ctx, q, lot)
	if err != nil {
		return route, err
	}
	rows, err := q.QueryxContext(ctx, q.Rebind(`SELECT g.*,r.id AS quantity_revision_id,r.total_qty,r.qualified_qty
		FROM operation_groups g
		LEFT JOIN inspection_submissions s ON s.operation_group_id=g.id AND s.state='ACTIVE'
		LEFT JOIN submission_revisions r ON r.id=s.current_revision_id AND r.submission_id=s.id
		WHERE g.product_lot_id=? AND g.inspection_kind='NORMAL'`), lot.ID)
	if err != nil {
		return route, err
	}
	defer rows.Close()
	for rows.Next() {
		var row struct {
			Group
			RevisionID *string       `db:"quantity_revision_id"`
			Total      sql.NullInt64 `db:"total_qty"`
			Qualified  sql.NullInt64 `db:"qualified_qty"`
		}
		if err := rows.StructScan(&row); err != nil {
			return route, err
		}
		if step := route.find(row.OperationID); step != nil {
			step.group = row.Group
			if row.RevisionID != nil {
				step.quantities.add(row.Total, row.Qualified)
			}
		}
	}
	return route, rows.Err()
}

func (r normalRoute) find(operationID string) *normalStep {
	at := slices.IndexFunc(r.steps, func(s normalStep) bool { return s.ID == operationID })
	if at < 0 {
		return nil
	}
	return &r.steps[at]
}

func (r normalRoute) previous(step *normalStep) *normalStep {
	if step.PreviousID == nil {
		return nil
	}
	return r.find(*step.PreviousID)
}

func (r normalRoute) linked(step *normalStep) *normalStep {
	if r.measure == nil {
		return nil
	}
	switch step {
	case r.combined:
		return r.measure
	case r.measure:
		return r.combined
	default:
		return nil
	}
}
