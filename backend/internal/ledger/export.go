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
	FormNo         string  `db:"form_no"`
	SampleIdentity string  `db:"sample_identity"`
	BatchNo        *string `db:"batch_no"`
	ContentJSON    string  `db:"content_json"`
}

func (h HTTP) exportSubmissions(c *gin.Context) {
	if !query(c, append(FilterNames(false), "page", "page_size")...) {
		return
	}
	f, err := ParseFilter(c.Request.URL.Query(), false)
	if err != nil {
		httpx.Fail(c, err)
		return
	}
	var records []exportRecord
	ctx := c.Request.Context()
	_, err = store.ReadView(ctx, h.DB, func(q store.Reader, _ store.Snapshot) error {
		where, args := f.where(false)
		args = append(args, f.Size, (f.Page-1)*f.Size)
		return q.SelectContext(ctx, &records, q.Rebind(`SELECT COALESCE(g.operation_id,'') operation_id,
			COALESCE(g.operation_label,'未归组') operation_label, COALESCE(p.shared_form_no,'') form_no,
			COALESCE(p.sample_identity,'') sample_identity, s.batch_no, r.content_json`+joined+where+
			submissionPageOrder), args...)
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
	identityHeaders := []string{"表单号", "完整样品型号", "样品原文", "项目", "型号", "规格", "大小", "左右", "检验批次"}
	headers := append(identityHeaders, "检验总数", "合格品", "不合格品")
	for _, defect := range formfields.DefectGroups {
		headers = append(headers, defect.Label)
	}
	firstCountCol := len(identityHeaders) + 1
	headerStyle, err := book.NewStyle(&excelize.Style{
		Font: &excelize.Font{Color: "173619", Bold: true},
		Fill: excelize.Fill{Type: "pattern", Color: []string{"75BD42"}, Pattern: 1},
	})
	if err != nil {
		return err
	}
	countStyle, err := book.NewStyle(&excelize.Style{
		Fill: excelize.Fill{Type: "pattern", Color: []string{"C9E4B4"}, Pattern: 1},
	})
	if err != nil {
		return err
	}
	groups := map[string][]exportRecord{}
	var order []string
	for _, record := range records {
		if _, ok := groups[record.OperationID]; !ok {
			order = append(order, record.OperationID)
		}
		groups[record.OperationID] = append(groups[record.OperationID], record)
	}
	used := map[string]bool{}
	for i, id := range order {
		group := groups[id]
		sheet := exportSheetName(group[0].OperationLabel, used)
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
			if err := book.SetColWidth(sheet, name, name, float64(width)); err != nil {
				return err
			}
		}
		row := 1
		writeBlock := func(identity []any, contents []Content) error {
			counts, err := AggregateCounts(contents)
			if err != nil {
				return err
			}
			defects, err := exportDefectCounts(contents)
			if err != nil {
				return err
			}
			values := append(identity, cellCount(counts.Total), cellCount(counts.Qualified), cellCount(counts.Defect))
			values = append(values, defects...)
			if err = book.SetSheetRow(sheet, fmt.Sprintf("A%d", row), &headers); err != nil {
				return err
			}
			if err = book.SetSheetRow(sheet, fmt.Sprintf("A%d", row+1), &values); err != nil {
				return err
			}
			for offset, style := range []int{headerStyle, countStyle} {
				start, err := excelize.CoordinatesToCellName(firstCountCol, row+offset)
				if err != nil {
					return err
				}
				end, err := excelize.CoordinatesToCellName(len(headers), row+offset)
				if err != nil {
					return err
				}
				if err := book.SetCellStyle(sheet, start, end, style); err != nil {
					return err
				}
			}
			row += 2
			return nil
		}
		contents := make([]Content, len(group))
		for j, record := range group {
			rev, err := (revisionRow{Content: record.ContentJSON}).revision()
			if err != nil {
				return err
			}
			contents[j] = rev.Content
		}
		identity := make([]any, len(identityHeaders))
		identity[0] = "总计"
		if err := writeBlock(identity, contents); err != nil {
			return err
		}
		for j, record := range group {
			c := contents[j]
			if err := writeBlock([]any{record.FormNo, record.SampleIdentity, cellText(c.SampleRaw), cellText(c.SampleProject),
				cellText(c.SampleModel), cellText(c.SampleSpec), cellText(c.SampleSize), cellText(c.SampleSide), cellText(record.BatchNo)}, contents[j:j+1]); err != nil {
				return err
			}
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

func cellCount(n CountUnit) any {
	if n.Value == nil {
		return nil
	}
	return *n.Value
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
