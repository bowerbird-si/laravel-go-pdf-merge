package pdfmerge

import (
	"bytes"
	"compress/zlib"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"
)

// testDoc is a document written object by object. finish closes it with a cross-reference
// table that lists the objects by number, with a free entry for each number not written.
type testDoc struct {
	data    bytes.Buffer
	offsets map[int]int
	last    int
}

func newTestDoc() *testDoc {
	d := &testDoc{offsets: map[int]int{}}
	d.data.WriteString("%PDF-1.4\n")
	return d
}

func (d *testDoc) note(num, offset int) {
	d.offsets[num] = offset
	if num > d.last {
		d.last = num
	}
}

// object writes `num 0 obj` with body, and where that object starts.
func (d *testDoc) object(num int, body string) {
	d.note(num, d.data.Len())
	fmt.Fprintf(&d.data, "%d 0 obj\n%s\nendobj\n", num, body)
}

// stream writes a stream object: its dictionary, then data between `stream` and `endstream`.
func (d *testDoc) stream(num int, dict string, data []byte) {
	d.note(num, d.data.Len())
	fmt.Fprintf(&d.data, "%d 0 obj\n%s\nstream\n", num, dict)
	d.data.Write(data)
	d.data.WriteString("\nendstream\nendobj\n")
}

// offset is where the object written under num starts.
func (d *testDoc) offset(num int) int { return d.offsets[num] }

// pageOne reads the document held by p and returns its first page.
func pageOne(t *testing.T, p *Parser) *Page {
	t.Helper()
	r, err := NewReader(p)
	if err != nil {
		t.Fatal(err)
	}
	page, err := r.Page(1)
	if err != nil {
		t.Fatal(err)
	}
	return page
}

// finish ends the document with a table for the objects written and trailer as its trailer.
func (d *testDoc) finish(trailer string) []byte {
	startxref := d.data.Len()
	fmt.Fprintf(&d.data, "xref\n0 %d\n0000000000 65535 f \n", d.last+1)
	for num := 1; num <= d.last; num++ {
		if offset, ok := d.offsets[num]; ok {
			fmt.Fprintf(&d.data, "%010d 00000 n \n", offset)
		} else {
			d.data.WriteString("0000000000 00000 f \n")
		}
	}
	fmt.Fprintf(&d.data, "trailer\n%s\nstartxref\n%d\n%%%%EOF\n", trailer, startxref)
	return d.data.Bytes()
}

// FPDI's reader for cross-reference tables keeps the entry of the first subsection that lists
// an object, a free entry included.
func TestSecurityObjectInTwoSubsectionsIsReadFromTheFirst(t *testing.T) {
	at := func(num int) func(*testDoc) string {
		return func(d *testDoc) string { return fmt.Sprintf("%010d 00000 n ", d.offset(num)) }
	}
	free := func(*testDoc) string { return "0000000000 00000 f " }
	overlap := func(first func(*testDoc) string) []byte {
		d := newTestDoc()
		d.object(1, "<</Type /Catalog /Pages 2 0 R>>")
		d.object(2, "<</Type /Pages /Kids [3 0 R] /Count 1>>")
		d.object(3, "<</Type /Page /Parent 2 0 R /MediaBox [0 0 200 200] /Contents 4 0 R>>")
		d.object(4, "<</Length 4>>\nstream\nq Q\nendstream")
		// The first subsection lists object 3 as first. The second lists it where it is,
		// with object 4.
		startxref := d.data.Len()
		fmt.Fprintf(&d.data, "xref\n0 4\n0000000000 65535 f \n%010d 00000 n \n%010d 00000 n \n%s\n3 2\n%010d 00000 n \n%010d 00000 n \ntrailer\n<</Size 5 /Root 1 0 R>>\nstartxref\n%d\n%%%%EOF\n",
			d.offset(1), d.offset(2), first(d), d.offset(3), d.offset(4), startxref)
		return d.data.Bytes()
	}
	read := func(t *testing.T, data []byte) (*Reader, error) {
		t.Helper()
		p, err := ParseBytes(data)
		if err != nil {
			t.Fatal(err)
		}
		r, err := NewReader(p)
		if err != nil {
			return nil, err
		}
		count, err := r.PageCount()
		if err != nil {
			return nil, err
		}
		if count != 1 {
			t.Fatalf("PageCount() = %d; want 1, the count comes from /Count", count)
		}
		_, err = r.Page(1)
		return r, err
	}

	if _, err := read(t, overlap(at(3))); err != nil {
		t.Fatalf("listed where it is, in both subsections: %v", err)
	}
	for name, first := range map[string]func(*testDoc) string{"free": free, "at another object": at(1)} {
		// A free entry hides the object; an entry to another object is a broken table.
		want := ErrInvalidXref
		if name == "free" {
			want = ErrObjectNotFound
		}
		if _, err := read(t, overlap(first)); !errors.Is(err, want) {
			t.Fatalf("first listing %s: got %v, want %v", name, err, want)
		}
	}
}

// FPDI writes the URI of an imported link as the document holds it, a byte string that it
// does not change: UTF-16BE with a byte-order mark, or a byte that is not UTF-8.
func TestSecurityLinkURIIsWrittenAsTheDocumentHoldsIt(t *testing.T) {
	d := newTestDoc()
	d.object(1, "<</Type /Catalog /Pages 2 0 R>>")
	d.object(2, "<</Type /Pages /Kids [3 0 R] /Count 1>>")
	d.object(3, "<</Type /Page /Parent 2 0 R /MediaBox [0 0 200 200] /Annots [4 0 R 5 0 R]>>")
	d.object(4, "<</Type /Annot /Subtype /Link /Rect [10 160 190 190] /A <</S /URI /URI <FEFF0068007400740070>>>>>")
	d.object(5, "<</Type /Annot /Subtype /Link /Rect [10 10 190 40] /A <</S /URI /URI (caf\\351)>>>")

	doc, err := NewDocument()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := doc.SetSourceBytes(d.finish("<</Size 6 /Root 1 0 R>>")); err != nil {
		t.Fatal(err)
	}
	tpl, err := doc.ImportPage(1, WithImportExternalLinks(true))
	if err != nil {
		t.Fatal(err)
	}
	if err := doc.AddPage(OrientationPortrait, PageSizeA4, 0); err != nil {
		t.Fatal(err)
	}
	if _, err := doc.UseTemplate(tpl); err != nil {
		t.Fatal(err)
	}
	out, err := doc.Output()
	if err != nil {
		t.Fatal(err)
	}

	for _, uri := range [][]byte{
		[]byte("/URI (\xFE\xFF\x00h\x00t\x00t\x00p)"),
		[]byte("/URI (caf\xE9)"),
	} {
		if !bytes.Contains(out, uri) {
			t.Errorf("%q is missing from the output", uri)
		}
	}
}

// A page with one content stream keeps that stream, compressed as it is. FPDI copies its
// /Filter and leaves /DecodeParms out, so that a stream with a predictor no longer decodes in
// the document FPDI writes. The port copies both.
func TestSecurityStreamPassedThroughKeepsItsDecodeParms(t *testing.T) {
	content := []byte("1 0 0 RG 10 10 m 100 100 l S")
	predicted := append([]byte{0}, content...)
	var compressed bytes.Buffer
	zw := zlib.NewWriter(&compressed)
	if _, err := zw.Write(predicted); err != nil {
		t.Fatal(err)
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}

	d := newTestDoc()
	d.object(1, "<</Type /Catalog /Pages 2 0 R>>")
	d.object(2, "<</Type /Pages /Kids [3 0 R] /Count 1>>")
	d.object(3, "<</Type /Page /Parent 2 0 R /MediaBox [0 0 200 200] /Contents 4 0 R>>")
	d.stream(4, fmt.Sprintf(
		"<</Length %d /Filter /FlateDecode /DecodeParms <</Predictor 12 /Columns %d /Colors 1 /BitsPerComponent 8>>>>",
		compressed.Len(), len(content)), compressed.Bytes())

	doc, err := NewDocument()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := doc.SetSourceBytes(d.finish("<</Size 5 /Root 1 0 R>>")); err != nil {
		t.Fatal(err)
	}
	tpl, err := doc.ImportPage(1)
	if err != nil {
		t.Fatal(err)
	}
	if err := doc.AddPage(OrientationPortrait, PageSizeA4, 0); err != nil {
		t.Fatal(err)
	}
	if _, err := doc.UseTemplate(tpl); err != nil {
		t.Fatal(err)
	}
	out, err := doc.Output()
	if err != nil {
		t.Fatal(err)
	}

	form := bytes.Index(out, []byte("/Subtype /Form"))
	if form < 0 {
		t.Fatal("no form XObject in the output")
	}
	start := bytes.Index(out[form:], []byte("stream\n"))
	if start < 0 {
		t.Fatal("no stream in the form XObject")
	}
	start += form + len("stream\n")
	end := bytes.Index(out[start:], []byte("\nendstream"))
	if end < 0 {
		t.Fatal("no end of the stream")
	}
	filter := []byte("/Filter /FlateDecode /DecodeParms <</Predictor 12 ")
	if !bytes.Contains(out[form:start], filter) {
		t.Fatalf("dictionary %q", out[form:start])
	}
	decoded, err := DecodeFlate(out[start:start+end], 1<<20)
	if err != nil {
		t.Fatalf("the stream does not decode: %v", err)
	}
	plain, err := ApplyPredictor(decoded, 12, 1, 8, len(content), 1<<20)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(plain, content) {
		t.Fatalf("the content decodes to %q, want %q", plain, content)
	}
}

// Reading one object must not depend on how many other objects the document has.
func TestSecurityImportingEveryPageOfALargeDocumentStaysWithinATimeLimit(t *testing.T) {
	// One array holds at most 50,000 values in FPDI, so the pages hang under nodes of 25,000.
	const pagesPerNode = 25_000
	const limit = 120 * time.Second
	pages := 4 * pagesPerNode
	if raceDetectorOn {
		// Under the race detector the import takes several times longer: one node.
		pages = pagesPerNode
	}

	nodes := pages / pagesPerNode
	firstPage := 3 + nodes
	var nodeIDs strings.Builder
	for num := 3; num < firstPage; num++ {
		fmt.Fprintf(&nodeIDs, "%d 0 R ", num)
	}
	d := newTestDoc()
	d.object(1, "<</Type /Catalog /Pages 2 0 R>>")
	d.object(2, fmt.Sprintf(
		"<</Type /Pages /Kids [%s] /Count %d /MediaBox [0 0 200 200] /Resources <<>>>>", nodeIDs.String(), pages))
	for node := 0; node < nodes; node++ {
		var kids strings.Builder
		for num := firstPage + node*pagesPerNode; num < firstPage+(node+1)*pagesPerNode; num++ {
			fmt.Fprintf(&kids, "%d 0 R ", num)
		}
		d.object(3+node, fmt.Sprintf(
			"<</Type /Pages /Parent 2 0 R /Kids [%s] /Count %d>>", kids.String(), pagesPerNode))
	}
	for page := 0; page < pages; page++ {
		d.object(firstPage+page, fmt.Sprintf("<</Type /Page /Parent %d 0 R>>", 3+page/pagesPerNode))
	}
	source := d.finish(fmt.Sprintf("<</Size %d /Root 1 0 R>>", pages+3+nodes))

	started := time.Now()
	doc, err := NewDocument()
	if err != nil {
		t.Fatal(err)
	}
	count, err := doc.SetSourceBytes(source)
	if err != nil {
		t.Fatal(err)
	}
	if count != pages {
		t.Fatalf("SetSourceBytes() = %d; want %d", count, pages)
	}
	for page := 1; page <= pages; page++ {
		if _, err := doc.ImportPage(page); err != nil {
			t.Fatalf("page %d: %v", page, err)
		}
	}
	took := time.Since(started)
	t.Logf("importing %d pages took %v", pages, took)
	if took >= limit {
		t.Fatalf("importing %d pages took %v, the limit is %v", pages, took, limit)
	}
}

// FPDI writes a page's resources into the page's own form XObject, so a dictionary that
// every page inherits is in the output once per page. The pages share what they inherit
// while they are read.
func TestSecurityPagesInheritingALargeResourcesDictionaryMergeWithinATimeLimit(t *testing.T) {
	const pages = 20_000
	const entries = 300
	const limit = 120 * time.Second

	var kids, resources strings.Builder
	for num := 3; num < pages+3; num++ {
		fmt.Fprintf(&kids, "%d 0 R ", num)
	}
	for i := range entries {
		fmt.Fprintf(&resources, "/Name%d %d ", i, i)
	}
	d := newTestDoc()
	d.object(1, "<</Type /Catalog /Pages 2 0 R>>")
	d.object(2, fmt.Sprintf(
		"<</Type /Pages /Kids [%s] /Count %d /MediaBox [0 0 200 200] /Resources << %s >>>>",
		kids.String(), pages, resources.String()))
	for num := 3; num < pages+3; num++ {
		d.object(num, "<</Type /Page /Parent 2 0 R>>")
	}
	source := d.finish(fmt.Sprintf("<</Size %d /Root 1 0 R>>", pages+3))

	started := time.Now()
	m, err := NewMerger()
	if err != nil {
		t.Fatal(err)
	}
	if err := m.AddBytes(source, AllPages(), OrientationAuto); err != nil {
		t.Fatal(err)
	}
	if err := m.Merge(); err != nil {
		t.Fatal(err)
	}
	if _, err := m.Output(); err != nil {
		t.Fatal(err)
	}
	took := time.Since(started)
	t.Logf("merging %d pages that inherit %d entries took %v", pages, entries, took)
	if took >= limit {
		t.Fatalf("merging %d pages took %v, the limit is %v", pages, took, limit)
	}
}

// FPDI writes the content stream of a page into the page's own form XObject, so pages that
// share one stream have it once each in the output. The limit on the size of the output ends
// the merge where the copies would pass it.
func TestSecurityPagesSharingOneContentStreamGetACopyEachUpToTheOutputLimit(t *testing.T) {
	marker := []byte{0xEE}
	content := bytes.Repeat(marker, 64*1024)
	d := newTestDoc()
	d.object(1, "<</Type /Catalog /Pages 2 0 R>>")
	d.object(2, "<</Type /Pages /Kids [3 0 R 4 0 R 5 0 R] /Count 3>>")
	for num := 3; num <= 5; num++ {
		d.object(num, "<</Type /Page /Parent 2 0 R /MediaBox [0 0 200 200] /Contents 6 0 R>>")
	}
	d.stream(6, "<</Length 65536>>", content)
	source := d.finish("<</Size 7 /Root 1 0 R>>")

	// Two copies of the stream fit in 150 KiB with the rest of the output, three do not.
	merge := func(pages PageSelection) ([]byte, error) {
		m, err := NewMerger(WithLimits(Limits{MaxOutputBytes: 150 * 1024}))
		if err != nil {
			return nil, err
		}
		if err := m.AddBytes(source, pages, OrientationAuto); err != nil {
			return nil, err
		}
		if err := m.Merge(); err != nil {
			return nil, err
		}
		return m.Output()
	}
	out, err := merge(Pages(1, 2))
	if err != nil {
		t.Fatal(err)
	}
	if n := bytes.Count(out, marker); n != 2*len(content) {
		t.Fatalf("%d bytes of the content in the output; want %d, once per page", n, 2*len(content))
	}
	if _, err := merge(AllPages()); !errors.Is(err, ErrOutputSizeExceeded) {
		t.Fatalf("three copies do not fit: got %v, want ErrOutputSizeExceeded", err)
	}
}

// A signed document is not encrypted. FPDI imports its pages, keeps their links, and writes
// no form field and no signature: the document it writes is unsigned.
func TestSecuritySignedDocumentIsImportedUnsigned(t *testing.T) {
	d := newTestDoc()
	d.object(1, "<</Type /Catalog /Pages 2 0 R /AcroForm <</Fields [4 0 R] /SigFlags 3>>>>")
	d.object(2, "<</Type /Pages /Kids [3 0 R] /Count 1>>")
	d.object(3, "<</Type /Page /Parent 2 0 R /MediaBox [0 0 200 200] /Annots [4 0 R 5 0 R]>>")
	d.object(4, "<</Type /Annot /Subtype /Widget /FT /Sig /T (Signature1) /Rect [0 0 0 0] "+
		"/V <</Type /Sig /Filter /Adobe.PPKLite /ByteRange [0 100 200 50] /Contents <00FF00FF>>>>>")
	d.object(5, "<</Type /Annot /Subtype /Link /Rect [10 10 190 40] /A <</S /URI /URI (https://example.org)>>>")

	doc, err := NewDocument()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := doc.SetSourceBytes(d.finish("<</Size 6 /Root 1 0 R>>")); err != nil {
		t.Fatal(err)
	}
	tpl, err := doc.ImportPage(1, WithImportExternalLinks(true))
	if err != nil {
		t.Fatal(err)
	}
	if err := doc.AddPage(OrientationPortrait, PageSizeA4, 0); err != nil {
		t.Fatal(err)
	}
	if _, err := doc.UseTemplate(tpl); err != nil {
		t.Fatal(err)
	}
	out, err := doc.Output()
	if err != nil {
		t.Fatal(err)
	}

	if !bytes.Contains(out, []byte("/URI (https://example.org)")) {
		t.Error("the link is not in the output")
	}
	for _, absent := range [][]byte{
		[]byte("/AcroForm"), []byte("/Sig"), []byte("/ByteRange"), []byte("/Widget"),
	} {
		if bytes.Contains(out, absent) {
			t.Errorf("%s is in the output", absent)
		}
	}
}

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

// FPDI has no limit on the length of a /Prev chain; cycle detection is what stops one.
func TestSecurityLongXrefChainIsRead(t *testing.T) {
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

	p, err := ParseBytes(buf.Bytes())
	if err != nil {
		t.Fatal(err)
	}
	if n, err := p.XrefSectionCount(); err != nil || n != 6 {
		t.Fatalf("XrefSectionCount() = %d, %v; want 6, nil", n, err)
	}
	if _, err := p.Catalog(); err != nil {
		t.Fatalf("a long /Prev chain is read, got %v", err)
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

func TestSecurityNestingDepthLimit(t *testing.T) {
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

	// Object count cap: the catalog, the page tree and then the page are one object too many.
	p, err := ParseBytes(base, WithLimits(Limits{MaxObjectCount: 2}))
	if err != nil {
		t.Fatal(err)
	}
	r, err := NewReader(p)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := r.Page(1); !errors.Is(err, ErrObjectCountExceeded) {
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

// documentWithHeads is a document of one page whose page object and resources object each stand
// under heads `N 0 obj` with numbers of their own; the first is the one object writes.
func documentWithHeads(heads int) []byte {
	headRun := func(first int) string {
		var run strings.Builder
		for number := first; number < first+heads-1; number++ {
			fmt.Fprintf(&run, "%d 0 obj ", number)
		}
		return run.String()
	}
	d := newTestDoc()
	d.object(1, "<</Type /Catalog /Pages 2 0 R>>")
	d.object(2, "<</Type /Pages /Kids [3 0 R] /Count 1>>")
	d.object(3, headRun(30)+"<< /Type /Page /Parent 2 0 R /MediaBox [0 0 200 200] /Contents 4 0 R /Resources 5 0 R >>")
	d.stream(4, "<< /Length 4 >>", []byte("q Q"))
	d.object(5, headRun(50)+"<< /ProcSet [/PDF] >>")
	return d.finish("<< /Size 6 /Root 1 0 R >>")
}

// FPDI reads any number of `N G obj` heads around one value. The port reads as many as it lets
// arrays and dictionaries nest.
func TestHeadsAroundAValueAreReadUpToTheNestingLimit(t *testing.T) {
	level := DefaultLimits().MaxNestedObjectDepth
	read := func(heads int) error {
		p, err := ParseBytes(documentWithHeads(heads))
		if err != nil {
			return err
		}
		r, err := NewReader(p)
		if err != nil {
			return err
		}
		page, err := r.Page(1)
		if err != nil {
			return err
		}
		_, _, err = page.Attribute("MediaBox", false)
		return err
	}
	if err := read(level); err != nil {
		t.Fatalf("%d heads: %v", level, err)
	}
	if err := read(level + 1); !errors.Is(err, ErrNestingDepthExceeded) {
		t.Fatalf("%d heads: got %v, want ErrNestingDepthExceeded", level+1, err)
	}

	// A document inside the limit is written with all its heads.
	doc, err := NewDocument()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := doc.SetSourceBytes(documentWithHeads(level)); err != nil {
		t.Fatal(err)
	}
	tpl, err := doc.ImportPage(1)
	if err != nil {
		t.Fatal(err)
	}
	if err := doc.AddPage(OrientationPortrait, PageSizeA4, 0); err != nil {
		t.Fatal(err)
	}
	if _, err := doc.UseTemplate(tpl); err != nil {
		t.Fatal(err)
	}
	out, err := doc.Output()
	if err != nil {
		t.Fatal(err)
	}
	if flat := strings.Join(strings.Fields(string(out)), ""); !strings.Contains(flat, "/ProcSet[/PDF]") {
		t.Errorf("the resources of the page are missing from the output: %q", flat)
	}
}

func TestAValueAtTheDeepestLevelIsReadAndWritten(t *testing.T) {
	// The arrays of an entry of the page's resources lie two levels below the page's dictionary:
	// the limit of 20 lets 18 of them stand around a value, whose own level is 20.
	level := DefaultLimits().MaxNestedObjectDepth
	nesting := level - 2
	// document is a document whose page's resources hold arrays arrays around a value.
	document := func(arrays int) []byte {
		d := newTestDoc()
		d.object(1, "<</Type /Catalog /Pages 2 0 R>>")
		d.object(2, "<</Type /Pages /Kids [3 0 R] /Count 1>>")
		d.object(3, fmt.Sprintf("<< /Type /Page /Parent 2 0 R /MediaBox [0 0 200 200] /Contents 4 0 R /Resources << /ProcSet %s1%s >> >>",
			strings.Repeat("[", arrays), strings.Repeat("]", arrays)))
		d.stream(4, "<< /Length 4 >>", []byte("q Q"))
		return d.finish("<< /Size 5 /Root 1 0 R >>")
	}
	source := document(nesting)

	doc, err := NewDocument()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := doc.SetSourceBytes(source); err != nil {
		t.Fatal(err)
	}
	tpl, err := doc.ImportPage(1)
	if err != nil {
		t.Fatal(err)
	}
	if err := doc.AddPage(OrientationPortrait, PageSizeA4, 0); err != nil {
		t.Fatal(err)
	}
	if _, err := doc.UseTemplate(tpl); err != nil {
		t.Fatal(err)
	}
	out, err := doc.Output()
	if err != nil {
		t.Fatal(err)
	}
	// The value is written under its arrays, however the writer spaces them.
	at := bytes.Index(out, []byte("/ProcSet"))
	if at < 0 {
		t.Fatal("the resources are not written")
	}
	rest := out[at+len("/ProcSet"):]
	value := bytes.IndexByte(rest, '1')
	if value < 0 {
		t.Fatal("the deepest value is not written")
	}
	opens, closes := bytes.Count(rest[:value], []byte("[")), 0
	for _, c := range rest[value+1:] {
		if c == ']' {
			closes++
		} else if c != ' ' && c != '\n' && c != '\r' && c != '\t' {
			break
		}
	}
	if opens != nesting || closes != nesting {
		t.Errorf("%d opening and %d closing arrays around the value; want %d each", opens, closes, nesting)
	}

	// One array more is refused: the page is not imported.
	importPage := func(source []byte) error {
		doc, err := NewDocument()
		if err != nil {
			return err
		}
		if _, err := doc.SetSourceBytes(source); err != nil {
			return err
		}
		_, err = doc.ImportPage(1)
		return err
	}
	if err := importPage(source); err != nil {
		t.Fatalf("the arrays at the limit: %v", err)
	}
	if err := importPage(document(nesting + 1)); !errors.Is(err, ErrNestingDepthExceeded) {
		t.Fatalf("one array more: got %v, want ErrNestingDepthExceeded", err)
	}
}

// documentWithOpenStrings is a document of one page whose content names objects 10 to 10+count,
// each of them a literal string that never closes, so that it reads on to the end of the document.
func documentWithOpenStrings(count, tail int) []byte {
	d := newTestDoc()
	d.object(1, "<</Type /Catalog /Pages 2 0 R>>")
	d.object(2, "<</Type /Pages /Kids [3 0 R] /Count 1>>")
	var names strings.Builder
	for object := 10; object < 10+count; object++ {
		fmt.Fprintf(&names, "%d 0 R ", object)
	}
	d.object(3, fmt.Sprintf("<< /Type /Page /Parent 2 0 R /MediaBox [0 0 200 200] /Contents [%s] >>", names.String()))
	for i := range count {
		d.note(10+i, d.data.Len())
		fmt.Fprintf(&d.data, "%d 0 obj (", 10+i)
	}
	d.data.Write(bytes.Repeat([]byte{'x'}, tail))
	return d.finish(fmt.Sprintf("<< /Size %d /Root 1 0 R >>", 10+count))
}

// Each string covers about the whole document. A document may cover four times its size and
// what it decoded, and 1 MiB more.
func TestObjectsThatReadTheWholeDocumentAgainAndAgainAreRefused(t *testing.T) {
	content := func(count int) ([]byte, error) {
		p, err := ParseBytes(documentWithOpenStrings(count, 60_000))
		if err != nil {
			return nil, err
		}
		r, err := NewReader(p)
		if err != nil {
			return nil, err
		}
		page, err := r.Page(1)
		if err != nil {
			return nil, err
		}
		return page.ContentStream()
	}
	out, err := content(5)
	if err != nil || len(out) != 0 {
		t.Fatalf("five objects: %d bytes, %v; want an empty content stream", len(out), err)
	}
	if _, err := content(40); !errors.Is(err, ErrObjectCountExceeded) {
		t.Fatalf("forty objects: got %v, want ErrObjectCountExceeded", err)
	}
}

// documentWithUnreadableObject is a document of one page whose annotations name object 10 names
// times. The object is an array that never closes, so that reading it fails at the end of the
// document.
func documentWithUnreadableObject(names, tail int) []byte {
	d := newTestDoc()
	d.object(1, "<</Type /Catalog /Pages 2 0 R>>")
	d.object(2, "<</Type /Pages /Kids [3 0 R] /Count 1>>")
	d.object(3, fmt.Sprintf("<< /Type /Page /Parent 2 0 R /MediaBox [0 0 200 200] /Annots [%s] >>",
		strings.TrimSpace(strings.Repeat("10 0 R ", names))))
	d.note(10, d.data.Len())
	d.data.WriteString("10 0 obj [")
	d.data.Write(bytes.Repeat([]byte{'x'}, tail))
	return d.finish("<< /Size 11 /Root 1 0 R >>")
}

func TestAnObjectThatCannotBeReadIsCountedEachTimeItIsNamed(t *testing.T) {
	// A link that cannot be read is left out, and a read that failed is not kept: every name
	// reads the object again, up to the end of the document. A document may cover four times
	// its size and 1 MiB more.
	links := func(names int) (int, error) {
		p, err := ParseBytes(documentWithUnreadableObject(names, 60_000))
		if err != nil {
			return 0, err
		}
		found, err := pageOne(t, p).ExternalLinks(CropBox)
		return len(found), err
	}
	if count, err := links(5); err != nil || count != 0 {
		t.Fatalf("five names: %d links, %v; want none and no error", count, err)
	}
	if _, err := links(40); !errors.Is(err, ErrObjectCountExceeded) {
		t.Fatalf("forty names: got %v, want ErrObjectCountExceeded", err)
	}
}

// 500 `z` make 2000 zero bytes, then `*` is no ASCII85 character. The page's content names the
// stream twice, against a limit of 3000 bytes for all decoding.
func TestADecoderThatFailsIsCountedWithWhatItMade(t *testing.T) {
	data := append(bytes.Repeat([]byte{'z'}, 500), '*')
	d := newTestDoc()
	d.object(1, "<</Type /Catalog /Pages 2 0 R>>")
	d.object(2, "<</Type /Pages /Kids [3 0 R] /Count 1>>")
	d.object(3, "<< /Type /Page /Parent 2 0 R /MediaBox [0 0 200 200] /Contents [4 0 R 4 0 R] >>")
	d.stream(4, "<< /Length 501 /Filter /ASCII85Decode >>", data)
	source := d.finish("<< /Size 5 /Root 1 0 R >>")

	p, err := ParseBytes(source, WithLimits(Limits{MaxTotalDecompressedBytes: 3000}))
	if err != nil {
		t.Fatal(err)
	}
	page := pageOne(t, p)
	if _, err := page.ContentStream(); !errors.Is(err, ErrDecompressedSizeExceeded) {
		t.Fatalf("got %v, want ErrDecompressedSizeExceeded", err)
	}
}

func TestAStreamWithoutAFilterIsCountedEachTimeTheContentNamesIt(t *testing.T) {
	// 1000 bytes read six times, against a limit of 5000 bytes for all decoding.
	d := newTestDoc()
	d.object(1, "<</Type /Catalog /Pages 2 0 R>>")
	d.object(2, "<</Type /Pages /Kids [3 0 R] /Count 1>>")
	d.object(3, "<< /Type /Page /Parent 2 0 R /MediaBox [0 0 200 200] /Contents [4 0 R 4 0 R 4 0 R 4 0 R 4 0 R 4 0 R] >>")
	d.stream(4, "<< /Length 1000 >>", bytes.Repeat([]byte{' '}, 1000))
	source := d.finish("<< /Size 5 /Root 1 0 R >>")

	p, err := ParseBytes(source, WithLimits(Limits{MaxTotalDecompressedBytes: 5000}))
	if err != nil {
		t.Fatal(err)
	}
	page := pageOne(t, p)
	if _, err := page.ContentStream(); !errors.Is(err, ErrDecompressedSizeExceeded) {
		t.Fatalf("got %v, want ErrDecompressedSizeExceeded", err)
	}
}

// The reader moves on from each subsection header to the next; it does not compare each one
// with every header before it.
func TestATableWithManyEmptySubsectionsIsRead(t *testing.T) {
	d := newTestDoc()
	d.object(1, "<</Type /Catalog /Pages 2 0 R>>")
	d.object(2, "<</Type /Pages /Kids [3 0 R] /Count 1>>")
	d.object(3, "<< /Type /Page /Parent 2 0 R /MediaBox [0 0 200 200] /Contents 4 0 R >>")
	d.stream(4, "<< /Length 4 >>", []byte("q Q"))
	source := d.finish("<< /Size 5 /Root 1 0 R >>")
	table := bytes.Index(source, []byte("xref\n"))
	withEmpty := append([]byte{}, source[:table+len("xref\n")]...)
	withEmpty = append(withEmpty, bytes.Repeat([]byte("0 0\n"), 20_000)...)
	withEmpty = append(withEmpty, source[table+len("xref\n"):]...)

	p, err := ParseBytes(withEmpty)
	if err != nil {
		t.Fatal(err)
	}
	r, err := NewReader(p)
	if err != nil {
		t.Fatal(err)
	}
	if count, err := r.PageCount(); err != nil || count != 1 {
		t.Fatalf("page count %d, %v; want 1", count, err)
	}
	page, err := r.Page(1)
	if err != nil {
		t.Fatal(err)
	}
	content, err := page.ContentStream()
	if err != nil || string(content) != "q Q\n" {
		t.Fatalf("content %q, %v; want \"q Q\\n\"", content, err)
	}
}

// documentWithLongTables is a document of one page whose cross-reference is a table, then a chain
// of sections sections of 60 bytes whose last /Prev names the table again, then the word `trailer`
// on its own. startxref names the first section. In every section the word `trailer` straddles
// two lines of 20 bytes.
func documentWithLongTables(sections int) []byte {
	d := newTestDoc()
	d.object(1, "<</Type /Catalog /Pages 2 0 R>>")
	d.object(2, "<</Type /Pages /Kids [3 0 R] /Count 1>>")
	d.object(3, "<< /Type /Page /Parent 2 0 R /MediaBox [0 0 200 200] /Contents 4 0 R >>")
	d.stream(4, "<< /Length 4 >>", []byte("q Q"))
	// The table of the objects comes first; startxref is written again at the end.
	main := d.data.Len()
	written := fmt.Sprintf("startxref\n%d\n%%%%EOF\n", main)
	finished := d.finish("<< /Size 5 /Root 1 0 R >>")
	end := len(finished) - len(written)
	out := finished[:end:end]
	first := end
	for section := 0; section < sections; section++ {
		// Every section names the next one; the last names the table, which names none.
		next := main
		if section+1 < sections {
			next = first + (section+1)*60
		}
		text := fmt.Sprintf("xref 0 0\n               trailer<</Root 1 0 R/Prev %d>>", next)
		out = append(out, text+strings.Repeat(" ", 59-len(text))+"\n"...)
	}
	return append(out, fmt.Sprintf("trailer\nstartxref\n%d\n%%%%EOF\n", first)...)
}

func TestTablesThatScanOnPastTheirTrailerAreRefused(t *testing.T) {
	// The reader finds the word in no line of 20 bytes and scans on to the end of the document,
	// once per section of the chain. A document may cover four times its size and 1 MiB more.
	read := func(sections int) (int, error) {
		p, err := ParseBytes(documentWithLongTables(sections))
		if err != nil {
			return 0, err
		}
		r, err := NewReader(p)
		if err != nil {
			return 0, err
		}
		return r.PageCount()
	}
	if count, err := read(2); err != nil || count != 1 {
		t.Fatalf("a short chain: %d pages, %v; want 1", count, err)
	}
	if _, err := read(400); !errors.Is(err, ErrObjectCountExceeded) {
		t.Fatalf("got %v, want ErrObjectCountExceeded", err)
	}
}

// coveredLimit is the limit on the bytes a document may cover: four times its size and what it
// decoded, and 1 MiB more.
func coveredLimit(size int, decoded int64) float64 {
	return float64(4*(int64(size)+decoded) + 1<<20)
}

// documentWithStreams is a document of one page whose content is streams streams with streamDict
// for their dictionary and `q Q` for their bytes. With lengthObject, that is the body of object
// 500, for a /Length that names another object.
func documentWithStreams(streams int, streamDict, lengthObject string) []byte {
	d := newTestDoc()
	d.object(1, "<</Type /Catalog /Pages 2 0 R>>")
	d.object(2, "<</Type /Pages /Kids [3 0 R] /Count 1>>")
	names := make([]string, streams)
	for i := range names {
		names[i] = fmt.Sprintf("%d 0 R", 10+i)
	}
	d.object(3, "<< /Type /Page /Parent 2 0 R /MediaBox [0 0 200 200] /Contents ["+strings.Join(names, " ")+"] >>")
	for stream := 0; stream < streams; stream++ {
		d.stream(10+stream, streamDict, []byte("q Q"))
	}
	if lengthObject != "" {
		d.object(500, lengthObject)
	}
	return d.finish("<< /Size 501 /Root 1 0 R >>")
}

// assertStreamsAreRead reads the content of the page of a document of 300 streams: all of them
// are in it, and reading the document took well under a quarter of the bytes it may cover.
func assertStreamsAreRead(t *testing.T, source []byte) {
	t.Helper()
	size := len(source)
	p, err := ParseBytes(source)
	if err != nil {
		t.Fatal(err)
	}
	content, err := pageOne(t, p).ContentStream()
	if err != nil {
		t.Fatal(err)
	}
	if got := bytes.Count(content, []byte("q")); got != 300 {
		t.Fatalf("got %d streams in the content, want 300", got)
	}
	cost := p.ReadCost()
	share := float64(cost.BytesCovered) / coveredLimit(size, cost.BytesDecoded)
	if share >= 0.25 {
		t.Fatalf("covered %.3f of the limit, want under a quarter", share)
	}
}

func TestStreamsWithoutALengthAreRead(t *testing.T) {
	// Each stream ends at its own `endstream`, a few bytes on. A search counts what it went
	// over, up to its hit, so the document takes well under a quarter of what it may cover.
	assertStreamsAreRead(t, documentWithStreams(300, "<<>>", ""))
}

func TestAWrongLengthIsRead(t *testing.T) {
	// The two bytes the streams name are followed by no `endstream`; each stream is read up to
	// its own.
	assertStreamsAreRead(t, documentWithStreams(300, "<< /Length 2 >>", ""))
}

func TestALengthThatNamesAWrongNumberIsRead(t *testing.T) {
	assertStreamsAreRead(t, documentWithStreams(300, "<< /Length 500 0 R >>", "1"))
}

type testObject struct {
	num  int
	body string
}

// addUpdate appends an incremental update to out: the objects, then a table for them with
// entries of entryBytes bytes to a line, a trailer whose /Prev names prev, and startxref. It
// gives the document and where the table starts.
func addUpdate(out []byte, objects []testObject, entryBytes, prev, size int) ([]byte, int) {
	var offsets [][2]int
	for _, object := range objects {
		offsets = append(offsets, [2]int{object.num, len(out)})
		out = append(out, fmt.Sprintf("%d 0 obj\n%s\nendobj\n", object.num, object.body)...)
	}
	table := len(out)
	out = append(out, fmt.Sprintf("xref\n%d %d\n", objects[0].num, len(objects))...)
	for _, offset := range offsets {
		entry := fmt.Sprintf("%010d 00000 n", offset[1])
		for len(entry)+1 < entryBytes {
			entry += " "
		}
		out = append(out, entry+"\n"...)
	}
	out = append(out, fmt.Sprintf("trailer\n<< /Size %d /Root 1 0 R /Prev %d >>\nstartxref\n%d\n%%%%EOF\n", size, prev, table)...)
	return out, table
}

// documentWithUpdates is a document of one page with updates incremental updates after its
// table, each with one object, a string of 200 bytes. The entries of their tables are entryBytes
// bytes to a line. It gives the document and the number of its last object.
func documentWithUpdates(updates, entryBytes int) ([]byte, int) {
	d := newTestDoc()
	d.object(1, "<</Type /Catalog /Pages 2 0 R>>")
	d.object(2, "<</Type /Pages /Kids [3 0 R] /Count 1>>")
	d.object(3, "<< /Type /Page /Parent 2 0 R /MediaBox [0 0 200 200] /Contents 4 0 R >>")
	d.stream(4, "<< /Length 4 >>", []byte("q Q"))
	main := d.data.Len()
	out := d.finish("<< /Size 5 /Root 1 0 R >>")
	prev := main
	for update := 0; update < updates; update++ {
		body := "(" + strings.Repeat("x", 200) + ")"
		out, prev = addUpdate(out, []testObject{{5 + update, body}}, entryBytes, prev, 6+update)
	}
	return out, 5 + updates - 1
}

func TestTablesInLinesAreRead(t *testing.T) {
	// Each table is looked through for its trailer from its own start. The entries are not 20
	// bytes to a line, so the table is read line by line.
	source, last := documentWithUpdates(400, 19)
	size := len(source)
	p, err := ParseBytes(source)
	if err != nil {
		t.Fatal(err)
	}
	r, err := NewReader(p)
	if err != nil {
		t.Fatal(err)
	}
	if count, err := r.PageCount(); err != nil || count != 1 {
		t.Fatalf("got %d pages, %v; want 1", count, err)
	}
	// The chain of tables reaches the oldest update.
	oldest, err := p.Resolve(IndirectRef{ObjectNumber: last})
	if err != nil {
		t.Fatal(err)
	}
	if str, ok := oldest.(String); !ok || len(str.Value) != 200 {
		t.Fatalf("got %T of the oldest update, want a string of 200 bytes", oldest)
	}
	cost := p.ReadCost()
	share := float64(cost.BytesCovered) / coveredLimit(size, cost.BytesDecoded)
	if share >= 0.25 {
		t.Fatalf("covered %.3f of the limit, want under a quarter", share)
	}
}

// 1000 objects, each a reference to the next, and a page whose content names the first of them
// 1001 times: 1000 steps for each name, and a limit of 1,000,000 steps for a document.
func TestAChainOfReferencesFollowedAgainAndAgainIsRefused(t *testing.T) {
	const chain = 1000
	const names = 1001
	d := newTestDoc()
	d.object(1, "<</Type /Catalog /Pages 2 0 R>>")
	d.object(2, "<</Type /Pages /Kids [3 0 R] /Count 1>>")
	d.object(3, fmt.Sprintf("<< /Type /Page /Parent 2 0 R /MediaBox [0 0 200 200] /Contents [%s] >>",
		strings.TrimSpace(strings.Repeat("10 0 R ", names))))
	for i := range chain {
		d.object(10+i, fmt.Sprintf("%d 0 R", 11+i))
	}
	d.object(10+chain, "null")
	source := d.finish(fmt.Sprintf("<< /Size %d /Root 1 0 R >>", 11+chain))

	p, err := ParseBytes(source)
	if err != nil {
		t.Fatal(err)
	}
	r, err := NewReader(p)
	if err != nil {
		t.Fatal(err)
	}
	page, err := r.Page(1)
	if err != nil {
		t.Fatal(err)
	}
	if r.Parser().ReadCost().ChainSteps != 0 {
		t.Fatalf("%d chain steps before the content is read; want 0", r.Parser().ReadCost().ChainSteps)
	}
	if _, err := page.ContentStream(); !errors.Is(err, ErrObjectCountExceeded) {
		t.Fatalf("got %v, want ErrObjectCountExceeded", err)
	}
	if r.Parser().ReadCost().ChainSteps <= MaxChainSteps {
		t.Fatalf("%d chain steps at the refusal; want more than %d", r.Parser().ReadCost().ChainSteps, MaxChainSteps)
	}
}

// 2000 pages whose parents form one chain. A page without a media box of its own walks the
// chain up to the root, and beyond the 64th node every node is a step.
func TestALongParentChainWalkedForEveryPageIsRefused(t *testing.T) {
	const pages = 2000
	d := newTestDoc()
	d.object(1, "<</Type /Catalog /Pages 2 0 R>>")
	d.object(2, fmt.Sprintf("<< /Type /Pages /Count %d /MediaBox [0 0 200 200] /Kids [%s] >>",
		pages, kidsOf(pages)))
	for i := range pages {
		d.object(10+i, fmt.Sprintf("<< /Type /Page /Parent %d 0 R >>", 10+pages+i))
		parent := 2
		if i+1 < pages {
			parent = 10 + pages + i + 1
		}
		d.object(10+pages+i, fmt.Sprintf("<< /Parent %d 0 R >>", parent))
	}
	source := d.finish(fmt.Sprintf("<< /Size %d /Root 1 0 R >>", 10+2*pages))

	p, err := ParseBytes(source)
	if err != nil {
		t.Fatal(err)
	}
	r, err := NewReader(p)
	if err != nil {
		t.Fatal(err)
	}
	stepsAtRefusal := int64(0)
	for number := 1; number <= pages; number++ {
		page, err := r.Page(number)
		if err != nil {
			t.Fatalf("page %d: %v", number, err)
		}
		_, _, err = page.Attribute("MediaBox", true)
		switch {
		case err == nil:
		case errors.Is(err, ErrObjectCountExceeded):
			stepsAtRefusal = r.Parser().ReadCost().ChainSteps
		default:
			t.Fatalf("page %d: %v", number, err)
		}
		if stepsAtRefusal > 0 {
			break
		}
	}
	if stepsAtRefusal <= MaxChainSteps {
		t.Fatalf("%d chain steps at the refusal; want more than %d", stepsAtRefusal, MaxChainSteps)
	}
}

// kidsOf is the reference list of pages 10 to 10+count.
func kidsOf(count int) string {
	var kids strings.Builder
	for n := 10; n < 10+count; n++ {
		fmt.Fprintf(&kids, "%d 0 R ", n)
	}
	return kids.String()
}

// documentWithLinks is a document of one page with links links that all name the annotation
// object 5, whose dictionary ends with annotation.
func documentWithLinks(links int, annotation string) []byte {
	d := newTestDoc()
	d.object(1, "<</Type /Catalog /Pages 2 0 R>>")
	d.object(2, "<</Type /Pages /Kids [3 0 R] /Count 1>>")
	d.object(3, fmt.Sprintf(
		"<< /Type /Page /Parent 2 0 R /MediaBox [0 0 200 200] /Contents 4 0 R /Annots [%s] >>",
		strings.TrimSpace(strings.Repeat("5 0 R ", links))))
	d.stream(4, "<< /Length 4 >>", []byte("q Q"))
	d.object(5, fmt.Sprintf(
		"<< /Type /Annot /Subtype /Link /Rect [10 10 190 40] /A << /S /URI /URI (https://example.org) >> %s >>", annotation))
	return d.finish("<< /Size 6 /Root 1 0 R >>")
}

func TestLinksWithManyValuesAreRefused(t *testing.T) {
	// One link holds 40,000 border numbers, 26 links more than the 1,000,000 values a document may hold.
	border := fmt.Sprintf("/Border [%s]", strings.TrimSpace(strings.Repeat("1 0 ", 20_000)))
	p, err := ParseBytes(documentWithLinks(26, border))
	if err != nil {
		t.Fatal(err)
	}
	page := pageOne(t, p)
	if _, err := page.ExternalLinks(CropBox); !errors.Is(err, ErrObjectCountExceeded) {
		t.Fatalf("got %v, want ErrObjectCountExceeded", err)
	}
}

func TestLinksCountTheirAddressesWhileTheyAreRead(t *testing.T) {
	// 30 links that each hold an address of 1000 bytes, against 10,000 bytes held for the output.
	uri := fmt.Sprintf("/A << /S /URI /URI (https://example.org/%s) >>", strings.Repeat("x", 1000))
	p, err := ParseBytes(documentWithLinks(30, uri), WithLimits(Limits{MaxOutputBytes: 10_000}))
	if err != nil {
		t.Fatal(err)
	}
	page := pageOne(t, p)
	if _, err := page.ExternalLinks(CropBox); !errors.Is(err, ErrOutputSizeExceeded) {
		t.Fatalf("got %v, want ErrOutputSizeExceeded", err)
	}
}

func TestAStringInTheOutputCountsTowardItsSizeLimit(t *testing.T) {
	// The page's resources hold a string of 30,000 bytes, against an output of at most 20,000.
	d := newTestDoc()
	d.object(1, "<</Type /Catalog /Pages 2 0 R>>")
	d.object(2, "<</Type /Pages /Kids [3 0 R] /Count 1>>")
	d.object(3, fmt.Sprintf(
		"<< /Type /Page /Parent 2 0 R /MediaBox [0 0 200 200] /Contents 4 0 R /Resources << /Note (%s) >> >>",
		strings.Repeat("x", 30_000)))
	d.stream(4, "<< /Length 4 >>", []byte("q Q"))
	source := d.finish("<< /Size 5 /Root 1 0 R >>")

	doc, err := NewDocument(WithLimits(Limits{MaxOutputBytes: 20_000}))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := doc.SetSourceBytes(source); err != nil {
		t.Fatal(err)
	}
	tpl, err := doc.ImportPage(1)
	if err != nil {
		t.Fatal(err)
	}
	if err := doc.AddPage(OrientationPortrait, PageSizeA4, 0); err != nil {
		t.Fatal(err)
	}
	if _, err := doc.UseTemplate(tpl); err != nil {
		t.Fatal(err)
	}
	if _, err := doc.Output(); !errors.Is(err, ErrOutputSizeExceeded) {
		t.Fatalf("got %v, want ErrOutputSizeExceeded", err)
	}
}
