// Package locale reads, compares and rewrites I2 Localization assets.
//
// Only mTerms and mLanguages are ever replaced. Every other byte of the Unity
// file, and the formatting of unchanged fields, stays as it was.
package locale

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"unicode/utf16"
	"unicode/utf8"

	"importlocalize/internal/pytext"
)

var utf8BOM = []byte("\xef\xbb\xbf")

// Dicegeon's I2 enum with TextMeshPro enabled (no NGUI/TK2D/SVG).
var termTypes = []string{"Text", "Font", "Texture", "AudioClip", "GameObject", "Sprite",
	"Material", "Child", "Mesh", "TextMeshPFont", "Object", "Video"}

var (
	defaultCodes = map[string]string{"English": "en", "Vietnamese": "vi", "Portuguese": "pt", "Portuguese/Brazil": "pt-br"}
	fallbacks    = map[string]string{"XBox": "Controller", "PS4": "Controller", "OculusVR": "VR",
		"ViveVR": "VR", "GearVR": "VR", "Android": "Touch", "IOS": "Touch"}
	topField = regexp.MustCompile(`(?m)^    ([\p{L}_][\p{L}\p{N}_]*):[^\r\n]*(?:\r?\n|$)`)
	special  = regexp.MustCompile(`\[i2s_([^\]]+)\]`)
	keyParts = regexp.MustCompile(`^(.+)\[([^\]]*)\]$`)
	langPart = regexp.MustCompile(`^(.+?)\s*\[([^\]]+)\]$`)
)

type Term struct {
	Key         string
	Type        int
	Description string
	Texts       []string // one per language, after the legacy Touch fallback
	rec         record
}

type Language struct {
	Name, Code string
	Disabled   bool
	rec        record
}

type Asset struct {
	Path      string
	Original  []byte
	Terms     []Term
	Languages []Language

	text                         string // Original without a byte order mark
	spans                        map[string][2]int
	termsHeader, languagesHeader string
	sortRows, variantRows        bool
}

func (a *Asset) Name() string { return filepath.Base(a.Path) }

func (a *Asset) section(name string) string {
	span := a.spans[name]
	return a.text[span[0]:span[1]]
}

// encode restores the byte order mark of the original file.
func (a *Asset) encode(text string) []byte {
	if bytes.HasPrefix(a.Original, utf8BOM) {
		return append(slices.Clone(utf8BOM), text...)
	}
	return []byte(text)
}

func ResolvePath(path string) string {
	if full, err := filepath.Abs(path); err == nil {
		path = full
	}
	if real, err := filepath.EvalSymlinks(path); err == nil {
		path = real
	}
	return path
}

func ReadAsset(path string) (*Asset, error) {
	path = ResolvePath(path)
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	asset, err := parseAsset(path, raw)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", filepath.Base(path), err)
	}
	return asset, nil
}

// ReadAssets parses files in parallel and keeps their order. The first failing file wins.
func ReadAssets(ctx context.Context, paths []string) ([]*Asset, error) {
	assets, errs := make([]*Asset, len(paths)), make([]error, len(paths))
	var wait sync.WaitGroup
	slots := make(chan struct{}, max(1, runtime.NumCPU()/2))
	for i, path := range paths {
		wait.Go(func() {
			slots <- struct{}{}
			defer func() { <-slots }()
			if errs[i] = ctx.Err(); errs[i] == nil {
				assets[i], errs[i] = ReadAsset(path)
			}
		})
	}
	wait.Wait()
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	for _, err := range errs {
		if err != nil {
			return nil, err
		}
	}
	return assets, nil
}

func parseAsset(path string, raw []byte) (*Asset, error) {
	if !utf8.Valid(raw) {
		return nil, errors.New("file không phải văn bản UTF-8.")
	}
	a := &Asset{Path: path, Original: raw, text: string(bytes.TrimPrefix(raw, utf8BOM)), spans: map[string][2]int{}}
	if strings.Count(a.text, "\n--- ") != 1 || !strings.Contains(strings.ReplaceAll(a.text, "\r\n", "\n"), "\n  mSource:\n") {
		return nil, errors.New("Cần một LanguageSourceAsset Unity dạng YAML text.")
	}
	matches := topField.FindAllStringSubmatchIndex(a.text, -1)
	for i, m := range matches {
		end := len(a.text)
		if i+1 < len(matches) {
			end = matches[i+1][0]
		}
		name := a.text[m[2]:m[3]]
		if _, repeated := a.spans[name]; repeated {
			return nil, errors.New("Không tìm thấy mTerms/mLanguages hợp lệ.")
		}
		a.spans[name] = [2]int{m[0], end}
	}
	for _, name := range []string{"mTerms", "mLanguages"} {
		if _, ok := a.spans[name]; !ok {
			return nil, errors.New("Không tìm thấy mTerms/mLanguages hợp lệ.")
		}
	}
	var languages, terms []record
	var err error
	if a.languagesHeader, languages, err = parseRecords(a.section("mLanguages"), "mLanguages"); err != nil {
		return nil, err
	}
	if a.termsHeader, terms, err = parseRecords(a.section("mTerms"), "mTerms"); err != nil {
		return nil, err
	}
	if len(languages) == 0 {
		return nil, errors.New("Asset thiếu danh sách term hoặc ngôn ngữ.")
	}
	codes := map[string]bool{}
	for _, rec := range languages {
		language := Language{Name: rec.text("Name", ""), Code: rec.text("Code", ""), rec: rec}
		if language.Name == "" || language.Code == "" {
			return nil, errors.New("Ngôn ngữ phải có Name và Code.")
		}
		flags, err := strconv.Atoi(rec.text("Flags", "0"))
		if err != nil {
			return nil, errors.New("Flags của ngôn ngữ không hợp lệ.")
		}
		language.Disabled = flags&1 != 0
		code := pytext.Fold(language.Code)
		if codes[code] {
			return nil, errors.New("Asset có mã ngôn ngữ trùng nhau.")
		}
		codes[code] = true
		a.Languages = append(a.Languages, language)
	}
	a.Terms = make([]Term, len(terms))
	for i, rec := range terms {
		key, texts := rec.get("Term"), rec.get("Languages")
		if key == nil || key.isList || key.opaque || texts == nil || !texts.isList || texts.opaque || len(texts.list) != len(languages) {
			return nil, errors.New("Term có cấu trúc hoặc số lượng bản dịch không hợp lệ.")
		}
		kind, err := strconv.Atoi(rec.text("TermType", "0"))
		if err != nil || kind < 0 || kind >= len(termTypes) {
			return nil, errors.New("TermType không thuộc cấu hình I2 của Dicegeon.")
		}
		term := Term{Key: key.value, Type: kind, Description: rec.text("Description", ""), Texts: texts.list, rec: rec}
		if touch := rec.get("Languages_Touch"); touch != nil && len(touch.list) > 0 {
			term.Texts = slices.Clone(texts.list)
			for j, value := range touch.list[:min(len(touch.list), len(languages))] {
				if term.Texts[j] == "" {
					term.Texts[j] = value
				}
			}
		}
		a.Terms[i] = term
	}
	a.sortRows, a.variantRows = a.enabled("Spreadsheet_SortRows"), a.enabled("Spreadsheet_SpecializationAsRows")
	return a, nil
}

func (a *Asset) enabled(name string) bool {
	if _, ok := a.spans[name]; !ok {
		return true
	}
	first, _, _ := strings.Cut(a.section(name), "\n")
	_, value, _ := strings.Cut(first, ":")
	return strings.TrimSpace(value) != "0"
}

// ---- I2 specializations: "text[i2s_Touch]touch text" ----------------------

type variant struct{ name, text string }

func specializations(text string) []variant {
	if !strings.Contains(text, "[i2s_") {
		return []variant{{"Any", text}}
	}
	matches := special.FindAllStringSubmatchIndex(text, -1)
	if matches == nil {
		return []variant{{"Any", text}}
	}
	out := []variant{{"Any", text[:matches[0][0]]}}
	for i, m := range matches {
		end := len(text)
		if i+1 < len(matches) {
			end = matches[i+1][0]
		}
		out = setVariant(out, text[m[2]:m[3]], text[m[1]:end])
	}
	return out
}

func setVariant(list []variant, name, text string) []variant {
	for i := range list {
		if list[i].name == name {
			list[i].text = text
			return list
		}
	}
	return append(list, variant{name, text})
}

func setTranslation(text, value, name string) string {
	var tail strings.Builder
	any := ""
	for _, v := range setVariant(specializations(text), name, value) {
		if v.name == "Any" {
			any = v.text
		} else if v.text != "" {
			tail.WriteString("[i2s_" + v.name + "]" + v.text)
		}
	}
	return any + tail.String()
}

func getTranslation(text, name string) string {
	parts := specializations(text)
	for {
		for _, v := range parts {
			if v.name == name {
				return strings.ReplaceAll(strings.ReplaceAll(v.text, "[i2nt]", ""), "[/i2nt]", "")
			}
		}
		if name = fallbacks[name]; name == "" {
			name = "Any"
		}
	}
}

// eachText yields one row per specialization, exactly as I2 exports them.
func (a *Asset) eachText(t *Term, yield func(key string, texts []string)) {
	if !a.variantRows {
		yield(t.Key, t.Texts)
		return
	}
	var names []string
	for _, text := range t.Texts {
		for _, v := range specializations(text) {
			if !slices.Contains(names, v.name) {
				names = append(names, v.name)
			}
		}
	}
	for _, name := range names {
		key := t.Key
		if name != "Any" {
			key += "[" + name + "]"
		}
		texts := make([]string, len(t.Texts))
		for i, text := range t.Texts {
			texts[i] = getTranslation(text, name)
		}
		yield(key, texts)
	}
}

func unescapeBreaks(s string) string { return strings.ReplaceAll(s, `\n`, "\n") }

// compareUTF16 is C#'s ordinal string order.
func compareUTF16(a, b string) int {
	for i := 0; i < len(a) && i < len(b); i++ {
		if a[i] != b[i] {
			if a[i] < utf8.RuneSelf && b[i] < utf8.RuneSelf {
				return int(a[i]) - int(b[i])
			}
			return slices.Compare(utf16.Encode([]rune(a)), utf16.Encode([]rune(b)))
		}
	}
	return len(a) - len(b)
}

// Rows is the table I2 would export: Key, Type, Desc and one column per language.
func (a *Asset) Rows() [][]string {
	header := []string{"Key", "Type", "Desc"}
	for _, language := range a.Languages {
		label := language.Name
		if defaultCodes[language.Name] != pytext.Fold(language.Code) {
			label += " [" + language.Code + "]"
		}
		if language.Disabled {
			label = "$" + label
		}
		header = append(header, label)
	}
	order := make([]*Term, len(a.Terms))
	for i := range a.Terms {
		order[i] = &a.Terms[i]
	}
	if a.sortRows {
		slices.SortStableFunc(order, func(x, y *Term) int { return compareUTF16(x.Key, y.Key) })
	}
	rows := make([][]string, 1, len(order)+1)
	rows[0] = header
	for _, term := range order {
		a.eachText(term, func(key string, texts []string) {
			row := append([]string{key, termTypes[term.Type], term.Description}, texts...)
			for i := range row {
				row[i] = unescapeBreaks(row[i])
			}
			rows = append(rows, row)
		})
	}
	return rows
}

func readFolder(ctx context.Context, folder string) ([]string, []*Asset, error) {
	paths, err := AssetPaths(folder)
	if err != nil {
		return nil, nil, err
	}
	if len(paths) == 0 {
		return nil, nil, fmt.Errorf("Không có file locale_*.asset trong %s.", folder)
	}
	assets, err := ReadAssets(ctx, paths)
	return paths, assets, err
}
