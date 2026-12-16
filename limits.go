package pdfmerge

import "fmt"

// Limits defines resource and recursion ceilings enforced while parsing untrusted PDFs
// and writing merged PDF output. Zero fields fall back to [DefaultLimits] when validated
// via [Limits.withDefaults].
type Limits struct {
	// MaxInputBytes caps the byte size of a single source PDF read from an io.Reader or file.
	// Default: 64 MiB.
	MaxInputBytes int64

	// MaxDecompressedBytes caps the decompressed byte length of any single PDF stream.
	// Matches FPDI's Flate::$maxDecodedDataSize and Lzw::$maxDecodedDataSize (32 MiB).
	MaxDecompressedBytes int64

	// MaxTotalDecompressedBytes caps cumulative decompressed bytes across one parsed document.
	// Default: 128 MiB.
	MaxTotalDecompressedBytes int64

	// MaxNestedObjectDepth caps direct array and dictionary nesting depth.
	// Matches FPDI's PdfParser::$maxNestedObjectLevel (20).
	MaxNestedObjectDepth int

	// MaxNestedObjectCount caps total values parsed inside a single direct array/dictionary container.
	// Matches FPDI's PdfParser::$maxNestedObjectsCount (50,000).
	MaxNestedObjectCount int

	// MaxObjectCount caps total cross-reference entries or copied indirect objects per document.
	// Default: 100,000.
	MaxObjectCount int

	// MaxXrefChainDepth caps the number of /Prev and /XRefStm cross-reference sections followed.
	// Default: 64.
	MaxXrefChainDepth int

	// MaxIndirectRefDepth caps consecutive indirect object reference hops during resolution or flattening.
	// Default: 64.
	MaxIndirectRefDepth int

	// MaxPageTreeDepth caps /Pages node nesting depth and /Parent inheritance hops.
	// Default: 64.
	MaxPageTreeDepth int

	// MaxPageCount caps the number of pages accepted from a source PDF or added to an output document.
	// Default: 10,000.
	MaxPageCount int

	// MaxFilterChainLength caps the number of filters applied to a single PDF stream.
	// Default: 8.
	MaxFilterChainLength int

	// MaxObjectStreamObjects caps the number of compressed objects allowed in one /ObjStm stream.
	// Default: 10,000.
	MaxObjectStreamObjects int

	// MaxOutputBytes caps the serialized output PDF size.
	// Default: 256 MiB.
	MaxOutputBytes int64

	// TrailerSearchLength is the trailing byte window scanned for "startxref".
	// Matches FPDI's CrossReference::$trailerSearchLength (5500).
	TrailerSearchLength int
}

// DefaultLimits returns conservative security limits suitable for untrusted PDF input.
func DefaultLimits() Limits {
	return Limits{
		MaxInputBytes:             64 * 1024 * 1024,
		MaxDecompressedBytes:      32 * 1024 * 1024,
		MaxTotalDecompressedBytes: 128 * 1024 * 1024,
		MaxNestedObjectDepth:      20,
		MaxNestedObjectCount:      50000,
		MaxObjectCount:            100000,
		MaxXrefChainDepth:         64,
		MaxIndirectRefDepth:       64,
		MaxPageTreeDepth:          64,
		MaxPageCount:              10000,
		MaxFilterChainLength:      8,
		MaxObjectStreamObjects:    10000,
		MaxOutputBytes:            256 * 1024 * 1024,
		TrailerSearchLength:       5500,
	}
}

// Validate checks that every configured limit is non-negative and internally consistent.
// Zero values are treated as unset and filled from [DefaultLimits] when used.
func (l Limits) Validate() error {
	if l.MaxInputBytes < 0 {
		return fmt.Errorf("%w: MaxInputBytes must not be negative", ErrInvalidOption)
	}
	if l.MaxDecompressedBytes < 0 {
		return fmt.Errorf("%w: MaxDecompressedBytes must not be negative", ErrInvalidOption)
	}
	if l.MaxTotalDecompressedBytes < 0 {
		return fmt.Errorf("%w: MaxTotalDecompressedBytes must not be negative", ErrInvalidOption)
	}
	if l.MaxNestedObjectDepth < 0 {
		return fmt.Errorf("%w: MaxNestedObjectDepth must not be negative", ErrInvalidOption)
	}
	if l.MaxNestedObjectCount < 0 {
		return fmt.Errorf("%w: MaxNestedObjectCount must not be negative", ErrInvalidOption)
	}
	if l.MaxObjectCount < 0 {
		return fmt.Errorf("%w: MaxObjectCount must not be negative", ErrInvalidOption)
	}
	if l.MaxXrefChainDepth < 0 {
		return fmt.Errorf("%w: MaxXrefChainDepth must not be negative", ErrInvalidOption)
	}
	if l.MaxIndirectRefDepth < 0 {
		return fmt.Errorf("%w: MaxIndirectRefDepth must not be negative", ErrInvalidOption)
	}
	if l.MaxPageTreeDepth < 0 {
		return fmt.Errorf("%w: MaxPageTreeDepth must not be negative", ErrInvalidOption)
	}
	if l.MaxPageCount < 0 {
		return fmt.Errorf("%w: MaxPageCount must not be negative", ErrInvalidOption)
	}
	if l.MaxFilterChainLength < 0 {
		return fmt.Errorf("%w: MaxFilterChainLength must not be negative", ErrInvalidOption)
	}
	if l.MaxObjectStreamObjects < 0 {
		return fmt.Errorf("%w: MaxObjectStreamObjects must not be negative", ErrInvalidOption)
	}
	if l.MaxOutputBytes < 0 {
		return fmt.Errorf("%w: MaxOutputBytes must not be negative", ErrInvalidOption)
	}
	if l.TrailerSearchLength < 0 {
		return fmt.Errorf("%w: TrailerSearchLength must not be negative", ErrInvalidOption)
	}
	return nil
}

func (l Limits) withDefaults() Limits {
	d := DefaultLimits()
	if l.MaxInputBytes == 0 {
		l.MaxInputBytes = d.MaxInputBytes
	}
	if l.MaxDecompressedBytes == 0 {
		l.MaxDecompressedBytes = d.MaxDecompressedBytes
	}
	if l.MaxTotalDecompressedBytes == 0 {
		l.MaxTotalDecompressedBytes = d.MaxTotalDecompressedBytes
	}
	if l.MaxNestedObjectDepth == 0 {
		l.MaxNestedObjectDepth = d.MaxNestedObjectDepth
	}
	if l.MaxNestedObjectCount == 0 {
		l.MaxNestedObjectCount = d.MaxNestedObjectCount
	}
	if l.MaxObjectCount == 0 {
		l.MaxObjectCount = d.MaxObjectCount
	}
	if l.MaxXrefChainDepth == 0 {
		l.MaxXrefChainDepth = d.MaxXrefChainDepth
	}
	if l.MaxIndirectRefDepth == 0 {
		l.MaxIndirectRefDepth = d.MaxIndirectRefDepth
	}
	if l.MaxPageTreeDepth == 0 {
		l.MaxPageTreeDepth = d.MaxPageTreeDepth
	}
	if l.MaxPageCount == 0 {
		l.MaxPageCount = d.MaxPageCount
	}
	if l.MaxFilterChainLength == 0 {
		l.MaxFilterChainLength = d.MaxFilterChainLength
	}
	if l.MaxObjectStreamObjects == 0 {
		l.MaxObjectStreamObjects = d.MaxObjectStreamObjects
	}
	if l.MaxOutputBytes == 0 {
		l.MaxOutputBytes = d.MaxOutputBytes
	}
	if l.TrailerSearchLength == 0 {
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
	if err := cfg.limits.Validate(); err != nil {
		return options{}, err
	}
	cfg.limits = cfg.limits.withDefaults()
	return cfg, nil
}

// WithLimits sets custom security and resource limits. Zero fields inherit from [DefaultLimits].
func WithLimits(limits Limits) Option {
	return func(o *options) error {
		if err := limits.Validate(); err != nil {
			return err
		}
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
