package locale

import (
	"context"
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strings"

	"importlocalize/internal/pytext"
)

const (
	WrongMapping = "Wrong mapping"
	TextLength   = "Text length"
)

var (
	reasons = []string{WrongMapping, TextLength}
	// Written by versions before 2.0 (the spelling is historical); only cleanup recognises it.
	cleanable = set(WrongMapping, TextLength, "Wrong languague")

	regionalLabels = map[string]string{"portuguese/brazil": "pt-BR", "portuguese (brazil)": "pt-BR",
		"chinese (simplified)": "zh-CN", "chinese (traditional)": "zh-TW", "norwegian": "nb"}
	tabLocale    = regexp.MustCompile(`(?i)(?:^| - )(?:upload|export|locale)_([a-z]{2,3}(?:[-_][a-z0-9]+)*)$`)
	explicitCode = regexp.MustCompile(`(?i)\[([\p{L}\p{N}_-]+)\]$|\(([a-z]{2,3}(?:[-_][a-z0-9]+)*)\)$`)
	regionalCode = regexp.MustCompile(`^[a-zA-Z]{2,3}(?:[-_][a-zA-Z0-9]+)+$`)
)

type place struct{ locale, key string }

type Mark struct {
	Key    string `json:"key"`
	Locale string `json:"locale"`
	Reason string `json:"reason"`
}

// Marks holds review decisions that are added to Desc when uploading.
type Marks struct {
	marks    map[place][]string
	verified map[place][]string // texts that passed the mapping check
}

func NewMarks() *Marks { return &Marks{map[place][]string{}, map[place][]string{}} }

func (m *Marks) Set(locale, key, reason string, on bool) error {
	if !slices.Contains(reasons, reason) {
		return fmt.Errorf("Đánh dấu không hợp lệ: %s", reason)
	}
	if locale == "" || key == "" {
		return nil
	}
	at := place{looseCode(locale), key}
	list := slices.DeleteFunc(slices.Clone(m.marks[at]), func(r string) bool { return r == reason })
	if on {
		list = append(list, reason)
		if reason == WrongMapping {
			delete(m.verified, at)
		}
	}
	if len(list) == 0 {
		delete(m.marks, at)
	} else {
		m.marks[at] = list
	}
	return nil
}

func (m *Marks) Has(locale, key, reason string) bool {
	return slices.Contains(m.marks[place{looseCode(locale), key}], reason)
}

func (m *Marks) List() []Mark {
	out := []Mark{}
	for at, list := range m.marks {
		for _, reason := range list {
			out = append(out, Mark{at.key, at.locale, reason})
		}
	}
	slices.SortFunc(out, func(a, b Mark) int {
		return strings.Compare(a.Key+"\x00"+a.Locale+"\x00"+a.Reason, b.Key+"\x00"+b.Locale+"\x00"+b.Reason)
	})
	return out
}

// Snapshot is a copy that later edits do not affect.
func (m *Marks) Snapshot(verified bool) *Marks {
	out := &Marks{maps.Clone(m.marks), map[place][]string{}}
	if verified {
		out.verified = maps.Clone(m.verified)
	}
	return out
}

// Reconcile clears a mapping mark only when every audited occurrence of that key and locale passed.
func (m *Marks) Reconcile(report *MappingReport) (changed bool) {
	if len(report.Errors) > 0 {
		return false
	}
	values := map[place][]string{}
	for _, r := range report.records {
		at := place{looseCode(r.locale), r.key}
		if !slices.Contains(values[at], r.text) {
			values[at] = append(values[at], r.text)
		}
	}
	passed := map[cellID]bool{}
	for id := range report.verified {
		passed[cellID{looseCode(id.locale), id.key, id.text}] = true
	}
	for at, texts := range values {
		slices.Sort(texts)
		if !slices.ContainsFunc(texts, func(text string) bool { return !passed[cellID{at.locale, at.key, text}] }) {
			if !slices.Equal(m.verified[at], texts) || slices.Contains(m.marks[at], WrongMapping) {
				m.Set(at.locale, at.key, WrongMapping, false)
				m.verified[at] = texts
				changed = true
			}
		} else if _, had := m.verified[at]; had {
			delete(m.verified, at)
			changed = true
		}
	}
	return changed
}

// tableLocales reads the languages of a table from its header, using the tab name as a hint.
func tableLocales(header []string, tab string) []string {
	hint := ""
	if m := tabLocale.FindStringSubmatch(tab); m != nil {
		hint = looseCode(m[1])
	}
	var out []string
	add := func(code string) {
		if code = looseCode(code); code != "" && !slices.Contains(out, code) {
			out = append(out, code)
		}
	}
	for i, column := range header {
		label := pytext.Strip(strings.TrimLeft(pytext.Strip(column), "$"))
		name := pytext.Fold(label)
		if name == "id" && (i > 0 || len(header) == 1) {
			add("id")
			continue
		}
		if metadata[name] || name == "technical key" {
			continue
		}
		if m := explicitCode.FindStringSubmatch(label); m != nil {
			add(m[1] + m[2])
		} else if code := regionalLabels[name]; code != "" {
			add(code)
		} else if regionalCode.MatchString(label) {
			add(label)
		} else if code := declaredLanguage(label); code != "" {
			if family, _, _ := strings.Cut(hint, "-"); family == code {
				code = hint
			}
			add(code)
		}
	}
	if out == nil && hint != "" {
		out = []string{hint}
	}
	return out
}

func indexFold(header []string, names ...string) int {
	return slices.IndexFunc(header, func(h string) bool { return slices.Contains(names, pytext.Fold(pytext.Strip(h))) })
}

func hasLine(text, line string) bool {
	return slices.ContainsFunc(pytext.SplitLines(text), func(l string) bool { return pytext.Strip(l) == line })
}

func trimLastBreak(s string) string { return strings.TrimSuffix(strings.TrimSuffix(s, "\n"), "\r") }

func endsWithBreak(s string) bool { return strings.HasSuffix(s, "\n") || strings.HasSuffix(s, "\r") }

func dropLines(text string, drop map[string]bool) string {
	lines := pytext.SplitLines(text)
	var kept strings.Builder
	for _, line := range lines {
		if !drop[pytext.Strip(line)] {
			kept.WriteString(line)
		}
	}
	if len(lines) > 0 && drop[pytext.Strip(lines[len(lines)-1])] && !endsWithBreak(text) {
		return trimLastBreak(kept.String())
	}
	return kept.String()
}

// apply returns new rows for the affected keys; tables from Rows always have a Desc column.
func (m *Marks) apply(rows [][]string, locales []string) [][]string {
	if len(m.marks)+len(m.verified) == 0 || len(rows) == 0 {
		return rows
	}
	keyAt := indexFold(rows[0], "key", "term", "technical key")
	descAt := indexFold(rows[0], "desc", "description")
	if keyAt < 0 || descAt < 0 {
		return rows
	}
	columns := map[string]int{}
	for i, name := range rows[0] {
		if i != keyAt {
			for _, code := range tableLocales([]string{name}, "") {
				columns[code] = i
			}
		}
	}
	result := slices.Clone(rows)
	for i, row := range rows[1:] {
		var wanted []string
		passed := len(locales) > 0
		for _, code := range locales {
			at := place{code, row[keyAt]}
			wanted = append(wanted, m.marks[at]...)
			column, ok := columns[code]
			passed = passed && ok && slices.Contains(m.verified[at], row[column])
		}
		desc := row[descAt]
		if passed && !slices.Contains(wanted, WrongMapping) && hasLine(desc, WrongMapping) {
			desc = dropLines(desc, set(WrongMapping))
		}
		var extra []string
		for _, reason := range reasons {
			if slices.Contains(wanted, reason) && !hasLine(desc, reason) {
				extra = append(extra, reason)
			}
		}
		if extra != nil {
			if desc != "" && !endsWithBreak(desc) {
				desc += "\n"
			}
			desc += strings.Join(extra, "\n")
		}
		if desc != row[descAt] {
			row = slices.Clone(row)
			row[descAt] = desc
			result[i+1] = row
		}
	}
	return result
}

// RowsWithMarks is Rows plus the pending marks for the asset's languages.
func (a *Asset) RowsWithMarks(marks *Marks) [][]string {
	locales := make([]string, len(a.Languages))
	for i, language := range a.Languages {
		locales[i] = looseCode(language.Code)
	}
	return marks.apply(a.Rows(), locales)
}

type Upload struct {
	Tab   string
	Table *Table
}

// ClearVerifiedMarks removes outgoing "Wrong mapping" lines only where the text passes the mapping check now.
func ClearVerifiedMarks(ctx context.Context, uploads []Upload, mappingPath string, assets []*Asset) error {
	if mappingPath == "" {
		return nil
	}
	keys := map[string]bool{}
	for _, u := range uploads {
		keyAt, descAt := indexFold(u.Table.Header, "key", "term", "technical key"), indexFold(u.Table.Header, "desc", "description")
		if keyAt < 0 || descAt < 0 {
			continue
		}
		for _, row := range u.Table.Rows {
			if strings.Contains(row[descAt], WrongMapping) && hasLine(row[descAt], WrongMapping) {
				keys[row[keyAt]] = true
			}
		}
	}
	if len(keys) == 0 {
		return nil
	}
	report, err := AuditMapping(ctx, mappingPath, assets, MappingOptions{SkipUnmapped: true, Keys: keys}, nil)
	if err != nil {
		return err
	}
	verified := NewMarks()
	verified.Reconcile(report)
	for _, u := range uploads {
		u.Table.Rows = verified.apply(u.Table.All(), tableLocales(u.Table.Header, u.Tab))[1:]
	}
	return nil
}

type DescEdit struct {
	File   string `json:"file"`
	Key    string `json:"key"`
	Before string `json:"before"`
	After  string `json:"after"`
}

// CleanDescriptions prepares edits to Description only; every other byte is kept.
func CleanDescriptions(ctx context.Context, folder string, marksOnly bool) (*Plan, []DescEdit, error) {
	paths, assets, err := readFolder(ctx, folder)
	if err != nil {
		return nil, nil, err
	}
	plan := &Plan{Sources: map[string][]byte{}, Selections: []Selection{{folder, paths}}}
	edits := []DescEdit{}
	for _, asset := range assets {
		plan.Sources[asset.Path] = asset.Original
		base := asset.spans["mTerms"][0]
		var out strings.Builder
		cursor, count := 0, 0
		for i := range asset.Terms {
			term := &asset.Terms[i]
			after := ""
			if marksOnly {
				after = dropLines(term.Description, cleanable)
			}
			if after == term.Description {
				continue
			}
			f := term.rec.get("Description")
			if f == nil || f.isList || f.opaque {
				return nil, nil, fmt.Errorf("%s · %s: không xác định được trường Description.", asset.Name(), term.Key)
			}
			out.WriteString(asset.text[cursor:base+f.from] + renderInline(after))
			cursor = base + f.to
			count++
			edits = append(edits, DescEdit{asset.Name(), term.Key, term.Description, after})
		}
		if count > 0 {
			out.WriteString(asset.text[cursor:])
			plan.Changes = append(plan.Changes, &FileChange{Path: asset.Path, Before: asset.Original,
				After: asset.encode(out.String()), Summary: fmt.Sprintf("%d Desc", count)})
		}
	}
	return plan, edits, nil
}

func readFolder(ctx context.Context, folder string) ([]string, []*Asset, error) {
	paths, err := AssetPaths(folder)
	if err != nil {
		return nil, nil, err
	}
	if len(paths) == 0 {
		return nil, nil, fmt.Errorf("Không có file locale_*.asset trong %s.", folder)
	}
	assets, err := ReadAssets(ctx, paths)
	return paths, assets, err
}
