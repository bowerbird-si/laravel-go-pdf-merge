# Migrating from PHP

Map PHP calls from setasign/fpdi and webklex/laravel-pdfmerger to their Go equivalents and review every intentional difference.

## Side-by-side comparison

### Merging PDFs (`webklex/laravel-pdfmerger`)

PHP:

```php
use Webklex\PDFMerger\Facades\PDFMergerFacade as PDFMerger;

$merger = PDFMerger::init();
$merger->addPDF('one.pdf', [2, 1]);
$merger->addString($rawBytes, 'all', 'L');
$merger->setFileName('merged.pdf');
$merger->merge();
$bytes = $merger->output();
```

Go (Laravel adapter):

```go
merger, err := laravelpdfmerge.From(r).Init()
if err != nil {
	return err
}
if err := merger.AddPDF("one.pdf", pdfmerge.Pages(2, 1), pdfmerge.OrientationAuto); err != nil {
	return err
}
if err := merger.AddBytes(rawBytes, pdfmerge.AllPages(), pdfmerge.OrientationLandscape); err != nil {
	return err
}
merger.SetFileName("merged.pdf")
if err := merger.Merge(); err != nil {
	return err
}
bytes, err := merger.Output()
```

### Importing and placing page templates (`setasign/fpdi`)

PHP:

```php
$fpdi = new \setasign\Fpdi\Fpdi('P', 'pt', 'A4');
$count = $fpdi->setSourceFile($streamReader);
$tpl = $fpdi->importPage(1, \setasign\Fpdi\PdfReader\PageBoundaries::TRIM_BOX, true, true);
$size = $fpdi->getTemplateSize($tpl);
$fpdi->AddPage($size['orientation'], [$size['width'], $size['height']]);
$fpdi->useTemplate($tpl, 0, 0, null, null, true);
$pdf = $fpdi->Output('S');
```

Go (core package):

```go
doc, err := pdfmerge.NewDocument(
	pdfmerge.WithOrientation(pdfmerge.OrientationPortrait),
	pdfmerge.WithUnit(pdfmerge.UnitPT),
	pdfmerge.WithPageSize(pdfmerge.PageSizeA4),
)
if err != nil {
	return err
}
count, err := doc.SetSourceBytes(rawPDF)
if err != nil {
	return err
}
tpl, err := doc.ImportPage(1,
	pdfmerge.WithPageBox(pdfmerge.TrimBox),
	pdfmerge.WithGroupXObject(true),
	pdfmerge.WithImportExternalLinks(true),
)
if err != nil {
	return err
}
size, err := doc.GetTemplateSize(tpl, 0, 0)
if err != nil {
	return err
}
if err := doc.AddPage(size.Orientation, pdfmerge.CustomPageSize(size.Width, size.Height), 0); err != nil {
	return err
}
if _, err := doc.UseTemplate(tpl, pdfmerge.WithAdjustPageSize(true)); err != nil {
	return err
}
pdfBytes, err := doc.Output()
```

## Method mapping

| PHP (`setasign/fpdi` / `webklex/laravel-pdfmerger`) | Go (`pdfmerge` / `laravelpdfmerge`) |
| --- | --- |
| `new Fpdi($orientation, $unit, $size)` | `pdfmerge.NewDocument(WithOrientation(...), WithUnit(...), WithPageSize(...))` |
| `$fpdi->setSourceFile($path)` | `doc.SetSourceFile(path)` / `doc.SetSourceBytes(data)` / `doc.SetSourceReader(r)` |
| `$fpdi->importPage($n, $box, $group, $links)` | `doc.ImportPage(n, WithPageBox(box), WithGroupXObject(group), WithImportExternalLinks(links))` |
| `$fpdi->getTemplateSize($tpl, $w, $h)` | `doc.GetTemplateSize(tpl, w, h)` |
| `$fpdi->useTemplate($tpl, $x, $y, $w, $h, $adjust)` | `doc.UseTemplate(tpl, WithPosition(x, y), WithWidth(w), WithHeight(h), WithAdjustPageSize(adjust))` |
| `$fpdi->beginTemplate($w, $h, $group)` / `endTemplate()` | `doc.BeginTemplate(w, h, group)` / `doc.EndTemplate()` |
| `$fpdi->AddPage($ori, $size, $rot)` | `doc.AddPage(ori, size, rot)` |
| `$fpdi->setPageFormat($size, $ori)` | `doc.SetPageFormat(size, ori)` |
| `$fpdi->Output('S')` / `Output('F', $path)` | `doc.Output()` / `doc.SaveFile(path)` / `doc.WriteTo(w)` |
| `PDFMerger::init()` | `pdfmerge.NewMerger()` / `laravelpdfmerge.From(r).Init()` |
| `$merger->addPDF($path, $pages, $ori)` | `merger.AddPDF(path, pages, ori)` |
| `$merger->addString($bytes, $pages, $ori)` | `merger.AddBytes(bytes, pages, ori)` / `merger.AddString(s, pages, ori)` |
| `$merger->merge($ori)` / `$merger->duplexMerge($ori)` | `merger.Merge(ori)` / `merger.DuplexMerge(ori)` |
| `$merger->setFileName($name)` | `merger.SetFileName(name)` |
| `$merger->output()` / `$merger->save($path)` | `merger.Output()` / `merger.Save(path)` |
| `$merger->stream()` / `$merger->download()` | `merger.Stream(name...)` / `merger.Download(name...)` (returns `*web.Response`) |

## Intentional differences from PHP

- **PDF 1.5+ cross-reference streams (`xref.compressed_stream`) and object streams (`xref.object_streams`):** Free `setasign/fpdi` v2.6.12 throws `COMPRESSED_XREF` on PDF 1.5+ `/Type /XRef` and `/Type /ObjStm` streams (deferring to a commercial add-on). This Go port parses `/Type /XRef` streams (`/W`, `/Index`, hybrid `/XRefStm`) and `/Type /ObjStm` compressed object streams natively with bounded object counts.
- **Stream predictors (`filter.predictor`):** Free `setasign/fpdi` v2.6.12 throws `IMPLEMENTED_IN_FPDI_PDF_PARSER` when `/DecodeParms /Predictor > 1`. This port decodes TIFF Predictor 2 and PNG Predictors 10-15 natively.
- **PHP-only writer backends (`fpdi.php_writer_backends`):** `setasign\Fpdi\Tcpdf\Fpdi` and `setasign\Fpdi\Tfpdf\Fpdi` adapt PHP-only third-party classes (`TCPDF` and `tFPDF`). This Go port ships its own minimal FPDF 1.9.0 writer directly without external writer dependencies.
- **Duplex merge blank-page padding (`merger.duplex_merge`):** `webklex/laravel-pdfmerger` 1.3.2 accesses protected property `FPDF::$page` inside `doMerge()`, which fails on FPDF 1.8+/1.9. This Go port implements the documented duplex blank-page padding using `PageCount() % 2`.
- **In-memory `AddBytes` / `AddString`:** PHP's `PDFMerger::addString()` writes a random temporary file under `storage/tmp/` and deletes it in `__destruct()`. Go keeps raw bytes in memory and never touches disk for `AddBytes`, `AddString`, or `AddReader`.
- **Explicit error returns and typed `PageSelection`:** Rather than throwing exceptions or echoing headers directly to stdout, Go methods return sentinel errors inspectable with `errors.Is`, and `Stream`/`Download` return `*web.Response` values with CR/LF filename validation.
- **`/DecodeParms` of a content stream that is kept as it is:** a page with one content stream keeps that stream, compressed as it is. FPDI copies its `/Filter` and leaves `/DecodeParms` out, so that a stream with a predictor in it no longer decodes in the document FPDI writes. This port copies both.

What is the same in PHP, and what is not, is in the [README](../README.md#differences-from-php): encrypted and signed documents, the limits of this port, and the bytes of the document written.

## Link bytes

`ExternalLink.URI` is a Go string containing the original bytes. For display, strip a leading `FE FF` byte order mark and decode the remaining pairs with `binary.BigEndian.Uint16` and `utf16.Decode`. Otherwise check `utf8.ValidString` before treating the URI as text. The writer copies the bytes unchanged, even for a URI outside UTF-8.
