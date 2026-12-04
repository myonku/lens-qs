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

type registrationSample struct {
	SharedFormNo    string  `db:"shared_form_no" json:"shared_form_no"`
	SampleTypeID    *string `db:"sample_type_id" json:"sample_type_id"`
	SampleTypeSeqNo *string `db:"sample_type_seq_no" json:"sample_type_seq_no"`
	SampleIdentity  string  `db:"sample_identity" json:"sample_identity"`
	SampleRaw       *string `db:"sample_raw" json:"sample_raw"`
	SampleProject   *string `db:"sample_project" json:"sample_project"`
	SampleModel     *string `db:"sample_model" json:"sample_model"`
	SampleSpec      *string `db:"sample_spec" json:"sample_spec"`
	SampleSize      *string `db:"sample_size" json:"sample_size"`
	SampleSide      *string `db:"sample_side" json:"sample_side"`
}

type FormRegistration struct {
	registrationSample
	ID               string  `db:"id" json:"form_registration_id"`
	TotalQty         int64   `db:"form_total_qty" json:"form_total_qty"`
	AllocatedQty     int64   `db:"allocated_qty" json:"allocated_qty"`
	RemainingQty     int64   `db:"-" json:"remaining_qty"`
	AllocationStatus string  `db:"-" json:"allocation_status"`
	BatchCounter     string  `db:"order_batch_counter" json:"-"`
	Version          int64   `db:"version" json:"version"`
	ArchivedAt       *string `db:"archived_at" json:"archived_at"`
	CreatedBy        string  `db:"created_by" json:"created_by"`
	CreatedAt        string  `db:"created_at" json:"created_at"`

	InspectionStatus *formInspectionStatus `db:"-" json:"inspection_status,omitempty"`
}

type ProductLot struct {
	registrationSample
	ID             string  `db:"id" json:"order_batch_id"`
	RegistrationID string  `db:"form_registration_id" json:"form_registration_id"`
	OrderBatchNo   string  `db:"order_batch_no" json:"order_batch_no"`
	Quantity       int64   `db:"order_batch_qty" json:"order_batch_qty"`
	RouteVersion   int     `db:"normal_route_version" json:"-"`
	Version        int64   `db:"version" json:"version"`
	ArchivedAt     *string `db:"archived_at" json:"archived_at"`
	CreatedBy      string  `db:"created_by" json:"created_by"`
	CreatedAt      string  `db:"created_at" json:"created_at"`

	InspectionStatus *batchInspectionStatus `db:"-" json:"inspection_status,omitempty"`
}

const sampleTypeJoin = ` JOIN sample_types t ON t.id=f.sample_type_id`
const registrationSampleColumns = `f.shared_form_no,f.sample_type_id,t.seq_no AS sample_type_seq_no,
	t.drawing_no AS sample_identity,f.sample_raw,f.sample_project,t.sample_model,t.sample_spec,t.sample_size,t.sample_side`
const registrationTable = ` FROM form_registrations f` + sampleTypeJoin
const registrationColumns = `f.id,f.form_total_qty,f.order_batch_counter,f.version,f.archived_at,f.created_by,f.created_at,
	CAST(COALESCE((SELECT SUM(p.order_batch_qty) FROM product_lots p WHERE p.form_registration_id=f.id),0) AS BIGINT) AS allocated_qty,
	` + registrationSampleColumns
const lotColumns = `p.*,` + registrationSampleColumns
const lotTable = ` FROM product_lots p JOIN form_registrations f ON f.id=p.form_registration_id` + sampleTypeJoin
const sampleTypeColumns = `id,seq_no,drawing_no,sample_model,sample_spec,sample_size,sample_side`

func (f *FormRegistration) deriveAllocation() {
	f.RemainingQty = f.TotalQty - f.AllocatedQty
	f.AllocationStatus = "OPEN"
	if f.RemainingQty == 0 {
		f.AllocationStatus = "CLOSED"
	}
}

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

func (s registrationSample) checkEcho(echo registrationEcho, prefix, registrationID string) error {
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
		{"shared_form_no", formNo, &s.SharedFormNo},
		{"sample_type_id", echo.SampleTypeID, s.SampleTypeID},
		{"sample_identity", echo.SampleIdentity, &s.SampleIdentity},
		{"sample_raw", echo.SampleRaw, s.SampleRaw},
		{"sample_project", echo.SampleProject, s.SampleProject},
		{"sample_model", echo.SampleModel, s.SampleModel},
		{"sample_spec", echo.SampleSpec, s.SampleSpec},
		{"sample_size", echo.SampleSize, s.SampleSize},
		{"sample_side", echo.SampleSide, s.SampleSide},
	} {
		if field.got.Set && !sameValue(field.got.Value, field.want) {
			return httpx.Validation("表单号或样品资料与登记不一致", gin.H{
				"reason": "form_registration_mismatch", "path": prefix + field.name, "form_registration_id": registrationID,
			})
		}
	}
	return nil
}

func (s registrationSample) applyTo(content *Content) {
	content.SharedFormNo = &s.SharedFormNo
	content.SampleTypeID = s.SampleTypeID
	content.SampleIdentity = &s.SampleIdentity
	content.SampleRaw = s.SampleRaw
	content.SampleProject = s.SampleProject
	content.SampleModel = s.SampleModel
	content.SampleSpec = s.SampleSpec
	content.SampleSize = s.SampleSize
	content.SampleSide = s.SampleSide
}

type registrationInput struct {
	registrationEcho
	TotalQty json.RawMessage `json:"form_total_qty"`
	Reason   *string         `json:"reason"`
}

func (h HTTP) createRegistration(c *gin.Context) {
	var in registrationInput
	raw, err := body(c, &in)
	if err != nil {
		httpx.Fail(c, err)
		return
	}
	h.write(c, raw, 201, registrationWrite, func(r *Repository) (Mutation, error) {
		form, err := r.saveRegistration("", 0, in)
		return Mutation{Registration: &form}, err
	}, func(m Mutation) any { return m.Registration })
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
		form, err := r.saveRegistration(c.Param("id"), in.ExpectedVersion, in.registrationInput)
		return Mutation{Registration: &form}, err
	}, func(m Mutation) any { return m.Registration })
}

func (h HTTP) registration(c *gin.Context) {
	if !query(c, "include_status") {
		return
	}
	withStatus, ok := statusRequested(c)
	if !ok {
		return
	}
	h.read(c, func(ctx context.Context, q store.Reader, _ store.Snapshot) (any, error) {
		form, err := getRegistration(ctx, q, c.Param("id"))
		if err != nil || !withStatus {
			return form, err
		}
		forms := []FormRegistration{form}
		err = attachFormStatuses(ctx, q, forms)
		return forms[0], err
	})
}

func (h HTTP) registrations(c *gin.Context) {
	if !query(c, "page", "page_size", "shared_form_no", "keyword", "include_status", "include_archived") {
		return
	}
	withStatus, ok := statusRequested(c)
	if !ok {
		return
	}
	withArchived, ok := boolQuery(c, "include_archived")
	if !ok {
		return
	}
	page, size, err := httpx.Pagination(c)
	if err != nil {
		httpx.Fail(c, err)
		return
	}
	h.read(c, func(ctx context.Context, q store.Reader, _ store.Snapshot) (any, error) {
		where := " WHERE 1=1"
		if !withArchived {
			where += " AND f.archived_at IS NULL"
		}
		args := []any{}
		for _, name := range []string{"shared_form_no", "keyword"} {
			if value := strings.TrimSpace(c.Query(name)); value != "" {
				where += " AND f.shared_form_no LIKE ? ESCAPE '!'"
				args = append(args, contains(value))
			}
		}
		var total int
		if err := q.GetContext(ctx, &total, q.Rebind(`SELECT COUNT(*) FROM form_registrations f`+where), args...); err != nil {
			return nil, err
		}
		forms := []FormRegistration{}
		args = append(args, size, (page-1)*size)
		if err := q.SelectContext(ctx, &forms, q.Rebind(`SELECT `+registrationColumns+registrationTable+where+
			` ORDER BY f.created_at DESC,f.id DESC LIMIT ? OFFSET ?`), args...); err != nil {
			return nil, err
		}
		for i := range forms {
			forms[i].deriveAllocation()
		}
		if withStatus {
			if err := attachFormStatuses(ctx, q, forms); err != nil {
				return nil, err
			}
		}
		return httpx.NewPage(forms, total, page, size), nil
	})
}

func getRegistration(ctx context.Context, q store.Reader, id string) (FormRegistration, error) {
	form, err := readOne[FormRegistration](ctx, q, `SELECT `+registrationColumns+registrationTable+` WHERE f.id=?`, id)
	form.deriveAllocation()
	return form, err
}

func getLot(ctx context.Context, q store.Reader, id string) (ProductLot, error) {
	return readOne[ProductLot](ctx, q, `SELECT `+lotColumns+lotTable+` WHERE p.id=?`, id)
}

func registrationQuantity(raw json.RawMessage, field string) (int64, error) {
	var qty *int64
	if len(raw) == 0 {
		return 0, invalid(field+"_required", field)
	}
	if err := json.Unmarshal(raw, &qty); err != nil || qty == nil {
		return 0, invalid("invalid_"+field, field)
	}
	return *qty, validQuantity(qty, field)
}

func checkRegistrationEdit(id string, current, expected int64, reason *string) error {
	if err := checkExpectedVersion(expected); err != nil {
		return err
	}
	if expected != current {
		return versionConflict(id, current)
	}
	if blank(reason) {
		return invalid("reason_required", "reason")
	}
	return nil
}

func (r *Repository) saveRegistration(formID string, expected int64, in registrationInput) (FormRegistration, error) {
	w := r.w
	var form FormRegistration
	var before any
	create := formID == ""
	action := "create"
	if create {
		form = FormRegistration{ID: id.New(), Version: 1, CreatedBy: w.Actor.ID, CreatedAt: w.Time}
	} else {
		var err error
		form, err = getRegistration(w.Context, w, formID)
		if err != nil {
			return form, err
		}
		if form.ArchivedAt != nil {
			return form, archivedConflict("form_registration", form.ID)
		}
		if err = checkRegistrationEdit(formID, form.Version, expected, in.Reason); err != nil {
			return form, err
		}
		before = form
		form.Version++
		action = "update"
	}
	if in.SharedFormNo.Set {
		if blank(in.SharedFormNo.Value) {
			return form, invalid("form_no_required", "shared_form_no")
		}
		form.SharedFormNo = strings.TrimSpace(*in.SharedFormNo.Value)
	}
	if form.SharedFormNo == "" {
		return form, invalid("form_no_required", "shared_form_no")
	}
	if in.SampleTypeID.Set {
		form.SampleTypeID = in.SampleTypeID.Value
	}
	if blank(form.SampleTypeID) {
		return form, invalid("invalid_sample_type", "sample_type_id")
	}
	var sample data.SampleType
	err := w.GetContext(w.Context, &sample, w.Rebind(`SELECT `+sampleTypeColumns+` FROM sample_types WHERE id=?`), *form.SampleTypeID)
	if err == sql.ErrNoRows {
		return form, invalid("invalid_sample_type", "sample_type_id")
	}
	if err != nil {
		return form, err
	}
	form.SampleTypeSeqNo, form.SampleIdentity = &sample.SeqNo, sample.DrawingNo
	form.SampleModel, form.SampleSpec, form.SampleSize, form.SampleSide = sample.Model, sample.Spec, sample.Size, sample.Side
	if in.SampleRaw.Set {
		form.SampleRaw = in.SampleRaw.Value
	}
	if in.SampleProject.Set {
		form.SampleProject = in.SampleProject.Value
	}
	if err = form.checkEcho(in.registrationEcho, "", form.ID); err != nil {
		return form, err
	}
	if create || len(in.TotalQty) != 0 {
		form.TotalQty, err = registrationQuantity(in.TotalQty, "form_total_qty")
		if err != nil {
			return form, err
		}
		if form.TotalQty < form.AllocatedQty {
			return form, httpx.Validation("表单总数不能低于已分配量", gin.H{
				"reason": "form_total_below_allocated_qty", "path": "form_total_qty", "form_registration_id": form.ID,
				"form_total_qty": form.TotalQty, "allocated_qty": form.AllocatedQty,
			})
		}
	}
	form.deriveAllocation()
	var existing string
	err = w.GetContext(w.Context, &existing, w.Rebind(`SELECT id FROM form_registrations WHERE shared_form_no=? AND id<>?`), form.SharedFormNo, form.ID)
	if err == nil {
		return form, httpx.Conflict("表单号已登记，请核对", gin.H{
			"reason": "form_registration_exists", "form_registration_id": existing, "shared_form_no": form.SharedFormNo,
		})
	}
	if err != sql.ErrNoRows {
		return form, err
	}
	if create {
		_, err = w.NamedExecContext(w.Context, `INSERT INTO form_registrations
			(id,shared_form_no,sample_type_id,sample_raw,sample_project,form_total_qty,version,created_by,created_at)
			VALUES(:id,:shared_form_no,:sample_type_id,:sample_raw,:sample_project,:form_total_qty,:version,:created_by,:created_at)`, form)
	} else {
		_, err = w.NamedExecContext(w.Context, `UPDATE form_registrations SET shared_form_no=:shared_form_no,
			sample_type_id=:sample_type_id,sample_raw=:sample_raw,sample_project=:sample_project,
			form_total_qty=:form_total_qty,version=:version WHERE id=:id`, form)
	}
	if err != nil {
		return form, err
	}
	return form, w.Event(action, "form_registration", form.ID, before, form, in.Reason)
}
