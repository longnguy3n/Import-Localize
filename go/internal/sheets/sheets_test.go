package sheets

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math/rand/v2"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
)

func client(t *testing.T, fake *Fake) (*Client, *httptest.Server) {
	server := httptest.NewServer(fake)
	t.Cleanup(server.Close)
	return NewFakeClient(t.TempDir(), server.URL), server
}

const link = "https://docs.google.com/spreadsheets/d/book/edit#gid=0"

func write(t *testing.T, c *Client, targets ...*Target) error {
	t.Helper()
	ctx := context.Background()
	book, err := c.Open(ctx, link, nil)
	if err == nil {
		err = book.Check(targets)
	}
	if err == nil {
		err = c.CheckContent(ctx, book, targets, nil)
	}
	if err == nil {
		err = c.Write(ctx, book, targets, "RAW", func() {}, func(int, string) {}, nil)
	}
	return err
}

func big(rows int) [][]string {
	out := [][]string{{"Key", "Type", "Desc", "English"}}
	for i := range rows {
		out = append(out, []string{fmt.Sprint("k", i), "Text", "", strings.Repeat("ệ<b>", 60) + fmt.Sprint(i)})
	}
	return out
}

func TestWriteGrowsShrinksCreatesAndClears(t *testing.T) {
	fake := NewFake()
	fake.Add("upload_en", 10, 6, [][]string{{"Key", "English", "", "", "", "old"}, {"a", "b"}, {"c", "d"}, {"e", "f"}})
	c, _ := client(t, fake)
	book, err := c.Open(context.Background(), link, nil)
	if err != nil {
		t.Fatal(err)
	}
	grids, err := c.Read(context.Background(), book, book.Tabs, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	old := &Target{Tab: book.Tabs[0], Exists: true, Before: grids[book.Tabs[0].ID], Values: [][]string{{"Key", "English"}, {"a", "=1+1"}}}
	created := &Target{Tab: Tab{Title: "upload_pt-BR"}, Values: big(12000)}
	if err := write(t, c, old, created); err != nil {
		t.Fatal(err)
	}
	for _, target := range []*Target{old, created} {
		if !Same(fake.Cells(target.Tab.Title), target.Values) {
			t.Errorf("%s sai nội dung", target.Tab.Title)
		}
	}
	if fake.Tab("upload_pt-BR").ID != created.Tab.ID || fake.Tab("upload_en").Frozen != 1 {
		t.Error("tab mới sai ID hoặc chưa cố định tiêu đề")
	}
	if fake.LargestBody > bodyLimit {
		t.Errorf("gói ghi %d byte vượt giới hạn", fake.LargestBody)
	}
}

func TestEditsMadeAfterPreviewAreNeverOverwritten(t *testing.T) {
	fake := NewFake()
	fake.Add("upload_en", 10, 4, [][]string{{"Key", "English"}, {"a", "old"}})
	c, _ := client(t, fake)
	target := &Target{Tab: Tab{ID: fake.Tab("upload_en").ID, Title: "upload_en"}, Exists: true,
		Before: [][]string{{"Key", "English"}, {"a", "old"}}, Values: [][]string{{"Key", "English"}, {"a", "new"}}}
	fake.Tab("upload_en").Cells[1][1] = "của đồng nghiệp"
	var changed *ChangedError
	if err := write(t, c, target); !errors.As(err, &changed) {
		t.Fatalf("cần báo tab đã đổi, nhận %v", err)
	}
	if got := fake.Cells("upload_en")[1][1]; got != "của đồng nghiệp" {
		t.Errorf("đã ghi đè: %q", got)
	}
	// Renamed or replaced tabs are refused too.
	fake.Tab("upload_en").ID++
	if err := write(t, c, target); !errors.As(err, &changed) {
		t.Errorf("cần báo tab bị thay, nhận %v", err)
	}
}

// Every request may fail before or after the server applied it.
func TestRecoversFromFailuresAtEveryStep(t *testing.T) {
	rng := rand.New(rand.NewPCG(1, 2))
	for round := range 120 {
		fake := NewFake()
		before := [][]string{{"Key", "English"}, {"a", "1"}, {"b", "2"}, {"c", "3"}}
		fake.Add("upload_en", 4, 3, before)
		c, _ := client(t, fake)
		targets := []*Target{
			{Tab: Tab{ID: fake.Tab("upload_en").ID, Title: "upload_en"}, Exists: true, Before: before, Values: big(3 + rng.IntN(20))},
			{Tab: Tab{Title: "upload_vi"}, Values: big(2)},
		}
		fake.Fail = func(string) Failure {
			return Failure([]Failure{None, None, None, Refused, Unavailable, Dropped, AppliedThenDropped, TooMany}[rng.IntN(8)])
		}
		var err error
		for try := range 30 { // the user presses "Ghi" again after each error
			if err = write(t, c, targets...); err == nil {
				break
			}
			var changed *ChangedError
			if errors.As(err, &changed) {
				t.Fatalf("vòng %d.%d: nhầm lần ghi dở của chính app là người khác sửa: %v", round, try, err)
			}
		}
		if err != nil {
			t.Fatal(err)
		}
		if len(fake.Tabs) != 2 {
			t.Fatalf("có %d tab, tab bị tạo trùng", len(fake.Tabs))
		}
		for _, target := range targets {
			if !Same(fake.Cells(target.Tab.Title), target.Values) {
				t.Fatalf("vòng %d: %s sai nội dung", round, target.Tab.Title)
			}
		}
	}
}

func TestStopFinishesTheWriteInFlight(t *testing.T) {
	fake := NewFake()
	c, _ := client(t, fake)
	ctx, cancel := context.WithCancel(context.Background())
	target := &Target{Tab: Tab{Title: "upload_en"}, Values: big(30000)}
	book, err := c.Open(ctx, link, nil)
	if err != nil {
		t.Fatal(err)
	}
	fake.Fail = func(op string) Failure {
		if op == "write" {
			cancel()
		}
		return None
	}
	err = c.Write(ctx, book, []*Target{target}, "RAW", func() {}, func(int, string) {}, nil)
	if !errors.Is(err, context.Canceled) || fake.Count("write") != 1 {
		t.Fatalf("%v sau %d gói", err, fake.Count("write"))
	}
	fake.Fail = nil
	if err := write(t, c, target); err != nil || !Same(fake.Cells("upload_en"), target.Values) {
		t.Fatalf("không tiếp tục được: %v", err)
	}
}

func TestTokenIsRefreshedOnceForParallelReads(t *testing.T) {
	fake := NewFake()
	for i := range 22 {
		fake.Add(fmt.Sprintf("export_%c%c", 'a'+i%5, 'a'+i/5), 5, 3, [][]string{{"Key", fmt.Sprint(i)}})
	}
	fake.Access = "renewed" // the saved token is rejected with 401
	c, _ := client(t, fake)
	book, err := c.Open(context.Background(), link, nil)
	if err != nil {
		t.Fatal(err)
	}
	grids, err := c.Read(context.Background(), book, book.Tabs, nil, nil)
	if err != nil || len(grids) != 22 {
		t.Fatal(len(grids), err)
	}
	if fake.Count("token") != 1 || fake.Count("read") != 6 {
		t.Errorf("token %d, đọc %d", fake.Count("token"), fake.Count("read"))
	}
	if c.Open(context.Background(), link, nil); fake.Count("permission") != 1 {
		t.Error("quyền Editor bị hỏi lại trong cùng phiên")
	}
	saved := c.Auth.load()
	if saved.Access != "renewed" || saved.Refresh != "refresh" {
		t.Error("token mới chưa được lưu")
	}
	if fake.Revoked = true; true {
		c.Auth.OpenBrowser = func(string) {}
		_, err = c.Auth.Token(context.Background(), "renewed")
		if _, stat := os.Stat(c.Auth.tokenPath()); err == nil || !os.IsNotExist(stat) {
			t.Errorf("phiên bị thu hồi phải bị xóa: %v", err)
		}
	}
}

func TestSignInUsesStateAndPKCE(t *testing.T) {
	fake := NewFake()
	server := httptest.NewServer(fake)
	defer server.Close()
	auth := NewAuth(t.TempDir(), nil)
	source := filepath.Join(t.TempDir(), "client.json")
	raw, _ := json.Marshal(map[string]any{"installed": map[string]string{"client_id": "i", "client_secret": "s", "auth_uri": "https://x/auth", "token_uri": server.URL + "/token"}})
	os.WriteFile(source, raw, 0o600)
	if err := auth.InstallClient(source); err != nil {
		t.Fatal(err)
	}
	auth.OpenBrowser = func(target string) {
		request, _ := http.NewRequest("GET", target, nil)
		q := request.URL.Query()
		if q.Get("code_challenge_method") != "S256" || !strings.HasPrefix(q.Get("redirect_uri"), "http://127.0.0.1:") {
			t.Error("thiếu PKCE hoặc địa chỉ nhận sai")
		}
		go func() {
			if forged, err := http.Get(q.Get("redirect_uri") + "?code=evil&state=wrong"); err != nil || forged.StatusCode != 404 {
				t.Error("chấp nhận phản hồi giả")
			}
			http.Get(q.Get("redirect_uri") + "?code=ok&state=" + q.Get("state"))
		}()
	}
	if access, err := auth.Token(context.Background(), ""); err != nil || access != fake.Access {
		t.Fatal(access, err)
	}
	if !strings.Contains(fake.LastForm, "code=ok") || !strings.Contains(fake.LastForm, "code_verifier=") {
		t.Error("đổi mã sai: thiếu code_verifier")
	}
	if ready, signedIn := auth.Status(); !ready || !signedIn {
		t.Error("chưa lưu phiên")
	}
}

func TestSpreadsheetID(t *testing.T) {
	for link, want := range map[string]string{
		"https://docs.google.com/spreadsheets/d/a-b_1/edit?gid=1#gid=1": "a-b_1", "https://docs.google.com/spreadsheets/u/2/d/x": "x",
		" https://drive.google.com/file/d/y/view ": "y", "https://drive.google.com/open?id=z": "z",
		"http://docs.google.com/spreadsheets/d/x": "", "https://evil.com/spreadsheets/d/x": "", "https://docs.google.com@evil.com/spreadsheets/d/x": "",
		"https://drive.google.com/open?id=a&id=b": "", "x": "",
	} {
		if got, _ := SpreadsheetID(link); got != want {
			t.Errorf("%s: %q", link, got)
		}
	}
}

func TestBatchesCoverEveryRowOnce(t *testing.T) {
	a := &Target{Tab: Tab{Title: "it's"}, Values: big(6000)}
	b := &Target{Tab: Tab{Title: "b"}, Values: [][]string{{"Key", "x"}, {"007", "0a"}}}
	batches, err := writeBatches([]*Target{a, b}, "USER_ENTERED", 200_000)
	if err != nil {
		t.Fatal(err)
	}
	next, address := map[string]int{}, regexp.MustCompile(`^(.*)!A(\d+):([A-Z]+)(\d+)$`)
	for _, batch := range batches {
		if len(batch.body) > 200_000 {
			t.Error("gói quá lớn", len(batch.body))
		}
		var body struct {
			Data []struct {
				Range  string
				Values [][]string
			}
		}
		if err := json.Unmarshal(batch.body, &body); err != nil {
			t.Fatal(err)
		}
		for _, block := range body.Data {
			m := address.FindStringSubmatch(block.Range)
			first, _ := strconv.Atoi(m[2])
			last, _ := strconv.Atoi(m[4])
			if first != next[m[1]]+1 || last-first+1 != len(block.Values) {
				t.Fatal("dải ô không liền nhau", block.Range)
			}
			next[m[1]] = last
			if m[1] == "'b'" && !slices.Equal(block.Values[1], []string{"'007", "0a"}) {
				t.Error("mất số 0 ở đầu", block.Values[1])
			}
		}
	}
	if next["'it''s'"] != 6001 || next["'b'"] != 2 {
		t.Error(next)
	}
	if columnName(26) != "Z" || columnName(27) != "AA" || columnName(703) != "AAA" {
		t.Error("tên cột sai")
	}
}
