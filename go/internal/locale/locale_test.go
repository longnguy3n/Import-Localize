package locale

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const sample = "%YAML 1.1\r\n--- !u!114 &1\r\nMonoBehaviour:\r\n  mSource:\r\n    mTerms:\r\n" +
	"    - Term: a\r\n      TermType: 0\r\n      Description: 'note\r\n\r\n        Wrong mapping'\r\n      Languages:\r\n      - \"Xin\r\n        ch\\xE0o\"\r\n      Flags: 01\r\n      Languages_Touch: []\r\n" +
	"    - Term: a\r\n      TermType: 0\r\n      Description: \r\n      Languages:\r\n      - B\xe1\xba\xa3n kh\xc3\xa1c\r\n      Flags: 00\r\n      Languages_Touch: []\r\n" +
	"    - Term: b\r\n      TermType: 0\r\n      Description: \r\n      Languages:\r\n      - \r\n      Flags: 00\r\n      Languages_Touch:\r\n      - ch\xe1\xba\xa1m\r\n" +
	"    mLanguages:\r\n    - Name: Vietnamese\r\n      Code: vi\r\n      Flags: 0\r\n    Tail: 1\r\n"

func folder(t *testing.T, text string) string {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "locale_vi.asset"), []byte(text), 0o644); err != nil {
		t.Fatal(err)
	}
	return dir
}

func apply(t *testing.T, dir string, plan *Plan) string {
	t.Helper()
	if _, err := plan.Apply(filepath.Join(dir, "backup"), nil); err != nil {
		t.Fatal(err)
	}
	raw, _ := os.ReadFile(filepath.Join(dir, "locale_vi.asset"))
	return string(raw)
}

func TestReadsUnityScalars(t *testing.T) {
	asset, err := ReadAsset(filepath.Join(folder(t, sample), "locale_vi.asset"))
	if err != nil {
		t.Fatal(err)
	}
	if asset.Terms[0].Description != "note\nWrong mapping" || asset.Terms[0].Texts[0] != "Xin chào" || asset.Terms[2].Texts[0] != "chạm" {
		t.Errorf("%q %q %q", asset.Terms[0].Description, asset.Terms[0].Texts, asset.Terms[2].Texts)
	}
}

func TestCleanupEditsOnlyDescriptions(t *testing.T) {
	dir := folder(t, sample)
	plan, edits, err := CleanDescriptions(context.Background(), dir, true)
	if err != nil || len(edits) != 1 || edits[0].After != "note" {
		t.Fatal(edits, err)
	}
	if got, want := apply(t, dir, plan), strings.Replace(sample, "'note\r\n\r\n        Wrong mapping'", `"note"`, 1); got != want {
		t.Errorf("%q", got)
	}
}

func TestDuplicatesNeedAChoiceAndKeepOtherBytes(t *testing.T) {
	dir := folder(t, sample)
	scan, err := ScanDuplicates(context.Background(), dir)
	if err != nil || len(scan.Groups) != 1 || len(scan.Groups[0].Variants) != 2 {
		t.Fatal(scan, err)
	}
	if _, err := scan.Clean(nil); err == nil {
		t.Error("cần yêu cầu chọn bản giữ lại")
	}
	plan, err := scan.Clean(map[int]int{0: 1})
	if err != nil {
		t.Fatal(err)
	}
	start, end := strings.Index(sample, "    - Term: a"), strings.LastIndex(sample, "    - Term: a")
	if got := apply(t, dir, plan); got != sample[:start]+sample[end:] {
		t.Errorf("%q", got)
	}
}

func TestApplyRestoresEverythingOnFailure(t *testing.T) {
	dir := t.TempDir()
	a, b := filepath.Join(dir, "a"), filepath.Join(dir, "b")
	os.WriteFile(a, []byte("1"), 0o644)
	os.WriteFile(b, []byte("1"), 0o644)
	lock, err := os.Open(b) // Windows refuses to replace an open file
	if err != nil {
		t.Fatal(err)
	}
	defer lock.Close()
	plan := &Plan{Changes: []*FileChange{{Path: a, Before: []byte("1"), After: []byte("2")}, {Path: b, Before: []byte("1"), After: []byte("2")}}}
	if _, err := plan.Apply(filepath.Join(dir, "backup"), nil); err == nil || !strings.Contains(err.Error(), "đã được khôi phục") {
		t.Fatal(err)
	}
	if raw, _ := os.ReadFile(a); string(raw) != "1" {
		t.Errorf("chưa khôi phục: %s", raw)
	}
	entries, _ := os.ReadDir(dir)
	if len(entries) != 3 {
		t.Error("còn file tạm", entries)
	}
}

func TestRefusesYamlItCannotPreserve(t *testing.T) {
	for _, bad := range []string{"      Description: |\r\n        x\r\n", "      Description: a: b\r\n", "      Description: &x y\r\n", "      Description: \"x\r\n"} {
		if _, err := ReadAsset(filepath.Join(folder(t, strings.Replace(sample, "      Description: \r\n", bad, 1)), "locale_vi.asset")); err == nil {
			t.Errorf("chấp nhận %q", bad)
		}
	}
}

func TestMarksReachDescOnce(t *testing.T) {
	marks := NewMarks()
	marks.Set("pt_BR", "k", TextLength, true)
	marks.Set("pt-br", "k", WrongMapping, true)
	rows := [][]string{{"Key", "Desc", "Portuguese [pt-BR]"}, {"k", "x\nText length", "t"}, {"other", "", "t"}}
	out := marks.apply(rows, []string{"pt-br"})
	if out[1][1] != "x\nText length\nWrong mapping" || out[2][1] != "" || rows[1][1] != "x\nText length" {
		t.Errorf("%q", out)
	}
	if len(marks.List()) != 2 || marks.Set("vi", "k", "khác", true) == nil {
		t.Error("đánh dấu sai")
	}
}

func TestMappingAcceptsInflectionsAndOtherTermsWords(t *testing.T) {
	entry := func(id, en, vi, de, alias, key, rejected string) string {
		return `{"id":"dg.` + id + `","groups":["combat"],"translations":{"en":"` + en + `","vi":"` + vi + `","pt-BR":"x","de":"` + de + `"},"aliases":{"en":["` + en + `s"],"de":["` + alias +
			`"]},"keys":["` + key + `","both"],"context_required":true,"variants":[],"rejected":[{"locale":"de","forms":["` + rejected + `"],"condition":"nghĩa khác"}]}`
	}
	source, err := os.ReadFile("testdata/mapping.json")
	if err != nil {
		t.Fatal(err)
	}
	text := strings.Replace(string(source), `"entries":[]`, `"entries":[`+entry("round.0000000001", "Round", "Vòng", "Runde", "Runden", "round", "Zug")+","+
		entry("turn.0000000002", "Turn", "Lượt", "Zug", "Zuges", "turn", "Runde")+"]", 1)
	path := filepath.Join(t.TempDir(), "mapping.json")
	os.WriteFile(path, []byte(text), 0o644)
	data, err := loadMapping(path)
	if err != nil {
		t.Fatal(err)
	}
	index := newIndex(data)
	for _, c := range []struct{ key, source, text, want string }{
		{"round", "for 2 rounds", "für 2 Runden", ""},
		{"round", "for 2 rounds", "für 2 Zug", "review"},
		{"both", "each round, on your turn", "jede Runde, am Ende des Zuges", ""},
		{"round", "Round", "Runden", "wrong"}, // a label must match exactly
	} {
		found, _, _ := index.audit(mappingRecord{key: c.key, locale: "de", text: c.text}, "en", c.source, "")
		got := ""
		if len(found) > 0 {
			got = found[0].status
		}
		if got != c.want {
			t.Errorf("%q → %q: %v", c.source, c.text, found)
		}
	}
}
