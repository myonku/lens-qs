package data

import (
	_ "embed"
	"encoding/csv"
	"fmt"
	"strings"
)

//go:embed reference_drawings.csv
var referenceDrawings string

type SampleType struct {
	ID        string  `db:"id" json:"sample_type_id"`
	SeqNo     string  `db:"seq_no" json:"seq_no"`
	DrawingNo string  `db:"drawing_no" json:"drawing_no"`
	Model     *string `db:"sample_model" json:"sample_model"`
	Spec      *string `db:"sample_spec" json:"sample_spec"`
	Size      *string `db:"sample_size" json:"sample_size"`
	Side      *string `db:"sample_side" json:"sample_side"`
}

func ReferenceSampleTypes() ([]SampleType, error) {
	csvText := strings.TrimPrefix(referenceDrawings, "\uFEFF")
	rows, err := csv.NewReader(strings.NewReader(csvText)).ReadAll()
	if err != nil {
		return nil, err
	}
	if len(rows) < 2 || len(rows[0]) != 2 || rows[0][0] != "序号" || rows[0][1] != "对应图纸" {
		return nil, fmt.Errorf("invalid reference drawings header or empty catalog")
	}
	types := make([]SampleType, 0, len(rows)-1)
	for _, row := range rows[1:] {
		seq, drawing := strings.TrimSpace(row[0]), row[1]
		if seq == "" || strings.TrimSpace(drawing) == "" {
			return nil, fmt.Errorf("reference drawings require a sequence and drawing text")
		}
		sample := SampleType{ID: "sample-type-" + seq, SeqNo: seq, DrawingNo: drawing}
		parts := strings.Split(drawing, "-")
		if len(parts) >= 4 {
			sample.Spec = recognized(strings.TrimSpace(parts[0]), "S1", "S2")
			sample.Size = recognized(strings.TrimSpace(parts[1]), "MD", "SM", "LG")
			sample.Side = recognized(strings.TrimSpace(parts[2]), "L", "R")
			model := strings.Fields(parts[3])
			if len(model) > 0 {
				sample.Model = recognized(model[0], "VID1", "VID2", "SINGLET")
				if sample.Model != nil && len(model) > 1 && strings.EqualFold(model[1], "Rx") {
					name := model[0] + " " + model[1]
					sample.Model = &name
				}
			}
		}
		types = append(types, sample)
	}
	return types, nil
}

func recognized(value string, allowed ...string) *string {
	for _, candidate := range allowed {
		if value == candidate {
			return &value
		}
	}
	return nil
}
