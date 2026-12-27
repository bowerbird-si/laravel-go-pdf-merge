# Security

Configure bounded resource limits, understand trust boundaries for untrusted PDF input, and follow application-level safety responsibilities.

## What the package enforces by default

Because PDF files are complex binary containers that frequently come from untrusted uploads, every `Parser`, `Document`, and `Merger` enforces [Limits](templates-and-merging.md) by default:

| Limit | Default | Protects against |
| --- | --- | --- |
| `MaxInputBytes` | 64 MiB | Oversized input intake from `io.Reader`, files, or uploads |
| `MaxDecompressedBytes` | 32 MiB | A compression bomb in one stream, with any filter and at every stage of a chain of filters |
| `MaxTotalDecompressedBytes` | 128 MiB | Many streams that each stay under the limit above, in one document |
| `MaxNestedObjectDepth` | 20 | Deeply nested direct arrays and dictionaries, and a long run of `N G obj` heads around one value |
| `MaxNestedObjectCount` | 50,000 | More values and keys in one object than the limit |
| `MaxXrefEntries` | 500,000 | A cross-reference table with very many entries |
| `MaxObjectCount` | 500,000 | Huge object copy graphs |
| `MaxObjectStreamObjects` | 10,000 | An object stream whose `/N` is above the limit |
| `MaxOutputBytes` | 256 MiB | A small document whose pages share one large content stream or one large `/Resources` dictionary, which are written once per page |
| `MaxPageCount` | 100,000 | A page tree with more pages than the limit |
| `TrailerSearchLength` | 5500 bytes | The window at the end of the document in which `startxref` is looked for |

Three more bounds are the same for every document. They are not fields of `Limits`:

| Bound | Value | Protects against |
| --- | --- | --- |
| `MaxChainSteps` | 1,000,000 steps | A chain of references, or a walk up `/Parent` or down `/Pages`, that is walked again for every use. The first step of a chain and the first `FreeChainNodes` (64) nodes of a walk cost nothing |
| `MaxLinkValues` | 1,000,000 values | Links that each hold a flattened copy of a large annotation dictionary |
| Bytes read more than once | 4 × (input + bytes decoded) + 1 MiB | Objects that start inside each other, so that each one reads on to the end of the document, and searches that each cover the document again. An honest document reads each of its bytes once or twice |

Every byte the reader goes over counts as read more than once, each time it goes over it: the span of an object whenever it is read, also when it cannot be read; a search for `endstream` or `trailer`, from where it starts to the word it finds; the white space and comments skipped before a keyword; the bytes each filter of a chain reads; the length of a hexadecimal link address before it is decoded; four bytes for every entry of an annotation dictionary that is flattened for a link; and four bytes for every item of a `/Contents` array and every entry of `/Annots` that is looked at. Decoding is charged with what it made also when it fails, and a stream without a filter is charged each time the content of a page names it. The addresses and strings of links count toward `MaxOutputBytes` while the links are read. A limit that is passed ends the reading at once, also where another error would only leave the content of a page or a link out. `Parser.ReadCost` returns the bytes covered, the bytes decoded, the chain steps and the link values of a document so far.

FPDI has four of the limits above: `MaxDecompressedBytes`, `MaxNestedObjectDepth`, `MaxNestedObjectCount` and `TrailerSearchLength` have the values of `setasign/fpdi` 2.6.12. The others are this port's own, and they are why a document can be refused here that PHP merges. `MaxXrefEntries` counts the entries that exist, as FPDI reads them: a `/Size` far larger than the table costs nothing.

In addition:

- Encrypted PDFs (`/Encrypt` in trailer or xref stream) are rejected immediately with `ErrEncrypted`, as FPDI throws `CrossReferenceException::ENCRYPTED`. Nothing is decrypted.
- Signed PDFs are not encrypted. The pages are imported, their URI links are kept, and the merged document is unsigned: the port writes no `/AcroForm`, no `/Sig` and no `/ByteRange`, as FPDI writes none. Sign the merged document again where it has to be signed.
- `laravelpdfmerge.Merger.AddUpload` opens upload paths with `O_NOFOLLOW | O_NONBLOCK | O_CLOEXEC` on Unix and requires regular files.
- `laravelpdfmerge.Merger.Stream` and `Download` reject filenames containing `\r`, `\n`, or NUL bytes, strip path prefixes with `filepath.Base`, and encode non-ASCII filenames using RFC 5987.

## Tightening limits for public upload endpoints

For untrusted public upload endpoints, tighten limits further via `laravelpdfmerge.New(...)` or `pdfmerge.WithLimits(...)`:

```go
pkg := laravelpdfmerge.New(func(cfg *laravelpdfmerge.Config) {
	cfg.Limits.MaxInputBytes = 10 * 1024 * 1024
	cfg.Limits.MaxDecompressedBytes = 8 * 1024 * 1024
	cfg.Limits.MaxTotalDecompressedBytes = 32 * 1024 * 1024
	cfg.Limits.MaxPageCount = 500
	cfg.Limits.MaxOutputBytes = 32 * 1024 * 1024
})
```

## What your application must still do

- **Confine file paths:** Validate and sandbox any path before passing it to `ParseFile`, `SetSourceFile`, `AddPDF`, or `Save`. Prefer `AddBytes`, `AddReader`, or `AddUpload` when handling user-supplied PDFs.
- **Rate-limit and bound concurrency:** Limit concurrent merge jobs and HTTP request body sizes at the router or reverse proxy.
- **Treat merged PDFs as untrusted content:** Merging copies page content streams and resources verbatim; do not assume merged output is free of PDF features such as annotations or viewer actions when serving inline. Prefer `Download` (`Content-Disposition: attachment`) for user-uploaded documents.

## Threat model and vulnerability reports

See the maintainer threat model in [design/threat-model.md](../design/threat-model.md). Report security vulnerabilities privately following [SECURITY.md](../SECURITY.md).
