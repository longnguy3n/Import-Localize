package main

import (
	"bytes"
	"context"
	"os"
	"path/filepath"

	"importlocalize/internal/locale"
)

const sampleAsset = "%YAML 1.1\n--- !u!114 &1\nMonoBehaviour:\n  mSource:\n    mTerms:\n    - Term: hello\n      TermType: 0\n" +
	"      Description: \n      Languages:\n      - Xin chào\n      Flags: 00\n      Languages_Touch: []\n    mLanguages:\n" +
	"    - Name: Vietnamese\n      Code: vi\n      Flags: 0\n"

// selfTest proves that this executable can read and rewrite an asset on this machine.
func selfTest() int {
	dir, err := os.MkdirTemp("", "import-localize-test-")
	if err != nil {
		return 1
	}
	defer os.RemoveAll(dir)
	path := filepath.Join(dir, "locale_vi.asset")
	if os.WriteFile(path, []byte(sampleAsset), 0o644) != nil {
		return 2
	}
	assets, err := locale.ReadAssets(context.Background(), []string{path})
	if err != nil {
		return 3
	}
	rows := assets[0].Rows()
	rows[1][3] = "Chào"
	change, err := assets[0].Import(rows, true, true)
	if err != nil {
		return 4
	}
	plan := &locale.Plan{Changes: []*locale.FileChange{change}}
	if _, err := plan.Apply(filepath.Join(dir, "backup"), nil); err != nil {
		return 5
	}
	got, _ := os.ReadFile(path)
	if !bytes.Equal(got, bytes.Replace([]byte(sampleAsset), []byte("Xin chào"), []byte("Chào"), 1)) {
		return 6
	}
	if _, err := frontend.ReadFile("frontend/index.html"); err != nil {
		return 7
	}
	return 0
}
