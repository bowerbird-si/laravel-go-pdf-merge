package pdfmerge

import (
	"bytes"
	"compress/zlib"
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

type synthPageSpec struct {
	mediaBox   [4]float64
	cropBox    *[4]float64
	trimBox    *[4]float64
	rotate     int
	content    string
	multiPart  []string
	compress   bool
	linkURI    string
	linkRect   [4]float64
	linkQuads  []float64
	inheritBox bool
}

// buildSyntheticPDF constructs a valid classic-xref PDF 1.4 document with synthetic content.
func buildSyntheticPDF(t *testing.T, pages []synthPageSpec) []byte {
	t.Helper()
	var buf bytes.Buffer
	offsets := map[int]int{}
	nextObj := 1
	alloc := func() int {
		n := nextObj
		nextObj++
		return n
	}
	writeObj := func(n int, body string) {
		offsets[n] = buf.Len()
		fmt.Fprintf(&buf, "%d 0 obj\n%s\nendobj\n", n, body)
	}

	buf.WriteString("%PDF-1.4\n")
	catalogObj := alloc()
	pagesObj := alloc()
	fontObj := alloc()
	resObj := alloc()

	pageObjNums := make([]int, len(pages))
	for i, pg := range pages {
		pageObjNums[i] = alloc()
		var contentRefs []int
		if len(pg.multiPart) > 0 {
			for _, part := range pg.multiPart {
				cObj := alloc()
				contentRefs = append(contentRefs, cObj)
				writeStreamObj(&buf, offsets, cObj, []byte(part), pg.compress)
			}
		} else {
			cObj := alloc()
			contentRefs = append(contentRefs, cObj)
			writeStreamObj(&buf, offsets, cObj, []byte(pg.content), pg.compress)
		}

		var annotObj int
		if pg.linkURI != "" {
			annotObj = alloc()
			var qp string
			if len(pg.linkQuads) > 0 {
				var qps []string
				for _, v := range pg.linkQuads {
					qps = append(qps, fmt.Sprintf("%.2f", v))
				}
				qp = fmt.Sprintf(" /QuadPoints [%s]", strings.Join(qps, " "))
			}
			writeObj(annotObj, fmt.Sprintf(
				"<</Type /Annot /Subtype /Link /Rect [%.2f %.2f %.2f %.2f] /Border [0 0 0] /A <</S /URI /URI (%s)>>%s>>",
				pg.linkRect[0], pg.linkRect[1], pg.linkRect[2], pg.linkRect[3],
				EscapeString(pg.linkURI), qp,
			))
		}

		var dict strings.Builder
		fmt.Fprintf(&dict, "<</Type /Page /Parent %d 0 R", pagesObj)
		if !pg.inheritBox {
			fmt.Fprintf(&dict, " /MediaBox [%.2f %.2f %.2f %.2f]", pg.mediaBox[0], pg.mediaBox[1], pg.mediaBox[2], pg.mediaBox[3])
			fmt.Fprintf(&dict, " /Resources %d 0 R", resObj)
		}
		if pg.cropBox != nil {
			fmt.Fprintf(&dict, " /CropBox [%.2f %.2f %.2f %.2f]", pg.cropBox[0], pg.cropBox[1], pg.cropBox[2], pg.cropBox[3])
		}
		if pg.trimBox != nil {
			fmt.Fprintf(&dict, " /TrimBox [%.2f %.2f %.2f %.2f]", pg.trimBox[0], pg.trimBox[1], pg.trimBox[2], pg.trimBox[3])
		}
		if pg.rotate != 0 {
			fmt.Fprintf(&dict, " /Rotate %d", pg.rotate)
		}
		if len(contentRefs) == 1 {
			fmt.Fprintf(&dict, " /Contents %d 0 R", contentRefs[0])
		} else {
			dict.WriteString(" /Contents [")
			for _, ref := range contentRefs {
				fmt.Fprintf(&dict, "%d 0 R ", ref)
			}
			dict.WriteByte(']')
		}
		if annotObj != 0 {
			fmt.Fprintf(&dict, " /Annots [%d 0 R]", annotObj)
		}
		dict.WriteString(">>")
		writeObj(pageObjNums[i], dict.String())
	}

	writeObj(fontObj, "<</Type /Font /Subtype /Type1 /BaseFont /Helvetica>>")
	writeObj(resObj, fmt.Sprintf("<</Font <</F1 %d 0 R>>>>", fontObj))

	var kids strings.Builder
	for _, n := range pageObjNums {
		fmt.Fprintf(&kids, "%d 0 R ", n)
	}
	writeObj(pagesObj, fmt.Sprintf(
		"<</Type /Pages /Kids [%s] /Count %d /MediaBox [0 0 612 792] /Resources %d 0 R>>",
		kids.String(), len(pageObjNums), resObj,
	))
	writeObj(catalogObj, fmt.Sprintf("<</Type /Catalog /Pages %d 0 R>>", pagesObj))

	xrefPos := buf.Len()
	fmt.Fprintf(&buf, "xref\n0 %d\n0000000000 65535 f \n", nextObj)
	for i := 1; i < nextObj; i++ {
		fmt.Fprintf(&buf, "%010d 00000 n \n", offsets[i])
	}
	fmt.Fprintf(&buf, "trailer\n<</Size %d /Root %d 0 R>>\nstartxref\n%d\n%%%%EOF\n", nextObj, catalogObj, xrefPos)
	return buf.Bytes()
}

func writeStreamObj(buf *bytes.Buffer, offsets map[int]int, objNum int, raw []byte, compress bool) {
	payload := raw
	filter := ""
	if compress {
		var zb bytes.Buffer
		zw := zlib.NewWriter(&zb)
		_, _ = zw.Write(raw)
		_ = zw.Close()
		payload = zb.Bytes()
		filter = "/Filter /FlateDecode "
	}
	offsets[objNum] = buf.Len()
	fmt.Fprintf(buf, "%d 0 obj\n<<%s/Length %d>>\nstream\n", objNum, filter, len(payload))
	buf.Write(payload)
	buf.WriteString("\nendstream\nendobj\n")
}

// buildPDF15WithXrefAndObjStm builds a PDF 1.5 file using a compressed /ObjStm and PNG-Up predicted /XRef stream.
func buildPDF15WithXrefAndObjStm(t *testing.T) []byte {
	t.Helper()
	var buf bytes.Buffer
	buf.WriteString("%PDF-1.5\n")

	// Object 1 (catalog) and Object 2 (pages) and Object 3 (page) stored inside ObjStm 5!
	// Object 4 (content stream) stored uncompressed.
	contentRaw := []byte("BT /F1 12 Tf 50 700 Td (Compressed ObjStm Page) Tj ET")
	off4 := buf.Len()
	fmt.Fprintf(&buf, "4 0 obj\n<</Length %d>>\nstream\n", len(contentRaw))
	buf.Write(contentRaw)
	buf.WriteString("\nendstream\nendobj\n")

	obj1Body := "<</Type /Catalog /Pages 2 0 R>>"
	obj2Body := "<</Type /Pages /Kids [3 0 R] /Count 1>>"
	obj3Body := "<</Type /Page /Parent 2 0 R /MediaBox [0 0 400 600] /Contents 4 0 R>>"

	var body bytes.Buffer
	rel1 := body.Len()
	body.WriteString(obj1Body + "\n")
	rel2 := body.Len()
	body.WriteString(obj2Body + "\n")
	rel3 := body.Len()
	body.WriteString(obj3Body + "\n")

	header := fmt.Sprintf("1 %d 2 %d 3 %d ", rel1, rel2, rel3)
	objStmPlain := append([]byte(header), body.Bytes()...)

	var objStmZ bytes.Buffer
	zw := zlib.NewWriter(&objStmZ)
	_, _ = zw.Write(objStmPlain)
	_ = zw.Close()

	off5 := buf.Len()
	fmt.Fprintf(&buf, "5 0 obj\n<</Type /ObjStm /N 3 /First %d /Filter /FlateDecode /Length %d>>\nstream\n",
		len(header), objStmZ.Len())
	buf.Write(objStmZ.Bytes())
	buf.WriteString("\nendstream\nendobj\n")

	// Object 6: XRef stream covering objects 0..6, /W [1 2 1] = 4 bytes per entry, PNG Up predictor (12).
	off6 := buf.Len()
	entries := [][4]byte{
		{0, 0, 0, 255},                      // 0: free
		{2, 0, 5, 0},                        // 1: compressed in ObjStm 5, idx 0
		{2, 0, 5, 1},                        // 2: compressed in ObjStm 5, idx 1
		{2, 0, 5, 2},                        // 3: compressed in ObjStm 5, idx 2
		{1, byte(off4 >> 8), byte(off4), 0}, // 4: uncompressed at off4
		{1, byte(off5 >> 8), byte(off5), 0}, // 5: uncompressed at off5
		{1, byte(off6 >> 8), byte(off6), 0}, // 6: uncompressed at off6 (self)
	}
	var rawXref bytes.Buffer
	prev := [4]byte{}
	for _, row := range entries {
		rawXref.WriteByte(2) // PNG Up filter
		for j := 0; j < 4; j++ {
			rawXref.WriteByte(byte(row[j] - prev[j]))
		}
		prev = row
	}
	var xrefZ bytes.Buffer
	zw2 := zlib.NewWriter(&xrefZ)
	_, _ = zw2.Write(rawXref.Bytes())
	_ = zw2.Close()

	fmt.Fprintf(&buf,
		"6 0 obj\n<</Type /XRef /Size 7 /Root 1 0 R /W [1 2 1] /Filter /FlateDecode /DecodeParms <</Predictor 12 /Columns 4>> /Length %d>>\nstream\n",
		xrefZ.Len(),
	)
	buf.Write(xrefZ.Bytes())
	buf.WriteString("\nendstream\nendobj\n")
	fmt.Fprintf(&buf, "startxref\n%d\n%%%%EOF\n", off6)
	return buf.Bytes()
}

func TestPDF15XrefStreamAndObjStmImport(t *testing.T) {
	pdf15 := buildPDF15WithXrefAndObjStm(t)

	p, err := ParseBytes(pdf15)
	if err != nil {
		t.Fatalf("ParseBytes failed: %v", err)
	}
	r, err := NewReader(p)
	if err != nil {
		t.Fatal(err)
	}
	ver, err := r.PDFVersion()
	if err != nil || ver != "1.5" {
		t.Fatalf("PDFVersion got (%q, %v), want 1.5", ver, err)
	}
	count, err := r.PageCount()
	if err != nil || count != 1 {
		t.Fatalf("PageCount got (%d, %v), want 1", count, err)
	}
	pg, err := r.Page(1)
	if err != nil {
		t.Fatal(err)
	}
	w, h, ok, err := pg.WidthAndHeight(CropBox, true)
	if err != nil || !ok || w != 400 || h != 600 {
		t.Fatalf("WidthAndHeight got (%v, %v, %v, %v), want (400, 600, true, nil)", w, h, ok, err)
	}
	cs, err := pg.ContentStream()
	if err != nil || !strings.Contains(string(cs), "Compressed ObjStm Page") {
		t.Fatalf("ContentStream got (%q, %v)", cs, err)
	}

	// Now merge it through Merger and re-parse output!
	m, err := NewMerger()
	if err != nil {
		t.Fatal(err)
	}
	if err := m.AddBytes(pdf15, AllPages(), OrientationAuto); err != nil {
		t.Fatal(err)
	}
	if err := m.Merge(); err != nil {
		t.Fatalf("Merge failed: %v", err)
	}
	out, err := m.Output()
	if err != nil {
		t.Fatalf("Output failed: %v", err)
	}

	outParser, err := ParseBytes(out)
	if err != nil {
		t.Fatalf("re-parse output failed: %v", err)
	}
	outReader, err := NewReader(outParser)
	if err != nil {
		t.Fatal(err)
	}
	outCount, err := outReader.PageCount()
	if err != nil || outCount != 1 {
		t.Fatalf("output PageCount got (%d, %v), want 1", outCount, err)
	}
	outVer, err := outReader.PDFVersion()
	if err != nil || outVer != "1.5" {
		t.Fatalf("output PDFVersion got (%q, %v), want 1.5", outVer, err)
	}
}

func TestDocumentImportBoxesRotationLinksAndTemplates(t *testing.T) {
	crop := [4]float64{10, 20, 310, 220}
	trim := [4]float64{15, 25, 305, 215}
	src := buildSyntheticPDF(t, []synthPageSpec{
		{
			mediaBox: [4]float64{0, 0, 400, 300},
			cropBox:  &crop,
			trimBox:  &trim,
			rotate:   90,
			content:  "BT /F1 12 Tf 50 50 Td (Rotated Page) Tj ET",
			compress: true,
			linkURI:  "https://example.test/docs",
			linkRect: [4]float64{20, 30, 120, 60},
			linkQuads: []float64{
				20, 60, 120, 60, 20, 30, 120, 30,
			},
		},
		{
			mediaBox:   [4]float64{0, 0, 595.28, 841.89},
			multiPart:  []string{"q 1 0 0 1 0 0 cm", "BT /F1 12 Tf 72 720 Td (Multi-Stream) Tj ET Q"},
			compress:   true,
			inheritBox: true,
		},
	})

	doc, err := NewDocument(WithUnit(UnitPT))
	if err != nil {
		t.Fatal(err)
	}
	doc.SetTitle("Synthetic Merged Report")
	doc.SetAuthor("Jane Van Placeholder")
	doc.SetCreationDate(time.Date(2026, 12, 16, 12, 0, 0, 0, time.UTC))

	pages, err := doc.SetSourceBytes(src)
	if err != nil || pages != 2 {
		t.Fatalf("SetSourceBytes got (%d, %v), want 2", pages, err)
	}

	// Import page 1 using TrimBox (290x190 rotated 90 -> 190x290 pt).
	tpl1, err := doc.ImportPage(1, WithPageBox(TrimBox), WithImportExternalLinks(true))
	if err != nil {
		t.Fatalf("ImportPage 1 failed: %v", err)
	}
	sz1, err := doc.GetTemplateSize(tpl1, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	if math.Abs(sz1.Width-190) > 1e-6 || math.Abs(sz1.Height-290) > 1e-6 || sz1.Orientation != OrientationPortrait {
		t.Fatalf("sz1 = %+v, want 190x290 P", sz1)
	}

	// Auto-scale height when only width is specified.
	scaled, err := doc.GetTemplateSize(tpl1, 95, 0)
	if err != nil {
		t.Fatal(err)
	}
	if math.Abs(scaled.Height-145) > 1e-6 {
		t.Fatalf("scaled height = %v, want 145", scaled.Height)
	}

	// Create a user overlay stamp template via BeginTemplate/EndTemplate.
	stamp, err := doc.BeginTemplate(100, 40, true)
	if err != nil {
		t.Fatal(err)
	}
	doc.SetDrawColor(200, 0, 0)
	doc.SetLineWidth(1.5)
	if err := doc.WriteRaw("0 0 100 40 re S"); err != nil {
		t.Fatal(err)
	}
	if endID, ok := doc.EndTemplate(); !ok || endID != stamp {
		t.Fatalf("EndTemplate got (%q, %v)", endID, ok)
	}

	if err := doc.AddPage(OrientationPortrait, PageSizeA4, 0); err != nil {
		t.Fatal(err)
	}
	if _, err := doc.UseTemplate(tpl1, WithAdjustPageSize(true)); err != nil {
		t.Fatalf("UseTemplate tpl1 failed: %v", err)
	}
	if _, err := doc.UseTemplate(stamp, WithPosition(20, 20)); err != nil {
		t.Fatalf("UseTemplate stamp failed: %v", err)
	}

	// Import page 2 (inherited MediaBox 612x792 + multi-stream Contents).
	tpl2, err := doc.ImportPage(2, WithPageBox(MediaBox))
	if err != nil {
		t.Fatalf("ImportPage 2 failed: %v", err)
	}
	sz2, err := doc.GetTemplateSize(tpl2, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	if math.Abs(sz2.Width-612) > 1e-6 || math.Abs(sz2.Height-792) > 1e-6 {
		t.Fatalf("sz2 = %+v, want 612x792", sz2)
	}
	if err := doc.AddPage(sz2.Orientation, CustomPageSize(sz2.Width, sz2.Height), 0); err != nil {
		t.Fatal(err)
	}
	if _, err := doc.UseTemplate(tpl2); err != nil {
		t.Fatal(err)
	}

	out, err := doc.Output()
	if err != nil {
		t.Fatalf("Output failed: %v", err)
	}
	if !bytes.HasPrefix(out, []byte("%PDF-1.4\n")) {
		t.Fatalf("expected PDF-1.4 header")
	}

	// Re-parse output and verify structure.
	outP, err := ParseBytes(out)
	if err != nil {
		t.Fatalf("re-parse output failed: %v", err)
	}
	outR, err := NewReader(outP)
	if err != nil {
		t.Fatal(err)
	}
	if cnt, err := outR.PageCount(); err != nil || cnt != 2 {
		t.Fatalf("output pages got (%d, %v), want 2", cnt, err)
	}
	p1, err := outR.Page(1)
	if err != nil {
		t.Fatal(err)
	}
	pw1, ph1, _, err := p1.WidthAndHeight(MediaBox, true)
	if err != nil || math.Abs(pw1-190) > 0.05 || math.Abs(ph1-290) > 0.05 {
		t.Fatalf("page 1 size got (%v, %v, %v), want 190x290", pw1, ph1, err)
	}
	links, err := p1.ExternalLinks(MediaBox)
	if err != nil || len(links) != 1 || links[0].URI != "https://example.test/docs" {
		t.Fatalf("page 1 external links got (%+v, %v)", links, err)
	}
	if len(links[0].QuadPoints) != 8 {
		t.Fatalf("expected 8 quad points, got %d", len(links[0].QuadPoints))
	}
}

func TestMergerMergeAndDuplexMerge(t *testing.T) {
	pdfOne := buildSyntheticPDF(t, []synthPageSpec{
		{mediaBox: [4]float64{0, 0, 595.28, 841.89}, content: "BT (Doc1 P1) Tj ET"},
		{mediaBox: [4]float64{0, 0, 595.28, 841.89}, content: "BT (Doc1 P2) Tj ET"},
		{mediaBox: [4]float64{0, 0, 841.89, 595.28}, content: "BT (Doc1 P3 Landscape) Tj ET"},
	})
	pdfTwo := buildSyntheticPDF(t, []synthPageSpec{
		{mediaBox: [4]float64{0, 0, 612, 792}, content: "BT (Doc2 P1) Tj ET"},
	})

	dir := t.TempDir()
	pathOne := filepath.Join(dir, "one.pdf")
	if err := os.WriteFile(pathOne, pdfOne, 0o600); err != nil {
		t.Fatal(err)
	}

	// Normal merge with page range selection.
	m, err := NewMerger()
	if err != nil {
		t.Fatal(err)
	}
	if m.FileName() != "undefined.pdf" {
		t.Fatalf("default filename got %q", m.FileName())
	}
	sel, err := ParsePageRange("1, 3")
	if err != nil {
		t.Fatal(err)
	}
	if err := m.AddPDF(pathOne, sel, OrientationAuto); err != nil {
		t.Fatal(err)
	}
	if err := m.AddBytes(pdfTwo, AllPages(), OrientationAuto); err != nil {
		t.Fatal(err)
	}
	if err := m.Merge(); err != nil {
		t.Fatalf("Merge failed: %v", err)
	}
	outPath := filepath.Join(dir, "merged.pdf")
	if err := m.Save(outPath); err != nil {
		t.Fatalf("Save failed: %v", err)
	}

	p, err := ParseFile(outPath)
	if err != nil {
		t.Fatal(err)
	}
	r, err := NewReader(p)
	if err != nil {
		t.Fatal(err)
	}
	if cnt, err := r.PageCount(); err != nil || cnt != 3 {
		t.Fatalf("merged page count got (%d, %v), want 3", cnt, err)
	}
	// Page 2 in merged output came from Doc1 P3 (landscape 841.89 x 595.28).
	pg2, err := r.Page(2)
	if err != nil {
		t.Fatal(err)
	}
	w2, h2, _, err := pg2.WidthAndHeight(MediaBox, true)
	if err != nil || w2 <= h2 {
		t.Fatalf("expected page 2 to be landscape, got %vx%v (err=%v)", w2, h2, err)
	}

	// Duplex merge: Doc1 (3 pages -> padded to 4) + Doc2 (1 page -> padded to 2) = 6 pages!
	if _, err := m.Init(); err != nil {
		t.Fatal(err)
	}
	if err := m.AddBytes(pdfOne, AllPages(), OrientationAuto); err != nil {
		t.Fatal(err)
	}
	if err := m.AddString(string(pdfTwo), AllPages(), OrientationAuto); err != nil {
		t.Fatal(err)
	}
	if err := m.DuplexMerge(); err != nil {
		t.Fatalf("DuplexMerge failed: %v", err)
	}
	duplexBytes, err := m.Output()
	if err != nil {
		t.Fatal(err)
	}
	dp, err := ParseBytes(duplexBytes)
	if err != nil {
		t.Fatal(err)
	}
	dr, err := NewReader(dp)
	if err != nil {
		t.Fatal(err)
	}
	if cnt, err := dr.PageCount(); err != nil || cnt != 6 {
		t.Fatalf("duplex merged page count got (%d, %v), want 6", cnt, err)
	}

	// Empty merger returns ErrNoPDFs.
	emptyM, _ := NewMerger()
	if err := emptyM.Merge(); !errors.Is(err, ErrNoPDFs) {
		t.Fatalf("expected ErrNoPDFs, got %v", err)
	}
}

func TestIncrementalXrefPrevAndFaultyShift(t *testing.T) {
	// Faulty subsection header "1 5" starting with free object 0 (matching FPDI FixedReader::fixFaultySubSectionShift).
	base := buildSyntheticPDF(t, []synthPageSpec{
		{mediaBox: [4]float64{0, 0, 300, 400}, content: "BT (Shifted Xref) Tj ET"},
	})
	shifted := bytes.Replace(base, []byte("xref\n0 "), []byte("xref\n1 "), 1)
	p, err := ParseBytes(shifted)
	if err != nil {
		t.Fatal(err)
	}
	r, err := NewReader(p)
	if err != nil {
		t.Fatal(err)
	}
	if cnt, err := r.PageCount(); err != nil || cnt != 1 {
		t.Fatalf("shifted xref PageCount got (%d, %v), want 1", cnt, err)
	}

	// Preamble garbage before %PDF-1.4 (fileHeaderOffset > 0).
	withPreamble := append([]byte("GARBAGE-PREAMBLE\n"), base...)
	p2, err := ParseBytes(withPreamble)
	if err != nil {
		t.Fatal(err)
	}
	r2, err := NewReader(p2)
	if err != nil {
		t.Fatal(err)
	}
	if cnt, err := r2.PageCount(); err != nil || cnt != 1 {
		t.Fatalf("preamble PDF PageCount got (%d, %v), want 1", cnt, err)
	}
}

func TestNameBytes(t *testing.T) {
	if got := EscapeName("text/éx"); got != "text#2f#c3#a9x" {
		t.Fatal(got)
	}
}

func TestFlateFallbacks(t *testing.T) {
	input := []byte{0, 0, 7}
	parser := new(Parser)
	var decoded int64
	_, err := decodeFlateCounted(input, 1024, &decoded, parser)
	if err == nil || parser.covered != 2*int64(len(input)) {
		t.Fatalf("fallback reads %d, error %v", parser.covered, err)
	}
}

func TestRepeatedCompressedBytes(t *testing.T) {
	p := newParser([]byte(" %note\n 42 0 obj"), Limits{MaxRepeatedCompressedBytes: 3}.withDefaults())
	if p.xrefStart(0) != p.xrefStart(7) {
		t.Fatal("object position")
	}
	var produced int64
	_, err := decodeFlateCounted([]byte{0, 0, 7}, 1024, &produced, p)
	if !errors.Is(err, ErrObjectCountExceeded) || p.repeatedBytes != 3 {
		t.Fatalf("reads %d, error %v", p.repeatedBytes, err)
	}
}
