package ledger

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"slices"
	"strings"
	"unicode"

	"github.com/gin-gonic/gin"
	"github.com/myonku/lens-qs-api/internal/middleware"
	"github.com/myonku/lens-qs-api/internal/pkg/httpx"
	"github.com/myonku/lens-qs-api/internal/pkg/id"
	"github.com/myonku/lens-qs-api/internal/store"
)

var personFields = [...]string{"paper_submitter", "paper_inspector", "paper_machine_operator", "paper_handover_by"}

type PersonCandidate struct {
	ID          string `db:"id" json:"id"`
	OperationID string `db:"operation_id" json:"operation_id"`
	Field       string `db:"field" json:"field"`
	Text        string `db:"text" json:"text"`
	Frozen      *bool  `db:"frozen" json:"frozen,omitempty"`
}

const personCandidateColumns = `id,operation_id,field,text,frozen`

type candidateName struct {
	field, text, key string
}

func paperPeople(c Content) [len(personFields)]*string {
	return [...]*string{c.PaperSubmitter, c.PaperInspector, c.PaperMachineOperator, c.PaperHandoverBy}
}

func personCombination(value, path string) (display, key string, err error) {
	for _, ch := range value {
		if ch == 0 || (ch != ' ' && unicode.IsSpace(ch)) {
			return "", "", httpx.Validation("人员姓名之间请使用半角空格", gin.H{"reason": "invalid_person_format", "path": path})
		}
	}
	names := strings.Fields(value)
	display = strings.Join(names, " ")
	if display == "" {
		return "", "", nil
	}
	slices.Sort(names)
	combination := sha256.Sum256([]byte(strings.Join(names, " ")))
	return display, hex.EncodeToString(combination[:]), nil
}

func (r *Repository) rememberPeople(operationID string, base, content Content, prefix string) error {
	previous := paperPeople(base)
	var names []candidateName
	for i, value := range paperPeople(content) {
		if value == nil || sameValue(previous[i], value) {
			continue
		}
		display, key, err := personCombination(*value, prefix+personFields[i])
		if err != nil {
			return err
		}
		if key != "" {
			names = append(names, candidateName{personFields[i], display, key})
		}
	}
	if len(names) == 0 {
		return nil
	}
	_, err := r.insertPersonCandidates(operationID, names)
	return err
}

func candidateOperation(ctx context.Context, q store.Reader, operationID string) error {
	var found string
	err := q.GetContext(ctx, &found, q.Rebind(`SELECT id FROM dict_items WHERE id=? AND category='inspection_operation'`), operationID)
	if err == sql.ErrNoRows {
		return httpx.NotFound("operation")
	}
	return err
}

func (r *Repository) insertPersonCandidates(operationID string, names []candidateName) ([]PersonCandidate, error) {
	w := r.w
	args := make([]any, 0, 5*len(names))
	for _, name := range names {
		args = append(args, id.New(), operationID, name.field, name.key, name.text)
	}
	values := strings.TrimSuffix(strings.Repeat("(?,?,?,?,?),", len(names)), ",")
	var added []PersonCandidate
	err := w.SelectContext(w.Context, &added, w.Rebind(`INSERT INTO person_candidates(id,operation_id,field,combination_key,text) VALUES`+values+
		` ON CONFLICT(operation_id,field,combination_key) DO NOTHING RETURNING `+personCandidateColumns), args...)
	if err != nil {
		return nil, err
	}
	for _, candidate := range added {
		if err = w.Event("create", "person_candidate", candidate.ID, nil, candidate, nil); err != nil {
			return nil, err
		}
	}
	return added, nil
}

func (h HTTP) personCandidates(c *gin.Context) {
	if !query(c) {
		return
	}
	h.read(c, func(ctx context.Context, q store.Reader, _ store.Snapshot) (any, error) {
		operationID := c.Param("operation_id")
		if err := candidateOperation(ctx, q, operationID); err != nil {
			return nil, err
		}
		selectSQL := `SELECT ` + personCandidateColumns + ` FROM person_candidates WHERE operation_id=?`
		admin := middleware.IsAdmin(c)
		if !admin {
			selectSQL += ` AND frozen=0`
		}
		var rows []PersonCandidate
		if err := q.SelectContext(ctx, &rows, q.Rebind(selectSQL+` ORDER BY text,id`), operationID); err != nil {
			return nil, err
		}
		values := make(map[string][]PersonCandidate, len(personFields))
		for _, field := range personFields {
			values[field] = []PersonCandidate{}
		}
		for _, row := range rows {
			if !admin {
				row.Frozen = nil
			}
			values[row.Field] = append(values[row.Field], row)
		}
		return values, nil
	})
}

func (h HTTP) createPersonCandidate(c *gin.Context) {
	var in struct {
		Field string `json:"field"`
		Text  string `json:"text"`
	}
	raw, err := body(c, &in)
	if err != nil {
		httpx.Fail(c, err)
		return
	}
	h.write(c, raw, 201, candidateWrite, func(r *Repository) (Mutation, error) {
		operationID := c.Param("operation_id")
		if err := candidateOperation(r.w.Context, r.w, operationID); err != nil {
			return Mutation{}, err
		}
		if !slices.Contains(personFields[:], in.Field) {
			return Mutation{}, invalid("invalid_person_field", "field")
		}
		display, key, err := personCombination(in.Text, "text")
		if err != nil {
			return Mutation{}, err
		}
		if key == "" {
			return Mutation{}, invalid("person_text_required", "text")
		}
		added, err := r.insertPersonCandidates(operationID, []candidateName{{in.Field, display, key}})
		if err != nil {
			return Mutation{}, err
		}
		if len(added) > 0 {
			return Mutation{Candidate: &added[0]}, nil
		}
		candidate, err := readOne[PersonCandidate](r.w.Context, r.w, `SELECT `+personCandidateColumns+` FROM person_candidates
			WHERE operation_id=? AND field=? AND combination_key=?`, operationID, in.Field, key)
		return Mutation{Candidate: &candidate}, err
	}, func(m Mutation) any { return m.Candidate })
}

func (h HTTP) updatePersonCandidate(c *gin.Context) {
	var in struct {
		Frozen *bool `json:"frozen"`
	}
	raw, err := body(c, &in)
	if err != nil {
		httpx.Fail(c, err)
		return
	}
	h.write(c, raw, 200, candidateWrite, func(r *Repository) (Mutation, error) {
		if in.Frozen == nil {
			return Mutation{}, httpx.BadRequest("frozen 必填")
		}
		w := r.w
		before, err := readOne[PersonCandidate](w.Context, w, `SELECT `+personCandidateColumns+` FROM person_candidates WHERE id=? AND operation_id=?`,
			c.Param("candidate_id"), c.Param("operation_id"))
		if err != nil {
			return Mutation{}, err
		}
		if *before.Frozen == *in.Frozen {
			return Mutation{Candidate: &before}, nil
		}
		if _, err = w.ExecContext(w.Context, w.Rebind(`UPDATE person_candidates SET frozen=? WHERE id=?`), store.BoolInt(*in.Frozen), before.ID); err != nil {
			return Mutation{}, err
		}
		after, action := before, "restore"
		after.Frozen = in.Frozen
		if *after.Frozen {
			action = "freeze"
		}
		return Mutation{Candidate: &after}, w.Event(action, "person_candidate", after.ID, before, after, nil)
	}, func(m Mutation) any { return m.Candidate })
}

func (h HTTP) deletePersonCandidate(c *gin.Context) {
	if c.Request.ContentLength != 0 {
		httpx.Fail(c, httpx.BadRequest("删除候选不接受请求正文"))
		return
	}
	h.write(c, nil, 200, candidateWrite, func(r *Repository) (Mutation, error) {
		w := r.w
		candidate, err := readOne[PersonCandidate](w.Context, w, `DELETE FROM person_candidates WHERE id=? AND operation_id=? RETURNING `+personCandidateColumns,
			c.Param("candidate_id"), c.Param("operation_id"))
		if err != nil {
			return Mutation{}, err
		}
		return Mutation{Candidate: &candidate}, w.Event("delete", "person_candidate", candidate.ID, candidate, nil, nil)
	}, func(m Mutation) any { return m.Candidate })
}
