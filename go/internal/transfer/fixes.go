package transfer

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	"importlocalize/internal/locale"
	"importlocalize/internal/sheets"
)

// FixItem is one proposal compared with its target.
type FixItem struct {
	Index    int     `json:"index"`
	Line     int     `json:"line"`
	Language string  `json:"language"`
	Key      string  `json:"key"`
	Status   string  `json:"status"`  // added, removed, changed, unchanged or error
	Warning  bool    `json:"warning"` // may be applied, but only after a person has looked
	Note     string  `json:"note"`
	Reason   string  `json:"reason"`
	English  string  `json:"english"`
	Before   *string `json:"before"`
	After    *string `json:"after"`
	Based    *string `json:"based"` // the text the proposal expected, when it differs
	Accepted bool    `json:"accepted"`

	code string
}

func (i *FixItem) Applicable() bool { return i.Status != "unchanged" && i.Status != "error" }

// FixPlan compares a file of proposals with the Unity folder or the upload_ tabs.
type FixPlan struct {
	Upload bool // into the spreadsheet
	Title  string
	Items  []FixItem

	link      string
	selection locale.Selection
	places    map[string]*place
}

// place is the asset or tab of one language.
type place struct {
	name    string
	rows    [][]string
	column  int
	byKey   map[string][]int
	asset   *locale.Asset
	tab     sheets.Tab
	problem string
}

func (p *place) index() {
	p.byKey = map[string][]int{}
	for i := 1; i < len(p.rows); i++ {
		if row := p.rows[i]; len(row) > 0 && row[0] != "" {
			p.byKey[row[0]] = append(p.byKey[row[0]], i)
		}
	}
}

func (p *place) text(row int) string {
	if p.column < len(p.rows[row]) {
		return p.rows[row][p.column]
	}
	return ""
}

func PrepareFixes(ctx context.Context, client *sheets.Client, request Request, fixes []locale.Fix, progress locale.Progress, log sheets.Logger) (*FixPlan, error) {
	plan := &FixPlan{Upload: request.Upload, link: request.Link, places: map[string]*place{}}
	codes := make([]string, len(fixes))
	for i, fix := range fixes {
		code, err := locale.NormalizeCode(fix.Language)
		if err != nil {
			return nil, fmt.Errorf("Mục %d: %w", fix.Line, err)
		}
		codes[i], plan.places[code] = code, nil
	}
	var err error
	if request.Upload {
		err = plan.readTabs(ctx, client, log)
	} else {
		err = plan.readAssets(ctx, request.Folder)
	}
	if err != nil {
		return nil, err
	}
	progress.Report(90, "Đang đối chiếu bản sửa…")
	seen := map[[2]string]int{}
	for i, fix := range fixes {
		item := FixItem{Index: i, Line: fix.Line, Language: fix.Language, Key: fix.Key, Reason: fix.Reason, English: fix.English, code: codes[i]}
		id := [2]string{codes[i], fix.Key}
		if first, repeated := seen[id]; repeated {
			item.Status, item.Note = "error", fmt.Sprintf("File đã có bản sửa khác cho key này ở mục %d.", first)
		} else {
			seen[id] = fix.Line
			plan.places[codes[i]].judge(&item, fix)
		}
		item.Accepted = item.Applicable() && !item.Warning
		plan.Items = append(plan.Items, item)
	}
	progress.Report(100, "Đã đối chiếu")
	return plan, nil
}

func (p *FixPlan) readAssets(ctx context.Context, folder string) error {
	if folder == "" {
		return errors.New("Chọn thư mục Unity locale trên màn hình chính trước.")
	}
	paths, err := locale.AssetPaths(folder)
	if err != nil {
		return err
	}
	p.Title, p.selection = folder, locale.Selection{Folder: folder, Paths: paths}
	var wanted []string
	for _, path := range paths {
		if code, err := locale.AssetCode(path); err != nil {
			return err
		} else if _, used := p.places[code]; used {
			wanted = append(wanted, path)
		}
	}
	assets, codes, err := readAssets(ctx, wanted)
	if err != nil {
		return err
	}
	for i, asset := range assets {
		p.places[codes[i]] = &place{name: asset.Name(), asset: asset, rows: asset.Rows(), column: 3}
	}
	p.finish(func(code string) string { return "Thư mục Unity không có locale_" + code + ".asset." })
	return nil
}

func (p *FixPlan) readTabs(ctx context.Context, client *sheets.Client, log sheets.Logger) error {
	if p.link == "" {
		return errors.New("Dán link Google Sheets trên màn hình chính trước.")
	}
	book, err := client.Open(ctx, p.link, log)
	if err != nil {
		return err
	}
	p.Title = book.Title
	var wanted []sheets.Tab
	for _, tab := range book.Tabs {
		code, err := locale.TabCode(tab.Title, "upload")
		if err != nil {
			continue
		}
		known, used := p.places[code]
		switch {
		case !used:
		case known != nil:
			return fmt.Errorf("Nhiều tab upload_ có cùng mã %s: %s, %s", code, known.name, tab.Title)
		case tab.Type != "" && tab.Type != "GRID":
			return fmt.Errorf("Tab %s không phải bảng dữ liệu.", tab.Title)
		default:
			p.places[code] = &place{name: tab.Title, tab: tab}
			wanted = append(wanted, tab)
		}
	}
	grids, err := client.Read(ctx, book, wanted, nil, log)
	if err != nil {
		return err
	}
	for code, at := range p.places {
		if at == nil {
			continue
		}
		at.rows = grids[at.tab.ID]
		if len(at.rows) == 0 {
			at.problem = "Tab " + at.name + " đang trống. Hãy ghi Unity → Sheet trước."
		} else if err := locale.CheckHeader(at.rows[0], code, at.name, ""); err != nil {
			at.problem = err.Error()
		} else {
			at.column = locale.TextColumn(at.rows[0])
		}
	}
	p.finish(func(code string) string {
		return "Bảng tính chưa có tab upload_" + code + ". Hãy ghi Unity → Sheet trước."
	})
	return nil
}

func (p *FixPlan) finish(missing func(code string) string) {
	for code, at := range p.places {
		if at == nil {
			p.places[code] = &place{problem: missing(code)}
		} else {
			at.index()
		}
	}
}

// judge decides what applying the fix would do. Anything doubtful is left unticked.
func (p *place) judge(item *FixItem, fix locale.Fix) {
	reject := func(format string, args ...any) { item.Status, item.Note = "error", fmt.Sprintf(format, args...) }
	var notes []string
	if fix.Action != "delete" {
		item.After = &fix.New
	}
	if p.problem != "" {
		reject("%s", p.problem)
		return
	}
	rows := p.byKey[fix.Key]
	now := ""
	if len(rows) > 0 {
		now = p.text(rows[0])
		item.Before = &now
		if slices.ContainsFunc(rows, func(row int) bool { return !locale.SameText(p.text(row), now) }) {
			reject("Key có %d bản ghi khác nhau trong %s. Hãy xử lý key trùng trước.", len(rows), p.name)
			return
		}
	}
	switch {
	case fix.Action == "delete" && len(rows) == 0:
		item.Status, item.Note = "unchanged", "Key không có trong đích."
		return
	case fix.Action == "delete":
		item.Status = "removed"
	case len(rows) > 0 && locale.SameText(now, fix.New):
		item.Status, item.Note = "unchanged", "Đích đã đúng với bản sửa."
		return
	case len(rows) > 0:
		item.Status = "changed"
		if fix.Action == "add" {
			notes = append(notes, "Bản sửa ghi là thêm mới nhưng key đã có trong đích.")
		}
	case fix.Action == "change":
		reject("Không tìm thấy key trong %s.", p.name)
		return
	case !locale.ValidKey(fix.Key):
		reject("Key chứa ký tự I2 không chấp nhận.")
		return
	default:
		item.Status = "added"
		if fix.Action != "add" {
			notes = append(notes, "Key chưa có trong đích. Kiểm tra lại tên key trước khi thêm.")
		}
	}
	if fix.Current != nil && !locale.SameText(*fix.Current, now) && (len(rows) > 0 || *fix.Current != "") {
		item.Based = fix.Current
		notes = append(notes, "Đích đang khác nội dung mà bản sửa dựa vào.")
	}
	if fix.Action != "delete" {
		// Either reference will do: a difference from English that was there before is not new.
		references := []string{}
		for _, text := range []string{now, fix.English} {
			if text != "" {
				references = append(references, text)
			}
		}
		if len(references) > 0 && !slices.ContainsFunc(references, func(text string) bool { return slices.Equal(locale.Markup(text), locale.Markup(fix.New)) }) {
			notes = append(notes, "Bản sửa làm lệch placeholder hoặc thẻ định dạng.")
		}
	}
	item.Warning, item.Note = len(notes) > 0, strings.Join(notes, " ")
}

// Keep repeats earlier decisions for proposals that did not change.
func (p *FixPlan) Keep(old *FixPlan) {
	if old == nil || old.Upload != p.Upload {
		return
	}
	id := func(i *FixItem) string {
		text := func(s *string) string {
			if s == nil {
				return "\x01"
			}
			return *s
		}
		return strings.Join([]string{i.code, i.Key, i.Status, i.Note, text(i.Before), text(i.After)}, "\x00")
	}
	known := map[string]bool{}
	for i := range old.Items {
		known[id(&old.Items[i])] = old.Items[i].Accepted
	}
	for i := range p.Items {
		if accepted, same := known[id(&p.Items[i])]; same {
			p.Items[i].Accepted = accepted
		}
	}
}

// Accepted counts the ticked proposals and the assets or tabs they touch.
func (p *FixPlan) Accepted() (items, places int) {
	codes := map[string]bool{}
	for i := range p.Items {
		if p.Items[i].Accepted {
			items++
			codes[p.Items[i].code] = true
		}
	}
	return items, len(codes)
}

// Apply writes only the accepted proposals. For Unity it returns the backup folder.
func (p *FixPlan) Apply(ctx context.Context, client *sheets.Client, backups string, progress locale.Progress, log sheets.Logger) (string, error) {
	chosen, codes := map[string][]*FixItem{}, []string{}
	for i := range p.Items {
		if item := &p.Items[i]; item.Accepted && item.Applicable() {
			if chosen[item.code] == nil {
				codes = append(codes, item.code)
			}
			chosen[item.code] = append(chosen[item.code], item)
		}
	}
	if len(codes) == 0 {
		return "", errors.New("Chưa chọn bản sửa nào để áp dụng.")
	}
	if !p.Upload {
		files := &locale.Plan{Selections: []locale.Selection{p.selection}}
		for _, code := range codes {
			edits := map[string]*string{}
			for _, item := range chosen[code] {
				edits[item.Key] = item.After
			}
			change, err := p.places[code].asset.Patch(edits)
			if err != nil {
				return "", err
			}
			files.Changes = append(files.Changes, change)
		}
		return files.Apply(backups, progress)
	}
	patches := make([]*sheets.Patch, len(codes))
	for i, code := range codes {
		patches[i] = p.places[code].patch(chosen[code])
	}
	progress.Report(10, "Đang kiểm tra lại các tab sắp ghi…")
	book, err := client.Open(ctx, p.link, log)
	if err != nil {
		return "", err
	}
	progress.Report(40, fmt.Sprintf("Đang ghi bản sửa vào %d tab…", len(patches)))
	if err := client.WritePatches(ctx, book, patches, log); err != nil {
		return "", err
	}
	progress.Report(100, "Đã ghi bản sửa.")
	return "", nil
}

func (p *place) patch(items []*FixItem) *sheets.Patch {
	out := &sheets.Patch{Tab: p.tab, Before: p.rows}
	for _, item := range items {
		rows := p.byKey[item.Key]
		switch item.Status {
		case "removed":
			out.Delete = append(out.Delete, rows...)
		case "changed":
			for _, row := range rows {
				out.Cells = append(out.Cells, sheets.CellEdit{Row: row, Column: p.column, Text: *item.After})
			}
		case "added":
			row := make([]string, len(p.rows[0]))
			row[0], row[p.column] = item.Key, *item.After
			for i, name := range p.rows[0] {
				if strings.EqualFold(strings.TrimSpace(name), "type") {
					row[i] = "Text"
				}
			}
			out.Append = append(out.Append, row)
		}
	}
	return out
}
