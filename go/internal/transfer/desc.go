package transfer

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"

	"importlocalize/internal/locale"
	"importlocalize/internal/pytext"
	"importlocalize/internal/sheets"
)

// The sync script of the spreadsheet reports a row whose Desc is exactly one of these.
const (
	WrongMapping = "Wrong mapping"
	TextLength   = "Text length"
)

// Finding is a key of one language that needs attention.
type Finding struct{ Key, Locale string }

// SendDesc writes label into the Desc of each finding on the upload_ tab of its language.
// Any other cell stays as it is, and so does a Desc that somebody else filled in.
func SendDesc(ctx context.Context, client *sheets.Client, link, label string, findings []Finding, progress locale.Progress, log sheets.Logger) (string, error) {
	keys := map[string]map[string]bool{}
	plan := &FixPlan{Upload: true, link: link, places: map[string]*place{}}
	for _, f := range findings {
		code, err := locale.NormalizeCode(f.Locale)
		if err != nil {
			return "", err
		}
		if keys[code] == nil {
			keys[code], plan.places[code] = map[string]bool{}, nil
		}
		keys[code][f.Key] = true
	}
	if len(keys) == 0 {
		return "", errors.New("Chưa chọn phát hiện nào để gửi.")
	}
	progress.Report(5, "Đang đọc các tab upload…")
	if err := plan.readTabs(ctx, client, log); err != nil {
		return "", err
	}
	var patches []*sheets.Patch
	var skipped []string
	written, same, kept, missing := 0, 0, 0, 0
	for _, code := range slices.Sorted(maps.Keys(keys)) {
		at := plan.places[code]
		if at.problem != "" {
			skipped = append(skipped, at.problem)
			continue
		}
		column := locale.DescColumn(at.rows[0])
		if column < 0 {
			skipped = append(skipped, "Tab "+at.name+" không có cột Desc.")
			continue
		}
		patch := &sheets.Patch{Tab: at.tab, Before: at.rows}
		for _, key := range slices.Sorted(maps.Keys(keys[code])) {
			rows := at.byKey[key]
			if len(rows) == 0 {
				missing++
			}
			for _, row := range rows {
				now := ""
				if column < len(at.rows[row]) {
					now = pytext.Strip(at.rows[row][column])
				}
				switch now {
				case label:
					same++
				case "", WrongMapping, TextLength:
					patch.Cells = append(patch.Cells, sheets.CellEdit{Row: row, Column: column, Text: label})
				default:
					kept++
				}
			}
		}
		slices.SortFunc(patch.Cells, func(x, y sheets.CellEdit) int { return x.Row - y.Row })
		if len(patch.Cells) > 0 {
			written += len(patch.Cells)
			patches = append(patches, patch)
		}
	}
	if len(patches) > 0 {
		if err := writePatches(ctx, client, link, patches, progress, log); err != nil {
			return "", err
		}
	}
	message := []string{fmt.Sprintf("Đã ghi %s vào Desc của %d dòng trong %d tab upload của %s.", label, written, len(patches), plan.Title)}
	if written == 0 {
		message[0] = "Không có Desc nào cần ghi trên " + plan.Title + "."
	} else {
		message = append(message, "Chạy DG Dịch → Đồng bộ trên Sheet để cập nhật QA.")
	}
	for _, note := range []struct {
		count int
		text  string
	}{{same, "%d dòng đã có sẵn dấu này."}, {kept, "%d dòng có ghi chú khác trong Desc nên giữ nguyên."}, {missing, "%d key không có trong tab upload."}} {
		if note.count > 0 {
			message = append(message, fmt.Sprintf(note.text, note.count))
		}
	}
	return strings.Join(append(message, skipped...), "\n"), nil
}

func writePatches(ctx context.Context, client *sheets.Client, link string, patches []*sheets.Patch, progress locale.Progress, log sheets.Logger) error {
	progress.Report(10, "Đang kiểm tra lại các tab sắp ghi…")
	book, err := client.Open(ctx, link, log)
	if err != nil {
		return err
	}
	progress.Report(40, fmt.Sprintf("Đang ghi %d tab…", len(patches)))
	if err := client.WritePatches(ctx, book, patches, log); err != nil {
		return err
	}
	progress.Report(100, "Đã ghi xong.")
	return nil
}
