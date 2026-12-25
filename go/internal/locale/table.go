package locale

import (
	"errors"
	"fmt"
	"strings"
	"unicode/utf8"

	"importlocalize/internal/pytext"
)

// Table is the exact content written to one Google Sheets tab.
type Table struct {
	Header []string
	Rows   [][]string
}

func (t *Table) All() [][]string { return append([][]string{t.Header}, t.Rows...) }

func CheckTabTitle(name string) (string, error) {
	name = pytext.Strip(name)
	switch {
	case name == "":
		return "", errors.New("Tên tab không được để trống.")
	case utf8.RuneCountInString(name) > 100:
		return "", errors.New("Tên tab dài quá 100 ký tự.")
	case strings.ContainsAny(name, `:\/?*[]`):
		return "", fmt.Errorf(`Tên tab '%s' chứa ký tự không hợp lệ: : \ / ? * [ ]`, name)
	case strings.IndexFunc(name, func(r rune) bool { return r < 32 }) >= 0:
		return "", fmt.Errorf("Tên tab '%s' chứa ký tự điều khiển không hợp lệ.", name)
	}
	return name, nil
}

// NewTable trims cells, drops blank rows and, for upload_en, keeps the first row of each key.
func NewTable(tab string, rows [][]string, source string) (*Table, error) {
	var kept [][]string
	for _, row := range rows {
		clean, blank := make([]string, len(row)), true
		for i, value := range row {
			clean[i] = pytext.Strip(value)
			blank = blank && clean[i] == ""
		}
		if !blank {
			kept = append(kept, clean)
		}
	}
	if len(kept) == 0 {
		return nil, fmt.Errorf("%s: không có dữ liệu để ghi.", source)
	}
	header, seen := kept[0], map[string]int{}
	for i, name := range header {
		if name == "" {
			name = fmt.Sprintf("Cột %d", i+1)
		}
		id := pytext.Fold(name)
		if seen[id]++; seen[id] > 1 {
			name = fmt.Sprintf("%s (%d)", name, seen[id])
		}
		header[i] = name
	}
	table := &Table{Header: header}
	keyAt := -1
	if strings.EqualFold(pytext.Strip(tab), "upload_en") {
		for i, name := range header {
			if keyAt < 0 && pytext.Fold(pytext.Squash(name)) == "key" {
				keyAt = i
			}
		}
	}
	keys := map[string]bool{}
	for i, row := range kept[1:] {
		if len(row) > len(header) {
			return nil, fmt.Errorf("%s, dòng %d có %d cột nhưng tiêu đề chỉ có %d cột.", source, i+2, len(row), len(header))
		}
		for len(row) < len(header) {
			row = append(row, "")
		}
		if keyAt >= 0 && row[keyAt] != "" { // keys are case-sensitive; blank keys never merge
			if keys[row[keyAt]] {
				continue
			}
			keys[row[keyAt]] = true
		}
		table.Rows = append(table.Rows, row)
	}
	return table, nil
}
