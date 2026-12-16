# Security

Configure bounded resource limits, understand trust boundaries for untrusted PDF input, and follow application-level safety responsibilities.

## What the package enforces by default

Because PDF files are complex binary containers that frequently come from untrusted uploads, every `Parser`, `Document`, and `Merger` enforces [Limits](templates-and-merging.md) by default:

| Limit | Default | Protects against |
| --- | --- | --- |
| `MaxInputBytes` | 64 MiB | Oversized input intake from `io.Reader`, files, or uploads |
| `MaxDecompressedBytes` | 32 MiB | Single-stream Flate, LZW, ASCII85, ASCIIHex, or predictor bombs |
| `MaxTotalDecompressedBytes` | 128 MiB | Multi-stream cumulative decompression memory amplification |
| `MaxFilterChainLength` | 8 | Nested compression pipelines (Flate inside Flate) |
| `MaxNestedObjectDepth` | 20 | Deeply nested direct arrays and dictionaries |
| `MaxNestedObjectCount` | 50,000 | Oversized direct container fan-out |
| `MaxObjectCount` | 100,000 | Huge xref tables, xref streams, or object copy graphs |
| `MaxObjectStreamObjects` | 10,000 | Oversized `/ObjStm` compressed object streams |
| `MaxXrefChainDepth` | 64 | Long `/Prev` and `/XRefStm` chains (cycles always rejected) |
| `MaxIndirectRefDepth` | 64 | Long indirect reference and flatten chains (cycles always rejected) |
| `MaxPageTreeDepth` | 64 | Deep `/Pages` trees and `/Parent` chains (cycles always rejected) |
| `MaxPageCount` | 10,000 | Pathological page counts in input or merged output |
| `MaxOutputBytes` | 256 MiB | Unbounded serialized PDF buffers |

In addition:

- Encrypted PDFs (`/Encrypt` in trailer or xref stream) are rejected immediately with `ErrEncrypted`.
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
