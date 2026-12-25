package locale

import (
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"unicode"

	"importlocalize/internal/pytext"
)

// Cells is a row keyed by column name, in display order.
type Cells []Cell

type Cell struct {
	Name string `json:"name"`
	Text string `json:"text"`
}

type KeyChange struct {
	Key    string  `json:"key"`
	Status string  `json:"status"` // added, removed, changed or unchanged
	Before []Cells `json:"before"`
	After  []Cells `json:"after"`
}

type Stats struct {
	Source          int         `json:"source"`
	Before          int         `json:"before"`
	After           int         `json:"after"`
	Added           int         `json:"added"`
	Removed         int         `json:"removed"`
	Updated         int         `json:"updated"`
	Unchanged       int         `json:"unchanged"`
	DuplicateBefore int         `json:"duplicateBefore"`
	Details         []KeyChange `json:"-"`
}

func (s Stats) Changed() bool { return s.Added+s.Removed+s.Updated+s.DuplicateBefore > 0 }

// FileChange holds both complete versions of a reviewed file.
type FileChange struct {
	Path     string
	Before   []byte // nil when the file does not exist yet
	After    []byte
	Summary  string
	Warnings []string
	Stats    *Stats
}

type newTerm struct {
	key, description string
	kind             int
	texts            []string
}

func (t *newTerm) fields() []field {
	return []field{{name: "Term", value: t.key}, {name: "TermType", value: strconv.Itoa(t.kind)},
		{name: "Description", value: t.description}, {name: "Languages", isList: true, list: t.texts},
		{name: "Flags", value: strings.Repeat("00", len(t.texts))}, {name: "Languages_Touch", isList: true}}
}

// validKey applies I2's own cleanup of keys coming from a spreadsheet.
func validKey(key string) string {
	key = strings.TrimPrefix(pytext.Strip(strings.ReplaceAll(key, `\`, "/")), "Default/")
	var out strings.Builder
	var closing rune
	skipped := false
	rs := []rune(key)
	for i, r := range rs {
		if closing == 0 && (r == '{' || r == '[' || r == '<') && !(r == '{' && i+1 < len(rs) && rs[i+1] != '[') {
			closing = map[rune]rune{'{': '}', '[': ']', '<': '>'}[r]
			continue
		}
		if closing != 0 {
			if r == closing {
				closing = 0
			}
			continue
		}
		if pytext.IsSpace(r) {
			if out.Len() > 0 && !skipped {
				out.WriteByte(' ')
			}
			skipped = true
			continue
		}
		skipped = false
		if unicode.IsLetter(r) || unicode.IsNumber(r) || strings.ContainsRune(".-_$#@*()[]{}+:?!&',^=<>~`\\\"/", r) {
			out.WriteRune(r)
		} else {
			out.WriteByte(' ')
		}
	}
	return out.String()
}

type column struct {
	index    int
	language Language
}

// columns maps the header to the asset's languages. A matched single-language
// asset accepts any label, because CheckHeader has already validated it.
func (a *Asset) columns(header []string, matched bool) (kind, desc int, out []column, err error) {
	kind, desc = -1, -1
	start := 1
	for i := 1; i <= 2 && i < len(header)-1; i++ {
		target := &desc
		switch pytext.Fold(header[i]) {
		case "type":
			target = &kind
		case "desc", "description":
		default:
			continue
		}
		if *target >= 0 {
			return 0, 0, nil, errors.New("Cột metadata bị trùng.")
		}
		*target, start = i, i+1
	}
	seen := map[string]bool{}
	for i := start; i < len(header); i++ {
		if header[i] == "" {
			continue
		}
		token, disabled := strings.CutPrefix(header[i], "$")
		name, code := token, ""
		if m := langPart.FindStringSubmatch(token); m != nil {
			name, code = pytext.Strip(m[1]), m[2]
		}
		var found []Language
		for _, language := range a.Languages {
			if matched || code != "" && pytext.Fold(language.Code) == pytext.Fold(code) || code == "" && language.Name == name {
				found = append(found, language)
			}
		}
		if len(found) != 1 {
			return 0, 0, nil, fmt.Errorf("Ngôn ngữ '%s' không khớp %s.", token, a.Name())
		}
		if matched {
			name = found[0].Name
		}
		id := pytext.Fold(found[0].Code)
		if seen[id] {
			seen = nil
			break
		}
		seen[id] = true
		out = append(out, column{i, Language{Name: name, Code: found[0].Code, Disabled: disabled}})
	}
	if len(seen) != len(a.Languages) {
		return 0, 0, nil, fmt.Errorf("Bảng phải chứa đúng bộ ngôn ngữ của %s, không trùng cột.", a.Name())
	}
	return kind, desc, out, nil
}

// Import prepares an I2 "Replace" of the asset with the rows of a table.
func (a *Asset) Import(rows [][]string, matched, clearDescriptions bool) (*FileChange, error) {
	kindAt, descAt, columns, err := a.columns(rows[0], matched)
	if err != nil {
		return nil, err
	}
	terms, byKey := []*newTerm{}, map[string]*newTerm{}
	repeated, normalized := 0, 0
	for n, row := range rows[1:] {
		if len(row) != len(rows[0]) {
			return nil, fmt.Errorf("Dòng %d: có %d cột, cần %d.", n+2, len(row), len(rows[0]))
		}
		key, name := row[0], "Any"
		if m := keyParts.FindStringSubmatch(key); m != nil {
			key = m[1]
			if m[2] == "touch" {
				name = "Touch"
			} else if m[2] != "" {
				name = m[2]
			}
		}
		valid := validKey(key)
		if valid != key {
			normalized++
		}
		if valid == "" {
			continue
		}
		term := byKey[valid]
		if term != nil {
			repeated++
		} else {
			term = &newTerm{key: valid, texts: make([]string, len(columns))}
			byKey[valid] = term
			terms = append(terms, term)
		}
		if kindAt >= 0 {
			// I2's own lookup stops before the last type, so Video falls back to Text.
			term.kind = max(0, slices.IndexFunc(termTypes[:len(termTypes)-1], func(t string) bool {
				return pytext.Fold(t) == pytext.Fold(row[kindAt])
			}))
		}
		if descAt >= 0 && !clearDescriptions {
			term.description = row[descAt]
		}
		for i, c := range columns {
			if value := row[c.index]; value != "" {
				if value == "-" {
					value = ""
				}
				term.texts[i] = setTranslation(term.texts[i], value, name)
			}
		}
	}
	if len(terms) == 0 {
		return nil, errors.New("Bảng không có term hợp lệ; không cho phép xóa trắng asset.")
	}

	termFields := make([][]field, len(terms))
	for i, term := range terms {
		termFields[i] = term.fields()
	}
	languageFields := make([][]field, len(columns))
	languages := make([]Language, len(columns))
	for i, c := range columns {
		flags := "0"
		if c.language.Disabled {
			flags = "1"
		}
		languages[i] = c.language
		languageFields[i] = []field{{name: "Name", value: c.language.Name}, {name: "Code", value: c.language.Code}, {name: "Flags", value: flags}}
	}
	termRecords := make([]record, len(a.Terms))
	for i := range a.Terms {
		termRecords[i] = a.Terms[i].rec
	}
	languageRecords := make([]record, len(a.Languages))
	for i := range a.Languages {
		languageRecords[i] = a.Languages[i].rec
	}
	type edit struct {
		span [2]int
		text string
	}
	edits := []edit{
		{a.spans["mTerms"], a.replace("mTerms", "Term", a.termsHeader, termRecords, termFields)},
		{a.spans["mLanguages"], a.replace("mLanguages", "Code", a.languagesHeader, languageRecords, languageFields)},
	}
	if edits[0].span[0] > edits[1].span[0] {
		edits[0], edits[1] = edits[1], edits[0]
	}
	text := a.text[:edits[0].span[0]] + edits[0].text + a.text[edits[0].span[1]:edits[1].span[0]] +
		edits[1].text + a.text[edits[1].span[1]:]

	stats := a.compare(terms, byKey, languages)
	stats.Source = len(rows) - 1
	var warnings []string
	if repeated > 0 {
		warnings = append(warnings, fmt.Sprintf("%d dòng cùng key (kể cả specialization): gộp như I2, ô không rỗng sau cùng thắng; '-' xóa bản dịch.", repeated))
	}
	if normalized > 0 {
		warnings = append(warnings, fmt.Sprintf("%d key được chuẩn hóa theo I2.", normalized))
	}
	if stats.DuplicateBefore > 0 {
		warnings = append(warnings, fmt.Sprintf("Asset hiện có %d term trùng; Replace sẽ tạo danh sách key duy nhất.", stats.DuplicateBefore))
	}
	summary := fmt.Sprintf("%d dòng Sheet → %d term; đích trước %d; thêm %d, xóa %d, sửa %d, giữ %d",
		stats.Source, stats.After, stats.Before, stats.Added, stats.Removed, stats.Updated, stats.Unchanged)
	return &FileChange{Path: a.Path, Before: a.Original, After: a.encode(text), Summary: summary, Warnings: warnings, Stats: stats}, nil
}

func sameValue(old, new *field) bool {
	return !old.opaque && old.isList == new.isList && old.value == new.value && slices.Equal(old.list, new.list)
}

// replace writes items in table order but reuses the original lines of every equal field.
func (a *Asset) replace(name, identity, header string, old []record, items [][]field) string {
	newline := "\n"
	if strings.Contains(a.text, "\r\n") {
		newline = "\r\n"
	}
	byID := map[string][]*record{}
	for i := range old {
		id := old[i].text(identity, "")
		byID[id] = append(byID[id], &old[i])
	}
	var out strings.Builder
	out.Grow(a.spans[name][1] - a.spans[name][0] + 1024)
	if len(old) == 0 {
		header = "    " + name + ":" + newline
	}
	out.WriteString(header)
	for _, item := range items {
		id := slices.IndexFunc(item, func(f field) bool { return f.name == identity })
		candidates := byID[item[id].value]
		equal := slices.IndexFunc(candidates, func(r *record) bool {
			if len(r.fields) != len(item) {
				return false
			}
			for i := range item {
				if f := r.get(item[i].name); f == nil || !sameValue(f, &item[i]) {
					return false
				}
			}
			return true
		})
		if equal >= 0 {
			for _, f := range candidates[equal].fields {
				out.WriteString(f.raw)
			}
			continue
		}
		reuse := len(candidates) > 0 && slices.EqualFunc(candidates[0].fields, item, func(x, y field) bool { return x.name == y.name })
		for i := range item {
			if reuse && sameValue(&candidates[0].fields[i], &item[i]) {
				out.WriteString(candidates[0].fields[i].raw)
			} else {
				out.WriteString(renderField(item[i], i == 0, newline))
			}
		}
	}
	return out.String()
}

func termCells(kind int, description string, texts []string, languages []Language) Cells {
	cells := Cells{{"Type", termTypes[kind]}, {"Desc", description}}
	for i, language := range languages {
		cells = append(cells, Cell{pytext.Fold(language.Code), texts[i]})
	}
	slices.SortFunc(cells[2:], func(x, y Cell) int { return strings.Compare(x.Name, y.Name) })
	return cells
}

func (a *Asset) compare(terms []*newTerm, byKey map[string]*newTerm, languages []Language) *Stats {
	previous, current := map[string][]Cells{}, map[string][]Cells{}
	changed := map[string]bool{}
	for _, term := range terms {
		current[term.key] = []Cells{termCells(term.kind, term.description, term.texts, languages)}
	}
	for i := range a.Terms {
		old := &a.Terms[i]
		cells := termCells(old.Type, old.Description, old.Texts, a.Languages)
		previous[old.Key] = append(previous[old.Key], cells)
		if now := current[old.Key]; now != nil && !slices.Equal(cells, now[0]) {
			changed[old.Key] = true
		}
	}
	return newStats(previous, current, changed, len(a.Terms), len(terms))
}

func newStats(previous, current map[string][]Cells, changed map[string]bool, before, after int) *Stats {
	stats := &Stats{Before: before, After: after, DuplicateBefore: before - len(previous), Updated: len(changed)}
	keys := make([]string, 0, len(current))
	for key := range current {
		keys = append(keys, key)
	}
	for key := range previous {
		if current[key] == nil {
			keys = append(keys, key)
		}
	}
	slices.Sort(keys)
	for _, key := range keys {
		status := "unchanged"
		switch {
		case previous[key] == nil:
			status = "added"
			stats.Added++
		case current[key] == nil:
			status = "removed"
			stats.Removed++
		case changed[key]:
			status = "changed"
		default:
			stats.Unchanged++
		}
		stats.Details = append(stats.Details, KeyChange{key, status, previous[key], current[key]})
	}
	return stats
}

func rowsByKey(rows [][]string) (map[string][]Cells, error) {
	// Compare by column name, so column order alone does not imply a change.
	out := map[string][]Cells{}
	for _, row := range rows[1:] {
		if len(row) != len(rows[0]) {
			return nil, errors.New("Số cột không hợp lệ")
		}
		cells := make(Cells, 0, len(row)-1)
		for i := 1; i < len(row); i++ {
			cells = append(cells, Cell{rows[0][i], row[i]})
		}
		out[row[0]] = append(out[row[0]], cells)
	}
	return out, nil
}

func sameCells(a, b Cells) bool {
	if len(a) != len(b) {
		return false
	}
	for i, cell := range a {
		if b[i] != cell && !slices.Contains(b, cell) {
			return false
		}
	}
	return true
}

// CompareTables reports how writing after over before changes a tab.
func CompareTables(before, after [][]string, source int) (*Stats, error) {
	previous, err := rowsByKey(before)
	if err != nil {
		return nil, err
	}
	current, err := rowsByKey(after)
	if err != nil {
		return nil, err
	}
	changed := map[string]bool{}
	for key, now := range current {
		if old := previous[key]; old != nil && !slices.EqualFunc(old, now, sameCells) {
			changed[key] = true
		}
	}
	stats := newStats(previous, current, changed, len(before)-1, len(after)-1)
	stats.Source = source
	return stats, nil
}
