package pdfmerge

import "errors"

// Sentinel errors returned by the PDF parser, reader, template writer, and merger.
// Callers should inspect errors with [errors.Is].
var (
	// ErrInvalidPDF indicates that input bytes are not a valid or readable PDF structure.
	ErrInvalidPDF = errors.New("pdfmerge: invalid PDF")

	// ErrFileHeaderNotFound indicates that no "%PDF-" header was found within the leading scan window.
	// PHP equivalent: setasign\Fpdi\PdfParser\PdfParserException::FILE_HEADER_NOT_FOUND.
	ErrFileHeaderNotFound = errors.New("pdfmerge: PDF file header not found")

	// ErrVersionNotFound indicates that a PDF version could not be parsed from the file header.
	// PHP equivalent: setasign\Fpdi\PdfParser\PdfParserException::PDF_VERSION_NOT_FOUND.
	ErrVersionNotFound = errors.New("pdfmerge: PDF version not found")

	// ErrNoStartXref indicates that no startxref (or startref) pointer was found near the end of the file.
	// PHP equivalent: setasign\Fpdi\PdfParser\CrossReference\CrossReferenceException::NO_STARTXREF_FOUND.
	ErrNoStartXref = errors.New("pdfmerge: startxref pointer not found")

	// ErrNoXref indicates that no valid cross-reference table or stream could be loaded.
	// PHP equivalent: setasign\Fpdi\PdfParser\CrossReference\CrossReferenceException::NO_XREF_FOUND.
	ErrNoXref = errors.New("pdfmerge: cross-reference not found")

	// ErrNoTrailer indicates that a cross-reference table ended without a trailer dictionary.
	// PHP equivalent: setasign\Fpdi\PdfParser\CrossReference\CrossReferenceException::NO_TRAILER_FOUND.
	ErrNoTrailer = errors.New("pdfmerge: trailer dictionary not found")

	// ErrInvalidXref indicates malformed cross-reference table or stream data.
	// PHP equivalent: setasign\Fpdi\PdfParser\CrossReference\CrossReferenceException::INVALID_DATA.
	ErrInvalidXref = errors.New("pdfmerge: invalid cross-reference data")

	// ErrCyclicXref indicates a cycle in the cross-reference /Prev or /XRefStm chain.
	// PHP equivalent: setasign\Fpdi\PdfParser\CrossReference\CrossReferenceException::CYCLIC_STRUCTURE.
	ErrCyclicXref = errors.New("pdfmerge: cyclic cross-reference chain")

	// ErrEncrypted indicates an encrypted PDF (/Encrypt present in trailer or xref stream).
	// PHP equivalent: setasign\Fpdi\PdfParser\CrossReference\CrossReferenceException::ENCRYPTED.
	ErrEncrypted = errors.New("pdfmerge: encrypted PDF documents are not supported")

	// ErrObjectNotFound indicates that an indirect object number could not be found in the cross-reference.
	// PHP equivalent: setasign\Fpdi\PdfParser\CrossReference\CrossReferenceException::OBJECT_NOT_FOUND.
	ErrObjectNotFound = errors.New("pdfmerge: indirect object not found")

	// ErrCyclicReference indicates a cycle while resolving or flattening indirect object references.
	ErrCyclicReference = errors.New("pdfmerge: cyclic indirect object reference")

	// ErrCyclicPageTree indicates a cycle in the /Pages tree or /Parent chain.
	ErrCyclicPageTree = errors.New("pdfmerge: cyclic page tree")

	// ErrNestingDepthExceeded indicates that direct array/dictionary nesting or recursion depth exceeded the configured limit.
	// PHP equivalent: setasign\Fpdi\PdfParser\PdfParserException::MAX_NESTED_OBJECT_LEVEL_REACHED.
	ErrNestingDepthExceeded = errors.New("pdfmerge: maximum nesting depth exceeded")

	// ErrObjectCountExceeded indicates that the number of parsed or copied PDF objects exceeded the configured limit.
	// PHP equivalent: setasign\Fpdi\PdfParser\PdfParserException::MAX_NESTED_OBJECT_COUNT_REACHED.
	ErrObjectCountExceeded = errors.New("pdfmerge: maximum object count exceeded")

	// ErrDecompressedSizeExceeded indicates that a stream or document decompressed past the configured byte limit.
	// PHP equivalent: setasign\Fpdi\PdfParser\Filter\FlateException::DECODED_SIZE_EXCEEDED.
	ErrDecompressedSizeExceeded = errors.New("pdfmerge: decompressed stream size limit exceeded")

	// ErrInputSizeExceeded indicates that an input PDF exceeded [Limits.MaxInputBytes].
	ErrInputSizeExceeded = errors.New("pdfmerge: input PDF size limit exceeded")

	// ErrOutputSizeExceeded indicates that the generated PDF exceeded [Limits.MaxOutputBytes].
	ErrOutputSizeExceeded = errors.New("pdfmerge: output PDF size limit exceeded")

	// ErrUnsupportedFilter indicates a stream filter that is not implemented.
	// PHP equivalent: setasign\Fpdi\PdfParser\Filter\FilterException::UNSUPPORTED_FILTER.
	ErrUnsupportedFilter = errors.New("pdfmerge: unsupported stream filter")

	// ErrFilterDecode indicates malformed or corrupt encoded stream data.
	// PHP equivalent: setasign\Fpdi\PdfParser\Filter\FilterException.
	ErrFilterDecode = errors.New("pdfmerge: stream filter decode failed")

	// ErrInvalidType indicates that a parsed PDF object had an unexpected type.
	// PHP equivalent: setasign\Fpdi\PdfParser\Type\PdfTypeException::INVALID_DATA_TYPE.
	ErrInvalidType = errors.New("pdfmerge: unexpected PDF value type")

	// ErrPageOutOfRange indicates a requested page number outside 1..PageCount.
	ErrPageOutOfRange = errors.New("pdfmerge: page number out of range")

	// ErrReader indicates that a page could not be read: its content or its links are of a kind
	// the reader does not handle.
	// PHP equivalent: setasign\Fpdi\PdfReader\PdfReaderException.
	ErrReader = errors.New("pdfmerge: page cannot be read")

	// ErrPageNotFound indicates that a page number could not be resolved in the page tree.
	// PHP equivalent: setasign\Fpdi\PdfReader\PdfReaderException::MISSING_DATA.
	ErrPageNotFound = errors.New("pdfmerge: page not found in page tree")

	// ErrMissingBoundary indicates that a page has no requested boundary box (even after fallback when enabled).
	ErrMissingBoundary = errors.New("pdfmerge: page boundary box not found")

	// ErrInvalidBoxName indicates an unrecognized PDF page boundary name.
	ErrInvalidBoxName = errors.New("pdfmerge: invalid page boundary name")

	// ErrNoSourceFile indicates that [Document.ImportPage] was called before setting a source PDF.
	ErrNoSourceFile = errors.New("pdfmerge: no source PDF set")

	// ErrTemplateNotFound indicates that a template or imported page identifier does not exist.
	ErrTemplateNotFound = errors.New("pdfmerge: template not found")

	// ErrInvalidDimension indicates a non-positive or non-finite width, height, or coordinate.
	ErrInvalidDimension = errors.New("pdfmerge: dimension must be positive and finite")

	// ErrInvalidOrientation indicates an orientation other than Portrait ("P") or Landscape ("L").
	ErrInvalidOrientation = errors.New("pdfmerge: invalid page orientation")

	// ErrInvalidPageSize indicates an unknown named page size or non-positive custom dimensions.
	ErrInvalidPageSize = errors.New("pdfmerge: invalid page size")

	// ErrInvalidUnit indicates an unrecognized measurement unit.
	ErrInvalidUnit = errors.New("pdfmerge: invalid measurement unit")

	// ErrInvalidRotation indicates a rotation angle that is not a multiple of 90 degrees.
	ErrInvalidRotation = errors.New("pdfmerge: rotation must be a multiple of 90 degrees")

	// ErrDocumentClosed indicates an attempt to mutate a document after [Document.Close] or [Document.Output].
	ErrDocumentClosed = errors.New("pdfmerge: document is closed")

	// ErrInTemplate indicates an operation that is not allowed while recording a user template.
	ErrInTemplate = errors.New("pdfmerge: operation not allowed while writing to a template")

	// ErrNoPDFs indicates that [Merger.Merge] or [Merger.DuplexMerge] was called with no queued PDFs.
	ErrNoPDFs = errors.New("pdfmerge: no PDFs to merge")

	// ErrInvalidPages indicates an invalid page selection specification.
	ErrInvalidPages = errors.New("pdfmerge: invalid page selection")

	// ErrFileNotFound indicates that a PDF file path does not exist or cannot be read.
	ErrFileNotFound = errors.New("pdfmerge: PDF file not found")

	// ErrInvalidOption indicates an invalid configuration or option value.
	ErrInvalidOption = errors.New("pdfmerge: invalid option")
)
