# Troubleshooting

Diagnose common sentinel errors, malformed PDF structures, page sizing mismatches, and resource limit rejections when parsing or merging PDFs.

## Sentinel error reference

| Error | Cause | Fix |
| --- | --- | --- |
| `ErrEncrypted` | The input PDF trailer or xref stream contains `/Encrypt`. | Decrypt the PDF before merging or reject encrypted uploads with HTTP 422. |
| `ErrDecompressedSizeExceeded` | A stream or document exceeded `Limits.MaxDecompressedBytes` (32 MiB) or `Limits.MaxTotalDecompressedBytes` (128 MiB). | Reject untrusted bombs, or raise limits explicitly via `WithLimits` for known-trusted large files. |
| `ErrCyclicXref`, `ErrCyclicReference`, `ErrCyclicPageTree` | The input PDF contains a cycle in `/Prev`, indirect references, `/Kids`, or `/Parent`. | Reject the corrupt or adversarial PDF; do not retry. |
| `ErrNestingDepthExceeded` | Direct container nesting, xref chain, indirect reference chain, or page tree exceeded configured limits. | Inspect the file; raise `MaxNestedObjectDepth` only for trusted producers with deep structures. |
| `ErrObjectCountExceeded` | Cross-reference entries, copied objects, object-stream entries, or page count exceeded limits. | Raise `MaxObjectCount` or `MaxPageCount` via `WithLimits` only for trusted large documents. |
| `ErrInputSizeExceeded` / `ErrOutputSizeExceeded` | Input bytes exceeded `MaxInputBytes` (64 MiB) or serialized output exceeded `MaxOutputBytes` (256 MiB). | Split large batches into smaller packets or increase limits for trusted workloads. |
| `ErrUnsupportedFilter` | A stream uses a filter outside Flate, LZW, ASCII85, ASCIIHex, or Identity Crypt (such as `JBIG2Decode` on a content stream). | Pre-normalize the PDF with a PDF optimizer, or check whether the filter appears only on an image XObject (which is copied raw without decoding). |
| `ErrNoPDFs` | `Merger.Merge` or `Merger.DuplexMerge` was called with no queued inputs. | Queue at least one PDF with `AddPDF`, `AddBytes`, `AddString`, `AddReader`, or `AddUpload` before merging. |
| `ErrPageOutOfRange` | A requested 1-based page number is `< 1` or `> PageCount`. | Check `Reader.PageCount()` or `Document.SetSourceBytes()` return value before selecting pages. |
| `ErrInvalidOption` | Invalid unit, orientation, page size, negative limit, or filename containing CR/LF/NUL. | Validate user-supplied options and filenames before passing them to `NewDocument`, `Stream`, or `Download`. |

## Common questions

### Why did a landscape page become portrait after `Merge`?

If you pass an explicit orientation such as `merger.Merge(pdfmerge.OrientationPortrait)` or `merger.AddBytes(data, pdfmerge.AllPages(), pdfmerge.OrientationPortrait)`, that override forces every page to portrait. Pass `pdfmerge.OrientationAuto` (or call `merger.Merge()` with no arguments) to preserve each imported page's natural orientation.

### Why does `DuplexMerge` add a blank page at the end?

`DuplexMerge` mirrors `webklex/laravel-pdfmerger`'s `duplexMerge()`: after each source PDF, if the cumulative output page count is odd, it appends one blank page matching that source's last page size so double-sided printing starts the next document on a fresh front sheet.

### Why are my PDF streams not decoded when I only merge pages?

For single-stream pages, `ImportPage` copies the raw filtered stream bytes directly into the Form XObject without decompressing or re-compressing them (matching FPDI). Decompression runs only when reading `/XRef` or `/ObjStm` streams, concatenating multi-stream `/Contents` arrays, or calling `Page.ContentStream()` directly.
