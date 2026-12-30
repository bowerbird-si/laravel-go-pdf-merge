package pdfmerge

import (
	"bytes"
	"compress/flate"
	"compress/zlib"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
)

// DecodeFlate decompresses a PDF FlateDecode stream with a strict maximum output size.
//
// PHP equivalent: setasign\Fpdi\PdfParser\Filter\Flate::decode().
func DecodeFlate(data []byte, maxBytes int64) ([]byte, error) {
	return decodeFlateCounted(data, maxBytes, nil, nil)
}

// tally adds to a count what a decoder made.
func tally(produced *int64, bytes int) {
	if produced != nil {
		*produced += int64(bytes)
	}
}

// decodeFlateCounted is [DecodeFlate], adding to produced what each attempt decodes before it
// ends, also when it fails: a decoder that fails after making its output costs the same as one
// that does not.
func decodeFlateCounted(data []byte, maxBytes int64, produced *int64, parser *Parser) ([]byte, error) {
	if maxBytes <= 0 {
		maxBytes = DefaultLimits().MaxDecompressedBytes
	}
	if len(data) == 0 {
		return []byte{}, nil
	}

	// 1. A zlib stream (RFC 1950), read to its end: a truncated or damaged one fails.
	if zr, err := zlib.NewReader(bytes.NewReader(data)); err == nil {
		var producedHere int64
		out, readErr := readBounded(zr, maxBytes, &producedHere)
		if produced != nil {
			*produced += producedHere
		}
		_ = zr.Close()
		// A checksum error occurs after the complete DEFLATE payload. For an
		// empty payload both raw fallbacks also return the empty byte string.
		if errors.Is(readErr, zlib.ErrChecksum) && producedHere == 0 {
			return []byte{}, nil
		}
		if readErr == nil {
			return out, nil
		}
		if errors.Is(readErr, ErrDecompressedSizeExceeded) {
			return nil, readErr
		}
	}

	// 2. FPDI puts a gzip header in front of the data. Its last two bytes are the zlib header
	// of the data, so what follows is read as a deflate stream, and whatever was decoded before
	// an error is kept: a stream without its checksum yields its content this way.
	if len(data) > 2 {
		if parser != nil {
			if err := parser.chargeRepeated(len(data)); err != nil {
				return nil, err
			}
			if err := parser.chargeCovered(len(data)); err != nil {
				return nil, err
			}
		}
		out, readErr := readPartial(flate.NewReader(bytes.NewReader(data[2:])), maxBytes, produced)
		if errors.Is(readErr, ErrDecompressedSizeExceeded) {
			return nil, readErr
		}
		if readErr == nil && len(out) > 0 {
			return out, nil
		}

		// 3. The same deflate stream, this time complete (FPDI's gzinflate()).
		if parser != nil {
			if err := parser.chargeRepeated(len(data)); err != nil {
				return nil, err
			}
			if err := parser.chargeCovered(len(data)); err != nil {
				return nil, err
			}
		}
		fr := flate.NewReader(bytes.NewReader(data[2:]))
		out, readErr = readBounded(fr, maxBytes, produced)
		_ = fr.Close()
		if readErr == nil {
			return out, nil
		}
		if errors.Is(readErr, ErrDecompressedSizeExceeded) {
			return nil, readErr
		}
	}

	return nil, fmt.Errorf("%w: error while decompressing FlateDecode stream", ErrFilterDecode)
}

// readPartial reads what the decoder gives before it fails or runs out of input; only the size
// limit is an error. What it read is added to produced.
func readPartial(r io.Reader, maxBytes int64, produced *int64) ([]byte, error) {
	var buf bytes.Buffer
	limited := io.LimitReader(r, maxBytes+1)
	_, _ = buf.ReadFrom(limited)
	tally(produced, buf.Len())
	if int64(buf.Len()) > maxBytes {
		return nil, fmt.Errorf("%w: exceeded %d bytes", ErrDecompressedSizeExceeded, maxBytes)
	}
	return buf.Bytes(), nil
}

// readBounded reads a whole stream. What it read before an error is added to produced with the
// rest.
func readBounded(r io.Reader, maxBytes int64, produced *int64) ([]byte, error) {
	var buf bytes.Buffer
	limited := io.LimitReader(r, maxBytes+1)
	_, err := buf.ReadFrom(limited)
	tally(produced, buf.Len())
	if int64(buf.Len()) > maxBytes {
		return nil, fmt.Errorf("%w: exceeded %d bytes", ErrDecompressedSizeExceeded, maxBytes)
	}
	if err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

// DecodeLZW decompresses a PDF LZWDecode stream (MSB-first variable-width 9..12-bit codes)
// with EarlyChange enabled (the PDF default) and a strict maximum output size.
//
// PHP equivalent: setasign\Fpdi\PdfParser\Filter\Lzw::decode().
func DecodeLZW(data []byte, maxBytes int64) ([]byte, error) {
	return decodeLZWCounted(data, true, maxBytes, nil)
}

// decodeLZWCounted is [DecodeLZW], adding to produced what it decodes, also when a code stops it.
func decodeLZWCounted(data []byte, earlyChange bool, maxBytes int64, produced *int64) ([]byte, error) {
	if maxBytes <= 0 {
		maxBytes = DefaultLimits().MaxDecompressedBytes
	}
	if len(data) == 0 {
		return []byte{}, nil
	}
	if len(data) >= 2 && data[0] == 0x00 && data[1] == 0x01 {
		return nil, fmt.Errorf("%w: unsupported LZW flavour", ErrFilterDecode)
	}

	// The dictionary as PHP's Lzw keeps it, without a buffer per entry: an entry above the first
	// 258 is the entry `prefix` followed by the byte `suffix`, and `first` is its first byte.
	const (
		clearCode    = 256
		endCode      = 257
		firstFree    = 258
		maxTableSize = 4096
	)
	var prefix [maxTableSize]uint16
	var suffix, first [maxTableSize]byte
	for i := range 256 {
		suffix[i], first[i] = byte(i), byte(i)
	}
	tableLen := firstFree
	earlyOffset := 0
	if earlyChange {
		earlyOffset = 1
	}

	bitsToGet := uint32(9)
	bytePos := 0
	nextData := uint32(0)
	nextBits := uint32(0)
	prevCode := -1
	out := []byte{}
	var entry [maxTableSize]byte
	// writeEntry writes the entry of code, with one more byte behind it when asked for, into entry
	// from its end, and says where the entry starts.
	writeEntry := func(code int, extra byte, withExtra bool) int {
		n := len(entry)
		if withExtra {
			n--
			entry[n] = extra
		}
		c := code
		for ; c >= firstFree; c = int(prefix[c]) {
			n--
			entry[n] = suffix[c]
		}
		n--
		entry[n] = suffix[c]
		return n
	}
	// addEntry puts the entry `prevCode` followed by `lead` into the dictionary and says whether
	// it went in.
	addEntry := func(lead byte) bool {
		if tableLen == maxTableSize {
			return false
		}
		prefix[tableLen], suffix[tableLen] = uint16(prevCode), lead
		first[tableLen] = first[prevCode]
		tableLen++
		switch tableLen {
		case 512 - earlyOffset:
			bitsToGet = 10
		case 1024 - earlyOffset:
			bitsToGet = 11
		case 2048 - earlyOffset:
			bitsToGet = 12
		}
		return true
	}

	for {
		code, ok := nextLZWCode(data, &bytePos, &nextData, &nextBits, bitsToGet)
		if !ok || code == endCode {
			break
		}
		if code == clearCode {
			// A clear code drops every entry above the first 258.
			tableLen = firstFree
			bitsToGet = 9
			prevCode = -1
			continue
		}

		var start int
		switch {
		case prevCode < 0:
			if code >= tableLen {
				return nil, fmt.Errorf("%w: invalid initial LZW code %d", ErrFilterDecode, code)
			}
			start = writeEntry(code, 0, false)
		case code < tableLen:
			addEntry(first[code])
			start = writeEntry(code, 0, false)
		case code == tableLen:
			// The entry the decoder gives this code next: the previous entry and its first byte.
			start = writeEntry(prevCode, first[prevCode], true)
			addEntry(first[prevCode])
		default:
			return nil, fmt.Errorf("%w: out-of-range LZW code %d (table size %d)", ErrFilterDecode, code, tableLen)
		}

		if int64(len(out))+int64(len(entry)-start) > maxBytes {
			return nil, fmt.Errorf("%w: LZW stream exceeded %d bytes", ErrDecompressedSizeExceeded, maxBytes)
		}
		out = append(out, entry[start:]...)
		tally(produced, len(entry)-start)
		prevCode = code
	}
	return out, nil
}

// nextLZWCode reads the next code as PHP does: two bytes at a time, and a byte missing at the very
// end reads as zero.
func nextLZWCode(data []byte, bytePos *int, nextData, nextBits *uint32, bitsToGet uint32) (int, bool) {
	if *bytePos >= len(data) {
		return 0, false
	}
	*nextData = (*nextData << 8) | uint32(data[*bytePos])
	*bytePos++
	*nextBits += 8
	if *nextBits < bitsToGet {
		next := byte(0)
		if *bytePos < len(data) {
			next = data[*bytePos]
		}
		*bytePos++
		*nextData = (*nextData << 8) | uint32(next)
		*nextBits += 8
	}
	code := (*nextData >> (*nextBits - bitsToGet)) & ((1 << bitsToGet) - 1)
	*nextBits -= bitsToGet
	*nextData &= (1 << *nextBits) - 1
	return int(code), true
}

// DecodeASCII85 decodes a PDF ASCII85Decode stream with a strict maximum output size.
//
// PHP equivalent: setasign\Fpdi\PdfParser\Filter\Ascii85::decode().
func DecodeASCII85(data []byte, maxBytes int64) ([]byte, error) {
	return decodeASCII85Counted(data, maxBytes, nil)
}

// decodeASCII85Counted is [DecodeASCII85], adding to produced what it decodes, also when a
// character stops it.
func decodeASCII85Counted(data []byte, maxBytes int64, produced *int64) ([]byte, error) {
	if maxBytes <= 0 {
		maxBytes = DefaultLimits().MaxDecompressedBytes
	}

	// Strip ASCII whitespace first, matching FPDI's preg_replace('/\s/', '', $data).
	clean := make([]byte, 0, len(data))
	for _, b := range data {
		if b == ' ' || b == '\t' || b == '\n' || b == '\r' || b == '\f' || b == '\v' {
			continue
		}
		clean = append(clean, b)
	}

	var out []byte
	var tuple [5]uint64
	state := 0

	appendBytes := func(bs ...byte) error {
		if int64(len(out))+int64(len(bs)) > maxBytes {
			return fmt.Errorf("%w: ASCII85 stream exceeded %d bytes", ErrDecompressedSizeExceeded, maxBytes)
		}
		out = append(out, bs...)
		return nil
	}
	// fail answers an error with what was decoded so far counted.
	fail := func(err error) ([]byte, error) {
		tally(produced, len(out))
		return nil, err
	}

	for i := 0; i < len(clean); i++ {
		ch := clean[i]
		// Optional start marker "<~".
		if i == 0 && ch == '<' && i+1 < len(clean) && clean[i+1] == '~' {
			i++
			continue
		}
		// End marker "~>".
		if ch == '~' && i+1 < len(clean) && clean[i+1] == '>' {
			break
		}
		if ch == 'z' && state == 0 {
			if err := appendBytes(0, 0, 0, 0); err != nil {
				return fail(err)
			}
			continue
		}
		if ch < '!' || ch > 'u' {
			return fail(fmt.Errorf("%w: illegal character 0x%02x in ASCII85 stream", ErrFilterDecode, ch))
		}
		tuple[state] = uint64(ch - '!')
		state++
		if state == 5 {
			state = 0
			var r uint64
			for j := 0; j < 5; j++ {
				r = r*85 + tuple[j]
			}
			if r > 0xFFFFFFFF {
				return fail(fmt.Errorf("%w: ASCII85 tuple overflow", ErrFilterDecode))
			}
			if err := appendBytes(byte(r>>24), byte(r>>16), byte(r>>8), byte(r)); err != nil {
				return fail(err)
			}
		}
	}

	switch state {
	case 0:
		// complete
	case 1:
		return fail(fmt.Errorf("%w: illegal trailing length (1) in ASCII85 stream", ErrFilterDecode))
	case 2:
		r := tuple[0]*85*85*85*85 + (tuple[1]+1)*85*85*85
		if err := appendBytes(byte(r >> 24)); err != nil {
			return fail(err)
		}
	case 3:
		r := tuple[0]*85*85*85*85 + tuple[1]*85*85*85 + (tuple[2]+1)*85*85
		if err := appendBytes(byte(r>>24), byte(r>>16)); err != nil {
			return fail(err)
		}
	case 4:
		r := tuple[0]*85*85*85*85 + tuple[1]*85*85*85 + tuple[2]*85*85 + (tuple[3]+1)*85
		if err := appendBytes(byte(r>>24), byte(r>>16), byte(r>>8)); err != nil {
			return fail(err)
		}
	}

	if out == nil {
		return []byte{}, nil
	}
	return out, nil
}

// DecodeASCIIHex decodes a PDF ASCIIHexDecode stream up to the '>' EOD marker.
//
// PHP equivalent: setasign\Fpdi\PdfParser\Filter\AsciiHex::decode().
func DecodeASCIIHex(data []byte, maxBytes int64) ([]byte, error) {
	return decodeASCIIHexCounted(data, maxBytes, nil)
}

// decodeASCIIHexCounted is [DecodeASCIIHex], adding to produced what it would decode, also when
// the size limit stops it.
func decodeASCIIHexCounted(data []byte, maxBytes int64, produced *int64) ([]byte, error) {
	if maxBytes <= 0 {
		maxBytes = DefaultLimits().MaxDecompressedBytes
	}
	clean := make([]byte, 0, len(data))
	for _, b := range data {
		if b == '>' {
			break
		}
		if _, ok := fromHexDigit(b); ok {
			clean = append(clean, b)
		}
	}
	if len(clean)%2 == 1 {
		clean = append(clean, '0')
	}
	outLen := int64(len(clean) / 2)
	if outLen > maxBytes {
		tally(produced, int(min(outLen, maxBytes)))
		return nil, fmt.Errorf("%w: ASCIIHex stream exceeded %d bytes", ErrDecompressedSizeExceeded, maxBytes)
	}
	out := make([]byte, outLen)
	if _, err := hex.Decode(out, clean); err != nil {
		return nil, fmt.Errorf("%w: %v", ErrFilterDecode, err)
	}
	tally(produced, len(out))
	return out, nil
}

// EncodeASCIIHex encodes raw bytes into lowercase ASCII hexadecimal representation.
// If leaveEOD is false, the PDF EOD marker '>' is appended.
//
// PHP equivalent: setasign\Fpdi\PdfParser\Filter\AsciiHex::encode().
func EncodeASCIIHex(data []byte, leaveEOD bool) []byte {
	n := hex.EncodedLen(len(data))
	extra := 1
	if leaveEOD {
		extra = 0
	}
	out := make([]byte, n+extra)
	hex.Encode(out[:n], data)
	if !leaveEOD {
		out[n] = '>'
	}
	return out
}

// ApplyPredictor reverses TIFF Predictor 2 or PNG predictors (10..15) per ISO 32000-1 §7.4.4.4.
func ApplyPredictor(data []byte, predictor, colors, bitsPerComponent, columns int, maxBytes int64) ([]byte, error) {
	return applyPredictorCounted(data, predictor, colors, bitsPerComponent, columns, maxBytes, nil)
}

// applyPredictorCounted is [ApplyPredictor], adding to produced the rows it makes, also when one
// stops it.
func applyPredictorCounted(data []byte, predictor, colors, bitsPerComponent, columns int, maxBytes int64, produced *int64) ([]byte, error) {
	if predictor == 1 {
		return data, nil
	}
	if maxBytes <= 0 {
		maxBytes = DefaultLimits().MaxDecompressedBytes
	}
	if colors < 1 || colors > 64 || columns < 1 || columns > 1<<24 {
		return nil, fmt.Errorf("%w: invalid predictor parameters (colors=%d columns=%d)", ErrFilterDecode, colors, columns)
	}
	if bitsPerComponent != 1 && bitsPerComponent != 2 && bitsPerComponent != 4 && bitsPerComponent != 8 && bitsPerComponent != 16 {
		return nil, fmt.Errorf("%w: unsupported BitsPerComponent %d", ErrFilterDecode, bitsPerComponent)
	}

	rowBits := int64(columns) * int64(colors) * int64(bitsPerComponent)
	rowBytes64 := (rowBits + 7) / 8
	if rowBytes64 <= 0 || rowBytes64 > maxBytes {
		return nil, fmt.Errorf("%w: invalid predictor row width %d", ErrFilterDecode, rowBytes64)
	}
	rowBytes := int(rowBytes64)
	bpp := (colors*bitsPerComponent + 7) / 8
	if bpp < 1 {
		bpp = 1
	}

	if predictor == 2 {
		// TIFF Predictor 2: horizontal differencing.
		if bitsPerComponent != 8 && bitsPerComponent != 16 {
			return nil, fmt.Errorf("%w: TIFF predictor with %d bits per component not supported", ErrFilterDecode, bitsPerComponent)
		}
		if int64(len(data)) > maxBytes {
			return nil, fmt.Errorf("%w: predictor output exceeds %d bytes", ErrDecompressedSizeExceeded, maxBytes)
		}
		out := make([]byte, len(data))
		copy(out, data)
		for rowStart := 0; rowStart < len(out); rowStart += rowBytes {
			rowEnd := rowStart + rowBytes
			if rowEnd > len(out) {
				rowEnd = len(out)
			}
			row := out[rowStart:rowEnd]
			if bitsPerComponent == 8 {
				for i := colors; i < len(row); i++ {
					row[i] = byte(uint16(row[i]) + uint16(row[i-colors]))
				}
			} else {
				stride := colors * 2
				for i := stride; i+1 < len(row); i += 2 {
					cur := uint16(row[i])<<8 | uint16(row[i+1])
					prev := uint16(row[i-stride])<<8 | uint16(row[i-stride+1])
					sum := cur + prev
					row[i] = byte(sum >> 8)
					row[i+1] = byte(sum)
				}
			}
		}
		return out, nil
	}

	if predictor < 10 || predictor > 15 {
		return nil, fmt.Errorf("%w: unsupported predictor %d", ErrUnsupportedFilter, predictor)
	}

	// PNG predictors (10..15): each row has a 1-byte filter type prefix followed by rowBytes bytes.
	stride := rowBytes + 1
	if len(data) == 0 {
		return []byte{}, nil
	}
	numRows := (len(data) + stride - 1) / stride
	if int64(numRows)*int64(rowBytes) > maxBytes {
		return nil, fmt.Errorf("%w: PNG predictor output exceeds %d bytes", ErrDecompressedSizeExceeded, maxBytes)
	}

	out := make([]byte, 0, numRows*rowBytes)
	prevRow := make([]byte, rowBytes)
	curRow := make([]byte, rowBytes)

	for pos := 0; pos < len(data); {
		filterType := data[pos]
		pos++
		avail := len(data) - pos
		if avail > rowBytes {
			avail = rowBytes
		}
		if avail == 0 {
			break
		}
		copy(curRow[:avail], data[pos:pos+avail])
		for i := avail; i < rowBytes; i++ {
			curRow[i] = 0
		}
		pos += avail

		switch filterType {
		case 0: // None
		case 1: // Sub
			for i := bpp; i < avail; i++ {
				curRow[i] = byte(uint16(curRow[i]) + uint16(curRow[i-bpp]))
			}
		case 2: // Up
			for i := range avail {
				curRow[i] = byte(uint16(curRow[i]) + uint16(prevRow[i]))
			}
		case 3: // Average
			for i := range avail {
				var left uint16
				if i >= bpp {
					left = uint16(curRow[i-bpp])
				}
				up := uint16(prevRow[i])
				curRow[i] = byte(uint16(curRow[i]) + (left+up)/2)
			}
		case 4: // Paeth
			for i := range avail {
				var a, c int
				if i >= bpp {
					a = int(curRow[i-bpp])
					c = int(prevRow[i-bpp])
				}
				b := int(prevRow[i])
				curRow[i] = byte(int(curRow[i]) + paethPredictor(a, b, c))
			}
		default:
			tally(produced, len(out))
			return nil, fmt.Errorf("%w: unknown PNG filter byte %d", ErrFilterDecode, filterType)
		}

		out = append(out, curRow[:avail]...)
		copy(prevRow, curRow)
	}

	return out, nil
}

func paethPredictor(a, b, c int) int {
	p := a + b - c
	pa := absInt(p - a)
	pb := absInt(p - b)
	pc := absInt(p - c)
	if pa <= pb && pa <= pc {
		return a
	}
	if pb <= pc {
		return b
	}
	return c
}

func absInt(x int) int {
	if x < 0 {
		return -x
	}
	return x
}

// decodeStreamFilters applies every filter declared in dict (/Filter and /DecodeParms) to raw
// (PdfStream::getUnfilteredStream in PHP).
//
// As in PHP, an indirect reference is neither resolved for /Filter nor for /DecodeParms: such an
// entry is skipped. Charges what the filters produce to decodedBytes, the count a parser keeps of
// everything it decoded in one document against Limits.MaxTotalDecompressedBytes: what a decoder
// made before it failed, and the bytes of a stream that has no filter and is copied as it is.
//
// Every filter also charges the bytes it reads to the bytes the document covered, before it runs
// and whatever it makes: the first one only when the raw bytes were read before.
func decodeStreamFilters(raw []byte, dict *Dictionary, limits Limits, decodedBytes *int64, cost decodeCost) ([]byte, error) {
	// The filters by position: FPDI skips an entry that is no name, but counts it when it pairs
	// the filters with their /DecodeParms.
	var filters []*Name
	switch f := dict.Get("Filter").(type) {
	case Null:
		return copyRawStream(raw, limits, decodedBytes)
	case Name:
		filters = []*Name{&f}
	case *Array:
		for _, item := range f.Items {
			if name, isName := item.(Name); isName {
				n := name
				filters = append(filters, &n)
			} else {
				filters = append(filters, nil)
			}
		}
	default:
		return copyRawStream(raw, limits, decodedBytes)
	}
	if len(filters) == 0 {
		return copyRawStream(raw, limits, decodedBytes)
	}

	var decodeParms []*Dictionary
	switch dp := dict.Get("DecodeParms").(type) {
	case *Dictionary:
		decodeParms = []*Dictionary{dp}
	case *Array:
		for _, item := range dp.Items {
			if d, isDict := item.(*Dictionary); isDict {
				decodeParms = append(decodeParms, d)
			} else {
				decodeParms = append(decodeParms, nil)
			}
		}
	}

	// The first filter reads raw; each later one the output of the one before. current is nil
	// until a filter produced something.
	var current []byte
	for idx, filter := range filters {
		if filter == nil {
			continue
		}
		var parm *Dictionary
		if idx < len(decodeParms) {
			parm = decodeParms[idx]
		}
		maxBytes := int64(limits.MaxDecompressedBytes)
		input := current
		if input == nil {
			input = raw
		}
		next := current
		produced := false
		// The `Crypt` filter leaves its bytes as they are and reads none. A filter charges what
		// it reads before it runs, so that a decoder that fails is counted too.
		if filter.Value != "Crypt" && cost.p != nil && (current != nil || cost.rawReadBefore) {
			if current == nil {
				if err := cost.p.chargeRepeated(len(input)); err != nil {
					return nil, err
				}
			}
			if err := cost.p.chargeCovered(len(input)); err != nil {
				return nil, err
			}
		}
		switch name := filter.Value; name {
		case "FlateDecode", "Fl":
			decoded, err := decodeFlateCounted(input, maxBytes, decodedBytes, cost.p)
			if err != nil {
				return nil, totalOrError(*decodedBytes, limits, err)
			}
			decoded, err = applyDecodeParms(decoded, parm, maxBytes, limits, decodedBytes)
			if err != nil {
				return nil, err
			}
			next, produced = decoded, true

		case "LZWDecode", "LZW":
			earlyChange := true
			if parm != nil {
				if v, has := parm.Lookup("EarlyChange"); has {
					if n, okNum := asI64(v); okNum && n == 0 {
						earlyChange = false
					}
				}
			}
			decoded, err := decodeLZWCounted(input, earlyChange, maxBytes, decodedBytes)
			if err != nil {
				return nil, totalOrError(*decodedBytes, limits, err)
			}
			decoded, err = applyDecodeParms(decoded, parm, maxBytes, limits, decodedBytes)
			if err != nil {
				return nil, err
			}
			next, produced = decoded, true

		case "ASCII85Decode", "A85":
			decoded, err := decodeASCII85Counted(input, maxBytes, decodedBytes)
			if err != nil {
				return nil, totalOrError(*decodedBytes, limits, err)
			}
			next, produced = decoded, true

		case "ASCIIHexDecode", "AHx":
			decoded, err := decodeASCIIHexCounted(input, maxBytes, decodedBytes)
			if err != nil {
				return nil, totalOrError(*decodedBytes, limits, err)
			}
			next, produced = decoded, true

		case "Crypt":
			// As FPDI 2.6.12 handles it: the data is left as it is unless the filter is
			// "Identity", which it reports as unsupported.
			if parm != nil {
				if v, has := parm.Lookup("Name"); has {
					if name, isName := v.(Name); isName && name.Value == "Identity" {
						return nil, fmt.Errorf("%w: Crypt filter \"Identity\" is not implemented", ErrUnsupportedFilter)
					}
				}
			}

		default:
			return nil, fmt.Errorf("%w: %s", ErrUnsupportedFilter, name)
		}
		// A stage counts with what it made, also when it failed.
		if err := checkDecodedTotal(*decodedBytes, limits); err != nil {
			return nil, err
		}
		if produced {
			current = next
		}
	}
	if current == nil {
		return bytes.Clone(raw), nil
	}
	return current, nil
}

// decodeCost is what decoding one stream adds to the bytes its document covered: the parser
// whose count that is, nil for a stream outside a document, and whether the raw bytes were read
// once before. The span of their object covered that read, so only a later one is charged.
type decodeCost struct {
	p             *Parser
	rawReadBefore bool
}

// copyRawStream is a stream without a filter as it is, charged to the document's total: it is
// copied as often as the content of pages names it.
func copyRawStream(raw []byte, limits Limits, decodedBytes *int64) ([]byte, error) {
	*decodedBytes += int64(len(raw))
	if err := checkDecodedTotal(*decodedBytes, limits); err != nil {
		return nil, err
	}
	return bytes.Clone(raw), nil
}

// checkDecodedTotal is the error for a document that decoded more than
// Limits.MaxTotalDecompressedBytes so far.
func checkDecodedTotal(decodedBytes int64, limits Limits) error {
	if decodedBytes > limits.MaxTotalDecompressedBytes {
		return fmt.Errorf("%w: decoded streams of this document exceed %d bytes in total", ErrDecompressedSizeExceeded, limits.MaxTotalDecompressedBytes)
	}
	return nil
}

// totalOrError is a decoder's own error, which a caller may pass over, unless what the document
// decoded so far passes the total: then that is the error.
func totalOrError(decodedBytes int64, limits Limits, err error) error {
	if errors.Is(err, ErrDecompressedSizeExceeded) {
		return err
	}
	if total := checkDecodedTotal(decodedBytes, limits); total != nil {
		return total
	}
	return err
}

// applyDecodeParms reverses the /Predictor of one /DecodeParms dictionary; the data is returned as
// it is when there is none. Charges what the predictor makes to decodedBytes, also when a row
// stops it.
func applyDecodeParms(data []byte, parm *Dictionary, maxBytes int64, limits Limits, decodedBytes *int64) ([]byte, error) {
	if parm == nil {
		return data, nil
	}
	intEntry := func(key string, fallback int64) int64 {
		if v, has := parm.Lookup(key); has {
			if n, ok := asI64(v); ok {
				return n
			}
		}
		return fallback
	}
	predictor := intEntry("Predictor", 1)
	if predictor <= 1 {
		return data, nil
	}
	colors := intEntry("Colors", 1)
	bitsPerComponent := intEntry("BitsPerComponent", 8)
	columns := intEntry("Columns", 1)
	if colors <= 0 || bitsPerComponent <= 0 || columns <= 0 {
		return nil, fmt.Errorf("%w: negative or zero DecodeParms values", ErrFilterDecode)
	}
	if colors > int64(maxInt) || bitsPerComponent > int64(maxInt) || columns > int64(maxInt) {
		return nil, fmt.Errorf("%w: invalid predictor parameters (colors=%d columns=%d)", ErrFilterDecode, colors, columns)
	}
	predicted, err := applyPredictorCounted(data, int(predictor), int(colors), int(bitsPerComponent), int(columns), maxBytes, decodedBytes)
	if err != nil {
		return nil, totalOrError(*decodedBytes, limits, err)
	}
	return predicted, nil
}
