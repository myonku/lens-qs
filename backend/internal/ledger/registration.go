package ledger

import (
	"context"
	"database/sql"
	"encoding/json"
	"strings"

	"github.com/gin-gonic/gin"
	"github.com/myonku/lens-qs-api/data"
	"github.com/myonku/lens-qs-api/internal/pkg/httpx"
	"github.com/myonku/lens-qs-api/internal/pkg/id"
	"github.com/myonku/lens-qs-api/internal/store"
)

type ProductLot struct {
	ID                string  `db:"id" json:"id"`
	SharedFormNo      string  `db:"shared_form_no" json:"shared_form_no"`
	SampleIdentity    string  `db:"sample_identity" json:"sample_identity"`
	SampleIdentityKey string  `db:"sample_identity_key" json:"sample_identity_key"`
	SampleTypeID      *string `db:"sample_type_id" json:"sample_type_id"`
	SampleTypeSeqNo   *string `db:"sample_type_seq_no" json:"sample_type_seq_no"`
	SampleRaw         *string `db:"sample_raw" json:"sample_raw"`
	SampleProject     *string `db:"sample_project" json:"sample_project"`
	SampleModel       *string `db:"sample_model" json:"sample_model"`
	SampleSpec        *string `db:"sample_spec" json:"sample_spec"`
	SampleSize        *string `db:"sample_size" json:"sample_size"`
	SampleSide        *string `db:"sample_side" json:"sample_side"`
	InitialQty        *int64  `db:"initial_qty" json:"initial_qty"`
	InitialQtyLocked  bool    `db:"initial_qty_locked" json:"initial_qty_locked"`
	RouteVersion      int     `db:"normal_route_version" json:"-"`
	Version           int64   `db:"version" json:"version"`
	CreatedBy         string  `db:"created_by" json:"created_by"`
	CreatedAt         string  `db:"created_at" json:"created_at"`
}

const lotColumns = `p.*,t.seq_no AS sample_type_seq_no`
const lotTable = ` FROM product_lots p LEFT JOIN sample_types t ON t.id=p.sample_type_id`

const sampleTypeColumns = `id,seq_no,drawing_no,sample_model,sample_spec,sample_size,sample_side`

func (h HTTP) sampleTypes(c *gin.Context) {
	if !query(c) {
		return
	}
	h.read(c, func(ctx context.Context, q store.Reader, _ store.Snapshot) (any, error) {
		items := []data.SampleType{}
		err := q.SelectContext(ctx, &items, `SELECT `+sampleTypeColumns+` FROM sample_types ORDER BY seq_no`)
		return gin.H{"items": items, "total": len(items)}, err
	})
}

type registrationEcho struct {
	SharedFormNo   httpx.Optional[string] `json:"shared_form_no"`
	SampleTypeID   httpx.Optional[string] `json:"sample_type_id"`
	SampleIdentity httpx.Optional[string] `json:"sample_identity"`
	SampleRaw      httpx.Optional[string] `json:"sample_raw"`
	SampleProject  httpx.Optional[string] `json:"sample_project"`
	SampleModel    httpx.Optional[string] `json:"sample_model"`
	SampleSpec     httpx.Optional[string] `json:"sample_spec"`
	SampleSize     httpx.Optional[string] `json:"sample_size"`
	SampleSide     httpx.Optional[string] `json:"sample_side"`
}

func sameValue[T comparable](a, b *T) bool {
	if a == nil || b == nil {
		return a == b
	}
	return *a == *b
}

func (l ProductLot) checkEcho(echo registrationEcho, prefix string) error {
	formNo := echo.SharedFormNo
	if formNo.Value != nil {
		trimmed := strings.TrimSpace(*formNo.Value)
		formNo.Value = &trimmed
	}
	for _, field := range []struct {
		name string
		got  httpx.Optional[string]
		want *string
	}{
		{"shared_form_no", formNo, &l.SharedFormNo},
		{"sample_type_id", echo.SampleTypeID, l.SampleTypeID},
		{"sample_identity", echo.SampleIdentity, &l.SampleIdentity},
		{"sample_raw", echo.SampleRaw, l.SampleRaw},
		{"sample_project", echo.SampleProject, l.SampleProject},
		{"sample_model", echo.SampleModel, l.SampleModel},
		{"sample_spec", echo.SampleSpec, l.SampleSpec},
		{"sample_size", echo.SampleSize, l.SampleSize},
		{"sample_side", echo.SampleSide, l.SampleSide},
	} {
		if field.got.Set && !sameValue(field.got.Value, field.want) {
			return httpx.Validation("表单号或样品资料与登记不一致", gin.H{
				"reason": "form_registration_mismatch", "path": prefix + field.name, "product_lot_id": l.ID,
			})
		}
	}
	return nil
}

func (l ProductLot) applyTo(content *Content) {
	if l.SampleTypeID == nil {
		return
	}
	content.SharedFormNo = &l.SharedFormNo
	content.SampleTypeID = l.SampleTypeID
	content.SampleIdentity = &l.SampleIdentity
	content.SampleRaw = l.SampleRaw
	content.SampleProject = l.SampleProject
	content.SampleModel = l.SampleModel
	content.SampleSpec = l.SampleSpec
	content.SampleSize = l.SampleSize
	content.SampleSide = l.SampleSide
}

type registrationInput struct {
	registrationEcho
	InitialQty json.RawMessage `json:"initial_qty"`
	Reason     *string         `json:"reason"`
}

func (h HTTP) createRegistration(c *gin.Context) {
	var in registrationInput
	raw, err := body(c, &in)
	if err != nil {
		httpx.Fail(c, err)
		return
	}
	h.write(c, raw, 201, registrationWrite, func(r *Repository) (Mutation, error) {
		lot, err := r.saveRegistration("", 0, in)
		return Mutation{Lot: &lot}, err
	}, func(m Mutation) any { return m.Lot })
}

func (h HTTP) updateRegistration(c *gin.Context) {
	var in struct {
		registrationInput
		ExpectedVersion int64 `json:"expected_version"`
	}
	raw, err := body(c, &in)
	if err != nil {
		httpx.Fail(c, err)
		return
	}
	h.write(c, raw, 200, registrationWrite, func(r *Repository) (Mutation, error) {
		lot, err := r.saveRegistration(c.Param("id"), in.ExpectedVersion, in.registrationInput)
		return Mutation{Lot: &lot}, err
	}, func(m Mutation) any { return m.Lot })
}

func getLot(ctx context.Context, q store.Reader, id string) (ProductLot, error) {
	return readOne[ProductLot](ctx, q, `SELECT `+lotColumns+lotTable+` WHERE p.id=?`, id)
}

func registeredLot(ctx context.Context, q store.Reader, id, path string) (ProductLot, error) {
	lot, err := getLot(ctx, q, id)
	if err == nil && (lot.SampleTypeID == nil || lot.InitialQty == nil) {
		err = invalid("form_registration_required", path)
	}
	return lot, err
}

func (r *Repository) saveRegistration(lotID string, expected int64, in registrationInput) (ProductLot, error) {
	w := r.w
	var lot, before ProductLot
	create := lotID == ""
	if create {
		lot = ProductLot{ID: id.New(), Version: 1, CreatedBy: w.Actor.ID, CreatedAt: w.Time}
	} else {
		if err := checkExpectedVersion(expected); err != nil {
			return lot, err
		}
		var err error
		lot, err = registeredLot(w.Context, w, lotID, "product_lot_id")
		if err != nil {
			return lot, err
		}
		if expected != lot.Version {
			return lot, versionConflict(lot.ID, lot.Version)
		}
		if blank(in.Reason) {
			return lot, invalid("reason_required", "reason")
		}
		before = lot
		lot.Version++
	}
	if in.SharedFormNo.Set {
		if blank(in.SharedFormNo.Value) {
			return lot, invalid("form_no_required", "shared_form_no")
		}
		lot.SharedFormNo = strings.TrimSpace(*in.SharedFormNo.Value)
	}
	if lot.SharedFormNo == "" {
		return lot, invalid("form_no_required", "shared_form_no")
	}
	if in.SampleTypeID.Set {
		lot.SampleTypeID = in.SampleTypeID.Value
	}
	if blank(lot.SampleTypeID) {
		return lot, invalid("invalid_sample_type", "sample_type_id")
	}
	var sample data.SampleType
	err := w.GetContext(w.Context, &sample, w.Rebind(`SELECT `+sampleTypeColumns+` FROM sample_types WHERE id=?`), *lot.SampleTypeID)
	if err == sql.ErrNoRows {
		return lot, invalid("invalid_sample_type", "sample_type_id")
	}
	if err != nil {
		return lot, err
	}
	lot.SampleTypeSeqNo = &sample.SeqNo
	lot.SampleIdentity, lot.SampleIdentityKey = sample.DrawingNo, sample.DrawingNo
	lot.SampleModel, lot.SampleSpec, lot.SampleSize, lot.SampleSide = sample.Model, sample.Spec, sample.Size, sample.Side
	if in.SampleRaw.Set {
		lot.SampleRaw = in.SampleRaw.Value
	}
	if in.SampleProject.Set {
		lot.SampleProject = in.SampleProject.Value
	}
	if err = lot.checkEcho(in.registrationEcho, ""); err != nil {
		return lot, err
	}
	if len(in.InitialQty) != 0 {
		var qty *int64
		if err = json.Unmarshal(in.InitialQty, &qty); err != nil || qty == nil {
			return lot, invalid("invalid_initial_qty", "initial_qty")
		}
		if err = validQuantity(qty, "initial_qty"); err != nil {
			return lot, err
		}
		if lot.InitialQtyLocked && !sameValue(qty, lot.InitialQty) {
			return lot, httpx.Conflict("初始数量已锁定", gin.H{
				"reason": "initial_qty_locked", "product_lot_id": lot.ID, "initial_qty": lot.InitialQty,
			})
		}
		lot.InitialQty = qty
	}
	if lot.InitialQty == nil {
		return lot, invalid("initial_qty_required", "initial_qty")
	}
	var existing string
	err = w.GetContext(w.Context, &existing, w.Rebind(`SELECT id FROM product_lots WHERE shared_form_no=? AND id<>?`), lot.SharedFormNo, lot.ID)
	if err == nil {
		return lot, httpx.Conflict("表单号已登记，请核对", gin.H{
			"reason": "product_lot_exists", "product_lot_id": existing, "shared_form_no": lot.SharedFormNo,
		})
	}
	if err != sql.ErrNoRows {
		return lot, err
	}
	if create {
		_, err = w.NamedExecContext(w.Context, `INSERT INTO product_lots(id,shared_form_no,sample_identity,sample_identity_key,
			sample_type_id,sample_raw,sample_project,sample_model,sample_spec,sample_size,sample_side,initial_qty,version,created_by,created_at)
			VALUES(:id,:shared_form_no,:sample_identity,:sample_identity_key,:sample_type_id,:sample_raw,:sample_project,:sample_model,
			:sample_spec,:sample_size,:sample_side,:initial_qty,:version,:created_by,:created_at)`, lot)
		if err != nil {
			return lot, err
		}
		return lot, w.Event("create", "product_lot", lot.ID, nil, lot, in.Reason)
	}
	_, err = w.NamedExecContext(w.Context, `UPDATE product_lots SET shared_form_no=:shared_form_no,sample_identity=:sample_identity,
		sample_identity_key=:sample_identity_key,sample_type_id=:sample_type_id,sample_raw=:sample_raw,sample_project=:sample_project,
		sample_model=:sample_model,sample_spec=:sample_spec,sample_size=:sample_size,sample_side=:sample_side,initial_qty=:initial_qty,
		version=:version WHERE id=:id`, lot)
	if err != nil {
		return lot, err
	}
	return lot, w.Event("update", "product_lot", lot.ID, before, lot, in.Reason)
}

func (r *Repository) lockInitialQuantity(lot *ProductLot) error {
	if lot.InitialQtyLocked {
		return nil
	}
	w := r.w
	if _, err := w.ExecContext(w.Context, w.Rebind(`UPDATE product_lots SET initial_qty_locked=1 WHERE id=?`), lot.ID); err != nil {
		return err
	}
	before := *lot
	lot.InitialQtyLocked = true
	return w.Event("lock_initial_qty", "product_lot", lot.ID, before, lot, nil)
}
