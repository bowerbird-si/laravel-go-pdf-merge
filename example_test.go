package pdfmerge_test

import (
	"fmt"
	"log"

	"github.com/bowerbird-si/laravel-go-pdf-merge"
)

// The quick start: the README shows this example, and CI runs it.
func Example() {
	// Build two minimal one-page PDFs in memory using the built-in FPDF writer.
	docA, err := pdfmerge.NewDocument()
	if err != nil {
		log.Fatal(err)
	}
	if err := docA.AddPage(pdfmerge.OrientationPortrait, pdfmerge.PageSizeA4, 0); err != nil {
		log.Fatal(err)
	}
	pdfA, err := docA.Output()
	if err != nil {
		log.Fatal(err)
	}

	docB, err := pdfmerge.NewDocument()
	if err != nil {
		log.Fatal(err)
	}
	if err := docB.AddPage(pdfmerge.OrientationLandscape, pdfmerge.PageSizeA4, 0); err != nil {
		log.Fatal(err)
	}
	pdfB, err := docB.Output()
	if err != nil {
		log.Fatal(err)
	}

	// Merge both PDFs using the webklex/laravel-pdfmerger API.
	merger, err := pdfmerge.NewMerger()
	if err != nil {
		log.Fatal(err)
	}
	if err := merger.AddBytes(pdfA, pdfmerge.AllPages(), pdfmerge.OrientationAuto); err != nil {
		log.Fatal(err)
	}
	if err := merger.AddBytes(pdfB, pdfmerge.Pages(1), pdfmerge.OrientationAuto); err != nil {
		log.Fatal(err)
	}
	if err := merger.Merge(); err != nil {
		log.Fatal(err)
	}
	merged, err := merger.Output()
	if err != nil {
		log.Fatal(err)
	}

	// Inspect the merged output with the built-in PDF reader.
	parser, err := pdfmerge.ParseBytes(merged)
	if err != nil {
		log.Fatal(err)
	}
	reader, err := pdfmerge.NewReader(parser)
	if err != nil {
		log.Fatal(err)
	}
	pages, err := reader.PageCount()
	if err != nil {
		log.Fatal(err)
	}
	fmt.Println(pages)
	// Output: 2
}
