package sheets

import (
	"context"
	"fmt"
	"net/http"
	"slices"
)

// Patch changes single cells and rows of one tab and leaves everything else alone,
// including formulas and formats. Rows and columns are counted from 0.
type Patch struct {
	Tab    Tab
	Before [][]string // what the user reviewed
	Cells  []CellEdit
	Append [][]string
	Delete []int
}

type CellEdit struct {
	Row, Column int
	Text        string
}

func (p *Patch) after() [][]string {
	out := make([][]string, len(p.Before))
	for i, row := range p.Before {
		out[i] = slices.Clone(row)
	}
	for _, edit := range p.Cells {
		for len(out[edit.Row]) <= edit.Column {
			out[edit.Row] = append(out[edit.Row], "")
		}
		out[edit.Row][edit.Column] = edit.Text
	}
	out = append(out, p.Append...)
	for _, row := range p.deletions() {
		out = slices.Delete(out, row, row+1)
	}
	return out
}

// deletions go from the bottom up, so earlier row numbers stay valid.
func (p *Patch) deletions() []int {
	rows := slices.Clone(p.Delete)
	slices.Sort(rows)
	slices.Reverse(rows)
	return rows
}

func (p *Patch) requests() (out []any) {
	type object = map[string]any
	update := func(row, column int, lines [][]string) {
		rows := make([]object, len(lines))
		for i, line := range lines {
			values := make([]object, len(line))
			for j, text := range line {
				values[j] = object{}
				if text != "" {
					values[j]["userEnteredValue"] = object{"stringValue": text}
				}
			}
			rows[i] = object{"values": values}
		}
		out = append(out, object{"updateCells": object{"start": object{"sheetId": p.Tab.ID, "rowIndex": row, "columnIndex": column},
			"rows": rows, "fields": "userEnteredValue"}})
	}
	// The spreadsheet's sync script replaces A1 with a formula once it has read an upload.
	// A plain value there announces new content, exactly as a full upload does.
	update(0, 0, [][]string{{p.Before[0][0]}})
	for i := 0; i < len(p.Cells); { // neighbours below each other share one request
		first, lines := p.Cells[i], [][]string{}
		for ; i < len(p.Cells) && p.Cells[i].Column == first.Column && p.Cells[i].Row == first.Row+len(lines); i++ {
			lines = append(lines, []string{p.Cells[i].Text})
		}
		update(first.Row, first.Column, lines)
	}
	if len(p.Append) > 0 {
		if missing := len(p.Before) + len(p.Append) - p.Tab.Rows; missing > 0 {
			out = append(out, object{"appendDimension": object{"sheetId": p.Tab.ID, "dimension": "ROWS", "length": missing}})
		}
		update(len(p.Before), 0, p.Append)
	}
	for _, row := range p.deletions() {
		out = append(out, object{"deleteDimension": object{"range": object{"sheetId": p.Tab.ID, "dimension": "ROWS", "startIndex": row, "endIndex": row + 1}}})
	}
	return out
}

// compare tells whether every tab still has its reviewed content, or already the new one.
func (c *Client) compare(ctx context.Context, book *Book, patches []*Patch, log Logger) (before, after bool, err error) {
	tabs := make([]Tab, len(patches))
	for i, p := range patches {
		tabs[i] = p.Tab
	}
	grids, err := c.Read(ctx, book, tabs, nil, log)
	if err != nil {
		return false, false, err
	}
	before, after = true, true
	for _, p := range patches {
		before = before && Same(grids[p.Tab.ID], p.Before)
		after = after && Same(grids[p.Tab.ID], p.after())
	}
	return before, after, nil
}

// WritePatches sends every change in one request, which Google applies entirely or not at
// all. Deleting rows must not be repeated, so an unclear answer is settled by reading again.
func (c *Client) WritePatches(ctx context.Context, book *Book, patches []*Patch, log Logger) error {
	live := book.byTitle()
	requests := []any{}
	for _, p := range patches {
		tab, exists := live[p.Tab.key()]
		if !exists || tab.ID != p.Tab.ID {
			return &ChangedError{fmt.Sprintf("Tab %s đã thay đổi. Hãy đối chiếu lại.", p.Tab.Title)}
		}
		p.Tab = tab // the grid may have grown since the review
		requests = append(requests, p.requests()...)
	}
	changed := &ChangedError{"Nội dung trên Sheet đã được sửa sau khi đối chiếu. Hãy đối chiếu lại."}
	if before, _, err := c.compare(ctx, book, patches, log); err != nil {
		return err
	} else if !before {
		return changed
	}
	body := jsonText(map[string]any{"requests": requests})
	for attempt := 1; ; attempt++ {
		if err := ctx.Err(); err != nil {
			return err
		}
		err := c.attempt(ctx, http.MethodPost, c.SheetsURL+book.ID+":batchUpdate", "Ghi bản sửa", body, nil, true)
		if err == nil || !transient(err) {
			return err
		}
		log.printf("%v Đang đọc lại Sheet để biết bản sửa đã được ghi chưa.", err)
		ctx := context.WithoutCancel(ctx) // the user must learn whether the write arrived
		if err := c.Wait(ctx, backoff(attempt, err)); err != nil {
			return err
		}
		before, after, failed := c.compare(ctx, book, patches, log)
		switch {
		case failed != nil:
			return fmt.Errorf("Chưa rõ bản sửa đã được ghi hay chưa: %w", failed)
		case after:
			return nil
		case !before:
			return changed
		case attempt == attempts:
			return err
		}
	}
}
