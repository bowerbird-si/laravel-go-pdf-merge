# Troubleshooting

Diagnose common sentinel errors, malformed PDF structures, page sizing mismatches, and resource limit rejections when parsing or merging PDFs.

## Sentinel error reference

| Error | Cause | Fix |
| --- | --- | --- |
| `ErrEncrypted` | The input PDF trailer or xref stream contains `/Encrypt`. | Decrypt the PDF before merging or reject encrypted uploads with HTTP 422. |
| `ErrDecompressedSizeExceeded` | A stream or document exceeded `Limits.MaxDecompressedBytes` (32 MiB) or `Limits.MaxTotalDecompressedBytes` (128 MiB). | Reject untrusted bombs, or raise limits explicitly via `WithLimits` for known-trusted large files. |
| `ErrCyclicXref`, `ErrCyclicReference`, `ErrCyclicPageTree` | The input PDF contains a cycle in `/Prev`, indirect references, `/Kids`, or `/Parent`. | Reject the corrupt or adversarial PDF; do not retry. |
| `ErrNestingDepthExceeded` | Direct arrays or dictionaries nested deeper than `Limits.MaxNestedObjectDepth` (20), as FPDI refuses them; or more than 20 `N G obj` heads around one value, for which FPDI has no limit. | Inspect the file; raise `MaxNestedObjectDepth` only for trusted producers with deep structures. |
| `ErrObjectCountExceeded` | More objects read or copied than `Limits.MaxObjectCount` (500,000), more pages than `Limits.MaxPageCount` (100,000), an object stream whose `/N` is above `Limits.MaxObjectStreamObjects` (10,000), a document that reads its own bytes many times over, more than 1,000,000 steps in chains of references and in walks through the page tree, or more than 1,000,000 values in the links of its pages. | The message names the limit. Raise it via `WithLimits` only for trusted large documents; the last three bounds are the same for every document. |
| `ErrInputSizeExceeded` / `ErrOutputSizeExceeded` | Input bytes exceeded `MaxInputBytes` (64 MiB), the serialized output exceeded `MaxOutputBytes` (256 MiB), or the addresses and strings of the links of a document pass it while the links are read. | Split large batches into smaller packets or increase limits for trusted workloads. |
| `ErrUnsupportedFilter` | A stream that has to be decoded uses a filter outside Flate, LZW, ASCII85 and ASCIIHex, such as `DCTDecode` or `JPXDecode` in a page's content. A `Crypt` filter passes its data through unchanged, as in FPDI, except `/Name /Identity`. | A page with one content stream, and an image XObject, are copied as they are and need no decoding: the error is for a stream the port has to decode. |
| `ErrNoPDFs` | `Merger.Merge` or `Merger.DuplexMerge` was called with no queued inputs. | Queue at least one PDF with `AddPDF`, `AddBytes`, `AddString`, `AddReader`, or `AddUpload` before merging. |
| `ErrPageOutOfRange` | A requested 1-based page number is `< 1` or `> PageCount`. | Check `Reader.PageCount()` or `Document.SetSourceBytes()` return value before selecting pages. |
| `ErrInvalidPages` | A page selection that is empty, has a page number below 1, or holds an item that is neither a page number nor a range. | Check the selection before passing it to `AddPDF`, `AddBytes` or `AddString`. |
| `ErrInvalidOption` | A zoom or layout mode that does not exist, a link that does not exist, a nil reader or writer, a filename with `\r`, `\n` or NUL in it, or an upload that is not a regular file. | Validate user-supplied filenames, and check that an upload path or a reader is what the call expects. |
| `ErrInvalidUnit`, `ErrInvalidOrientation`, `ErrInvalidPageSize`, `ErrInvalidDimension`, `ErrInvalidRotation` | A unit, orientation, page size, dimension or rotation that the document does not take. | Use the constants of this package for unit, orientation and page size; a width, a height or a template size must be positive and finite, and a rotation a multiple of 90 degrees. A limit of zero or less is not an error: it takes the default. |

## Common questions

### Why did a landscape page become portrait after `Merge`?

If you pass an explicit orientation such as `merger.Merge(pdfmerge.OrientationPortrait)` or `merger.AddBytes(data, pdfmerge.AllPages(), pdfmerge.OrientationPortrait)`, that override forces every page to portrait. Pass `pdfmerge.OrientationAuto` (or call `merger.Merge()` with no arguments) to preserve each imported page's natural orientation.

### Why does `DuplexMerge` add a blank page at the end?

`DuplexMerge` mirrors `webklex/laravel-pdfmerger`'s `duplexMerge()`: after each source PDF, if the cumulative output page count is odd, it appends one blank page matching that source's last page size so double-sided printing starts the next document on a fresh front sheet.

### Why are my PDF streams not decoded when I only merge pages?

For single-stream pages, `ImportPage` copies the raw filtered stream bytes directly into the Form XObject without decompressing or re-compressing them (matching FPDI). Decompression runs only when reading `/XRef` or `/ObjStm` streams, concatenating multi-stream `/Contents` arrays, or calling `Page.ContentStream()` directly.
