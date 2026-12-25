package locale

import (
	"bytes"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"importlocalize/internal/pytext"
)

// StaleError means an input or target no longer matches what the user reviewed.
type StaleError struct{ Msg string }

func (e *StaleError) Error() string { return e.Msg }

func Stale(format string, args ...any) error { return &StaleError{fmt.Sprintf(format, args...)} }

func IsStale(err error) bool {
	var stale *StaleError
	return errors.As(err, &stale)
}

type Selection struct {
	Folder string
	Paths  []string
}

// Plan is a set of reviewed file writes with everything they were based on.
type Plan struct {
	Changes    []*FileChange
	Sources    map[string][]byte
	Selections []Selection
}

type Progress func(percent int, message string)

func (p Progress) Report(percent int, message string) {
	if p != nil {
		p(percent, message)
	}
}

func CheckSelections(selections []Selection) error {
	for _, s := range selections {
		paths, issues := ScanFolder(s.Folder)
		if issues != nil {
			return Stale("%s", strings.Join(issues, "\n"))
		}
		id := func(list []string) []string {
			out := make([]string, len(list))
			for i, path := range list {
				out[i] = pytext.Fold(ResolvePath(path))
			}
			slices.Sort(out)
			return out
		}
		if !slices.Equal(id(paths), id(s.Paths)) {
			return Stale("Danh sách file trong %s đã thay đổi. Quét lại thư mục rồi xem trước.", s.Folder)
		}
	}
	return nil
}

func unchanged(path string, expected []byte) (bool, error) {
	raw, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return expected == nil, nil
	}
	return err == nil && expected != nil && bytes.Equal(raw, expected), err
}

// CheckSources fails if any file changed since it was read.
func CheckSources(sources map[string][]byte) error {
	paths := make([]string, 0, len(sources))
	for path := range sources {
		paths = append(paths, path)
	}
	slices.Sort(paths)
	for _, path := range paths {
		if same, err := unchanged(path, sources[path]); err != nil {
			return err
		} else if !same {
			return Stale("%s đã thay đổi sau khi xem trước. Hãy xem trước lại.", filepath.Base(path))
		}
	}
	return nil
}

func stage(path string, data []byte) (string, error) {
	file, err := os.CreateTemp(filepath.Dir(path), ".import-localize-*.tmp")
	if err != nil {
		return "", err
	}
	_, err = file.Write(data)
	return file.Name(), errors.Join(err, file.Sync(), file.Close())
}

// Apply checks every file, backs up, stages, then replaces. On failure it restores what it wrote.
func (p *Plan) Apply(backupRoot string, progress Progress) (backup string, err error) {
	targets := map[string]bool{}
	for _, change := range p.Changes {
		targets[pytext.Fold(change.Path)] = true
	}
	if len(p.Changes) == 0 || len(targets) != len(p.Changes) {
		return "", errors.New("Kế hoạch rỗng hoặc có đường dẫn đích trùng nhau.")
	}
	expected := map[string][]byte{}
	for path, raw := range p.Sources {
		expected[path] = raw
	}
	for _, change := range p.Changes {
		expected[change.Path] = change.Before
	}
	total, done := 2*len(p.Changes)+2, 0
	step := func(message string) {
		progress.Report(done*100/total, message)
		done++
	}
	check := func() error {
		if err := CheckSelections(p.Selections); err != nil {
			return err
		}
		return CheckSources(expected)
	}
	step("Đang kiểm tra các file trước khi ghi…")
	if err := check(); err != nil {
		return "", err
	}
	id := make([]byte, 4)
	rand.Read(id)
	backup = filepath.Join(backupRoot, time.Now().Format("20060102-150405-")+hex.EncodeToString(id))
	if err := os.MkdirAll(backupRoot, 0o755); err != nil {
		return "", err
	}
	if err := os.Mkdir(backup, 0o755); err != nil {
		return "", err
	}

	var staged []string
	written := 0
	defer func() {
		for _, path := range staged {
			os.Remove(path) // already gone when it became the target
		}
		if err == nil {
			progress.Report(100, "Hoàn tất ghi dữ liệu và dọn file tạm.")
			return
		}
		var failures []string
		for _, change := range slices.Backward(p.Changes[:written]) {
			if failure := change.restore(); failure != nil {
				failures = append(failures, fmt.Sprintf("%s: %v", change.Path, failure))
			}
		}
		detail := "\nCác file đã ghi đã được khôi phục."
		if failures != nil {
			detail = "\nKhông tự khôi phục được: " + strings.Join(failures, "; ")
		}
		message := fmt.Sprintf("Ghi thất bại: %v%s\nBản sao lưu: %s", err, detail, backup)
		if failures != nil || IsStale(err) {
			err = &StaleError{message}
		} else {
			err = errors.New(message)
		}
	}()

	type entry struct {
		Path   string  `json:"path"`
		Backup *string `json:"backup"`
	}
	var manifest []entry
	for i, change := range p.Changes {
		step("Đang sao lưu và chuẩn bị: " + filepath.Base(change.Path))
		item := entry{Path: change.Path}
		if change.Before != nil {
			name := fmt.Sprintf("%03d_%s.bak", i, filepath.Base(change.Path))
			if err := os.WriteFile(filepath.Join(backup, name), change.Before, 0o644); err != nil {
				return backup, err
			}
			item.Backup = &name
		}
		manifest = append(manifest, item)
		path, err := stage(change.Path, change.After)
		if path != "" {
			staged = append(staged, path)
		}
		if err != nil {
			return backup, err
		}
	}
	data, err := json.MarshalIndent(manifest, "", "  ")
	if err == nil {
		err = os.WriteFile(filepath.Join(backup, "manifest.json"), data, 0o644)
	}
	if err != nil {
		return backup, err
	}
	step("Đang kiểm tra lại trước khi ghi…")
	if err := check(); err != nil {
		return backup, err
	}
	for i, change := range p.Changes {
		step("Đang ghi: " + filepath.Base(change.Path))
		if same, err := unchanged(change.Path, change.Before); err != nil {
			return backup, err
		} else if !same {
			return backup, Stale("%s vừa thay đổi trước khi ghi.", filepath.Base(change.Path))
		}
		if err := os.Rename(staged[i], change.Path); err != nil {
			return backup, err
		}
		written++
	}
	return backup, nil
}

func (c *FileChange) restore() error {
	if same, err := unchanged(c.Path, c.After); err != nil {
		return err
	} else if !same {
		return errors.New("File đã được ứng dụng khác sửa sau khi ghi")
	}
	if c.Before == nil {
		return os.Remove(c.Path)
	}
	path, err := stage(c.Path, c.Before)
	if err == nil {
		err = os.Rename(path, c.Path)
	}
	if err != nil {
		os.Remove(path)
	}
	return err
}
