package ledger

import (
	"database/sql"
	"fmt"

	"github.com/myonku/lens-qs-api/internal/pkg/httpx"
)

// The pending revision is already in the current set of this write transaction.
func (r *Repository) checkPreviousOperationQuantity(groupID string) error {
	w := r.w
	var previous struct {
		ID    string `db:"id"`
		Label string `db:"operation_label"`
		State string `db:"reporting_state"`
	}
	err := w.GetContext(w.Context, &previous, w.Rebind(`SELECT p.id, p.operation_label, p.reporting_state
		FROM operation_groups g
		JOIN dict_items d ON d.id=g.operation_id
		JOIN operation_groups p ON p.product_lot_id=g.product_lot_id AND p.inspection_kind=g.inspection_kind
		JOIN dict_items pd ON pd.id=p.operation_id
		WHERE g.id=? AND d.code<>'GENERAL' AND pd.code<>'GENERAL'
		  AND (pd.sort_no<d.sort_no OR (pd.sort_no=d.sort_no AND pd.code<d.code))
		ORDER BY pd.sort_no DESC, pd.code DESC LIMIT 1`), groupID)
	if err == sql.ErrNoRows {
		return nil
	}
	if err != nil || previous.State != "CLOSED" {
		return err
	}

	const activeRevisions = ` FROM inspection_submissions s
		JOIN submission_revisions r ON r.id=s.current_revision_id AND r.submission_id=s.id
		WHERE s.operation_group_id=? AND s.state='ACTIVE'`
	var quantities []sql.NullInt64
	if err := w.SelectContext(w.Context, &quantities, w.Rebind(`SELECT r.qualified_qty`+activeRevisions), previous.ID); err != nil {
		return err
	}
	for _, qty := range quantities {
		if !qty.Valid {
			return nil
		}
	}
	var qualified int64
	for _, qty := range quantities {
		qualified, err = Add(qualified, qty.Int64)
		if err != nil {
			return err
		}
	}
	if err := w.SelectContext(w.Context, &quantities, w.Rebind(`SELECT r.total_qty`+activeRevisions), groupID); err != nil {
		return err
	}
	var total int64
	for _, qty := range quantities {
		if qty.Valid {
			total, err = Add(total, qty.Int64)
			if err != nil {
				return err
			}
		}
	}
	if total > qualified {
		return httpx.Validation(fmt.Sprintf("本工序累计检验总数 %d 片不能超过上一道工序「%s」累计合格数 %d 片", total, previous.Label, qualified), map[string]any{
			"reason":                           "total_qty_exceeds_previous_operation_qualified_qty",
			"path":                             "counts.total_qty",
			"operation_group_id":               groupID,
			"previous_operation_group_id":      previous.ID,
			"previous_operation_label":         previous.Label,
			"previous_operation_qualified_qty": qualified,
			"total_qty":                        total,
		})
	}
	return nil
}
