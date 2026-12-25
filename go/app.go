package main

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"importlocalize/internal/config"
	"importlocalize/internal/locale"
	"importlocalize/internal/pytext"
	"importlocalize/internal/sheets"
	"importlocalize/internal/transfer"
	"importlocalize/internal/update"
)

// host is what the app needs from its window.
type host interface {
	Emit(event string, data any)
	PickFolder(title, start string) (string, error)
	PickFile(title, pattern string) (string, error)
	OpenURL(link string)
	Quit()
}

// App is the interface between the page and the services. Every exported method
// can be called from the page. Only one long task runs at a time.
type App struct {
	host    host
	client  *sheets.Client
	updater *update.Updater
	dir     string

	mu       sync.Mutex
	settings config.Settings
	cancel   context.CancelFunc

	reviews    map[bool]*review // by upload
	fixes      *transfer.FixPlan
	duplicates *locale.DuplicateScan
	lengths    []locale.LengthRow
	mapping    *mappingView
	release    *update.Release
	fresh      string // verified download of release
	backup     string // of the last edit
}

// review is the preview of one direction. It stays readable after it was applied.
type review struct {
	plan    *transfer.Plan
	applied bool
	backup  string
}

func NewApp(dir string, h host) *App {
	a := &App{host: h, dir: dir, settings: config.Load(filepath.Join(dir, "config.json")), reviews: map[bool]*review{},
		updater: update.New(filepath.Join(dir, "updates"))}
	a.client = sheets.NewClient(sheets.NewAuth(dir, h.OpenURL))
	return a
}

func (a *App) log(level, format string, args ...any) {
	a.host.Emit("log", map[string]string{"level": level, "text": fmt.Sprintf(format, args...), "time": time.Now().Format("15:04:05")})
}

func (a *App) progress(percent int, message string) {
	a.host.Emit("progress", map[string]any{"percent": percent, "text": message})
}

func (a *App) info(message string) { a.log("info", "%s", message) }

var errBusy = errors.New("Đang có tác vụ chạy. Chờ hoàn tất hoặc bấm Dừng.")

// task runs one cancellable operation and returns a message the user can act on.
func task[T any](a *App, work func(ctx context.Context) (T, error)) (result T, err error) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	a.mu.Lock()
	if a.cancel != nil {
		a.mu.Unlock()
		return result, errBusy
	}
	a.cancel = cancel
	a.mu.Unlock()
	result, err = work(ctx)
	a.mu.Lock()
	a.cancel = nil
	a.mu.Unlock()
	if errors.Is(err, context.Canceled) {
		err = errors.New("Đã dừng.")
	}
	return result, err
}

func (a *App) Stop() {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.cancel != nil {
		a.cancel()
	}
}

func (a *App) Busy() bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.cancel != nil
}

// ---- state and settings -----------------------------------------------------

type State struct {
	Version     string          `json:"version"`
	Settings    config.Settings `json:"settings"`
	Mapping     string          `json:"mapping"`
	Files       []string        `json:"files"`
	Issues      []string        `json:"issues"`
	ClientReady bool            `json:"clientReady"`
	ClientText  string          `json:"clientText"`
	Repository  string          `json:"repository"`
	SignedIn    bool            `json:"signedIn"`
	Planned     bool            `json:"planned"` // the last preview of this direction is still valid
}

func (a *App) State() State {
	a.mu.Lock()
	defer a.mu.Unlock()
	s := State{Version: config.Version, Settings: a.settings, Mapping: a.settings.Mapping(), Files: []string{}, Issues: []string{},
		Planned: a.review() != nil}
	paths, issues := locale.ScanFolder(a.settings.UnityFolder)
	for _, path := range paths {
		s.Files = append(s.Files, filepath.Base(path))
	}
	s.Issues = append(s.Issues, issues...)
	s.ClientReady, s.SignedIn = a.client.Auth.Status()
	s.ClientText = a.client.Auth.ClientText()
	if s.Repository = a.settings.UpdateRepository; s.Repository == "" {
		s.Repository = update.Repository
	}
	return s
}

// review returns the preview of the current direction. The caller holds the lock.
func (a *App) review() *review { return a.reviews[a.settings.Direction == "upload"] }

// change edits the settings, saves them and drops every review based on the old ones.
func (a *App) change(edit func(s *config.Settings)) (State, error) {
	a.mu.Lock()
	if a.cancel != nil {
		a.mu.Unlock()
		return a.State(), errBusy
	}
	before := a.settings
	edit(&a.settings)
	if a.settings.UnityFolder != before.UnityFolder || a.settings.SheetURL != before.SheetURL {
		a.fixes = nil
	}
	if a.settings.UnityFolder != before.UnityFolder || a.settings.MappingPath != before.MappingPath {
		a.duplicates, a.lengths, a.mapping = nil, nil, nil
	}
	now := a.settings
	if now.SheetURL != before.SheetURL || now.UnityFolder != before.UnityFolder {
		clear(a.reviews)
	} else if now.ValueInputOption != before.ValueInputOption {
		delete(a.reviews, true) // only uploads use them
	}
	err := config.Save(filepath.Join(a.dir, "config.json"), a.settings)
	a.mu.Unlock()
	if err != nil {
		err = fmt.Errorf("Không lưu được cài đặt: %w", err)
	}
	return a.State(), err
}

func (a *App) SetSheet(link string) (State, error) {
	return a.change(func(s *config.Settings) { s.SheetURL = strings.TrimSpace(link) })
}

func (a *App) SetDirection(direction string) (State, error) {
	return a.change(func(s *config.Settings) {
		if direction == "upload" || direction == "download" {
			s.Direction = direction
		}
	})
}

func (a *App) SetOption(option string) (State, error) {
	return a.change(func(s *config.Settings) {
		if option == "RAW" || option == "USER_ENTERED" {
			s.ValueInputOption = option
		}
	})
}

// remember saves a preference that does not affect any review.
func (a *App) remember(edit func(s *config.Settings)) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	edit(&a.settings)
	return config.Save(filepath.Join(a.dir, "config.json"), a.settings)
}

func (a *App) SetAutoUpdate(on bool) error {
	return a.remember(func(s *config.Settings) { s.AutoCheckUpdates = on })
}

func (a *App) SetLogExpanded(on bool) error {
	return a.remember(func(s *config.Settings) { s.LogExpanded = on })
}

func (a *App) SetRepository(text string) (string, error) {
	repository, err := update.NormalizeRepository(text)
	if err == nil {
		err = a.remember(func(s *config.Settings) { s.UpdateRepository = repository })
	}
	return repository, err
}

func (a *App) SetMapping(path string) (State, error) {
	path = strings.Trim(strings.TrimSpace(path), `"`)
	return a.change(func(s *config.Settings) { s.MappingPath = path })
}

func (a *App) SetFolder(folder string) (State, error) {
	folder = strings.Trim(strings.TrimSpace(folder), `"`)
	return a.change(func(s *config.Settings) { s.UnityFolder = folder })
}

func (a *App) ChooseFolder() (State, error) {
	a.mu.Lock()
	start := a.settings.UnityFolder
	a.mu.Unlock()
	folder, err := a.host.PickFolder("Chọn thư mục chứa locale_*.asset", start)
	if err != nil || folder == "" {
		return a.State(), err
	}
	return a.SetFolder(folder)
}

func (a *App) ChooseMapping() (State, error) {
	path, err := a.host.PickFile("Chọn mapping.json", "*.json")
	if err != nil || path == "" {
		return a.State(), err
	}
	return a.change(func(s *config.Settings) { s.MappingPath = path })
}

func (a *App) ChooseClient() (State, error) {
	path, err := a.host.PickFile("Chọn OAuth Client JSON loại Desktop app", "*.json")
	if err == nil && path != "" {
		err = a.client.Auth.InstallClient(path)
	}
	return a.State(), err
}

func (a *App) SignIn() (State, error) {
	_, err := task(a, func(ctx context.Context) (string, error) { return a.client.Auth.Token(ctx, "") })
	return a.State(), err
}

func (a *App) SignOut() (State, error) {
	if a.Busy() {
		return a.State(), errBusy
	}
	err := a.client.Auth.SignOut()
	a.mu.Lock()
	clear(a.reviews) // they belonged to the old account
	a.fixes = nil
	a.mu.Unlock()
	state, saved := a.change(func(*config.Settings) {})
	return state, errors.Join(err, saved)
}

func (a *App) SheetTitle(link string) (string, error) {
	return a.client.Title(context.Background(), link)
}

func (a *App) OpenSheet() error {
	a.mu.Lock()
	link := a.settings.SheetURL
	a.mu.Unlock()
	id, err := sheets.SpreadsheetID(link)
	if err == nil {
		a.host.OpenURL("https://docs.google.com/spreadsheets/d/" + url.PathEscape(id) + "/edit")
	}
	return err
}

func (a *App) OpenBackup() error { return openFolder(a.backup) }

// OpenTransferBackup opens the backup of the last write in this direction.
func (a *App) OpenTransferBackup() error {
	a.mu.Lock()
	defer a.mu.Unlock()
	if r := a.review(); r != nil && r.backup != "" {
		return openFolder(r.backup)
	}
	return errors.New("Chưa có bản sao lưu.")
}

func (a *App) OpenConfigFolder() error { return openFolder(a.dir) }

func openFolder(path string) error {
	if info, err := os.Stat(path); err != nil || !info.IsDir() {
		return errors.New("Không tìm thấy thư mục.")
	}
	return exec.Command("explorer.exe", path).Start()
}

// ---- transfer ---------------------------------------------------------------

type PlanView struct {
	Title   string          `json:"title"`
	Upload  bool            `json:"upload"`
	Changes int             `json:"changes"`
	Pairs   []transfer.Pair `json:"pairs"`
}

func (a *App) Preview() (*PlanView, error) {
	return task(a, func(ctx context.Context) (*PlanView, error) {
		a.mu.Lock()
		s := a.settings
		delete(a.reviews, s.Direction == "upload")
		request := transfer.Request{Upload: s.Direction == "upload", Link: s.SheetURL, Folder: s.UnityFolder, Option: s.ValueInputOption}
		a.mu.Unlock()
		plan, err := transfer.Prepare(ctx, a.client, request, a.progress, a.info)
		if err != nil {
			return nil, err
		}
		a.mu.Lock()
		a.reviews[plan.Upload] = &review{plan: plan}
		a.mu.Unlock()
		return &PlanView{plan.Title, plan.Upload, plan.Changes(), plan.Pairs}, nil
	})
}

type Outcome struct {
	Message string `json:"message"`
	Stale   bool   `json:"stale"` // the preview can no longer be used
	Failed  bool   `json:"failed"`
	Backup  bool   `json:"backup"`
	Path    string `json:"path"` // of the backup
}

func (a *App) Apply() (*Outcome, error) {
	a.mu.Lock()
	current := a.review()
	a.mu.Unlock()
	if current == nil || current.applied {
		return nil, errors.New("Hãy xem trước trước khi ghi.")
	}
	plan := current.plan
	backup, err := task(a, func(ctx context.Context) (string, error) {
		return plan.Apply(ctx, a.client, filepath.Join(a.dir, "unity_backups"), a.progress, a.info)
	})
	if err != nil {
		stale := transfer.IsStale(err)
		if stale {
			a.mu.Lock()
			delete(a.reviews, plan.Upload)
			a.mu.Unlock()
		}
		return &Outcome{Message: err.Error(), Stale: stale, Failed: true}, nil
	}
	a.mu.Lock()
	current.applied, current.backup = true, backup
	if !plan.Upload && plan.Changes() > 0 {
		delete(a.reviews, true) // it compared the assets that were just replaced
	}
	a.mu.Unlock()
	if plan.Upload {
		return &Outcome{Message: fmt.Sprintf("Đã ghi %d tab.", plan.Changes())}, nil
	}
	return &Outcome{Message: fmt.Sprintf("Đã ghi %d asset. Mở lại Unity hoặc Refresh để nạp bản dịch.", plan.Changes()), Backup: true, Path: backup}, nil
}

// Page is one window of a filtered list. Counts describe the unfiltered list.
type Page struct {
	Total  int            `json:"total"`
	Items  any            `json:"items"`
	Counts map[string]int `json:"counts"`
}

func pageOf[T any](items []T, offset int, counts map[string]int) Page {
	offset = min(max(0, offset), len(items))
	return Page{len(items), append([]T{}, items[offset:min(offset+200, len(items))]...), counts}
}

type Filter struct {
	Status string `json:"status"`
	Locale string `json:"locale"`
	File   string `json:"file"`
	Query  string `json:"query"`
	Limit  int    `json:"limit"` // percent, for the length check
	Offset int    `json:"offset"`
}

func (f Filter) matches(texts ...string) bool {
	query := pytext.Fold(pytext.Strip(f.Query))
	return query == "" || slices.ContainsFunc(texts, func(t string) bool { return strings.Contains(pytext.Fold(t), query) })
}

// PairChanges lists the keys of one reviewed pair.
func (a *App) PairChanges(pair int, f Filter) (Page, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	current := a.review()
	if current == nil || pair < 0 || pair >= len(current.plan.Pairs) {
		return Page{}, errors.New("Bản xem trước không còn hiệu lực.")
	}
	found := []locale.KeyChange{}
	for _, change := range current.plan.Pairs[pair].Stats.Details {
		if (f.Status == change.Status || f.Status == "" && change.Status != "unchanged") && f.matches(change.Key) {
			found = append(found, change)
		}
	}
	return pageOf(found, f.Offset, nil), nil
}

// ---- Desc on the spreadsheet ----------------------------------------------------

// DescRequest is a selection of a check. Only findings its filter shows are meant.
type DescRequest struct {
	Kind    string   `json:"kind"` // mapping or length
	Filter  Filter   `json:"filter"`
	Keys    []string `json:"keys"`   // of the mapping check
	Ranges  [][2]int `json:"ranges"` // of the length check: [from, to] in the filtered list
	Locales []string `json:"locales"`
}

func (a *App) findings(r DescRequest) (label string, found []transfer.Finding, err error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if r.Kind == "length" {
		rows, _ := a.filterLengths(r.Filter)
		for _, span := range r.Ranges {
			for i := max(0, span[0]); i <= min(span[1], len(rows)-1); i++ {
				if level := lengthLevel(rows[i], r.Filter.Limit); level == "red" || level == "yellow" {
					found = append(found, transfer.Finding{Key: rows[i].Key, Locale: rows[i].Locale})
				}
			}
		}
		return transfer.TextLength, found, nil
	}
	if a.mapping == nil {
		return "", nil, errors.New("Hãy kiểm tra mapping trước.")
	}
	paths, err := locale.AssetPaths(a.settings.UnityFolder)
	if err != nil || len(paths)+1 != len(a.mapping.sources) || locale.CheckSources(a.mapping.sources) != nil {
		return "", nil, errors.New("Mapping hoặc tệp nguồn đã thay đổi. Hãy kiểm tra lại.")
	}
	chosen, seen := map[string]bool{}, map[transfer.Finding]bool{}
	for _, key := range r.Keys {
		chosen[key] = true
	}
	for _, item := range a.mapping.keys {
		for _, issue := range item.Issues {
			f := transfer.Finding{Key: issue.Key, Locale: issue.Locale}
			if chosen[item.Key] && r.Filter.shows(issue) && !seen[f] {
				seen[f] = true
				found = append(found, f)
			}
		}
	}
	return transfer.WrongMapping, found, nil
}

func (f Filter) shows(i locale.MappingIssue) bool {
	return (f.File == "" || i.File == f.File) && (f.Status == "" || i.Status == f.Status)
}

type LocaleCount struct {
	Locale string `json:"locale"`
	Count  int    `json:"count"`
}

// DescTargets counts the selected findings of each language.
func (a *App) DescTargets(r DescRequest) ([]LocaleCount, error) {
	_, found, err := a.findings(r)
	counts, out := map[string]int{}, []LocaleCount{}
	for _, f := range found {
		counts[f.Locale]++
	}
	for _, code := range slices.Sorted(maps.Keys(counts)) {
		out = append(out, LocaleCount{code, counts[code]})
	}
	return out, err
}

// SendDesc labels the selected findings on the upload_ tabs of the chosen languages.
func (a *App) SendDesc(r DescRequest) (string, error) {
	label, found, err := a.findings(r)
	if err != nil {
		return "", err
	}
	found = slices.DeleteFunc(found, func(f transfer.Finding) bool { return !slices.Contains(r.Locales, f.Locale) })
	return task(a, func(ctx context.Context) (string, error) {
		a.mu.Lock()
		link := a.settings.SheetURL
		delete(a.reviews, true) // the tabs are about to change
		a.fixes = nil
		a.mu.Unlock()
		return transfer.SendDesc(ctx, a.client, link, label, found, a.progress, a.info)
	})
}

// ---- length check ---------------------------------------------------------------

func (a *App) folder() (string, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.settings.UnityFolder == "" {
		return "", errors.New("Chọn thư mục Unity locale trước.")
	}
	return a.settings.UnityFolder, nil
}

func (a *App) CheckLengths() (int, error) {
	return task(a, func(ctx context.Context) (int, error) {
		folder, err := a.folder()
		if err != nil {
			return 0, err
		}
		rows, err := locale.AuditLengths(ctx, folder)
		if err != nil {
			return 0, err
		}
		a.mu.Lock()
		defer a.mu.Unlock()
		a.lengths = rows
		return len(rows), nil
	})
}

type LengthItem struct {
	locale.LengthRow
	Level string `json:"level"`
}

var lengthLevels = []string{"red", "yellow", "green", "unknown"}

func lengthLevel(r *locale.LengthRow, limit int) string {
	switch {
	case r.Problem != "":
		return "unknown"
	case r.Translated <= r.Original:
		return "green"
	case r.Translated*100 <= r.Original*limit:
		return "yellow"
	}
	return "red"
}

// filterLengths lists the longest level first.
func (a *App) filterLengths(f Filter) ([]*locale.LengthRow, map[string]int) {
	groups, counts, found := map[string][]*locale.LengthRow{}, map[string]int{}, []*locale.LengthRow{}
	for i := range a.lengths {
		row := &a.lengths[i]
		if (f.Locale == "" || row.Locale == f.Locale) && f.matches(row.Key, row.English, row.Translation) {
			level := lengthLevel(row, f.Limit)
			groups[level] = append(groups[level], row)
		}
	}
	for _, level := range lengthLevels {
		counts[level] = len(groups[level])
		if f.Status == "" || f.Status == level {
			found = append(found, groups[level]...)
		}
	}
	return found, counts
}

func (a *App) Lengths(f Filter) Page {
	a.mu.Lock()
	defer a.mu.Unlock()
	found, counts := a.filterLengths(f)
	items := []LengthItem{}
	offset := min(max(0, f.Offset), len(found))
	for _, row := range found[offset:min(offset+200, len(found))] {
		items = append(items, LengthItem{*row, lengthLevel(row, f.Limit)})
	}
	return Page{len(found), items, counts}
}

func (a *App) LengthLocales() []string {
	a.mu.Lock()
	defer a.mu.Unlock()
	seen := map[string]bool{}
	for i := range a.lengths {
		seen[a.lengths[i].Locale] = true
	}
	return append([]string{}, slices.Sorted(maps.Keys(seen))...)
}

// ---- mapping check ---------------------------------------------------------------

// Reference is one occurrence of a key in an asset.
type Reference struct {
	Locale   string `json:"locale"`
	Position int    `json:"position"`
	Text     string `json:"text"`
}

type mappingKey struct {
	Key    string                `json:"key"`
	Status string                `json:"status"`
	Issues []locale.MappingIssue `json:"issues"`
	Refs   [][]Reference         `json:"refs"` // per file
}

type MappingFile struct {
	Name   string `json:"name"`
	Path   string `json:"path"`
	Wrong  int    `json:"wrong"`
	Review int    `json:"review"`
	Error  string `json:"error"`
}

type mappingView struct {
	keys    []mappingKey
	sources map[string][]byte
	report  *locale.MappingReport
}

type MappingSummary struct {
	Files     []MappingFile `json:"files"`
	Checked   int           `json:"checked"`
	Unmapped  int           `json:"unmapped"`
	WrongKeys int           `json:"wrongKeys"`
	Reviews   int           `json:"reviews"`
	Keys      int           `json:"keys"`
}

func (a *App) CheckMapping() (*MappingSummary, error) {
	return task(a, func(ctx context.Context) (*MappingSummary, error) {
		folder, err := a.folder()
		if err != nil {
			return nil, err
		}
		a.mu.Lock()
		path := a.settings.Mapping()
		a.mapping = nil
		a.mu.Unlock()
		if path == "" {
			return nil, errors.New("Chọn mapping.json trước khi kiểm tra.")
		}
		paths, err := locale.AssetPaths(folder)
		if err != nil {
			return nil, err
		}
		view := &mappingView{sources: map[string][]byte{}}
		if view.sources[path], err = os.ReadFile(path); err != nil {
			return nil, fmt.Errorf("Không đọc được mapping: %w", err)
		}
		a.progress(0, "Đang đọc asset…")
		assets, err := locale.ReadAssets(ctx, paths)
		if err != nil {
			return nil, err
		}
		for _, asset := range assets {
			view.sources[asset.Path] = asset.Original
		}
		if view.report, err = locale.AuditMapping(ctx, path, assets, a.progress); err != nil {
			return nil, err
		}
		if err := locale.CheckSources(view.sources); err != nil {
			return nil, err
		}
		summary := &MappingSummary{Checked: view.report.Checked, Unmapped: view.report.Unmapped}
		fileAt := map[string]int{}
		for i, asset := range assets {
			fileAt[asset.Name()] = i
			summary.Files = append(summary.Files, MappingFile{Name: asset.Name(), Path: asset.Path, Error: view.report.Errors[asset.Name()]})
		}
		at := map[string]int{}
		for _, issue := range view.report.Issues {
			i, seen := at[issue.Key]
			if !seen {
				i = len(view.keys)
				at[issue.Key] = i
				view.keys = append(view.keys, mappingKey{Key: issue.Key, Status: "review", Refs: make([][]Reference, len(assets))})
			}
			key, file := &view.keys[i], &summary.Files[fileAt[issue.File]]
			key.Issues = append(key.Issues, issue)
			if issue.Status == "wrong" {
				key.Status = "wrong"
				file.Wrong++
			} else {
				file.Review++
				summary.Reviews++
			}
		}
		locales := view.report.Locales()
		for n, asset := range assets {
			for position := range asset.Terms {
				term := &asset.Terms[position]
				if i, found := at[term.Key]; found {
					for l, text := range term.Texts {
						code := locales[asset.Name()]
						if code == "" {
							code = asset.Languages[l].Code
						}
						view.keys[i].Refs[n] = append(view.keys[i].Refs[n], Reference{code, position + 1, text})
					}
				}
			}
		}
		for i := range view.keys {
			if view.keys[i].Status == "wrong" {
				summary.WrongKeys++
			}
		}
		summary.Keys = len(view.keys)
		a.mu.Lock()
		a.mapping = view
		a.mu.Unlock()
		return summary, nil
	})
}

func (a *App) filterMapping(f Filter) []mappingKey {
	found := []mappingKey{}
	if a.mapping == nil {
		return found
	}
	for _, item := range a.mapping.keys {
		match := slices.ContainsFunc(item.Issues, func(i locale.MappingIssue) bool {
			return f.shows(i)
		})
		if !match {
			continue
		}
		var texts []string
		for _, i := range item.Issues {
			texts = append(texts, i.Key, i.Source, i.Actual, i.Expected, i.Reason)
		}
		for _, refs := range item.Refs {
			for _, ref := range refs {
				texts = append(texts, ref.Text)
			}
		}
		if f.matches(texts...) {
			found = append(found, item)
		}
	}
	return found
}

func (a *App) Mapping(f Filter) Page {
	a.mu.Lock()
	defer a.mu.Unlock()
	return pageOf(a.filterMapping(f), f.Offset, nil)
}

// MappingKeys lists every key the filter shows.
func (a *App) MappingKeys(f Filter) []string {
	a.mu.Lock()
	defer a.mu.Unlock()
	keys := []string{}
	for _, item := range a.filterMapping(f) {
		keys = append(keys, item.Key)
	}
	return keys
}

// ---- edits of local assets ---------------------------------------------------------

func (a *App) CheckDuplicates() ([]locale.DuplicateGroup, error) {
	return task(a, func(ctx context.Context) ([]locale.DuplicateGroup, error) {
		folder, err := a.folder()
		if err != nil {
			return nil, err
		}
		scan, err := locale.ScanDuplicates(ctx, folder)
		if err != nil {
			return nil, err
		}
		a.mu.Lock()
		a.duplicates = scan
		a.mu.Unlock()
		return scan.Groups, nil
	})
}

func (a *App) CleanDuplicates(choices map[int]int) (*Outcome, error) {
	a.mu.Lock()
	scan := a.duplicates
	a.mu.Unlock()
	if scan == nil {
		return nil, errors.New("Hãy quét key trùng trước.")
	}
	plan, err := scan.Clean(choices)
	if err != nil {
		return nil, err
	}
	return a.edit("Xóa key trùng", plan)
}

// edit writes reviewed changes and forgets every review of the previous files.
func (a *App) edit(name string, plan *locale.Plan) (*Outcome, error) {
	backup, err := task(a, func(context.Context) (string, error) {
		return plan.Apply(filepath.Join(a.dir, "unity_backups"), a.progress)
	})
	a.mu.Lock()
	clear(a.reviews)
	a.fixes = nil
	a.duplicates, a.lengths, a.mapping = nil, nil, nil
	a.mu.Unlock()
	if err != nil {
		return nil, err
	}
	a.backup = backup
	return &Outcome{Message: fmt.Sprintf("%s: đã ghi %d asset.", name, len(plan.Changes)), Backup: true, Path: backup}, nil
}

// ---- fixes from a file --------------------------------------------------------

type FixSource struct {
	Path  string `json:"path"`
	Stamp string `json:"stamp"` // changes with the file; empty while it does not exist
}

func (a *App) fixPath() string {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.settings.FixFile != "" {
		return a.settings.FixFile
	}
	home, _ := os.UserHomeDir()
	if folder := filepath.Join(home, "Documents"); isFolder(folder) {
		home = folder
	}
	return filepath.Join(home, "ban_sua_locale.csv")
}

func isFolder(path string) bool {
	info, err := os.Stat(path)
	return err == nil && info.IsDir()
}

func (a *App) FixFile() FixSource {
	source := FixSource{Path: a.fixPath()}
	if info, err := os.Stat(source.Path); err == nil && info.Mode().IsRegular() {
		source.Stamp = fmt.Sprintf("%d-%d", info.ModTime().UnixNano(), info.Size())
	}
	return source
}

func (a *App) SetFixFile(path string) (FixSource, error) {
	path = strings.Trim(strings.TrimSpace(path), `"`)
	var err error
	if path != "" && !filepath.IsAbs(path) {
		err = errors.New("Nhập đường dẫn đầy đủ của file bản sửa.")
	} else {
		err = a.remember(func(s *config.Settings) { s.FixFile = path })
	}
	return a.FixFile(), err
}

func (a *App) ChooseFixFile() (FixSource, error) {
	path, err := a.host.PickFile("Chọn file bản sửa", "*.csv;*.tsv;*.json")
	if err != nil || path == "" {
		return a.FixFile(), err
	}
	return a.SetFixFile(path)
}

type FixView struct {
	Title     string         `json:"title"`
	Counts    map[string]int `json:"counts"`
	Languages []string       `json:"languages"`
}

// CompareFixes reads the file again and compares it with Unity or the spreadsheet.
func (a *App) CompareFixes(upload bool) (*FixView, error) {
	return task(a, func(ctx context.Context) (*FixView, error) {
		path := a.fixPath()
		a.mu.Lock()
		old, s := a.fixes, a.settings
		a.fixes = nil
		a.mu.Unlock()
		fixes, err := locale.ReadFixes(path)
		if err != nil {
			return nil, err
		}
		plan, err := transfer.PrepareFixes(ctx, a.client, transfer.Request{Upload: upload, Link: s.SheetURL, Folder: s.UnityFolder}, fixes, a.progress, a.info)
		if err != nil {
			return nil, err
		}
		plan.Keep(old)
		a.mu.Lock()
		a.fixes = plan
		a.mu.Unlock()
		view := &FixView{Title: plan.Title, Counts: map[string]int{}, Languages: []string{}}
		for i := range plan.Items {
			item := &plan.Items[i]
			view.Counts[item.Status]++
			if item.Warning {
				view.Counts["warning"]++
			}
			if !slices.Contains(view.Languages, item.Language) {
				view.Languages = append(view.Languages, item.Language)
			}
		}
		slices.Sort(view.Languages)
		return view, nil
	})
}

func (a *App) filterFixes(f Filter) (found []*transfer.FixItem) {
	if a.fixes == nil {
		return nil
	}
	for i := range a.fixes.Items {
		item := &a.fixes.Items[i]
		kind := f.Status == "" || f.Status == item.Status || f.Status == "warning" && item.Warning || f.Status == "accepted" && item.Accepted
		if kind && (f.Locale == "" || f.Locale == item.Language) && f.matches(item.Key, item.Reason, item.Note, text(item.Before), text(item.After)) {
			found = append(found, item)
		}
	}
	rank := func(item *transfer.FixItem) int { // what needs a decision comes first
		switch {
		case item.Warning:
			return 0
		case item.Applicable():
			return 1
		case item.Status == "error":
			return 2
		}
		return 3
	}
	slices.SortStableFunc(found, func(x, y *transfer.FixItem) int { return rank(x) - rank(y) })
	return found
}

func text(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}

func (a *App) Fixes(f Filter) Page {
	a.mu.Lock()
	defer a.mu.Unlock()
	page := pageOf(a.filterFixes(f), f.Offset, map[string]int{})
	// Copies: the page is encoded after the lock is released.
	items := []transfer.FixItem{}
	for _, item := range page.Items.([]*transfer.FixItem) {
		items = append(items, *item)
	}
	page.Items = items
	if a.fixes != nil {
		page.Counts["accepted"], page.Counts["places"] = a.fixes.Accepted()
	}
	return page
}

// AcceptFix ticks one proposal, AcceptFixes every proposal that matches the filter.
func (a *App) AcceptFix(index int, on bool) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.fixes == nil || index < 0 || index >= len(a.fixes.Items) {
		return errors.New("Bản đối chiếu không còn hiệu lực.")
	}
	return a.accept([]*transfer.FixItem{&a.fixes.Items[index]}, on)
}

func (a *App) AcceptFixes(f Filter, on bool) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.accept(a.filterFixes(f), on)
}

func (a *App) accept(items []*transfer.FixItem, on bool) error {
	if a.cancel != nil {
		return errBusy
	}
	for _, item := range items {
		item.Accepted = on && item.Applicable()
	}
	return nil
}

func (a *App) ApplyFixes() (*Outcome, error) {
	a.mu.Lock()
	plan := a.fixes
	a.mu.Unlock()
	if plan == nil {
		return nil, errors.New("Hãy đối chiếu trước khi áp dụng.")
	}
	items, places := plan.Accepted()
	backup, err := task(a, func(ctx context.Context) (string, error) {
		return plan.Apply(ctx, a.client, filepath.Join(a.dir, "unity_backups"), a.progress, a.info)
	})
	if err != nil {
		return &Outcome{Message: err.Error(), Stale: transfer.IsStale(err), Failed: true}, nil
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	clear(a.reviews)
	// a.fixes stays, so the next comparison remembers what was left out. It cannot be
	// applied twice: the target no longer has the reviewed content.
	if plan.Upload {
		return &Outcome{Message: fmt.Sprintf("Đã ghi %d bản sửa vào %d tab upload của %s.", items, places, plan.Title)}, nil
	}
	a.duplicates, a.lengths, a.mapping = nil, nil, nil
	a.backup = backup
	return &Outcome{Message: fmt.Sprintf("Đã ghi %d bản sửa vào %d asset. Mở lại Unity hoặc Refresh để nạp bản dịch.", items, places), Backup: true, Path: backup}, nil
}

// ---- updates -------------------------------------------------------------------------

func (a *App) CheckUpdate() (*update.Release, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	a.mu.Lock()
	repository := a.settings.UpdateRepository
	a.release, a.fresh = nil, ""
	a.mu.Unlock()
	release, err := a.updater.Latest(ctx, repository, config.Version)
	if err != nil {
		return nil, err
	}
	a.mu.Lock()
	a.release = release
	a.mu.Unlock()
	return release, nil
}

func (a *App) OpenRelease() {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.release != nil && strings.HasPrefix(a.release.Page, "https://github.com/") {
		a.host.OpenURL(a.release.Page)
	}
}

// DownloadUpdate fetches and verifies the new version without installing it.
func (a *App) DownloadUpdate() error {
	a.mu.Lock()
	release := a.release
	a.mu.Unlock()
	if release == nil || !release.Newer {
		return errors.New("Chưa có bản mới để cài.")
	}
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	if !strings.EqualFold(filepath.Base(exe), update.ExeName) {
		return errors.New("Tính năng tự cài chỉ hoạt động trong bản Import_Localize.exe đã build.")
	}
	fresh, err := task(a, func(ctx context.Context) (string, error) {
		return a.updater.Download(ctx, release, a.progress)
	})
	a.mu.Lock()
	a.fresh = fresh
	a.mu.Unlock()
	return err
}

// InstallUpdate replaces this executable and starts the new version.
func (a *App) InstallUpdate() error {
	a.mu.Lock()
	fresh := a.fresh
	a.mu.Unlock()
	exe, err := os.Executable()
	if err == nil && fresh == "" {
		err = errors.New("Hãy tải bản cập nhật trước.")
	}
	if err != nil {
		return err
	}
	if _, err = task(a, func(context.Context) (string, error) { return "", update.Install(fresh, exe) }); err != nil {
		return err
	}
	if err := exec.Command(exe).Start(); err != nil {
		return fmt.Errorf("Đã cài bản mới. Hãy tự mở lại app: %w", err)
	}
	a.host.Quit()
	return nil
}
