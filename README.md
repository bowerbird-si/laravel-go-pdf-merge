# laravel-go-pdf-merge

<!-- kit:badges -->
[![CI](https://img.shields.io/github/actions/workflow/status/bowerbird-si/laravel-go-pdf-merge/ci.yml?branch=main&style=flat&logo=githubactions&logoColor=white&label=CI)](https://github.com/bowerbird-si/laravel-go-pdf-merge/actions/workflows/ci.yml) [![status: pre-release](https://img.shields.io/badge/status-pre--release-orange?style=flat)](#status-and-licence) [![docs](https://img.shields.io/badge/docs-guide-blue?style=flat&logo=readthedocs)](https://oss.bowerbird.si/go-pdf-merge/) [![PHP parity: full](https://img.shields.io/badge/parity-full%20%C2%B7%2069%20fixtures-brightgreen?style=flat&logo=php)](#php-parity) [![Go 1.27](https://img.shields.io/badge/Go-1.27-blue?style=flat&logo=go)](#compatibility) [![Licence: MIT](https://img.shields.io/badge/licence-MIT-blue?style=flat)](LICENSE)
<!-- /kit:badges -->

Go port of [`setasign/fpdi`](https://github.com/Setasign/FPDI) and [`webklex/laravel-pdfmerger`](https://github.com/Webklex/laravel-pdfmerger): parse existing PDFs, import pages as reusable Form XObject templates, and merge PDF documents for Laravel for Go.

The root `pdfmerge` package depends only on the Go standard library and enforces bounded security limits for untrusted PDF input. The `laravelpdfmerge` subpackage integrates with Laravel for Go (`go.laravel.com` v0.3.0) for service registration, multipart uploads, storage disks, and HTTP PDF responses.

**Status:** in development, not released yet.

## Quick start

```sh
go get github.com/bowerbird-si/laravel-go-pdf-merge
```

```go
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
```

The same code is in [`example_test.go`](example_test.go); CI compiles and runs it.

## PHP parity

<!-- kit:parity -->
Follows [setasign/fpdi](https://github.com/Setasign/FPDI) 2.6.12 (commit `f4d38c174b4b`).

| Parity level | Abilities | Covered | Diverged | Planned | PHP fixtures | Last verified |
| --- | --- | --- | --- | --- | --- | --- |
| full | 40 | 35 | 5 | 0 | 69 | 2026-12-16 |

Every ability is listed in [`parity.toml`](https://github.com/bowerbird-si/laravel-go-pdf-merge/blob/main/parity.toml), with the tests that cover it or the reason it differs.
<!-- /kit:parity -->

## Differences from PHP

- **PDF 1.5+ cross-reference streams (`xref.compressed_stream`) and object streams (`xref.object_streams`):** Free `setasign/fpdi` v2.6.12 rejects PDF 1.5+ `/Type /XRef` and `/Type /ObjStm` streams (deferring to a commercial add-on). This Go port parses `/Type /XRef` streams (`/W`, `/Index`, hybrid `/XRefStm`) and `/Type /ObjStm` compressed object streams natively with bounded object counts.
- **Stream predictors (`filter.predictor`):** Free `setasign/fpdi` v2.6.12 rejects `/DecodeParms /Predictor > 1`. This port decodes TIFF Predictor 2 and PNG Predictors 10-15 natively.
- **PHP-only writer backends (`fpdi.php_writer_backends`):** `TCPDF` and `tFPDF` are PHP-only third-party writer classes; this Go port ships its own minimal FPDF 1.9.0 writer directly.
- **Duplex merge blank-page padding (`merger.duplex_merge`):** `webklex/laravel-pdfmerger` 1.3.2 accesses protected property `FPDF::$page` inside `doMerge()`, raising a PHP error on FPDF 1.8+/1.9. This port implements the documented duplex blank-page padding using `PageCount() % 2`.
- **In-memory inputs and typed errors:** `AddBytes` and `AddString` work purely in memory without creating temporary files, and HTTP helpers (`Stream`, `Download`) return `*web.Response` values with CR/LF filename validation.

## Installation and configuration

See the [guide](docs/index.md), [Getting started](docs/getting-started.md), [Cookbook](docs/cookbook.md), and [Security](docs/security.md).

## Compatibility

<!-- kit:compatibility -->
| Module | Framework | Lowest supported | Latest tested | Go |
| --- | --- | --- | --- | --- |
| `github.com/bowerbird-si/laravel-go-pdf-merge` | `go.laravel.com` v0.3.0 | v0.3.0 | v0.3.0 | 1.27 |
<!-- /kit:compatibility -->

<!-- kit:counts -->
33 tests · 69 PHP fixtures · 2 fuzz targets (counted by `kit readme`)
<!-- /kit:counts -->

<!-- kit:related -->
## Related packages

- [`laravel-rust-pdf-merge`](https://github.com/bowerbird-si/laravel-rust-pdf-merge): the Rust version of this package.
<!-- /kit:related -->

## Contributing

Issues and pull requests are welcome, of any size: bug reports, failing test cases, docs fixes, new
features. Contributions written with AI coding agents are welcome too; please say what you checked. Run
`scripts/kit ci` before opening a pull request, and see [CONTRIBUTING.md](CONTRIBUTING.md). If you aren't
sure, open an issue first.

## Credits

Based on [setasign/fpdi](https://github.com/Setasign/FPDI) v2.6.12, [webklex/laravel-pdfmerger](https://github.com/Webklex/laravel-pdfmerger) 1.3.2, and [setasign/fpdf](https://github.com/Setasign/FPDF) 1.9.0. Their licence notices are in [NOTICE](NOTICE).

## Status and licence

Maintenance status: active.

<!-- kit:licence -->
Licence: [MIT](LICENSE).
<!-- /kit:licence -->

Community package, not affiliated with Laravel.
