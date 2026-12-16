package pdfmerge

import (
	"fmt"
	"strconv"
	"strings"
)

// byteReader provides bounded random-access scanning over an immutable PDF byte slice.
type byteReader struct {
	data []byte
	pos  int
}

func newByteReader(data []byte) *byteReader {
	return &byteReader{data: data}
}

func (r *byteReader) offset() int {
	return r.pos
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

func (r *byteReader) readLine() (string, bool) {
	if r.pos >= len(r.data) {
		return "", false
	}
	start := r.pos
	for r.pos < len(r.data) {
		b := r.data[r.pos]
		if b == '\r' || b == '\n' {
			line := string(r.data[start:r.pos])
			r.pos++
			if b == '\r' && r.pos < len(r.data) && r.data[r.pos] == '\n' {
				r.pos++
			}
			return line, true
		}
		r.pos++
	}
	return string(r.data[start:r.pos]), true
}

func (r *byteReader) skipWhitespace() {
	for r.pos < len(r.data) && isPDFWhitespace(r.data[r.pos]) {
		r.pos++
	}
}

func (r *byteReader) skipComment() {
	for r.pos < len(r.data) {
		b := r.data[r.pos]
		r.pos++
		if b == '\r' {
			if r.pos < len(r.data) && r.data[r.pos] == '\n' {
				r.pos++
			}
			return
		}
		if b == '\n' {
			return
		}
	}
}

// tokenizer extracts PDF syntax tokens from a byteReader with pushback support.
// PHP equivalent: setasign\Fpdi\PdfParser\Tokenizer.
type tokenizer struct {
	reader *byteReader
	stack  []string
}

func newTokenizer(r *byteReader) *tokenizer {
	return &tokenizer{reader: r}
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
			t.reader.skipComment()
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

// readValueFrom parses one PDF Value using the given tokenizer, limits, and optional owner parser (for lazy streams).
func readValueFrom(tok *tokenizer, limits Limits, owner *Parser, depth int, count *int) (Value, bool, error) {
	token, ok := tok.nextToken()
	if !ok {
		return nil, false, nil
	}
	return readValueWithToken(token, tok, limits, owner, depth, count)
}

func readValueWithToken(token string, tok *tokenizer, limits Limits, owner *Parser, depth int, count *int) (Value, bool, error) {
	*count++
	if *count > limits.MaxNestedObjectCount {
		return nil, false, fmt.Errorf("%w: exceeded %d nested objects", ErrObjectCountExceeded, limits.MaxNestedObjectCount)
	}
	if depth > limits.MaxNestedObjectDepth {
		return nil, false, fmt.Errorf("%w: exceeded depth %d", ErrNestingDepthExceeded, limits.MaxNestedObjectDepth)
	}

	switch token {
	case "(":
		return parseLiteralString(tok.reader), true, nil

	case "<":
		if next, ok := tok.reader.peekByte(); ok && next == '<' {
			tok.reader.pos++
			dict, err := parseDictionary(tok, limits, owner, depth+1, count)
			if err != nil {
				return nil, false, err
			}
			return dict, true, nil
		}
		hs, err := parseHexString(tok.reader)
		if err != nil {
			return nil, false, err
		}
		return hs, true, nil

	case "/":
		return parseName(tok), true, nil

	case "[":
		arr, err := parseArray(tok, limits, owner, depth+1, count)
		if err != nil {
			return nil, false, err
		}
		return arr, true, nil

	case "true":
		return Boolean{Value: true}, true, nil

	case "false":
		return Boolean{Value: false}, true, nil

	case "null":
		return Null{}, true, nil

	default:
		if intVal, isInt, isNum, floatVal := parsePDFNumber(token); isNum {
			// Check for indirect object ("N G obj") or indirect reference ("N G R").
			if isInt && intVal >= 0 && intVal <= int64(^uint(0)>>1) {
				if tok2, ok2 := tok.nextToken(); ok2 {
					if genVal, isGenInt, _, _ := parsePDFNumber(tok2); isGenInt && genVal >= 0 && genVal <= 65535 {
						if tok3, ok3 := tok.nextToken(); ok3 {
							if tok3 == "obj" {
								obj, err := parseIndirectObject(int(intVal), int(genVal), tok, limits, owner)
								if err != nil {
									return nil, false, err
								}
								return obj, true, nil
							}
							if tok3 == "R" {
								return IndirectRef{
									ObjectNumber: int(intVal),
									Generation:   int(genVal),
								}, true, nil
							}
							tok.pushStack(tok3)
						}
					}
					tok.pushStack(tok2)
				}
			}
			if isInt {
				return Integer{Value: intVal}, true, nil
			}
			return Real{Value: floatVal}, true, nil
		}

		return Token{Value: token}, true, nil
	}
}

func parsePDFNumber(s string) (intVal int64, isInt bool, isNum bool, floatVal float64) {
	if len(s) == 0 {
		return 0, false, false, 0
	}
	i := 0
	if s[0] == '+' || s[0] == '-' {
		i++
		if i == len(s) {
			return 0, false, false, 0
		}
	}
	hasDigit := false
	hasDot := false
	for ; i < len(s); i++ {
		c := s[i]
		if c >= '0' && c <= '9' {
			hasDigit = true
		} else if c == '.' && !hasDot {
			hasDot = true
		} else {
			return 0, false, false, 0
		}
	}
	if !hasDigit {
		return 0, false, false, 0
	}
	if !hasDot {
		if iv, err := strconv.ParseInt(s, 10, 64); err == nil {
			return iv, true, true, float64(iv)
		}
	}
	fv, err := strconv.ParseFloat(s, 64)
	if err != nil {
		return 0, false, false, 0
	}
	return 0, false, true, fv
}

func parseLiteralString(r *byteReader) String {
	start := r.pos
	openParens := 1
	for r.pos < len(r.data) && openParens > 0 {
		b := r.data[r.pos]
		r.pos++
		switch b {
		case '(':
			openParens++
		case ')':
			openParens--
		case '\\':
			if r.pos < len(r.data) {
				r.pos++
			}
		}
	}
	end := r.pos
	if openParens == 0 && end > start {
		end-- // exclude closing ')'
	}
	return String{Value: string(r.data[start:end])}
}

func parseHexString(r *byteReader) (HexString, error) {
	start := r.pos
	for r.pos < len(r.data) {
		if r.data[r.pos] == '>' {
			val := string(r.data[start:r.pos])
			r.pos++
			return HexString{Value: val}, nil
		}
		r.pos++
	}
	return HexString{}, fmt.Errorf("%w: unterminated hex string", ErrInvalidPDF)
}

func parseName(tok *tokenizer) Name {
	b, ok := tok.reader.peekByte()
	if !ok || isPDFWhitespace(b) || isPDFDelimiter(b) {
		return Name{Value: ""}
	}
	// Read directly from reader (not token stack) because '/' was just read from stream.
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

func parseArray(tok *tokenizer, limits Limits, owner *Parser, depth int, count *int) (*Array, error) {
	if depth > limits.MaxNestedObjectDepth {
		return nil, fmt.Errorf("%w: array depth exceeded %d", ErrNestingDepthExceeded, limits.MaxNestedObjectDepth)
	}
	arr := &Array{}
	for {
		token, ok := tok.nextToken()
		if !ok {
			return nil, fmt.Errorf("%w: unterminated array", ErrInvalidPDF)
		}
		if token == "]" {
			return arr, nil
		}
		val, okVal, err := readValueWithToken(token, tok, limits, owner, depth, count)
		if err != nil {
			return nil, err
		}
		if !okVal {
			return nil, fmt.Errorf("%w: unexpected EOF in array", ErrInvalidPDF)
		}
		arr.Items = append(arr.Items, val)
	}
}

func parseDictionary(tok *tokenizer, limits Limits, owner *Parser, depth int, count *int) (*Dictionary, error) {
	if depth > limits.MaxNestedObjectDepth {
		return nil, fmt.Errorf("%w: dictionary depth exceeded %d", ErrNestingDepthExceeded, limits.MaxNestedObjectDepth)
	}
	dict := NewDictionary()
	for {
		token, ok := tok.nextToken()
		if !ok {
			return nil, fmt.Errorf("%w: unterminated dictionary", ErrInvalidPDF)
		}
		if token == ">" {
			if next, okNext := tok.reader.peekByte(); okNext && next == '>' {
				tok.reader.pos++
				return dict, nil
			}
			return nil, fmt.Errorf("%w: expected '>>' to close dictionary", ErrInvalidPDF)
		}
		if token != "/" {
			// Skip unexpected stray token inside malformed dictionary, matching FPDI's tolerance.
			if token == "endobj" || token == "stream" {
				tok.pushStack(token)
				return dict, nil
			}
			continue
		}
		key := parseName(tok)
		val, okVal, err := readValueFrom(tok, limits, owner, depth, count)
		if err != nil {
			return nil, err
		}
		if !okVal {
			return nil, fmt.Errorf("%w: missing dictionary value for /%s", ErrInvalidPDF, key.Value)
		}
		// Guard against malformed dictionary missing value before '>>'.
		if t, isTok := val.(Token); isTok && t.Value == ">" {
			if next, okNext := tok.reader.peekByte(); okNext && next == '>' {
				tok.reader.pos++
				return dict, nil
			}
		}
		dict.Set(key.Value, val)
	}
}

func parseIndirectObject(objNum, gen int, tok *tokenizer, limits Limits, owner *Parser) (*IndirectObject, error) {
	count := 0
	val, ok, err := readValueFrom(tok, limits, owner, 0, &count)
	if err != nil {
		return nil, err
	}
	if !ok {
		return nil, fmt.Errorf("%w: empty indirect object %d %d", ErrInvalidPDF, objNum, gen)
	}

	nextTok, okNext := tok.nextToken()
	if okNext && nextTok == "stream" {
		dict, isDict := val.(*Dictionary)
		if !isDict {
			return nil, fmt.Errorf("%w: stream keyword must follow dictionary", ErrInvalidType)
		}
		streamOffset, err := consumeStreamEOL(tok.reader)
		if err != nil {
			return nil, err
		}
		val = &Stream{
			Dict:   dict,
			offset: streamOffset,
			parser: owner,
		}
	} else if okNext && nextTok != "endobj" {
		tok.pushStack(nextTok)
	}

	return &IndirectObject{
		ObjectNumber: objNum,
		Generation:   gen,
		Value:        val,
	}, nil
}

func consumeStreamEOL(r *byteReader) (int, error) {
	// Find the first CR or LF after the "stream" keyword (tolerating trailing spaces per PDF spec).
	for r.pos < len(r.data) {
		b := r.data[r.pos]
		r.pos++
		if b == '\n' {
			return r.pos, nil
		}
		if b == '\r' {
			if r.pos < len(r.data) && r.data[r.pos] == '\n' {
				r.pos++
			}
			return r.pos, nil
		}
		if b != ' ' && b != '\t' {
			// Unexpected non-whitespace before EOL; keep scanning up to EOL like FPDI does.
			continue
		}
	}
	return 0, fmt.Errorf("%w: no newline after stream keyword", ErrInvalidPDF)
}

// isBlankBytes reports whether b contains only PDF whitespace.
func isBlankBytes(b []byte) bool {
	return len(strings.TrimSpace(string(b))) == 0
}
