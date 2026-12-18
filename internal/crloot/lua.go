package crloot

import (
	"bytes"
	"fmt"
	"math"
	"strconv"
	"strings"
	"unicode/utf8"
)

// maxLuaDepth bounds table nesting so a damaged file cannot exhaust the stack.
const maxLuaDepth = 200

// Table is a decoded Lua table. Keys are strings, float64 numbers or booleans;
// values are nil-free: bool, float64, string or *Table.
//
// The entries are a list in the order the file assigned them, and only a table
// of more than indexFrom entries gets a map to find them: a SavedVariables file
// is mostly small tables ({ drops = 3, quantity = 4 }), which a map each would
// make many times larger than the file.
type Table struct {
	entries []luaEntry
	index   map[any]int // key → its place in entries; nil up to indexFrom entries
}

type luaEntry struct{ key, val any }

const indexFrom = 8

func newTable() *Table { return &Table{} }

// smallNumbers are the whole numbers a file is full of (counts, list places),
// boxed once: a float64 in an interface takes an allocation of its own.
var smallNumbers = func() (out [1024]any) {
	for i := range out {
		out[i] = float64(i)
	}
	return out
}()

// boxNumber puts f in an interface, sharing the box of a small whole number.
func boxNumber(f float64) any {
	if f >= 0 && f < float64(len(smallNumbers)) && f == math.Trunc(f) && !math.Signbit(f) {
		return smallNumbers[int(f)]
	}
	return f
}

// normalizeKey makes integer keys of any Go type equal to Lua's numbers.
func normalizeKey(key any) any {
	switch k := key.(type) {
	case int:
		return boxNumber(float64(k))
	case int64:
		return boxNumber(float64(k))
	case float64:
		if k == 0 {
			return smallNumbers[0] // -0 and 0 are the same key
		}
	}
	return key
}

// find is the place of a normalized key in entries, -1 when absent.
func (t *Table) find(key any) int {
	if t.index != nil {
		if i, ok := t.index[key]; ok {
			return i
		}
		return -1
	}
	for i := range t.entries {
		if t.entries[i].key == key {
			return i
		}
	}
	return -1
}

// Get returns the value at key, or nil.
func (t *Table) Get(key any) any {
	if t == nil {
		return nil
	}
	if i := t.find(normalizeKey(key)); i >= 0 {
		return t.entries[i].val
	}
	return nil
}

// count is the number of entries.
func (t *Table) count() int {
	if t == nil {
		return 0
	}
	return len(t.entries)
}

// Len is the length of the array part: the largest n with 1..n all present.
func (t *Table) Len() int {
	if t == nil {
		return 0
	}
	n := 0
	for t.Get(n+1) != nil {
		n++
	}
	return n
}

// Keys returns the present keys in the order the file assigned them.
func (t *Table) Keys() []any {
	if t == nil {
		return nil
	}
	out := make([]any, len(t.entries))
	for i, e := range t.entries {
		out[i] = e.key
	}
	return out
}

// Values returns the array part in order, then every other value in the order
// the file assigned it.
func (t *Table) Values() []any {
	if t == nil {
		return nil
	}
	n := t.Len()
	out := make([]any, 0, len(t.entries))
	for i := 1; i <= n; i++ {
		out = append(out, t.Get(i))
	}
	for _, e := range t.entries {
		if f, ok := e.key.(float64); ok && f >= 1 && f <= float64(n) && f == math.Trunc(f) {
			continue
		}
		out = append(out, e.val)
	}
	return out
}

// set assigns a normalized key; a nil value removes it.
func (t *Table) set(key, value any) {
	i := t.find(key)
	switch {
	case value == nil:
		if i >= 0 {
			t.entries = append(t.entries[:i], t.entries[i+1:]...)
			t.reindex()
		}
	case i >= 0:
		t.entries[i].val = value
	default:
		t.entries = append(t.entries, luaEntry{key, value})
		if t.index != nil {
			t.index[key] = len(t.entries) - 1
		} else if len(t.entries) > indexFrom {
			t.reindex()
		}
	}
}

// reindex builds the index again, or drops it from a small table.
func (t *Table) reindex() {
	if len(t.entries) <= indexFrom {
		t.index = nil
		return
	}
	t.index = make(map[any]int, len(t.entries))
	for i, e := range t.entries {
		t.index[e.key] = i
	}
}

// DecodeSavedVariables decodes a WoW SavedVariables file without executing it:
// a sequence of `Name = value` assignments whose values are Lua data (nil,
// booleans, numbers, strings and table constructors). It returns the globals.
func DecodeSavedVariables(src []byte) (map[string]any, error) {
	p := &luaParser{src: src, texts: map[string]any{}}
	if bytes.HasPrefix(src, []byte("\xef\xbb\xbf")) {
		p.pos = 3
	}
	globals := map[string]any{}
	for {
		if err := p.skip(); err != nil {
			return nil, err
		}
		if p.eof() {
			return globals, nil
		}
		name, ok := p.identifier()
		if !ok || luaKeywords[name] {
			return nil, p.errorf("expected a global name")
		}
		if err := p.skip(); err != nil {
			return nil, err
		}
		if !p.take('=') || p.peek('=') {
			return nil, p.errorf("expected '=' after %s", name)
		}
		v, err := p.value()
		if err != nil {
			return nil, err
		}
		if v == nil {
			delete(globals, name)
		} else {
			globals[name] = v
		}
		if err := p.skip(); err != nil {
			return nil, err
		}
		p.take(';')
	}
}

var luaKeywords = map[string]bool{
	"and": true, "break": true, "do": true, "else": true, "elseif": true, "end": true, "false": true,
	"for": true, "function": true, "goto": true, "if": true, "in": true, "local": true, "nil": true,
	"not": true, "or": true, "repeat": true, "return": true, "then": true, "true": true, "until": true, "while": true,
}

type luaParser struct {
	src   []byte
	pos   int
	depth int
	// texts shares the box of the short strings a file repeats (the keys of
	// its records), up to maxTexts of them.
	texts map[string]any
}

const (
	maxTextLen = 32
	maxTexts   = 4096
)

// text boxes a string read from the file.
func (p *luaParser) text(b []byte) any {
	if len(b) > maxTextLen {
		return string(b)
	}
	if v, ok := p.texts[string(b)]; ok {
		return v
	}
	s := string(b)
	var v any = s
	if len(p.texts) < maxTexts {
		p.texts[s] = v
	}
	return v
}

func (p *luaParser) eof() bool { return p.pos >= len(p.src) }

func (p *luaParser) peek(c byte) bool { return p.pos < len(p.src) && p.src[p.pos] == c }

func (p *luaParser) take(c byte) bool {
	if p.peek(c) {
		p.pos++
		return true
	}
	return false
}

func (p *luaParser) errorf(format string, args ...any) error {
	line := 1 + bytes.Count(p.src[:min(p.pos, len(p.src))], []byte("\n"))
	return fmt.Errorf("lua line %d (byte %d): %s", line, p.pos, fmt.Sprintf(format, args...))
}

// value parses one data value; a nil literal returns (nil, nil).
func (p *luaParser) value() (any, error) {
	if err := p.skip(); err != nil {
		return nil, err
	}
	if p.eof() {
		return nil, p.errorf("expected a value")
	}
	c := p.src[p.pos]
	switch {
	case c == '{':
		return p.table()
	case c == '"' || c == '\'':
		b, err := p.quoted()
		if err != nil {
			return nil, err
		}
		return p.text(b), nil
	case c == '[':
		if level, ok := p.longBracket(); ok {
			return p.longString(level)
		}
		return nil, p.errorf("unexpected '['")
	case c == '-':
		p.pos++
		for p.pos < len(p.src) && isLuaSpace(p.src[p.pos]) {
			p.pos++
		}
		n, err := p.numeric()
		if err != nil {
			return nil, err
		}
		return -n, nil
	case isLuaDigit(c) || c == '.' && p.pos+1 < len(p.src) && isLuaDigit(p.src[p.pos+1]):
		f, err := p.number()
		if err != nil {
			return nil, err
		}
		return boxNumber(f), nil
	case isLuaIdentStart(c):
		start := p.pos
		name, _ := p.identifier()
		switch name {
		case "nil":
			return nil, nil
		case "true":
			return true, nil
		case "false":
			return false, nil
		}
		p.pos = start
		return p.numeric()
	}
	return nil, p.errorf("unexpected %q", c)
}

// numeric parses a number or one of the spellings of infinity and NaN a
// serializer may leave behind (math.huge, inf, nan).
func (p *luaParser) numeric() (float64, error) {
	if p.pos < len(p.src) && (isLuaDigit(p.src[p.pos]) || p.src[p.pos] == '.') {
		return p.number()
	}
	start := p.pos
	name, ok := p.identifier()
	switch {
	case !ok:
		return 0, p.errorf("expected a number")
	case name == "math" && p.take('.'):
		if field, _ := p.identifier(); field == "huge" {
			return math.Inf(1), nil
		}
	case name == "inf":
		return math.Inf(1), nil
	case name == "nan":
		return math.NaN(), nil
	}
	p.pos = start
	return 0, p.errorf("identifier %q is not a data value", name)
}

func (p *luaParser) number() (float64, error) {
	start := p.pos
	var text string
	if p.pos+1 < len(p.src) && p.src[p.pos] == '0' && (p.src[p.pos+1] == 'x' || p.src[p.pos+1] == 'X') {
		p.pos += 2
		digits := 0
		for p.pos < len(p.src) && isLuaHex(p.src[p.pos]) {
			p.pos++
			digits++
		}
		if p.take('.') {
			for p.pos < len(p.src) && isLuaHex(p.src[p.pos]) {
				p.pos++
				digits++
			}
		}
		if digits == 0 {
			return 0, p.errorf("malformed hexadecimal number")
		}
		exponent := false
		if p.pos < len(p.src) && (p.src[p.pos] == 'p' || p.src[p.pos] == 'P') {
			p.pos++
			if err := p.exponentDigits(); err != nil {
				return 0, err
			}
			exponent = true
		}
		text = string(p.src[start:p.pos])
		if !exponent {
			text += "p0" // Go requires the binary exponent of a hex float
		}
	} else {
		digits := 0
		for p.pos < len(p.src) && isLuaDigit(p.src[p.pos]) {
			p.pos++
			digits++
		}
		if p.take('.') {
			for p.pos < len(p.src) && isLuaDigit(p.src[p.pos]) {
				p.pos++
				digits++
			}
		}
		if digits == 0 {
			return 0, p.errorf("malformed number")
		}
		if p.pos < len(p.src) && (p.src[p.pos] == 'e' || p.src[p.pos] == 'E') {
			p.pos++
			if err := p.exponentDigits(); err != nil {
				return 0, err
			}
		}
		text = string(p.src[start:p.pos])
	}
	if p.pos < len(p.src) && (isLuaIdentStart(p.src[p.pos]) || isLuaDigit(p.src[p.pos])) {
		return 0, p.errorf("malformed number near %q", p.src[start:p.pos+1])
	}
	f, err := strconv.ParseFloat(text, 64)
	if err != nil && !math.IsInf(f, 0) { // out of range still reads as ±inf, as in Lua
		return 0, p.errorf("malformed number %q", text)
	}
	return f, nil
}

func (p *luaParser) exponentDigits() error {
	if p.pos < len(p.src) && (p.src[p.pos] == '+' || p.src[p.pos] == '-') {
		p.pos++
	}
	digits := p.pos
	for p.pos < len(p.src) && isLuaDigit(p.src[p.pos]) {
		p.pos++
	}
	if p.pos == digits {
		return p.errorf("malformed number exponent")
	}
	return nil
}

func (p *luaParser) table() (*Table, error) {
	p.depth++
	defer func() { p.depth-- }()
	if p.depth > maxLuaDepth {
		return nil, p.errorf("tables nested deeper than %d", maxLuaDepth)
	}
	p.pos++ // '{'
	t := newTable()
	next := 1
	for {
		if err := p.skip(); err != nil {
			return nil, err
		}
		if p.take('}') {
			return t, nil
		}
		if p.eof() {
			return nil, p.errorf("unterminated table")
		}
		switch c := p.src[p.pos]; {
		case c == '[' && !p.isLongBracketAt(p.pos):
			p.pos++
			key, err := p.value()
			if err != nil {
				return nil, err
			}
			if err := p.skip(); err != nil {
				return nil, err
			}
			if !p.take(']') {
				return nil, p.errorf("expected ']'")
			}
			if err := p.skip(); err != nil {
				return nil, err
			}
			if !p.take('=') {
				return nil, p.errorf("expected '=' after table key")
			}
			val, err := p.value()
			if err != nil {
				return nil, err
			}
			switch k := key.(type) {
			case nil:
				return nil, p.errorf("table key is nil")
			case *Table:
				return nil, p.errorf("table keys must be strings, numbers or booleans")
			case float64:
				if math.IsNaN(k) {
					return nil, p.errorf("table key is NaN")
				}
			}
			t.set(normalizeKey(key), val)
		case isLuaIdentStart(c):
			start := p.pos
			name, _ := p.identifier()
			if err := p.skip(); err != nil {
				return nil, err
			}
			if p.peek('=') && !(p.pos+1 < len(p.src) && p.src[p.pos+1] == '=') {
				p.pos++
				val, err := p.value()
				if err != nil {
					return nil, err
				}
				t.set(name, val)
				break
			}
			p.pos = start
			fallthrough
		default:
			val, err := p.value()
			if err != nil {
				return nil, err
			}
			t.set(boxNumber(float64(next)), val)
			next++
		}
		if err := p.skip(); err != nil {
			return nil, err
		}
		if p.take(',') || p.take(';') {
			continue
		}
		if p.take('}') {
			return t, nil
		}
		return nil, p.errorf("expected ',' or '}' in table")
	}
}

// quoted reads a quoted string: a slice of the file when it has no escapes, a
// new buffer when it has.
func (p *luaParser) quoted() ([]byte, error) {
	quote := p.src[p.pos]
	p.pos++
	start := p.pos
	for p.pos < len(p.src) {
		switch p.src[p.pos] {
		case quote:
			p.pos++
			return p.src[start : p.pos-1], nil
		case '\\', '\n', '\r':
		default:
			p.pos++
			continue
		}
		break
	}
	b := append([]byte(nil), p.src[start:p.pos]...)
	for {
		if p.eof() {
			return nil, p.errorf("unterminated string")
		}
		c := p.src[p.pos]
		p.pos++
		switch c {
		case quote:
			return b, nil
		case '\n', '\r':
			return nil, p.errorf("unfinished string")
		case '\\':
			var err error
			if b, err = p.escape(b); err != nil {
				return nil, err
			}
		default:
			b = append(b, c)
		}
	}
}

func (p *luaParser) escape(b []byte) ([]byte, error) {
	if p.eof() {
		return nil, p.errorf("unfinished string escape")
	}
	c := p.src[p.pos]
	p.pos++
	switch c {
	case 'a':
		return append(b, '\a'), nil
	case 'b':
		return append(b, '\b'), nil
	case 'f':
		return append(b, '\f'), nil
	case 'n':
		return append(b, '\n'), nil
	case 'r':
		return append(b, '\r'), nil
	case 't':
		return append(b, '\t'), nil
	case 'v':
		return append(b, '\v'), nil
	case '\\', '"', '\'':
		return append(b, c), nil
	case '\n', '\r':
		// An escaped line break is a newline; \r\n and \n\r count as one.
		if p.pos < len(p.src) && (p.src[p.pos] == '\n' || p.src[p.pos] == '\r') && p.src[p.pos] != c {
			p.pos++
		}
		return append(b, '\n'), nil
	case 'x':
		if p.pos+2 > len(p.src) || !isLuaHex(p.src[p.pos]) || !isLuaHex(p.src[p.pos+1]) {
			return nil, p.errorf("hexadecimal digit expected in \\x escape")
		}
		v, _ := strconv.ParseUint(string(p.src[p.pos:p.pos+2]), 16, 8)
		p.pos += 2
		return append(b, byte(v)), nil
	case 'z':
		for p.pos < len(p.src) && isLuaSpace(p.src[p.pos]) {
			p.pos++
		}
		return b, nil
	case 'u':
		if !p.take('{') {
			return nil, p.errorf("missing '{' in \\u{xxxx}")
		}
		start := p.pos
		for p.pos < len(p.src) && isLuaHex(p.src[p.pos]) {
			p.pos++
		}
		v, err := strconv.ParseUint(string(p.src[start:p.pos]), 16, 32)
		if p.pos == start || err != nil || v > utf8.MaxRune || !p.take('}') {
			return nil, p.errorf("malformed \\u{xxxx} escape")
		}
		return utf8.AppendRune(b, rune(v)), nil
	}
	if !isLuaDigit(c) {
		return nil, p.errorf("invalid escape sequence \\%c", c)
	}
	v := int(c - '0')
	for i := 1; i < 3 && p.pos < len(p.src) && isLuaDigit(p.src[p.pos]); i++ {
		v = v*10 + int(p.src[p.pos]-'0')
		p.pos++
	}
	if v > 255 {
		return nil, p.errorf("decimal escape too large")
	}
	return append(b, byte(v)), nil
}

// isLongBracketAt reports whether a long bracket ([[ or [=*[) opens at i.
func (p *luaParser) isLongBracketAt(i int) bool {
	if i >= len(p.src) || p.src[i] != '[' {
		return false
	}
	i++
	for i < len(p.src) && p.src[i] == '=' {
		i++
	}
	return i < len(p.src) && p.src[i] == '['
}

// longBracket consumes an opening long bracket and returns its level.
func (p *luaParser) longBracket() (int, bool) {
	if !p.isLongBracketAt(p.pos) {
		return 0, false
	}
	p.pos++
	level := 0
	for p.src[p.pos] == '=' {
		level++
		p.pos++
	}
	p.pos++
	return level, true
}

// longString reads the body of a long string whose opening bracket was consumed.
func (p *luaParser) longString(level int) (string, error) {
	// A line break right after the opening bracket is not part of the string.
	if p.pos < len(p.src) && (p.src[p.pos] == '\n' || p.src[p.pos] == '\r') {
		first := p.src[p.pos]
		p.pos++
		if p.pos < len(p.src) && (p.src[p.pos] == '\n' || p.src[p.pos] == '\r') && p.src[p.pos] != first {
			p.pos++
		}
	}
	closing := "]" + strings.Repeat("=", level) + "]"
	end := bytes.Index(p.src[p.pos:], []byte(closing))
	if end < 0 {
		return "", p.errorf("unfinished long string")
	}
	body := string(p.src[p.pos : p.pos+end])
	p.pos += end + len(closing)
	// Lua reads every line break sequence in a long string as "\n".
	body = strings.NewReplacer("\r\n", "\n", "\n\r", "\n", "\r", "\n").Replace(body)
	return body, nil
}

// skip passes whitespace and comments.
func (p *luaParser) skip() error {
	for {
		for p.pos < len(p.src) && isLuaSpace(p.src[p.pos]) {
			p.pos++
		}
		if p.pos+1 >= len(p.src) || p.src[p.pos] != '-' || p.src[p.pos+1] != '-' {
			return nil
		}
		p.pos += 2
		if level, ok := p.longBracket(); ok {
			if _, err := p.longString(level); err != nil {
				return p.errorf("unfinished long comment")
			}
			continue
		}
		for p.pos < len(p.src) && p.src[p.pos] != '\n' && p.src[p.pos] != '\r' {
			p.pos++
		}
	}
}

func (p *luaParser) identifier() (string, bool) {
	if p.pos >= len(p.src) || !isLuaIdentStart(p.src[p.pos]) {
		return "", false
	}
	start := p.pos
	for p.pos < len(p.src) && (isLuaIdentStart(p.src[p.pos]) || isLuaDigit(p.src[p.pos])) {
		p.pos++
	}
	return string(p.src[start:p.pos]), true
}

func isLuaIdentStart(c byte) bool { return c == '_' || c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' }
func isLuaDigit(c byte) bool      { return c >= '0' && c <= '9' }
func isLuaHex(c byte) bool        { return isLuaDigit(c) || c >= 'a' && c <= 'f' || c >= 'A' && c <= 'F' }
func isLuaSpace(c byte) bool {
	return c == ' ' || c == '\t' || c == '\n' || c == '\r' || c == '\v' || c == '\f'
}
