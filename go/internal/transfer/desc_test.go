package transfer

import (
	"context"
	"strings"
	"testing"

	"importlocalize/internal/sheets"
)

func TestSendDescWritesOnlyTheChosenDesc(t *testing.T) {
	w := setup(t)
	send := func(label string, found ...Finding) (string, error) {
		return SendDesc(context.Background(), w.client, link, label, found, nil, nil)
	}
	if err := w.apply(w.must(true)); err != nil {
		t.Fatal(err)
	}
	vi, en := w.fake.Cells("upload_vi"), w.fake.Cells("upload_en")
	vi[0][0], en[0][0] = `="Key"`, "Key"
	vi[2][2] = TextLength
	en[1][2] = "ghi chú"
	vi[0][0] = "Key"
	message, err := send(WrongMapping, Finding{"a", "vi"}, Finding{"b", "vi"}, Finding{"a", "en"}, Finding{"zz", "vi"}, Finding{"a", "fr"})
	if err != nil {
		t.Fatal(err)
	}
	for _, part := range []string{"2 dòng trong 1 tab", "1 dòng có ghi chú khác", "1 key không có", "upload_fr"} {
		if !strings.Contains(message, part) {
			t.Errorf("thiếu %q: %s", part, message)
		}
	}
	if vi := w.fake.Cells("upload_vi"); vi[1][2] != WrongMapping || vi[2][2] != WrongMapping || vi[1][3] != "Xin chào" || vi[2][3] != "Thế giới" {
		t.Errorf("%q", vi[:3])
	}
	if en := w.fake.Cells("upload_en"); en[1][2] != "ghi chú" {
		t.Errorf("%q", en[:3])
	}
	writes := w.fake.Count("structure")
	if message, err = send(WrongMapping, Finding{"a", "vi"}); err != nil || w.fake.Count("structure") != writes || !strings.Contains(message, "đã có sẵn") {
		t.Error(message, err)
	}
	// The next upload replaces the tab, so the labels go away by themselves.
	plan := w.must(true)
	if text := strings.Join(plan.Pairs[1].Warnings, "\n"); !strings.Contains(text, "Bỏ 2 Desc") {
		t.Errorf("%q", text)
	}
	if err := w.apply(plan); err != nil || w.fake.Cells("upload_vi")[1][2] != "" {
		t.Error(err)
	}
	w.fake.Fail = func(op string) sheets.Failure {
		if op == "structure" {
			return sheets.Refused
		}
		return sheets.None
	}
	if _, err := send(TextLength, Finding{"a", "vi"}); err == nil {
		t.Error("không báo lỗi ghi")
	}
}
