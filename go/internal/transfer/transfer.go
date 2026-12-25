// Package transfer previews a Unity/Sheet copy, then applies exactly what was reviewed.
package transfer

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"

	"importlocalize/internal/locale"
	"importlocalize/internal/sheets"
)

type Request struct {
	Upload bool // Unity → Sheet; otherwise Sheet → Unity
	Link   string
	Folder string
	Option string // RAW or USER_ENTERED
}

// Pair is one asset and its tab.
type Pair struct {
	Asset    string        `json:"asset"`
	Tab      string        `json:"tab"`
	Action   string        `json:"action"` // create, update or same
	Summary  string        `json:"summary"`
	Warnings []string      `json:"warnings"`
	Stats    *locale.Stats `json:"stats"`
}

type Plan struct {
	Request
	Title string
	Pairs []Pair

	files   *locale.Plan
	targets []*sheets.Target
}

// Changes is the number of tabs or assets that will be written.
func (p *Plan) Changes() int {
	if p.Upload {
		return len(p.targets)
	}
	return len(p.files.Changes)
}

// IsStale reports that the plan must be previewed again.
func IsStale(err error) bool {
	var changed *sheets.ChangedError
	return errors.As(err, &changed) || locale.IsStale(err)
}

func Prepare(ctx context.Context, client *sheets.Client, request Request, progress locale.Progress, log sheets.Logger) (*Plan, error) {
	paths, err := locale.AssetPaths(request.Folder)
	if err != nil {
		return nil, err
	}
	if len(paths) == 0 {
		return nil, errors.New("Chọn thư mục có ít nhất một file locale_*.asset.")
	}
	progress.Report(0, "Đang đọc asset và kết nối Google Sheets…")
	var assets []*locale.Asset
	var codes []string
	var assetErr error
	var wait sync.WaitGroup
	wait.Go(func() { assets, codes, assetErr = readAssets(ctx, paths) })
	book, err := client.Open(ctx, request.Link, log)
	wait.Wait()
	if assetErr != nil {
		return nil, assetErr
	}
	if err != nil {
		return nil, err
	}

	role := "export"
	if request.Upload {
		role = "upload"
	}
	tabs := map[string][]sheets.Tab{}
	for _, tab := range book.Tabs {
		if code, err := locale.TabCode(tab.Title, role); err == nil {
			tabs[code] = append(tabs[code], tab)
		}
	}
	var wanted []sheets.Tab
	matched := make([]*sheets.Tab, len(assets))
	for i, asset := range assets {
		found := tabs[codes[i]]
		switch {
		case len(found) > 1:
			names := make([]string, len(found))
			for j, tab := range found {
				names[j] = tab.Title
			}
			return nil, fmt.Errorf("Nhiều tab %s_ có cùng mã %s: %s", role, asset.Languages[0].Code, strings.Join(names, ", "))
		case len(found) == 1 && found[0].Type != "" && found[0].Type != "GRID":
			return nil, fmt.Errorf("Tab %s không phải bảng dữ liệu.", found[0].Title)
		case len(found) == 1:
			matched[i] = &found[0]
			wanted = append(wanted, found[0])
		case !request.Upload:
			return nil, fmt.Errorf("%s: không tìm thấy tab %s_%s trong %s.", asset.Name(), role, asset.Languages[0].Code, book.Title)
		}
	}
	read := 0
	grids, err := client.Read(ctx, book, wanted, func(tab sheets.Tab) {
		read++
		progress.Report(10+read*80/len(wanted), "Đã đọc "+tab.Title)
	}, log)
	if err != nil {
		return nil, err
	}

	progress.Report(92, "Đang so sánh…")
	plan := &Plan{Request: request, Title: book.Title, files: &locale.Plan{Sources: map[string][]byte{},
		Selections: []locale.Selection{{Folder: request.Folder, Paths: paths}}}}
	for _, asset := range assets {
		plan.files.Sources[asset.Path] = asset.Original
	}
	if request.Upload {
		err = plan.compareUpload(ctx, assets, codes, matched, grids)
	} else {
		err = plan.compareDownload(ctx, assets, codes, matched, grids)
	}
	if err == nil {
		err = locale.CheckSelections(plan.files.Selections)
	}
	if err != nil {
		return nil, err
	}
	progress.Report(100, "Đã xem trước")
	return plan, nil
}

func readAssets(ctx context.Context, paths []string) ([]*locale.Asset, []string, error) {
	assets, err := locale.ReadAssets(ctx, paths)
	if err != nil {
		return nil, nil, err
	}
	codes := make([]string, len(assets))
	for i, asset := range assets {
		if codes[i], err = asset.CheckLanguage(); err != nil {
			return nil, nil, err
		}
	}
	return assets, codes, nil
}

// parallel runs work for each index and returns the first error by position.
func parallel(ctx context.Context, n int, work func(i int) error) error {
	errs := make([]error, n)
	var wait sync.WaitGroup
	for i := range n {
		wait.Go(func() { errs[i] = work(i) })
	}
	wait.Wait()
	if err := ctx.Err(); err != nil {
		return err
	}
	for _, err := range errs {
		if err != nil {
			return err
		}
	}
	return nil
}

func (p *Plan) compareUpload(ctx context.Context, assets []*locale.Asset, codes []string, matched []*sheets.Tab, grids map[int][][]string) error {
	uploads, names, exported := make([]*locale.Table, len(assets)), make([]string, len(assets)), make([]int, len(assets))
	err := parallel(ctx, len(assets), func(i int) error {
		asset := assets[i]
		name := ""
		if matched[i] != nil {
			name = matched[i].Title
		} else {
			var err error
			if name, err = locale.CheckTabTitle("upload_" + asset.Languages[0].Code); err != nil {
				return err
			}
		}
		rows := asset.Rows()
		if err := locale.CheckHeader(rows[0], codes[i], asset.Name(), asset.Languages[0].Name); err != nil {
			return err
		}
		table, err := locale.NewTable(name, rows, asset.Name())
		if err != nil {
			return err
		}
		if len(table.Rows) == 0 {
			return fmt.Errorf("%s không có dòng dữ liệu để ghi lên %s.", asset.Name(), name)
		}
		uploads[i], names[i], exported[i] = table, name, len(rows)-1
		return nil
	})
	if err != nil {
		return err
	}
	p.Pairs = make([]Pair, len(assets))
	targets := make([]*sheets.Target, len(assets))
	err = parallel(ctx, len(assets), func(i int) error {
		asset, name := assets[i], names[i]
		target := &sheets.Target{Tab: sheets.Tab{Title: name}, Values: uploads[i].All()}
		pair := Pair{Asset: asset.Name(), Tab: name, Action: "create", Warnings: []string{}}
		before := [][]string{target.Values[0]}
		if tab := matched[i]; tab != nil {
			target.Tab, target.Exists, target.Before = *tab, true, grids[tab.ID]
			pair.Action = "update"
			if rows := sheets.Rows(target.Before); len(rows) > 0 {
				if err := locale.CheckHeader(rows[0], codes[i], name, asset.Languages[0].Name); err != nil {
					return err
				}
				before = rows
			}
			if sheets.Same(target.Before, target.Values) {
				pair.Action = "same"
			}
		}
		stats, err := locale.CompareTables(before, target.Values, len(asset.Terms))
		if err != nil {
			return fmt.Errorf("%s: %w", name, err)
		}
		pair.Stats = stats
		switch count := len(target.Values) - 1; pair.Action {
		case "create":
			pair.Summary = fmt.Sprintf("Tạo tab mới · %d dòng", count)
		case "same":
			pair.Summary = "Nội dung đã khớp, không cần ghi"
		default:
			pair.Summary = fmt.Sprintf("Thay nội dung tab · %d dòng", count)
			if !stats.Changed() {
				pair.Warnings = append(pair.Warnings, "Bản dịch không đổi; chỉ khác thứ tự dòng, cột hoặc dòng trống.")
			}
		}
		if notes := countNotes(before) - countNotes(target.Values); notes > 0 {
			pair.Warnings = append(pair.Warnings, fmt.Sprintf("Bỏ %d Desc đang có trên tab.", notes))
		}
		if removed := exported[i] - len(target.Values) + 1; removed > 0 {
			pair.Warnings = append(pair.Warnings, fmt.Sprintf("Bỏ %d dòng trùng key.", removed))
		}
		p.Pairs[i] = pair
		if pair.Action != "same" {
			targets[i] = target
		}
		return nil
	})
	for _, target := range targets {
		if target != nil {
			p.targets = append(p.targets, target)
		}
	}
	return err
}

func countNotes(rows [][]string) (count int) {
	column := locale.DescColumn(rows[0])
	for _, row := range rows[1:] {
		if column >= 0 && column < len(row) && strings.TrimSpace(row[column]) != "" {
			count++
		}
	}
	return count
}

func (p *Plan) compareDownload(ctx context.Context, assets []*locale.Asset, codes []string, matched []*sheets.Tab, grids map[int][][]string) error {
	p.Pairs = make([]Pair, len(assets))
	changes := make([]*locale.FileChange, len(assets))
	err := parallel(ctx, len(assets), func(i int) error {
		asset, tab := assets[i], matched[i]
		rows := sheets.Rows(grids[tab.ID])
		if len(rows) == 0 {
			return fmt.Errorf("Tab %s trống; không thể ghi vào Unity.", tab.Title)
		}
		if err := locale.CheckHeader(rows[0], codes[i], tab.Title, asset.Languages[0].Name); err != nil {
			return err
		}
		change, err := asset.Import(rows, true, true)
		if err != nil {
			return fmt.Errorf("%s: %w", tab.Title, err)
		}
		p.Pairs[i] = Pair{Asset: asset.Name(), Tab: tab.Title, Action: "update", Summary: fmt.Sprintf("Ghi %d dòng vào file · Desc để trống", len(rows)-1),
			Warnings: append([]string{}, change.Warnings...), Stats: change.Stats}
		if bytes.Equal(change.Before, change.After) {
			p.Pairs[i].Action, p.Pairs[i].Summary = "same", "Nội dung đã khớp, không cần ghi"
		} else {
			changes[i] = change
		}
		return nil
	})
	for _, change := range changes {
		if change != nil {
			p.files.Changes = append(p.files.Changes, change)
		}
	}
	return err
}

// Apply writes the plan. For downloads it returns the backup folder. After an
// error the same plan may be applied again unless IsStale reports true.
func (p *Plan) Apply(ctx context.Context, client *sheets.Client, backups string, progress locale.Progress, log sheets.Logger) (string, error) {
	if p.Changes() == 0 {
		return "", errors.New("Không có thay đổi cần ghi.")
	}
	if !p.Upload {
		return p.files.Apply(backups, progress)
	}
	if err := locale.CheckSelections(p.files.Selections); err != nil {
		return "", err
	}
	if err := locale.CheckSources(p.files.Sources); err != nil {
		return "", err
	}
	progress.Report(0, "Đang kiểm tra lại các tab sắp ghi…")
	book, err := client.Open(ctx, p.Link, log)
	if err == nil {
		err = book.Check(p.targets)
	}
	if err == nil {
		err = client.CheckContent(ctx, book, p.targets, log)
	}
	if err != nil {
		return "", err
	}
	started := false
	err = client.Write(ctx, book, p.targets, p.Option, func() { started = true }, progress.Report, log)
	if err != nil && started {
		names := make([]string, len(p.targets))
		for i, target := range p.targets {
			names[i] = target.Tab.Title
		}
		err = fmt.Errorf("%w\nMột phần thay đổi có thể đã được ghi vào: %s. Bấm ghi lại để hoàn tất.", err, strings.Join(names, ", "))
	}
	if err == nil {
		progress.Report(100, fmt.Sprintf("Đã ghi %d tab.", len(p.targets)))
	}
	return "", err
}
