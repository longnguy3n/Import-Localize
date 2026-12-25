package locale

import (
	"bytes"
	"encoding/csv"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"unicode/utf8"

	"importlocalize/internal/pytext"
)

// Fix is one proposed correction from a file that somebody else wrote.
type Fix struct {
	Line     int // of a table, or the position in a JSON list
	Language string
	Key      string
	Action   string  // add, change, delete, or empty when the file does not say
	English  string  // source text, for reference
	Current  *string // the text the proposal was based on, if known
	New      string
	Reason   string
}

const fixLimit = 20 << 20

var (
	fixColumns = map[string]string{"language": "language", "locale": "language", "lang": "language", "code": "language", "ngôn ngữ": "language",
		"key": "key", "term": "key", "technical key": "key", "action": "action", "thao tác": "action", "english": "english", "en": "english",
		"current": "current", "old": "current", "hiện tại": "current", "new": "new", "sửa thành": "new",
		"reason": "reason", "note": "reason", "lý do": "reason"}
	fixActions = map[string]string{"": "", "add": "add", "thêm": "add", "change": "change", "update": "change", "edit": "change", "sửa": "change",
		"delete": "delete", "remove": "delete", "xóa": "delete", "xoá": "delete"}
)

// ReadFixes accepts CSV, TSV or JSON with the columns language, key, current, new,
// and optionally action, english and reason. Other columns are ignored.
func ReadFixes(path string) ([]Fix, error) {
	name := filepath.Base(path)
	info, err := os.Stat(path)
	if err != nil {
		return nil, fmt.Errorf("Không đọc được file bản sửa: %w", err)
	}
	if info.Size() > fixLimit {
		return nil, fmt.Errorf("%s lớn hơn 20 MB.", name)
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("Không đọc được file bản sửa: %w", err)
	}
	raw = bytes.TrimPrefix(raw, utf8BOM)
	if !utf8.Valid(raw) {
		return nil, fmt.Errorf("%s không phải văn bản UTF-8. Hãy lưu bản sửa dạng CSV UTF-8, TSV hoặc JSON.", name)
	}
	text := bytes.TrimSpace(raw)
	var rows []map[string]string
	var lines []int
	if len(text) > 0 && (text[0] == '[' || text[0] == '{') {
		rows, lines, err = jsonFixes(text)
	} else {
		rows, lines, err = tableFixes(raw)
	}
	if err != nil {
		return nil, fmt.Errorf("%s: %w", name, err)
	}
	fixes := []Fix{}
	for i, row := range rows {
		fix := Fix{Line: lines[i], Language: pytext.Strip(row["language"]), Key: pytext.Strip(row["key"]), English: row["english"], New: row["new"], Reason: row["reason"]}
		if fix.Language == "" || fix.Key == "" {
			return nil, fmt.Errorf("%s, mục %d: thiếu ngôn ngữ hoặc key.", name, fix.Line)
		}
		action, known := fixActions[pytext.Fold(pytext.Strip(row["action"]))]
		if !known {
			return nil, fmt.Errorf("%s, mục %d: action “%s” không hợp lệ. Dùng add, change hoặc delete.", name, fix.Line, row["action"])
		}
		fix.Action = action
		// Nobody has to copy the old text of a deleted key, so a blank cell means unknown there.
		if current, given := row["current"]; given && (current != "" || action != "delete") {
			fix.Current = &current
		}
		fixes = append(fixes, fix)
	}
	if len(fixes) == 0 {
		return nil, fmt.Errorf("%s chưa có bản sửa nào.", name)
	}
	return fixes, nil
}

func jsonFixes(raw []byte) (rows []map[string]string, lines []int, err error) {
	var list []map[string]any
	if raw[0] == '{' {
		var file struct {
			Fixes []map[string]any `json:"fixes"`
		}
		err, list = json.Unmarshal(raw, &file), file.Fixes
	} else {
		err = json.Unmarshal(raw, &list)
	}
	if err != nil {
		return nil, nil, errors.New("JSON không hợp lệ. Cần một danh sách, hoặc một object có trường fixes.")
	}
	for i, item := range list {
		row := map[string]string{}
		for name, value := range item {
			if column := fixColumns[pytext.Fold(pytext.Strip(name))]; column != "" && value != nil {
				text, ok := value.(string)
				if !ok {
					return nil, nil, fmt.Errorf("mục %d: trường %s phải là chuỗi.", i+1, name)
				}
				row[column] = text
			}
		}
		if err := checkNew(row, i+1); err != nil {
			return nil, nil, err
		}
		rows, lines = append(rows, row), append(lines, i+1)
	}
	return rows, lines, nil
}

func tableFixes(raw []byte) (rows []map[string]string, lines []int, err error) {
	reader := csv.NewReader(bytes.NewReader(raw))
	first, _, _ := strings.Cut(string(raw), "\n")
	for _, separator := range "\t;" {
		if strings.ContainsRune(first, separator) && !strings.Contains(first, ",") {
			reader.Comma = separator
		}
	}
	table, err := reader.ReadAll()
	if err != nil {
		var broken *csv.ParseError
		if errors.As(err, &broken) {
			return nil, nil, fmt.Errorf("dòng %d: bảng không hợp lệ (%v). File có thể chưa ghi xong.", broken.Line, broken.Err)
		}
		return nil, nil, err
	}
	if len(table) == 0 {
		return nil, nil, errors.New("file trống.")
	}
	header, found := make([]string, len(table[0])), map[string]bool{}
	for i, name := range table[0] {
		column := fixColumns[pytext.Fold(pytext.Strip(name))]
		if column != "" && found[column] {
			return nil, nil, fmt.Errorf("cột %s bị trùng.", name)
		}
		header[i], found[column] = column, true
	}
	for _, column := range []string{"language", "key", "new"} {
		if !found[column] {
			return nil, nil, fmt.Errorf("thiếu cột %s. Tiêu đề cần có: language, key, action, current, new, reason.", column)
		}
	}
	for i, cells := range table[1:] {
		if !slices.ContainsFunc(cells, func(s string) bool { return pytext.Strip(s) != "" }) {
			continue
		}
		row := map[string]string{}
		for j, cell := range cells {
			if header[j] != "" {
				row[header[j]] = cell
			}
		}
		if err := checkNew(row, i+2); err != nil {
			return nil, nil, err
		}
		rows, lines = append(rows, row), append(lines, i+2)
	}
	return rows, lines, nil
}

// checkNew keeps a forgotten cell from erasing a translation.
func checkNew(row map[string]string, line int) error {
	if pytext.Strip(row["new"]) == "" && fixActions[pytext.Fold(pytext.Strip(row["action"]))] != "delete" {
		return fmt.Errorf("mục %d (%s): cột new đang trống. Muốn xóa key thì ghi action là delete.", line, row["key"])
	}
	return nil
}

// SameText compares translations the way they are shown: \n is a line break and outer spaces do not count.
func SameText(a, b string) bool { return shownText(a) == shownText(b) }

func shownText(s string) string {
	return pytext.Strip(unescapeBreaks(strings.ReplaceAll(strings.ReplaceAll(s, "\r\n", "\n"), "\r", "\n")))
}

// Markup lists what the game replaces or interprets: placeholders and tags, in a stable order.
func Markup(text string) []string {
	out := append(anyPlaceholder.FindAllString(text, -1), anyTag.FindAllString(text, -1)...)
	out = slices.DeleteFunc(out, func(s string) bool { return pytext.Fold(s) == "<br>" || pytext.Fold(s) == "<br/>" }) // a line break
	slices.Sort(out)
	return out
}

// ValidKey reports whether I2 would keep the key as it is.
func ValidKey(key string) bool {
	if m := keyParts.FindStringSubmatch(key); m != nil {
		key = m[1]
	}
	return key != "" && validKey(key) == key
}

// Patch sets the text of single keys, or removes a key when its text is nil. New keys go
// last. Every other byte of the asset stays the same.
func (a *Asset) Patch(edits map[string]*string) (*FileChange, error) {
	if len(a.Languages) != 1 {
		return nil, fmt.Errorf("%s: cần đúng một ngôn ngữ.", a.Name())
	}
	exact := map[string]bool{}
	for i := range a.Terms {
		exact[a.Terms[i].Key] = true
	}
	type change struct{ name, text string }
	changes, removed, order := map[string][]change{}, map[string]bool{}, []string{}
	keys := make([]string, 0, len(edits))
	for key := range edits {
		keys = append(keys, key)
	}
	slices.Sort(keys)
	for _, key := range keys {
		text, term, name := edits[key], key, "Any"
		if m := keyParts.FindStringSubmatch(key); m != nil && a.variantRows && !exact[key] {
			term, name = m[1], m[2]
		}
		if text == nil && name == "Any" {
			removed[term] = true
			continue
		}
		value := ""
		if text != nil {
			value = *text
		}
		if changes[term] == nil {
			order = append(order, term)
		}
		changes[term] = append(changes[term], change{name, value})
	}
	apply := func(term, text string) string {
		for _, c := range changes[term] {
			if a.variantRows {
				text = setTranslation(text, c.text, c.name)
			} else {
				text = c.text
			}
		}
		return text
	}
	newline := "\n"
	if strings.Contains(a.text, "\r\n") {
		newline = "\r\n"
	}
	span, left := a.spans["mTerms"], len(a.Terms)
	var out strings.Builder
	out.WriteString(a.text[:span[0]])
	header := a.termsHeader
	if len(a.Terms) == 0 {
		header = "    mTerms:" + newline
	}
	out.WriteString(header)
	for i := range a.Terms {
		term := &a.Terms[i]
		if removed[term.Key] {
			left--
			continue
		}
		for _, f := range term.rec.fields {
			if f.name != "Languages" || changes[term.Key] == nil {
				out.WriteString(f.raw)
				continue
			}
			text := f.list[0]
			if text == "" {
				text = term.Texts[0] // the legacy Touch fallback is what players saw
			}
			out.WriteString(renderField(field{name: f.name, isList: true, list: []string{apply(term.Key, text)}}, false, newline))
		}
	}
	for _, key := range order {
		if exact[key] && !removed[key] {
			continue
		}
		left++
		for i, f := range (&newTerm{key: key, texts: []string{apply(key, "")}}).fields() {
			out.WriteString(renderField(f, i == 0, newline))
		}
	}
	if left == 0 {
		return nil, fmt.Errorf("%s: bản sửa sẽ xóa hết key nên không được áp dụng.", a.Name())
	}
	out.WriteString(a.text[span[1]:])

	// Read the result back: a write must never depend on the rendering alone.
	after := a.encode(out.String())
	check, err := parseAsset(a.Path, after)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", a.Name(), err)
	}
	texts := map[string]string{}
	for _, row := range check.Rows()[1:] {
		texts[row[0]] = row[3]
	}
	for key, want := range edits {
		if got, exists := texts[key]; want == nil && exists || want != nil && (!exists || got != unescapeBreaks(*want)) {
			return nil, fmt.Errorf("%s · %s: không ghi chính xác được nội dung này.", a.Name(), key)
		}
	}
	if len(check.Terms) != left {
		return nil, fmt.Errorf("%s: số key sau khi sửa không đúng.", a.Name())
	}
	return &FileChange{Path: a.Path, Before: a.Original, After: after, Summary: fmt.Sprintf("Sửa %d key", len(edits))}, nil
}
