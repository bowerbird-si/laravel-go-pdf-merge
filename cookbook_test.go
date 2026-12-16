package pdfmerge_test

import (
	"testing"

	"github.com/bowerbird-si/laravel-go-pdf-merge"
)

func makeCookbookPDF(t *testing.T, pages int) []byte {
	t.Helper()
	doc, err := pdfmerge.NewDocument()
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < pages; i++ {
		if err := doc.AddPage(pdfmerge.OrientationPortrait, pdfmerge.PageSizeA4, 0); err != nil {
			t.Fatal(err)
		}
	}
	out, err := doc.Output()
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func TestCookbookDuplexPacket(t *testing.T) {
	coverPDF := makeCookbookPDF(t, 1)
	appendixPDF := makeCookbookPDF(t, 4)

	merger, err := pdfmerge.NewMerger()
	if err != nil {
		t.Fatal(err)
	}
	merger.Document().SetTitle("Quarterly Packet")
	merger.Document().SetAuthor("Operations")

	if err := merger.AddBytes(coverPDF, pdfmerge.AllPages(), pdfmerge.OrientationAuto); err != nil {
		t.Fatal(err)
	}
	sel, err := pdfmerge.ParsePageRange("1, 3-4")
	if err != nil {
		t.Fatal(err)
	}
	if err := merger.AddBytes(appendixPDF, sel, pdfmerge.OrientationPortrait); err != nil {
		t.Fatal(err)
	}
	if err := merger.DuplexMerge(); err != nil {
		t.Fatal(err)
	}
	out, err := merger.Output()
	if err != nil {
		t.Fatal(err)
	}

	p, err := pdfmerge.ParseBytes(out)
	if err != nil {
		t.Fatal(err)
	}
	r, err := pdfmerge.NewReader(p)
	if err != nil {
		t.Fatal(err)
	}
	// cover (1 -> padded to 2) + appendix (3 -> padded to 4) = 6 pages.
	if cnt, err := r.PageCount(); err != nil || cnt != 6 {
		t.Fatalf("duplex packet page count = (%d, %v), want 6", cnt, err)
	}
}

func TestCookbookOverlayStampAndVectorBadge(t *testing.T) {
	basePDF := makeCookbookPDF(t, 2)
	stampPDF := makeCookbookPDF(t, 1)

	// Recipe 2: Overlay stamp PDF onto every page.
	doc, err := pdfmerge.NewDocument(pdfmerge.WithUnit(pdfmerge.UnitPT))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := doc.SetSourceBytes(stampPDF); err != nil {
		t.Fatal(err)
	}
	stampTpl, err := doc.ImportPage(1, pdfmerge.WithGroupXObject(true))
	if err != nil {
		t.Fatal(err)
	}
	pageCount, err := doc.SetSourceBytes(basePDF)
	if err != nil {
		t.Fatal(err)
	}
	for i := 1; i <= pageCount; i++ {
		pageTpl, err := doc.ImportPage(i,
			pdfmerge.WithPageBox(pdfmerge.CropBox),
			pdfmerge.WithImportExternalLinks(true),
		)
		if err != nil {
			t.Fatal(err)
		}
		if err := doc.AddPage(pdfmerge.OrientationPortrait, pdfmerge.PageSizeA4, 0); err != nil {
			t.Fatal(err)
		}
		if _, err := doc.UseTemplate(pageTpl, pdfmerge.WithAdjustPageSize(true)); err != nil {
			t.Fatal(err)
		}
		if _, err := doc.UseTemplate(stampTpl,
			pdfmerge.WithPosition(36, 36),
			pdfmerge.WithWidth(140),
		); err != nil {
			t.Fatal(err)
		}
	}
	stamped, err := doc.Output()
	if err != nil {
		t.Fatal(err)
	}

	// Recipe 3: Reusable vector badge via BeginTemplate/EndTemplate.
	doc2, err := pdfmerge.NewDocument(pdfmerge.WithUnit(pdfmerge.UnitMM))
	if err != nil {
		t.Fatal(err)
	}
	badge, err := doc2.BeginTemplate(40, 12, true)
	if err != nil {
		t.Fatal(err)
	}
	doc2.SetDrawColor(180, 0, 0)
	doc2.SetLineWidth(0.5)
	if err := doc2.WriteRaw("0 0 113.39 34.02 re S"); err != nil {
		t.Fatal(err)
	}
	doc2.EndTemplate()

	pages, err := doc2.SetSourceBytes(stamped)
	if err != nil {
		t.Fatal(err)
	}
	for i := 1; i <= pages; i++ {
		tpl, err := doc2.ImportPage(i)
		if err != nil {
			t.Fatal(err)
		}
		if err := doc2.AddPage(pdfmerge.OrientationPortrait, pdfmerge.PageSizeA4, 0); err != nil {
			t.Fatal(err)
		}
		if _, err := doc2.UseTemplate(tpl, pdfmerge.WithAdjustPageSize(true)); err != nil {
			t.Fatal(err)
		}
		if _, err := doc2.UseTemplate(badge, pdfmerge.WithPosition(10, 10)); err != nil {
			t.Fatal(err)
		}
	}
	out2, err := doc2.Output()
	if err != nil {
		t.Fatal(err)
	}
	p, err := pdfmerge.ParseBytes(out2)
	if err != nil {
		t.Fatal(err)
	}
	r, err := pdfmerge.NewReader(p)
	if err != nil {
		t.Fatal(err)
	}
	if cnt, err := r.PageCount(); err != nil || cnt != 2 {
		t.Fatalf("badged PDF page count = (%d, %v), want 2", cnt, err)
	}
}
