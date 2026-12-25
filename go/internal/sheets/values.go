package sheets

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math/rand/v2"
	"net/http"
	"strings"
	"sync"
	"unicode"

	"importlocalize/internal/pytext"
)

const (
	tabsPerRead  = 4
	readers      = 3 // parallel read requests, well under the 60 per minute quota
	bodyLimit    = 1_500_000
	rowsPerBlock = 2500
	clearBatch   = 25
)

// Read returns the displayed cells of each tab. Trailing empty cells are omitted.
func (c *Client) Read(ctx context.Context, book *Book, tabs []Tab, done func(tab Tab), log Logger) (map[int][][]string, error) {
	ctx, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)
	result := map[int][][]string{}
	var lock sync.Mutex
	var wait sync.WaitGroup
	slots := make(chan struct{}, readers)
	for start := 0; start < len(tabs); start += tabsPerRead {
		group := tabs[start:min(start+tabsPerRead, len(tabs))]
		wait.Go(func() {
			slots <- struct{}{}
			defer func() { <-slots }()
			grids, err := c.readGroup(ctx, book, group, log)
			if err != nil {
				cancel(err)
				return
			}
			lock.Lock()
			defer lock.Unlock()
			for _, tab := range group {
				result[tab.ID] = grids[tab.ID]
				if done != nil {
					done(tab)
				}
			}
		})
	}
	wait.Wait()
	if ctx.Err() != nil {
		return nil, context.Cause(ctx)
	}
	return result, nil
}

func (c *Client) readGroup(ctx context.Context, book *Book, tabs []Tab, log Logger) (map[int][][]string, error) {
	type gridRange struct {
		SheetID int `json:"sheetId"`
	}
	type filter struct {
		Range *gridRange `json:"gridRange"`
	}
	request := struct {
		Filters   []filter `json:"dataFilters"`
		Dimension string   `json:"majorDimension"`
		Render    string   `json:"valueRenderOption"`
	}{Dimension: "ROWS", Render: "FORMATTED_VALUE"}
	wanted, names := map[int]bool{}, make([]string, len(tabs))
	for i, tab := range tabs {
		request.Filters = append(request.Filters, filter{&gridRange{tab.ID}})
		wanted[tab.ID], names[i] = true, tab.Title
	}
	body, err := json.Marshal(request)
	if err != nil {
		return nil, err
	}
	var reply struct {
		Ranges []struct {
			Filters []filter `json:"dataFilters"`
			Value   *struct {
				Values [][]any `json:"values"`
			} `json:"valueRange"`
		} `json:"valueRanges"`
	}
	if err := c.call(ctx, http.MethodPost, c.SheetsURL+book.ID+"/values:batchGetByDataFilter",
		"Đọc "+strings.Join(names, ", "), body, &reply, false, log); err != nil {
		return nil, err
	}
	out := map[int][][]string{}
	for _, match := range reply.Ranges {
		if len(match.Filters) != 1 || match.Filters[0].Range == nil || match.Value == nil {
			return nil, errors.New("Google trả về phạm vi không khớp với các tab đã chọn.")
		}
		id := match.Filters[0].Range.SheetID
		if _, repeated := out[id]; repeated || !wanted[id] {
			return nil, errors.New("Google trả về tab trùng hoặc ngoài danh sách cần xem trước.")
		}
		grid := make([][]string, len(match.Value.Values))
		for i, row := range match.Value.Values {
			grid[i] = make([]string, len(row))
			for j, value := range row {
				switch value := value.(type) {
				case string:
					grid[i][j] = value
				case bool:
					grid[i][j] = strings.ToUpper(fmt.Sprint(value))
				case nil:
				default:
					grid[i][j] = fmt.Sprint(value)
				}
			}
		}
		out[id] = grid
	}
	if len(out) != len(wanted) {
		return nil, errors.New("Google chưa trả đủ tab để xem trước. Hãy thử lại.")
	}
	return out, nil
}

// Rows prepares a grid for comparison: unified line breaks, no blank rows, full width.
func Rows(grid [][]string) [][]string {
	var rows [][]string
	for _, source := range grid {
		row, blank := make([]string, len(source)), true
		for i, value := range source {
			row[i] = strings.ReplaceAll(strings.ReplaceAll(value, "\r\n", "\n"), "\r", "\n")
			blank = blank && value == ""
		}
		if blank {
			continue
		}
		for len(rows) > 0 && len(row) < len(rows[0]) {
			row = append(row, "")
		}
		rows = append(rows, row)
	}
	return rows
}

func cell(grid [][]string, row, column int) string {
	if row < len(grid) && column < len(grid[row]) {
		return grid[row][column]
	}
	return ""
}

func everyCell(grid [][]string, others [][][]string, ok func(row, column int, value string) bool) bool {
	rows := len(grid)
	for _, other := range others {
		rows = max(rows, len(other))
	}
	for r := range rows {
		columns := 0
		for _, g := range append(others, grid) {
			if r < len(g) {
				columns = max(columns, len(g[r]))
			}
		}
		for col := range columns {
			if !ok(r, col, cell(grid, r, col)) {
				return false
			}
		}
	}
	return true
}

// Same compares two grids cell by cell, ignoring omitted trailing empty cells.
func Same(a, b [][]string) bool {
	return everyCell(a, [][][]string{b}, func(r, c int, v string) bool { return v == cell(b, r, c) })
}

// Target is one tab to replace. Before is what the user reviewed.
type Target struct {
	Tab       Tab // ID is meaningful only when Exists
	Exists    bool
	Before    [][]string
	Values    [][]string
	Attempted bool // a write may already have reached the tab
}

// StillReviewed reports whether a tab holds only reviewed content. After an
// interrupted write each cell may already have its new value.
func (t *Target) StillReviewed(now [][]string) bool {
	if !t.Attempted {
		return Same(t.Before, now)
	}
	return everyCell(now, [][][]string{t.Before, t.Values}, func(r, c int, v string) bool {
		return v == cell(t.Before, r, c) || v == cell(t.Values, r, c)
	})
}

func quoteTitle(title string) string { return "'" + strings.ReplaceAll(title, "'", "''") + "'" }

func columnName(n int) string { // 1-based
	name := ""
	for ; n > 0; n = (n - 1) / 26 {
		name = string(rune('A'+(n-1)%26)) + name
	}
	return name
}

// jsonText encodes like the browser: no escaping of <, > and &.
func jsonText(value any) []byte {
	var b bytes.Buffer
	encoder := json.NewEncoder(&b)
	encoder.SetEscapeHTML(false)
	if err := encoder.Encode(value); err != nil {
		panic(err) // only strings and numbers are encoded here
	}
	return bytes.TrimRight(b.Bytes(), "\n")
}

type writeBatch struct {
	body    []byte
	targets []*Target
}

func prepareValue(value, option string) string {
	if option == "USER_ENTERED" {
		if text := pytext.Strip(value); len(text) > 1 && text[0] == '0' && strings.IndexFunc(text, func(r rune) bool { return !unicode.IsDigit(r) }) < 0 {
			return "'" + text
		}
	}
	return value
}

// writeBatches packs rows into requests by the exact size sent on the wire.
func writeBatches(targets []*Target, option string, limit int) ([]writeBatch, error) {
	prefix := []byte(`{"valueInputOption":"` + option + `","data":[`)
	var out []writeBatch
	var blocks [][]byte // finished ranges of the current request
	var owners []*Target
	size := 0
	flush := func() {
		if blocks != nil {
			body := append(bytes.Clone(prefix), bytes.Join(blocks, []byte(","))...)
			out = append(out, writeBatch{append(body, "]}"...), owners})
		}
		blocks, owners, size = nil, nil, len(prefix)+2
	}
	flush()
	for _, target := range targets {
		width := 0
		for _, row := range target.Values {
			width = max(width, len(row))
		}
		if width == 0 {
			continue
		}
		const overhead = 500 // range, title and punctuation of one block
		var rows [][]byte
		first := 1
		shut := func() {
			if rows == nil {
				return
			}
			address := fmt.Sprintf("%s!A%d:%s%d", quoteTitle(target.Tab.Title), first, columnName(width), first+len(rows)-1)
			block := append([]byte(`{"range":`), jsonText(address)...)
			block = append(append(append(block, `,"values":[`...), bytes.Join(rows, []byte(","))...), "]}"...)
			blocks = append(blocks, block)
			if len(owners) == 0 || owners[len(owners)-1] != target {
				owners = append(owners, target)
			}
			first, rows = first+len(rows), nil
			size += overhead
		}
		for i, source := range target.Values {
			row := make([]string, width) // empty cells must erase the previous content
			for j, value := range source {
				row[j] = prepareValue(value, option)
			}
			data := jsonText(row)
			if len(prefix)+2+2*overhead+len(data) > limit {
				return nil, fmt.Errorf("%s, dòng %d vượt giới hạn %d byte của một lần ghi.", target.Tab.Title, i+1, limit)
			}
			if len(rows) == rowsPerBlock {
				shut()
			}
			if size+overhead+len(data)+1 > limit {
				shut()
				flush()
			}
			rows = append(rows, data)
			size += len(data) + 1
		}
		shut()
	}
	flush()
	return out, nil
}

// structure lists what must change before values fit, given the live tabs.
func structure(targets []*Target, live map[string]Tab) (requests []any) {
	for _, target := range targets {
		rows, columns := max(1, len(target.Values)), 1
		for _, row := range target.Values {
			columns = max(columns, len(row))
		}
		tab, exists := live[pytext.Fold(target.Tab.Title)]
		if !exists {
			requests = append(requests, map[string]any{"addSheet": map[string]any{"properties": map[string]any{
				"sheetId": target.Tab.ID, "title": target.Tab.Title,
				"gridProperties": map[string]int{"rowCount": max(100, rows), "columnCount": max(10, columns), "frozenRowCount": 1}}}})
			continue
		}
		grid, fields := map[string]int{}, []string{}
		change := func(name string, now, want int, needed bool) {
			if needed && now != want {
				grid[name] = want
				fields = append(fields, "gridProperties."+name)
			}
		}
		change("rowCount", tab.Rows, rows, rows > tab.Rows)
		change("columnCount", tab.Columns, columns, columns > tab.Columns)
		change("frozenRowCount", tab.Frozen, 1, true)
		if len(fields) > 0 {
			requests = append(requests, map[string]any{"updateSheetProperties": map[string]any{
				"properties": map[string]any{"sheetId": tab.ID, "gridProperties": grid}, "fields": strings.Join(fields, ",")}})
		}
	}
	return requests
}

func (t Tab) key() string { return pytext.Fold(t.Title) }

func (b *Book) byTitle() map[string]Tab {
	out := map[string]Tab{}
	for _, tab := range b.Tabs {
		out[pytext.Fold(tab.Title)] = tab
	}
	return out
}

// Check verifies that every target is still the tab the user reviewed. A tab that is
// yet to be created may still be missing, even after an interrupted attempt.
func (b *Book) Check(targets []*Target) error {
	live := b.byTitle()
	for _, target := range targets {
		tab, exists := live[pytext.Fold(target.Tab.Title)]
		if !exists && !target.Exists {
			continue
		}
		if !exists || tab.ID != target.Tab.ID || tab.Title != target.Tab.Title {
			return &ChangedError{fmt.Sprintf("Tab %s đã thay đổi. Hãy xem trước lại.", target.Tab.Title)}
		}
	}
	return nil
}

// ChangedError means the spreadsheet no longer matches the preview.
type ChangedError struct{ Msg string }

func (e *ChangedError) Error() string { return e.Msg }

// CheckContent re-reads the targets and fails if somebody edited them after the preview.
func (c *Client) CheckContent(ctx context.Context, book *Book, targets []*Target, log Logger) error {
	live := book.byTitle()
	var tabs []Tab
	for _, target := range targets {
		if tab, exists := live[pytext.Fold(target.Tab.Title)]; exists {
			tabs = append(tabs, tab)
		}
	}
	grids, err := c.Read(ctx, book, tabs, nil, log)
	if err != nil {
		return err
	}
	for _, target := range targets {
		if grid, read := grids[target.Tab.ID]; read && !target.StillReviewed(grid) {
			return &ChangedError{fmt.Sprintf("Nội dung tab %s đã được sửa sau khi xem trước. Hãy xem trước lại.", target.Tab.Title)}
		}
	}
	return nil
}

// Write replaces the targets: grow or create tabs, write values, then clear the surplus.
// book must have been read immediately before. started is called before the first change.
func (c *Client) Write(ctx context.Context, book *Book, targets []*Target, option string, started func(),
	progress func(percent int, message string), log Logger) error {
	used := map[int]bool{0: true}
	for _, tab := range book.Tabs {
		used[tab.ID] = true
	}
	for _, target := range targets {
		if !target.Exists && !target.Attempted {
			for used[target.Tab.ID] {
				target.Tab.ID = 1 + rand.IntN(1<<31-2)
			}
			used[target.Tab.ID] = true
		}
	}
	batches, err := writeBatches(targets, option, bodyLimit)
	if err != nil {
		return err
	}
	progress(2, "Đang chuẩn bị các tab đích")
	if err := c.prepareTabs(ctx, book, targets, started, log); err != nil {
		return err
	}
	for i, batch := range batches {
		names := make([]string, len(batch.targets))
		for j, target := range batch.targets {
			target.Attempted = true
			names[j] = target.Tab.Title
		}
		action := fmt.Sprintf("Ghi gói %d/%d", i+1, len(batches))
		message := fmt.Sprintf("%s · %s · %.1f KB", action, strings.Join(names, ", "), float64(len(batch.body))/1000)
		progress(10+i*85/len(batches), message)
		started()
		if err := c.call(ctx, http.MethodPost, c.SheetsURL+book.ID+"/values:batchUpdate", action, batch.body, nil, true, log); err != nil {
			return err
		}
	}
	// Only erase surplus cells once every replacement has succeeded.
	var surplus []string
	live := book.byTitle()
	for _, target := range targets {
		tab, exists := live[pytext.Fold(target.Tab.Title)]
		if !exists {
			continue
		}
		if len(target.Values) < tab.Rows {
			surplus = append(surplus, fmt.Sprintf("%s!%d:%d", quoteTitle(tab.Title), len(target.Values)+1, tab.Rows))
		}
		if width := len(target.Values[0]); width < tab.Columns {
			surplus = append(surplus, fmt.Sprintf("%s!%s:%s", quoteTitle(tab.Title), columnName(width+1), columnName(tab.Columns)))
		}
	}
	for start := 0; start < len(surplus); start += clearBatch {
		progress(96, "Đang dọn các dòng và cột dư")
		body := jsonText(map[string]any{"ranges": surplus[start:min(start+clearBatch, len(surplus))]})
		if err := c.call(ctx, http.MethodPost, c.SheetsURL+book.ID+"/values:batchClear", "Dọn dòng và cột dư", body, nil, true, log); err != nil {
			return err
		}
	}
	return nil
}

// prepareTabs never repeats addSheet blindly. After an uncertain result it reads
// the tab list again and sends only what is still missing.
func (c *Client) prepareTabs(ctx context.Context, book *Book, targets []*Target, started func(), log Logger) error {
	for attempt := 1; ; attempt++ {
		if err := ctx.Err(); err != nil {
			return err
		}
		requests := structure(targets, book.byTitle())
		if len(requests) == 0 {
			return nil
		}
		started()
		live := book.byTitle()
		for _, target := range targets {
			if _, exists := live[pytext.Fold(target.Tab.Title)]; !exists {
				target.Attempted = true
			}
		}
		err := c.attempt(ctx, http.MethodPost, c.SheetsURL+book.ID+":batchUpdate", "Chuẩn bị tab", jsonText(map[string]any{"requests": requests}), nil, true)
		if err == nil {
			// A new or enlarged tab has no surplus content to clear beyond the old size.
			return nil
		}
		if !transient(err) || attempt == attempts {
			return err
		}
		log.printf("%v Đang đọc lại danh sách tab rồi tiếp tục.", err)
		if err := c.Wait(ctx, backoff(attempt, err)); err != nil {
			return err
		}
		fresh, err := c.metadata(ctx, book.ID, log)
		if err != nil {
			return err
		}
		*book = *fresh
	}
}
