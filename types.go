package pdfmerge

import (
	"bytes"
	"encoding/hex"
	"fmt"
	"math"
	"strconv"
	"strings"
)

// Value represents any PDF object parsed by [Parser] or serialized by [Document].
//
// PHP equivalent: setasign\Fpdi\PdfParser\Type\PdfType.
type Value interface {
	pdfValue()
}

// Null represents the PDF null object.
// PHP equivalent: setasign\Fpdi\PdfParser\Type\PdfNull.
type Null struct{}

func (Null) pdfValue() {}

// Boolean represents a PDF boolean value (true or false).
// PHP equivalent: setasign\Fpdi\PdfParser\Type\PdfBoolean.
type Boolean struct {
	Value bool
}

func (Boolean) pdfValue() {}

// Integer represents a PDF integer numeric object.
// PHP equivalent: setasign\Fpdi\PdfParser\Type\PdfNumeric (int).
type Integer struct {
	Value int64
}

func (Integer) pdfValue() {}

// Real represents a PDF real (floating-point) numeric object.
// PHP equivalent: setasign\Fpdi\PdfParser\Type\PdfNumeric (float).
type Real struct {
	Value float64
}

func (Real) pdfValue() {}

// NumericFloat extracts a float64 from an [Integer] or [Real] value.
func NumericFloat(v Value) (float64, bool) {
	switch n := v.(type) {
	case Integer:
		return float64(n.Value), true
	case Real:
		if math.IsNaN(n.Value) || math.IsInf(n.Value, 0) {
			return 0, false
		}
		return n.Value, true
	default:
		return 0, false
	}
}

// NumericInt extracts an int64 from an [Integer] or integral [Real] value.
func NumericInt(v Value) (int64, bool) {
	switch n := v.(type) {
	case Integer:
		return n.Value, true
	case Real:
		if math.IsNaN(n.Value) || math.IsInf(n.Value, 0) {
			return 0, false
		}
		if n.Value > float64(math.MaxInt64) || n.Value < float64(math.MinInt64) {
			return 0, false
		}
		return int64(n.Value), true
	default:
		return 0, false
	}
}

// Name represents a PDF name object without the leading '/'.
// Value holds the raw PDF-encoded name bytes (preserving any #XX escapes as parsed).
// PHP equivalent: setasign\Fpdi\PdfParser\Type\PdfName.
type Name struct {
	Value string
}

func (Name) pdfValue() {}

// Unescape returns the decoded name with #XX hex escapes expanded.
// PHP equivalent: setasign\Fpdi\PdfParser\Type\PdfName::unescape().
func (n Name) Unescape() string {
	return UnescapeName(n.Value)
}

// UnescapeName decodes #XX hex escapes in a PDF name.
// PHP equivalent: setasign\Fpdi\PdfParser\Type\PdfName::unescape().
func UnescapeName(s string) string {
	if !strings.ContainsRune(s, '#') {
		return s
	}
	var b strings.Builder
	b.Grow(len(s))
	for i := 0; i < len(s); i++ {
		if s[i] == '#' && i+2 < len(s) {
			hi, ok1 := fromHexDigit(s[i+1])
			lo, ok2 := fromHexDigit(s[i+2])
			if ok1 && ok2 {
				b.WriteByte((hi << 4) | lo)
				i += 2
				continue
			}
		}
		b.WriteByte(s[i])
	}
	return b.String()
}

// EscapeName encodes characters outside PDF regular name bytes as #XX.
// PHP equivalent: setasign\Fpdi\PdfParser\Type\PdfName::escape().
func EscapeName(s string) string {
	var b strings.Builder
	changed := false
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c <= 0x21 || c >= 0x7e || isPDFDelimiter(c) || c == '#' {
			if !changed {
				b.Grow(len(s) + 8)
				b.WriteString(s[:i])
				changed = true
			}
			fmt.Fprintf(&b, "#%02x", c)
		} else if changed {
			b.WriteByte(c)
		}
	}
	if !changed {
		return s
	}
	return b.String()
}

// String represents a PDF literal string without its enclosing parentheses.
// Value holds the raw escaped PDF literal content, matching FPDI's PdfString::$value.
// PHP equivalent: setasign\Fpdi\PdfParser\Type\PdfString.
type String struct {
	Value string
}

func (String) pdfValue() {}

// Unescape decodes PDF literal string escape sequences.
// PHP equivalent: setasign\Fpdi\PdfParser\Type\PdfString::unescape().
func (s String) Unescape() string {
	return UnescapeString(s.Value)
}

// EscapeString escapes special bytes for inclusion inside a PDF literal string (...).
// PHP equivalent: setasign\Fpdi\PdfParser\Type\PdfString::escape().
func EscapeString(s string) string {
	var b strings.Builder
	changed := false
	for i := 0; i < len(s); i++ {
		c := s[i]
		var rep string
		switch c {
		case '\\':
			rep = `\\`
		case '(':
			rep = `\(`
		case ')':
			rep = `\)`
		case '\r':
			rep = `\r`
		case '\n':
			rep = `\n`
		case '\t':
			rep = `\t`
		case '\b':
			rep = `\b`
		case '\f':
			rep = `\f`
		}
		if rep != "" {
			if !changed {
				b.Grow(len(s) + 8)
				b.WriteString(s[:i])
				changed = true
			}
			b.WriteString(rep)
		} else if changed {
			b.WriteByte(c)
		}
	}
	if !changed {
		return s
	}
	return b.String()
}

// UnescapeString decodes PDF literal string escape sequences according to ISO 32000-1 §7.3.4.2.
// PHP equivalent: setasign\Fpdi\PdfParser\Type\PdfString::unescape().
func UnescapeString(s string) string {
	if !strings.ContainsRune(s, '\\') {
		return s
	}
	var b strings.Builder
	b.Grow(len(s))
	n := len(s)
	for i := 0; i < n; i++ {
		if s[i] != '\\' {
			b.WriteByte(s[i])
			continue
		}
		if i == n-1 {
			break
		}
		i++
		switch s[i] {
		case ')', '(', '\\':
			b.WriteByte(s[i])
		case 'f':
			b.WriteByte('\f')
		case 'b':
			b.WriteByte('\b')
		case 't':
			b.WriteByte('\t')
		case 'r':
			b.WriteByte('\r')
		case 'n':
			b.WriteByte('\n')
		case '\r':
			if i+1 < n && s[i+1] == '\n' {
				i++
			}
		case '\n':
			// line continuation
		default:
			if s[i] >= '0' && s[i] <= '9' {
				// Up to three digits, then PHP's octdec() and chr(): a digit above 7 counts for
				// nothing, and the value is cut to a byte.
				end := min(i+3, n)
				taken := 0
				for i+taken < end && s[i+taken] >= '0' && s[i+taken] <= '9' {
					taken++
				}
				val := 0
				for k := range taken {
					if digit := s[i+k]; digit <= '7' {
						val = val*8 + int(digit-'0')
					}
				}
				i += taken - 1
				b.WriteByte(byte(val))
			} else {
				b.WriteByte(s[i])
			}
		}
	}
	return b.String()
}

// HexString represents a PDF hexadecimal string without its enclosing angle brackets.
// PHP equivalent: setasign\Fpdi\PdfParser\Type\PdfHexString.
type HexString struct {
	Value string
}

func (HexString) pdfValue() {}

// Decode decodes the hexadecimal payload into raw bytes.
func (h HexString) Decode() ([]byte, error) {
	return DecodeHexString(h.Value)
}

// DecodeHexString decodes a PDF hex string payload, ignoring whitespace and padding odd digits with '0'.
func DecodeHexString(s string) ([]byte, error) {
	var clean strings.Builder
	clean.Grow(len(s))
	for i := range s {
		c := s[i]
		if isPDFWhitespace(c) {
			continue
		}
		if _, ok := fromHexDigit(c); !ok {
			return nil, fmt.Errorf("%w: invalid hex byte 0x%02x", ErrInvalidType, c)
		}
		clean.WriteByte(c)
	}
	str := clean.String()
	if len(str)%2 == 1 {
		str += "0"
	}
	return hex.DecodeString(str)
}

// Array represents a PDF array object.
// PHP equivalent: setasign\Fpdi\PdfParser\Type\PdfArray.
type Array struct {
	Items []Value
}

func (*Array) pdfValue() {}

// DictEntry is a single key/value pair inside a [Dictionary], preserving key insertion order.
type DictEntry struct {
	Key   string
	Value Value
}

// indexedFrom is the number of entries from which a dictionary keeps an index of its keys, so
// that a lookup does not scan every entry (PdfDictionary::create in PHP relies on the array
// hash table).
const indexedFrom = 16

// Dictionary represents a PDF dictionary object with deterministic key order.
// PHP equivalent: setasign\Fpdi\PdfParser\Type\PdfDictionary.
type Dictionary struct {
	Entries []DictEntry
	// The position of each key in Entries; kept from indexedFrom entries on.
	index map[string]int
}

func (*Dictionary) pdfValue() {}

// NewDictionary creates an empty [Dictionary].
func NewDictionary() *Dictionary {
	return &Dictionary{}
}

// buildIndex indexes the keys of d.
func (d *Dictionary) buildIndex() {
	index := make(map[string]int, len(d.Entries))
	for i, entry := range d.Entries {
		index[entry.Key] = i
	}
	d.index = index
}

// position returns the position of key in the entries, counting from the first one.
func (d *Dictionary) position(key string) (int, bool) {
	if d.index == nil && len(d.Entries) >= indexedFrom {
		d.buildIndex()
	}
	if d.index != nil {
		i, ok := d.index[key]
		return i, ok
	}
	for i := len(d.Entries) - 1; i >= 0; i-- {
		if d.Entries[i].Key == key {
			return i, true
		}
	}
	return 0, false
}

// Get returns the value for key, or [Null] if the key is absent.
// PHP equivalent: setasign\Fpdi\PdfParser\Type\PdfDictionary::get().
func (d *Dictionary) Get(key string) Value {
	if d == nil {
		return Null{}
	}
	if value, ok := d.Lookup(key); ok {
		return value
	}
	return Null{}
}

// Lookup returns the value for key and whether key was present.
func (d *Dictionary) Lookup(key string) (Value, bool) {
	if d == nil {
		return nil, false
	}
	if i, ok := d.position(key); ok {
		return d.Entries[i].Value, true
	}
	return nil, false
}

// Has reports whether key is present in d.
func (d *Dictionary) Has(key string) bool {
	_, ok := d.Lookup(key)
	return ok
}

// Set replaces an existing key or appends a new entry.
func (d *Dictionary) Set(key string, val Value) {
	if i, ok := d.position(key); ok {
		d.Entries[i].Value = val
		return
	}
	d.Entries = append(d.Entries, DictEntry{Key: key, Value: val})
	if d.index != nil {
		d.index[key] = len(d.Entries) - 1
	} else if len(d.Entries) >= indexedFrom {
		d.buildIndex()
	}
}

// Delete removes key from d if present.
func (d *Dictionary) Delete(key string) {
	out := d.Entries[:0]
	for _, e := range d.Entries {
		if e.Key != key {
			out = append(out, e)
		}
	}
	d.Entries = out
	// The positions changed; the index is built again when it is needed.
	d.index = nil
}

// Clone returns a shallow copy of d with its own entry slice.
func (d *Dictionary) Clone() *Dictionary {
	if d == nil {
		return NewDictionary()
	}
	entries := make([]DictEntry, len(d.Entries))
	copy(entries, d.Entries)
	return &Dictionary{Entries: entries}
}

// Stream represents a PDF stream object: its dictionary and its raw (filtered) bytes as they
// are stored between `stream` and `endstream`.
//
// FPDI reads the bytes of a stream only when they are asked for, so an object whose `endstream`
// is missing is read like any other; the error comes when its bytes are requested.
//
// PHP equivalent: setasign\Fpdi\PdfParser\Type\PdfStream.
type Stream struct {
	Dict *Dictionary
	raw  []byte
	// The document has no `endstream` for this stream, so its bytes could not be read.
	unextractable bool
	// The parser the stream was read by, for its limits and its count of decoded bytes.
	parser *Parser
	// How many times the bytes were decoded so far; a limit counts on from the second time.
	decodes int
}

// noteDecode notes that the bytes are about to be decoded once more, and tells whether they were
// decoded before.
func (s *Stream) noteDecode() bool {
	before := s.decodes
	s.decodes++
	return before > 0
}

func (*Stream) pdfValue() {}

// NewStream creates a [Stream] from a dictionary and raw byte payload.
func NewStream(dict *Dictionary, raw []byte) *Stream {
	if dict == nil {
		dict = NewDictionary()
	}
	cp := make([]byte, len(raw))
	copy(cp, raw)
	return &Stream{Dict: dict, raw: cp}
}

// RawBytes returns the raw (encoded) stream bytes (PdfStream::getStream in PHP): the error that
// method raises in PHP when the document has no `endstream` for them.
func (s *Stream) RawBytes() ([]byte, error) {
	if s == nil {
		return nil, fmt.Errorf("%w: nil stream", ErrInvalidType)
	}
	if s.unextractable {
		return nil, typeError("cannot extract stream")
	}
	return s.raw, nil
}

// UnfilteredBytes returns the decoded stream bytes after applying every /Filter in order.
// PHP equivalent: setasign\Fpdi\PdfParser\Type\PdfStream::getUnfilteredStream().
func (s *Stream) UnfilteredBytes() ([]byte, error) {
	raw, err := s.RawBytes()
	if err != nil {
		return nil, err
	}
	limits := DefaultLimits()
	budget := int64(0)
	cost := decodeCost{}
	if s.parser != nil {
		limits = s.parser.limits
		budget = s.parser.decodedBytes
		// A document that decoded more than it may decodes nothing more.
		if err := checkDecodedTotal(budget, limits); err != nil {
			return nil, err
		}
		cost = decodeCost{p: s.parser, rawReadBefore: s.noteDecode()}
	}
	decoded, err := decodeStreamFilters(raw, s.Dict, limits, &budget, cost)
	if s.parser != nil {
		s.parser.decodedBytes = budget
	}
	return decoded, err
}

// Filters returns the filter names the stream's dictionary declares
// (PdfStream::getFilters in PHP). An entry that is no name, an indirect reference included, is
// left out.
func (s *Stream) Filters() ([]Name, error) {
	if s == nil || s.Dict == nil {
		return nil, nil
	}
	switch v := s.Dict.Get("Filter").(type) {
	case Name:
		return []Name{v}, nil
	case *Array:
		out := make([]Name, 0, len(v.Items))
		for _, item := range v.Items {
			if name, ok := item.(Name); ok {
				out = append(out, name)
			}
		}
		return out, nil
	}
	return nil, nil
}

// IndirectRef represents a PDF indirect object reference (`N G R`).
// PHP equivalent: setasign\Fpdi\PdfParser\Type\PdfIndirectObjectReference.
type IndirectRef struct {
	ObjectNumber int
	Generation   int
}

func (IndirectRef) pdfValue() {}

// IndirectObject represents a numbered PDF indirect object (`N G obj ... endobj`).
// PHP equivalent: setasign\Fpdi\PdfParser\Type\PdfIndirectObject.
type IndirectObject struct {
	ObjectNumber int
	Generation   int
	Value        Value
}

func (*IndirectObject) pdfValue() {}

// Token represents a raw PDF keyword token (such as "xref", "trailer", "endstream").
// PHP equivalent: setasign\Fpdi\PdfParser\Type\PdfToken.
type Token struct {
	Value string
}

func (Token) pdfValue() {}

func isPDFWhitespace(b byte) bool {
	switch b {
	case 0x00, 0x09, 0x0a, 0x0c, 0x0d, 0x20:
		return true
	default:
		return false
	}
}

func isPDFDelimiter(b byte) bool {
	switch b {
	case '(', ')', '<', '>', '[', ']', '{', '}', '/', '%':
		return true
	default:
		return false
	}
}

func fromHexDigit(b byte) (byte, bool) {
	switch {
	case b >= '0' && b <= '9':
		return b - '0', true
	case b >= 'a' && b <= 'f':
		return b - 'a' + 10, true
	case b >= 'A' && b <= 'F':
		return b - 'A' + 10, true
	default:
		return 0, false
	}
}

// appendPDFReal formats a float64 the way FPDI's writePdfType formats real numbers (up to 5 decimals,
// trimmed), written at the end of dst.
func appendPDFReal(dst []byte, f float64) []byte {
	if math.IsNaN(f) || math.IsInf(f, 0) || f == 0 {
		return append(dst, '0')
	}
	var scratch [64]byte
	s := strconv.AppendFloat(scratch[:0], f, 'f', 5, 64)
	s = bytes.TrimRight(s, "0")
	s = bytes.TrimRight(s, ".")
	// A negative value so small that it rounds to nothing keeps its sign (`-0`).
	if len(s) == 0 {
		return append(dst, '0')
	}
	return append(dst, s...)
}
