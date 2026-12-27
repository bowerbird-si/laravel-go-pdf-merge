package pdfmerge

import (
	"bytes"
	"errors"
	"fmt"
	"math"
	"strconv"
	"strings"
)

// byteReader scans a PDF byte slice.
type byteReader struct {
	data []byte
	pos  int
}

func newByteReader(data []byte) *byteReader {
	return &byteReader{data: data}
}

func (r *byteReader) seek(pos int) {
	if pos < 0 {
		pos = 0
	}
	if pos > len(r.data) {
		pos = len(r.data)
	}
	r.pos = pos
}

func (r *byteReader) peekByte() (byte, bool) {
	if r.pos >= len(r.data) {
		return 0, false
	}
	return r.data[r.pos], true
}

func (r *byteReader) readByte() (byte, bool) {
	if r.pos >= len(r.data) {
		return 0, false
	}
	b := r.data[r.pos]
	r.pos++
	return b, true
}

// readLineMax reads a line of at most max bytes, as StreamReader::readLine($length) does in PHP.
// The end of line is consumed with the line.
func (r *byteReader) readLineMax(max int) ([]byte, bool) {
	if r.pos >= len(r.data) {
		return nil, false
	}
	start := r.pos
	end := r.pos
	for end < len(r.data) && end-start < max {
		b := r.data[end]
		end++
		if b == '\n' {
			break
		}
		if b == '\r' {
			if end < len(r.data) && r.data[end] == '\n' {
				end++
			}
			break
		}
	}
	r.pos = end
	return r.data[start:end], true
}

// readBytes reads exactly n bytes; ok is false when the data ends before.
func (r *byteReader) readBytes(n int) ([]byte, bool) {
	end := r.pos + n
	if end < r.pos || end > len(r.data) {
		return nil, false
	}
	read := r.data[r.pos:end]
	r.pos = end
	return read, true
}

func (r *byteReader) skipWhitespace() {
	for r.pos < len(r.data) && isPDFWhitespace(r.data[r.pos]) {
		r.pos++
	}
}

// The outcome of one search: it covered everything from `from` to `found`, or to the end of
// the document when nothing was found.
type scanOutcome struct {
	from  int
	found int
	hit   bool
}

// scanMemo remembers the outcome of the last search for a keyword.
//
// A search covers everything from its start to the end of its first hit, or to the end of the
// document when there is none. A later search that starts at or after that start, and before its
// hit, needs no scan; one that starts earlier only scans what lies before it. Without this, a
// document whose streams lack `endstream` would be scanned to its end once per stream. The memo
// belongs to one document.
type scanMemo struct {
	last *scanOutcome
	// The count of the bytes covered of the document, shared with the memos of its other buffers.
	count *int64
}

// cover counts the bytes a read or a search covered.
func (m *scanMemo) cover(bytes int) {
	if m.count != nil {
		*m.count += int64(bytes)
	}
}

// find returns the position of the first needle in data at or after start.
func (m *scanMemo) find(data []byte, start int, needle []byte) (int, bool) {
	if last := m.last; last != nil {
		switch {
		case last.hit && start >= last.from && start <= last.found:
			return last.found, true
		case !last.hit && start >= last.from:
			return -1, false
		case !last.hit:
			// Nothing was found from `from` on, so only what lies before it is left to scan.
			at, ok := findSubslice(data[start:last.from], needle)
			m.cover(searched(ok, at, len(needle), last.from-start))
			if ok {
				at += start
				m.last = &scanOutcome{from: start, found: at, hit: true}
			}
			return at, ok
		}
	}
	at, ok := findSubslice(data[start:], needle)
	m.cover(searched(ok, at, len(needle), len(data)-start))
	if ok {
		at += start
	}
	m.last = &scanOutcome{from: start, found: at, hit: ok}
	return at, ok
}

// searched is what a search went over: from its start to the end of its hit, at is the hit's
// position counted from the start, or to until when there is none.
func searched(found bool, at, needle, until int) int {
	if found {
		return min(at+needle, until)
	}
	return until
}

// lengthResolver gives the length a stream's dictionary declares, as PdfStream::getStream
// resolves it: ok is false when it names none, so that the stream is taken to end at `endstream`.
type lengthResolver func(dict *Dictionary) (length int, ok bool, err error)

// noLength is the resolver of a read that uses no stream: an indirect /Length is not resolved then.
func noLength(*Dictionary) (int, bool, error) { return 0, false, nil }

// directLength is the resolver of a read that uses a stream without resolving anything: only a
// direct integer /Length counts.
func directLength(dict *Dictionary) (int, bool, error) {
	if v, ok := dict.Lookup("Length"); ok {
		if n, isInt := v.(Integer); isInt && n.Value >= 0 {
			return int(n.Value), true, nil
		}
	}
	return 0, false, nil
}

// tokenizer extracts PDF syntax tokens from a byteReader, with pushback.
// PHP equivalent: setasign\Fpdi\PdfParser\Tokenizer.
type tokenizer struct {
	reader *byteReader
	stack  []string
	scans  *scanMemo
	// The parser the data belongs to, for limits and stream decoding; nil for a buffer of its own.
	parser *Parser
}

func newTokenizer(r *byteReader, scans *scanMemo) *tokenizer {
	if scans == nil {
		scans = &scanMemo{}
	}
	return &tokenizer{reader: r, scans: scans}
}

// tokenizerAt is a tokenizer over the document at pos.
func (p *Parser) tokenizerAt(pos int) *tokenizer {
	r := newByteReader(p.data)
	r.seek(pos)
	return &tokenizer{reader: r, scans: &p.scans, parser: p}
}

// newScanMemo is a memo for another buffer of the same document, an object stream: searches of
// its own, the same count of the bytes covered.
func (p *Parser) newScanMemo() *scanMemo {
	return &scanMemo{count: &p.covered}
}

func (t *tokenizer) pushStack(tok string) {
	t.stack = append(t.stack, tok)
}

func (t *tokenizer) nextToken() (string, bool) {
	if n := len(t.stack); n > 0 {
		tok := t.stack[n-1]
		t.stack = t.stack[:n-1]
		return tok, true
	}

	for {
		t.reader.skipWhitespace()
		b, ok := t.reader.readByte()
		if !ok {
			return "", false
		}
		switch b {
		case '/', '[', ']', '(', ')', '{', '}', '<', '>':
			return string(b), true
		case '%':
			// PHP skips a comment with a line read of at most 1024 bytes; what follows in a
			// longer comment is tokenized like any other data.
			t.reader.readLineMax(1024)
			continue
		}

		start := t.reader.pos - 1
		for t.reader.pos < len(t.reader.data) {
			c := t.reader.data[t.reader.pos]
			if isPDFWhitespace(c) || isPDFDelimiter(c) {
				break
			}
			t.reader.pos++
		}
		return string(t.reader.data[start:t.reader.pos]), true
	}
}

// takeKeyword reports whether word stands at the cursor as a token of nextToken would give it:
// after white space and comments, and ended by white space, a delimiter or the end of the data.
// The cursor moves past it when it does. What was skipped to find it is counted, so that a
// keyword need not be read as a token, which can be as long as the rest of the data.
func (t *tokenizer) takeKeyword(word string) bool {
	r := t.reader
	start := r.pos
	for r.pos < len(r.data) {
		b := r.data[r.pos]
		if isPDFWhitespace(b) {
			r.pos++
		} else if b == '%' {
			// A comment is skipped with a line read of at most 1024 bytes, as nextToken does.
			r.pos++
			r.readLineMax(1024)
		} else {
			break
		}
	}
	t.scans.cover(r.pos - start)
	rest := r.data[r.pos:]
	if !bytes.HasPrefix(rest, []byte(word)) {
		return false
	}
	if after := len(word); after < len(rest) && !isPDFWhitespace(rest[after]) && !isPDFDelimiter(rest[after]) {
		return false
	}
	r.pos += len(word)
	return true
}

// readValue reads the next PDF value.
//
// ok is false when the data ends inside the value: that is the `false` FPDI's parser returns then.
// level is the nesting level of the value and count the number of values read so far in the object.
// PHP equivalent: setasign\Fpdi\PdfParser\PdfParser::readValue().
func readValue(tok *tokenizer, limits Limits, resolve lengthResolver, level int, count *int) (Value, bool, error) {
	token, ok := tok.nextToken()
	if !ok {
		return nil, false, nil
	}
	return readValueWithToken(token, tok, limits, resolve, level, count)
}

func readValueWithToken(token string, tok *tokenizer, limits Limits, resolve lengthResolver, level int, count *int) (Value, bool, error) {
	// As in PHP, the count is checked before it is increased.
	seen := *count
	if seen < maxInt {
		*count = seen + 1
	}
	if seen > limits.MaxNestedObjectCount {
		return nil, false, fmt.Errorf("%w: maximum nested object count (%d) exceeded", ErrObjectCountExceeded, limits.MaxNestedObjectCount)
	}
	if level > limits.MaxNestedObjectDepth {
		return nil, false, fmt.Errorf("%w: maximum nested object depth (%d) exceeded", ErrNestingDepthExceeded, limits.MaxNestedObjectDepth)
	}

	switch token {
	case "(":
		return parseLiteralString(tok.reader), true, nil

	case "<":
		if next, ok := tok.reader.peekByte(); ok && next == '<' {
			tok.reader.pos++
			// Entries sit one level below the dictionary's own.
			return parseDictionary(tok, limits, resolve, level+1, count)
		}
		return parseHexString(tok.reader)

	case "/":
		return parseName(tok), true, nil

	case "[":
		// Items sit one level below the array's own.
		return parseArray(tok, limits, resolve, level+1, count)

	case "true":
		return Boolean{Value: true}, true, nil

	case "false":
		return Boolean{Value: false}, true, nil

	case "null":
		return Null{}, true, nil

	default:
		num, isNum := parsePDFNumber(token)
		if !isNum {
			return Token{Value: token}, true, nil
		}
		// `N G obj` or `N G R`: PHP casts both numbers to integers.
		if n, g, isObj, isHead := indirectHead(tok, token); isHead {
			if isObj {
				objNum, gen, err := objectHead(n, g, "object")
				if err != nil {
					return nil, false, err
				}
				// PHP reads an object's value with a counter of its own.
				innerCount := 0
				return readIndirectObject(objNum, gen, tok, limits, resolve, &innerCount)
			}
			objNum, gen, err := objectHead(n, g, "referenced object")
			if err != nil {
				return nil, false, err
			}
			return IndirectRef{ObjectNumber: objNum, Generation: gen}, true, nil
		}
		return num, true, nil
	}
}

// indirectHead reports, for a number that another number follows, both numbers and whether `obj`
// comes after them (isObj) or `R`. isHead is false when it is neither; the tokens read are then
// put back.
func indirectHead(tok *tokenizer, token string) (n, g int64, isObj, isHead bool) {
	var ok bool
	if n, ok = tokenAsIndex(token); !ok {
		return 0, 0, false, false
	}
	tok2, ok2 := tok.nextToken()
	if !ok2 {
		return 0, 0, false, false
	}
	if g, ok = tokenAsIndex(tok2); !ok {
		tok.pushStack(tok2)
		return 0, 0, false, false
	}
	tok3, ok3 := tok.nextToken()
	if !ok3 {
		tok.pushStack(tok2)
		return 0, 0, false, false
	}
	switch tok3 {
	case "obj":
		return n, g, true, true
	case "R":
		return n, g, false, true
	}
	tok.pushStack(tok3)
	tok.pushStack(tok2)
	return 0, 0, false, false
}

// tokenAsIndex reads a numeric token as a non-negative integer, truncated toward zero as PHP's
// (int) cast does.
func tokenAsIndex(token string) (int64, bool) {
	v, ok := parsePDFNumber(token)
	if !ok {
		return 0, false
	}
	n, ok := asI64(v)
	return n, ok && n >= 0
}

// objectHead is the object and generation number of an `N G obj` or `N G R` head, as PHP casts them.
func objectHead(n, g int64, what string) (int, int, error) {
	if n > math.MaxUint32 {
		return 0, 0, fmt.Errorf("%w: %s number out of range: %d", ErrInvalidPDF, what, n)
	}
	if g > math.MaxUint16 {
		return 0, 0, fmt.Errorf("%w: %s generation out of range: %d", ErrInvalidPDF, what, g)
	}
	return int(n), int(g), nil
}

// readIndirectObject reads the value after `N G obj` and wraps it in that object.
//
// PHP reads that value through a new readValue() call at nesting level 0, so one `N G obj` can
// sit inside another as often as a file likes. The heads met on the way are collected and wrapped
// around the value, innermost first, instead of nesting a call for each.
//
// PHP equivalent: setasign\Fpdi\PdfParser\Type\PdfIndirectObject::parse().
func readIndirectObject(objNum, gen int, tok *tokenizer, limits Limits, resolve lengthResolver, count *int) (*IndirectObject, bool, error) {
	type head struct{ obj, gen int }
	// The heads still waiting for their value, outermost first.
	var heads []head
	current := head{objNum, gen}
	var value Value
	for {
		token, ok := tok.nextToken()
		if !ok {
			return nil, false, nil
		}
		n, g, isObj, isHead := indirectHead(tok, token)
		switch {
		case isHead && isObj:
			num, generation, err := objectHead(n, g, "object")
			if err != nil {
				return nil, false, err
			}
			// PHP reads the value of each head with a counter of its own.
			*count = 1
			// One head is current and the others wait; a further one is one too many. At most
			// MaxNestedObjectDepth heads stand around one value; FPDI has no limit here.
			if int64(len(heads)+1) >= int64(limits.MaxNestedObjectDepth) {
				return nil, false, fmt.Errorf("%w: maximum nested object depth (%d) exceeded", ErrNestingDepthExceeded, limits.MaxNestedObjectDepth)
			}
			heads = append(heads, current)
			current = head{num, generation}
			continue
		case isHead:
			// A reference is a value of its own: its tokens go back for the call below.
			tok.pushStack("R")
			tok.pushStack(strconv.FormatInt(g, 10))
		}
		var err error
		value, ok, err = readValueWithToken(token, tok, limits, resolve, 0, count)
		if err != nil || !ok {
			return nil, false, err
		}
		break
	}

	for {
		next, okNext := tok.nextToken()
		if okNext && next == "stream" {
			dict, isDict := value.(*Dictionary)
			if !isDict {
				return nil, false, fmt.Errorf("%w: stream must be preceded by a dictionary", ErrInvalidType)
			}
			stream, err := parseStream(tok, dict, limits, resolve)
			if err != nil {
				return nil, false, err
			}
			value = stream
		} else if okNext {
			tok.pushStack(next)
		}
		value = &IndirectObject{ObjectNumber: current.obj, Generation: current.gen, Value: value}
		if len(heads) == 0 {
			return value.(*IndirectObject), true, nil
		}
		current = heads[len(heads)-1]
		heads = heads[:len(heads)-1]
	}
}

// parsePDFNumber parses a numeric token as PHP's is_numeric() does: an optional sign, digits with
// an optional fraction, and an optional exponent. A token without fraction or exponent that fits
// an integer is an [Integer]; every other numeric token is a [Real].
func parsePDFNumber(s string) (Value, bool) {
	i := 0
	if i < len(s) && (s[i] == '+' || s[i] == '-') {
		i++
	}
	digitsStart := i
	for i < len(s) && s[i] >= '0' && s[i] <= '9' {
		i++
	}
	integerDigits := i - digitsStart
	fractionDigits := 0
	if i < len(s) && s[i] == '.' {
		i++
		fractionStart := i
		for i < len(s) && s[i] >= '0' && s[i] <= '9' {
			i++
		}
		fractionDigits = i - fractionStart
	}
	if integerDigits == 0 && fractionDigits == 0 {
		return nil, false
	}
	exponent := false
	if i < len(s) && (s[i] == 'e' || s[i] == 'E') {
		j := i + 1
		if j < len(s) && (s[j] == '+' || s[j] == '-') {
			j++
		}
		exponentStart := j
		for j < len(s) && s[j] >= '0' && s[j] <= '9' {
			j++
		}
		if j == exponentStart {
			return nil, false
		}
		i = j
		exponent = true
	}
	if i != len(s) {
		return nil, false
	}
	if !exponent && fractionDigits == 0 {
		if v, err := strconv.ParseInt(s, 10, 64); err == nil {
			return Integer{Value: v}, true
		}
	}
	// PHP keeps an infinite value for an exponent too large to represent.
	if v, err := strconv.ParseFloat(s, 64); err == nil || errors.Is(err, strconv.ErrRange) {
		return Real{Value: v}, true
	}
	return nil, false
}

// parseLiteralString reads the content of a `(...)` string. One that never closes takes all that
// is left of the data, as in PHP.
//
// PHP equivalent: setasign\Fpdi\PdfParser\Type\PdfString::parse().
func parseLiteralString(r *byteReader) String {
	start := r.pos
	depth := 1
	for depth > 0 && r.pos < len(r.data) {
		switch r.data[r.pos] {
		case '(':
			depth++
			r.pos++
		case ')':
			depth--
			r.pos++
		case '\\':
			r.pos += 2
			if r.pos > len(r.data) {
				r.pos = len(r.data)
			}
		default:
			r.pos++
		}
	}
	// The closing bracket belongs to the string only when the string was closed.
	end := r.pos
	if depth == 0 {
		end--
	}
	return String{Value: string(r.data[start:end])}
}

// parseHexString reads a `<...>` string; ok is false when the data ends before the `>`.
//
// PHP equivalent: setasign\Fpdi\PdfParser\Type\PdfHexString::parse().
func parseHexString(r *byteReader) (Value, bool, error) {
	start := r.pos
	for r.pos < len(r.data) {
		if r.data[r.pos] == '>' {
			val := string(r.data[start:r.pos])
			r.pos++
			return HexString{Value: val}, true, nil
		}
		r.pos++
	}
	return nil, false, nil
}

// parseName reads the name after a `/` token.
//
// PHP equivalent: setasign\Fpdi\PdfParser\Type\PdfName::parse().
func parseName(tok *tokenizer) Name {
	b, ok := tok.reader.peekByte()
	if !ok || isPDFWhitespace(b) || isPDFDelimiter(b) {
		return Name{Value: ""}
	}
	// Read directly from the reader (not the token stack) because '/' was just read from it.
	start := tok.reader.pos
	for tok.reader.pos < len(tok.reader.data) {
		c := tok.reader.data[tok.reader.pos]
		if isPDFWhitespace(c) || isPDFDelimiter(c) {
			break
		}
		tok.reader.pos++
	}
	return Name{Value: string(tok.reader.data[start:tok.reader.pos])}
}

// parseArray reads `[ ... ]`; ok is false when the data ends before the `]`.
//
// PHP equivalent: setasign\Fpdi\PdfParser\Type\PdfArray::parse().
func parseArray(tok *tokenizer, limits Limits, resolve lengthResolver, level int, count *int) (Value, bool, error) {
	arr := &Array{}
	for {
		token, ok := tok.nextToken()
		if !ok {
			return nil, false, nil
		}
		if token == "]" {
			return arr, true, nil
		}
		val, okVal, err := readValueWithToken(token, tok, limits, resolve, level, count)
		if err != nil || !okVal {
			return nil, false, err
		}
		arr.Items = append(arr.Items, val)
	}
}

// parseDictionary reads `<< /Key value ... >>` and keeps the entries it has when one does not
// start with a name: FPDI then ignores everything up to the closing `>>`. ok is false when the
// data ends before the `>>`.
//
// level is the level of the entries, one below the dictionary's own.
// PHP equivalent: setasign\Fpdi\PdfParser\Type\PdfDictionary::parse().
func parseDictionary(tok *tokenizer, limits Limits, resolve lengthResolver, level int, count *int) (Value, bool, error) {
	dict := NewDictionary()
	for {
		token, ok := tok.nextToken()
		if !ok {
			return nil, false, nil
		}
		if token == ">" {
			if next, okNext := tok.reader.peekByte(); okNext && next == '>' {
				tok.reader.pos++
				return dict, true, nil
			}
		}
		// The key is read as a value, as in PHP, so that it counts toward the limits.
		key, okKey, err := readValueWithToken(token, tok, limits, resolve, level, count)
		if err != nil || !okKey {
			return nil, false, err
		}
		name, isName := key.(Name)
		if !isName {
			// Not a key: FPDI ignores everything up to the closing ">>" and keeps the entries it has.
			closed, err := skipToDictionaryEnd(tok)
			return dict, closed, err
		}
		val, okVal, err := readValue(tok, limits, resolve, level, count)
		if err != nil || !okVal {
			return nil, false, err
		}
		// A key without a value right before ">>" is dropped.
		if t, isTok := val.(Token); isTok && t.Value == ">" {
			if next, okNext := tok.reader.peekByte(); okNext && next == '>' {
				tok.reader.pos++
				return dict, true, nil
			}
		}
		if _, isNull := val.(Null); isNull {
			continue
		}
		// Keys are stored as FPDI stores them: unescaped, then escaped again.
		dict.Set(EscapeName(UnescapeName(name.Value)), val)
	}
}

// skipToDictionaryEnd skips tokens until the closing `>>` (two `>` tokens in a row). ok is false
// when the data ends first.
func skipToDictionaryEnd(tok *tokenizer) (bool, error) {
	last := ""
	for {
		token, ok := tok.nextToken()
		if !ok {
			return false, nil
		}
		if token == ">" && last == ">" {
			return true, nil
		}
		last = token
	}
}

// parseStream reads the bytes between `stream` and `endstream` (`PdfStream::parse` in PHP).
//
// The declared /Length is used only when `endstream` follows it. Without an `endstream` at all,
// PHP keeps the object and fails when the bytes are asked for.
func parseStream(tok *tokenizer, dict *Dictionary, limits Limits, resolve lengthResolver) (*Stream, error) {
	r := tok.reader
	data := r.data
	// Advance past the end of line that follows the `stream` keyword.
	foundEOL := false
	for r.pos < len(data) {
		b := data[r.pos]
		r.pos++
		if b == '\n' {
			foundEOL = true
			break
		}
		if b == '\r' {
			if r.pos < len(data) && data[r.pos] == '\n' {
				r.pos++
			}
			foundEOL = true
			break
		}
	}
	if !foundEOL {
		return nil, fmt.Errorf("%w: no newline found after 'stream' keyword", ErrInvalidType)
	}

	streamStart := r.pos
	length, hasLength, err := resolve(dict)
	if err != nil {
		return nil, err
	}
	if hasLength && length > 0 && int64(length) <= limits.MaxInputBytes && streamStart+length <= len(data) {
		// The declared length is used only when `endstream` follows it (PdfStream::getStream).
		// Nine bytes after the white space say whether it does; a token read there can be as
		// long as the rest of the document.
		check := &tokenizer{reader: newByteReader(data), scans: tok.scans, parser: tok.parser}
		check.reader.seek(streamStart + length)
		if check.takeKeyword("endstream") {
			r.seek(check.reader.pos)
			return &Stream{Dict: dict, raw: data[streamStart : streamStart+length], parser: tok.parser}, nil
		}
	}

	// Fallback: the stream ends at the next `endstream` (PdfStream::extractStream).
	end, found := tok.scans.find(data, streamStart, []byte("endstream"))
	if !found {
		r.seek(streamStart)
		return &Stream{Dict: dict, unextractable: true, parser: tok.parser}, nil
	}
	raw := data[streamStart:end]
	if bytes.HasSuffix(raw, []byte("\r\n")) {
		raw = raw[:len(raw)-2]
	} else if bytes.HasSuffix(raw, []byte("\n")) {
		raw = raw[:len(raw)-1]
	}
	// PHP's trim(): a stream of only these bytes is empty.
	if isBlankBytes(raw) {
		raw = nil
	}
	r.seek(end + len("endstream"))
	return &Stream{Dict: dict, raw: raw, parser: tok.parser}, nil
}

// isBlankBytes reports whether b contains only the bytes PHP's trim() removes.
func isBlankBytes(b []byte) bool {
	return len(strings.Trim(string(b), " \t\n\r\x00\x0b")) == 0
}

// findSubslice returns the position of the first occurrence of needle in haystack, or -1.
func findSubslice(haystack, needle []byte) (int, bool) {
	at := bytes.Index(haystack, needle)
	return at, at >= 0
}

// rfindSubslice returns the position of the last occurrence of needle in haystack, or -1.
func rfindSubslice(haystack, needle []byte) (int, bool) {
	at := bytes.LastIndex(haystack, needle)
	return at, at >= 0
}
