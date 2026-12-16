package pdfmerge

import (
	"bytes"
	"fmt"
	"strconv"
	"strings"
)

type xrefEntryKind uint8

const (
	xrefFree xrefEntryKind = iota
	xrefUncompressed
	xrefCompressed
)

type xrefEntry struct {
	kind       xrefEntryKind
	offset     int64 // byte offset for xrefUncompressed, or object stream number for xrefCompressed
	generation int   // generation for xrefUncompressed, or index in object stream for xrefCompressed
}

type crossReference struct {
	parser           *Parser
	fileHeaderOffset int
	trailer          *Dictionary
	sectionsRead     int
	entries          map[int]xrefEntry
	objStreamCache   map[int]map[int]Value
}

func parseCrossReference(p *Parser, headerOffset int) (*crossReference, error) {
	xref := &crossReference{
		parser:           p,
		fileHeaderOffset: headerOffset,
		entries:          make(map[int]xrefEntry),
		objStreamCache:   make(map[int]map[int]Value),
	}

	startOffset, err := xref.findStartXref()
	if err != nil {
		return nil, err
	}

	visited := make(map[int64]bool)
	queue := []int64{startOffset}
	sectionsRead := 0

	for len(queue) > 0 {
		offset := queue[0]
		queue = queue[1:]

		if offset <= 0 {
			// Match FPDI: ignore faulty 0 or negative /Prev pointers once at least one section is loaded.
			if sectionsRead == 0 {
				return nil, fmt.Errorf("%w: invalid startxref offset %d", ErrInvalidXref, offset)
			}
			continue
		}
		if visited[offset] {
			return nil, fmt.Errorf("%w: offset %d already visited", ErrCyclicXref, offset)
		}
		if sectionsRead >= p.limits.MaxXrefChainDepth {
			return nil, fmt.Errorf("%w: exceeded %d cross-reference sections", ErrNestingDepthExceeded, p.limits.MaxXrefChainDepth)
		}
		visited[offset] = true
		sectionsRead++

		target := offset + int64(xref.fileHeaderOffset)
		trailer, readErr := xref.readXrefAt(target, sectionsRead == 1)
		if readErr != nil && xref.fileHeaderOffset != 0 {
			// Match FPDI: sometimes byte offsets already include the file header offset; retry with 0.
			if retryTrailer, retryErr := xref.readXrefAt(offset, sectionsRead == 1); retryErr == nil {
				xref.fileHeaderOffset = 0
				trailer = retryTrailer
				readErr = nil
			}
		}
		if readErr != nil {
			return nil, readErr
		}

		if err := checkEncryption(trailer); err != nil {
			return nil, err
		}
		if xref.trailer == nil {
			xref.trailer = trailer
		}

		// Hybrid-reference PDF: trailer may contain /XRefStm pointing to a companion xref stream.
		if xstmVal, ok := trailer.Lookup("XRefStm"); ok {
			if xstmOff, okInt := NumericInt(xstmVal); okInt && xstmOff > 0 {
				if visited[xstmOff] {
					return nil, fmt.Errorf("%w: XRefStm offset %d creates cycle", ErrCyclicXref, xstmOff)
				}
				queue = append(queue, xstmOff)
			}
		}

		// Incremental updates: follow /Prev chain.
		if prevVal, ok := trailer.Lookup("Prev"); ok {
			prevOff, okInt := NumericInt(prevVal)
			if !okInt {
				return nil, fmt.Errorf("%w: non-numeric /Prev in trailer", ErrInvalidXref)
			}
			if prevOff != 0 {
				if visited[prevOff] {
					return nil, fmt.Errorf("%w: /Prev offset %d creates cycle", ErrCyclicXref, prevOff)
				}
				queue = append(queue, prevOff)
			}
		}
	}

	if xref.trailer == nil {
		return nil, ErrNoXref
	}
	xref.sectionsRead = sectionsRead

	return xref, nil
}

func checkEncryption(dict *Dictionary) error {
	if dict == nil {
		return nil
	}
	if v, ok := dict.Lookup("Encrypt"); ok {
		if _, isNull := v.(Null); !isNull {
			return ErrEncrypted
		}
	}
	return nil
}

func (x *crossReference) findStartXref() (int64, error) {
	data := x.parser.data
	searchLen := x.parser.limits.TrailerSearchLength
	if searchLen <= 0 {
		searchLen = DefaultLimits().TrailerSearchLength
	}
	start := len(data) - searchLen
	if start < 0 {
		start = 0
	}
	tail := data[start:]

	keywordLen := len("startxref")
	pos := bytes.LastIndex(tail, []byte("startxref"))
	if pos < 0 {
		// Corrupted documents occasionally write "startref", matching FPDI.
		pos = bytes.LastIndex(tail, []byte("startref"))
		if pos < 0 {
			return 0, ErrNoStartXref
		}
		keywordLen = len("startref")
	}

	r := newByteReader(data)
	r.seek(start + pos + keywordLen)
	tok := newTokenizer(r)
	count := 0
	val, ok, err := readValueFrom(tok, x.parser.limits, x.parser, 0, &count)
	if err != nil || !ok {
		return 0, fmt.Errorf("%w: invalid offset after startxref", ErrInvalidXref)
	}
	off, okInt := NumericInt(val)
	if !okInt {
		return 0, fmt.Errorf("%w: non-numeric startxref offset", ErrInvalidXref)
	}
	return off, nil
}

func (x *crossReference) readXrefAt(offset int64, isFirst bool) (*Dictionary, error) {
	if offset < 0 || offset >= int64(len(x.parser.data)) {
		return nil, fmt.Errorf("%w: xref offset %d out of bounds (len=%d)", ErrInvalidXref, offset, len(x.parser.data))
	}

	r := newByteReader(x.parser.data)
	r.seek(int(offset))
	tok := newTokenizer(r)
	count := 0
	initVal, ok, err := readValueFrom(tok, x.parser.limits, x.parser, 0, &count)
	if err != nil {
		return nil, err
	}
	if !ok {
		return nil, ErrInvalidXref
	}

	if kw, isTok := initVal.(Token); isTok && kw.Value == "xref" {
		return x.readXrefTable(r, isFirst)
	}

	if indObj, isObj := initVal.(*IndirectObject); isObj {
		stream, isStream := indObj.Value.(*Stream)
		if !isStream {
			return nil, fmt.Errorf("%w: expected xref stream at offset %d", ErrInvalidXref, offset)
		}
		return x.readXrefStream(stream)
	}

	return nil, fmt.Errorf("%w: unexpected token at xref offset %d", ErrInvalidXref, offset)
}

func (x *crossReference) readXrefTable(r *byteReader, isFirst bool) (*Dictionary, error) {
	// Locate the "trailer" keyword after the xref table entries.
	tableStart := r.offset()
	rest := x.parser.data[tableStart:]
	trailerRel := bytes.Index(rest, []byte("trailer"))
	if trailerRel < 0 {
		return nil, ErrNoTrailer
	}

	xrefContent := string(rest[:trailerRel])
	if err := x.parseXrefTableLines(xrefContent, isFirst); err != nil {
		return nil, err
	}

	// Parse trailer dictionary right after "trailer".
	r.seek(tableStart + trailerRel + len("trailer"))
	tok := newTokenizer(r)
	count := 0
	val, ok, err := readValueFrom(tok, x.parser.limits, x.parser, 0, &count)
	if err != nil {
		return nil, err
	}
	if !ok {
		return nil, ErrNoTrailer
	}
	dict, isDict := val.(*Dictionary)
	if !isDict {
		return nil, fmt.Errorf("%w: expected trailer dictionary", ErrInvalidXref)
	}
	return dict, nil
}

func (x *crossReference) parseXrefTableLines(content string, isFirst bool) error {
	// Normalize CRLF / CR to LF and split lines.
	normalized := strings.ReplaceAll(content, "\r\n", "\n")
	normalized = strings.ReplaceAll(normalized, "\r", "\n")
	rawLines := strings.Split(normalized, "\n")

	type subSection struct {
		start   int
		entries []xrefEntry
	}
	var sections []subSection
	var current *subSection
	totalEntries := 0

	for _, rawLine := range rawLines {
		line := strings.TrimSpace(rawLine)
		if line == "" {
			continue
		}
		fields := strings.Fields(line)
		switch len(fields) {
		case 2:
			startObj, err1 := strconv.Atoi(fields[0])
			entryCount, err2 := strconv.Atoi(fields[1])
			if err1 != nil || err2 != nil || startObj < 0 || entryCount < 0 {
				return fmt.Errorf("%w: invalid xref subsection header %q", ErrInvalidXref, line)
			}
			if totalEntries+entryCount > x.parser.limits.MaxObjectCount {
				return fmt.Errorf("%w: xref subsection exceeds MaxObjectCount (%d)", ErrObjectCountExceeded, x.parser.limits.MaxObjectCount)
			}
			sections = append(sections, subSection{start: startObj})
			current = &sections[len(sections)-1]

		case 3:
			if current == nil {
				return fmt.Errorf("%w: xref entry before subsection header: %q", ErrInvalidXref, line)
			}
			off, err1 := strconv.ParseInt(fields[0], 10, 64)
			gen, err2 := strconv.Atoi(fields[1])
			flag := fields[2]
			if err1 != nil || err2 != nil || off < 0 || gen < 0 || (flag != "n" && flag != "f") {
				return fmt.Errorf("%w: malformed xref entry %q", ErrInvalidXref, line)
			}
			totalEntries++
			if len(x.entries)+totalEntries > x.parser.limits.MaxObjectCount {
				return fmt.Errorf("%w: xref entries exceed MaxObjectCount (%d)", ErrObjectCountExceeded, x.parser.limits.MaxObjectCount)
			}
			if flag == "n" {
				current.entries = append(current.entries, xrefEntry{
					kind:       xrefUncompressed,
					offset:     off,
					generation: gen,
				})
			} else {
				current.entries = append(current.entries, xrefEntry{
					kind:       xrefFree,
					offset:     off,
					generation: gen,
				})
			}

		default:
			return fmt.Errorf("%w: unexpected xref line %q", ErrInvalidXref, line)
		}
	}

	if len(sections) == 0 {
		return fmt.Errorf("%w: empty xref table", ErrInvalidXref)
	}

	// Match FPDI FixedReader::fixFaultySubSectionShift():
	// if there is a single subsection starting at 1 whose first entry is free (0000000000 65535 f),
	// shift start from 1 to 0.
	if isFirst && len(sections) == 1 && sections[0].start == 1 && len(sections[0].entries) > 0 && sections[0].entries[0].kind == xrefFree {
		sections[0].start = 0
	}

	for _, sec := range sections {
		objNum := sec.start
		for _, entry := range sec.entries {
			// Newer sections (loaded earlier in the /Prev chain) take precedence.
			if _, exists := x.entries[objNum]; !exists {
				x.entries[objNum] = entry
			}
			objNum++
		}
	}

	return nil
}

func (x *crossReference) readXrefStream(stream *Stream) (*Dictionary, error) {
	dict := stream.Dict
	typeVal := dict.Get("Type")
	typeName, ok := typeVal.(Name)
	if !ok || typeName.Unescape() != "XRef" {
		return nil, fmt.Errorf("%w: xref stream missing /Type /XRef", ErrInvalidXref)
	}

	if err := checkEncryption(dict); err != nil {
		return nil, err
	}

	sizeVal, okSize := NumericInt(dict.Get("Size"))
	if !okSize || sizeVal <= 0 {
		return nil, fmt.Errorf("%w: xref stream missing valid /Size", ErrInvalidXref)
	}
	if sizeVal > int64(x.parser.limits.MaxObjectCount) {
		return nil, fmt.Errorf("%w: xref stream /Size %d exceeds MaxObjectCount (%d)", ErrObjectCountExceeded, sizeVal, x.parser.limits.MaxObjectCount)
	}

	wArr, okW := dict.Get("W").(*Array)
	if !okW || len(wArr.Items) != 3 {
		return nil, fmt.Errorf("%w: xref stream /W must have 3 integer entries", ErrInvalidXref)
	}
	var w [3]int
	entryWidth := 0
	for i := 0; i < 3; i++ {
		wi, okInt := NumericInt(wArr.Items[i])
		if !okInt || wi < 0 || wi > 8 {
			return nil, fmt.Errorf("%w: invalid /W[%d] value in xref stream", ErrInvalidXref, i)
		}
		w[i] = int(wi)
		entryWidth += w[i]
	}
	if entryWidth == 0 {
		return nil, fmt.Errorf("%w: xref stream /W sums to zero", ErrInvalidXref)
	}

	type indexRange struct {
		start int
		count int
	}
	var ranges []indexRange
	if idxVal, hasIdx := dict.Lookup("Index"); hasIdx {
		idxArr, okArr := idxVal.(*Array)
		if !okArr || len(idxArr.Items) == 0 || len(idxArr.Items)%2 != 0 {
			return nil, fmt.Errorf("%w: invalid /Index array in xref stream", ErrInvalidXref)
		}
		for i := 0; i < len(idxArr.Items); i += 2 {
			s, ok1 := NumericInt(idxArr.Items[i])
			c, ok2 := NumericInt(idxArr.Items[i+1])
			if !ok1 || !ok2 || s < 0 || c < 0 {
				return nil, fmt.Errorf("%w: invalid /Index range in xref stream", ErrInvalidXref)
			}
			ranges = append(ranges, indexRange{start: int(s), count: int(c)})
		}
	} else {
		ranges = []indexRange{{start: 0, count: int(sizeVal)}}
	}

	decoded, err := stream.UnfilteredBytes()
	if err != nil {
		return nil, err
	}

	readBE := func(b []byte) int64 {
		var v int64
		for _, c := range b {
			v = (v << 8) | int64(c)
		}
		return v
	}

	pos := 0
	total := 0
	for _, rg := range ranges {
		for i := 0; i < rg.count; i++ {
			if pos+entryWidth > len(decoded) {
				return nil, fmt.Errorf("%w: truncated xref stream data", ErrInvalidXref)
			}
			total++
			if len(x.entries)+total > x.parser.limits.MaxObjectCount {
				return nil, fmt.Errorf("%w: xref stream exceeds MaxObjectCount (%d)", ErrObjectCountExceeded, x.parser.limits.MaxObjectCount)
			}

			var fieldType int64 = 1 // ISO 32000-1 §7.5.8.2: default type is 1 when W[0] == 0.
			if w[0] > 0 {
				fieldType = readBE(decoded[pos : pos+w[0]])
			}
			field2 := readBE(decoded[pos+w[0] : pos+w[0]+w[1]])
			field3 := readBE(decoded[pos+w[0]+w[1] : pos+entryWidth])
			pos += entryWidth

			objNum := rg.start + i
			if _, exists := x.entries[objNum]; exists {
				continue
			}

			switch fieldType {
			case 0:
				x.entries[objNum] = xrefEntry{kind: xrefFree, offset: field2, generation: int(field3)}
			case 1:
				x.entries[objNum] = xrefEntry{kind: xrefUncompressed, offset: field2, generation: int(field3)}
			case 2:
				x.entries[objNum] = xrefEntry{kind: xrefCompressed, offset: field2, generation: int(field3)}
			default:
				// Per ISO 32000-1 §7.5.8.3, unknown entry types are treated as null/free.
				x.entries[objNum] = xrefEntry{kind: xrefFree}
			}
		}
	}

	return dict, nil
}

func (x *crossReference) getIndirectObject(objNum int, loadingObjStream map[int]bool) (*IndirectObject, error) {
	entry, ok := x.entries[objNum]
	if !ok || entry.kind == xrefFree {
		return nil, fmt.Errorf("%w: object %d", ErrObjectNotFound, objNum)
	}

	if entry.kind == xrefCompressed {
		return x.getCompressedObject(objNum, int(entry.offset), entry.generation, loadingObjStream)
	}

	target := entry.offset + int64(x.fileHeaderOffset)
	if target < 0 || target >= int64(len(x.parser.data)) {
		return nil, fmt.Errorf("%w: object %d offset %d out of bounds", ErrObjectNotFound, objNum, target)
	}

	r := newByteReader(x.parser.data)
	r.seek(int(target))
	tok := newTokenizer(r)
	count := 0
	val, okVal, err := readValueFrom(tok, x.parser.limits, x.parser, 0, &count)
	if err != nil {
		return nil, err
	}
	if !okVal {
		return nil, fmt.Errorf("%w: object %d missing at offset %d", ErrObjectNotFound, objNum, target)
	}
	indObj, isObj := val.(*IndirectObject)
	if !isObj {
		return nil, fmt.Errorf("%w: expected indirect object %d at offset %d", ErrObjectNotFound, objNum, target)
	}
	if indObj.ObjectNumber != objNum {
		return nil, fmt.Errorf("%w: expected object %d, found %d", ErrObjectNotFound, objNum, indObj.ObjectNumber)
	}
	return indObj, nil
}

func (x *crossReference) getCompressedObject(objNum, objStmNum, index int, loadingObjStream map[int]bool) (*IndirectObject, error) {
	if cached, ok := x.objStreamCache[objStmNum]; ok {
		val, found := cached[objNum]
		if !found {
			return nil, fmt.Errorf("%w: object %d not in object stream %d", ErrObjectNotFound, objNum, objStmNum)
		}
		return &IndirectObject{ObjectNumber: objNum, Generation: 0, Value: val}, nil
	}

	if loadingObjStream[objStmNum] {
		return nil, fmt.Errorf("%w: cyclic object stream %d", ErrCyclicReference, objStmNum)
	}
	if loadingObjStream == nil {
		loadingObjStream = make(map[int]bool)
	}
	loadingObjStream[objStmNum] = true
	defer delete(loadingObjStream, objStmNum)

	// Per ISO 32000-1 §7.5.7, an object stream itself shall not be stored inside another object stream.
	stmEntry, ok := x.entries[objStmNum]
	if !ok || stmEntry.kind != xrefUncompressed {
		return nil, fmt.Errorf("%w: object stream %d not found or nested", ErrInvalidXref, objStmNum)
	}

	stmObj, err := x.getIndirectObject(objStmNum, loadingObjStream)
	if err != nil {
		return nil, err
	}
	stream, isStream := stmObj.Value.(*Stream)
	if !isStream {
		return nil, fmt.Errorf("%w: object %d is not a stream", ErrInvalidType, objStmNum)
	}

	nVal, err := x.parser.Resolve(stream.Dict.Get("N"))
	if err != nil {
		return nil, err
	}
	nCount, okN := NumericInt(nVal)
	if !okN || nCount < 0 {
		return nil, fmt.Errorf("%w: invalid /N in object stream %d", ErrInvalidXref, objStmNum)
	}
	if nCount > int64(x.parser.limits.MaxObjectStreamObjects) {
		return nil, fmt.Errorf("%w: object stream %d has %d objects (limit %d)", ErrObjectCountExceeded, objStmNum, nCount, x.parser.limits.MaxObjectStreamObjects)
	}

	firstVal, err := x.parser.Resolve(stream.Dict.Get("First"))
	if err != nil {
		return nil, err
	}
	firstOff, okFirst := NumericInt(firstVal)
	if !okFirst || firstOff < 0 {
		return nil, fmt.Errorf("%w: invalid /First in object stream %d", ErrInvalidXref, objStmNum)
	}

	decoded, err := stream.UnfilteredBytes()
	if err != nil {
		return nil, err
	}
	if firstOff > int64(len(decoded)) {
		return nil, fmt.Errorf("%w: /First (%d) exceeds object stream %d length (%d)", ErrInvalidXref, firstOff, objStmNum, len(decoded))
	}

	headerReader := newByteReader(decoded[:firstOff])
	headerTok := newTokenizer(headerReader)

	type headerEntry struct {
		objNum    int
		relOffset int
	}
	headers := make([]headerEntry, 0, nCount)
	for i := int64(0); i < nCount; i++ {
		t1, ok1 := headerTok.nextToken()
		t2, ok2 := headerTok.nextToken()
		if !ok1 || !ok2 {
			return nil, fmt.Errorf("%w: truncated object stream %d header", ErrInvalidXref, objStmNum)
		}
		oNum, err1 := strconv.Atoi(t1)
		rOff, err2 := strconv.Atoi(t2)
		if err1 != nil || err2 != nil || oNum < 0 || rOff < 0 {
			return nil, fmt.Errorf("%w: invalid pair in object stream %d header", ErrInvalidXref, objStmNum)
		}
		headers = append(headers, headerEntry{objNum: oNum, relOffset: rOff})
	}

	parsed := make(map[int]Value, len(headers))
	body := decoded[firstOff:]
	for _, h := range headers {
		if h.relOffset > len(body) {
			return nil, fmt.Errorf("%w: object %d offset out of bounds in object stream %d", ErrInvalidXref, h.objNum, objStmNum)
		}
		br := newByteReader(body)
		br.seek(h.relOffset)
		bt := newTokenizer(br)
		count := 0
		val, okVal, verr := readValueFrom(bt, x.parser.limits, x.parser, 0, &count)
		if verr != nil {
			return nil, verr
		}
		if !okVal {
			return nil, fmt.Errorf("%w: missing value for object %d in object stream %d", ErrInvalidPDF, h.objNum, objStmNum)
		}
		// Per ISO 32000-1 §7.5.7, streams shall not be stored in an object stream.
		if _, isStm := val.(*Stream); isStm {
			return nil, fmt.Errorf("%w: stream not allowed inside object stream %d", ErrInvalidType, objStmNum)
		}
		parsed[h.objNum] = val
	}

	x.objStreamCache[objStmNum] = parsed

	// Verify by object number (and fall back to index check only if needed).
	val, found := parsed[objNum]
	if !found {
		if index >= 0 && index < len(headers) && headers[index].objNum == objNum {
			val = parsed[headers[index].objNum]
			found = true
		}
	}
	if !found {
		return nil, fmt.Errorf("%w: object %d not found in object stream %d", ErrObjectNotFound, objNum, objStmNum)
	}

	return &IndirectObject{ObjectNumber: objNum, Generation: 0, Value: val}, nil
}
