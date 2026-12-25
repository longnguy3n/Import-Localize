package transfer

import (
	"bytes"
	"context"
	"fmt"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"importlocalize/internal/locale"
	"importlocalize/internal/sheets"
)

const link = "https://docs.google.com/spreadsheets/d/book"

func asset(name, code string, terms ...string) string {
	out := "%YAML 1.1\n%TAG !u! tag:unity3d.com,2011:\n--- !u!114 &11400000\nMonoBehaviour:\n  m_Name: x\n  mSource:\n    mTerms:\n"
	for i := 0; i < len(terms); i += 2 {
		out += fmt.Sprintf("    - Term: %s\n      TermType: 0\n      Description: \n      Languages:\n      - %s\n      Flags: 00\n      Languages_Touch: []\n", terms[i], terms[i+1])
	}
	return out + fmt.Sprintf("    CaseInsensitiveTerms: 0\n    mLanguages:\n    - Name: %s\n      Code: %s\n      Flags: 0\n    Google_Password: keep\n", name, code)
}

type world struct {
	t      *testing.T
	folder string
	fake   *sheets.Fake
	client *sheets.Client
}

func setup(t *testing.T) *world {
	w := &world{t: t, folder: t.TempDir(), fake: sheets.NewFake()}
	w.put("en", asset("English", "en", "a", "Hello", "b", "World"))
	w.put("vi", asset("Vietnamese", "vi", "a", "Xin chào", "b", "Thế giới"))
	server := httptest.NewServer(w.fake)
	t.Cleanup(server.Close)
	w.client = sheets.NewFakeClient(t.TempDir(), server.URL)
	return w
}

func (w *world) path(code string) string { return filepath.Join(w.folder, "locale_"+code+".asset") }

func (w *world) put(code, text string) {
	if err := os.WriteFile(w.path(code), []byte(text), 0o644); err != nil {
		w.t.Fatal(err)
	}
}

func (w *world) get(code string) string {
	raw, err := os.ReadFile(w.path(code))
	if err != nil {
		w.t.Fatal(err)
	}
	return string(raw)
}

func (w *world) prepare(upload bool) (*Plan, error) {
	return Prepare(context.Background(), w.client, Request{Upload: upload, Link: link, Folder: w.folder, Option: "RAW", Marks: locale.NewMarks()}, nil, nil)
}

func (w *world) must(upload bool) *Plan {
	w.t.Helper()
	plan, err := w.prepare(upload)
	if err != nil {
		w.t.Fatal(err)
	}
	return plan
}

func (w *world) apply(plan *Plan) error {
	_, err := plan.Apply(context.Background(), w.client, filepath.Join(w.folder, "backup"), nil, nil)
	return err
}

func TestUploadWritesOnlyChangedTabs(t *testing.T) {
	w := setup(t)
	if err := w.apply(w.must(true)); err != nil {
		t.Fatal(err)
	}
	if got := w.fake.Cells("upload_vi")[1][3]; got != "Xin chào" {
		t.Fatal(got)
	}
	again := w.must(true)
	if again.Changes() != 0 || again.Pairs[0].Action != "same" {
		t.Fatalf("tab đã khớp vẫn bị ghi lại: %+v", again.Pairs)
	}
	w.put("vi", asset("Vietnamese", "vi", "a", "Chào", "b", "Thế giới", "c", "mới"))
	plan, before := w.must(true), w.fake.Count("write")
	if s := plan.Pairs[1].Stats; plan.Changes() != 1 || s.Updated != 1 || s.Added != 1 || s.Unchanged != 1 {
		t.Fatalf("%+v", plan.Pairs[1])
	}
	w.fake.Tab("upload_en").Cells[1][3] = "người khác sửa" // not part of this write
	if err := w.apply(plan); err != nil {
		t.Fatal(err)
	}
	if w.fake.Count("write") != before+1 || w.fake.Cells("upload_en")[1][3] != "người khác sửa" || w.fake.Cells("upload_vi")[3][3] != "mới" {
		t.Error("ghi sai phạm vi")
	}
}

func TestUploadStopsWhenEitherSideChanged(t *testing.T) {
	w := setup(t)
	if err := w.apply(w.must(true)); err != nil {
		t.Fatal(err)
	}
	w.put("en", asset("English", "en", "a", "Hi", "b", "World"))
	plan := w.must(true)
	w.fake.Tab("upload_en").Cells[2][3] = "sửa tay"
	if err := w.apply(plan); !IsStale(err) {
		t.Errorf("Sheet đổi: %v", err)
	}
	plan = w.must(true)
	w.put("en", asset("English", "en", "a", "Hey", "b", "World"))
	if err := w.apply(plan); !IsStale(err) {
		t.Errorf("asset đổi: %v", err)
	}
	plan = w.must(true)
	w.put("fr", asset("French", "fr", "a", "Salut"))
	if err := w.apply(plan); !IsStale(err) {
		t.Errorf("thêm file: %v", err)
	}
	if w.fake.Cells("upload_en")[2][3] != "sửa tay" {
		t.Error("đã ghi đè")
	}
}

func TestDownloadChangesOnlyEditedTerms(t *testing.T) {
	w := setup(t)
	w.fake.Add("export_en", 10, 5, [][]string{{"Key", "Type", "Desc", "English"}, {"a", "Text", "ghi chú", "Hello"}, {"b", "Text", "", "Earth: 2"}})
	w.fake.Add("export_vi", 10, 5, [][]string{{"Key", "Type", "Desc", "Vietnamese"}, {"a", "Text", "", "Xin chào"}, {"b", "Text", "", "Thế giới"}})
	original := w.get("en")
	plan := w.must(false)
	if plan.Changes() != 1 || plan.Pairs[1].Action != "same" {
		t.Fatalf("%+v", plan.Pairs)
	}
	if err := w.apply(plan); err != nil {
		t.Fatal(err)
	}
	if want := strings.Replace(original, "- World", "- 'Earth: 2'", 1); w.get("en") != want {
		t.Errorf("khác ngoài ý muốn:\n%s", w.get("en"))
	}
	saved, _ := filepath.Glob(filepath.Join(w.folder, "backup", "*", "000_locale_en.asset.bak"))
	if len(saved) != 1 {
		t.Fatal("thiếu bản sao lưu")
	}
	if raw, _ := os.ReadFile(saved[0]); !bytes.Equal(raw, []byte(original)) {
		t.Error("bản sao lưu sai")
	}
	if left, _ := filepath.Glob(filepath.Join(w.folder, ".import-localize-*")); left != nil {
		t.Error("còn file tạm", left)
	}
}

func TestRejectsAmbiguousOrMismatchedTabs(t *testing.T) {
	w := setup(t)
	if _, err := w.prepare(false); err == nil || !strings.Contains(err.Error(), "không tìm thấy tab export_en") {
		t.Error(err)
	}
	w.fake.Add("upload_en", 5, 5, [][]string{{"Key", "Vietnamese"}, {"a", "b"}})
	if _, err := w.prepare(true); err == nil || !strings.Contains(err.Error(), "không khớp mã") {
		t.Error(err)
	}
	w.fake.Tabs = nil
	w.fake.Add("upload_vi", 5, 5, nil)
	w.fake.Add("Upload_VI", 5, 5, nil)
	if _, err := w.prepare(true); err == nil || !strings.Contains(err.Error(), "Nhiều tab") {
		t.Error(err)
	}
	w.fake.Tabs = nil
	w.fake.Add("upload_ghi chú", 5, 5, nil) // unrelated tabs are ignored
	if plan := w.must(true); plan.Changes() != 2 {
		t.Error(plan.Changes())
	}
}
