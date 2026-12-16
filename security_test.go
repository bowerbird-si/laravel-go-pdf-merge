package pdfmerge

import (
	"bytes"
	"compress/zlib"
	"errors"
	"fmt"
	"strings"
	"testing"
)

func TestSecurityCyclicXrefPrev(t *testing.T) {
	// Trailer /Prev points directly back to its own xref offset.
	var buf bytes.Buffer
	buf.WriteString("%PDF-1.4\n1 0 obj\n<</Type /Catalog /Pages 2 0 R>>\nendobj\n")
	buf.WriteString("2 0 obj\n<</Type /Pages /Kids [] /Count 0>>\nendobj\n")
	xrefOff := buf.Len()
	fmt.Fprintf(&buf, "xref\n0 3\n0000000000 65535 f \n0000000009 00000 n \n0000000056 00000 n \n")
	fmt.Fprintf(&buf, "trailer\n<</Size 3 /Root 1 0 R /Prev %d>>\nstartxref\n%d\n%%%%EOF\n", xrefOff, xrefOff)

	p, err := ParseBytes(buf.Bytes())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := p.Catalog(); !errors.Is(err, ErrCyclicXref) {
		t.Fatalf("expected ErrCyclicXref, got %v", err)
	}
}

func TestSecurityXrefChainDepthLimit(t *testing.T) {
	var buf bytes.Buffer
	buf.WriteString("%PDF-1.4\n1 0 obj\n<</Type /Catalog /Pages 2 0 R>>\nendobj\n")
	buf.WriteString("2 0 obj\n<</Type /Pages /Kids [] /Count 0>>\nendobj\n")

	prev := 0
	for i := 0; i < 6; i++ {
		off := buf.Len()
		fmt.Fprintf(&buf, "xref\n0 3\n0000000000 65535 f \n0000000009 00000 n \n0000000056 00000 n \n")
		if prev > 0 {
			fmt.Fprintf(&buf, "trailer\n<</Size 3 /Root 1 0 R /Prev %d>>\n", prev)
		} else {
			fmt.Fprintf(&buf, "trailer\n<</Size 3 /Root 1 0 R>>\n")
		}
		prev = off
	}
	fmt.Fprintf(&buf, "startxref\n%d\n%%%%EOF\n", prev)

	p, err := ParseBytes(buf.Bytes(), WithLimits(Limits{MaxXrefChainDepth: 3}))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := p.Catalog(); !errors.Is(err, ErrNestingDepthExceeded) {
		t.Fatalf("expected ErrNestingDepthExceeded, got %v", err)
	}
}

func TestSecurityCyclicIndirectReference(t *testing.T) {
	// 1 0 obj -> 2 0 R, 2 0 obj -> 1 0 R.
	var buf bytes.Buffer
	buf.WriteString("%PDF-1.4\n")
	off1 := buf.Len()
	buf.WriteString("1 0 obj\n2 0 R\nendobj\n")
	off2 := buf.Len()
	buf.WriteString("2 0 obj\n1 0 R\nendobj\n")
	xrefOff := buf.Len()
	fmt.Fprintf(&buf, "xref\n0 3\n0000000000 65535 f \n%010d 00000 n \n%010d 00000 n \n", off1, off2)
	fmt.Fprintf(&buf, "trailer\n<</Size 3 /Root 1 0 R>>\nstartxref\n%d\n%%%%EOF\n", xrefOff)

	p, err := ParseBytes(buf.Bytes())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := p.Catalog(); !errors.Is(err, ErrCyclicReference) {
		t.Fatalf("expected ErrCyclicReference, got %v", err)
	}
}

func TestSecurityCyclicPageTreeAndParentChain(t *testing.T) {
	// /Pages object 2 lists itself in /Kids.
	var buf bytes.Buffer
	buf.WriteString("%PDF-1.4\n")
	off1 := buf.Len()
	buf.WriteString("1 0 obj\n<</Type /Catalog /Pages 2 0 R>>\nendobj\n")
	off2 := buf.Len()
	buf.WriteString("2 0 obj\n<</Type /Pages /Kids [2 0 R] /Count 1>>\nendobj\n")
	xrefOff := buf.Len()
	fmt.Fprintf(&buf, "xref\n0 3\n0000000000 65535 f \n%010d 00000 n \n%010d 00000 n \n", off1, off2)
	fmt.Fprintf(&buf, "trailer\n<</Size 3 /Root 1 0 R>>\nstartxref\n%d\n%%%%EOF\n", xrefOff)

	p, err := ParseBytes(buf.Bytes())
	if err != nil {
		t.Fatal(err)
	}
	r, err := NewReader(p)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := r.Page(1); !errors.Is(err, ErrCyclicPageTree) {
		t.Fatalf("expected ErrCyclicPageTree on /Kids cycle, got %v", err)
	}

	// /Parent cycle during inherited attribute lookup.
	buf.Reset()
	buf.WriteString("%PDF-1.4\n")
	off1 = buf.Len()
	buf.WriteString("1 0 obj\n<</Type /Catalog /Pages 2 0 R>>\nendobj\n")
	off2 = buf.Len()
	buf.WriteString("2 0 obj\n<</Type /Pages /Parent 2 0 R /Kids [3 0 R] /Count 1>>\nendobj\n")
	off3 := buf.Len()
	buf.WriteString("3 0 obj\n<</Type /Page /Parent 2 0 R>>\nendobj\n")
	xrefOff = buf.Len()
	fmt.Fprintf(&buf, "xref\n0 4\n0000000000 65535 f \n%010d 00000 n \n%010d 00000 n \n%010d 00000 n \n", off1, off2, off3)
	fmt.Fprintf(&buf, "trailer\n<</Size 4 /Root 1 0 R>>\nstartxref\n%d\n%%%%EOF\n", xrefOff)

	p2, err := ParseBytes(buf.Bytes())
	if err != nil {
		t.Fatal(err)
	}
	r2, err := NewReader(p2)
	if err != nil {
		t.Fatal(err)
	}
	pg, err := r2.Page(1)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := pg.Boundary(MediaBox, true); !errors.Is(err, ErrCyclicPageTree) {
		t.Fatalf("expected ErrCyclicPageTree on /Parent cycle, got %v", err)
	}
}

func TestSecurityZlibBombBounded(t *testing.T) {
	// Compress 1 MiB of zeros (tiny compressed payload), enforce 4 KiB cap.
	var zbuf bytes.Buffer
	zw := zlib.NewWriter(&zbuf)
	zeros := make([]byte, 1024*1024)
	if _, err := zw.Write(zeros); err != nil {
		t.Fatal(err)
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}

	if _, err := DecodeFlate(zbuf.Bytes(), 4096); !errors.Is(err, ErrDecompressedSizeExceeded) {
		t.Fatalf("expected ErrDecompressedSizeExceeded on zlib bomb, got %v", err)
	}

	// Embed the zlib bomb inside a page content stream and import it.
	var pdf bytes.Buffer
	pdf.WriteString("%PDF-1.4\n")
	off1 := pdf.Len()
	pdf.WriteString("1 0 obj\n<</Type /Catalog /Pages 2 0 R>>\nendobj\n")
	off2 := pdf.Len()
	pdf.WriteString("2 0 obj\n<</Type /Pages /Kids [3 0 R] /Count 1>>\nendobj\n")
	off3 := pdf.Len()
	pdf.WriteString("3 0 obj\n<</Type /Page /Parent 2 0 R /MediaBox [0 0 200 200] /Contents [4 0 R 4 0 R]>>\nendobj\n")
	off4 := pdf.Len()
	fmt.Fprintf(&pdf, "4 0 obj\n<</Filter /FlateDecode /Length %d>>\nstream\n", zbuf.Len())
	pdf.Write(zbuf.Bytes())
	pdf.WriteString("\nendstream\nendobj\n")
	xrefOff := pdf.Len()
	fmt.Fprintf(&pdf, "xref\n0 5\n0000000000 65535 f \n%010d 00000 n \n%010d 00000 n \n%010d 00000 n \n%010d 00000 n \n", off1, off2, off3, off4)
	fmt.Fprintf(&pdf, "trailer\n<</Size 5 /Root 1 0 R>>\nstartxref\n%d\n%%%%EOF\n", xrefOff)

	doc, err := NewDocument(WithLimits(Limits{MaxDecompressedBytes: 4096}))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := doc.SetSourceBytes(pdf.Bytes()); err != nil {
		t.Fatal(err)
	}
	if _, err := doc.ImportPage(1); !errors.Is(err, ErrDecompressedSizeExceeded) {
		t.Fatalf("expected ErrDecompressedSizeExceeded importing zlib bomb, got %v", err)
	}
}

func TestSecurityNestingDepthAndFilterChainLimits(t *testing.T) {
	// Deeply nested arrays exceeding MaxNestedObjectDepth.
	nested := strings.Repeat("[", 30) + "1" + strings.Repeat("]", 30)
	var pdf bytes.Buffer
	pdf.WriteString("%PDF-1.4\n")
	off1 := pdf.Len()
	fmt.Fprintf(&pdf, "1 0 obj\n<</Type /Catalog /Pages 2 0 R /Deep %s>>\nendobj\n", nested)
	off2 := pdf.Len()
	pdf.WriteString("2 0 obj\n<</Type /Pages /Kids [] /Count 0>>\nendobj\n")
	xrefOff := pdf.Len()
	fmt.Fprintf(&pdf, "xref\n0 3\n0000000000 65535 f \n%010d 00000 n \n%010d 00000 n \n", off1, off2)
	fmt.Fprintf(&pdf, "trailer\n<</Size 3 /Root 1 0 R>>\nstartxref\n%d\n%%%%EOF\n", xrefOff)

	p, err := ParseBytes(pdf.Bytes(), WithLimits(Limits{MaxNestedObjectDepth: 10}))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := p.Catalog(); !errors.Is(err, ErrNestingDepthExceeded) {
		t.Fatalf("expected ErrNestingDepthExceeded, got %v", err)
	}

	// Filter chain exceeding MaxFilterChainLength.
	dict := NewDictionary()
	var filters []Value
	for i := 0; i < 12; i++ {
		filters = append(filters, Name{Value: "ASCIIHexDecode"})
	}
	dict.Set("Filter", &Array{Items: filters})
	stm := NewStream(dict, []byte("41>"))
	if _, err := stm.UnfilteredBytes(); !errors.Is(err, ErrFilterChainExceeded) {
		t.Fatalf("expected ErrFilterChainExceeded, got %v", err)
	}
}

func TestSecurityEncryptedPDFRejected(t *testing.T) {
	var pdf bytes.Buffer
	pdf.WriteString("%PDF-1.4\n")
	off1 := pdf.Len()
	pdf.WriteString("1 0 obj\n<</Type /Catalog /Pages 2 0 R>>\nendobj\n")
	off2 := pdf.Len()
	pdf.WriteString("2 0 obj\n<</Type /Pages /Kids [] /Count 0>>\nendobj\n")
	xrefOff := pdf.Len()
	fmt.Fprintf(&pdf, "xref\n0 3\n0000000000 65535 f \n%010d 00000 n \n%010d 00000 n \n", off1, off2)
	fmt.Fprintf(&pdf, "trailer\n<</Size 3 /Root 1 0 R /Encrypt <</V 1 /R 2>>>>\nstartxref\n%d\n%%%%EOF\n", xrefOff)

	p, err := ParseBytes(pdf.Bytes())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := p.Catalog(); !errors.Is(err, ErrEncrypted) {
		t.Fatalf("expected ErrEncrypted, got %v", err)
	}
}

func TestSecurityObjectCountInputAndOutputCaps(t *testing.T) {
	base := buildSyntheticPDF(t, []synthPageSpec{
		{mediaBox: [4]float64{0, 0, 200, 200}, content: "BT (Synthetic) Tj ET"},
	})

	// Input size cap.
	if _, err := ParseBytes(base, WithLimits(Limits{MaxInputBytes: 32})); !errors.Is(err, ErrInputSizeExceeded) {
		t.Fatalf("expected ErrInputSizeExceeded, got %v", err)
	}

	// Object count cap.
	p, err := ParseBytes(base, WithLimits(Limits{MaxObjectCount: 2}))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := p.Catalog(); !errors.Is(err, ErrObjectCountExceeded) {
		t.Fatalf("expected ErrObjectCountExceeded, got %v", err)
	}

	// Output size cap.
	doc, err := NewDocument(WithLimits(Limits{MaxOutputBytes: 64}))
	if err != nil {
		t.Fatal(err)
	}
	if err := doc.AddPage(OrientationPortrait, PageSizeA4, 0); err != nil {
		t.Fatal(err)
	}
	if _, err := doc.Output(); !errors.Is(err, ErrOutputSizeExceeded) {
		t.Fatalf("expected ErrOutputSizeExceeded, got %v", err)
	}
}

func TestSecurityNeverPanicsOnMalformedInputs(t *testing.T) {
	malformed := [][]byte{
		{},
		[]byte("%PDF-1.4"),
		[]byte("%PDF-1.4\nstartxref\n999999999999999\n%%EOF"),
		[]byte("%PDF-1.4\nxref\n-1 -5\ntrailer <<>>\nstartxref\n9\n%%EOF"),
		[]byte("%PDF-1.5\n1 0 obj<</Type/XRef/Size 999999999/W[1 4 1]/Length 1>>stream\nx\nendstream endobj\nstartxref\n9\n%%EOF"),
		[]byte("%PDF-1.4\n1 0 obj<</A((((((\\>>endobj\nstartxref\n0\n%%EOF"),
		[]byte("%PDF-1.4\n1 0 obj<< /A <12345>>endobj\nstartxref\n9\n%%EOF"),
		bytes.Repeat([]byte{0x00, 0xff, '<', '>', '/', '[', ']', '(', ')'}, 500),
	}

	for i, input := range malformed {
		t.Run(fmt.Sprintf("malformed-%d", i), func(t *testing.T) {
			p, err := ParseBytes(input)
			if err != nil {
				return
			}
			r, err := NewReader(p)
			if err != nil {
				return
			}
			cnt, err := r.PageCount()
			if err != nil {
				return
			}
			for pg := 1; pg <= cnt && pg <= 3; pg++ {
				page, err := r.Page(pg)
				if err != nil {
					continue
				}
				_, _, _, _ = page.WidthAndHeight(CropBox, true)
				_, _ = page.ContentStream()
				_, _ = page.ExternalLinks(CropBox)
			}
		})
	}
}
