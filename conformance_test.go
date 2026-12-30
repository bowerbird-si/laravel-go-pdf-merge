package pdfmerge_test

import (
	"encoding/hex"
	"encoding/json"
	"errors"
	"math"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"unicode/utf16"

	"github.com/bowerbird-si/laravel-go-pdf-merge"
)

func conformanceDir(t *testing.T) string {
	t.Helper()
	dir := filepath.Join("testdata", "conformance")
	if _, err := os.Stat(filepath.Join(dir, "filters.json")); err != nil {
		t.Fatalf("conformance fixtures missing in %s (run scripts/kit parity sync): %v", dir, err)
	}
	return dir
}

func loadFixtureJSON[T any](t *testing.T, name string) T {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(conformanceDir(t), name))
	if err != nil {
		t.Fatalf("read fixture %s: %v", name, err)
	}
	var out T
	if err := json.Unmarshal(raw, &out); err != nil {
		t.Fatalf("parse fixture %s: %v", name, err)
	}
	return out
}

func loadFixturePDF(t *testing.T, name string) []byte {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(conformanceDir(t), "pdfs", name))
	if err != nil {
		t.Fatalf("read fixture pdf %s: %v", name, err)
	}
	return raw
}

func round4(v float64) float64 {
	r := math.Round(v*10000) / 10000
	if r == 0 {
		return 0
	}
	return r
}

func assertFloatNear(t *testing.T, label string, got, want, tol float64) {
	t.Helper()
	if math.Abs(got-want) > tol {
		t.Errorf("%s: got %.5f, want %.5f (tol %.5f)", label, got, want, tol)
	}
}

func assertFloatSliceNear(t *testing.T, label string, got, want []float64, tol float64) {
	t.Helper()
	if len(got) != len(want) {
		t.Errorf("%s: len got %d (%v), want %d (%v)", label, len(got), got, len(want), want)
		return
	}
	for i := range want {
		if math.Abs(got[i]-want[i]) > tol {
			t.Errorf("%s[%d]: got %.5f, want %.5f (got=%v want=%v)", label, i, got[i], want[i], got, want)
		}
	}
}

// =========================================================================
// 1. Filters Conformance (16 PHP fixtures)
// =========================================================================

type filterFixtureFile struct {
	Count int                 `json:"count"`
	Cases []filterFixtureCase `json:"cases"`
}

type filterFixtureCase struct {
	ID         string `json:"id"`
	Filter     string `json:"filter"`
	InputHex   string `json:"input_hex"`
	OK         bool   `json:"ok"`
	OutputHex  string `json:"output_hex"`
	OutputUTF8 string `json:"output_utf8"`
}

func TestConformanceFilters(t *testing.T) {
	f := loadFixtureJSON[filterFixtureFile](t, "filters.json")
	if len(f.Cases) != f.Count || f.Count == 0 {
		t.Fatalf("filters.json count mismatch: len=%d count=%d", len(f.Cases), f.Count)
	}

	inputs := map[string]struct {
		hex      string
		utf8     string
		leaveEOD bool
	}{
		"flate-basic-zlib":                  {hex: "789cf348cdc9c95728cf2fca49010018ab043d"},
		"flate-empty":                       {hex: ""},
		"flate-corrupt":                     {hex: "deadbeef01020304"},
		"asciihex-basic":                    {utf8: "48656C6C6F20504446>"},
		"asciihex-whitespace-and-odd":       {utf8: "48 65\n6c\t6c 6F 5>"},
		"asciihex-encode-eod":               {utf8: "Hello PDF", leaveEOD: false},
		"asciihex-encode-no-eod":            {utf8: "Hello PDF", leaveEOD: true},
		"ascii85-basic":                     {utf8: "<~87cURD]j7BEbo80~>"},
		"ascii85-zero-tuple-and-whitespace": {utf8: "<~ z \n 87cUR ~>"},
		"ascii85-partial-2":                 {utf8: "5l~>"},
		"ascii85-partial-3":                 {utf8: "5sb~>"},
		"ascii85-partial-4":                 {utf8: "5sdq~>"},
		"ascii85-illegal-char":              {utf8: "87cURv~>"},
		"ascii85-illegal-length":            {utf8: "8~>"},
		"lzw-unsupported-flavour":           {hex: "00010203"},
	}

	for _, tc := range f.Cases {
		t.Run(tc.ID, func(t *testing.T) {
			inp := inputs[tc.ID]
			switch tc.Filter {
			case "FlateDecode":
				raw, err := hex.DecodeString(inp.hex)
				if err != nil {
					t.Fatal(err)
				}
				got, err := pdfmerge.DecodeFlate(raw, 1024*1024)
				if tc.OK {
					if err != nil {
						t.Fatalf("unexpected error: %v", err)
					}
					if hex.EncodeToString(got) != tc.OutputHex {
						t.Fatalf("got hex %s, want %s", hex.EncodeToString(got), tc.OutputHex)
					}
				} else if err == nil {
					t.Fatalf("expected error, got %q", got)
				}

			case "ASCIIHexDecode":
				got, err := pdfmerge.DecodeASCIIHex([]byte(inp.utf8), 1024*1024)
				if tc.OK {
					if err != nil {
						t.Fatalf("unexpected error: %v", err)
					}
					if hex.EncodeToString(got) != tc.OutputHex {
						t.Fatalf("got hex %s, want %s", hex.EncodeToString(got), tc.OutputHex)
					}
				} else if err == nil {
					t.Fatalf("expected error, got %q", got)
				}

			case "ASCIIHexEncode":
				got := string(pdfmerge.EncodeASCIIHex([]byte(inp.utf8), inp.leaveEOD))
				if got != tc.OutputUTF8 {
					t.Fatalf("got %q, want %q", got, tc.OutputUTF8)
				}

			case "ASCII85Decode":
				got, err := pdfmerge.DecodeASCII85([]byte(inp.utf8), 1024*1024)
				if tc.OK {
					if err != nil {
						t.Fatalf("unexpected error: %v", err)
					}
					if hex.EncodeToString(got) != tc.OutputHex {
						t.Fatalf("got hex %s, want %s", hex.EncodeToString(got), tc.OutputHex)
					}
				} else if err == nil {
					t.Fatalf("expected error, got %q", got)
				}

			case "LZWDecode":
				inHex := tc.InputHex
				if inHex == "" {
					inHex = inp.hex
				}
				raw, err := hex.DecodeString(inHex)
				if err != nil {
					t.Fatal(err)
				}
				got, err := pdfmerge.DecodeLZW(raw, 1024*1024)
				if tc.OK {
					if err != nil {
						t.Fatalf("unexpected error: %v", err)
					}
					if hex.EncodeToString(got) != tc.OutputHex {
						t.Fatalf("got hex %s, want %s", hex.EncodeToString(got), tc.OutputHex)
					}
				} else if err == nil {
					t.Fatalf("expected error, got %q", got)
				}

			default:
				t.Fatalf("unknown filter %q", tc.Filter)
			}
		})
	}
}

// =========================================================================
// 2. Parser & XRef Conformance (15 PHP fixtures)
// =========================================================================

type parserXrefFixtureFile struct {
	Count int                     `json:"count"`
	Cases []parserXrefFixtureCase `json:"cases"`
}

type parserXrefFixtureCase struct {
	ID          string `json:"id"`
	Op          string `json:"op"`
	OK          bool   `json:"ok"`
	Output      string `json:"output"`
	OutputHex   string `json:"output_hex"`
	PDFVersion  string `json:"pdf_version"`
	Size        int    `json:"size"`
	ReaderCount int    `json:"reader_count"`
	PageCount   int    `json:"page_count"`
	ErrorCode   int    `json:"error_code"`
}

func TestConformanceParserAndXref(t *testing.T) {
	f := loadFixtureJSON[parserXrefFixtureFile](t, "parser_xref.json")
	if len(f.Cases) != f.Count || f.Count == 0 {
		t.Fatalf("parser_xref.json count mismatch: len=%d count=%d", len(f.Cases), f.Count)
	}

	pdfMap := map[string]string{
		"xref-live_first": "live_first.pdf", "xref-free_first": "free_first.pdf",
		"version-basic-14":                         "basic_single.pdf",
		"version-catalog-override-and-junk-prefix": "quirky_xref.pdf",
		"xref-fixed-table":                         "basic_single.pdf",
		"xref-line-fallback":                       "quirky_xref.pdf",
		"xref-shifted-subsection":                  "shifted_xref.pdf",
		"xref-incremental-prev":                    "incremental_prev.pdf",
		"xref-encrypted-rejected":                  "encrypted.pdf",
		"xref-compressed-stream-php-rejected":      "compressed_xref.pdf",
		"xref-cyclic-prev-rejected":                "cyclic_prev.pdf",
		"parser-cyclic-indirect-ref-error":         "cyclic_ref.pdf",
	}

	for _, tc := range f.Cases {
		t.Run(tc.ID, func(t *testing.T) {
			switch tc.ID {
			case "string-escape-basic":
				got := pdfmerge.EscapeString("a(b)c\\d\r\n\t\b\f")
				if got != tc.Output {
					t.Fatalf("got %q, want %q", got, tc.Output)
				}
			case "string-octal-digits":
				got := pdfmerge.UnescapeString(`\8\18\9\79`)
				if hex.EncodeToString([]byte(got)) != tc.OutputHex {
					t.Fatalf("got %x, want %s", got, tc.OutputHex)
				}
			case "import-overflow-width":
				if !tc.OK || tc.Output != "infinite" {
					t.Fatal("expected infinite FPDI width")
				}
				doc, err := pdfmerge.NewDocument()
				if err != nil {
					t.Fatal(err)
				}
				if _, err = doc.SetSourceBytes(loadFixturePDF(t, "wide_box.pdf")); err != nil {
					t.Fatal(err)
				}
				tpl, err := doc.ImportPage(1)
				if err != nil {
					t.Fatal(err)
				}
				if _, err = doc.GetTemplateSize(tpl, 0, 0); !errors.Is(err, pdfmerge.ErrInvalidDimension) {
					t.Fatalf("template size: %v, want ErrInvalidDimension", err)
				}
			case "string-unescape-escapes-and-octal":
				got := pdfmerge.UnescapeString("Hello\\(\\)\\\\\\n\\r\\t\\b\\f\\101\\60\\\nSplit\\x")
				if hex.EncodeToString([]byte(got)) != tc.OutputHex {
					t.Fatalf("got hex %s, want %s", hex.EncodeToString([]byte(got)), tc.OutputHex)
				}
			case "name-escape-specials":
				got := pdfmerge.EscapeName("My Font#1/A(B)")
				if got != tc.Output {
					t.Fatalf("got %q, want %q", got, tc.Output)
				}
			case "name-unescape-hex":
				got := pdfmerge.UnescapeName("My#20Font#231#2FA#28B#29")
				if got != tc.Output {
					t.Fatalf("got %q, want %q", got, tc.Output)
				}
			case "parser-missing-header-error":
				p, err := pdfmerge.ParseBytes([]byte("not a pdf document at all"))
				if err != nil {
					t.Fatal(err)
				}
				if _, _, err := p.PDFVersion(); err == nil {
					t.Fatalf("expected error on missing PDF header")
				}
			case "xref-compressed-stream-php-rejected":
				// Free PHP FPDI rejects compressed xref streams with code 267; Go natively supports them!
				if tc.OK || tc.ErrorCode != 267 {
					t.Fatalf("expected PHP fixture to fail with 267, got ok=%v code=%d", tc.OK, tc.ErrorCode)
				}
				p, err := pdfmerge.ParseBytes(loadFixturePDF(t, pdfMap[tc.ID]))
				if err != nil {
					t.Fatal(err)
				}
				r, err := pdfmerge.NewReader(p)
				if err != nil {
					t.Fatal(err)
				}
				cnt, err := r.PageCount()
				if err != nil || cnt < 1 {
					t.Fatalf("expected Go to parse compressed_xref.pdf, got cnt=%d err=%v", cnt, err)
				}
				pg, err := r.Page(1)
				if err != nil {
					t.Fatalf("compressed_xref.pdf page 1 failed: %v", err)
				}
				if _, err := pg.ContentStream(); err != nil {
					t.Fatalf("compressed_xref.pdf content stream failed: %v", err)
				}
			case "xref-live_first", "xref-free_first", "parser-cyclic-indirect-ref-error":
				p, err := pdfmerge.ParseBytes(loadFixturePDF(t, pdfMap[tc.ID]))
				if err != nil {
					t.Fatal(err)
				}
				r, err := pdfmerge.NewReader(p)
				if err != nil {
					t.Fatal(err)
				}
				pg, err := r.Page(1)
				if err == nil {
					_, err = pg.Dictionary()
				}
				if (err == nil) != tc.OK {
					t.Fatalf("page dictionary: %v, want success %t", err, tc.OK)
				}
			default:
				pdfName := pdfMap[tc.ID]
				p, err := pdfmerge.ParseBytes(loadFixturePDF(t, pdfName))
				if err != nil {
					t.Fatal(err)
				}
				r, err := pdfmerge.NewReader(p)
				if err != nil {
					t.Fatal(err)
				}
				if tc.Op == "pdf_version" {
					ver, err := r.PDFVersion()
					if err != nil || ver != tc.PDFVersion {
						t.Fatalf("PDFVersion got (%q, %v), want %q", ver, err, tc.PDFVersion)
					}
					return
				}
				// xref_summary
				size, err := p.XrefSize()
				if !tc.OK {
					if err == nil {
						t.Fatalf("expected error for %s", tc.ID)
					}
					return
				}
				if err != nil {
					t.Fatalf("XrefSize unexpected error: %v", err)
				}
				sections, err := p.XrefSectionCount()
				if err != nil {
					t.Fatalf("XrefSectionCount failed: %v", err)
				}
				cnt, err := r.PageCount()
				if err != nil {
					t.Fatalf("PageCount failed: %v", err)
				}
				ver, err := r.PDFVersion()
				if err != nil {
					t.Fatalf("PDFVersion failed: %v", err)
				}
				if size != tc.Size {
					t.Errorf("size got %d, want %d", size, tc.Size)
				}
				if sections != tc.ReaderCount {
					t.Errorf("reader_count got %d, want %d", sections, tc.ReaderCount)
				}
				if cnt != tc.PageCount {
					t.Errorf("page_count got %d, want %d", cnt, tc.PageCount)
				}
				if ver != tc.PDFVersion {
					t.Errorf("pdf_version got %q, want %q", ver, tc.PDFVersion)
				}
			}
		})
	}
}

// =========================================================================
// 3. Reader & Pages Conformance (14 PHP fixtures)
// =========================================================================

type readerPagesFixtureFile struct {
	Count int                      `json:"count"`
	Cases []readerPagesFixtureCase `json:"cases"`
}

type readerPagesFixtureCase struct {
	ID            string               `json:"id"`
	Op            string               `json:"op"`
	PDF           string               `json:"pdf"`
	OK            bool                 `json:"ok"`
	PDFVersion    string               `json:"pdf_version"`
	PageCount     int                  `json:"page_count"`
	Boxes         map[string][]float64 `json:"boxes"`
	Rotation      int                  `json:"rotation"`
	CropBox       []float64            `json:"crop_box"`
	WidthHeight   []float64            `json:"width_height"`
	ContentStream string               `json:"content_stream"`
	HasResources  bool                 `json:"has_resources"`
	Pages         []json.RawMessage    `json:"pages"`
}

func TestConformanceReaderPages(t *testing.T) {
	f := loadFixtureJSON[readerPagesFixtureFile](t, "reader_pages.json")
	if len(f.Cases) != f.Count || f.Count == 0 {
		t.Fatalf("reader_pages.json count mismatch: len=%d count=%d", len(f.Cases), f.Count)
	}

	pageArg := map[string]struct {
		page     int
		fallback bool
	}{
		"page-boxes-all-explicit":   {page: 1, fallback: true},
		"page-boxes-fallback-true":  {page: 2, fallback: true},
		"page-boxes-fallback-false": {page: 2, fallback: false},
		"page-inherited-attributes": {page: 3},
		"page-content-array-concat": {page: 2},
		"page-length-past-end":      {page: 1},
		"page-out-of-range-zero":    {page: 0},
		"page-out-of-range-high":    {page: 2},
		"page-cyclic-pages-tree":    {page: 1},
	}

	for _, tc := range f.Cases {
		t.Run(tc.ID, func(t *testing.T) {
			p, err := pdfmerge.ParseBytes(loadFixturePDF(t, tc.PDF))
			if err != nil {
				t.Fatal(err)
			}
			r, err := pdfmerge.NewReader(p)
			if err != nil {
				t.Fatal(err)
			}

			switch tc.Op {
			case "document_summary":
				ver, err := r.PDFVersion()
				if err != nil || ver != tc.PDFVersion {
					t.Fatalf("version got (%q, %v), want %q", ver, err, tc.PDFVersion)
				}
				cnt, err := r.PageCount()
				if err != nil || cnt != tc.PageCount {
					t.Fatalf("page_count got (%d, %v), want %d", cnt, err, tc.PageCount)
				}

			case "page_boxes":
				arg := pageArg[tc.ID]
				pg, err := r.Page(arg.page)
				if err != nil {
					t.Fatal(err)
				}
				for _, box := range pdfmerge.AllPageBoxes() {
					rect, ok, err := pg.Boundary(box, arg.fallback)
					if err != nil {
						t.Fatalf("Boundary(%s): %v", box, err)
					}
					want := tc.Boxes[string(box)]
					if want == nil {
						if ok {
							t.Errorf("box %s: got %+v, want nil", box, rect)
						}
					} else {
						if !ok {
							t.Errorf("box %s: missing, want %v", box, want)
						} else {
							got := []float64{round4(rect.LLX), round4(rect.LLY), round4(rect.URX), round4(rect.URY)}
							assertFloatSliceNear(t, string(box), got, want, 1e-3)
						}
					}
				}

			case "page_summary":
				arg := pageArg[tc.ID]
				pg, err := r.Page(arg.page)
				if !tc.OK {
					if err == nil {
						t.Fatalf("expected error for %s", tc.ID)
					}
					return
				}
				if err != nil {
					t.Fatalf("Page(%d): %v", arg.page, err)
				}
				rot, err := pg.Rotation()
				if err != nil || rot != tc.Rotation {
					t.Errorf("rotation got (%d, %v), want %d", rot, err, tc.Rotation)
				}
				crop, ok, err := pg.Boundary(pdfmerge.CropBox, true)
				if err != nil || !ok {
					t.Fatalf("CropBox got (%v, %v)", ok, err)
				}
				assertFloatSliceNear(t, "crop_box", []float64{crop.LLX, crop.LLY, crop.URX, crop.URY}, tc.CropBox, 1e-3)
				w, h, _, err := pg.WidthAndHeight(pdfmerge.CropBox, true)
				if err != nil {
					t.Fatal(err)
				}
				assertFloatSliceNear(t, "width_height", []float64{w, h}, tc.WidthHeight, 1e-3)
				cs, err := pg.ContentStream()
				if err != nil || string(cs) != tc.ContentStream {
					t.Errorf("content_stream got (%q, %v), want %q", string(cs), err, tc.ContentStream)
				}
				_, hasRes, err := pg.Attribute("Resources", true)
				if err != nil || hasRes != tc.HasResources {
					t.Errorf("has_resources got (%v, %v), want %v", hasRes, err, tc.HasResources)
				}

			case "all_pages_summary":
				cnt, err := r.PageCount()
				if err != nil || cnt != tc.PageCount {
					t.Fatalf("page_count got (%d, %v), want %d", cnt, err, tc.PageCount)
				}
				for i, raw := range tc.Pages {
					var want struct {
						Page          int       `json:"page"`
						Rotation      int       `json:"rotation"`
						CropBox       []float64 `json:"crop_box"`
						WidthHeight   []float64 `json:"width_height"`
						ContentStream string    `json:"content_stream"`
					}
					if err := json.Unmarshal(raw, &want); err != nil {
						t.Fatal(err)
					}
					pg, err := r.Page(want.Page)
					if err != nil {
						t.Fatalf("page %d: %v", want.Page, err)
					}
					rot, err := pg.Rotation()
					if err != nil || rot != want.Rotation {
						t.Errorf("page %d rotation got (%d, %v), want %d", i+1, rot, err, want.Rotation)
					}
					crop, _, err := pg.Boundary(pdfmerge.CropBox, true)
					if err != nil {
						t.Fatal(err)
					}
					assertFloatSliceNear(t, "crop_box", []float64{crop.LLX, crop.LLY, crop.URX, crop.URY}, want.CropBox, 1e-3)
					w, h, _, err := pg.WidthAndHeight(pdfmerge.CropBox, true)
					if err != nil {
						t.Fatal(err)
					}
					assertFloatSliceNear(t, "width_height", []float64{w, h}, want.WidthHeight, 1e-3)
					cs, err := pg.ContentStream()
					if err != nil || string(cs) != want.ContentStream {
						t.Errorf("page %d content_stream got (%q, %v), want %q", i+1, string(cs), err, want.ContentStream)
					}
				}

			case "external_links":
				for _, raw := range tc.Pages {
					var want struct {
						Page  int            `json:"page"`
						Links []expectedLink `json:"links"`
					}
					if err := json.Unmarshal(raw, &want); err != nil {
						t.Fatal(err)
					}
					pg, err := r.Page(want.Page)
					if err != nil {
						t.Fatal(err)
					}
					gotLinks, err := pg.ExternalLinks(pdfmerge.CropBox)
					if err != nil {
						t.Fatal(err)
					}
					assertLinksMatch(t, gotLinks, want.Links)
				}
			}
		})
	}
}

// =========================================================================
// Shared Output PDF Structural Inspector (matches generate.php inspect_output_pdf)
// =========================================================================

type expectedLink struct {
	URI        string    `json:"uri"`
	Rect       []float64 `json:"rect"`
	QuadPoints []float64 `json:"quad_points"`
}

type expectedXObject struct {
	Subtype              string    `json:"subtype"`
	FormType             int       `json:"form_type"`
	BBox                 []float64 `json:"bbox"`
	Matrix               []float64 `json:"matrix"`
	HasTransparencyGroup bool      `json:"has_transparency_group"`
	ResourceKeys         []string  `json:"resource_keys"`
	ContentStream        string    `json:"content_stream"`
}

type expectedOutputPage struct {
	MediaBox      []float64                  `json:"media_box"`
	Rotation      int                        `json:"rotation"`
	ContentStream string                     `json:"content_stream"`
	XObjects      map[string]expectedXObject `json:"xobjects"`
	Links         []expectedLink             `json:"links"`
}

type expectedOutputPDF struct {
	PDFVersion string               `json:"pdf_version"`
	PageCount  int                  `json:"page_count"`
	Info       json.RawMessage      `json:"info"`
	Pages      []expectedOutputPage `json:"pages"`
}

type expectedSize struct {
	Width       float64 `json:"width"`
	Height      float64 `json:"height"`
	Orientation string  `json:"orientation"`
}

func assertLinksMatch(t *testing.T, got []pdfmerge.ExternalLink, want []expectedLink) {
	t.Helper()
	if len(got) != len(want) {
		t.Fatalf("links len got %d, want %d", len(got), len(want))
	}
	for i := range want {
		if got[i].URI != want[i].URI {
			t.Errorf("link[%d] URI got %q, want %q", i, got[i].URI, want[i].URI)
		}
		assertFloatSliceNear(t, "link rect", []float64{got[i].Rect.LLX, got[i].Rect.LLY, got[i].Rect.URX, got[i].Rect.URY}, want[i].Rect, 0.05)
		assertFloatSliceNear(t, "link quad_points", got[i].QuadPoints, want[i].QuadPoints, 0.05)
	}
}

func decodePDFTextString(v pdfmerge.Value) string {
	switch s := v.(type) {
	case pdfmerge.String:
		raw := s.Unescape()
		if strings.HasPrefix(raw, "\xFE\xFF") && len(raw)%2 == 0 {
			u16 := make([]uint16, (len(raw)-2)/2)
			for i := range u16 {
				u16[i] = uint16(raw[2+2*i])<<8 | uint16(raw[2+2*i+1])
			}
			return string(utf16.Decode(u16))
		}
		return raw
	default:
		return ""
	}
}

func assertOutputPDFMatches(t *testing.T, pdfBytes []byte, want expectedOutputPDF) {
	t.Helper()
	p, err := pdfmerge.ParseBytes(pdfBytes)
	if err != nil {
		t.Fatalf("re-parse output PDF failed: %v", err)
	}
	r, err := pdfmerge.NewReader(p)
	if err != nil {
		t.Fatal(err)
	}

	ver, err := r.PDFVersion()
	if err != nil || ver != want.PDFVersion {
		t.Errorf("output pdf_version got (%q, %v), want %q", ver, err, want.PDFVersion)
	}
	cnt, err := r.PageCount()
	if err != nil || cnt != want.PageCount {
		t.Fatalf("output page_count got (%d, %v), want %d", cnt, err, want.PageCount)
	}

	// Info metadata (PHP encodes empty associative array as `[]`).
	wantInfo := map[string]string{}
	_ = json.Unmarshal(want.Info, &wantInfo)
	if len(wantInfo) > 0 {
		trailer, err := p.Trailer()
		if err != nil {
			t.Fatal(err)
		}
		infoVal, err := p.Resolve(trailer.Get("Info"))
		if err != nil {
			t.Fatal(err)
		}
		infoDict, ok := infoVal.(*pdfmerge.Dictionary)
		if !ok {
			t.Fatalf("expected /Info dictionary")
		}
		for k, wantV := range wantInfo {
			v, err := p.Resolve(infoDict.Get(k))
			if err != nil {
				t.Fatal(err)
			}
			if gotV := decodePDFTextString(v); gotV != wantV {
				t.Errorf("Info/%s got %q, want %q", k, gotV, wantV)
			}
		}
	}

	for i, wantPg := range want.Pages {
		pg, err := r.Page(i + 1)
		if err != nil {
			t.Fatalf("output page %d: %v", i+1, err)
		}
		mb, ok, err := pg.Boundary(pdfmerge.MediaBox, true)
		if err != nil || !ok {
			t.Fatalf("output page %d MediaBox: %v", i+1, err)
		}
		assertFloatSliceNear(t, "media_box", []float64{mb.LLX, mb.LLY, mb.URX, mb.URY}, wantPg.MediaBox, 0.05)

		rot, err := pg.Rotation()
		if err != nil || rot != wantPg.Rotation {
			t.Errorf("page %d rotation got (%d, %v), want %d", i+1, rot, err, wantPg.Rotation)
		}

		cs, err := pg.ContentStream()
		if err != nil {
			t.Fatal(err)
		}
		if string(cs) != wantPg.ContentStream {
			t.Errorf("page %d content_stream:\n got: %q\nwant: %q", i+1, string(cs), wantPg.ContentStream)
		}

		// Inspect XObjects
		resVal, hasRes, err := pg.Attribute("Resources", true)
		if err != nil {
			t.Fatal(err)
		}
		gotXObjs := map[string]*pdfmerge.Stream{}
		if hasRes {
			resResolved, err := p.Resolve(resVal)
			if err != nil {
				t.Fatal(err)
			}
			if resDict, ok := resResolved.(*pdfmerge.Dictionary); ok {
				xobjVal, err := p.Resolve(resDict.Get("XObject"))
				if err != nil {
					t.Fatal(err)
				}
				if xobjDict, ok := xobjVal.(*pdfmerge.Dictionary); ok {
					for _, e := range xobjDict.Entries {
						resolved, err := p.Resolve(e.Value)
						if err != nil {
							t.Fatal(err)
						}
						if stm, ok := resolved.(*pdfmerge.Stream); ok {
							gotXObjs[e.Key] = stm
						}
					}
				}
			}
		}
		if len(gotXObjs) != len(wantPg.XObjects) {
			t.Fatalf("page %d XObject count got %d, want %d", i+1, len(gotXObjs), len(wantPg.XObjects))
		}
		for name, wantXO := range wantPg.XObjects {
			stm, ok := gotXObjs[name]
			if !ok {
				t.Fatalf("page %d missing XObject %s", i+1, name)
			}
			if sub, _ := p.Resolve(stm.Dict.Get("Subtype")); sub != (pdfmerge.Name{Value: wantXO.Subtype}) {
				t.Errorf("XObject %s Subtype got %v, want %s", name, sub, wantXO.Subtype)
			}
			if ft, _ := p.Resolve(stm.Dict.Get("FormType")); ft != (pdfmerge.Integer{Value: int64(wantXO.FormType)}) {
				t.Errorf("XObject %s FormType got %v, want %d", name, ft, wantXO.FormType)
			}
			bbox, err := pdfmerge.RectangleFromValue(stm.Dict.Get("BBox"), p)
			if err != nil {
				t.Fatalf("XObject %s BBox: %v", name, err)
			}
			assertFloatSliceNear(t, name+" BBox", []float64{bbox.LLX, bbox.LLY, bbox.URX, bbox.URY}, wantXO.BBox, 0.05)

			matVal, _ := p.Resolve(stm.Dict.Get("Matrix"))
			if wantXO.Matrix == nil {
				if _, isNull := matVal.(pdfmerge.Null); !isNull {
					t.Errorf("XObject %s Matrix got %v, want nil", name, matVal)
				}
			} else {
				matArr, ok := matVal.(*pdfmerge.Array)
				if !ok {
					t.Fatalf("XObject %s expected Matrix array, got %T", name, matVal)
				}
				var gotMat []float64
				for _, item := range matArr.Items {
					rv, _ := p.Resolve(item)
					fv, _ := pdfmerge.NumericFloat(rv)
					gotMat = append(gotMat, fv)
				}
				assertFloatSliceNear(t, name+" Matrix", gotMat, wantXO.Matrix, 1e-3)
			}

			grpVal, _ := p.Resolve(stm.Dict.Get("Group"))
			hasTransp := false
			if gd, ok := grpVal.(*pdfmerge.Dictionary); ok {
				if sv, _ := p.Resolve(gd.Get("S")); sv == (pdfmerge.Name{Value: "Transparency"}) {
					hasTransp = true
				}
			}
			if hasTransp != wantXO.HasTransparencyGroup {
				t.Errorf("XObject %s has_transparency_group got %v, want %v", name, hasTransp, wantXO.HasTransparencyGroup)
			}

			var gotResKeys []string
			if xrVal, err := p.Resolve(stm.Dict.Get("Resources")); err == nil {
				if xrd, ok := xrVal.(*pdfmerge.Dictionary); ok {
					for _, e := range xrd.Entries {
						gotResKeys = append(gotResKeys, e.Key)
					}
					slices.Sort(gotResKeys)
				}
			}
			if !slices.Equal(gotResKeys, wantXO.ResourceKeys) {
				t.Errorf("XObject %s resource_keys got %v, want %v", name, gotResKeys, wantXO.ResourceKeys)
			}

			xoStream, err := stm.UnfilteredBytes()
			if err != nil {
				t.Fatalf("XObject %s UnfilteredBytes: %v", name, err)
			}
			if string(xoStream) != wantXO.ContentStream {
				t.Errorf("XObject %s content_stream:\n got: %q\nwant: %q", name, string(xoStream), wantXO.ContentStream)
			}
		}

		// Inspect links
		gotLinks, err := pg.ExternalLinks(pdfmerge.MediaBox)
		if err != nil {
			t.Fatal(err)
		}
		assertLinksMatch(t, gotLinks, wantPg.Links)
	}
}

// =========================================================================
// 4. FPDI Import, Templates & FPDF Writer Conformance (15 PHP fixtures)
// =========================================================================

type fpdiFixtureFile struct {
	Count int               `json:"count"`
	Cases []fpdiFixtureCase `json:"cases"`
}

type fpdiFixtureCase struct {
	ID           string             `json:"id"`
	OK           bool               `json:"ok"`
	SourceCounts []int              `json:"source_counts"`
	UsedSizes    []expectedSize     `json:"used_sizes"`
	SizeQueries  []expectedSize     `json:"size_queries"`
	DedupSameID  *bool              `json:"dedup_same_id"`
	Output       *expectedOutputPDF `json:"output"`
}

type fpdiCaseSpec struct {
	unit        pdfmerge.Unit
	orientation pdfmerge.Orientation
	size        pdfmerge.PageSize
	compress    bool
	metadata    map[string]string
	steps       []fpdiStep
	sizeQueries []fpdiSizeQuery
	checkDedup  bool
}

type fpdiStep struct {
	op             string
	pdf            string
	alias          string
	page           int
	box            pdfmerge.PageBox
	groupXObject   *bool
	importLinks    bool
	orientation    pdfmerge.Orientation
	size           pdfmerge.PageSize
	rotation       int
	x, y           float64
	width, height  *float64
	adjustPageSize bool
}

type fpdiSizeQuery struct {
	alias  string
	width  *float64
	height *float64
}

func ptrFloat(v float64) *float64 { return &v }
func ptrBool(v bool) *bool        { return &v }

func TestConformanceFPDIImportAndWriter(t *testing.T) {
	f := loadFixtureJSON[fpdiFixtureFile](t, "fpdi_import.json")
	if len(f.Cases) != f.Count || f.Count == 0 {
		t.Fatalf("fpdi_import.json count mismatch: len=%d count=%d", len(f.Cases), f.Count)
	}

	specs := map[string]fpdiCaseSpec{
		"import-basic-a4-mm": {
			unit: pdfmerge.UnitMM, orientation: pdfmerge.OrientationPortrait, size: pdfmerge.PageSizeA4, compress: false,
			steps: []fpdiStep{
				{op: "set_source", pdf: "basic_single.pdf"},
				{op: "import_page", alias: "p1", page: 1, box: pdfmerge.CropBox, groupXObject: ptrBool(true)},
				{op: "add_page", orientation: pdfmerge.OrientationPortrait, size: pdfmerge.PageSizeA4},
				{op: "use_template", alias: "p1"},
			},
		},
		"import-boxes-and-adjust-page-size-pt": {
			unit: pdfmerge.UnitPT, orientation: pdfmerge.OrientationPortrait, size: pdfmerge.PageSizeA4, compress: true,
			steps: []fpdiStep{
				{op: "set_source", pdf: "multi_page_boxes.pdf"},
				{op: "import_page", alias: "crop", page: 1, box: pdfmerge.CropBox, groupXObject: ptrBool(true)},
				{op: "import_page", alias: "trim", page: 1, box: pdfmerge.TrimBox, groupXObject: ptrBool(false)},
				{op: "import_page", alias: "multi", page: 2, box: pdfmerge.MediaBox, groupXObject: ptrBool(true)},
				{op: "add_page"},
				{op: "use_template", alias: "crop", adjustPageSize: true},
				{op: "add_page"},
				{op: "use_template", alias: "trim", adjustPageSize: true},
				{op: "add_page"},
				{op: "use_template", alias: "multi", adjustPageSize: true},
			},
		},
		"import-rotations-all-angles": {
			unit: pdfmerge.UnitPT, orientation: pdfmerge.OrientationPortrait, size: pdfmerge.PageSizeA4, compress: false,
			steps: []fpdiStep{
				{op: "set_source", pdf: "rotations.pdf"},
				{op: "import_page", alias: "r0", page: 1},
				{op: "import_page", alias: "r90", page: 2},
				{op: "import_page", alias: "r180", page: 3},
				{op: "import_page", alias: "r270", page: 4},
				{op: "add_page"}, {op: "use_template", alias: "r0", adjustPageSize: true},
				{op: "add_page"}, {op: "use_template", alias: "r90", adjustPageSize: true},
				{op: "add_page"}, {op: "use_template", alias: "r180", adjustPageSize: true},
				{op: "add_page"}, {op: "use_template", alias: "r270", adjustPageSize: true},
			},
		},
		"import-overlay-and-position-scale": {
			unit: pdfmerge.UnitMM, orientation: pdfmerge.OrientationPortrait, size: pdfmerge.PageSizeA4, compress: false,
			steps: []fpdiStep{
				{op: "set_source", pdf: "basic_single.pdf"},
				{op: "import_page", alias: "base", page: 1},
				{op: "set_source", pdf: "overlay_stamp.pdf"},
				{op: "import_page", alias: "stamp", page: 1},
				{op: "add_page", orientation: pdfmerge.OrientationPortrait, size: pdfmerge.PageSizeA4},
				{op: "use_template", alias: "base", x: 0, y: 0},
				{op: "use_template", alias: "stamp", x: 10, y: 15, width: ptrFloat(100)},
			},
		},
		"import-template-size-calculations": {
			unit: pdfmerge.UnitMM, orientation: pdfmerge.OrientationPortrait, size: pdfmerge.PageSizeA4, compress: false,
			sizeQueries: []fpdiSizeQuery{
				{alias: "p1"},
				{alias: "p1", width: ptrFloat(105.0)},
				{alias: "p1", height: ptrFloat(148.5)},
				{alias: "p1", width: ptrFloat(100.0), height: ptrFloat(50.0)},
			},
			steps: []fpdiStep{
				{op: "set_source", pdf: "basic_single.pdf"},
				{op: "import_page", alias: "p1", page: 1},
				{op: "add_page"},
				{op: "use_template", alias: "p1", x: 5, y: 10, width: ptrFloat(105.0)},
			},
		},
		"import-external-links": {
			unit: pdfmerge.UnitPT, orientation: pdfmerge.OrientationPortrait, size: pdfmerge.PageSizeA4, compress: false,
			steps: []fpdiStep{
				{op: "set_source", pdf: "links_external.pdf"},
				{op: "import_page", alias: "l1", page: 1, box: pdfmerge.CropBox, groupXObject: ptrBool(true), importLinks: true},
				{op: "import_page", alias: "l2", page: 2, box: pdfmerge.CropBox, groupXObject: ptrBool(true), importLinks: true},
				{op: "add_page"}, {op: "use_template", alias: "l1", adjustPageSize: true},
				{op: "add_page"}, {op: "use_template", alias: "l2", adjustPageSize: true},
			},
		},
		"import-custom-fpdf-template-and-metadata": {
			unit: pdfmerge.UnitMM, orientation: pdfmerge.OrientationPortrait, size: pdfmerge.PageSizeLetter, compress: false,
			metadata: map[string]string{
				"title":    "Synthetic Merged Document",
				"author":   "Bowerbird Test Suite",
				"subject":  "Template Parity",
				"keywords": "pdf fpdi template",
				"creator":  "Parity Harness",
			},
			steps: []fpdiStep{
				{op: "set_source", pdf: "basic_single.pdf"},
				{op: "import_page", alias: "p1", page: 1},
				{op: "begin_template", alias: "custom", width: ptrFloat(100), height: ptrFloat(50), groupXObject: ptrBool(true)},
				{op: "use_template", alias: "p1", x: 0, y: 0, width: ptrFloat(50)},
				{op: "end_template"},
				{op: "add_page"},
				{op: "use_template", alias: "custom", x: 20, y: 30},
			},
		},
		"import-version-bump-from-source-16": {
			unit: pdfmerge.UnitPT, orientation: pdfmerge.OrientationPortrait, size: pdfmerge.PageSizeA4, compress: false,
			steps: []fpdiStep{
				{op: "set_source", pdf: "quirky_xref.pdf"},
				{op: "import_page", alias: "q1", page: 1},
				{op: "add_page"}, {op: "use_template", alias: "q1", adjustPageSize: true},
			},
		},
		"import-dedup-same-page-id": {
			unit: pdfmerge.UnitPT, orientation: pdfmerge.OrientationPortrait, size: pdfmerge.PageSizeA4, compress: false,
			checkDedup: true,
			steps: []fpdiStep{
				{op: "set_source", pdf: "basic_single.pdf"},
				{op: "import_page", alias: "a", page: 1},
				{op: "import_page", alias: "b", page: 1},
				{op: "add_page"}, {op: "use_template", alias: "a", adjustPageSize: true},
			},
		},
		"import-invalid-box-error": {
			unit: pdfmerge.UnitMM, orientation: pdfmerge.OrientationPortrait, size: pdfmerge.PageSizeA4, compress: false,
			steps: []fpdiStep{
				{op: "set_source", pdf: "basic_single.pdf"},
				{op: "import_page", alias: "bad", page: 1, box: pdfmerge.PageBox("BogusBox")},
			},
		},
		"import-without-source-error": {
			unit: pdfmerge.UnitMM, orientation: pdfmerge.OrientationPortrait, size: pdfmerge.PageSizeA4, compress: false,
			steps: []fpdiStep{
				{op: "import_page", alias: "none", page: 1},
			},
		},
		"import-units-cm-and-custom-page-rotation": {
			unit: pdfmerge.UnitCM, orientation: pdfmerge.OrientationLandscape, size: pdfmerge.PageSizeA5, compress: false,
			steps: []fpdiStep{
				{op: "set_source", pdf: "basic_single.pdf"},
				{op: "import_page", alias: "p1", page: 1},
				{op: "add_page", orientation: pdfmerge.OrientationPortrait, size: pdfmerge.CustomPageSize(15, 20), rotation: 90},
				{op: "use_template", alias: "p1", x: 1, y: 2, width: ptrFloat(10)},
			},
		},
		"import-units-in-legal": {
			unit: pdfmerge.UnitIN, orientation: pdfmerge.OrientationPortrait, size: pdfmerge.PageSizeLegal, compress: false,
			steps: []fpdiStep{
				{op: "set_source", pdf: "basic_single.pdf"},
				{op: "import_page", alias: "p1", page: 1},
				{op: "add_page"},
				{op: "use_template", alias: "p1", x: 0.5, y: 0.5, height: ptrFloat(5.0)},
			},
		},
		"import-duplex-padding-pattern": {
			unit: pdfmerge.UnitMM, orientation: pdfmerge.OrientationPortrait, size: pdfmerge.PageSizeA4, compress: false,
			steps: []fpdiStep{
				{op: "set_source", pdf: "basic_single.pdf"},
				{op: "import_page", alias: "d1p1", page: 1},
				{op: "add_page_for_template", alias: "d1p1", orientation: pdfmerge.OrientationPortrait},
				{op: "use_template", alias: "d1p1"},
				{op: "add_duplex_blank_if_odd", alias: "d1p1", orientation: pdfmerge.OrientationPortrait},
				{op: "set_source", pdf: "multi_page_boxes.pdf"},
				{op: "import_page", alias: "d2p1", page: 1},
				{op: "import_page", alias: "d2p2", page: 2},
				{op: "add_page_for_template", alias: "d2p1", orientation: pdfmerge.OrientationPortrait},
				{op: "use_template", alias: "d2p1"},
				{op: "add_page_for_template", alias: "d2p2", orientation: pdfmerge.OrientationPortrait},
				{op: "use_template", alias: "d2p2"},
				{op: "add_duplex_blank_if_odd", alias: "d2p2", orientation: pdfmerge.OrientationPortrait},
			},
		},
		"import-invalid-size-zero-error": {
			unit: pdfmerge.UnitMM, orientation: pdfmerge.OrientationPortrait, size: pdfmerge.PageSizeA4, compress: false,
			sizeQueries: []fpdiSizeQuery{
				{alias: "p1", width: ptrFloat(0.0)},
			},
			steps: []fpdiStep{
				{op: "set_source", pdf: "basic_single.pdf"},
				{op: "import_page", alias: "p1", page: 1},
			},
		},
	}

	for _, tc := range f.Cases {
		t.Run(tc.ID, func(t *testing.T) {
			spec, ok := specs[tc.ID]
			if !ok {
				t.Fatalf("missing Go case spec for %s", tc.ID)
			}

			runCase := func() ([]byte, []int, []pdfmerge.TemplateSize, []pdfmerge.TemplateSize, bool, error) {
				doc, err := pdfmerge.NewDocument(
					pdfmerge.WithOrientation(spec.orientation),
					pdfmerge.WithUnit(spec.unit),
					pdfmerge.WithPageSize(spec.size),
					pdfmerge.WithCompression(spec.compress),
				)
				if err != nil {
					return nil, nil, nil, nil, false, err
				}
				if v, ok := spec.metadata["title"]; ok {
					doc.SetTitle(v)
				}
				if v, ok := spec.metadata["author"]; ok {
					doc.SetAuthor(v)
				}
				if v, ok := spec.metadata["subject"]; ok {
					doc.SetSubject(v)
				}
				if v, ok := spec.metadata["keywords"]; ok {
					doc.SetKeywords(v)
				}
				if v, ok := spec.metadata["creator"]; ok {
					doc.SetCreator(v)
				}

				aliases := map[string]pdfmerge.TemplateID{}
				var sourceCounts []int
				var usedSizes []pdfmerge.TemplateSize

				for _, st := range spec.steps {
					switch st.op {
					case "set_source":
						cnt, err := doc.SetSourceBytes(loadFixturePDF(t, st.pdf))
						if err != nil {
							return nil, nil, nil, nil, false, err
						}
						sourceCounts = append(sourceCounts, cnt)

					case "import_page":
						var opts []pdfmerge.ImportOption
						if st.box != "" {
							opts = append(opts, pdfmerge.WithPageBox(st.box))
						}
						if st.groupXObject != nil {
							opts = append(opts, pdfmerge.WithGroupXObject(*st.groupXObject))
						}
						if st.importLinks {
							opts = append(opts, pdfmerge.WithImportExternalLinks(true))
						}
						id, err := doc.ImportPage(st.page, opts...)
						if err != nil {
							return nil, nil, nil, nil, false, err
						}
						aliases[st.alias] = id

					case "begin_template":
						var w, h float64
						if st.width != nil {
							w = *st.width
						}
						if st.height != nil {
							h = *st.height
						}
						grp := st.groupXObject != nil && *st.groupXObject
						id, err := doc.BeginTemplate(w, h, grp)
						if err != nil {
							return nil, nil, nil, nil, false, err
						}
						aliases[st.alias] = id

					case "end_template":
						doc.EndTemplate()

					case "add_page":
						if err := doc.AddPage(st.orientation, st.size, st.rotation); err != nil {
							return nil, nil, nil, nil, false, err
						}

					case "add_page_for_template":
						sz, err := doc.GetTemplateSize(aliases[st.alias], 0, 0)
						if err != nil {
							return nil, nil, nil, nil, false, err
						}
						ori := st.orientation
						if ori == pdfmerge.OrientationAuto {
							ori = sz.Orientation
						}
						if err := doc.AddPage(ori, pdfmerge.CustomPageSize(sz.Width, sz.Height), 0); err != nil {
							return nil, nil, nil, nil, false, err
						}

					case "add_duplex_blank_if_odd":
						if doc.PageNo()%2 == 1 {
							sz, err := doc.GetTemplateSize(aliases[st.alias], 0, 0)
							if err != nil {
								return nil, nil, nil, nil, false, err
							}
							ori := st.orientation
							if ori == pdfmerge.OrientationAuto {
								ori = sz.Orientation
							}
							if err := doc.AddPage(ori, pdfmerge.CustomPageSize(sz.Width, sz.Height), 0); err != nil {
								return nil, nil, nil, nil, false, err
							}
						}

					case "use_template":
						var opts []pdfmerge.UseOption
						if st.x != 0 || st.y != 0 {
							opts = append(opts, pdfmerge.WithPosition(st.x, st.y))
						}
						if st.width != nil {
							opts = append(opts, pdfmerge.WithWidth(*st.width))
						}
						if st.height != nil {
							opts = append(opts, pdfmerge.WithHeight(*st.height))
						}
						if st.adjustPageSize {
							opts = append(opts, pdfmerge.WithAdjustPageSize(true))
						}
						sz, err := doc.UseTemplate(aliases[st.alias], opts...)
						if err != nil {
							return nil, nil, nil, nil, false, err
						}
						usedSizes = append(usedSizes, sz)
					}
				}

				var queries []pdfmerge.TemplateSize
				for _, q := range spec.sizeQueries {
					var opts []pdfmerge.UseOption
					if q.width != nil {
						opts = append(opts, pdfmerge.WithWidth(*q.width))
					}
					if q.height != nil {
						opts = append(opts, pdfmerge.WithHeight(*q.height))
					}
					sz, err := doc.GetTemplateSizeWith(aliases[q.alias], opts...)
					if err != nil {
						return nil, nil, nil, nil, false, err
					}
					queries = append(queries, sz)
				}

				dedup := false
				if spec.checkDedup {
					dedup = aliases["a"] == aliases["b"]
				}
				outBytes, err := doc.Output()
				return outBytes, sourceCounts, usedSizes, queries, dedup, err
			}

			outBytes, sourceCounts, usedSizes, queries, dedup, err := runCase()
			if !tc.OK {
				if err == nil {
					t.Fatalf("expected error for %s", tc.ID)
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if !slices.Equal(sourceCounts, tc.SourceCounts) {
				t.Errorf("source_counts got %v, want %v", sourceCounts, tc.SourceCounts)
			}
			if len(usedSizes) != len(tc.UsedSizes) {
				t.Fatalf("used_sizes len got %d, want %d", len(usedSizes), len(tc.UsedSizes))
			}
			for i, w := range tc.UsedSizes {
				assertFloatNear(t, "used width", usedSizes[i].Width, w.Width, 1e-3)
				assertFloatNear(t, "used height", usedSizes[i].Height, w.Height, 1e-3)
				if string(usedSizes[i].Orientation) != w.Orientation {
					t.Errorf("used[%d] orientation got %q, want %q", i, usedSizes[i].Orientation, w.Orientation)
				}
			}
			if len(queries) != len(tc.SizeQueries) {
				t.Fatalf("size_queries len got %d, want %d", len(queries), len(tc.SizeQueries))
			}
			for i, w := range tc.SizeQueries {
				assertFloatNear(t, "query width", queries[i].Width, w.Width, 1e-3)
				assertFloatNear(t, "query height", queries[i].Height, w.Height, 1e-3)
				if string(queries[i].Orientation) != w.Orientation {
					t.Errorf("query[%d] orientation got %q, want %q", i, queries[i].Orientation, w.Orientation)
				}
			}
			if tc.DedupSameID != nil && dedup != *tc.DedupSameID {
				t.Errorf("dedup_same_id got %v, want %v", dedup, *tc.DedupSameID)
			}
			if tc.Output != nil {
				assertOutputPDFMatches(t, outBytes, *tc.Output)
			}
		})
	}
}

// =========================================================================
// 5. Webklex PDFMerger Conformance (9 PHP fixtures)
// =========================================================================

type mergerFixtureFile struct {
	Count int                 `json:"count"`
	Cases []mergerFixtureCase `json:"cases"`
}

type mergerFixtureCase struct {
	ID     string             `json:"id"`
	Mode   string             `json:"mode"`
	OK     bool               `json:"ok"`
	Output *expectedOutputPDF `json:"output"`
}

type mergerInputSpec struct {
	kind        string
	pdf         string
	pages       pdfmerge.PageSelection
	orientation pdfmerge.Orientation
}

type mergerCaseSpec struct {
	mode        string
	orientation pdfmerge.Orientation
	preInputs   []mergerInputSpec
	inputs      []mergerInputSpec
}

func TestConformancePDFMerger(t *testing.T) {
	f := loadFixtureJSON[mergerFixtureFile](t, "pdf_merger.json")
	if len(f.Cases) != f.Count || f.Count == 0 {
		t.Fatalf("pdf_merger.json count mismatch: len=%d count=%d", len(f.Cases), f.Count)
	}

	specs := map[string]mergerCaseSpec{
		"merger-two-files-all-auto-orientation": {
			mode: "merge",
			inputs: []mergerInputSpec{
				{kind: "file", pdf: "basic_single.pdf", pages: pdfmerge.AllPages()},
				{kind: "file", pdf: "multi_page_boxes.pdf", pages: pdfmerge.AllPages()},
			},
		},
		"merger-selected-pages-reordered": {
			mode: "merge",
			inputs: []mergerInputSpec{
				{kind: "file", pdf: "multi_page_boxes.pdf", pages: pdfmerge.Pages(3, 1)},
				{kind: "string", pdf: "basic_single.pdf", pages: pdfmerge.Pages(1), orientation: pdfmerge.OrientationLandscape},
			},
		},
		"merger-global-orientation-override": {
			mode: "merge", orientation: pdfmerge.OrientationLandscape,
			inputs: []mergerInputSpec{
				{kind: "file", pdf: "basic_single.pdf", pages: pdfmerge.AllPages()},
				{kind: "file", pdf: "overlay_stamp.pdf", pages: pdfmerge.AllPages(), orientation: pdfmerge.OrientationPortrait},
			},
		},
		"merger-duplex-odd-adds-blank-page": {
			mode: "duplex_merge", orientation: pdfmerge.OrientationPortrait,
			inputs: []mergerInputSpec{
				{kind: "file", pdf: "basic_single.pdf", pages: pdfmerge.AllPages()},
				{kind: "file", pdf: "multi_page_boxes.pdf", pages: pdfmerge.Pages(1, 2)},
				{kind: "file", pdf: "overlay_stamp.pdf", pages: pdfmerge.AllPages()},
			},
		},
		"merger-init-resets-queue": {
			mode: "merge_after_init",
			preInputs: []mergerInputSpec{
				{kind: "file", pdf: "rotations.pdf", pages: pdfmerge.AllPages()},
			},
			inputs: []mergerInputSpec{
				{kind: "file", pdf: "basic_single.pdf", pages: pdfmerge.AllPages()},
			},
		},
		"merger-empty-error": {
			mode: "merge",
		},
		"merger-invalid-pages-error": {
			mode: "merge",
			inputs: []mergerInputSpec{
				{kind: "file", pdf: "basic_single.pdf", pages: pdfmerge.PageSelection{}},
			},
		},
		"merger-out-of-range-page-error": {
			mode: "merge",
			inputs: []mergerInputSpec{
				{kind: "file", pdf: "basic_single.pdf", pages: pdfmerge.Pages(99)},
			},
		},
		"merger-missing-file-error": {
			mode: "merge",
			inputs: []mergerInputSpec{
				{kind: "file", pdf: "does_not_exist.pdf", pages: pdfmerge.AllPages()},
			},
		},
	}

	pdfsDir := filepath.Join(conformanceDir(t), "pdfs")

	for _, tc := range f.Cases {
		t.Run(tc.ID, func(t *testing.T) {
			spec, ok := specs[tc.ID]
			if !ok {
				t.Fatalf("missing Go merger spec for %s", tc.ID)
			}

			runMerger := func() ([]byte, error) {
				m, err := pdfmerge.NewMerger()
				if err != nil {
					return nil, err
				}
				m.SetFileName("merged-synthetic.pdf")

				if spec.mode == "merge_after_init" {
					for _, inp := range spec.preInputs {
						if err := m.AddPDF(filepath.Join(pdfsDir, inp.pdf), inp.pages, inp.orientation); err != nil {
							return nil, err
						}
					}
					if _, err := m.Init(); err != nil {
						return nil, err
					}
				}

				for _, inp := range spec.inputs {
					if inp.kind == "string" {
						if err := m.AddString(string(loadFixturePDF(t, inp.pdf)), inp.pages, inp.orientation); err != nil {
							return nil, err
						}
					} else {
						if err := m.AddPDF(filepath.Join(pdfsDir, inp.pdf), inp.pages, inp.orientation); err != nil {
							return nil, err
						}
					}
				}

				if spec.mode == "duplex_merge" {
					if err := m.DuplexMerge(spec.orientation); err != nil {
						return nil, err
					}
				} else {
					if err := m.Merge(spec.orientation); err != nil {
						return nil, err
					}
				}
				return m.Output()
			}

			outBytes, err := runMerger()
			if tc.ID == "merger-duplex-odd-adds-blank-page" {
				// Upstream webklex/laravel-pdfmerger 1.3.2 accesses protected FPDF::$page and throws a PHP Error;
				// Go implements duplex blank-page padding using PageCount() % 2 (1+blank + 2 + 1+blank = 6 pages).
				if tc.OK {
					t.Fatalf("expected PHP fixture to record protected-property error for %s", tc.ID)
				}
				if err != nil {
					t.Fatalf("Go DuplexMerge unexpected error: %v", err)
				}
				p, perr := pdfmerge.ParseBytes(outBytes)
				if perr != nil {
					t.Fatal(perr)
				}
				r, rerr := pdfmerge.NewReader(p)
				if rerr != nil {
					t.Fatal(rerr)
				}
				if cnt, cerr := r.PageCount(); cerr != nil || cnt != 6 {
					t.Fatalf("Go DuplexMerge page count got (%d, %v), want 6", cnt, cerr)
				}
				return
			}
			if !tc.OK {
				if err == nil {
					t.Fatalf("expected error for %s", tc.ID)
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if tc.Output != nil {
				assertOutputPDFMatches(t, outBytes, *tc.Output)
			}
		})
	}
}
