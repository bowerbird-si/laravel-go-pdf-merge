package pdfmerge

import (
	"bytes"
	"fmt"
	"math"
	"strings"
)

// xrefEntry is the location of an indirect object that a cross-reference table or stream records.
type xrefEntry struct {
	// The object is stored inside an object stream (objectStream, index) instead of at offset.
	compressed   bool
	offset       int
	generation   int
	objectStream int
	index        int
}

// crossReference is the parsed cross-reference index across all incremental sections
// (CrossReference in PHP).
type crossReference struct {
	// The primary (most recent) trailer dictionary.
	trailer *Dictionary
	// The number of cross-reference sections read.
	sectionsRead int
	// The entries by object number. A section's entries only fill object numbers that no newer
	// section defined; a free entry hides nothing, as in PHP.
	entries map[int]xrefEntry
	// The header offset that the uncompressed byte offsets are relative to: 0 once the offsets
	// turned out to be absolute.
	effectiveHeaderOffset int
}

// sectionEntry is one entry of a section, in the order the section lists it.
type sectionEntry struct {
	objectNumber int
	entry        xrefEntry
}

// xrefSection is one cross-reference section as its reader found it.
type xrefSection struct {
	trailer *Dictionary
	entries []sectionEntry
	// The subsections of a table read in the fixed layout, as (position, first object, count).
	// Its entries are decoded once it is known whether the section is the last one read, because
	// only then does PHP shift a faulty subsection header (FixedReader::fixFaultySubSectionShift).
	fixed []fixedSubsection
}

type fixedSubsection struct {
	position    int
	startObject int64
	entryCount  int64
}

// xrefFailure says why a cross-reference could not be read. PHP reads a section again with
// absolute offsets when the file header does not start at byte 0 and the failure has the code
// INVALID_DATA.
type xrefFailure struct {
	invalidData bool
	err         error
}

func (f *xrefFailure) Error() string { return f.err.Error() }
func (f *xrefFailure) Unwrap() error { return f.err }

func invalidData(err error) *xrefFailure { return &xrefFailure{invalidData: true, err: err} }
func xrefError(err error) *xrefFailure   { return &xrefFailure{err: err} }

func xrefMsg(format string, args ...any) error {
	return fmt.Errorf("%w: "+format, append([]any{ErrInvalidXref}, args...)...)
}

// parseCrossReference parses the cross-reference chain starting from `startxref` near the end of
// the document (`CrossReference::findStartXref` and `CrossReference::readXref` in PHP).
func parseCrossReference(p *Parser, fileHeaderOffset int) (*crossReference, error) {
	data := p.data
	start, err := findStartXref(p)
	if err != nil {
		return nil, err
	}
	xref := &crossReference{
		entries:               make(map[int]xrefEntry),
		effectiveHeaderOffset: fileHeaderOffset,
	}

	visitedOffsets := make(map[int]bool)
	readStreams := make(map[int]bool)
	var sections []*xrefSection
	var hybridEntries []sectionEntry
	totalEntriesSeen := 0
	// The memo of the searches of the tables for their "trailer" keyword.
	trailerScan := p.newScanMemo()

	read := func(offset int) (*xrefSection, *xrefFailure) {
		return readXrefSection(p, offset, &totalEntriesSeen, trailerScan)
	}

	more := true
	offset := start
	for more {
		// By comparing unsafely, PHP ignores faulty references to byte offset 0.
		if offset == 0 {
			break
		}
		if visitedOffsets[offset] {
			return nil, fmt.Errorf("%w: cross-references include a cyclic structure", ErrCyclicXref)
		}
		visitedOffsets[offset] = true

		section, failure := read(saturatingAdd(offset, xref.effectiveHeaderOffset))
		if failure != nil && failure.invalidData && xref.effectiveHeaderOffset != 0 {
			// Sometimes the file header offset is part of the byte offsets, so let's retry by
			// resetting it to zero.
			xref.effectiveHeaderOffset = 0
			section, failure = read(offset)
		}
		if failure != nil {
			return nil, failure.err
		}
		// Every section and table scan counts toward the bytes the document may cover.
		if err := p.checkReadCost(); err != nil {
			return nil, err
		}

		if err := checkEncryption(section.trailer); err != nil {
			return nil, err
		}

		// A hybrid-reference file names a cross-reference stream in /XRefStm. FPDI ignores that
		// entry altogether: a stream that cannot be read, or is encrypted, adds nothing. Each
		// stream is read once, whatever it points at.
		stmValue, hasStm := section.trailer.Lookup("XRefStm")
		if stmOffset, found, _ := xrefPosition(stmValue, len(data)); hasStm && found {
			stmOffset = p.xrefStart(saturatingAdd(stmOffset, xref.effectiveHeaderOffset))
			if err := p.checkReadCost(); err != nil {
				return nil, err
			}
			if !readStreams[stmOffset] {
				readStreams[stmOffset] = true
				stmSection, failure := readXrefSection(p, stmOffset, &totalEntriesSeen, p.newScanMemo())
				// What reading it covered counts, and a limit is the error of the document.
				if err := p.checkReadCost(); err != nil {
					return nil, err
				}
				if failure != nil {
					if isLimitError(failure.err) {
						return nil, failure.err
					}
				} else {
					for i := len(stmSection.entries) - 1; i >= 0; i-- {
						hybridEntries = append(hybridEntries, stmSection.entries[i])
					}
				}
			}

		}
		sections = append(sections, section)
		if prevValue, hasPrev := section.trailer.Lookup("Prev"); hasPrev {
			next, found, err := xrefPosition(prevValue, len(data))
			if err != nil {
				return nil, err
			}
			if !found {
				more = false
			} else {
				offset = next
			}
		} else {
			more = false
		}
	}

	// Decode the tables read in the fixed layout. PHP shifts a faulty subsection header of the
	// last table only.
	for index, section := range sections {
		if section.fixed == nil {
			continue
		}
		subsections := section.fixed
		if index == len(sections)-1 && len(subsections) == 1 && subsections[0].startObject == 1 && subsectionEntryIsFree(data, subsections[0].position) {
			subsections[0].startObject = 0
		}
		// The entries the document holds; a count may run past its end.
		for _, subsection := range subsections {
			p.cover(max(min(saturatingMul(subsection.entryCount, 20), len(data)-subsection.position), 0))
		}
		entries, err := fixedTableEntries(data, subsections, p.limits, &totalEntriesSeen)
		if err != nil {
			return nil, err
		}
		section.entries = entries
	}
	if err := p.checkReadCost(); err != nil {
		return nil, err
	}

	// Within a section a later entry for an object wins; a section comes before the hybrid
	// stream it names.
	for _, section := range sections {
		for i := len(section.entries) - 1; i >= 0; i-- {
			entry := section.entries[i]
			if _, exists := xref.entries[entry.objectNumber]; !exists {
				xref.entries[entry.objectNumber] = entry.entry
			}
		}
	}
	for _, entry := range hybridEntries {
		if _, exists := xref.entries[entry.objectNumber]; !exists {
			xref.entries[entry.objectNumber] = entry.entry
		}
	}

	if len(sections) == 0 {
		return nil, xrefMsg("no cross-reference found")
	}
	xref.trailer = sections[0].trailer
	xref.sectionsRead = len(sections)
	return xref, nil
}

func checkEncryption(dict *Dictionary) error {
	if v, ok := dict.Lookup("Encrypt"); ok {
		if _, isNull := v.(Null); !isNull {
			return ErrEncrypted
		}
	}
	return nil
}

// xrefPosition is the byte position a trailer entry such as /Prev names, as PHP passes it to
// StreamReader::reset: a number, truncated toward zero, and counted from the end of the document
// when it is negative. found is false for a reference to byte 0, which ends a /Prev chain.
//
// PHP adds the header offset to the entry's value first. A boolean counts as 0 or 1, and text as
// the number it starts with; anything else, a number that is not finite included, stops PHP with
// a type error, which is an error here.
func xrefPosition(value Value, dataLen int) (int, bool, error) {
	var number float64
	ok := false
	switch v := value.(type) {
	case nil:
	case Integer:
		number, ok = float64(v.Value), true
	case Real:
		if !math.IsNaN(v.Value) && !math.IsInf(v.Value, 0) {
			number, ok = v.Value, true
		}
	case Boolean:
		number, ok = 0, true
		if v.Value {
			number = 1
		}
	case Name:
		number, ok = phpNumberPrefix(v.Value)
	case String:
		number, ok = phpNumberPrefix(v.Value)
	case HexString:
		number, ok = phpNumberPrefix(v.Value)
	}
	if !ok {
		return 0, false, xrefMsg("invalid offset in cross-reference trailer")
	}
	position := math.Trunc(number)
	if position < 0 {
		position = math.Max(float64(dataLen)+position, 0)
	}
	// A number too large for a position ends a chain, as a reference to byte 0 does.
	if position >= float64(maxInt) || int(position) == 0 {
		return 0, false, nil
	}
	return int(position), true, nil
}

// findStartXref returns the startxref position near the end of the document
// (CrossReference::findStartXref in PHP).
func findStartXref(p *Parser) (int, error) {
	data := p.data
	windowLen := min(p.limits.TrailerSearchLength, len(data))
	windowStart := len(data) - windowLen
	window := data[windowStart:]
	p.cover(windowLen)

	relPos, found := rfindSubslice(window, []byte("startxref"))
	kwLen := len("startxref")
	if !found {
		// FPDI also accepts the "startref" typo.
		if relPos, found = rfindSubslice(window, []byte("startref")); !found {
			return 0, ErrNoStartXref
		}
		kwLen = len("startref")
	}

	invalidDataErr := func() (int, error) { return 0, xrefMsg("invalid data after startxref keyword") }
	tok := p.tokenizerAt(windowStart + relPos + kwLen)
	count := 0
	val, ok, err := readValue(tok, p.limits, noLength, 0, &count)
	if err != nil {
		return 0, err
	}
	if !ok {
		return invalidDataErr()
	}
	// PHP compares the startxref value unsafely with `false`: 0 ends the chain at once, so the
	// position is returned as it is, also where the value names byte 0 or none.
	position, _, err := xrefPosition(val, len(data))
	if err != nil {
		return invalidDataErr()
	}
	return position, nil
}

// Normalize the position using the same whitespace and comment rules as nextToken.
func (p *Parser) xrefStart(offset int) int {
	if offset >= len(p.data) {
		return len(p.data)
	}
	r := newByteReader(p.data)
	r.seek(offset)
	for {
		r.skipWhitespace()
		if r.pos >= len(p.data) || p.data[r.pos] != '%' {
			break
		}
		r.pos++
		r.readLineMax(1024)
	}
	p.cover(r.pos - offset)
	return r.pos
}

// readXrefSection reads the cross-reference section at offset (CrossReference::readXref and
// initReaderInstance in PHP).
func readXrefSection(p *Parser, offset int, totalEntriesSeen *int, trailerScan *scanMemo) (*xrefSection, *xrefFailure) {
	data := p.data
	incorrectType := func(what string) *xrefFailure {
		return invalidData(xrefMsg("the xref position points to an incorrect object type (%s)", what))
	}
	// Beyond the end of the document PHP reads no value at all.
	if offset >= len(data) {
		return nil, incorrectType("nothing to read")
	}

	// The head of the section is read with the memo of the chain, so that what it covers counts
	// with it.
	tok := &tokenizer{reader: newByteReader(data), scans: trailerScan, parser: p}
	tok.reader.seek(offset)
	count := 0
	// PHP reads the length of a stream only when it uses the stream, so an indirect /Length is
	// not resolved here either.
	init, ok, err := readValue(tok, p.limits, directLength, 0, &count)
	// The head of the section, and the bytes of a stream, which are taken from the document.
	p.cover(tok.reader.pos - offset)
	if err != nil {
		return nil, xrefError(err)
	}
	if !ok {
		return nil, incorrectType("nothing to read")
	}

	switch value := init.(type) {
	case Token:
		if value.Value != "xref" {
			return nil, incorrectType("neither the xref keyword nor an object")
		}
		afterXref := tok.reader.pos
		// PHP falls back to reading the table line by line when the fixed 20-byte layout fails.
		if section, failure := readFixedXrefTable(p, afterXref); failure == nil {
			return section, nil
		}
		return readLineXrefTable(p, afterXref, totalEntriesSeen, trailerScan)

	case *IndirectObject:
		stream, isStream := value.Value.(*Stream)
		if !isStream {
			return nil, incorrectType("not a stream")
		}
		isXref := false
		if v, has := stream.Dict.Lookup("Type"); has {
			name, isName := v.(Name)
			isXref = isName && name.Value == "XRef"
		}
		if !isXref {
			return nil, incorrectType("not a cross-reference stream")
		}
		if err := checkEncryption(stream.Dict); err != nil {
			return nil, xrefError(err)
		}
		raw, err := stream.RawBytes()
		if err != nil {
			return nil, xrefError(xrefMsg("cannot extract cross-reference stream"))
		}
		section, err := parseXrefStream(stream.Dict, raw, p, totalEntriesSeen)
		if err != nil {
			return nil, xrefError(err)
		}
		return section, nil
	}
	return nil, incorrectType("neither the xref keyword nor an object")
}

// sscanfTwoInts reads the first two integers in a line, as sscanf($line, '%d %d') reads them.
func sscanfTwoInts(line []byte) (int64, int64, bool) {
	at := 0
	first, ok := sscanfInt(line, &at)
	if !ok {
		return 0, 0, false
	}
	for at < len(line) && isSpace(line[at]) {
		at++
	}
	second, ok := sscanfInt(line, &at)
	if !ok {
		return 0, 0, false
	}
	return first, second, true
}

func isSpace(b byte) bool {
	switch b {
	case ' ', '\t', '\n', '\r', 0x0b, 0x0c:
		return true
	}
	return false
}

func sscanfInt(line []byte, at *int) (int64, bool) {
	for *at < len(line) && isSpace(line[*at]) {
		*at++
	}
	negative := *at < len(line) && line[*at] == '-'
	if *at < len(line) && (line[*at] == '+' || line[*at] == '-') {
		*at++
	}
	start := *at
	var value int64
	for *at < len(line) && line[*at] >= '0' && line[*at] <= '9' {
		value = value*10 + int64(line[*at]-'0')
		*at++
	}
	if *at == start {
		return 0, false
	}
	if negative {
		value = -value
	}
	return value, true
}

// readFixedXrefTable reads a xref table laid out in fixed 20-byte entries (FixedReader in PHP),
// and its trailer.
//
// PHP reads the entries of a subsection only when an object is looked up, so a count far larger
// than the table costs it nothing. Here the subsection headers are collected now and the entries
// that exist in the document are read at once, with the count as an upper bound.
func readFixedXrefTable(p *Parser, startPos int) (*xrefSection, *xrefFailure) {
	tok := p.tokenizerAt(startPos)
	var subsections []fixedSubsection
	trailerPos := startPos
	lastLineStart := -1
	validityChecked := false
	// What ends the reading with an error: it is answered once the lines read are counted.
	var failure *xrefFailure
	// How far the reader came, also when it goes back for the trailer it found.
	readTo := startPos

readLines:
	for failure == nil {
		line, ok := tok.reader.readLineMax(20)
		if !ok {
			break
		}
		readTo = tok.reader.pos
		if _, has := findSubslice(line, []byte("trailer")); has {
			if lastLineStart >= 0 {
				trailerPos = lastLineStart
			} else {
				trailerPos = tok.reader.pos
			}
			tok.reader.seek(trailerPos)
			break
		}
		// Lines that are not a subsection header are skipped.
		startObject, entryCount, ok := sscanfTwoInts(line)
		if !ok {
			continue
		}
		if startObject < 0 || entryCount < 0 {
			failure = invalidData(xrefMsg("invalid object number or entry count in xref subsection"))
			break readLines
		}
		entriesPos := tok.reader.pos
		if !validityChecked && entryCount > 0 {
			// The first entry shows whether the entries are 20 bytes long ("0000000000 65535 f "
			// followed by an end of line): 21 bytes, of which the first 20 have 18 after trimming.
			nextLine, ok := tok.reader.readBytes(21)
			switch {
			case ok && len(phpTrim(nextLine)) == 21 && len(phpTrim(nextLine[:20])) == 18:
			case ok:
				failure = xrefError(xrefMsg("cross-reference entries are not 20 bytes long"))
				break readLines
			default:
				failure = xrefError(xrefMsg("cross-reference entries are larger than 20 bytes"))
				break readLines
			}
			validityChecked = true
		}
		// The reader only moves forward, so a header can name the position of the last one and
		// of no other: a search through all of them would grow with the square of their number.
		lastSubsection := len(subsections) - 1
		if lastSubsection >= 0 && subsections[lastSubsection].position == entriesPos {
			subsections[lastSubsection].startObject = startObject
			subsections[lastSubsection].entryCount = entryCount
		} else {
			subsections = append(subsections, fixedSubsection{position: entriesPos, startObject: startObject, entryCount: entryCount})
		}
		last := saturatingAdd(entriesPos, saturatingMul(entryCount, 20))
		lastLineStart = last
		tok.reader.seek(last)
	}
	// The lines the reader went over: also when it scanned on to the end of the document because
	// no line of 20 bytes held the word "trailer", when it goes back for the trailer it found
	// far away, and when it failed after them.
	p.cover(readTo - startPos)
	if failure != nil {
		return nil, failure
	}
	if lastLineStart >= 0 {
		tok.reader.seek(lastLineStart)
	}

	if len(subsections) == 0 {
		return nil, xrefError(xrefMsg("no entries found in cross-reference"))
	}

	trailer, failure := parseTrailerDict(p, trailerPos)
	if failure != nil {
		return nil, failure
	}
	return &xrefSection{trailer: trailer, fixed: subsections}, nil
}

// subsectionEntryIsFree reports whether the entry for the first object of a subsection is free
// or cannot be read.
func subsectionEntryIsFree(data []byte, base int) bool {
	if base < 0 || base+20 > len(data) {
		return true
	}
	return data[base+17] == 'f'
}

// fixedTableEntries returns the in-use entries of a table read in the fixed layout.
func fixedTableEntries(data []byte, subsections []fixedSubsection, limits Limits, totalEntriesSeen *int) ([]sectionEntry, error) {
	// In table order, an object number once: PHP takes an object from the first subsection that
	// lists it.
	decided := make(map[int]bool)
	var entries []sectionEntry
	for _, subsection := range subsections {
		for i := int64(0); i < subsection.entryCount; i++ {
			at := subsection.position + int(i*20)
			// Fewer than 20 bytes left: PHP finds no entry from here on.
			if at+20 > len(data) {
				break
			}
			line := data[at : at+20]
			*totalEntriesSeen++
			if *totalEntriesSeen > limits.MaxXrefEntries {
				return nil, fmt.Errorf("%w: cross-reference entry count exceeds maximum (%d)", ErrObjectCountExceeded, limits.MaxXrefEntries)
			}
			objectNumber, ok := objectNumberInRange(subsection.startObject + i)
			if !ok {
				continue
			}
			if decided[objectNumber] {
				continue
			}
			decided[objectNumber] = true
			// PHP treats every entry as in use unless its flag byte is "f".
			if line[17] == 'f' {
				continue
			}
			offsetText := string(line[0:10])
			generationText := string(line[11:16])
			generation := phpIntPrefix(generationText)
			if generation < 0 || generation > math.MaxUint16 {
				generation = 0
			}
			entries = append(entries, sectionEntry{
				objectNumber: objectNumber,
				entry: xrefEntry{
					offset:     entryOffset(phpIntPrefix(offsetText), len(data)),
					generation: int(generation),
				},
			})
		}
	}
	return entries, nil
}

// objectNumberInRange is an object number as this port stores it, or false when it is out of the
// range of one (that of a u32, as in the other port).
func objectNumberInRange(n int64) (int, bool) {
	if n < 0 || n > math.MaxUint32 {
		return 0, false
	}
	return int(n), true
}

// entryOffset is the position an entry's offset field names: negative ones count from the end of
// the document.
func entryOffset(offset int64, dataLen int) int {
	if offset >= 0 && offset <= int64(maxInt) {
		return int(offset)
	}
	return saturatingAdd(dataLen, int(offset))
}

// readLineXrefTable reads a xref table line by line, for tables whose lines are not 20 bytes
// long (LineReader in PHP), and its trailer.
func readLineXrefTable(p *Parser, startPos int, totalEntriesSeen *int, trailerScan *scanMemo) (*xrefSection, *xrefFailure) {
	data := p.data
	// The table ends at the next "trailer" keyword, wherever it is.
	relTrailer, found := trailerScan.find(data, startPos, []byte("trailer"))
	if !found {
		return nil, xrefError(xrefMsg(`unexpected end of cross reference: "trailer" keyword not found`))
	}

	xrefText := data[startPos:relTrailer]
	// The table is read line by line, after the search for its end.
	p.cover(len(xrefText))
	// The line endings in the first 100 bytes decide how the table is split into lines.
	endings := lineEndings(xrefText[:min(len(xrefText), 100)])
	if len(endings) == 0 {
		return nil, xrefError(xrefMsg("no data found in cross-reference"))
	}
	var onlyEnding []byte
	if len(endings) == 1 {
		onlyEnding = endings[0]
	}

	currentObject := int64(0)
	var entries []sectionEntry
	for _, line := range splitLines(xrefText, onlyEnding) {
		line = phpTrim(line)
		if len(line) == 0 {
			continue
		}
		pieces := bytes.Split(line, []byte(" "))
		switch {
		// A subsection header: only its first number matters.
		case len(pieces) == 2:
			currentObject = phpIntPrefix(string(pieces[0]))
		case len(pieces) == 3 && string(pieces[2]) == "n":
			*totalEntriesSeen++
			if *totalEntriesSeen > p.limits.MaxXrefEntries {
				return nil, xrefError(fmt.Errorf("%w: cross-reference entry count exceeds maximum (%d)", ErrObjectCountExceeded, p.limits.MaxXrefEntries))
			}
			if objectNumber, ok := objectNumberInRange(currentObject); ok {
				generation := phpIntPrefix(string(pieces[1]))
				if generation < 0 || generation > math.MaxUint16 {
					generation = 0
				}
				entries = append(entries, sectionEntry{
					objectNumber: objectNumber,
					entry: xrefEntry{
						offset:     entryOffset(phpIntPrefix(string(pieces[0])), len(data)),
						generation: int(generation),
					},
				})
			}
			if currentObject < math.MaxInt64 {
				currentObject++
			}
		case len(pieces) == 3 && string(pieces[2]) == "f":
			if currentObject < math.MaxInt64 {
				currentObject++
			}
		default:
			return nil, xrefError(xrefMsg("unexpected data in xref table: '%s'", string(line)))
		}
	}

	trailer, failure := parseTrailerDict(p, relTrailer)
	if failure != nil {
		return nil, failure
	}
	return &xrefSection{trailer: trailer, entries: entries}, nil
}

// lineEndings returns the kinds of line ending in text, in the order
// preg_match_all("/(\r\n|\n|\r)/") finds them.
func lineEndings(text []byte) [][]byte {
	var endings [][]byte
	for at := 0; at < len(text); {
		var ending []byte
		switch text[at] {
		case '\r':
			if at+1 < len(text) && text[at+1] == '\n' {
				ending = []byte("\r\n")
			} else {
				ending = []byte("\r")
			}
		case '\n':
			ending = []byte("\n")
		default:
			at++
			continue
		}
		known := false
		for _, e := range endings {
			if bytes.Equal(e, ending) {
				known = true
				break
			}
		}
		if !known {
			endings = append(endings, ending)
		}
		at += len(ending)
	}
	return endings
}

// splitLines splits text into lines on every kind of line ending, dropping empty lines. With
// only, it splits on that sequence alone and keeps empty lines, as explode() does in PHP.
func splitLines(text []byte, only []byte) [][]byte {
	var lines [][]byte
	start := 0
	for i := 0; i < len(text); {
		endingLen := 0
		if only != nil {
			if bytes.HasPrefix(text[i:], only) {
				endingLen = len(only)
			}
		} else {
			switch text[i] {
			case '\r':
				endingLen = 1
				if i+1 < len(text) && text[i+1] == '\n' {
					endingLen = 2
				}
			case '\n':
				endingLen = 1
			}
		}
		if endingLen == 0 {
			i++
			continue
		}
		lines = append(lines, text[start:i])
		i += endingLen
		start = i
	}
	lines = append(lines, text[start:])
	if only == nil {
		kept := lines[:0]
		for _, line := range lines {
			if len(line) > 0 {
				kept = append(kept, line)
			}
		}
		lines = kept
	}
	return lines
}

// phpTrim is PHP's trim().
func phpTrim(b []byte) []byte {
	return bytes.Trim(b, " \t\n\r\x00\x0b")
}

// parseTrailerDict reads the `trailer` keyword and the trailer dictionary
// (AbstractReader::readTrailer in PHP). The bytes the reading went over count towards the bytes
// the document may cover, wherever the trailer was found and whatever came of it: the caller
// checks the limit when this returns.
func parseTrailerDict(p *Parser, pos int) (*Dictionary, *xrefFailure) {
	tok := &tokenizer{reader: newByteReader(p.data), scans: p.newScanMemo(), parser: p}
	tok.reader.seek(pos)
	dict, failure := readTrailerDict(p, tok)
	p.cover(tok.reader.pos - pos)
	return dict, failure
}

func readTrailerDict(p *Parser, tok *tokenizer) (*Dictionary, *xrefFailure) {
	unexpectedEnd := func(what string) *xrefFailure {
		return xrefError(xrefMsg("unexpected end of cross reference: %s", what))
	}
	keyword, ok := tok.nextToken()
	if !ok {
		return nil, unexpectedEnd(`"trailer" keyword expected, got an invalid object type`)
	}
	if keyword != "trailer" {
		if len(keyword) == 1 && strings.ContainsRune("()<>[]{}/", rune(keyword[0])) {
			return nil, unexpectedEnd(`"trailer" keyword expected, got an invalid object type`)
		}
		return nil, unexpectedEnd(fmt.Sprintf(`"trailer" keyword expected, got: %s`, keyword))
	}

	count := 0
	trailer, ok, err := readValue(tok, p.limits, noLength, 0, &count)
	if err != nil {
		if isTypeError(err) {
			return nil, unexpectedEnd("trailer not found")
		}
		return nil, xrefError(err)
	}
	if dict, isDict := trailer.(*Dictionary); ok && isDict {
		return dict, nil
	}
	// A type error, the data ending inside the dictionary included.
	return nil, unexpectedEnd("trailer not found")
}

// parseXrefStream parses a PDF 1.5+ /Type /XRef cross-reference stream.
//
// /Size and the counts in /Index are upper bounds: the entries stop where the data does.
func parseXrefStream(dict *Dictionary, rawStream []byte, p *Parser, totalEntriesSeen *int) (*xrefSection, error) {
	decoded, err := decodeStreamFilters(rawStream, dict, p.limits, &p.decodedBytes, decodeCost{p: p})
	if err != nil {
		return nil, err
	}
	// The stream's own bytes were covered once, with the span of its object: the reading of
	// the head. Its decoder charged what it read on top.
	if err := p.checkReadCost(); err != nil {
		return nil, err
	}

	wValue, has := dict.Lookup("W")
	if !has {
		return nil, xrefMsg("missing /W array in xref stream")
	}
	wArr, err := asArray(wValue)
	if err != nil {
		return nil, err
	}
	if len(wArr.Items) != 3 {
		return nil, xrefMsg("/W array in xref stream must have exactly 3 entries")
	}
	var w [3]int
	for i, item := range wArr.Items {
		v, err := asI64Err(item)
		if err != nil {
			return nil, err
		}
		if v < 0 || v > 8 {
			return nil, xrefMsg("invalid /W field width %d in xref stream", v)
		}
		w[i] = int(v)
	}
	rowSize := w[0] + w[1] + w[2]
	if rowSize == 0 {
		return nil, xrefMsg("xref stream /W widths sum to zero")
	}

	type indexPair struct {
		start int
		count int
	}
	var indexPairs []indexPair
	if indexValue, has := dict.Lookup("Index"); has {
		arr, err := asArray(indexValue)
		if err != nil {
			return nil, err
		}
		if len(arr.Items)%2 != 0 {
			return nil, xrefMsg("/Index array in xref stream must have an even number of integers")
		}
		for i := 0; i+1 < len(arr.Items); i += 2 {
			startValue, err := asI64Err(arr.Items[i])
			if err != nil {
				return nil, err
			}
			countValue, err := asI64Err(arr.Items[i+1])
			if err != nil {
				return nil, err
			}
			start, okStart := objectNumberInRange(startValue)
			if !okStart {
				return nil, xrefMsg("invalid /Index start in xref stream")
			}
			if countValue < 0 {
				return nil, xrefMsg("invalid /Index count in xref stream")
			}
			indexPairs = append(indexPairs, indexPair{start: start, count: int(min(countValue, int64(maxInt)))})
		}
	} else {
		// Without /Index the stream describes objects 0 to /Size - 1.
		sizeValue, has := dict.Lookup("Size")
		if !has {
			return nil, xrefMsg("missing /Size in xref stream")
		}
		declared, err := asI64Err(sizeValue)
		if err != nil {
			return nil, err
		}
		if declared < 0 {
			return nil, xrefMsg("invalid /Size in xref stream")
		}
		indexPairs = []indexPair{{start: 0, count: int(min(declared, int64(maxInt)))}}
	}

	var entries []sectionEntry
	cursor := 0
	for _, pair := range indexPairs {
		for i := range pair.count {
			if cursor+rowSize > len(decoded) {
				return nil, xrefMsg("xref stream data truncated before end of /Index")
			}
			row := decoded[cursor : cursor+rowSize]
			cursor += rowSize
			*totalEntriesSeen++
			if *totalEntriesSeen > p.limits.MaxXrefEntries {
				return nil, fmt.Errorf("%w: cross-reference entry count exceeds maximum (%d)", ErrObjectCountExceeded, p.limits.MaxXrefEntries)
			}
			objectNumber, okNumber := objectNumberInRange(int64(pair.start) + int64(i))
			if !okNumber {
				continue
			}

			field1 := uint64(1)
			if w[0] > 0 {
				field1 = readBEUint(row[:w[0]])
			}
			field2 := readBEUint(row[w[0] : w[0]+w[1]])
			field3 := readBEUint(row[w[0]+w[1]:])

			switch field1 {
			case 1:
				if field2 <= uint64(maxInt) {
					entries = append(entries, sectionEntry{objectNumber: objectNumber, entry: xrefEntry{
						offset:     int(field2),
						generation: int(min(field3, math.MaxUint16)),
					}})
				}
			case 2:
				if field2 <= math.MaxUint32 && field3 <= math.MaxUint32 {
					entries = append(entries, sectionEntry{objectNumber: objectNumber, entry: xrefEntry{
						compressed:   true,
						objectStream: int(field2),
						index:        int(field3),
					}})
				}
			}
			// Type 0 is free; per PDF 32000-1 7.5.8.3, unknown entry types are treated as null/free.
		}
	}

	return &xrefSection{trailer: dict, entries: entries}, nil
}

func readBEUint(b []byte) uint64 {
	var value uint64
	for _, c := range b {
		value = value<<8 | uint64(c)
	}
	return value
}

// saturatingAdd adds with a result that stays inside [0, maxInt].
func saturatingAdd(a, b int) int {
	if b > 0 && a > maxInt-b {
		return maxInt
	}
	if b < 0 && a < -b {
		return math.MinInt
	}
	return a + b
}

// saturatingMul multiplies non-negative values with a result that stays at most maxInt.
func saturatingMul(a, b int64) int {
	if a > 0 && b > 0 && a > int64(maxInt)/b {
		return maxInt
	}
	product := a * b
	if product < 0 {
		return maxInt
	}
	return int(product)
}

// phpIntPrefix reads a number as PHP's (int) cast does: the leading integer part, or 0 when
// there is none.
func phpIntPrefix(text string) int64 {
	text = strings.TrimLeft(text, " \t\n\r\x00\x0b")
	negative := strings.HasPrefix(text, "-")
	digits := strings.TrimPrefix(text, "+")
	digits = strings.TrimPrefix(digits, "-")
	end := 0
	for end < len(digits) && digits[end] >= '0' && digits[end] <= '9' {
		end++
	}
	if end == 0 {
		return 0
	}
	var value int64
	for i := range end {
		value = value*10 + int64(digits[i]-'0')
	}
	if negative {
		return -value
	}
	return value
}
