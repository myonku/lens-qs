package store

import (
	"context"
	"encoding/json"
	"strconv"

	"github.com/jmoiron/sqlx"
	"github.com/myonku/lens-qs-api/internal/pkg/id"
)

// Preserve the former status in history while releasing sampling-only locks
// and making preexisting sampling groups available for ordinary entry.
func upgradeSamplingCompletion(ctx context.Context, tx *sqlx.Tx) (*WriteTx, error) {
	var lastTime string
	if err := tx.GetContext(ctx, &lastTime, `SELECT last_event_time FROM write_gate WHERE id=1`); err != nil {
		return nil, err
	}
	write := &WriteTx{
		Tx: tx, Context: ctx, ID: id.New(), Time: max(nowText(), lastTime), domain: true,
		Actor: Actor{ID: "system", Name: "数据库结构升级"},
	}
	for _, change := range []struct {
		entity, action, field, value, selectRows, updateRow string
	}{
		{
			"product_lot", "release_sampling_quantity_lock", "initial_qty_locked", "false",
			`SELECT p.id,p.version FROM product_lots p WHERE p.initial_qty_locked=1 AND NOT EXISTS (
				SELECT 1 FROM operation_groups g JOIN inspection_submissions s ON s.operation_group_id=g.id
				WHERE g.product_lot_id=p.id AND g.inspection_kind='NORMAL') ORDER BY p.id`,
			`UPDATE product_lots SET initial_qty_locked=0,version=version+1 WHERE id=?`,
		},
		{
			"operation_group", "disable_sampling_completion", "reporting_state", `"OPEN"`,
			`SELECT id,version FROM operation_groups WHERE inspection_kind='SAMPLING' AND reporting_state='CLOSED' ORDER BY id`,
			`UPDATE operation_groups SET reporting_state='OPEN',version=version+1 WHERE id=?`,
		},
	} {
		var rows []struct {
			ID      string `db:"id"`
			Version int64  `db:"version"`
		}
		if err := tx.SelectContext(ctx, &rows, change.selectRows); err != nil {
			return nil, err
		}
		for _, row := range rows {
			var snapshot *string
			err := tx.GetContext(ctx, &snapshot, tx.Rebind(`SELECT (SELECT after_json FROM business_events
				WHERE entity=? AND entity_id=? AND after_json IS NOT NULL ORDER BY event_id DESC LIMIT 1)`), change.entity, row.ID)
			if err != nil {
				return nil, err
			}
			if _, err := tx.ExecContext(ctx, tx.Rebind(change.updateRow), row.ID); err != nil {
				return nil, err
			}
			if snapshot == nil {
				continue
			}
			before := json.RawMessage(*snapshot)
			var after map[string]json.RawMessage
			if err := json.Unmarshal(before, &after); err != nil {
				return nil, err
			}
			after[change.field] = json.RawMessage(change.value)
			after["version"] = json.RawMessage(strconv.FormatInt(row.Version+1, 10))
			if err := write.Event(change.action, change.entity, row.ID, before, after, nil); err != nil {
				return nil, err
			}
		}
	}
	return write, nil
}
