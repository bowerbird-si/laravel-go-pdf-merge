# PDF Merge Threat Model

Uploaded and externally sourced PDF documents are untrusted binary input. Parsing, decompressing, importing page templates, and re-serializing untrusted PDFs can trigger memory exhaustion, CPU amplification, infinite loops, or HTTP header injection if left unbounded.

## Trust Boundaries

- **Untrusted input:** Raw PDF bytes passed to `ParseBytes`, `ParseReader`, `ParseFile`, `Document.SetSourceBytes`, `Merger.AddBytes`, `Merger.AddPDF`, and `laravelpdfmerge.Merger.AddUpload`, including file headers, cross-reference tables and streams, compressed `/ObjStm` object streams, filtered content streams, page trees, and link annotations.
- **Untrusted metadata:** Filenames supplied to `Merger.SetFileName`, `laravelpdfmerge.Merger.Stream`, and `laravelpdfmerge.Merger.Download`.
- **Trusted boundary:** `Limits` and `laravelpdfmerge.Config` supplied by the host application.
- **Output consumers:** Downstream PDF viewers, browsers receiving `application/pdf` responses, and storage disks receiving merged PDF bytes.

## Threats and Mitigations

| Threat | Attack Vector | Mitigation Enforced by Package |
| --- | --- | --- |
| **Single-stream decompression bomb** | Small `FlateDecode`, `LZWDecode`, `ASCII85Decode`, or `ASCIIHexDecode` stream expanding to gigabytes of output. | Bounded streaming reads (`io.LimitReader` / per-append byte counter) stop immediately at `Limits.MaxDecompressedBytes` (default 32 MiB) and return `ErrDecompressedSizeExceeded` without unbounded allocation. |
| **Multi-stream memory amplification** | Many small compressed streams or `/ObjStm` streams whose combined decoded output exhausts heap memory. | Cumulative per-document decoded byte budget (`Limits.MaxTotalDecompressedBytes`, default 128 MiB) tracked across all stream and object-stream decodes. |
| **Nested filter chain bomb** | Stream `/Filter` array chaining filters so that each stage inflates the data again. | A chain of any length is read, but the output of every stage is capped by `Limits.MaxDecompressedBytes` and counted against `Limits.MaxTotalDecompressedBytes`, so a long chain costs no more than a short one. |
| **Infinite loops via cyclic references** | Cyclic `/Prev` or `/XRefStm` offsets, cyclic indirect object chains (`1 0 R -> 2 0 R -> 1 0 R`), cyclic `/Pages` `/Kids` or `/Parent` chains, or cyclic `/ObjStm` references. | Explicit visited-set cycle detection on xref offsets (`ErrCyclicXref`), indirect object resolution and flattening (`ErrCyclicReference`) and `/Pages` tree and `/Parent` traversal (`ErrCyclicPageTree`). The page tree and the cross-reference chain are walked without recursion: FPDI has no limit on their depth either, and a deep one is read. |
| **Stack overflow via deep nesting** | Pathologically nested direct arrays `[[[...]]]` or dictionaries `<<<...>>>`. | `Limits.MaxNestedObjectDepth` (default 20) and `Limits.MaxNestedObjectCount` (default 50,000) abort with `ErrNestingDepthExceeded` or `ErrObjectCountExceeded`. |
| **Huge cross-reference tables or object graphs** | Crafted xref table or `/Type /XRef` stream claiming millions of objects, or page resource graph copying excessive indirect objects. | The xref entries that exist are bounded by `Limits.MaxXrefEntries` (default 500,000), the objects read or copied by `Limits.MaxObjectCount` (default 500,000), `/ObjStm` `/N` by `Limits.MaxObjectStreamObjects` (default 10,000) and the pages by `Limits.MaxPageCount` (default 100,000). A declared count costs nothing until the values exist. |
| **Input and output size exhaustion** | Oversized source PDF, or a small one whose pages share one large content stream or inherit one large `/Resources` dictionary, which FPDI writes once per page. | Readers cap intake at `Limits.MaxInputBytes` (default 64 MiB, `ErrInputSizeExceeded`); the writer caps its output at `Limits.MaxOutputBytes` (default 256 MiB, `ErrOutputSizeExceeded`). |
| **Time and memory that grow faster than the document** | Many pages, each of which costs a copy of something every page needs. | Pages share what they inherit while they are read, and reading one object does not depend on how many others the document has. |
| **Signed PDFs** | A document with a signature. | Not a threat to the parser. The pages are imported and the signature is not: the merged document is unsigned, as it is with FPDI. |
| **Malformed input panics** | Truncated files, negative/overflowing offsets, bad LZW codes, odd hex strings, non-finite floats, invalid PNG predictor parameters. | Checked slice indexing, integer overflow validation, finite-float validation, and zero `unsafe` usage; malformed inputs return typed sentinel errors without panicking. |
| **Encrypted PDFs** | PDF containing `/Encrypt` in trailer or xref stream. | Rejected immediately with `ErrEncrypted` before attempting content extraction. |
| **Filesystem traversal and symlink tricks** | Untrusted path passed to `ParseFile`/`AddPDF`, or symlink/FIFO upload path passed to `AddUpload`. | `laravelpdfmerge.Merger.AddUpload` opens uploads with `O_NOFOLLOW | O_NONBLOCK | O_CLOEXEC` on Unix (and `Lstat` + `SameFile` verification on non-Unix) and requires regular files. Applications must validate and confine paths before calling `ParseFile`, `SetSourceFile`, or `AddPDF`. |
| **HTTP header injection** | Filename containing `\r`, `\n`, or NUL bytes passed to `Stream` or `Download`. | Filenames containing control characters are rejected with `ErrInvalidOption`; directory components are stripped with `filepath.Base`; non-ASCII filenames emit safe ASCII fallback plus RFC 5987 `filename*=UTF-8''...`. |
| **Cross-request state leakage** | Reusing one mutable merger across concurrent HTTP requests. | `laravelpdfmerge.Service.Init()` mints a fresh, isolated `*Merger` and `*pdfmerge.Document` per call with no shared mutable parser state. |

## Verification

Test paths are relative to the repository root.

- `security_test.go`: every cycle guard (`TestSecurityCyclicXrefPrev`, `TestSecurityCyclicIndirectReference`, `TestSecurityCyclicPageTreeAndParentChain`), the decompression bomb cap (`TestSecurityZlibBombBounded`), the nesting cap (`TestSecurityNestingDepthLimit`), the object, input and output caps (`TestSecurityObjectCountInputAndOutputCaps`), encryption rejection (`TestSecurityEncryptedPDFRejected`), a signed document (`TestSecuritySignedDocumentIsImportedUnsigned`), malformed input (`TestSecurityNeverPanicsOnMalformedInputs`), and time and memory in proportion to the document (`TestSecurityImportingEveryPageOfALargeDocumentStaysWithinATimeLimit`, `TestSecurityPagesInheritingALargeResourcesDictionaryMergeWithinATimeLimit`, `TestSecurityPagesSharingOneContentStreamGetACopyEachUpToTheOutputLimit`).
- `fuzz_test.go` provides `FuzzParseAndImport` and `FuzzDecodeFilters` with committed seed corpora under `testdata/fuzz/`.
- `laravelpdfmerge/laravelpdfmerge_test.go` tests header-injection rejection, upload handling, and request isolation.
- Report vulnerabilities via [SECURITY.md](../SECURITY.md).
