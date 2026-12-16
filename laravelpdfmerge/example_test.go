package laravelpdfmerge_test

import (
	"fmt"
	"log"

	"github.com/bowerbird-si/laravel-go-pdf-merge"
	"github.com/bowerbird-si/laravel-go-pdf-merge/laravelpdfmerge"
)

func ExampleService_Init() {
	doc, err := pdfmerge.NewDocument()
	if err != nil {
		log.Fatal(err)
	}
	if err := doc.AddPage(pdfmerge.OrientationPortrait, pdfmerge.PageSizeA4, 0); err != nil {
		log.Fatal(err)
	}
	samplePDF, err := doc.Output()
	if err != nil {
		log.Fatal(err)
	}

	svc, err := laravelpdfmerge.NewService(laravelpdfmerge.DefaultConfig())
	if err != nil {
		log.Fatal(err)
	}
	merger, err := svc.Init()
	if err != nil {
		log.Fatal(err)
	}
	if err := merger.AddBytes(samplePDF, pdfmerge.AllPages(), pdfmerge.OrientationAuto); err != nil {
		log.Fatal(err)
	}
	if err := merger.Merge(); err != nil {
		log.Fatal(err)
	}
	resp, err := merger.Download("report.pdf")
	if err != nil {
		log.Fatal(err)
	}
	fmt.Println(resp.Status, resp.Header.Get("Content-Type"), resp.Header.Get("Content-Disposition"))
	// Output: 200 application/pdf attachment; filename="report.pdf"
}
