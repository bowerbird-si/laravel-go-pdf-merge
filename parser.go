package pdfmerge

import (
	"bytes"
	"fmt"
	"io"
	"os"
	"strconv"
	"strings"
)

// Parser parses a PDF byte stream, resolves cross-reference tables/streams and object streams,
// and loads indirect objects on demand within configured [Limits].
//
// PHP equivalent: setasign\Fpdi\PdfParser\PdfParser.
type Parser struct {
	data              []byte
	limits            Limits
	fileHeader        string
	fileHeaderOffset  int
	headerResolved    bool
	xref              *crossReference
	objects           map[int]*IndirectObject
	totalDecompressed int64
}

// ParseBytes creates a [Parser] from raw PDF bytes with optional [Option] configuration.
func ParseBytes(data []byte, opts ...Option) (*Parser, error) {
	cfg, err := applyOptions(opts)
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > cfg.limits.MaxInputBytes {
		return nil, fmt.Errorf("%w: input size %d exceeds limit %d", ErrInputSizeExceeded, len(data), cfg.limits.MaxInputBytes)
	}
	cp := make([]byte, len(data))
	copy(cp, data)
	return &Parser{
		data:    cp,
		limits:  cfg.limits,
		objects: make(map[int]*IndirectObject),
	}, nil
}

// ParseReader reads a PDF from r (bounded by [Limits.MaxInputBytes]) and returns a [Parser].
func ParseReader(r io.Reader, opts ...Option) (*Parser, error) {
	if r == nil {
		return nil, fmt.Errorf("%w: nil reader", ErrInvalidOption)
	}
	cfg, err := applyOptions(opts)
	if err != nil {
		return nil, err
	}
	limited := io.LimitReader(r, cfg.limits.MaxInputBytes+1)
	data, err := io.ReadAll(limited)
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > cfg.limits.MaxInputBytes {
		return nil, fmt.Errorf("%w: input size exceeds limit %d", ErrInputSizeExceeded, cfg.limits.MaxInputBytes)
	}
	return &Parser{
		data:    data,
		limits:  cfg.limits,
		objects: make(map[int]*IndirectObject),
	}, nil
}

// ParseFile reads a PDF file from disk (bounded by [Limits.MaxInputBytes]) and returns a [Parser].
// Applications must validate and confine untrusted file paths before calling ParseFile.
func ParseFile(path string, opts ...Option) (*Parser, error) {
	f, err := os.Open(path)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, fmt.Errorf("%w: %s", ErrFileNotFound, path)
		}
		return nil, err
	}
	defer func() { _ = f.Close() }()
	return ParseReader(f, opts...)
}

// Limits returns a copy of the active [Limits] enforced by p.
func (p *Parser) Limits() Limits {
	return p.limits
}

// resolveFileHeader locates the "%PDF-" header within the first 100 KB, matching FPDI.
func (p *Parser) resolveFileHeader() (int, error) {
	if p.headerResolved {
		return p.fileHeaderOffset, nil
	}
	const maxHeaderScan = 1000 * 100
	window := p.data
	if len(window) > maxHeaderScan {
		window = window[:maxHeaderScan]
	}
	idx := bytes.Index(window, []byte("%PDF-"))
	if idx < 0 {
		return 0, ErrFileHeaderNotFound
	}
	p.fileHeaderOffset = idx
	r := newByteReader(p.data)
	r.seek(idx)
	line, _ := r.readLine()
	p.fileHeader = strings.TrimSpace(line)
	p.headerResolved = true
	return p.fileHeaderOffset, nil
}

func (p *Parser) crossRef() (*crossReference, error) {
	if p.xref != nil {
		return p.xref, nil
	}
	off, err := p.resolveFileHeader()
	if err != nil {
		return nil, err
	}
	xref, err := parseCrossReference(p, off)
	if err != nil {
		return nil, err
	}
	p.xref = xref
	return p.xref, nil
}

// Trailer returns the document's primary trailer dictionary.
// PHP equivalent: setasign\Fpdi\PdfParser\CrossReference\CrossReference::getTrailer().
func (p *Parser) Trailer() (*Dictionary, error) {
	xref, err := p.crossRef()
	if err != nil {
		return nil, err
	}
	return xref.trailer, nil
}

// XrefSize returns the /Size integer from the primary trailer dictionary.
// PHP equivalent: setasign\Fpdi\PdfParser\CrossReference\CrossReference::getSize().
func (p *Parser) XrefSize() (int, error) {
	trailer, err := p.Trailer()
	if err != nil {
		return 0, err
	}
	val, err := p.Resolve(trailer.Get("Size"))
	if err != nil {
		return 0, err
	}
	n, ok := NumericInt(val)
	if !ok {
		return 0, fmt.Errorf("%w: trailer /Size is not numeric", ErrInvalidType)
	}
	return int(n), nil
}

// XrefSectionCount returns the number of cross-reference sections loaded across /Prev and /XRefStm chains.
// PHP equivalent: count(CrossReference::getReaders()).
func (p *Parser) XrefSectionCount() (int, error) {
	xref, err := p.crossRef()
	if err != nil {
		return 0, err
	}
	return xref.sectionsRead, nil
}

// Catalog returns the document's root /Catalog dictionary.
// PHP equivalent: setasign\Fpdi\PdfParser\PdfParser::getCatalog().
func (p *Parser) Catalog() (*Dictionary, error) {
	trailer, err := p.Trailer()
	if err != nil {
		return nil, err
	}
	rootVal, err := p.Resolve(trailer.Get("Root"))
	if err != nil {
		return nil, err
	}
	catalog, ok := rootVal.(*Dictionary)
	if !ok {
		return nil, fmt.Errorf("%w: /Root catalog is not a dictionary", ErrInvalidType)
	}
	return catalog, nil
}

// PDFVersion returns the major and minor PDF version (e.g. 1, 4 for PDF 1.4).
// If the catalog dictionary defines /Version, that version takes precedence over the header.
//
// PHP equivalent: setasign\Fpdi\PdfParser\PdfParser::getPdfVersion().
func (p *Parser) PDFVersion() (int, int, error) {
	if _, err := p.resolveFileHeader(); err != nil {
		return 0, 0, err
	}
	major, minor, ok := parsePDFVersionHeader(p.fileHeader)
	if !ok {
		return 0, 0, ErrVersionNotFound
	}

	catalog, err := p.Catalog()
	if err != nil {
		return 0, 0, err
	}
	if verVal, hasVer := catalog.Lookup("Version"); hasVer {
		resolved, rerr := p.Resolve(verVal)
		if rerr != nil {
			return 0, 0, rerr
		}
		if name, isName := resolved.(Name); isName {
			parts := strings.Split(name.Unescape(), ".")
			if len(parts) == 2 {
				maj, err1 := strconv.Atoi(parts[0])
				min, err2 := strconv.Atoi(parts[1])
				if err1 == nil && err2 == nil {
					major, minor = maj, min
				}
			}
		}
	}

	return major, minor, nil
}

func parsePDFVersionHeader(header string) (int, int, bool) {
	idx := strings.Index(header, "%PDF-")
	if idx < 0 {
		return 0, 0, false
	}
	rest := header[idx+len("%PDF-"):]
	if len(rest) < 3 || rest[1] != '.' {
		return 0, 0, false
	}
	if rest[0] < '0' || rest[0] > '9' || rest[2] < '0' || rest[2] > '9' {
		return 0, 0, false
	}
	return int(rest[0] - '0'), int(rest[2] - '0'), true
}

// IndirectObject loads an indirect object by object number.
// PHP equivalent: setasign\Fpdi\PdfParser\PdfParser::getIndirectObject().
func (p *Parser) IndirectObject(objNum int) (*IndirectObject, error) {
	if cached, ok := p.objects[objNum]; ok {
		return cached, nil
	}
	xref, err := p.crossRef()
	if err != nil {
		return nil, err
	}
	obj, err := xref.getIndirectObject(objNum, nil)
	if err != nil {
		return nil, err
	}
	if len(p.objects) < p.limits.MaxObjectCount {
		p.objects[objNum] = obj
	}
	return obj, nil
}

// Resolve dereferences indirect references and indirect objects until a direct value is reached.
// Cycles and chains deeper than [Limits.MaxIndirectRefDepth] return an error.
//
// PHP equivalent: setasign\Fpdi\PdfParser\Type\PdfType::resolve($value, $parser, false).
func (p *Parser) Resolve(v Value) (Value, error) {
	return p.resolveWithTracking(v, false, nil, 0)
}

// ResolveIndirect dereferences an [IndirectRef] to its [*IndirectObject] without unwrapping its value.
//
// PHP equivalent: setasign\Fpdi\PdfParser\Type\PdfType::resolve($value, $parser, true).
func (p *Parser) ResolveIndirect(v Value) (Value, error) {
	return p.resolveWithTracking(v, true, nil, 0)
}

func (p *Parser) resolveWithTracking(v Value, stopAtIndirect bool, visited map[int]bool, depth int) (Value, error) {
	for {
		if depth > p.limits.MaxIndirectRefDepth {
			return nil, fmt.Errorf("%w: indirect reference chain exceeded %d hops", ErrNestingDepthExceeded, p.limits.MaxIndirectRefDepth)
		}
		switch cur := v.(type) {
		case IndirectRef:
			if visited == nil {
				visited = make(map[int]bool)
			}
			if visited[cur.ObjectNumber] {
				return nil, fmt.Errorf("%w: object %d", ErrCyclicReference, cur.ObjectNumber)
			}
			visited[cur.ObjectNumber] = true
			obj, err := p.IndirectObject(cur.ObjectNumber)
			if err != nil {
				return nil, err
			}
			if stopAtIndirect {
				return obj, nil
			}
			v = obj.Value
			depth++

		case *IndirectObject:
			if stopAtIndirect {
				return cur, nil
			}
			if visited == nil {
				visited = make(map[int]bool)
			}
			if visited[cur.ObjectNumber] {
				return nil, fmt.Errorf("%w: object %d", ErrCyclicReference, cur.ObjectNumber)
			}
			visited[cur.ObjectNumber] = true
			v = cur.Value
			depth++

		default:
			if v == nil {
				return Null{}, nil
			}
			return v, nil
		}
	}
}

// Flatten recursively resolves all indirect references inside arrays and dictionaries into direct values.
// Streams cannot be flattened and return [ErrInvalidType]. Cycles return [ErrCyclicReference].
//
// PHP equivalent: setasign\Fpdi\PdfParser\Type\PdfType::flatten().
func (p *Parser) Flatten(v Value) (Value, error) {
	return p.flattenRec(v, make(map[int]bool), 0)
}

func (p *Parser) flattenRec(v Value, active map[int]bool, depth int) (Value, error) {
	if depth > p.limits.MaxIndirectRefDepth {
		return nil, fmt.Errorf("%w: flatten depth exceeded %d", ErrNestingDepthExceeded, p.limits.MaxIndirectRefDepth)
	}
	switch cur := v.(type) {
	case IndirectRef:
		if active[cur.ObjectNumber] {
			return nil, fmt.Errorf("%w: object %d", ErrCyclicReference, cur.ObjectNumber)
		}
		obj, err := p.IndirectObject(cur.ObjectNumber)
		if err != nil {
			return nil, err
		}
		active[cur.ObjectNumber] = true
		res, err := p.flattenRec(obj.Value, active, depth+1)
		delete(active, cur.ObjectNumber)
		return res, err

	case *IndirectObject:
		if active[cur.ObjectNumber] {
			return nil, fmt.Errorf("%w: object %d", ErrCyclicReference, cur.ObjectNumber)
		}
		active[cur.ObjectNumber] = true
		res, err := p.flattenRec(cur.Value, active, depth+1)
		delete(active, cur.ObjectNumber)
		return res, err

	case *Array:
		out := &Array{Items: make([]Value, len(cur.Items))}
		for i, item := range cur.Items {
			flat, err := p.flattenRec(item, active, depth+1)
			if err != nil {
				return nil, err
			}
			out.Items[i] = flat
		}
		return out, nil

	case *Dictionary:
		out := &Dictionary{Entries: make([]DictEntry, len(cur.Entries))}
		for i, e := range cur.Entries {
			flat, err := p.flattenRec(e.Value, active, depth+1)
			if err != nil {
				return nil, err
			}
			out.Entries[i] = DictEntry{Key: e.Key, Value: flat}
		}
		return out, nil

	case *Stream:
		return nil, fmt.Errorf("%w: stream cannot be flattened to a direct object", ErrInvalidType)

	default:
		if v == nil {
			return Null{}, nil
		}
		return v, nil
	}
}

func (p *Parser) extractStreamBytes(s *Stream) ([]byte, error) {
	if s.offset < 0 || s.offset > len(p.data) {
		return nil, fmt.Errorf("%w: stream offset out of bounds", ErrInvalidPDF)
	}

	var length int64 = -1
	if lenVal, hasLen := s.Dict.Lookup("Length"); hasLen {
		resolved, err := p.Resolve(lenVal)
		if err == nil {
			if n, ok := NumericInt(resolved); ok && n >= 0 {
				length = n
			}
		}
	}

	if length > 0 && int64(s.offset)+length <= int64(len(p.data)) {
		end := s.offset + int(length)
		// Verify "endstream" follows (after optional whitespace), matching FPDI's PdfStream::getStream().
		r := newByteReader(p.data)
		r.seek(end)
		tok := newTokenizer(r)
		if next, ok := tok.nextToken(); ok && next == "endstream" {
			cp := make([]byte, int(length))
			copy(cp, p.data[s.offset:end])
			return cp, nil
		}
	}

	// Fallback: scan forward for "endstream".
	rest := p.data[s.offset:]
	idx := bytes.Index(rest, []byte("endstream"))
	if idx < 0 {
		return nil, fmt.Errorf("%w: cannot locate endstream", ErrInvalidPDF)
	}
	raw := rest[:idx]
	// Strip a single trailing LF or CRLF before "endstream" per PDF spec / FPDI.
	if len(raw) > 0 && raw[len(raw)-1] == '\n' {
		raw = raw[:len(raw)-1]
		if len(raw) > 0 && raw[len(raw)-1] == '\r' {
			raw = raw[:len(raw)-1]
		}
	}
	if isBlankBytes(raw) {
		return []byte{}, nil
	}
	cp := make([]byte, len(raw))
	copy(cp, raw)
	return cp, nil
}
