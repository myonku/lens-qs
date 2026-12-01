package ledger

import (
	"fmt"
	"strings"
	"unicode/utf16"
	"unicode/utf8"

	"github.com/gin-gonic/gin"
	"github.com/myonku/lens-qs-api/internal/formfields"
	"github.com/myonku/lens-qs-api/internal/pkg/httpx"
	"github.com/myonku/lens-qs-api/internal/store"
	"github.com/xuri/excelize/v2"
)

type exportRecord struct {
	OperationID    string  `db:"operation_id"`
	OperationLabel string  `db:"operation_label"`
	Kind           string  `db:"inspection_kind"`
	FormNo         string  `db:"form_no"`
	SampleIdentity string  `db:"sample_identity"`
	OrderBatchNo   *string `db:"order_batch_no"`
	BatchNo        *string `db:"batch_no"`
	BatchNoSource  string  `db:"batch_no_source"`
	ContentJSON    string  `db:"content_json"`
}

func (h HTTP) exportSubmissions(c *gin.Context) {
	if !query(c, append(FilterNames(false), "page", "page_size", "all", "-all")...) {
		return
	}
	values := c.Request.URL.Query()
	if values.Has("all") && values.Has("-all") {
		httpx.Fail(c, httpx.BadRequest("重复指定全量导出参数"))
		return
	}
	all := false
	for _, key := range []string{"all", "-all"} {
		if !values.Has(key) {
			continue
		}
		switch values.Get(key) {
		case "", "true":
			all = true
		case "false":
		default:
			httpx.Fail(c, httpx.BadRequest("布尔参数只能 true/false", map[string]string{"parameter": key}))
			return
		}
	}
	if all {
		values.Del("page")
		values.Del("page_size")
	}
	f, err := ParseFilter(values, false)
	if err != nil {
		httpx.Fail(c, err)
		return
	}
	var records []exportRecord
	ctx := c.Request.Context()
	_, err = store.ReadView(ctx, h.DB, func(q store.Reader, _ store.Snapshot) error {
		where, args := f.where(false)
		order := submissionOrder
		if !all {
			order = submissionPageOrder
			args = append(args, f.Size, (f.Page-1)*f.Size)
		}
		return q.SelectContext(ctx, &records, q.Rebind(`SELECT COALESCE(g.operation_id,'') operation_id,
			COALESCE(g.operation_label,'未归组') operation_label, s.inspection_kind, COALESCE(f.shared_form_no,'') form_no,
			COALESCE(t.drawing_no,'') sample_identity, p.order_batch_no, s.batch_no, s.batch_no_source, r.content_json`+joined+where+order), args...)
	})
	if err != nil {
		httpx.Fail(c, store.StorageError(err))
		return
	}
	book, err := submissionWorkbook(records)
	if err != nil {
		httpx.Fail(c, err)
		return
	}
	defer book.Close()
	data, err := book.WriteToBuffer()
	if err != nil {
		httpx.Fail(c, err)
		return
	}
	c.Header("Content-Disposition", `attachment; filename="submissions.xlsx"`)
	c.Data(200, "application/vnd.openxmlformats-officedocument.spreadsheetml.sheet", data.Bytes())
}

func submissionWorkbook(records []exportRecord) (*excelize.File, error) {
	book := excelize.NewFile()
	if err := fillSubmissionWorkbook(book, records); err != nil {
		book.Close()
		return nil, err
	}
	return book, nil
}

func fillSubmissionWorkbook(book *excelize.File, records []exportRecord) error {
	if len(records) == 0 {
		return book.SetSheetName("Sheet1", "无匹配数据")
	}
	headers := []string{"表单号", "样品型号", "订单批次号", "检验批次", "检验时间", "检验总数", "合格品", "不合格品"}
	for _, defect := range formfields.DefectGroups {
		headers = append(headers, defect.Label)
	}
	headers = append(headers, "批次号来源", "备注")
	lastCol, err := excelize.ColumnNumberToName(len(headers))
	if err != nil {
		return err
	}
	alignment := &excelize.Alignment{Horizontal: "center", Vertical: "center"}
	headerStyle, err := book.NewStyle(&excelize.Style{
		Alignment: alignment,
		Font:      &excelize.Font{Color: "173619", Bold: true},
		Fill:      excelize.Fill{Type: "pattern", Color: []string{"75BD42"}, Pattern: 1},
	})
	if err != nil {
		return err
	}
	dataStyle, err := book.NewStyle(&excelize.Style{
		Alignment: alignment,
		Fill:      excelize.Fill{Type: "pattern", Color: []string{"C9E4B4"}, Pattern: 1},
	})
	if err != nil {
		return err
	}
	type sheetKey struct{ operationID, kind string }
	groups := map[sheetKey][]exportRecord{}
	sheetsPerOperation := map[string]int{}
	var order []sheetKey
	for _, record := range records {
		key := sheetKey{record.OperationID, record.Kind}
		if _, ok := groups[key]; !ok {
			order = append(order, key)
			sheetsPerOperation[key.operationID]++
		}
		groups[key] = append(groups[key], record)
	}
	used := map[string]bool{}
	for i, key := range order {
		group := groups[key]
		label := group[0].OperationLabel
		if sheetsPerOperation[key.operationID] > 1 {
			if key.kind == "NORMAL" {
				label += " 正常"
			} else {
				label += " 抽检"
			}
		}
		sheet := exportSheetName(label, used)
		var err error
		if i == 0 {
			err = book.SetSheetName("Sheet1", sheet)
		} else {
			_, err = book.NewSheet(sheet)
		}
		if err != nil {
			return err
		}
		for col, header := range headers {
			name, err := excelize.ColumnNumberToName(col + 1)
			if err != nil {
				return err
			}
			width := max(12, 2*utf8.RuneCountInString(header)+3)
			switch name {
			case "B":
				width = max(width, 26)
			case "E":
				width = max(width, 24)
			case lastCol:
				width = max(width, 36)
			}
			if err := book.SetColWidth(sheet, name, name, float64(width)); err != nil {
				return err
			}
		}
		for _, row := range []int{1, 4} {
			start := fmt.Sprintf("A%d", row)
			if err := book.SetSheetRow(sheet, start, &headers); err != nil {
				return err
			}
			if err := book.SetCellStyle(sheet, start, fmt.Sprintf("%s%d", lastCol, row), headerStyle); err != nil {
				return err
			}
		}
		writeDataRow := func(row int, identity []any, contents []Content, source, remark string) error {
			counts, err := AggregateCounts(contents)
			if err != nil {
				return err
			}
			defects, err := exportDefectCounts(contents)
			if err != nil {
				return err
			}
			values := append(identity, cellQuantity(counts.Total.Value), cellQuantity(counts.Qualified.Value), cellQuantity(counts.Defect.Value))
			values = append(values, defects...)
			values = append(values, source, remark)
			return book.SetSheetRow(sheet, fmt.Sprintf("A%d", row), &values)
		}
		contents := make([]Content, len(group))
		for j, record := range group {
			rev, err := (revisionRow{Content: record.ContentJSON}).revision()
			if err != nil {
				return err
			}
			contents[j] = rev.Content
		}
		if err := writeDataRow(2, []any{"总计", "-", "-", "-", "-"}, contents, "", ""); err != nil {
			return err
		}
		for j, record := range group {
			content := contents[j]
			model := record.SampleIdentity
			if model == "" {
				model = cellText(content.SampleRaw)
			}
			inspected := content.InspectedAt
			if inspected == nil {
				inspected = content.InspectedDate
			}
			identity := []any{record.FormNo, model, cellText(record.OrderBatchNo), cellText(record.BatchNo), cellText(inspected)}
			source := "历史"
			if record.BatchNoSource == "AUTO" {
				source = "自动"
			}
			if err := writeDataRow(5+j, identity, contents[j:j+1], source, cellText(content.Remark)); err != nil {
				return err
			}
		}
		if err := book.SetCellStyle(sheet, "A2", lastCol+"2", dataStyle); err != nil {
			return err
		}
		if err := book.SetCellStyle(sheet, "A5", fmt.Sprintf("%s%d", lastCol, 4+len(group)), dataStyle); err != nil {
			return err
		}
	}
	return nil
}

// exportDefectCounts sums recorded values across all three surfaces.
// A category without any recorded value is left blank, including for old revisions.
func exportDefectCounts(contents []Content) ([]any, error) {
	values := make([]any, len(formfields.DefectGroups))
	for i, defect := range formfields.DefectGroups {
		var sum int64
		recorded := false
		for _, content := range contents {
			for _, line := range content.Lines {
				cell := line.Defects[defect.Code]
				for _, count := range []*int64{cell.Concave, cell.Convex, cell.Both} {
					if count == nil {
						continue
					}
					var err error
					sum, err = Add(sum, *count)
					if err != nil {
						return nil, err
					}
					recorded = true
				}
			}
		}
		if recorded {
			values[i] = sum
		}
	}
	return values, nil
}

func cellText(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}

func cellQuantity(n *int64) any {
	if n == nil {
		return nil
	}
	return *n
}

func exportSheetName(label string, used map[string]bool) string {
	label = strings.Map(func(r rune) rune {
		if r < 32 || strings.ContainsRune(`[]:*?/\`, r) {
			return '_'
		}
		return r
	}, label)
	label = strings.Trim(strings.TrimSpace(label), "'")
	if label == "" || strings.EqualFold(label, "History") {
		label = "工序"
	}
	for i := 1; ; i++ {
		suffix := ""
		if i > 1 {
			suffix = fmt.Sprintf(" (%d)", i)
		}
		base := label
		for len(utf16.Encode([]rune(base)))+len(suffix) > 31 {
			runes := []rune(base)
			base = string(runes[:len(runes)-1])
		}
		name := strings.TrimRight(base, "'") + suffix
		key := strings.ToLower(name)
		if !used[key] {
			used[key] = true
			return name
		}
	}
}
