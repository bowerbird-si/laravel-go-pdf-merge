# Templates and merging

Understand how the PDF parser, page boundary boxes, rotation normalization, Form XObject templates, and high-level merger work together.

## Two layers: Document (FPDI) and Merger (PDFMerger)

The root package exposes two complementary APIs:

- **`Document`** (port of `setasign/fpdi` + minimal `setasign/fpdf` 1.9.0 writer): parses source PDFs, imports individual pages as reusable PDF Form XObject templates (`ImportPage`), queries scaled dimensions (`GetTemplateSize`), places templates at arbitrary coordinates (`UseTemplate`), supports user-defined templates (`BeginTemplate` / `EndTemplate`), and writes a clean output PDF.
- **`Merger`** (port of `webklex/laravel-pdfmerger`): queues multiple files or byte slices with page selections and orientations, runs `Merge` or `DuplexMerge` on an internal `*Document`, and writes the result with `Output`, `Save`, or `WriteTo`.

## Cross-reference tables, streams, and filters

`Parser` reads both classic PDF 1.0-1.4 cross-reference tables (fixed 20-byte entries, irregular line-based fallback, faulty subsection shift repair, incremental `/Prev` chains, and hybrid `/XRefStm`) and PDF 1.5+ `/Type /XRef` cross-reference streams with `/Type /ObjStm` compressed object streams.

Supported stream filters:

- `FlateDecode` (`/Fl`), with zlib and raw-deflate fallback
- `LZWDecode` (`/LZW`), supporting `EarlyChange`
- `ASCII85Decode` (`/A85`)
- `ASCIIHexDecode` (`/AHx`), plus `EncodeASCIIHex`
- `Crypt` with `/Name /Identity`
- TIFF Predictor 2 and PNG predictors 10-15 inside `/DecodeParms`

## Page boundaries and fallback

PDF pages can define up to five boundary boxes (`MediaBox`, `CropBox`, `BleedBox`, `TrimBox`, `ArtBox`). By default `ImportPage` imports `CropBox`, which falls back to `MediaBox` when omitted. `BleedBox`, `TrimBox`, and `ArtBox` fall back to `CropBox`, then `MediaBox`:

```go
tpl, err := doc.ImportPage(1,
	pdfmerge.WithPageBox(pdfmerge.TrimBox),
	pdfmerge.WithGroupXObject(true),
	pdfmerge.WithImportExternalLinks(true),
)
```

When a page defines `/Rotate` (for example 90, 180, 270, or -90), `ImportPage` normalizes the rotation into the Form XObject `/Matrix` and swaps the reported template width and height when rotated by 90 or 270 degrees.

## Placing, scaling, and adjusting page size

`UseTemplate` places an imported page or custom template onto the current page. Passing only `WithWidth` or `WithHeight` computes the other dimension to preserve aspect ratio. Passing `WithAdjustPageSize(true)` updates the current page's dimensions and orientation to match the placed template:

```go
if err := doc.AddPage(pdfmerge.OrientationPortrait, pdfmerge.PageSizeA4, 0); err != nil {
	return err
}
if _, err := doc.UseTemplate(tpl,
	pdfmerge.WithPosition(10, 15),
	pdfmerge.WithWidth(100),
); err != nil {
	return err
}
```

## Page selections and duplex merging

`Merger` accepts three ways to choose pages from each source PDF:

- `pdfmerge.AllPages()` imports every page in order.
- `pdfmerge.Pages(3, 1, 2)` imports explicit 1-based page numbers in the given order.
- `pdfmerge.ParsePageRange("1, 3, 5-8")` parses comma-separated page numbers and inclusive ranges.

`DuplexMerge` checks the cumulative page count after each source PDF; when odd, it appends a blank page matching the last imported page's dimensions so double-sided printing starts every source document on the front of a sheet.
