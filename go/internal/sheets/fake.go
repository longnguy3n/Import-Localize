package sheets

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
)

// Fake is an in-memory Google Sheets server for tests and for the UI demo.
type Fake struct {
	mu          sync.Mutex
	Tabs        []*FakeTab
	Access      string
	Revoked     bool
	Fail        func(op string) Failure
	LargestBody int
	LastForm    string
	counts      map[string]int
}

type FakeTab struct {
	Tab
	Cells [][]string
}

type Failure int

const (
	None Failure = iota
	Refused
	Unavailable
	Dropped
	AppliedThenDropped
	TooMany
)

func NewFake() *Fake { return &Fake{Access: "good", counts: map[string]int{}} }

func (f *Fake) Add(title string, rows, columns int, cells [][]string) {
	tab := &FakeTab{Tab: Tab{ID: 1000 + len(f.Tabs), Title: title, Rows: rows, Columns: columns}, Cells: make([][]string, rows)}
	for i := range tab.Cells {
		tab.Cells[i] = make([]string, columns)
		if i < len(cells) {
			copy(tab.Cells[i], cells[i])
		}
	}
	f.Tabs = append(f.Tabs, tab)
}

func (f *Fake) Tab(title string) *FakeTab {
	for _, tab := range f.Tabs {
		if tab.Title == title {
			return tab
		}
	}
	return nil
}

func (f *Fake) Cells(title string) [][]string { return f.Tab(title).Cells }

func (f *Fake) Count(op string) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.counts[op]
}

var (
	cellRange   = regexp.MustCompile(`^'(.*)'!([A-Z]+)(\d+):([A-Z]+)(\d+)$`)
	rowRange    = regexp.MustCompile(`^'(.*)'!(\d+):(\d+)$`)
	columnRange = regexp.MustCompile(`^'(.*)'!([A-Z]+):([A-Z]+)$`)
)

func columnNumber(name string) (n int) {
	for _, r := range name {
		n = n*26 + int(r-'A') + 1
	}
	return n
}

func (f *Fake) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	body, _ := io.ReadAll(r.Body)
	op := "metadata"
	switch {
	case r.URL.Path == "/token":
		op = "token"
	case strings.HasPrefix(r.URL.Path, "/drive/"):
		op = "permission"
	case strings.HasSuffix(r.URL.Path, "/values:batchGetByDataFilter"):
		op = "read"
	case strings.HasSuffix(r.URL.Path, "/values:batchUpdate"):
		op = "write"
	case strings.HasSuffix(r.URL.Path, "/values:batchClear"):
		op = "clear"
	case strings.HasSuffix(r.URL.Path, ":batchUpdate"):
		op = "structure"
	}
	if op == "token" {
		f.counts[op]++
		f.LastForm = string(body)
		if f.Revoked {
			http.Error(w, `{"error":"invalid_grant"}`, 400)
			return
		}
		fmt.Fprintf(w, `{"access_token":%q,"expires_in":3600,"refresh_token":"refresh"}`, f.Access)
		return
	}
	if r.Header.Get("Authorization") != "Bearer "+f.Access {
		http.Error(w, "{}", 401)
		return
	}
	f.counts[op]++
	failure := None
	if f.Fail != nil {
		failure = f.Fail(op)
	}
	switch failure {
	case Refused:
		http.Error(w, `{"error":{"message":"bad"}}`, 400)
		return
	case Unavailable:
		http.Error(w, "{}", 503)
		return
	case TooMany:
		http.Error(w, "{}", 429)
		return
	case Dropped:
		panic(http.ErrAbortHandler)
	}
	reply, problem := f.apply(op, body)
	if failure == AppliedThenDropped {
		panic(http.ErrAbortHandler)
	}
	if problem != "" {
		http.Error(w, fmt.Sprintf(`{"error":{"message":%q}}`, problem), 400)
		return
	}
	json.NewEncoder(w).Encode(reply)
}

func (t *FakeTab) resize(rows, columns int) {
	cells := make([][]string, rows)
	for i := range cells {
		cells[i] = make([]string, columns)
		if i < len(t.Cells) {
			copy(cells[i], t.Cells[i])
		}
	}
	t.Cells, t.Rows, t.Columns = cells, rows, columns
}

func (f *Fake) apply(op string, body []byte) (any, string) {
	type grid = map[string]int
	switch op {
	case "permission":
		return map[string]any{"mimeType": "application/vnd.google-apps.spreadsheet", "capabilities": map[string]bool{"canEdit": true}}, ""
	case "metadata":
		sheets := []any{}
		for _, tab := range f.Tabs {
			sheets = append(sheets, map[string]any{"properties": map[string]any{"sheetId": tab.ID, "title": tab.Title, "sheetType": "GRID",
				"gridProperties": grid{"rowCount": tab.Rows, "columnCount": tab.Columns, "frozenRowCount": tab.Frozen}}})
		}
		return map[string]any{"properties": map[string]string{"title": "DG_Localization"}, "sheets": sheets}, ""
	case "read":
		var request struct {
			DataFilters []struct{ GridRange struct{ SheetID int } }
		}
		json.Unmarshal(body, &request)
		ranges := []any{}
		for _, filter := range request.DataFilters {
			for _, tab := range f.Tabs {
				if tab.ID != filter.GridRange.SheetID {
					continue
				}
				rows := [][]string{}
				for _, row := range tab.Cells {
					end := len(row)
					for end > 0 && row[end-1] == "" {
						end--
					}
					rows = append(rows, row[:end])
				}
				for len(rows) > 0 && len(rows[len(rows)-1]) == 0 {
					rows = rows[:len(rows)-1]
				}
				ranges = append(ranges, map[string]any{"dataFilters": []any{map[string]any{"gridRange": map[string]int{"sheetId": tab.ID}}},
					"valueRange": map[string]any{"values": rows}})
			}
		}
		return map[string]any{"valueRanges": ranges}, ""
	case "structure":
		var request struct {
			Requests []struct {
				AddSheet, UpdateSheetProperties *struct {
					Properties struct {
						SheetID        int
						Title          string
						GridProperties struct{ RowCount, ColumnCount, FrozenRowCount *int }
					}
				}
				UpdateCells *struct {
					Start struct{ SheetID, RowIndex, ColumnIndex int }
					Rows  []struct {
						Values []struct {
							UserEnteredValue struct{ StringValue string }
						}
					}
				}
				AppendDimension *struct{ SheetID, Length int }
				DeleteDimension *struct {
					Range struct{ SheetID, StartIndex, EndIndex int }
				}
			}
		}
		json.Unmarshal(body, &request)
		byID := func(id int) *FakeTab {
			return f.Tabs[slices.IndexFunc(f.Tabs, func(t *FakeTab) bool { return t.ID == id })]
		}
		for _, item := range request.Requests {
			if u := item.UpdateCells; u != nil {
				for i, row := range u.Rows {
					for j, value := range row.Values {
						byID(u.Start.SheetID).Cells[u.Start.RowIndex+i][u.Start.ColumnIndex+j] = value.UserEnteredValue.StringValue
					}
				}
				continue
			}
			if a := item.AppendDimension; a != nil {
				tab := byID(a.SheetID)
				tab.resize(tab.Rows+a.Length, tab.Columns)
				continue
			}
			if d := item.DeleteDimension; d != nil {
				tab := byID(d.Range.SheetID)
				tab.Cells = slices.Delete(tab.Cells, d.Range.StartIndex, d.Range.EndIndex)
				tab.Rows = len(tab.Cells)
				continue
			}
			if add := item.AddSheet; add != nil {
				p := add.Properties
				if f.Tab(p.Title) != nil {
					return nil, "đã có tab " + p.Title
				}
				tab := &FakeTab{Tab: Tab{ID: p.SheetID, Title: p.Title, Frozen: *p.GridProperties.FrozenRowCount}}
				tab.resize(*p.GridProperties.RowCount, *p.GridProperties.ColumnCount)
				f.Tabs = append(f.Tabs, tab)
				continue
			}
			p := item.UpdateSheetProperties.Properties
			for _, tab := range f.Tabs {
				if tab.ID == p.SheetID {
					rows, columns := tab.Rows, tab.Columns
					if p.GridProperties.RowCount != nil {
						rows = *p.GridProperties.RowCount
					}
					if p.GridProperties.ColumnCount != nil {
						columns = *p.GridProperties.ColumnCount
					}
					if p.GridProperties.FrozenRowCount != nil {
						tab.Frozen = *p.GridProperties.FrozenRowCount
					}
					tab.resize(rows, columns)
				}
			}
		}
	case "write":
		f.LargestBody = max(f.LargestBody, len(body))
		var request struct {
			Data []struct {
				Range  string
				Values [][]string
			}
		}
		json.Unmarshal(body, &request)
		for _, block := range request.Data {
			m := cellRange.FindStringSubmatch(block.Range)
			tab := f.Tab(strings.ReplaceAll(m[1], "''", "'"))
			first, _ := strconv.Atoi(m[3])
			last, _ := strconv.Atoi(m[5])
			if tab == nil || last > tab.Rows || columnNumber(m[4]) > tab.Columns || last-first+1 != len(block.Values) {
				return nil, "ngoài lưới " + block.Range
			}
			for i, row := range block.Values {
				copy(tab.Cells[first-1+i], row)
			}
		}
	case "clear":
		var request struct{ Ranges []string }
		json.Unmarshal(body, &request)
		for _, address := range request.Ranges {
			var title string
			var r0, r1, c0, c1 int
			if m := rowRange.FindStringSubmatch(address); m != nil {
				title, c0, c1 = m[1], 1, 1<<20
				r0, _ = strconv.Atoi(m[2])
				r1, _ = strconv.Atoi(m[3])
			} else if m := columnRange.FindStringSubmatch(address); m != nil {
				title, r0, r1, c0, c1 = m[1], 1, 1<<20, columnNumber(m[2]), columnNumber(m[3])
			}
			tab := f.Tab(strings.ReplaceAll(title, "''", "'"))
			if tab == nil {
				return nil, "không có tab " + address
			}
			for i := range tab.Cells {
				for j := range tab.Cells[i] {
					if i+1 >= r0 && i+1 <= r1 && j+1 >= c0 && j+1 <= c1 {
						tab.Cells[i][j] = ""
					}
				}
			}
		}
	}
	return map[string]any{}, ""
}
