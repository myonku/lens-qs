package ledger

import (
	"github.com/gin-gonic/gin"
	"github.com/myonku/lens-qs-api/internal/pkg/httpx"
)

type archiveInput struct {
	ExpectedVersion int64   `json:"expected_version"`
	Reason          *string `json:"reason"`
}

func (h HTTP) archiveRegistration(c *gin.Context) {
	var in archiveInput
	raw, err := body(c, &in)
	if err != nil {
		httpx.Fail(c, err)
		return
	}
	h.write(c, raw, 200, registrationWrite, func(r *Repository) (Mutation, error) {
		form, err := r.archiveForm(c.Param("id"), in)
		return Mutation{Registration: &form}, err
	}, func(m Mutation) any { return m.Registration })
}

func (h HTTP) archiveOrderBatch(c *gin.Context) {
	var in archiveInput
	raw, err := body(c, &in)
	if err != nil {
		httpx.Fail(c, err)
		return
	}
	h.write(c, raw, 200, registrationWrite, func(r *Repository) (Mutation, error) {
		lot, err := r.archiveBatch(c.Param("id"), in)
		return Mutation{Lot: &lot}, err
	}, func(m Mutation) any { return m.Lot })
}

func archivedConflict(entity, id string) error {
	return httpx.Conflict("登记已归档", gin.H{"reason": entity + "_archived", entity + "_id": id})
}

// Active submissions require completed normal routes. A form also requires
// closed allocation, consistent with its current normal inspection status.
func (r *Repository) checkArchiveEligibility(id string, byForm, allocationClosed bool) error {
	w := r.w
	column, entity := "p.id", "order_batch"
	if byForm {
		column, entity = "p.form_registration_id", "form_registration"
	}
	var active int
	err := w.GetContext(w.Context, &active, w.Rebind(`SELECT COUNT(*)
		FROM product_lots p JOIN operation_groups g ON g.product_lot_id=p.id
		JOIN inspection_submissions s ON s.operation_group_id=g.id AND s.state='ACTIVE'
		WHERE `+column+`=?`), id)
	if err != nil || active == 0 {
		return err
	}
	if allocationClosed {
		batches, err := loadBatchStatuses(w.Context, w, []string{id}, byForm)
		if err != nil {
			return err
		}
		closed := len(batches) > 0
		for _, batch := range batches {
			closed = closed && batch.NormalState == inspectionClosed
		}
		if closed {
			return nil
		}
	}
	return httpx.Conflict("仍有有效填报且检验未完成，无法归档", gin.H{
		"reason": "registration_not_archivable", entity + "_id": id, "active_submission_count": active,
	})
}

func (r *Repository) archiveForm(id string, in archiveInput) (FormRegistration, error) {
	w := r.w
	form, err := getRegistration(w.Context, w, id)
	if err != nil {
		return form, err
	}
	if form.ArchivedAt != nil {
		return form, archivedConflict("form_registration", id)
	}
	if err = checkRegistrationEdit(id, form.Version, in.ExpectedVersion, in.Reason); err != nil {
		return form, err
	}
	if err = r.checkArchiveEligibility(id, true, form.AllocationStatus == "CLOSED"); err != nil {
		return form, err
	}
	var lots []ProductLot
	if err = w.SelectContext(w.Context, &lots, w.Rebind(`SELECT `+lotColumns+lotTable+
		` WHERE p.form_registration_id=? AND p.archived_at IS NULL ORDER BY p.id`), id); err != nil {
		return form, err
	}
	for _, lot := range lots {
		if _, err = r.recordBatchArchive(lot, in.Reason); err != nil {
			return form, err
		}
	}
	before := form
	form.ArchivedAt, form.Version = &w.Time, form.Version+1
	if _, err = w.ExecContext(w.Context, w.Rebind(`UPDATE form_registrations SET archived_at=?,version=? WHERE id=?`),
		form.ArchivedAt, form.Version, form.ID); err != nil {
		return form, err
	}
	return form, w.Event("archive", "form_registration", form.ID, before, form, in.Reason)
}

func (r *Repository) archiveBatch(id string, in archiveInput) (ProductLot, error) {
	w := r.w
	lot, err := getLot(w.Context, w, id)
	if err != nil {
		return lot, err
	}
	if lot.ArchivedAt != nil {
		return lot, archivedConflict("order_batch", id)
	}
	if err = checkRegistrationEdit(id, lot.Version, in.ExpectedVersion, in.Reason); err != nil {
		return lot, err
	}
	if err = r.checkArchiveEligibility(id, false, true); err != nil {
		return lot, err
	}
	return r.recordBatchArchive(lot, in.Reason)
}

func (r *Repository) recordBatchArchive(lot ProductLot, reason *string) (ProductLot, error) {
	w := r.w
	before := lot
	lot.ArchivedAt, lot.Version = &w.Time, lot.Version+1
	if _, err := w.ExecContext(w.Context, w.Rebind(`UPDATE product_lots SET archived_at=?,version=? WHERE id=?`),
		lot.ArchivedAt, lot.Version, lot.ID); err != nil {
		return lot, err
	}
	return lot, w.Event("archive", "order_batch", lot.ID, before, lot, reason)
}
