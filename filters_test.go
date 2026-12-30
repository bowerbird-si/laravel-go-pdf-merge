package pdfmerge

import (
	"bytes"
	"compress/flate"
	"compress/zlib"
	"errors"
	"testing"
)

func TestDecodeFlate(t *testing.T) {
	var empty bytes.Buffer
	writer := zlib.NewWriter(&empty)
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	damaged := empty.Bytes()
	damaged[len(damaged)-1] ^= 1
	if got, err := DecodeFlate(damaged, 1024); err != nil || len(got) != 0 {
		t.Fatalf("empty stream: %q, %v", got, err)
	}
	plain := []byte("BT /F1 12 Tf 72 720 Td (Hello Synthetic PDF) Tj ET")

	// Standard zlib stream.
	var zbuf bytes.Buffer
	zw := zlib.NewWriter(&zbuf)
	if _, err := zw.Write(plain); err != nil {
		t.Fatal(err)
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}

	got, err := DecodeFlate(zbuf.Bytes(), 1024)
	if err != nil {
		t.Fatalf("DecodeFlate zlib failed: %v", err)
	}
	if !bytes.Equal(got, plain) {
		t.Fatalf("got %q, want %q", got, plain)
	}

	// Raw deflate with 2-byte dummy header (FPDI fallback path).
	var fbuf bytes.Buffer
	fbuf.Write([]byte{0x78, 0x9c})
	fw, err := flate.NewWriter(&fbuf, flate.DefaultCompression)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := fw.Write(plain); err != nil {
		t.Fatal(err)
	}
	if err := fw.Close(); err != nil {
		t.Fatal(err)
	}
	got, err = DecodeFlate(fbuf.Bytes(), 1024)
	if err != nil {
		t.Fatalf("DecodeFlate raw fallback failed: %v", err)
	}
	if !bytes.Equal(got, plain) {
		t.Fatalf("fallback got %q, want %q", got, plain)
	}

	// Empty stream.
	got, err = DecodeFlate(nil, 1024)
	if err != nil || len(got) != 0 {
		t.Fatalf("empty FlateDecode: got (%q, %v)", got, err)
	}

	// Corrupt stream.
	if _, err := DecodeFlate([]byte("not-zlib-at-all"), 1024); !errors.Is(err, ErrFilterDecode) {
		t.Fatalf("expected ErrFilterDecode, got %v", err)
	}
}

func TestDecodeLZW(t *testing.T) {
	// Encode "ABABABAB" in PDF MSB-first LZW (EarlyChange=1).
	// Codes: 256 (clear), 'A'(65), 'B'(66), 258("AB"), 260("ABA"), 'B'(66), 257(EOD).
	encoded := encodeLZWMSB([]int{256, 'A', 'B', 258, 260, 'B', 257}, 9)
	got, err := DecodeLZW(encoded, 1024)
	if err != nil {
		t.Fatalf("DecodeLZW failed: %v", err)
	}
	if string(got) != "ABABABAB" {
		t.Fatalf("DecodeLZW got %q, want %q", got, "ABABABAB")
	}

	// Unsupported flavour 0x00 0x01.
	if _, err := DecodeLZW([]byte{0x00, 0x01, 0x02}, 1024); !errors.Is(err, ErrFilterDecode) {
		t.Fatalf("expected ErrFilterDecode for 00 01 flavour, got %v", err)
	}

	// Invalid out-of-range code.
	bad := encodeLZWMSB([]int{256, 300, 257}, 9)
	if _, err := DecodeLZW(bad, 1024); !errors.Is(err, ErrFilterDecode) {
		t.Fatalf("expected ErrFilterDecode for invalid LZW code, got %v", err)
	}
}

func encodeLZWMSB(codes []int, width int) []byte {
	var out []byte
	var buf uint32
	bits := 0
	for _, c := range codes {
		buf = (buf << width) | uint32(c)
		bits += width
		for bits >= 8 {
			bits -= 8
			out = append(out, byte(buf>>bits))
		}
	}
	if bits > 0 {
		out = append(out, byte(buf<<(8-bits)))
	}
	return out
}

func TestDecodeASCII85(t *testing.T) {
	cases := []struct {
		name string
		in   string
		want []byte
	}{
		{
			name: "standard-with-markers",
			in:   "<~87cURD]j7BEbo80~>",
			want: []byte("Hello world!"),
		},
		{
			name: "zero-shortcut",
			in:   "z~>",
			want: []byte{0, 0, 0, 0},
		},
		{
			name: "partial-2-bytes",
			in:   "9jqo^BlbD-BleB1DJ+*+F(f,q/0JhKF<GL>Cj@.4Gp$d7F!,L7@<6@)/0JDEF<G%<+EV:2F!,O<DJ+*.@<*K0@<6L(Df-\\0Ec5e;DffZ(EZee.Bl.9pF\"AGXBPCsi+DGm>@3BB/F*&OCAfu2/AKYi(DIb:@FD,*)+C]U=@3BN#EcYf8ATD3s@q?d$AftVqCh[NqF<G:8+EV:.+Cf>-FD5W8ARlolDIal(DId<j@<?3r@:F%a+D58'ATD4$Bl@l3De:,-DJs`8ARoFb/0JMK@qB4^F!,R<AKZ&-DfTqBG%G>uD.RTpAKYo'+CT/5+Cei#DII?(E,9)oF*2M7/c~>",
			want: []byte("Man is distinguished, not only by his reason, but by this singular passion from other animals, which is a lust of the mind, that by a perseverance of delight in the continued and indefatigable generation of knowledge, exceeds the short vehemence of any carnal pleasure."),
		},
		{
			name: "whitespace-ignored",
			in:   "87cU\nRD]j\t7BEb o80~>",
			want: []byte("Hello world!"),
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := DecodeASCII85([]byte(tc.in), 1024)
			if err != nil {
				t.Fatalf("DecodeASCII85 failed: %v", err)
			}
			if !bytes.Equal(got, tc.want) {
				t.Fatalf("got %q, want %q", got, tc.want)
			}
		})
	}

	// Illegal trailing length 1.
	if _, err := DecodeASCII85([]byte("A~>"), 1024); !errors.Is(err, ErrFilterDecode) {
		t.Fatalf("expected ErrFilterDecode for state 1, got %v", err)
	}
	// Illegal character.
	if _, err := DecodeASCII85([]byte("87cU\x7f~>"), 1024); !errors.Is(err, ErrFilterDecode) {
		t.Fatalf("expected ErrFilterDecode for illegal char, got %v", err)
	}
}

func TestASCIIHexRoundTrip(t *testing.T) {
	orig := []byte("Synthetic PDF 123")
	enc := EncodeASCIIHex(orig, false)
	if enc[len(enc)-1] != '>' {
		t.Fatalf("expected trailing '>' in %q", enc)
	}
	dec, err := DecodeASCIIHex(enc, 1024)
	if err != nil {
		t.Fatalf("DecodeASCIIHex failed: %v", err)
	}
	if !bytes.Equal(dec, orig) {
		t.Fatalf("got %q, want %q", dec, orig)
	}

	// Odd length hex pads trailing 0.
	odd, err := DecodeASCIIHex([]byte("4 1 4>"), 1024)
	if err != nil {
		t.Fatalf("odd DecodeASCIIHex failed: %v", err)
	}
	if !bytes.Equal(odd, []byte{0x41, 0x40}) {
		t.Fatalf("odd got %x, want 4140", odd)
	}
}

func TestApplyPredictorPNGAndTIFF(t *testing.T) {
	// PNG Up predictor (predictor=12), columns=4, colors=1, bpc=8.
	// Row 0: [1, 2, 3, 4] (filter 2: Up against zeros)
	// Row 1: [1, 4, 3, 6] -> diff from row 0 = [0, 2, 0, 2] (filter 2)
	encoded := []byte{
		2, 1, 2, 3, 4,
		2, 0, 2, 0, 2,
	}
	got, err := ApplyPredictor(encoded, 12, 1, 8, 4, 1024)
	if err != nil {
		t.Fatalf("PNG Up predictor failed: %v", err)
	}
	want := []byte{1, 2, 3, 4, 1, 4, 3, 6}
	if !bytes.Equal(got, want) {
		t.Fatalf("got %v, want %v", got, want)
	}

	// PNG Sub (1), Average (3), Paeth (4).
	encodedAll := []byte{
		1, 10, 5, 5, // Sub -> [10, 15, 20]
		3, 1, 1, 1, // Avg -> [1 + (0+10)/2 = 6, 1 + (6+15)/2 = 11, 1 + (11+20)/2 = 16]
		4, 2, 2, 2, // Paeth -> [2+6=8, 2+11=13, 2+16=18]
	}
	gotAll, err := ApplyPredictor(encodedAll, 15, 1, 8, 3, 1024)
	if err != nil {
		t.Fatalf("PNG mixed predictors failed: %v", err)
	}
	wantAll := []byte{10, 15, 20, 6, 11, 16, 8, 13, 18}
	if !bytes.Equal(gotAll, wantAll) {
		t.Fatalf("got %v, want %v", gotAll, wantAll)
	}

	// TIFF Predictor 2 (horizontal differencing).
	tiff := []byte{10, 5, 3, 20, 2, 1}
	gotTIFF, err := ApplyPredictor(tiff, 2, 1, 8, 3, 1024)
	if err != nil {
		t.Fatalf("TIFF predictor failed: %v", err)
	}
	wantTIFF := []byte{10, 15, 18, 20, 22, 23}
	if !bytes.Equal(gotTIFF, wantTIFF) {
		t.Fatalf("got %v, want %v", gotTIFF, wantTIFF)
	}
}

func TestNameAndStringEscaping(t *testing.T) {
	if got := EscapeName("A B#C"); got != "A#20B#23C" {
		t.Fatalf("EscapeName got %q", got)
	}
	if got := UnescapeName("A#20B#23C"); got != "A B#C" {
		t.Fatalf("UnescapeName got %q", got)
	}
	if got := UnescapeString(`Hello\n\(World\)\041`); got != "Hello\n(World)!" {
		t.Fatalf("UnescapeString got %q", got)
	}
	if got := EscapeString("a(b)c\\d\ne"); got != `a\(b\)c\\d\ne` {
		t.Fatalf("EscapeString got %q", got)
	}
}
