package transfer

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"importlocalize/internal/locale"
	"importlocalize/internal/sheets"
)

const table = "\ufefflanguage,term,action,english,current,new,reason\n" +
	"vi,a,,Hello,Xin chào,\"Chào\nbạn\",giọng văn\n" + // changed
	"vi,b,,World,Trái đất,Địa cầu,\n" + // somebody edited it meanwhile
	"vi,c,add,New,,=Mới,\n" + // added, looks like a formula
	"vi,d,,New,,Lạ,\n" + // unknown key
	"vi,a,,Hello,Xin chào,Khác,\n" + // repeated
	"en,b,delete,,,,thừa\n" +
	"en,a,,,Hello,Hello,\n" + // already there
	"fr,a,,,,Salut,\n" // no such language

func (w *world) fixes(upload bool, text string) *FixPlan {
	w.t.Helper()
	path := filepath.Join(w.t.TempDir(), "fix.csv")
	os.WriteFile(path, []byte(text), 0o644)
	list, err := locale.ReadFixes(path)
	if err != nil {
		w.t.Fatal(err)
	}
	plan, err := PrepareFixes(context.Background(), w.client, Request{Upload: upload, Link: link, Folder: w.folder}, list, nil, nil)
	if err != nil {
		w.t.Fatal(err)
	}
	return plan
}

func (w *world) applyFixes(p *FixPlan) error {
	_, err := p.Apply(context.Background(), w.client, filepath.Join(w.t.TempDir(), "backup"), nil, nil)
	return err
}

func (w *world) judged(p *FixPlan) {
	w.t.Helper()
	var got []string
	for _, i := range p.Items {
		s := i.Status
		if i.Warning {
			s += "?"
		}
		if i.Accepted {
			s += "+"
		}
		got = append(got, s)
	}
	if want := "changed+ changed? added+ added? error removed+ unchanged error"; strings.Join(got, " ") != want {
		w.t.Fatalf("%v", got)
	}
}

func TestFixesPatchOnlyAcceptedKeysInUnity(t *testing.T) {
	w := setup(t)
	vi, en := w.get("vi"), w.get("en")
	plan := w.fixes(false, table)
	w.judged(plan)
	if err := w.applyFixes(plan); err != nil {
		t.Fatal(err)
	}
	block := func(text, key string) string {
		_, rest, _ := strings.Cut(text, "    - Term: "+key+"\n")
		return rest[:strings.Index(rest, "      Languages_Touch: []\n")]
	}
	now := w.get("vi")
	if !strings.Contains(block(now, "a"), "- 'Chào\n\n        bạn'") || block(now, "b") != block(vi, "b") || !strings.Contains(block(now, "c"), "- =Mới") || strings.Contains(now, "Term: d\n") {
		t.Errorf("vi:\n%s", now)
	}
	start := strings.Index(en, "    - Term: b\n")
	end := strings.Index(en, "    CaseInsensitiveTerms")
	if want := en[:start] + en[end:]; w.get("en") != want {
		t.Errorf("en:\n%s", w.get("en"))
	}
	for _, item := range w.fixes(false, table).Items[:1] {
		if item.Status != "unchanged" {
			t.Errorf("sau khi ghi: %+v", item)
		}
	}
}

func TestFixesStopWhenTargetChanged(t *testing.T) {
	w := setup(t)
	plan := w.fixes(false, table)
	w.put("vi", asset("Vietnamese", "vi", "a", "Người khác sửa"))
	if err := w.applyFixes(plan); !IsStale(err) {
		t.Error(err)
	}
	w = setup(t)
	if err := w.apply(w.must(true)); err != nil {
		t.Fatal(err)
	}
	plan = w.fixes(true, table)
	w.fake.Cells("upload_vi")[2][3] = "sửa tay"
	if err := w.applyFixes(plan); !IsStale(err) || w.fake.Cells("upload_vi")[1][3] != "Xin chào" {
		t.Error(err)
	}
}

func TestFixesPatchOnlyTheirCellsInSheet(t *testing.T) {
	for _, failure := range []sheets.Failure{sheets.None, sheets.Unavailable, sheets.Dropped, sheets.AppliedThenDropped} {
		w := setup(t)
		if err := w.apply(w.must(true)); err != nil {
			t.Fatal(err)
		}
		tab := w.fake.Tab("upload_vi")
		tab.Rows, tab.Cells = 3, tab.Cells[:3] // no room left for the new key
		tab.Cells[1][2] = "ghi chú giữ nguyên"
		plan := w.fixes(true, table)
		w.judged(plan)
		failed := false
		w.fake.Fail = func(op string) sheets.Failure {
			if op == "structure" && !failed {
				failed = true
				return failure
			}
			return sheets.None
		}
		if err := w.applyFixes(plan); err != nil {
			t.Fatal(failure, err)
		}
		vi, en := w.fake.Cells("upload_vi"), w.fake.Cells("upload_en")
		if vi[0][0] != "Key" || vi[1][3] != "Chào\nbạn" || vi[1][2] != "ghi chú giữ nguyên" || vi[2][3] != "Thế giới" || strings.Join(vi[3][:4], "|") != "c|Text||=Mới" || len(vi) != 4 {
			t.Errorf("%v vi: %q", failure, vi)
		}
		if en[1][0] != "a" || en[2][0] != "" {
			t.Errorf("%v en: %q", failure, en[:3])
		}
	}
}

func TestFixesWarnWhenMarkupIsLost(t *testing.T) {
	w := setup(t)
	w.put("vi", asset("Vietnamese", "vi", "a", "Còn {0}<br>lượt", "b", "Thế giới"))
	for text, warned := range map[string]bool{"Còn {0} vòng": false, "Còn vòng": true, "Còn {0} <b>vòng</b>": false, "Còn {1} vòng": true} {
		if item := w.fixes(false, "language,key,english,new\nvi,a,<b>{0}</b> left,"+text+"\n").Items[0]; item.Warning != warned || item.Accepted == warned {
			t.Errorf("%q: %+v", text, item)
		}
	}
}

func TestFixFileProblems(t *testing.T) {
	path := filepath.Join(t.TempDir(), "x")
	for text, want := range map[string]string{
		"":                                    "trống",
		"language,key\nvi,a":                  "thiếu cột new",
		"language,key,new\nvi,a,":             "đang trống",
		"language,key,new\nvi,,x":             "thiếu ngôn ngữ hoặc key",
		"language,key,new\nvi,a,\"cắt":        "chưa ghi xong",
		"language,key,action,new\nvi,a,đổi,x": "không hợp lệ",
		`{"fixes":[{"language":"vi","key":"a","new":3}]}`: "phải là chuỗi",
		"[]": "chưa có bản sửa",
	} {
		os.WriteFile(path, []byte(text), 0o644)
		if _, err := locale.ReadFixes(path); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%q: %v", text, err)
		}
	}
	for _, text := range []string{"Language\tTerm\tNew\npt-BR\tk\tOlá", `[{"locale":"pt-BR","key":"k","new":"Olá"}]`} {
		os.WriteFile(path, []byte(text), 0o644)
		if list, err := locale.ReadFixes(path); err != nil || len(list) != 1 || list[0].New != "Olá" || list[0].Current != nil {
			t.Errorf("%q: %v %v", text, list, err)
		}
	}
}
