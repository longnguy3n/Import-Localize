package locale

import (
	"context"
	"errors"
	"regexp"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/rivo/uniseg"
	"importlocalize/internal/pytext"
)

var (
	// Go has no lookahead, so the separator after the tag name is part of the match.
	styleTags = regexp.MustCompile(`(?i)</?(?:b|i|u|s|color|size|alpha|font|material|mark|align|voffset|cspace|` +
		`mspace|indent|line-indent|line-height|link|style|uppercase|lowercase|smallcaps|` +
		`sub|sup|nobr|width|margin|pos|rotate|font-weight|gradient)(?:[\s=/][^<>]*)?>|<#[\da-f]{3,8}>`)
	breakTags = regexp.MustCompile(`(?i)<br\s*/?>`)
	glyphs    = regexp.MustCompile(`(?i)<(?:sprite|quad|space)(?:[\s=/][^<>]*)?>|\{(?:\d+|[\p{L}\p{N}_.]+)(?:,[+-]?\d+)?(?::[^{}]*)?\}`)
)

// VisibleLength counts what a player sees: no style tags, one character per sprite or placeholder.
func VisibleLength(text string) int {
	text = strings.ReplaceAll(strings.ReplaceAll(unescapeBreaks(text), "\r\n", "\n"), "\r", "\n")
	if strings.ContainsAny(text, "<{") {
		text = glyphs.ReplaceAllString(breakTags.ReplaceAllString(styleTags.ReplaceAllString(text, ""), "\n"), "\ufffc")
	}
	if pytext.Strip(text) == "" {
		return 0
	}
	for i := 0; i < len(text); i++ {
		if text[i] >= utf8.RuneSelf {
			return graphemes(text)
		}
	}
	return len(text)
}

// Indic letters that a virama joins into one visible character (Unicode rule GB9c),
// which the grapheme library does not implement yet.
var (
	viramas    = "\u094d\u09cd\u0acd\u0b4d\u0c4d\u0d4d"
	consonants = &unicode.RangeTable{R16: []unicode.Range16{
		{Lo: 0x0915, Hi: 0x0939, Stride: 1}, {Lo: 0x0958, Hi: 0x095f, Stride: 1}, {Lo: 0x0978, Hi: 0x097f, Stride: 1},
		{Lo: 0x0995, Hi: 0x09a8, Stride: 1}, {Lo: 0x09aa, Hi: 0x09b0, Stride: 1}, {Lo: 0x09b2, Hi: 0x09b2, Stride: 1},
		{Lo: 0x09b6, Hi: 0x09b9, Stride: 1}, {Lo: 0x09dc, Hi: 0x09dd, Stride: 1}, {Lo: 0x09df, Hi: 0x09df, Stride: 1},
		{Lo: 0x09f0, Hi: 0x09f1, Stride: 1}, {Lo: 0x0a95, Hi: 0x0aa8, Stride: 1}, {Lo: 0x0aaa, Hi: 0x0ab0, Stride: 1},
		{Lo: 0x0ab2, Hi: 0x0ab3, Stride: 1}, {Lo: 0x0ab5, Hi: 0x0ab9, Stride: 1}, {Lo: 0x0af9, Hi: 0x0af9, Stride: 1},
		{Lo: 0x0b15, Hi: 0x0b28, Stride: 1}, {Lo: 0x0b2a, Hi: 0x0b30, Stride: 1}, {Lo: 0x0b32, Hi: 0x0b33, Stride: 1},
		{Lo: 0x0b35, Hi: 0x0b39, Stride: 1}, {Lo: 0x0b5c, Hi: 0x0b5d, Stride: 1}, {Lo: 0x0b5f, Hi: 0x0b5f, Stride: 1},
		{Lo: 0x0b71, Hi: 0x0b71, Stride: 1}, {Lo: 0x0c15, Hi: 0x0c28, Stride: 1}, {Lo: 0x0c2a, Hi: 0x0c39, Stride: 1},
		{Lo: 0x0c58, Hi: 0x0c5a, Stride: 1}, {Lo: 0x0d15, Hi: 0x0d3a, Stride: 1},
	}}
)

func graphemes(text string) (count int) {
	joins := false // the previous cluster is a consonant whose virama reaches the next letter
	for state := -1; text != ""; {
		var cluster string
		cluster, text, _, state = uniseg.FirstGraphemeClusterInString(text, state)
		first, _ := utf8.DecodeRuneInString(cluster)
		letter := unicode.Is(consonants, first)
		if !joins || !letter {
			count++
		}
		joins = false
		if letter {
			for _, r := range cluster[utf8.RuneLen(first):] {
				if strings.ContainsRune(viramas, r) {
					joins = true
				} else if !unicode.Is(unicode.Mn, r) && r != 0x200d {
					joins = false // a spacing vowel ends the conjunct
				}
			}
		}
	}
	return count
}

type LengthRow struct {
	Key         string `json:"key"`
	Locale      string `json:"locale"`
	English     string `json:"english"`
	Translation string `json:"translation"`
	Original    int    `json:"original"`
	Translated  int    `json:"translated"`
	Problem     string `json:"problem"`
}

func AuditLengths(ctx context.Context, folder string) ([]LengthRow, error) {
	_, assets, err := readFolder(ctx, folder)
	if err != nil {
		return nil, err
	}
	codes := make([]string, len(assets))
	source, english := -1, 0
	for i, asset := range assets {
		if codes[i], err = asset.CheckLanguage(); err != nil {
			return nil, err
		}
		if family, _, _ := strings.Cut(codes[i], "-"); family == "en" {
			if english++; source < 0 || codes[i] == "en" {
				source = i
			}
		}
	}
	if source < 0 || english > 1 && codes[source] != "en" {
		return nil, errors.New("Cần locale_en.asset hoặc một asset tiếng Anh duy nhất để làm nguồn đối chiếu.")
	}
	if len(assets) == 1 {
		return nil, errors.New("Cần thêm ít nhất một asset bản dịch trong thư mục Unity.")
	}
	type entry struct {
		text     string
		length   int
		conflict bool
	}
	read := func(asset *Asset) map[string]entry {
		values := map[string]entry{}
		for i := range asset.Terms {
			asset.eachText(&asset.Terms[i], func(key string, texts []string) {
				key, text := unescapeBreaks(key), unescapeBreaks(texts[0])
				if old, seen := values[key]; !seen {
					values[key] = entry{text: text, length: VisibleLength(text)}
				} else if old.conflict || old.text != text {
					values[key] = entry{conflict: true}
				}
			})
		}
		return values
	}
	originals := read(assets[source])
	rows := []LengthRow{}
	for i, asset := range assets {
		if i == source {
			continue
		}
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		translations := read(asset)
		keys := make([]string, 0, len(originals))
		for key := range originals {
			keys = append(keys, key)
		}
		for key := range translations {
			if _, shared := originals[key]; !shared {
				keys = append(keys, key)
			}
		}
		slices.Sort(keys)
		for _, key := range keys {
			en, target := originals[key], translations[key]
			row := LengthRow{key, codes[i], en.text, target.text, en.length, target.length, ""}
			switch {
			case en.conflict || target.conflict:
				row.Problem = "Key trùng có nội dung khác nhau"
			case en.length == 0:
				row.Problem = "Thiếu nội dung tiếng Anh"
			case target.length == 0:
				row.Problem = "Thiếu bản dịch"
			}
			rows = append(rows, row)
		}
	}
	return rows, nil
}
