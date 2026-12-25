package locale

import (
	"bytes"
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"sync"
	"unicode/utf8"

	"golang.org/x/text/unicode/norm"

	"importlocalize/internal/pytext"
)

// Read-only DG v2 terminology audit, implementing DG/support/mapping.README.txt.
// Ambiguous prose always stays a review item. The external file supplies data only.

//go:embed mapping.schema.json
var schemaJSON []byte

type mappingEntry struct {
	ID              string              `json:"id"`
	Keys            []string            `json:"keys"`
	ContextRequired bool                `json:"context_required"`
	Translations    map[string]string   `json:"translations"`
	Aliases         map[string][]string `json:"aliases"`
	Variants        []struct{ Locale, Text, Condition string }
	Rejected        []struct {
		Locale, Condition string
		Forms             []string
	}
}

type mappingData struct {
	Version   string          `json:"schema_version"`
	Locales   []string        `json:"locales"`
	Entries   []*mappingEntry `json:"entries"`
	Overrides []struct {
		ID      string `json:"id"`
		EntryID string `json:"entry_id"`
		Value   string `json:"value"`
	} `json:"key_overrides"`
	Abbreviations []struct {
		EntryID    string                     `json:"entry_id"`
		Expansions map[string]json.RawMessage `json:"expansions"`
	} `json:"abbreviations"`
	Rules []struct {
		ID         string `json:"id"`
		Prefix     string `json:"key_prefix"`
		Suffix     string `json:"key_suffix"`
		BaseSuffix string `json:"base_key_suffix"`
		Output     string `json:"output_suffix"`
	} `json:"derivation_rules"`
}

func normalize(text string) string {
	return pytext.Squash(strings.ReplaceAll(pytext.Fold(norm.NFC.String(text)), "’", "'"))
}

// checkSchema supports only what the bundled schema uses.
func checkSchema(value any, schema, root map[string]any, at string) error {
	if ref, ok := schema["$ref"].(string); ok {
		target := root
		for _, part := range strings.Split(ref, "/")[1:] {
			target = target[part].(map[string]any)
		}
		return checkSchema(value, target, root, at)
	}
	kind := "other"
	switch value.(type) {
	case map[string]any:
		kind = "object"
	case []any:
		kind = "array"
	case string:
		kind = "string"
	case bool:
		kind = "boolean"
	}
	same := func(a, b any) bool { return bytes.Equal(jsonOf(a), jsonOf(b)) }
	if want, ok := schema["type"]; ok && want != kind {
		return fmt.Errorf("%s: sai kiểu dữ liệu", at)
	}
	if want, ok := schema["const"]; ok && !same(want, value) {
		return fmt.Errorf("%s: giá trị/cấu hình chưa được hỗ trợ", at)
	}
	if options, ok := schema["enum"].([]any); ok && !slices.ContainsFunc(options, func(o any) bool { return same(o, value) }) {
		return fmt.Errorf("%s: giá trị không hợp lệ", at)
	}
	limit := func(name string) int { n, _ := schema[name].(float64); return int(n) }
	switch value := value.(type) {
	case map[string]any:
		if required, ok := schema["required"].([]any); ok {
			for _, name := range required {
				if _, ok := value[name.(string)]; !ok {
					return fmt.Errorf("%s: thiếu trường bắt buộc %s", at, name)
				}
			}
		}
		properties, _ := schema["properties"].(map[string]any)
		for name, item := range value {
			next, known := properties[name].(map[string]any)
			if !known {
				if schema["additionalProperties"] == false {
					return fmt.Errorf("%s: trường %s chưa được hỗ trợ", at, name)
				}
				if next, known = schema["additionalProperties"].(map[string]any); !known {
					continue
				}
			}
			if err := checkSchema(item, next, root, at+"."+name); err != nil {
				return err
			}
		}
	case []any:
		if len(value) < limit("minItems") {
			return fmt.Errorf("%s: danh sách rỗng", at)
		}
		seen := map[string]bool{}
		for i, item := range value {
			if schema["uniqueItems"] == true {
				id := string(jsonOf(item))
				if seen[id] {
					return fmt.Errorf("%s: giá trị trùng", at)
				}
				seen[id] = true
			}
			if items, ok := schema["items"].(map[string]any); ok {
				if err := checkSchema(item, items, root, fmt.Sprintf("%s[%d]", at, i)); err != nil {
					return err
				}
			}
		}
	case string:
		pattern, _ := schema["pattern"].(string)
		if utf8.RuneCountInString(value) < limit("minLength") || pattern != "" && !regexp.MustCompile(pattern).MatchString(value) {
			return fmt.Errorf("%s: chuỗi không hợp lệ", at)
		}
	}
	return nil
}

func jsonOf(value any) []byte {
	data, _ := json.Marshal(value) // decoded JSON always encodes; object keys are sorted
	return data
}

func loadMapping(path string) (*mappingData, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("Không đọc được mapping: %w", err)
	}
	raw = bytes.TrimPrefix(raw, utf8BOM)
	var value, schema map[string]any
	if err := json.Unmarshal(raw, &value); err != nil {
		return nil, errors.New("Mapping không phải JSON hợp lệ.")
	}
	if value["schema_version"] != "2.0.0" {
		return nil, errors.New("Chỉ hỗ trợ mapping schema_version 2.0.0")
	}
	if err := json.Unmarshal(schemaJSON, &schema); err != nil {
		return nil, err
	}
	if err := checkSchema(value, schema, schema, "mapping"); err != nil {
		return nil, err
	}
	data := &mappingData{}
	if err := json.Unmarshal(raw, data); err != nil {
		return nil, err
	}
	locales := set(data.Locales...)
	for _, code := range []string{"en", "vi", "pt-BR"} {
		if !locales[code] {
			return nil, errors.New("mapping.locales: thiếu en, vi hoặc pt-BR")
		}
	}
	ids, signatures := map[string]bool{}, map[[3]string]bool{}
	for _, e := range data.Entries {
		if ids[e.ID] {
			return nil, errors.New("Mapping chứa ID trùng")
		}
		ids[e.ID] = true
	}
	for _, e := range data.Entries {
		terms := map[string][]string{}
		for code, text := range e.Translations {
			terms[code] = append(terms[code], text)
		}
		for code, aliases := range e.Aliases {
			terms[code] = append(terms[code], aliases...)
		}
		for _, v := range e.Variants {
			terms[v.Locale] = append(terms[v.Locale], nil...)
		}
		for _, r := range e.Rejected {
			terms[r.Locale] = append(terms[r.Locale], nil...)
		}
		for code := range terms {
			if !locales[code] {
				return nil, fmt.Errorf("%s: ngôn ngữ chưa khai báo trong mapping.locales", e.ID)
			}
		}
		signature := [3]string{e.Translations["en"], e.Translations["vi"], e.Translations["pt-BR"]}
		if signatures[signature] {
			return nil, errors.New("Mapping chứa bản dịch chuẩn trùng toàn bộ")
		}
		signatures[signature] = true
		if strings.HasSuffix(e.Translations["en"], " +") || slices.ContainsFunc(e.Keys, func(k string) bool { return strings.Contains(k, "_plus_") }) {
			return nil, errors.New("Mapping lưu bản nâng cấp thay vì dùng derivation_rules")
		}
		for _, list := range terms {
			for _, text := range list {
				if normalize(text) == "" || text != pytext.Strip(text) || !norm.NFC.IsNormalString(text) {
					return nil, fmt.Errorf("Mapping có thuật ngữ rỗng/chưa chuẩn hóa: %s", e.ID)
				}
			}
		}
	}
	overrides, rules := map[string]bool{}, map[string]bool{}
	for _, r := range data.Overrides {
		if !ids[r.EntryID] {
			return nil, fmt.Errorf("Mapping tham chiếu ID không tồn tại: %s", r.EntryID)
		}
		if overrides[r.ID] {
			return nil, errors.New("Mapping có rule ID trùng trong key_overrides")
		}
		overrides[r.ID] = true
	}
	for _, r := range data.Abbreviations {
		if !ids[r.EntryID] {
			return nil, fmt.Errorf("Mapping tham chiếu ID không tồn tại: %s", r.EntryID)
		}
		for code := range r.Expansions {
			if !locales[code] {
				return nil, errors.New("Mapping có viết tắt dùng ngôn ngữ chưa khai báo trong mapping.locales")
			}
		}
	}
	for _, r := range data.Rules {
		if rules[r.ID] {
			return nil, errors.New("Mapping có rule ID trùng trong derivation_rules")
		}
		rules[r.ID] = true
		if r.Suffix == r.BaseSuffix {
			return nil, errors.New("Derivation rule phải dẫn tới key gốc khác")
		}
	}
	return data, nil
}

// ---- finding terms inside text --------------------------------------------

func asciiLetter(c byte) bool { return c|0x20 >= 'a' && c|0x20 <= 'z' }
func asciiAlnum(c byte) bool  { return asciiLetter(c) || c >= '0' && c <= '9' }

func wordBefore(s string, i int) (rune, bool) {
	r, n := utf8.DecodeLastRuneInString(s[:i])
	return r, n > 0 && pytext.IsWord(r)
}

func wordAfter(s string, i int) (rune, bool) {
	r, n := utf8.DecodeRuneInString(s[i:])
	return r, n > 0 && pytext.IsWord(r)
}

// identifier matches words such as technical_key at s[i:].
func identifier(s string, i int) int {
	if _, joined := wordBefore(s, i); joined || !asciiLetter(s[i]) {
		return 0
	}
	end, parts := i, 0
	for end < len(s) && asciiAlnum(s[end]) {
		end++
	}
	for end+1 < len(s) && s[end] == '_' && asciiAlnum(s[end+1]) {
		parts++
		for end++; end < len(s) && asciiAlnum(s[end]); end++ {
		}
	}
	if _, joined := wordAfter(s, end); parts == 0 || joined {
		return 0
	}
	return end - i
}

// chunks splits text around tags, placeholders and technical identifiers.
func chunks(text string) (out []string) {
	start := 0
	add := func(end int) {
		if pytext.Strip(text[start:end]) != "" {
			out = append(out, normalize(text[start:end]))
		}
	}
	for i := 0; i < len(text); {
		size := 0
		switch c := text[i]; {
		case c == '<':
			size = strings.IndexByte(text[i:], '>') + 1
		case c == '{':
			if end := strings.IndexAny(text[i+1:], "{}"); end >= 0 && text[i+1+end] == '}' {
				size = end + 2
			}
		case asciiLetter(c):
			size = identifier(text, i)
		}
		if size == 0 {
			i++
			continue
		}
		add(i)
		i += size
		start = i
	}
	add(len(text))
	return out
}

func isCJK(r rune) bool {
	return r >= 0x3040 && r <= 0x30ff || r >= 0x3400 && r <= 0x4dbf || r >= 0x4e00 && r <= 0x9fff ||
		r >= 0xf900 && r <= 0xfaff || r >= 0xff66 && r <= 0xff9f || r >= 0x20000 && r <= 0x2fa1f
}

// eachWord calls found for every whole-word occurrence. In Chinese and Japanese a
// Han or kana neighbour does not join a word.
func eachWord(text, term string, cjk bool, found func(start int) bool) {
	first, _ := utf8.DecodeRuneInString(term)
	last, _ := utf8.DecodeLastRuneInString(term)
	for from := 0; from <= len(text)-len(term); {
		i := strings.Index(text[from:], term)
		if i < 0 {
			return
		}
		i += from
		before, left := wordBefore(text, i)
		after, right := wordAfter(text, i+len(term))
		if cjk {
			left = left && !isCJK(first) && !isCJK(before)
			right = right && !isCJK(last) && !isCJK(after)
		}
		if left || right {
			from = i + 1
			continue
		}
		if !found(i) {
			return
		}
		from = i + len(term)
	}
}

func isCJKLocale(code string) bool { return code == "ja" || code == "zh-CN" || code == "zh-TW" }

func containsTerm(parts []string, term, locale string) (found bool) {
	term = normalize(term)
	for _, part := range parts {
		eachWord(part, term, isCJKLocale(locale), func(int) bool { found = true; return false })
		if found {
			return true
		}
	}
	return false
}

// label compares whole texts: tags are ignored but placeholders must match exactly.
type label struct{ text, placeholders string }

var (
	anyTag         = regexp.MustCompile(`<[^>]*>`)
	anyPlaceholder = regexp.MustCompile(`\{[^{}]*\}`)
)

func labelOf(text string) label {
	if strings.IndexByte(text, '<') >= 0 {
		text = anyTag.ReplaceAllString(text, " ")
	}
	out := label{text: normalize(text)}
	if strings.IndexByte(text, '{') >= 0 {
		out.placeholders = strings.Join(anyPlaceholder.FindAllString(text, -1), "")
	}
	return out
}

type ids []*mappingEntry // sorted by ID, unique

func (s ids) with(e *mappingEntry) ids {
	at, found := slices.BinarySearchFunc(s, e.ID, func(x *mappingEntry, id string) int { return strings.Compare(x.ID, id) })
	if found {
		return s
	}
	return slices.Insert(slices.Clone(s), at, e)
}

func (s ids) and(other ids) (out ids) {
	for _, e := range s {
		if slices.Contains(other, e) {
			out = append(out, e)
		}
	}
	return out
}

type match struct {
	term    string
	entries ids
}

type mappingIndex struct {
	*mappingData
	byID   map[string]*mappingEntry
	byKey  map[string]ids
	terms  map[string][]match // per locale
	labels map[string]map[label]ids
	mu     sync.Mutex
	cache  map[[2]string][]match
}

func newIndex(data *mappingData) *mappingIndex {
	x := &mappingIndex{mappingData: data, byID: map[string]*mappingEntry{}, byKey: map[string]ids{},
		terms: map[string][]match{}, labels: map[string]map[label]ids{}, cache: map[[2]string][]match{}}
	for _, e := range data.Entries {
		x.byID[e.ID] = e
		for _, key := range e.Keys {
			x.byKey[key] = x.byKey[key].with(e)
		}
	}
	for _, code := range data.Locales {
		terms, labels := map[string]ids{}, map[label]ids{}
		for _, e := range data.Entries {
			for _, text := range e.names(code) {
				terms[normalize(text)] = terms[normalize(text)].with(e)
				labels[labelOf(text)] = labels[labelOf(text)].with(e)
			}
		}
		for term, entries := range terms {
			x.terms[code] = append(x.terms[code], match{term, entries})
		}
		x.labels[code] = labels
	}
	return x
}

func (e *mappingEntry) names(code string) (out []string) {
	if text, ok := e.Translations[code]; ok {
		out = append(out, text)
	}
	return append(out, e.Aliases[code]...)
}

func (x *mappingIndex) forKey(key string) (hints ids, suffix string, override bool) {
	for _, r := range x.Overrides {
		if strings.Contains(key, r.Value) {
			hints, override = hints.with(x.byID[r.EntryID]), true
		}
	}
	if override {
		return hints, "", true
	}
	for _, r := range x.Rules {
		if strings.HasPrefix(key, r.Prefix) && strings.HasSuffix(key, r.Suffix) {
			key, suffix = key[:len(key)-len(r.Suffix)]+r.BaseSuffix, r.Output
			break
		}
	}
	return x.byKey[key], suffix, false
}

// find returns the longest non-overlapping terms, in reading order.
func (x *mappingIndex) find(text, code string) []match {
	id := [2]string{code, text}
	x.mu.Lock()
	known, ok := x.cache[id]
	x.mu.Unlock()
	if ok {
		return known
	}
	type hit struct {
		start, end int
		match
	}
	var out []match
	for _, chunk := range chunks(text) {
		var hits, chosen []hit
		for _, m := range x.terms[code] {
			eachWord(chunk, m.term, false, func(i int) bool {
				hits = append(hits, hit{i, i + len(m.term), m})
				return true
			})
		}
		runes := func(h hit) int { return utf8.RuneCountInString(h.term) }
		slices.SortFunc(hits, func(a, b hit) int {
			if d := runes(b) - runes(a); d != 0 {
				return d
			}
			return a.start - b.start
		})
		for _, h := range hits {
			if !slices.ContainsFunc(chosen, func(c hit) bool { return h.start < c.end && h.end > c.start }) {
				chosen = append(chosen, h)
			}
		}
		slices.SortFunc(chosen, func(a, b hit) int { return a.start - b.start })
		for _, h := range chosen {
			out = append(out, h.match)
		}
	}
	x.mu.Lock()
	x.cache[id] = out
	x.mu.Unlock()
	return out
}

// ---- audit -----------------------------------------------------------------

type mappingRecord struct {
	asset             *Asset
	position          int
	key, locale, text string
}

type cellID struct{ locale, key, text string }

type MappingIssue struct {
	File     string `json:"file"`
	Position int    `json:"position"`
	Key      string `json:"key"`
	Locale   string `json:"locale"`
	Source   string `json:"source"`
	Actual   string `json:"actual"`
	Expected string `json:"expected"`
	Reason   string `json:"reason"`
	Status   string `json:"status"` // wrong or review
	Whole    bool   `json:"whole"`  // the entire text can be replaced by Expected
}

type MappingReport struct {
	Issues   []MappingIssue    `json:"issues"`
	Errors   map[string]string `json:"errors"`
	Checked  int               `json:"checked"`
	Unmapped int               `json:"unmapped"`
	Files    int               `json:"files"`

	records  []mappingRecord
	verified map[cellID]bool
}

type MappingOptions struct {
	SkipUnmapped bool            // ignore assets whose language the mapping does not cover
	Keys         map[string]bool // nil checks every key
}

const noSource = "Thiếu bản nguồn English cùng thư mục/key; chưa đủ dữ liệu đối chiếu"

// Locales gives the mapping.json language code of every asset that was read.
func (r *MappingReport) Locales() map[string]string {
	codes := map[string]string{}
	for _, record := range r.records {
		codes[record.asset.Name()] = record.locale
	}
	return codes
}

func readRecords(asset *Asset, locales []string, options MappingOptions) ([]mappingRecord, error) {
	code, err := asset.CheckLanguage()
	if err != nil {
		return nil, err
	}
	at := slices.IndexFunc(locales, func(l string) bool { return pytext.Fold(l) == code })
	if at < 0 {
		if options.SkipUnmapped {
			return nil, nil
		}
		return nil, fmt.Errorf("%s: mã %s chưa có trong mapping.locales.", asset.Name(), code)
	}
	var out []mappingRecord
	for i := range asset.Terms {
		asset.eachText(&asset.Terms[i], func(key string, texts []string) {
			key = unescapeBreaks(key)
			if key == "" {
				err = fmt.Errorf("%s · Term %d: thiếu key.", asset.Name(), i+1)
			} else if options.Keys == nil || options.Keys[key] {
				out = append(out, mappingRecord{asset, i + 1, key, locales[at], unescapeBreaks(texts[0])})
			}
		})
	}
	return out, err
}

func AuditMapping(ctx context.Context, mappingPath string, assets []*Asset, options MappingOptions, progress Progress) (*MappingReport, error) {
	data, err := loadMapping(mappingPath)
	if err != nil {
		return nil, err
	}
	index := newIndex(data)
	report := &MappingReport{Issues: []MappingIssue{}, Errors: map[string]string{}, Files: len(assets), verified: map[cellID]bool{}}
	type sourceID struct{ family, key, locale string }
	sources := map[sourceID][]string{}
	for _, asset := range assets {
		records, err := readRecords(asset, data.Locales, options)
		if err != nil {
			report.Errors[asset.Name()] = err.Error()
			continue
		}
		report.records = append(report.records, records...)
		for _, r := range records {
			id := sourceID{filepath.Dir(asset.Path), r.key, r.locale}
			if pytext.Strip(r.text) != "" && !slices.Contains(sources[id], r.text) {
				sources[id] = append(sources[id], r.text)
			}
		}
	}
	order := []string{"en"}
	for _, code := range data.Locales {
		if code != "en" {
			order = append(order, code)
		}
	}
	type result struct {
		issues  []MappingIssue
		checked bool
	}
	audit := func(r mappingRecord) result {
		sourceLocale, source, problem := "en", "", noSource
		for _, code := range order {
			if code == r.locale && pytext.Strip(r.text) != "" {
				sourceLocale, source, problem = code, r.text, ""
				break
			}
			if values := sources[sourceID{filepath.Dir(r.asset.Path), r.key, code}]; len(values) > 0 {
				sourceLocale = code
				if len(values) == 1 {
					source, problem = values[0], ""
				} else {
					problem = fmt.Sprintf("Có nhiều bản nguồn %s khác nhau cho cùng key; chưa chọn bản để đối chiếu", code)
				}
				break
			}
		}
		found, checked, whole := index.audit(r, sourceLocale, source, problem)
		// A translation cannot prove by itself that a term is missing; only key-bound labels can.
		if r.locale != "en" && sourceLocale == r.locale {
			if hints, _, _ := index.forKey(r.key); !checked || len(hints) == 0 {
				found, checked = []finding{{"review", "", noSource}}, false
			}
		}
		out := result{checked: checked}
		for _, f := range found {
			out.issues = append(out.issues, MappingIssue{r.asset.Name(), r.position, r.key, r.locale, source, r.text,
				f.expected, f.reason, f.status, whole && f.status == "wrong"})
		}
		return out
	}
	results := make([]result, len(report.records))
	const block = 500
	var wait sync.WaitGroup
	var lock sync.Mutex
	done := 0
	slots := make(chan struct{}, max(1, runtime.NumCPU()/2))
	for start := 0; start < len(results); start += block {
		wait.Go(func() {
			slots <- struct{}{}
			defer func() { <-slots }()
			if ctx.Err() != nil {
				return
			}
			end := min(start+block, len(results))
			for i := start; i < end; i++ {
				results[i] = audit(report.records[i])
			}
			lock.Lock()
			defer lock.Unlock()
			done += end - start
			progress.Report(done*100/len(results), fmt.Sprintf("Đang đối chiếu mapping: %d/%d ô", done, len(results)))
		})
	}
	wait.Wait()
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	unresolved := map[cellID]bool{}
	for i, r := range results {
		record := report.records[i]
		id := cellID{record.locale, record.key, record.text}
		if r.checked {
			report.Checked++
		} else {
			report.Unmapped++
		}
		if r.checked && r.issues == nil {
			report.verified[id] = true
		} else {
			unresolved[id] = true
		}
		report.Issues = append(report.Issues, r.issues...)
	}
	for id := range unresolved {
		delete(report.verified, id)
	}
	return report, nil
}

type finding struct{ status, expected, reason string }

func quoted2(list []string) string { return "“" + strings.Join(list, "”, “") + "”" }

func (x *mappingIndex) audit(row mappingRecord, sourceLocale, source, problem string) (issues []finding, checked, whole bool) {
	hints, suffix, override := x.forKey(row.key)
	sourceLabel := labelOf(source)
	var exact ids
	if source != "" {
		exact = x.labels[sourceLocale][sourceLabel]
	}
	// A key attached to a description only gives context; it never allows replacing the
	// description with the entity's short name.
	if suffix != "" && source != "" {
		var derived ids
		for _, e := range hints {
			if slices.ContainsFunc(e.names(sourceLocale), func(t string) bool { return t != "" && sourceLabel == labelOf(t+suffix) }) {
				derived = derived.with(e)
			}
		}
		if derived != nil {
			exact = derived
		}
	}
	isOverride := func(text string) bool {
		for _, r := range x.Overrides {
			if strings.Contains(row.key, r.Value) && normalize(strings.ReplaceAll(r.Value, "_", " ")) == text {
				return true
			}
		}
		return false
	}
	overrideLabel := override && sourceLocale == "en" && (strings.HasSuffix(row.key, "_title") || strings.HasSuffix(row.key, "_name")) &&
		sourceLabel.placeholders == "" && isOverride(sourceLabel.text)
	whole = overrideLabel || exact != nil
	var found []match
	switch {
	case overrideLabel:
		found = []match{{"", hints}}
	case whole:
		found = []match{{"", exact}}
	case source != "":
		found = x.find(source, sourceLocale)
	}
	if len(found) == 0 {
		if problem != "" && row.locale != sourceLocale {
			return []finding{{"review", "", problem}}, false, false
		}
		return nil, false, false
	}
	type group struct {
		chosen ids
		forms  []string
	}
	var groups []group
	for _, m := range found {
		candidates := m.entries
		if override && len(hints) > 0 && sourceLocale == "en" && isOverride(m.term) {
			candidates = hints
		}
		if contextual := candidates.and(hints); contextual != nil {
			candidates = contextual
		}
		at := slices.IndexFunc(groups, func(g group) bool { return slices.Equal(g.chosen, candidates) })
		if at < 0 {
			at = len(groups)
			groups = append(groups, group{chosen: candidates})
		}
		groups[at].forms = append(groups[at].forms, m.term)
	}
	actual, actualLabel, parts := row.text, labelOf(row.text), chunks(row.text)
	contains := func(term string) bool { return containsTerm(parts, term, row.locale) }
	report := func(status, expected, format string, args ...any) {
		issues = append(issues, finding{status, expected, fmt.Sprintf(format, args...)})
	}
	// A form rejected for one term may be the right word for another term of the same text.
	allowed := map[string]bool{}
	for _, g := range groups {
		for _, e := range g.chosen {
			for _, name := range e.names(row.locale) {
				allowed[normalize(name)] = true
			}
		}
	}
	for _, g := range groups {
		term := g.forms[0]
		if slices.ContainsFunc(g.chosen, func(e *mappingEntry) bool { _, ok := e.Translations[row.locale]; return !ok }) {
			shown := term
			if shown == "" {
				shown = source
			}
			report("review", "", "Mapping chưa đủ bản dịch chuẩn %s cho “%s”.", row.locale, shown)
			continue
		}
		var options []string
		for _, e := range g.chosen {
			option := e.Translations[row.locale]
			if whole {
				option += suffix
			}
			if !slices.Contains(options, option) {
				options = append(options, option)
			}
		}
		if whole {
			term = source
		}
		checked = true
		needsContext := slices.ContainsFunc(g.chosen, func(e *mappingEntry) bool { return e.ContextRequired })
		if len(g.chosen) != 1 || needsContext && g.chosen.and(hints) == nil {
			var present []string
			for _, option := range options {
				if whole && actualLabel == labelOf(option) || !whole && contains(option) {
					present = append(present, option)
				}
			}
			evidence := "Bản dịch chưa khớp phương án nào"
			if present != nil {
				evidence = "Bản dịch khớp " + quoted2(present)
			}
			report("review", strings.Join(options, " | "), "Nguồn “%s”. %s. Cần ngữ cảnh để xác nhận nghĩa.", term, evidence)
			continue
		}
		entry, expected := g.chosen[0], options[0]
		expectedLabel := labelOf(expected)
		if whole && row.locale == sourceLocale && slices.ContainsFunc(entry.Aliases[row.locale], func(a string) bool { return sourceLabel == labelOf(a+suffix) }) {
			continue
		}
		if whole && (sourceLabel.placeholders != "" || expectedLabel.placeholders != "") {
			if actualLabel != expectedLabel {
				report("wrong", expected, "Nguồn “%s”. Mẫu hiện tại “%s” khác mẫu chuẩn “%s”.", term, actual, expected)
			}
			continue
		}
		// Inside a sentence the listed aliases are accepted inflections; a label must match exactly.
		correct := whole && actualLabel == expectedLabel || !whole && slices.ContainsFunc(entry.names(row.locale), contains)
		var variants, rejected []string
		definite := false
		for _, v := range entry.Variants {
			if v.Locale == row.locale && contains(v.Text) {
				condition := v.Condition
				if condition == "" {
					condition = "cần xác định ngữ cảnh"
				}
				variants = append(variants, fmt.Sprintf("“%s” (%s)", v.Text, condition))
			}
		}
		for _, r := range entry.Rejected {
			if r.Locale != row.locale {
				continue
			}
			for _, form := range r.Forms {
				if allowed[normalize(form)] || !contains(form) {
					continue
				}
				shown := "“" + form + "”"
				if r.Condition != "" {
					shown += " (" + r.Condition + ")"
				} else {
					definite = true
				}
				rejected = append(rejected, shown)
			}
		}
		switch {
		case rejected != nil:
			status := "review"
			if definite {
				status = "wrong"
			}
			report(status, expected, "Nguồn “%s”. Bản dịch dùng dạng bị loại: %s", term, strings.Join(rejected, ", "))
		case correct:
		case variants != nil:
			report("review", expected, "Nguồn “%s”. Bản dịch dùng biến thể: %s", term, strings.Join(variants, "; "))
		case pytext.Strip(actual) == "":
			report("wrong", expected, "Nguồn “%s”. Ô bản dịch đang trống.", term)
		case whole:
			report("wrong", expected, "Nguồn “%s”. Nhãn hiện tại “%s” khác nhãn chuẩn “%s”.", term, actual, expected)
		default:
			if sourceLocale == "en" && row.locale != "en" {
				names := entry.names("en")
				if at := slices.IndexFunc(names, func(n string) bool { return slices.Contains(g.forms, normalize(n)) && contains(n) }); at >= 0 {
					report("wrong", expected, "Bản dịch còn tên tiếng Anh “%s” và thiếu tên chuẩn %s “%s”.", names[at], row.locale, expected)
					continue
				}
			}
			report("review", expected, "Nguồn có “%s”. Chưa tìm thấy “%s” trong bản dịch. Cần kiểm tra cách diễn đạt trong câu.", term, expected)
		}
	}
	return issues, checked, whole
}
