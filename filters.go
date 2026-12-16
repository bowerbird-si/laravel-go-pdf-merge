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
	if maxBytes <= 0 {
		maxBytes = DefaultLimits().MaxDecompressedBytes
	}
	if len(data) == 0 {
		return []byte{}, nil
	}

	// Primary path: standard zlib stream (RFC 1950).
	if zr, err := zlib.NewReader(bytes.NewReader(data)); err == nil {
		out, readErr := readBounded(zr, maxBytes)
		closeErr := zr.Close()
		if readErr == nil && closeErr == nil {
			return out, nil
		}
		if errors.Is(readErr, ErrDecompressedSizeExceeded) {
			return nil, readErr
		}
		// Some real-world PDFs have a corrupt or missing Adler-32 trailer checksum;
		// if we got valid decompressed bytes before checksum mismatch on close, fall through
		// to raw deflate check.
	}

	// Fallback 1: strip 2-byte zlib header and inflate raw deflate stream (matching FPDI's gzinflate(substr($data, 2))).
	if len(data) > 2 {
		fr := flate.NewReader(bytes.NewReader(data[2:]))
		out, readErr := readBounded(fr, maxBytes)
		_ = fr.Close()
		if errors.Is(readErr, ErrDecompressedSizeExceeded) {
			return nil, readErr
		}
		if readErr == nil && len(out) > 0 {
			return out, nil
		}
	}

	// Fallback 2: raw deflate stream without zlib header.
	fr := flate.NewReader(bytes.NewReader(data))
	out, readErr := readBounded(fr, maxBytes)
	_ = fr.Close()
	if errors.Is(readErr, ErrDecompressedSizeExceeded) {
		return nil, readErr
	}
	if readErr == nil && len(out) > 0 {
		return out, nil
	}

	return nil, fmt.Errorf("%w: FlateDecode decompression failed", ErrFilterDecode)
}

func readBounded(r io.Reader, maxBytes int64) ([]byte, error) {
	var buf bytes.Buffer
	limited := io.LimitReader(r, maxBytes+1)
	_, err := buf.ReadFrom(limited)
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
	return decodeLZWWithEarlyChange(data, true, maxBytes)
}

func decodeLZWWithEarlyChange(data []byte, earlyChange bool, maxBytes int64) ([]byte, error) {
	if maxBytes <= 0 {
		maxBytes = DefaultLimits().MaxDecompressedBytes
	}
	if len(data) == 0 {
		return []byte{}, nil
	}
	if len(data) >= 2 && data[0] == 0x00 && data[1] == 0x01 {
		return nil, fmt.Errorf("%w: unsupported LZW flavour", ErrFilterDecode)
	}

	const (
		clearCode    = 256
		eodCode      = 257
		maxTableSize = 4096
	)

	table := make([][]byte, 258, maxTableSize)
	resetTable := func() {
		table = table[:258]
		for i := 0; i < 256; i++ {
			table[i] = []byte{byte(i)}
		}
		table[256] = nil
		table[257] = nil
	}
	resetTable()

	bitWidth := 9
	bytePos := 0
	bitBuf := uint32(0)
	bitCount := 0

	nextCode := func() (int, bool) {
		for bitCount < bitWidth {
			if bytePos >= len(data) {
				return eodCode, false
			}
			bitBuf = (bitBuf << 8) | uint32(data[bytePos])
			bytePos++
			bitCount += 8
		}
		shift := bitCount - bitWidth
		mask := uint32((1 << bitWidth) - 1)
		code := int((bitBuf >> shift) & mask)
		bitCount -= bitWidth
		return code, true
	}

	adjustWidth := func() {
		nextIdx := len(table)
		if earlyChange {
			nextIdx++
		}
		switch nextIdx {
		case 512:
			bitWidth = 10
		case 1024:
			bitWidth = 11
		case 2048:
			bitWidth = 12
		}
	}

	var out []byte
	prevCode := -1

	for {
		code, ok := nextCode()
		if !ok || code == eodCode {
			break
		}
		if code == clearCode {
			resetTable()
			bitWidth = 9
			prevCode = clearCode
			continue
		}

		var entry []byte
		if prevCode == -1 || prevCode == clearCode {
			if code < 0 || code >= len(table) || table[code] == nil {
				return nil, fmt.Errorf("%w: invalid initial LZW code %d", ErrFilterDecode, code)
			}
			entry = table[code]
		} else if code < len(table) && table[code] != nil {
			entry = table[code]
			if len(table) < maxTableSize {
				prev := table[prevCode]
				combined := make([]byte, len(prev)+1)
				copy(combined, prev)
				combined[len(prev)] = entry[0]
				table = append(table, combined)
				adjustWidth()
			}
		} else if code == len(table) && prevCode >= 0 && prevCode < len(table) && table[prevCode] != nil {
			prev := table[prevCode]
			entry = make([]byte, len(prev)+1)
			copy(entry, prev)
			entry[len(prev)] = prev[0]
			if len(table) < maxTableSize {
				table = append(table, entry)
				adjustWidth()
			}
		} else {
			return nil, fmt.Errorf("%w: invalid LZW code %d (table size %d)", ErrFilterDecode, code, len(table))
		}

		if int64(len(out))+int64(len(entry)) > maxBytes {
			return nil, fmt.Errorf("%w: LZW stream exceeded %d bytes", ErrDecompressedSizeExceeded, maxBytes)
		}
		out = append(out, entry...)
		prevCode = code
	}

	if out == nil {
		return []byte{}, nil
	}
	return out, nil
}

// DecodeASCII85 decodes a PDF ASCII85Decode stream with a strict maximum output size.
//
// PHP equivalent: setasign\Fpdi\PdfParser\Filter\Ascii85::decode().
func DecodeASCII85(data []byte, maxBytes int64) ([]byte, error) {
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
				return nil, err
			}
			continue
		}
		if ch < '!' || ch > 'u' {
			return nil, fmt.Errorf("%w: illegal character 0x%02x in ASCII85 stream", ErrFilterDecode, ch)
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
				return nil, fmt.Errorf("%w: ASCII85 tuple overflow", ErrFilterDecode)
			}
			if err := appendBytes(byte(r>>24), byte(r>>16), byte(r>>8), byte(r)); err != nil {
				return nil, err
			}
		}
	}

	switch state {
	case 0:
		// complete
	case 1:
		return nil, fmt.Errorf("%w: illegal trailing length (1) in ASCII85 stream", ErrFilterDecode)
	case 2:
		r := tuple[0]*85*85*85*85 + (tuple[1]+1)*85*85*85
		if err := appendBytes(byte(r >> 24)); err != nil {
			return nil, err
		}
	case 3:
		r := tuple[0]*85*85*85*85 + tuple[1]*85*85*85 + (tuple[2]+1)*85*85
		if err := appendBytes(byte(r>>24), byte(r>>16)); err != nil {
			return nil, err
		}
	case 4:
		r := tuple[0]*85*85*85*85 + tuple[1]*85*85*85 + tuple[2]*85*85 + (tuple[3]+1)*85
		if err := appendBytes(byte(r>>24), byte(r>>16), byte(r>>8)); err != nil {
			return nil, err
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
		return nil, fmt.Errorf("%w: ASCIIHex stream exceeded %d bytes", ErrDecompressedSizeExceeded, maxBytes)
	}
	out := make([]byte, outLen)
	if _, err := hex.Decode(out, clean); err != nil {
		return nil, fmt.Errorf("%w: %v", ErrFilterDecode, err)
	}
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
			for i := 0; i < avail; i++ {
				curRow[i] = byte(uint16(curRow[i]) + uint16(prevRow[i]))
			}
		case 3: // Average
			for i := 0; i < avail; i++ {
				var left uint16
				if i >= bpp {
					left = uint16(curRow[i-bpp])
				}
				up := uint16(prevRow[i])
				curRow[i] = byte(uint16(curRow[i]) + (left+up)/2)
			}
		case 4: // Paeth
			for i := 0; i < avail; i++ {
				var a, c int
				if i >= bpp {
					a = int(curRow[i-bpp])
					c = int(prevRow[i-bpp])
				}
				b := int(prevRow[i])
				curRow[i] = byte(int(curRow[i]) + paethPredictor(a, b, c))
			}
		default:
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

func decodeStream(raw []byte, dict *Dictionary, p *Parser, limits Limits, totalBudget *int64) ([]byte, error) {
	if dict == nil {
		return raw, nil
	}

	resolveVal := func(v Value) (Value, error) {
		if p == nil {
			return v, nil
		}
		return p.Resolve(v)
	}

	filterVal, err := resolveVal(dict.Get("Filter"))
	if err != nil {
		return nil, err
	}
	var filters []Name
	switch f := filterVal.(type) {
	case Null:
		return raw, nil
	case Name:
		filters = []Name{f}
	case *Array:
		if len(f.Items) > limits.MaxFilterChainLength {
			return nil, fmt.Errorf("%w: %d filters (limit %d)", ErrFilterChainExceeded, len(f.Items), limits.MaxFilterChainLength)
		}
		for _, item := range f.Items {
			rv, rerr := resolveVal(item)
			if rerr != nil {
				return nil, rerr
			}
			if name, ok := rv.(Name); ok {
				filters = append(filters, name)
			}
		}
	default:
		return raw, nil
	}

	if len(filters) == 0 {
		return raw, nil
	}

	var decodeParms []*Dictionary
	dpVal, err := resolveVal(dict.Get("DecodeParms"))
	if err != nil {
		return nil, err
	}
	switch dp := dpVal.(type) {
	case *Dictionary:
		decodeParms = []*Dictionary{dp}
	case *Array:
		for _, item := range dp.Items {
			rv, rerr := resolveVal(item)
			if rerr != nil {
				return nil, rerr
			}
			if d, ok := rv.(*Dictionary); ok {
				decodeParms = append(decodeParms, d)
			} else {
				decodeParms = append(decodeParms, nil)
			}
		}
	}

	current := raw
	for idx, filter := range filters {
		var dp *Dictionary
		if idx < len(decodeParms) {
			dp = decodeParms[idx]
		}

		maxAllowed := limits.MaxDecompressedBytes
		if totalBudget != nil {
			remaining := limits.MaxTotalDecompressedBytes - *totalBudget
			if remaining < 0 {
				return nil, fmt.Errorf("%w: document total decompressed byte limit (%d) exceeded", ErrDecompressedSizeExceeded, limits.MaxTotalDecompressedBytes)
			}
			if remaining < maxAllowed {
				maxAllowed = remaining
			}
		}

		name := filter.Unescape()
		switch name {
		case "FlateDecode", "Fl":
			decoded, derr := DecodeFlate(current, maxAllowed)
			if derr != nil {
				return nil, derr
			}
			decoded, derr = applyDecodeParmsPredictor(decoded, dp, p, maxAllowed)
			if derr != nil {
				return nil, derr
			}
			current = decoded

		case "LZWDecode", "LZW":
			earlyChange := true
			if dp != nil {
				if ecVal, ok := dp.Lookup("EarlyChange"); ok {
					if rv, rerr := resolveVal(ecVal); rerr == nil {
						if n, ok := NumericInt(rv); ok && n == 0 {
							earlyChange = false
						}
					}
				}
			}
			decoded, derr := decodeLZWWithEarlyChange(current, earlyChange, maxAllowed)
			if derr != nil {
				return nil, derr
			}
			decoded, derr = applyDecodeParmsPredictor(decoded, dp, p, maxAllowed)
			if derr != nil {
				return nil, derr
			}
			current = decoded

		case "ASCII85Decode", "A85":
			decoded, derr := DecodeASCII85(current, maxAllowed)
			if derr != nil {
				return nil, derr
			}
			current = decoded

		case "ASCIIHexDecode", "AHx":
			decoded, derr := DecodeASCIIHex(current, maxAllowed)
			if derr != nil {
				return nil, derr
			}
			current = decoded

		case "Crypt":
			if dp != nil {
				if nameVal, ok := dp.Lookup("Name"); ok {
					rv, rerr := resolveVal(nameVal)
					if rerr != nil {
						return nil, rerr
					}
					if n, ok := rv.(Name); ok && n.Unescape() != "Identity" {
						return nil, fmt.Errorf("%w: Crypt filter %q", ErrUnsupportedFilter, n.Unescape())
					}
				}
			}
			// Identity Crypt filter is a no-op.

		default:
			return nil, fmt.Errorf("%w: %q", ErrUnsupportedFilter, name)
		}

		if totalBudget != nil {
			*totalBudget += int64(len(current))
			if *totalBudget > limits.MaxTotalDecompressedBytes {
				return nil, fmt.Errorf("%w: document total decompressed byte limit (%d) exceeded", ErrDecompressedSizeExceeded, limits.MaxTotalDecompressedBytes)
			}
		}
	}

	return current, nil
}

func applyDecodeParmsPredictor(data []byte, dp *Dictionary, p *Parser, maxBytes int64) ([]byte, error) {
	if dp == nil {
		return data, nil
	}
	getInt := func(key string, def int) int {
		v, ok := dp.Lookup(key)
		if !ok {
			return def
		}
		if p != nil {
			if rv, err := p.Resolve(v); err == nil {
				v = rv
			}
		}
		if n, ok := NumericInt(v); ok {
			return int(n)
		}
		return def
	}
	predictor := getInt("Predictor", 1)
	if predictor == 1 {
		return data, nil
	}
	colors := getInt("Colors", 1)
	bpc := getInt("BitsPerComponent", 8)
	columns := getInt("Columns", 1)
	return ApplyPredictor(data, predictor, colors, bpc, columns, maxBytes)
}
