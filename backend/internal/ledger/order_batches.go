package ledger

import (
	"encoding/json"

	"github.com/gin-gonic/gin"
	"github.com/myonku/lens-qs-api/internal/pkg/httpx"
	"github.com/myonku/lens-qs-api/internal/pkg/id"
)

type orderBatchInput struct {
	Quantity json.RawMessage `json:"order_batch_qty"`
	Reason   *string         `json:"reason"`
}

func displayOrderBatchNo(number string) string {
	if len(number) == 1 {
		return "0" + number
	}
	return number
}

func (h HTTP) createOrderBatch(c *gin.Context) {
	var in orderBatchInput
	raw, err := body(c, &in)
	if err != nil {
		httpx.Fail(c, err)
		return
	}
	h.write(c, raw, 201, registrationWrite, func(r *Repository) (Mutation, error) {
		lot, err := r.saveOrderBatch(c.Param("id"), "", 0, in)
		return Mutation{Lot: &lot}, err
	}, func(m Mutation) any { return m.Lot })
}

func (h HTTP) updateOrderBatch(c *gin.Context) {
	var in struct {
		orderBatchInput
		ExpectedVersion int64 `json:"expected_version"`
	}
	raw, err := body(c, &in)
	if err != nil {
		httpx.Fail(c, err)
		return
	}
	h.write(c, raw, 200, registrationWrite, func(r *Repository) (Mutation, error) {
		lot, err := r.saveOrderBatch("", c.Param("id"), in.ExpectedVersion, in.orderBatchInput)
		return Mutation{Lot: &lot}, err
	}, func(m Mutation) any { return m.Lot })
}

func (r *Repository) saveOrderBatch(formID, batchID string, expected int64, in orderBatchInput) (ProductLot, error) {
	w := r.w
	var lot ProductLot
	var before any
	create := batchID == ""
	action := "create"
	if create {
		lot = ProductLot{ID: id.New(), RegistrationID: formID, Version: 1, CreatedBy: w.Actor.ID, CreatedAt: w.Time}
	} else {
		var err error
		lot, err = getLot(w.Context, w, batchID)
		if err != nil {
			return lot, err
		}
		if lot.ArchivedAt != nil {
			return lot, archivedConflict("order_batch", lot.ID)
		}
		if err = checkRegistrationEdit(batchID, lot.Version, expected, in.Reason); err != nil {
			return lot, err
		}
		before = lot
		lot.Version++
		action = "update"
	}

	quantity, err := registrationQuantity(in.Quantity, "order_batch_qty")
	if err != nil {
		return lot, err
	}
	form, err := getRegistration(w.Context, w, lot.RegistrationID)
	if err != nil {
		return lot, err
	}
	if form.ArchivedAt != nil {
		return lot, archivedConflict("form_registration", form.ID)
	}
	change := quantity - lot.Quantity
	if change > form.RemainingQty {
		details := gin.H{
			"reason": "order_batch_exceeds_remaining_qty", "path": "order_batch_qty", "form_registration_id": form.ID,
			"order_batch_qty": quantity, "form_total_qty": form.TotalQty, "allocated_qty": form.AllocatedQty,
			"remaining_qty": form.RemainingQty,
		}
		if !create {
			details["order_batch_id"] = lot.ID
		}
		return lot, httpx.Validation("订单批次数量超出表单可分配量", details)
	}
	lot.Quantity, lot.registrationSample = quantity, form.registrationSample
	previousForm := form
	if create {
		lot.OrderBatchNo, err = incrementBatchNo(form.BatchCounter)
		if err != nil {
			return lot, err
		}
		form.BatchCounter = lot.OrderBatchNo
		_, err = w.NamedExecContext(w.Context, `INSERT INTO product_lots
			(id,form_registration_id,order_batch_no,order_batch_qty,version,created_by,created_at)
			VALUES(:id,:form_registration_id,:order_batch_no,:order_batch_qty,:version,:created_by,:created_at)`, lot)
	} else {
		_, err = w.NamedExecContext(w.Context, `UPDATE product_lots SET order_batch_qty=:order_batch_qty,version=:version WHERE id=:id`, lot)
	}
	if err != nil {
		return lot, err
	}
	if !create && change != 0 && lot.RouteVersion != 0 {
		route, err := loadNormalRoute(w.Context, w, lot)
		if err != nil {
			return lot, err
		}
		if len(route.steps) > 0 {
			if err = r.reconcileNormal(route, &route.steps[0], false, false); err != nil {
				return lot, err
			}
		}
	}
	if err = w.Event(action, "order_batch", lot.ID, before, lot, in.Reason); err != nil {
		return lot, err
	}
	if create || change != 0 {
		form.Version++
		form.AllocatedQty += change
		form.deriveAllocation()
		_, err = w.NamedExecContext(w.Context, `UPDATE form_registrations SET order_batch_counter=:order_batch_counter,
			version=:version WHERE id=:id`, form)
		if err != nil {
			return lot, err
		}
		if err = w.Event("allocation_changed", "form_registration", form.ID, previousForm, form, in.Reason); err != nil {
			return lot, err
		}
	}
	return lot, nil
}
