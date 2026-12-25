package locale

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"

	"importlocalize/internal/pytext"
)

var (
	codeOnly     = regexp.MustCompile(`(?i)^[a-z]{2,3}(?:[-_][a-z]{4})?(?:[-_](?:[a-z]{2}|[0-9]{3}))?$`)
	labelAndCode = regexp.MustCompile(`^(.*?)\s*\[([^\[\]]+)\]$`)
	trailingCode = regexp.MustCompile(`\[([^\]]+)\]\s*$`)

	regionalNames = map[string]string{
		"portuguese (brazil)": "pt-br", "portuguese/brazil": "pt-br", "brazilian portuguese": "pt-br",
		"portuguese (portugal)": "pt-pt", "portuguese/portugal": "pt-pt",
		"chinese (simplified)": "zh-hans", "chinese (traditional)": "zh-hant",
	}
	metadata = set("key", "term", "type", "termtype", "desc", "description", "id", "flags", "comment",
		"comments", "note", "notes", "context")
	keyColumns = set("key", "term", "technical key", "id")
)

func set(values ...string) map[string]bool {
	out := make(map[string]bool, len(values))
	for _, v := range values {
		out[v] = true
	}
	return out
}

var languageAliases = sync.OnceValue(func() map[string]string {
	aliases := map[string]string{}
	for code, names := range languageCodes {
		aliases[code] = code
		for _, name := range names {
			aliases[pytext.Unaccented(name)] = code
		}
	}
	for name, code := range map[string]string{"portuguese/brazil": "pt", "portuguese (brazil)": "pt",
		"brazilian portuguese": "pt", "chinese (simplified)": "zh", "chinese (traditional)": "zh", "tieng bo dao nha": "pt"} {
		aliases[name] = code
	}
	return aliases
})

func NormalizeCode(code string) (string, error) {
	if !codeOnly.MatchString(code) {
		return "", fmt.Errorf("Mã ngôn ngữ không hợp lệ: '%s'.", code)
	}
	return looseCode(code), nil
}

func looseCode(code string) string {
	return pytext.Fold(strings.ReplaceAll(pytext.Strip(code), "_", "-"))
}

func hasFoldPrefix(s, prefix string) bool {
	return len(s) >= len(prefix) && strings.EqualFold(s[:len(prefix)], prefix)
}

// TabCode returns the locale of an upload_* or export_* tab.
func TabCode(title, role string) (string, error) {
	prefix := role + "_"
	if !hasFoldPrefix(title, prefix) {
		return "", fmt.Errorf("'%s' phải có dạng %s<mã ngôn ngữ>.", title, prefix)
	}
	return NormalizeCode(title[len(prefix):])
}

func isLocaleFile(name string) bool {
	return strings.EqualFold(filepath.Ext(name), ".asset") && hasFoldPrefix(name, "locale_")
}

func AssetCode(path string) (string, error) {
	name := filepath.Base(path)
	if !isLocaleFile(name) {
		return "", fmt.Errorf("%s: tên asset phải có dạng locale_<mã ngôn ngữ>.asset.", name)
	}
	code, err := NormalizeCode(name[len("locale_") : len(name)-len(".asset")])
	if err != nil {
		return "", fmt.Errorf("%s: %w", name, err)
	}
	return code, nil
}

func labelCode(label, expected string) string {
	name := pytext.Fold(pytext.Strip(label))
	// Unity uses script names for the mainland China and Taiwan locales.
	if name == "chinese (simplified)" && expected == "zh-cn" || name == "chinese (traditional)" && expected == "zh-tw" {
		return expected
	}
	if code := regionalNames[name]; code != "" {
		return code
	}
	if code, err := NormalizeCode(label); err == nil {
		return code
	}
	return languageAliases()[pytext.Unaccented(label)]
}

func agrees(label, code string) bool {
	family, _, _ := strings.Cut(code, "-")
	return label == code || label == family
}

// CheckLanguage requires one language whose code matches the file name.
func (a *Asset) CheckLanguage() (string, error) {
	expected, err := AssetCode(a.Path)
	if err != nil {
		return "", err
	}
	name := filepath.Base(a.Path)
	if len(a.Languages) != 1 {
		return "", fmt.Errorf("%s: mỗi asset truyền theo mã cần chứa đúng một ngôn ngữ.", name)
	}
	language := a.Languages[0]
	code, err := NormalizeCode(language.Code)
	if err != nil {
		return "", err
	}
	if code != expected {
		return "", fmt.Errorf("%s: tên file mang mã %s, còn mLanguages.Code là %s.", name, expected, code)
	}
	if label := labelCode(language.Name, code); label != "" && !agrees(label, code) {
		return "", fmt.Errorf("%s: tên ngôn ngữ '%s' không khớp mLanguages.Code '%s'.", name, language.Name, code)
	}
	return code, nil
}

// CheckHeader requires a key column and exactly one translation column for code.
func CheckHeader(header []string, code, source, languageName string) error {
	expected, err := NormalizeCode(code)
	if err != nil {
		return err
	}
	if source == "" {
		source = "Bảng " + code
	}
	if len(header) == 0 || !keyColumns[pytext.Fold(strings.TrimPrefix(pytext.Strip(header[0]), "\ufeff"))] {
		return fmt.Errorf("%s: thiếu cột key ở đầu bảng.", source)
	}
	var labels []string
	for _, column := range header[1:] {
		label := pytext.Strip(strings.TrimPrefix(pytext.Strip(column), "$"))
		// "id" is also a valid language (Indonesian) after the key column.
		if name := pytext.Fold(label); metadata[name] && !keyColumns[name] {
			continue
		}
		labels = append(labels, label)
	}
	if len(labels) != 1 || labels[0] == "" {
		return fmt.Errorf("%s: cần đúng một cột bản dịch cho mã '%s'.", source, code)
	}
	label, declared := labels[0], ""
	if m := labelAndCode.FindStringSubmatch(label); m != nil {
		if declared, err = NormalizeCode(m[2]); err != nil {
			return err
		}
		if named := labelCode(pytext.Strip(m[1]), declared); named != "" && !agrees(named, declared) {
			return fmt.Errorf("%s: tên và mã ngôn ngữ trong cột '%s' không khớp nhau.", source, label)
		}
	} else if declared = labelCode(label, expected); declared == "" && languageName != "" &&
		pytext.Fold(label) == pytext.Fold(pytext.Strip(languageName)) {
		declared = expected
	}
	if declared != expected {
		return fmt.Errorf("%s: cột '%s' không khớp mã '%s'.", source, label, code)
	}
	return nil
}

// TextColumn finds the translation column of a header accepted by CheckHeader.
func TextColumn(header []string) int {
	for i := 1; i < len(header); i++ {
		name := pytext.Fold(pytext.Strip(strings.TrimPrefix(pytext.Strip(header[i]), "$")))
		if !metadata[name] || keyColumns[name] {
			return i
		}
	}
	return -1
}

// DescColumn finds the note column, or -1.
func DescColumn(header []string) int {
	return slices.IndexFunc(header, func(h string) bool {
		name := pytext.Fold(pytext.Strip(h))
		return name == "desc" || name == "description"
	})
}

func declaredLanguage(header string) string {
	token := pytext.Strip(strings.TrimPrefix(pytext.Strip(header), "$"))
	if m := trailingCode.FindStringSubmatch(token); m != nil {
		token = m[1]
	}
	name := pytext.Unaccented(token)
	if code := languageAliases()[name]; code != "" {
		return code
	}
	if i := strings.IndexAny(name, "-_"); i >= 0 {
		return languageAliases()[name[:i]]
	}
	return ""
}

// ScanFolder lists the folder's own locale assets. It never picks a winner between duplicates.
func ScanFolder(folder string) (paths, issues []string) {
	if folder == "" {
		return nil, nil
	}
	entries, err := os.ReadDir(folder)
	if err != nil {
		return nil, []string{fmt.Sprintf("Không đọc được thư mục %s: %v", folder, err)}
	}
	slices.SortStableFunc(entries, func(a, b os.DirEntry) int {
		return strings.Compare(pytext.Fold(a.Name()), pytext.Fold(b.Name()))
	})
	byCode, codes := map[string][]string{}, []string{}
	for _, entry := range entries {
		path := filepath.Join(folder, entry.Name())
		if !isLocaleFile(entry.Name()) {
			continue
		}
		if info, err := os.Stat(path); err != nil || !info.Mode().IsRegular() {
			continue
		}
		code, err := AssetCode(path)
		if err != nil {
			issues = append(issues, err.Error())
			continue
		}
		if byCode[code] == nil {
			codes = append(codes, code)
		}
		byCode[code] = append(byCode[code], path)
	}
	slices.Sort(codes)
	for _, code := range codes {
		if group := byCode[code]; len(group) == 1 {
			paths = append(paths, group[0])
		} else {
			names := make([]string, len(group))
			for i, path := range group {
				names[i] = filepath.Base(path)
			}
			issues = append(issues, "Nhiều file cùng mã "+code+": "+strings.Join(names, ", "))
		}
	}
	return paths, issues
}

// AssetPaths is ScanFolder for callers that need every file to be unambiguous.
func AssetPaths(folder string) ([]string, error) {
	paths, issues := ScanFolder(folder)
	if issues != nil {
		return nil, fmt.Errorf("%s", strings.Join(issues, "\n"))
	}
	return paths, nil
}
