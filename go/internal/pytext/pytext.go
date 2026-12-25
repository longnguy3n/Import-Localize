// Package pytext reproduces the text rules the original Python app relied on,
// so keys, headers and Desc marks are recognised in exactly the same way.
package pytext

import (
	"strings"
	"unicode"
	"unicode/utf8"

	"golang.org/x/text/cases"
	"golang.org/x/text/unicode/norm"
)

// IsSpace also covers the ASCII separators Go does not treat as whitespace.
func IsSpace(r rune) bool { return unicode.IsSpace(r) || r >= 0x1c && r <= 0x1f }

// IsWord matches a letter, a number or an underscore; combining marks do not count.
func IsWord(r rune) bool { return r == '_' || unicode.IsLetter(r) || unicode.IsNumber(r) }

func Strip(s string) string { return strings.TrimFunc(s, IsSpace) }

// Fold is the full Unicode case folding used to compare names.
func Fold(s string) string {
	for i := 0; i < len(s); i++ {
		if s[i] >= utf8.RuneSelf {
			return cases.Fold().String(s)
		}
	}
	return strings.ToLower(s)
}

// Squash trims the text and joins every run of whitespace with one space.
func Squash(s string) string { return strings.Join(strings.FieldsFunc(s, IsSpace), " ") }

// Unaccented folds case and drops combining marks.
func Unaccented(s string) string {
	return Strip(strings.Map(func(r rune) rune {
		if norm.NFD.PropertiesString(string(r)).CCC() != 0 {
			return -1
		}
		return r
	}, norm.NFD.String(Fold(s))))
}

// SplitLines keeps line endings. Every Unicode line boundary counts, not only \n.
func SplitLines(s string) []string {
	var out []string
	start := 0
	for i := 0; i < len(s); {
		r, n := utf8.DecodeRuneInString(s[i:])
		i += n
		switch r {
		case '\r':
			if i < len(s) && s[i] == '\n' {
				i++
			}
		case '\n', '\v', '\f', 0x1c, 0x1d, 0x1e, 0x85, 0x2028, 0x2029:
		default:
			continue
		}
		out = append(out, s[start:i])
		start = i
	}
	if start < len(s) {
		out = append(out, s[start:])
	}
	return out
}
