package locale

import (
	"fmt"
	"strconv"
	"strings"
	"unicode/utf8"
)

// This file reads and writes only the YAML that Unity uses for I2 lists:
//
//	    - Term: key
//	      Languages:
//	      - text
//
// Anything outside that shape is an error, never a guess, because the caller
// replaces parts of the original file using the positions found here.

type field struct {
	name     string
	raw      string // whole lines, including indentation and line endings
	value    string
	list     []string
	isList   bool
	opaque   bool // nested data that is preserved or replaced, never interpreted
	start    int  // first line, and the value itself, inside the section
	from, to int
}

type record struct {
	fields     []field
	start, end int // whole lines inside the section
}

func (r *record) get(name string) *field {
	for i := range r.fields {
		if r.fields[i].name == name {
			return &r.fields[i]
		}
	}
	return nil
}

func (r *record) text(name, fallback string) string {
	if f := r.get(name); f != nil && !f.isList && !f.opaque {
		return f.value
	}
	return fallback
}

type yamlError struct{ msg string }

func (e yamlError) Error() string { return e.msg }

func fail(format string, args ...any) { panic(yamlError{fmt.Sprintf(format, args...)}) }

type scanner struct {
	s   string
	pos int
}

func (p *scanner) line() (string, int) { // content without the line ending, next line start
	end := strings.IndexByte(p.s[p.pos:], '\n')
	if end < 0 {
		return p.s[p.pos:], len(p.s)
	}
	next := p.pos + end + 1
	return strings.TrimSuffix(p.s[p.pos:next-1], "\r"), next
}

// trimBlank removes only what YAML calls blank; a no-break space is content.
func trimBlank(s string) string { return strings.Trim(s, " \t\r\n") }

func indentOf(s string) int { return len(s) - len(strings.TrimLeft(s, " ")) }

func breakAt(s string, i int) (string, int) { // normalized line break, byte length
	switch {
	case strings.HasPrefix(s[i:], "\r\n"):
		return "\n", 2
	case s[i] == '\n' || s[i] == '\r':
		return "\n", 1
	case strings.HasPrefix(s[i:], "\u0085"):
		return "\n", 2
	case strings.HasPrefix(s[i:], "\u2028"), strings.HasPrefix(s[i:], "\u2029"):
		return s[i : i+3], 3
	}
	return "", 0
}

var escapes = map[byte]string{'0': "\x00", 'a': "\a", 'b': "\b", 't': "\t", '\t': "\t", 'n': "\n", 'v': "\v",
	'f': "\f", 'r': "\r", 'e': "\x1b", ' ': " ", '"': "\"", '/': "/", '\\': "\\", 'N': "\u0085", '_': "\u00a0",
	'L': "\u2028", 'P': "\u2029"}

// quoted reads a quoted scalar at s[i] and returns its value and the offset after the closing quote.
func quoted(s string, i int) (string, int) {
	quote := s[i]
	i++
	var b strings.Builder
	for i < len(s) {
		c := s[i]
		switch {
		case c == quote:
			if quote == '\'' && i+1 < len(s) && s[i+1] == '\'' {
				b.WriteByte('\'')
				i += 2
				continue
			}
			return b.String(), i + 1
		case quote == '"' && c == '\\' && i+1 < len(s):
			i++
			if _, n := breakAt(s, i); n > 0 { // an escaped line break joins without a space
				i += n
				_, i = foldBreaks(s, i, true)
				continue
			}
			if size := map[byte]int{'x': 2, 'u': 4, 'U': 8}[s[i]]; size > 0 {
				if i+1+size > len(s) {
					fail("chuỗi thoát không đầy đủ")
				}
				code, err := strconv.ParseUint(s[i+1:i+1+size], 16, 32)
				if err != nil || code > 0x10ffff || code >= 0xd800 && code < 0xe000 {
					fail("ký tự thoát không hợp lệ")
				}
				b.WriteRune(rune(code))
				i += 1 + size
				continue
			}
			text, ok := escapes[s[i]]
			if !ok {
				fail("ký tự thoát không hợp lệ: \\%c", s[i])
			}
			b.WriteString(text)
			i++
		default:
			_, n := breakAt(s, i)
			if c != ' ' && c != '\t' && n == 0 {
				b.WriteByte(c)
				i++
				continue
			}
			end := i
			for end < len(s) && (s[end] == ' ' || s[end] == '\t') {
				end++
			}
			if end < len(s) {
				_, n = breakAt(s, end)
			}
			if end == len(s) || n == 0 {
				b.WriteString(s[i:end])
				i = end
				continue
			}
			var text string
			text, i = foldBreaks(s, end, false)
			b.WriteString(text)
		}
	}
	fail("chuỗi thiếu dấu nháy đóng")
	return "", 0
}

// foldBreaks consumes line breaks and indentation. A single \n becomes a space.
func foldBreaks(s string, i int, escaped bool) (string, int) {
	first, rest := "", ""
	seen := escaped
	for i < len(s) {
		if s[i] == ' ' || s[i] == '\t' {
			i++
			continue
		}
		text, n := breakAt(s, i)
		if n == 0 {
			break
		}
		if seen {
			rest += text
		} else {
			first, seen = text, true
		}
		i += n
	}
	if escaped {
		return rest, i
	}
	if first == "\n" {
		if rest == "" {
			return " ", i
		}
		return rest, i
	}
	return first + rest, i
}

// scalar reads a value whose text starts at offset i on the current line. The scanner
// moves to the line after the value; indent is that of the owning field.
func (p *scanner) scalar(i, indent int) (value string, from, to int) {
	content, next := p.line()
	end := p.pos + len(content)
	for i < end && (p.s[i] == ' ' || p.s[i] == '\t') {
		i++
	}
	if i < end && (p.s[i] == '"' || p.s[i] == '\'') {
		value, to = quoted(p.s, i)
		for p.pos < to {
			_, p.pos = p.line()
		}
		tail := strings.TrimRight(strings.TrimLeft(p.s[to:p.pos], " \t"), "\r\n")
		if tail != "" && (tail[0] != '#' || p.s[to] == '#') {
			fail("có dữ liệu sau dấu nháy đóng")
		}
		return value, i, to
	}
	text := p.s[i:end]
	if text != "" && (strings.IndexByte("[]{}&*!|>%@`,", text[0]) >= 0 ||
		strings.IndexByte("-?:", text[0]) >= 0 && (len(text) == 1 || text[1] == ' ' || text[1] == '\t')) {
		fail("kiểu dữ liệu YAML chưa được hỗ trợ: %.40s", text)
	}
	from, to = i, i+len(plain(text))
	comment := len(plain(text)) != len(strings.TrimRight(text, " \t"))
	value = p.s[from:to]
	p.pos = next
	blank := 0
	for p.pos < len(p.s) {
		content, next := p.line()
		body := strings.Trim(content, " \t")
		if body == "" {
			blank++
			p.pos = next
			continue
		}
		if indentOf(content) <= indent {
			break
		}
		if body[0] == '#' {
			comment = true
			p.pos = next
			continue
		}
		if comment || value == "" && strings.IndexByte("[]{}&*!|>%@`,-?:'\"", body[0]) >= 0 {
			fail("kiểu dữ liệu YAML chưa được hỗ trợ: %.40s", body)
		}
		kept := plain(body)
		comment = len(kept) != len(body)
		at := p.pos + strings.Index(content, body)
		switch {
		case value == "":
			from = at
		case blank > 0:
			value += strings.Repeat("\n", blank)
		default:
			value += " "
		}
		value += kept
		to, blank, p.pos = at+len(kept), 0, next
	}
	return value, from, to
}

// plain drops a trailing comment and rejects text that YAML would read as a mapping.
func plain(text string) string {
	for i := 0; i < len(text); i++ {
		space := func(at int) bool { return at == len(text) || text[at] == ' ' || text[at] == '\t' }
		if text[i] == '#' && (i == 0 || space(i-1)) {
			text = text[:i]
			break
		}
		if text[i] == ':' && space(i+1) {
			fail("dấu ':' trong văn bản không có dấu nháy: %.40s", text)
		}
	}
	if strings.ContainsAny(text, "\r\u0085\u2028\u2029") {
		fail("ký tự xuống dòng đặc biệt trong văn bản không có dấu nháy")
	}
	return strings.TrimRight(text, " \t")
}

const (
	itemPrefix  = "    - "
	fieldPrefix = "      "
)

// parseRecords splits "    name:" followed by a block list of mappings.
func parseRecords(section, name string) (header string, records []record, err error) {
	defer func() {
		if r := recover(); r != nil {
			problem, ok := r.(yamlError)
			if !ok {
				panic(r)
			}
			err = fmt.Errorf("%s: %w", name, problem)
		}
	}()
	p := &scanner{s: section}
	first, next := p.line()
	switch trimBlank(strings.TrimPrefix(first, "    "+name+":")) {
	case "[]":
		return section, nil, nil
	case "":
	default:
		fail("cần danh sách YAML theo dòng như Unity")
	}
	header, p.pos = section[:next], next
	for p.pos < len(section) {
		content, next := p.line()
		if trimBlank(content) == "" {
			p.pos = next
			continue
		}
		start := p.pos
		if strings.HasPrefix(content, itemPrefix) {
			if n := len(records); n > 0 {
				records[n-1].end = start
			}
			records = append(records, record{start: start, end: len(section)})
		} else if !strings.HasPrefix(content, fieldPrefix) || len(records) == 0 {
			fail("cần danh sách YAML theo dòng như Unity")
		}
		r := &records[len(records)-1]
		label, _, ok := strings.Cut(content[len(itemPrefix):], ":")
		if !ok || label == "" || strings.ContainsAny(label, " \t'\"") {
			fail("không đọc được trường: %.40s", trimBlank(content))
		}
		if r.get(label) != nil {
			fail("trường %s bị lặp trong cùng một mục", label)
		}
		f := field{name: label, start: start}
		valueAt := start + len(itemPrefix) + len(label) + 1
		f.parse(p, valueAt, start+len(content))
		r.fields = append(r.fields, f)
	}
	for _, r := range records {
		for j := range r.fields {
			end := r.end
			if j+1 < len(r.fields) {
				end = r.fields[j+1].start
			}
			r.fields[j].raw = section[r.fields[j].start:end]
		}
	}
	return header, records, nil
}

func (f *field) parse(p *scanner, valueAt, end int) {
	text := trimBlank(p.s[valueAt:end])
	_, next := p.line()
	if text != "" && (valueAt >= end || p.s[valueAt] != ' ') {
		fail("trường %s thiếu khoảng trắng sau dấu ':'", f.name)
	}
	if text == "[]" {
		f.isList, p.pos = true, next
		return
	}
	if text == "" && next < len(p.s) {
		peek := scanner{p.s, next}
		content, _ := peek.line()
		if strings.HasPrefix(content, fieldPrefix+"-") {
			f.isList, p.pos = true, next
			for p.pos < len(p.s) {
				content, _ := p.line()
				item, ok := strings.CutPrefix(content, fieldPrefix+"-")
				if !ok || item != "" && item[0] != ' ' {
					break
				}
				if looksNested(item) {
					f.opaque = true
					p.skip(len(fieldPrefix))
					continue
				}
				value, _, _ := p.scalar(p.pos+len(fieldPrefix)+1, len(fieldPrefix))
				f.list = append(f.list, value)
			}
			return
		}
		if indentOf(content) > len(fieldPrefix) && looksNested(trimBlank(content)) {
			f.opaque, p.pos = true, next
			for p.pos < len(p.s) {
				content, next := p.line()
				if trimBlank(content) != "" && indentOf(content) <= len(fieldPrefix) {
					break
				}
				p.pos = next
			}
			return
		}
	}
	if text != "" && (text[0] == '{' || text[0] == '[') {
		f.opaque = true
		p.skip(len(fieldPrefix))
		return
	}
	f.value, f.from, f.to = p.scalar(valueAt, len(fieldPrefix))
}

// skip passes the current line and everything nested deeper than indent.
func (p *scanner) skip(indent int) {
	_, p.pos = p.line()
	for p.pos < len(p.s) {
		content, next := p.line()
		if trimBlank(content) != "" && indentOf(content) <= indent {
			return
		}
		p.pos = next
	}
}

func looksNested(text string) bool {
	text = trimBlank(text)
	if text == "" || text[0] == '"' || text[0] == '\'' {
		return false
	}
	return text[0] == '{' || text[0] == '[' || strings.HasPrefix(text, "- ") || strings.Contains(text, ": ") || strings.HasSuffix(text, ":")
}

// ---- writing -------------------------------------------------------------

const wrapWidth = 76 // columns before the four spaces every line receives

func printable(r rune) bool {
	return r == '\n' || r >= 0x20 && r <= 0x7e || r >= 0xa0 && r < 0xd800 || r >= 0xe000 && r < 0xfffe && r != 0xfeff
}

func isBreak(r rune) bool {
	return r == '\n' || r == '\r' || r == 0x85 || r == 0x2028 || r == 0x2029
}

func blankOrEnd(rs []rune, i int) bool {
	return i >= len(rs) || rs[i] == ' ' || rs[i] == '\t' || rs[i] == 0 || isBreak(rs[i])
}

// scalarStyle picks plain (0), single quoted (') or double quoted (") like Unity's own emitter.
func scalarStyle(rs []rune) byte {
	if len(rs) == 0 {
		return 0
	}
	text := string(rs[:min(3, len(rs))])
	indicator := text == "---" || text == "..."
	var special, breaks, edge, breakSpace, spaceBreak, afterSpace, afterBreak bool
	for i, r := range rs {
		followed := blankOrEnd(rs, i+1)
		switch {
		case i == 0 && strings.ContainsRune("#,[]{}&*!|>'\"%@`", r),
			i == 0 && strings.ContainsRune("?:-", r) && followed,
			i > 0 && r == ':' && followed,
			i > 0 && r == '#' && blankOrEnd(rs, i-1):
			indicator = true
		}
		special = special || !printable(r)
		last := i == len(rs)-1
		switch {
		case r == ' ':
			edge = edge || i == 0 || last
			breakSpace = breakSpace || afterBreak
			afterSpace, afterBreak = true, false
		case isBreak(r):
			breaks = true
			edge = edge || i == 0 || last
			spaceBreak = spaceBreak || afterSpace
			afterSpace, afterBreak = false, true
		default:
			afterSpace, afterBreak = false, false
		}
	}
	switch {
	case breakSpace || spaceBreak || special:
		return '"'
	case indicator || breaks || edge:
		return '\''
	}
	return 0
}

type emitter struct {
	b      strings.Builder
	column int
	fresh  bool // only indentation has been written on this line
}

func (e *emitter) put(r rune) {
	e.b.WriteRune(r)
	e.column++
}

func (e *emitter) newline(r rune) {
	e.b.WriteRune(r)
	e.column, e.fresh = 0, true
}

// indent starts a continuation line, or pads the line just started by a break.
func (e *emitter) indent(width int) {
	if !e.fresh || e.column > width {
		e.newline('\n')
	}
	for e.column < width {
		e.put(' ')
	}
	e.fresh = true
}

const continuation = 4

// scalar writes " value" after an indicator that left the cursor at column.
func (e *emitter) scalar(text string, wrap int, unicodeText bool) {
	rs := []rune(text)
	style := scalarStyle(rs)
	if !unicodeText {
		style = '"'
	}
	if style == 0 && len(rs) == 0 {
		return
	}
	e.put(' ')
	if style != 0 {
		e.put(rune(style))
	}
	e.fresh = false
	if style == '"' {
		e.double(rs, wrap, unicodeText)
		e.put('"')
		return
	}
	spaces, breaks := false, false
	for i, r := range rs {
		switch {
		case r == ' ':
			inner := style == 0 || i != 0 && i != len(rs)-1
			if !spaces && e.column > wrap && inner && !(i+1 < len(rs) && rs[i+1] == ' ') {
				e.indent(continuation)
			} else {
				e.put(r)
			}
			spaces = true
		case isBreak(r):
			if !breaks && r == '\n' {
				e.newline('\n')
			}
			e.newline(r)
			breaks = true
		default:
			if breaks {
				e.indent(continuation)
			}
			if style == '\'' && r == '\'' {
				e.put('\'')
			}
			e.put(r)
			e.fresh, spaces, breaks = false, false, false
		}
	}
	if style != 0 {
		if breaks {
			e.indent(continuation)
		}
		e.put(rune(style))
	}
}

var escapeNames = map[rune]string{0: "0", 7: "a", 8: "b", 9: "t", 10: "n", 11: "v", 12: "f", 13: "r", 0x1b: "e",
	'"': `"`, '\\': `\`, 0x85: "N", 0xa0: "_", 0x2028: "L", 0x2029: "P"}

func (e *emitter) double(rs []rune, wrap int, unicodeText bool) {
	spaces := false
	for i, r := range rs {
		switch {
		case !printable(r) || !unicodeText && r > 0x7e || isBreak(r) || r == '"' || r == '\\':
			code, ok := escapeNames[r]
			switch {
			case ok:
			case r <= 0xff:
				code = fmt.Sprintf("x%02X", r)
			case r <= 0xffff:
				code = fmt.Sprintf("u%04X", r)
			default:
				code = fmt.Sprintf("U%08X", r)
			}
			for _, c := range `\` + code {
				e.put(c)
			}
			spaces = false
		case r == ' ' && !spaces && e.column > wrap && i != 0 && i != len(rs)-1:
			e.fresh = false
			e.indent(continuation)
			if rs[i+1] == ' ' {
				e.put('\\')
			}
			spaces = true
		default:
			e.put(r)
			spaces = r == ' '
		}
		e.fresh = false
	}
}

// renderScalar formats one "label value" line group with Unity's indentation and newline style.
func renderScalar(label, value, newline string) string {
	e := &emitter{column: utf8.RuneCountInString(label), fresh: false}
	e.b.WriteString(label)
	e.scalar(value, wrapWidth, true)
	text := e.b.String()
	if value == "" {
		text += " " // Unity leaves a space after an empty value.
	}
	lines := strings.Split(text, "\n")
	for i, line := range lines {
		if line != "" {
			lines[i] = "    " + line
		}
	}
	return strings.Join(lines, newline) + newline
}

// renderInline is an ASCII, single-line double quoted scalar.
func renderInline(value string) string {
	e := &emitter{}
	e.scalar(value, int(^uint(0)>>1), false)
	return strings.TrimPrefix(e.b.String(), " ")
}

// renderField formats a field; first marks the one carrying the list dash.
func renderField(f field, first bool, newline string) string {
	label := "  " + f.name + ":"
	if first {
		label = "- " + f.name + ":"
	}
	if !f.isList {
		return renderScalar(label, f.value, newline)
	}
	if len(f.list) == 0 {
		return "    " + label + " []" + newline
	}
	out := "    " + label + newline
	for _, value := range f.list {
		out += renderScalar("  -", value, newline)
	}
	return out
}
