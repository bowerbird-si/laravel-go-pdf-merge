package pdfmerge

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"strconv"
	"strings"
)

const (
	// The header is searched for in this many bytes from the start of the document.
	headerScanBytes = 100100
	maxFlattenDepth = 512
)

const maxInt = int(^uint(0) >> 1)

// Decoded contents of a PDF 1.5+ /Type /ObjStm compressed object stream.
type decodedObjectStream struct {
	first int
	data  []byte
	// The (object number, relative offset from first) entries, in order.
	index []objectStreamIndexEntry
}

type objectStreamIndexEntry struct {
	objectNumber int
	offset       int
}

// Parser parses a PDF byte stream, resolves cross-reference tables/streams and object streams,
// and loads indirect objects on demand within configured [Limits].
//
// PHP equivalent: setasign\Fpdi\PdfParser\PdfParser.
type Parser struct {
	data             []byte
	limits           Limits
	fileHeader       string
	fileHeaderOffset int
	headerResolved   bool
	xrefCache        *crossReference
	// Every object read once, by number.
	objects map[int]*IndirectObject
	// Every object stream decoded once, by number.
	objStreams map[int]*decodedObjectStream
	// The indirect objects parsed so far.
	objectsParsed int
	// Bytes produced by decoding streams so far.
	decodedBytes  int64
	repeatedBytes int64
	pageCache     map[*Stream][]byte
	cachedBytes   int
	// The memo of the searches of this document for `endstream`.
	scans scanMemo
	// Bytes that reads and searches covered so far.
	covered int64
	// Steps taken beyond the first in a reference chain and beyond the free nodes of a page tree walk.
	chainSteps int64
	// Values flattened for the links of the document and numbers of their quad points.
	linkValues int64
	// Bytes of URIs and strings that the links hold for the output.
	linkBytes int64
	// A limit passed while a read passed errors over; the next answer that can be an error carries it.
	limitPassed error
}

// ReadCost is what reading a document took so far ([Parser.ReadCost]).
type ReadCost struct {
	// BytesCovered is the number of bytes that reads and searches covered. An honest document
	// reads each of its bytes once or twice.
	BytesCovered int64
	// BytesDecoded is the number of bytes that decoding streams produced.
	BytesDecoded int64
	// ChainSteps is the number of steps taken beyond the first in chains of references, and
	// beyond the free nodes of walks up /Parent or down /Pages.
	ChainSteps int64
	// LinkValues is the number of values that the links of the document hold.
	LinkValues int64
}

// newParser is the parser of one document.
func newParser(data []byte, limits Limits) *Parser {
	p := &Parser{
		data:       data,
		limits:     limits,
		objects:    make(map[int]*IndirectObject),
		objStreams: make(map[int]*decodedObjectStream),
	}
	p.scans.count = &p.covered
	return p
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
	return newParser(cp, cfg.limits), nil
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
	return newParser(data, cfg.limits), nil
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

// ReadCost returns what reading the document took so far, each count against the limit that
// stops it.
func (p *Parser) ReadCost() ReadCost {
	return ReadCost{
		BytesCovered: p.covered,
		BytesDecoded: p.decodedBytes,
		ChainSteps:   p.chainSteps,
		LinkValues:   p.linkValues,
	}
}

// cover counts the bytes a read or a search covered.
func (p *Parser) cover(bytes int) {
	p.covered += int64(bytes)
}

// chargeCovered counts bytes that a read went over without the tokenizer moving, a filter's
// input or the values a loop looked at, and refuses the document once the count passes its limit.
func (p *Parser) chargeCovered(bytes int) error {
	p.cover(bytes)
	return p.checkReadCost()
}

// checkReadCost refuses the document once reading it covered more bytes than
// checkBytesCovered allows.
func (p *Parser) checkReadCost() error {
	return checkBytesCovered(p.covered, len(p.data), p.decodedBytes)
}

// Repeated compressed input has an independent document budget.
func (p *Parser) chargeRepeated(n int) error {
	limit := p.limits.MaxRepeatedCompressedBytes
	if limit <= 0 {
		limit = DefaultLimits().MaxRepeatedCompressedBytes
	}
	if int64(n) > limit-p.repeatedBytes {
		return fmt.Errorf("%w: repeated compressed bytes exceed %d", ErrObjectCountExceeded, limit)
	}
	p.repeatedBytes += int64(n)
	return nil
}

// chargeChainStep counts a step of a chain: a reference followed onto another, or a node of a
// page tree walk beyond its free ones.
func (p *Parser) chargeChainStep() error {
	p.chainSteps++
	if p.chainSteps > MaxChainSteps {
		return fmt.Errorf("%w: following references and walking the page tree took more than %d steps", ErrObjectCountExceeded, MaxChainSteps)
	}
	return nil
}

// chargeLinkValue counts a value a link holds: one of its flattened dictionary, or a number of
// its quad points.
func (p *Parser) chargeLinkValue() error {
	p.linkValues++
	if p.linkValues > MaxLinkValues {
		return fmt.Errorf("%w: the links of this document hold more than %d values", ErrObjectCountExceeded, MaxLinkValues)
	}
	return nil
}

// chargeLinkBytes counts bytes that a link holds for the output, its URI and its strings,
// against Limits.MaxOutputBytes as the bytes of the output are counted.
func (p *Parser) chargeLinkBytes(bytes int) error {
	p.linkBytes += int64(bytes)
	if p.linkBytes > p.limits.MaxOutputBytes {
		return fmt.Errorf("%w: links hold more than %d bytes for the output", ErrOutputSizeExceeded, p.limits.MaxOutputBytes)
	}
	return nil
}

// passOver keeps a limit that was passed where an error only leaves a link out.
func (p *Parser) passOver(err error) {
	if err != nil && p.limitPassed == nil && isLimitError(err) {
		p.limitPassed = err
	}
}

// takePassedLimit is the limit that was passed while errors were passed over, or nil.
func (p *Parser) takePassedLimit() error {
	err := p.limitPassed
	p.limitPassed = nil
	return err
}

// checkBytesCovered refuses the document once reading it covered more bytes than an honest one
// needs, each of its bytes once or twice. A document may cover four times its size and what it
// decoded, and 1 MiB more. FPDI has no such limit.
func checkBytesCovered(covered int64, inputBytes int, decodedBytes int64) error {
	total := saturatingAdd(inputBytes, int(min(decodedBytes, int64(maxInt))))
	limit := int64(total)*4 + 1<<20
	if covered > limit {
		return fmt.Errorf("%w: reading this document covered more than %d bytes", ErrObjectCountExceeded, limit)
	}
	return nil
}

// resolveFileHeader locates the "%PDF-" header and returns its offset and its line
// (PdfParser::resolveFileHeader in PHP).
func (p *Parser) resolveFileHeader() (int, string, error) {
	if p.headerResolved {
		return p.fileHeaderOffset, p.fileHeader, nil
	}

	offset, found := findSubslice(p.data[:min(len(p.data), headerScanBytes)], []byte("%PDF-"))
	if !found {
		return 0, "", fmt.Errorf("%w: unable to find PDF file header", ErrInvalidPDF)
	}

	tok := p.tokenizerAt(offset)
	// PHP reads at most 1024 bytes of the header line.
	line, ok := tok.reader.readLineMax(1024)
	if !ok {
		line = nil
	}
	p.fileHeader = strings.TrimSpace(string(line))
	p.fileHeaderOffset = offset
	p.headerResolved = true
	return offset, p.fileHeader, nil
}

// xref is the cross-reference of the document, parsed once.
func (p *Parser) xrefTable() (*crossReference, error) {
	if p.xrefCache != nil {
		return p.xrefCache, nil
	}
	headerOffset, _, err := p.resolveFileHeader()
	if err != nil {
		return nil, err
	}
	xref, err := parseCrossReference(p, headerOffset)
	if err != nil {
		return nil, err
	}
	p.xrefCache = xref
	return xref, nil
}

// Trailer returns the document's primary trailer dictionary.
// PHP equivalent: setasign\Fpdi\PdfParser\CrossReference\CrossReference::getTrailer().
func (p *Parser) Trailer() (*Dictionary, error) {
	xref, err := p.xrefTable()
	if err != nil {
		return nil, err
	}
	return xref.trailer, nil
}

// XrefSize returns the /Size entry of the primary trailer dictionary
// (CrossReference::getSize in PHP).
func (p *Parser) XrefSize() (int, error) {
	trailer, err := p.Trailer()
	if err != nil {
		return 0, err
	}
	sizeValue, has := trailer.Lookup("Size")
	if !has {
		return 0, xrefMsg("missing /Size in trailer")
	}
	size, err := asI64Err(sizeValue)
	if err != nil {
		return 0, err
	}
	if size < 0 {
		return 0, xrefMsg("invalid /Size value: %d", size)
	}
	return int(size), nil
}

// XrefSectionCount returns the number of cross-reference sections loaded
// (count(CrossReference::getReaders()) in PHP).
func (p *Parser) XrefSectionCount() (int, error) {
	xref, err := p.xrefTable()
	if err != nil {
		return 0, err
	}
	return xref.sectionsRead, nil
}

// Catalog returns the document's root /Catalog dictionary.
// PHP equivalent: setasign\Fpdi\PdfParser\PdfParser::getCatalog().
func (p *Parser) Catalog() (*Dictionary, error) {
	xref, err := p.xrefTable()
	if err != nil {
		return nil, err
	}
	// Without /Root there is only null to resolve, which is no dictionary either.
	rootValue := Value(Null{})
	if v, has := xref.trailer.Lookup("Root"); has {
		rootValue = v
	}
	resolved, err := p.resolveNode(rootValue)
	if err != nil {
		return nil, err
	}
	catalog, ok := resolved.(*Dictionary)
	if !ok {
		return nil, typeError("dictionary value expected")
	}
	return catalog, nil
}

// PDFVersion returns the major and minor PDF version (e.g. 1, 4 for PDF 1.4), honoring a /Version
// entry of the catalog.
//
// PHP equivalent: setasign\Fpdi\PdfParser\PdfParser::getPdfVersion().
func (p *Parser) PDFVersion() (int, int, error) {
	_, header, err := p.resolveFileHeader()
	if err != nil {
		return 0, 0, err
	}
	major, minor, ok := headerVersion(header)
	if !ok {
		return 0, 0, fmt.Errorf("%w: unable to extract PDF version from file header", ErrInvalidPDF)
	}

	// PHP turns whatever /Version holds into text and splits it on ".".
	catalog, err := p.Catalog()
	if err != nil {
		return 0, 0, err
	}
	if versionValue, has := catalog.Lookup("Version"); has {
		resolved, err := p.resolveNode(versionValue)
		if err != nil {
			return 0, 0, err
		}
		var version string
		switch v := resolved.(type) {
		case Name:
			version = UnescapeName(v.Value)
		case String:
			version = v.Value
		case Integer:
			version = strconv.FormatInt(v.Value, 10)
		case Real:
			version = strconv.FormatFloat(v.Value, 'f', -1, 64)
		case Boolean:
			version = "0"
			if v.Value {
				version = "1"
			}
		}
		parts := strings.Split(version, ".")
		if len(parts) == 2 {
			major = int(min(max(phpIntPrefix(parts[0]), 0), 255))
			minor = int(min(max(phpIntPrefix(parts[1]), 0), 255))
		}
	}
	return major, minor, nil
}

// IndirectObject loads an indirect object by object number.
// PHP equivalent: setasign\Fpdi\PdfParser\PdfParser::getIndirectObject().
func (p *Parser) IndirectObject(objNum int) (*IndirectObject, error) {
	return p.objectRC(objNum)
}

// objectRC reads an indirect object, from the cache when it was read before.
func (p *Parser) objectRC(objNum int) (*IndirectObject, error) {
	if cached, ok := p.objects[objNum]; ok {
		return cached, nil
	}
	return p.loadGuarded(objNum, nil, false)
}

// loadGuarded reads an object, once per object number while it is being read.
//
// active holds the objects whose reading needs this one. With forLength the object is read only
// to resolve the /Length of a stream: its own length is not resolved, so that streams whose
// /Length points at other streams cannot nest these reads. PHP reads the bytes of a stream only
// when they are used and never nests either.
func (p *Parser) loadGuarded(objNum int, active map[int]bool, forLength bool) (*IndirectObject, error) {
	if cached, ok := p.objects[objNum]; ok {
		return cached, nil
	}
	if active == nil {
		active = make(map[int]bool)
	}
	if active[objNum] {
		return nil, fmt.Errorf("%w: indirect object recursion detected (%d)", ErrCyclicReference, objNum)
	}
	active[objNum] = true

	object, err := p.loadIndirectObjectInner(objNum, active, forLength)
	delete(active, objNum)
	if err != nil {
		return nil, err
	}
	// An object counts with every byte its reading covered.
	if err := p.checkReadCost(); err != nil {
		return nil, err
	}
	p.objectsParsed++
	if p.objectsParsed > p.limits.MaxObjectCount {
		return nil, fmt.Errorf("%w: parsed indirect object count exceeds maximum (%d)", ErrObjectCountExceeded, p.limits.MaxObjectCount)
	}
	p.objects[objNum] = object
	return object, nil
}

func (p *Parser) loadIndirectObjectInner(objNum int, active map[int]bool, forLength bool) (*IndirectObject, error) {
	xref, err := p.xrefTable()
	if err != nil {
		return nil, err
	}
	entry, has := xref.entries[objNum]
	if !has {
		return nil, fmt.Errorf("%w: object (id:%d) not found", ErrObjectNotFound, objNum)
	}
	if entry.compressed {
		return p.readFromObjectStream(objNum, entry.objectStream, entry.index, active)
	}

	notFound := func(reason string) error {
		return fmt.Errorf("%w: object (id:%d) not found at location (%s)", ErrObjectNotFound, objNum, reason)
	}
	headerOffset := xref.effectiveHeaderOffset
	offset := entry.offset
	absOffset := saturatingAdd(offset, headerOffset)
	if absOffset >= len(p.data) {
		return nil, notFound(strconv.Itoa(offset))
	}
	tok := p.tokenizerAt(absOffset)
	resolve := noLength
	if !forLength {
		resolve = func(dict *Dictionary) (int, bool, error) {
			return p.resolveStreamLength(dict, active)
		}
	}
	count := 0
	// FPDI turns a type error here, the data ending inside the object included, into "not found
	// at location" (CrossReference::getIndirectObject).
	value, ok, err := readValue(tok, p.limits, resolve, 0, &count)
	// An object counts with every byte its reading covered, also when it failed. A failed read
	// is not kept, so a document can name the object again and again.
	p.cover(tok.reader.pos - absOffset)
	if err := p.checkReadCost(); err != nil {
		return nil, err
	}
	if err != nil {
		if isTypeError(err) || isParserError(err) {
			return nil, notFound(strconv.Itoa(offset))
		}
		return nil, err
	}
	if !ok {
		return nil, notFound(strconv.Itoa(offset))
	}

	object, isObject := value.(*IndirectObject)
	if !isObject {
		return nil, notFound(strconv.Itoa(offset))
	}
	if object.ObjectNumber != objNum {
		return nil, xrefMsg("wrong object found, got %d while %d was expected", object.ObjectNumber, objNum)
	}
	return object, nil
}

// resolveStreamLength is the length a stream's dictionary declares, as PdfStream::getStream
// resolves it: ok is false when it names none, so that the stream is taken to end at `endstream`.
func (p *Parser) resolveStreamLength(dict *Dictionary, active map[int]bool) (int, bool, error) {
	lengthValue, has := dict.Lookup("Length")
	if !has {
		return 0, false, nil
	}
	numeric := func(value Value) (int, bool, error) {
		n, okNum := asI64(value)
		if !okNum || n < 0 {
			return 0, false, nil
		}
		return int(n), true, nil
	}
	if ref, isRef := lengthValue.(IndirectRef); isRef {
		// The reference leads to an object that is being read: a fresh read of it, as PHP does,
		// ends at the stream keyword, so the result is the stream, which is no length.
		if active[ref.ObjectNumber] {
			return 0, false, nil
		}
		object, err := p.loadGuarded(ref.ObjectNumber, active, true)
		if err != nil {
			return 0, false, err
		}
		resolved, err := p.follow(object.Value, make(map[int]bool))
		if err != nil {
			return 0, false, err
		}
		return numeric(resolved)
	}
	return numeric(lengthValue)
}

func (p *Parser) readFromObjectStream(expectedObjNum, objStmNum, index int, active map[int]bool) (*IndirectObject, error) {
	decoded, err := p.loadObjectStream(objStmNum, active)
	if err != nil {
		return nil, err
	}

	if index < 0 || index >= len(decoded.index) {
		return nil, xrefMsg("object %d index %d out of range in ObjStm %d", expectedObjNum, index, objStmNum)
	}
	found := decoded.index[index]
	if found.objectNumber != expectedObjNum {
		return nil, xrefMsg("wrong object %d at index %d in ObjStm %d, expected %d", found.objectNumber, index, objStmNum, expectedObjNum)
	}

	start := saturatingAdd(decoded.first, found.offset)
	if start > len(decoded.data) {
		return nil, xrefMsg("object %d offset out of range in ObjStm %d", expectedObjNum, objStmNum)
	}

	// The searches belong to this buffer; the count of the bytes covered is the document's.
	tok := newTokenizer(newByteReader(decoded.data), p.newScanMemo())
	tok.reader.seek(start)
	count := 0
	value, ok, err := readValue(tok, p.limits, noLength, 0, &count)
	// An object counts with every byte its reading covered, also when it failed.
	p.cover(tok.reader.pos - start)
	if err := p.checkReadCost(); err != nil {
		return nil, err
	}
	if err != nil {
		return nil, err
	}
	if !ok {
		return nil, xrefMsg("unexpected EOF reading object %d from ObjStm %d", expectedObjNum, objStmNum)
	}
	return &IndirectObject{ObjectNumber: expectedObjNum, Value: value}, nil
}

// loadObjectStream reads and decodes an object stream once; later objects are read from the
// shared copy.
func (p *Parser) loadObjectStream(objStmNum int, active map[int]bool) (*decodedObjectStream, error) {
	if cached, ok := p.objStreams[objStmNum]; ok {
		return cached, nil
	}

	// PDF 32000-1 7.5.7: an object stream shall not itself be stored in an object stream.
	xref, err := p.xrefTable()
	if err != nil {
		return nil, err
	}
	entry, has := xref.entries[objStmNum]
	if !has {
		return nil, xrefMsg("object (id:%d) not found", objStmNum)
	}
	if entry.compressed {
		return nil, xrefMsg("object stream %d is stored inside another object stream", objStmNum)
	}

	object, err := p.loadGuarded(objStmNum, active, false)
	if err != nil {
		return nil, err
	}
	stream, isStream := object.Value.(*Stream)
	if !isStream {
		return nil, xrefMsg("object %d referenced as ObjStm is not a stream", objStmNum)
	}

	isObjStm := false
	if v, has := stream.Dict.Lookup("Type"); has {
		name, isName := v.(Name)
		isObjStm = isName && name.Value == "ObjStm"
	}
	if !isObjStm {
		return nil, xrefMsg("object %d does not have /Type /ObjStm", objStmNum)
	}

	nValue, has := stream.Dict.Lookup("N")
	if !has {
		return nil, xrefMsg("missing /N in ObjStm")
	}
	n, err := asI64Err(nValue)
	if err != nil {
		return nil, err
	}
	if n < 0 || n > int64(p.limits.MaxObjectStreamObjects) {
		return nil, fmt.Errorf("%w: ObjStm /N (%d) exceeds the maximum number of objects in an object stream (%d)", ErrObjectCountExceeded, n, p.limits.MaxObjectStreamObjects)
	}

	firstValue, has := stream.Dict.Lookup("First")
	if !has {
		return nil, xrefMsg("missing /First in ObjStm")
	}
	first, err := asI64Err(firstValue)
	if err != nil {
		return nil, err
	}
	if first < 0 || first > int64(maxInt) {
		return nil, xrefMsg("invalid /First %d in ObjStm", first)
	}

	decodedBytes, err := p.decodeStream(stream)
	if err != nil {
		return nil, err
	}
	if int(first) > len(decodedBytes) {
		return nil, xrefMsg("ObjStm /First offset exceeds decoded stream length")
	}

	// The searches belong to this buffer; the count of the bytes covered is the document's.
	// The header ends at /First; the objects follow it.
	headerTok := newTokenizer(newByteReader(decodedBytes[:first]), p.newScanMemo())
	p.cover(int(first))
	index := make([]objectStreamIndexEntry, 0, min(n, 1024))
	count := 0
	for range n {
		numValue, ok, err := readValue(headerTok, p.limits, noLength, 0, &count)
		if err != nil {
			return nil, err
		}
		if !ok {
			return nil, xrefMsg("truncated ObjStm header (object number)")
		}
		offValue, ok, err := readValue(headerTok, p.limits, noLength, 0, &count)
		if err != nil {
			return nil, err
		}
		if !ok {
			return nil, xrefMsg("truncated ObjStm header (offset)")
		}
		objNum, err := asI64Err(numValue)
		if err != nil {
			return nil, err
		}
		relOff, err := asI64Err(offValue)
		if err != nil {
			return nil, err
		}
		objectNumber, okNumber := objectNumberInRange(objNum)
		if !okNumber {
			return nil, xrefMsg("invalid object number in ObjStm header")
		}
		if relOff < 0 || relOff > int64(maxInt) {
			return nil, xrefMsg("invalid offset in ObjStm header")
		}
		index = append(index, objectStreamIndexEntry{objectNumber: objectNumber, offset: int(relOff)})
	}

	decoded := &decodedObjectStream{first: int(first), data: decodedBytes, index: index}
	p.objStreams[objStmNum] = decoded
	return decoded, nil
}

// Resolve dereferences indirect references and indirect objects until a direct value is reached.
//
// PHP equivalent: setasign\Fpdi\PdfParser\Type\PdfType::resolve($value, $parser, false).
func (p *Parser) Resolve(v Value) (Value, error) {
	if v == nil {
		return Null{}, nil
	}
	return p.resolveNode(v)
}

// ResolveIndirect dereferences an [IndirectRef] to its [*IndirectObject] without unwrapping its value.
//
// PHP equivalent: setasign\Fpdi\PdfParser\Type\PdfType::resolve($value, $parser, true).
func (p *Parser) ResolveIndirect(v Value) (Value, error) {
	if v == nil {
		return Null{}, nil
	}
	if ref, isRef := v.(IndirectRef); isRef {
		return p.objectRC(ref.ObjectNumber)
	}
	return v, nil
}

// resolveNode is [Parser.Resolve] for a value that is not nil.
func (p *Parser) resolveNode(value Value) (Value, error) {
	return p.follow(value, make(map[int]bool))
}

// follow follows references one at a time, without nesting a call per reference, and takes the
// `N G obj` heads off the result.
//
// visited collects every object on the way, so that one call chain shares it with the next.
func (p *Parser) follow(value Value, visited map[int]bool) (Value, error) {
	_, result, err := p.followOwner(value, visited)
	return result, err
}

// followOwner is [Parser.follow] and also tells where the result lives: the object it loaded
// last, or nil when the value is part of the value the caller passed.
func (p *Parser) followOwner(value Value, visited map[int]bool) (*IndirectObject, Value, error) {
	// The object loaded at the previous step, if there was one.
	var owner *IndirectObject
	for {
		// The heads of a value met on the way are taken off first; each one's number is
		// remembered, as PHP remembers it, so that meeting it again is a cycle.
		for {
			object, isObject := value.(*IndirectObject)
			if !isObject {
				break
			}
			if err := noteVisited(visited, object.ObjectNumber); err != nil {
				return nil, nil, err
			}
			value = object.Value
		}
		ref, isRef := value.(IndirectRef)
		if !isRef {
			return owner, value, nil
		}
		if err := noteVisited(visited, ref.ObjectNumber); err != nil {
			return nil, nil, err
		}
		if owner != nil {
			// A reference followed onto another: a step of a chain.
			if err := p.chargeChainStep(); err != nil {
				return nil, nil, err
			}
		}
		object, err := p.objectRC(ref.ObjectNumber)
		if err != nil {
			return nil, nil, err
		}
		// The object's own number was just noted with the reference; only heads nested in its
		// value are noted from here on.
		owner, value = object, object.Value
	}
}

func noteVisited(visited map[int]bool, objectNumber int) error {
	if visited[objectNumber] {
		return fmt.Errorf("%w: indirect reference recursion detected (%d)", ErrCyclicReference, objectNumber)
	}
	visited[objectNumber] = true
	return nil
}

// Flatten recursively resolves all indirect references inside arrays and dictionaries into direct
// values. Streams cannot be flattened and return [ErrInvalidType]. Cycles return [ErrCyclicReference].
//
// PHP follows references without a limit and loops forever on a cycle; this visit stops after
// [Limits.MaxNestedObjectCount] values and 512 levels.
//
// PHP equivalent: setasign\Fpdi\PdfParser\Type\PdfType::flatten().
func (p *Parser) Flatten(v Value) (Value, error) {
	if v == nil {
		return Null{}, nil
	}
	budget := 0
	return p.flattenGuarded(v, make(map[int]bool), 0, &budget)
}

func (p *Parser) flattenGuarded(value Value, visited map[int]bool, depth int, budget *int) (Value, error) {
	*budget++
	if err := p.chargeLinkValue(); err != nil {
		return nil, err
	}
	if *budget > p.limits.MaxNestedObjectCount {
		return nil, fmt.Errorf("%w: flatten visits more values than the maximum (%d)", ErrObjectCountExceeded, p.limits.MaxNestedObjectCount)
	}
	if depth > maxFlattenDepth {
		return nil, fmt.Errorf("%w: flatten nesting depth exceeds maximum (%d)", ErrNestingDepthExceeded, maxFlattenDepth)
	}

	switch v := value.(type) {
	case IndirectRef:
		if visited[v.ObjectNumber] {
			return nil, fmt.Errorf("%w: cyclic reference during flatten (%d)", ErrCyclicReference, v.ObjectNumber)
		}
		visited[v.ObjectNumber] = true
		resolved, err := p.Resolve(value)
		if err != nil {
			return nil, err
		}
		flat, err := p.flattenGuarded(resolved, visited, depth+1, budget)
		delete(visited, v.ObjectNumber)
		return flat, err

	case *IndirectObject:
		return p.flattenGuarded(v.Value, visited, depth+1, budget)

	case *Dictionary:
		out := NewDictionary()
		for _, entry := range v.Entries {
			flat, err := p.flattenGuarded(entry.Value, visited, depth+1, budget)
			if err != nil {
				return nil, err
			}
			out.Set(entry.Key, flat)
		}
		return out, nil

	case *Array:
		out := &Array{Items: make([]Value, 0, len(v.Items))}
		for _, item := range v.Items {
			flat, err := p.flattenGuarded(item, visited, depth+1, budget)
			if err != nil {
				return nil, err
			}
			out.Items = append(out.Items, flat)
		}
		return out, nil

	case *Stream:
		return nil, typeError("stream object cannot be flattened to a direct object")

	default:
		return value, nil
	}
}

// decodeStream decodes a stream's bytes with its filters, charging what they produce to the
// document's total.
func (p *Parser) decodeStream(stream *Stream) ([]byte, error) {
	raw, err := stream.RawBytes()
	if err != nil {
		return nil, err
	}
	// A document that decoded more than it may decodes nothing more.
	if err := checkDecodedTotal(p.decodedBytes, p.limits); err != nil {
		return nil, err
	}
	return decodeStreamFilters(raw, stream.Dict, p.limits, &p.decodedBytes, decodeCost{p: p, rawReadBefore: stream.noteDecode()})
}

// unfilterStream decodes a stream by applying the /Filter and /DecodeParms its dictionary names
// (PdfStream::getUnfilteredStream in PHP).
func (p *Parser) unfilterStream(stream *Stream) ([]byte, error) {
	// Only cache simple Flate page content. Each copy still counts toward decoded bytes.
	if data, ok := p.pageCache[stream]; ok {
		return copyRawStream(data, p.limits, &p.decodedBytes)
	}
	before := p.decodedBytes
	data, err := p.decodeStream(stream)
	if err == nil && stream.Dict != nil && !stream.Dict.Has("DecodeParms") && len(p.pageCache) < 4096 && len(data) <= 8<<20-p.cachedBytes && p.decodedBytes-before == int64(len(data)) {
		if name, ok := stream.Dict.Get("Filter").(Name); ok && (name.Value == "FlateDecode" || name.Value == "Fl") {
			if p.pageCache == nil {
				p.pageCache = make(map[*Stream][]byte)
			}
			p.pageCache[stream] = bytes.Clone(data)
			p.cachedBytes += len(data)
		}
	}
	return data, err
}

// headerVersion finds the %PDF-N.M pattern in a header line, as preg_match('/%PDF-(\d)\.(\d)/')
// finds it.
func headerVersion(header string) (int, int, bool) {
	from := 0
	for {
		at, found := findSubslice([]byte(header[from:]), []byte("%PDF-"))
		if !found {
			return 0, 0, false
		}
		at = from + at + len("%PDF-")
		b := []byte(header)
		if at+2 < len(b) && b[at] >= '0' && b[at] <= '9' && b[at+1] == '.' && b[at+2] >= '0' && b[at+2] <= '9' {
			return int(b[at] - '0'), int(b[at+2] - '0'), true
		}
		from = at
	}
}

// phpNumberPrefix is the number a text stands for when PHP adds 0 to it: the number it starts
// with, as an integer or a real. false when it starts with none, which makes PHP stop with a
// TypeError.
func phpNumberPrefix(text string) (float64, bool) {
	start := 0
	for start < len(text) && isPHPSpace(text[start]) {
		start++
	}
	if start == len(text) {
		return 0, false
	}
	text = text[start:]
	end := len(text)
	for i := range text {
		if !isNumberByte(text[i]) {
			end = i
			break
		}
	}
	// PHP stops at the first character that completes no number: "12abc" is 12 and "1e" is 1.
	for length := end; length >= 1; length-- {
		if v, ok := parsePDFNumber(text[:length]); ok {
			switch n := v.(type) {
			case Integer:
				return float64(n.Value), true
			case Real:
				return n.Value, true
			}
		}
	}
	return 0, false
}

func isPHPSpace(b byte) bool {
	switch b {
	case ' ', '\t', '\n', '\r', 0x0b:
		return true
	}
	return false
}

func isNumberByte(b byte) bool {
	return (b >= '0' && b <= '9') || b == '+' || b == '-' || b == '.' || b == 'e' || b == 'E'
}

// asF64 is a value as a number, as PdfNumeric::ensure gives it: an integer as it is, a real as
// it is.
func asF64(v Value) (float64, error) {
	switch n := v.(type) {
	case Integer:
		return float64(n.Value), nil
	case Real:
		return n.Value, nil
	}
	return 0, typeError("numeric value expected")
}

// asI64 is a value as an integer if it is numeric, as PHP's (int) cast does: an integer as it is,
// a real truncated toward zero.
func asI64(v Value) (int64, bool) {
	switch n := v.(type) {
	case Integer:
		return n.Value, true
	case Real:
		if math.IsNaN(n.Value) || n.Value < math.MinInt64 || n.Value > math.MaxInt64 {
			return 0, false
		}
		if n.Value == math.MaxInt64 {
			return math.MaxInt64, true
		}
		return int64(n.Value), true
	}
	return 0, false
}

func asI64Err(v Value) (int64, error) {
	n, ok := asI64(v)
	if !ok {
		return 0, typeError("integer value expected")
	}
	return n, nil
}

// asArray is a value as an array (PdfArray::ensure).
func asArray(v Value) (*Array, error) {
	if arr, ok := v.(*Array); ok {
		return arr, nil
	}
	return nil, typeError("array value expected")
}

func typeError(what string) error {
	return fmt.Errorf("%w: %s", ErrInvalidType, what)
}

func isTypeError(err error) bool { return errors.Is(err, ErrInvalidType) }

// isParserError reports an error of the parser itself (PdfParserException in PHP).
func isParserError(err error) bool { return errors.Is(err, ErrInvalidPDF) }

// isLimitError reports that a limit of this port ended the work (LimitExceeded in the other port).
func isLimitError(err error) bool {
	return errors.Is(err, ErrObjectCountExceeded) || errors.Is(err, ErrNestingDepthExceeded) ||
		errors.Is(err, ErrDecompressedSizeExceeded) || errors.Is(err, ErrOutputSizeExceeded) ||
		errors.Is(err, ErrInputSizeExceeded)
}

// ObjectNumbers lists the active cross-reference entries in unspecified order.
// An incremental writer can inspect these objects for references before assigning
// new numbers. This corresponds to the entries of FPDI's CrossReference.
//
//	numbers, err := parser.ObjectNumbers()
func (p *Parser) ObjectNumbers() ([]int, error) {
	table, err := p.xrefTable()
	if err != nil {
		return nil, err
	}
	numbers := make([]int, 0, len(table.entries))
	for id := range table.entries {
		numbers = append(numbers, id)
	}
	return numbers, nil
}
