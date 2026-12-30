package pdfmerge

// Limits defines resource and recursion ceilings enforced while parsing untrusted PDFs and
// writing merged PDF output. A field that is zero or negative takes its default.
//
// MaxNestedObjectDepth, MaxNestedObjectCount and TrailerSearchLength match setasign/fpdi 2.6.12
// ($maxNestedObjectLevel = 20, $maxNestedObjectsCount = 50_000, $trailerSearchLength = 5500), and
// MaxDecompressedBytes matches its $maxDecodedDataSize = 32 MiB. FPDI has no other limit; the
// remaining ones are this port's own.
type Limits struct {
	// MaxInputBytes caps the byte size of a single source PDF read from an io.Reader or file.
	// Default: 64 MiB.
	MaxInputBytes int64

	// MaxDecompressedBytes caps the decompressed byte length of any single PDF stream.
	// Matches FPDI's Flate::$maxDecodedDataSize and Lzw::$maxDecodedDataSize. Default: 32 MiB.
	MaxDecompressedBytes int64

	// MaxTotalDecompressedBytes caps the bytes produced by decoding every stream of one document,
	// counted over all filter stages. Default: 128 MiB.
	MaxTotalDecompressedBytes int64

	// MaxRepeatedCompressedBytes caps compressed input read again across streams and retries. Default: 16 MiB.
	MaxRepeatedCompressedBytes int64

	// MaxNestedObjectDepth caps direct array and dictionary nesting depth.
	// Matches FPDI's PdfParser::$maxNestedObjectLevel. Default: 20.
	MaxNestedObjectDepth int

	// MaxNestedObjectCount caps the values and keys read inside one indirect object.
	// Matches FPDI's PdfParser::$maxNestedObjectsCount. Default: 50,000.
	MaxNestedObjectCount int

	// MaxXrefEntries caps the cross-reference entries read from all sections together.
	// Default: 500,000.
	MaxXrefEntries int

	// MaxObjectCount caps the indirect objects parsed or copied per document.
	// Default: 500,000.
	MaxObjectCount int

	// MaxObjectStreamObjects caps the number of compressed objects allowed in one /ObjStm stream.
	// Default: 10,000.
	MaxObjectStreamObjects int

	// MaxOutputBytes caps the bytes of one written document: its imported page streams, templates
	// and output. Default: 256 MiB.
	MaxOutputBytes int64

	// MaxPageCount caps the number of pages found in one document's page tree.
	// Default: 100,000.
	MaxPageCount int

	// TrailerSearchLength is the trailing byte window scanned for "startxref".
	// Matches FPDI's CrossReference::$trailerSearchLength. Default: 5500.
	TrailerSearchLength int
}

// MaxChainSteps is the number of steps a document may take beyond the first in a chain of
// references, and beyond the FreeChainNodes-th node of a walk up /Parent or down /Pages. An
// honest document takes none: its chains have one link, and its page tree is walked once.
const MaxChainSteps int64 = 1_000_000

// FreeChainNodes is the number of nodes a walk up /Parent or down /Pages takes before its steps
// count against MaxChainSteps.
const FreeChainNodes int64 = 64

// MaxLinkValues is the number of values the links of a document may hold: the values of their
// flattened dictionaries and the numbers of their quad points.
const MaxLinkValues int64 = 1_000_000

// DefaultLimits returns conservative security limits suitable for untrusted PDF input.
func DefaultLimits() Limits {
	return Limits{
		MaxRepeatedCompressedBytes: 16 << 20,
		MaxInputBytes:              64 * 1024 * 1024,
		MaxDecompressedBytes:       32 * 1024 * 1024,
		MaxTotalDecompressedBytes:  128 * 1024 * 1024,
		MaxNestedObjectDepth:       20,
		MaxNestedObjectCount:       50000,
		MaxXrefEntries:             500000,
		MaxObjectCount:             500000,
		MaxObjectStreamObjects:     10000,
		MaxOutputBytes:             256 * 1024 * 1024,
		MaxPageCount:               100000,
		TrailerSearchLength:        5500,
	}
}

func (l Limits) withDefaults() Limits {
	d := DefaultLimits()
	if l.MaxRepeatedCompressedBytes <= 0 {
		l.MaxRepeatedCompressedBytes = d.MaxRepeatedCompressedBytes
	}
	if l.MaxInputBytes <= 0 {
		l.MaxInputBytes = d.MaxInputBytes
	}
	if l.MaxDecompressedBytes <= 0 {
		l.MaxDecompressedBytes = d.MaxDecompressedBytes
	}
	if l.MaxTotalDecompressedBytes <= 0 {
		l.MaxTotalDecompressedBytes = d.MaxTotalDecompressedBytes
	}
	if l.MaxNestedObjectDepth <= 0 {
		l.MaxNestedObjectDepth = d.MaxNestedObjectDepth
	}
	if l.MaxNestedObjectCount <= 0 {
		l.MaxNestedObjectCount = d.MaxNestedObjectCount
	}
	if l.MaxXrefEntries <= 0 {
		l.MaxXrefEntries = d.MaxXrefEntries
	}
	if l.MaxObjectCount <= 0 {
		l.MaxObjectCount = d.MaxObjectCount
	}
	if l.MaxObjectStreamObjects <= 0 {
		l.MaxObjectStreamObjects = d.MaxObjectStreamObjects
	}
	if l.MaxOutputBytes <= 0 {
		l.MaxOutputBytes = d.MaxOutputBytes
	}
	if l.MaxPageCount <= 0 {
		l.MaxPageCount = d.MaxPageCount
	}
	if l.TrailerSearchLength <= 0 {
		l.TrailerSearchLength = d.TrailerSearchLength
	}
	return l
}

// Option configures a [Parser], [Document], or [Merger].
type Option func(*options) error

type options struct {
	limits      Limits
	orientation Orientation
	unit        Unit
	pageSize    PageSize
	compress    *bool
}

func defaultOptions() options {
	return options{
		limits:      DefaultLimits(),
		orientation: OrientationPortrait,
		unit:        UnitMM,
		pageSize:    PageSizeA4,
	}
}

func applyOptions(opts []Option) (options, error) {
	cfg := defaultOptions()
	for _, opt := range opts {
		if opt == nil {
			continue
		}
		if err := opt(&cfg); err != nil {
			return options{}, err
		}
	}
	cfg.limits = cfg.limits.withDefaults()
	return cfg, nil
}

// WithLimits sets custom security and resource limits. Zero fields inherit from [DefaultLimits].
func WithLimits(limits Limits) Option {
	return func(o *options) error {
		o.limits = limits.withDefaults()
		return nil
	}
}

// WithOrientation sets the default page orientation for a [Document] (Portrait or Landscape).
// PHP equivalent: FPDF::__construct($orientation, ...).
func WithOrientation(orientation Orientation) Option {
	return func(o *options) error {
		norm, err := normalizeOrientation(orientation)
		if err != nil {
			return err
		}
		o.orientation = norm
		return nil
	}
}

// WithUnit sets the user measurement unit for a [Document] (pt, mm, cm, in).
// PHP equivalent: FPDF::__construct(..., $unit, ...).
func WithUnit(unit Unit) Option {
	return func(o *options) error {
		if _, err := unitScaleFactor(unit); err != nil {
			return err
		}
		o.unit = unit
		return nil
	}
}

// WithPageSize sets the default page size for a [Document].
// PHP equivalent: FPDF::__construct(..., $size).
func WithPageSize(size PageSize) Option {
	return func(o *options) error {
		if err := size.validate(); err != nil {
			return err
		}
		o.pageSize = size
		return nil
	}
}

// WithCompression enables or disables FlateDecode compression for written streams.
// PHP equivalent: FPDF::SetCompression($compress).
func WithCompression(compress bool) Option {
	return func(o *options) error {
		o.compress = &compress
		return nil
	}
}
