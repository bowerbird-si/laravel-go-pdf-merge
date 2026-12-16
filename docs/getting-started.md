# Getting started

Install laravel-go-pdf-merge, merge PDFs with the stdlib-only core package, and register the Laravel for Go adapter in your application.

## Prerequisites

- Go 1.27 or newer
- Optional: Laravel for Go (`go.laravel.com` v0.3.0) when using the `laravelpdfmerge` adapter subpackage

## Installation

```shellscript
go get github.com/bowerbird-si/laravel-go-pdf-merge
```

The root `pdfmerge` package uses only the Go standard library. Import `github.com/bowerbird-si/laravel-go-pdf-merge/laravelpdfmerge` when you want Laravel service registration, upload helpers, storage disk writes, and HTTP responses.

## Merge PDFs with the core package

Create a merger, queue PDF bytes or file paths with page selections, call `Merge`, and write or inspect the merged output:

```go
package main

import (
	"fmt"
	"log"

	"github.com/bowerbird-si/laravel-go-pdf-merge"
)

func main() {
	merger, err := pdfmerge.NewMerger()
	if err != nil {
		log.Fatal(err)
	}
	if err := merger.AddPDF("invoice.pdf", pdfmerge.AllPages(), pdfmerge.OrientationAuto); err != nil {
		log.Fatal(err)
	}
	if err := merger.AddPDF("terms.pdf", pdfmerge.Pages(1, 3), pdfmerge.OrientationPortrait); err != nil {
		log.Fatal(err)
	}
	if err := merger.Merge(); err != nil {
		log.Fatal(err)
	}
	if err := merger.Save("packet.pdf"); err != nil {
		log.Fatal(err)
	}
	fmt.Println("Saved packet.pdf")
}
```

## Register the Laravel for Go adapter

Register `laravelpdfmerge.New(...)` in `laravel.Options.Packages`, then call `laravelpdfmerge.From(r).Init()` inside any route handler to obtain a fresh per-request merger:

```go
app, err := laravel.New(laravel.Options{
	Config: cfg,
	Packages: []laravel.Package{
		laravelpdfmerge.New(func(c *laravelpdfmerge.Config) {
			c.DefaultFileName = "packet.pdf"
			c.Limits.MaxInputBytes = 16 * 1024 * 1024
		}),
	},
	Routes: laravel.Routes{
		Bare: func(router *routing.Router, _ *config.Config) {
			router.Get("/packet.pdf", func(r *web.Request) *web.Response {
				merger, err := laravelpdfmerge.From(r).Init()
				if err != nil {
					return web.Text(err.Error()).WithStatus(http.StatusInternalServerError)
				}
				if err := merger.AddBytes(firstPDF, pdfmerge.AllPages(), pdfmerge.OrientationAuto); err != nil {
					return web.Text(err.Error()).WithStatus(http.StatusUnprocessableEntity)
				}
				if err := merger.Merge(); err != nil {
					return web.Text(err.Error()).WithStatus(http.StatusUnprocessableEntity)
				}
				resp, err := merger.Download()
				if err != nil {
					return web.Text(err.Error()).WithStatus(http.StatusInternalServerError)
				}
				return resp
			})
		},
	},
})
```

## Next

- Read [Templates and merging](templates-and-merging.md) for FPDI page boxes, rotation, scaling, and overlays.
- Browse complete recipes in the [Cookbook](cookbook.md).
- Review untrusted-input limits in [Security](security.md).
