package laravelpdfmerge

import (
	"fmt"
	"strings"

	"github.com/bowerbird-si/laravel-go-pdf-merge"
)

// Config holds the Laravel application defaults for PDF parsing, template import, and merging.
type Config struct {
	// Limits caps untrusted PDF parsing and output memory/recursion.
	// Zero fields inherit from [pdfmerge.DefaultLimits].
	Limits pdfmerge.Limits

	// DefaultOrientation sets the default document orientation (Portrait or Landscape).
	DefaultOrientation pdfmerge.Orientation

	// DefaultUnit sets the default measurement unit (pt, mm, cm, in). Default: mm.
	DefaultUnit pdfmerge.Unit

	// DefaultPageSize sets the default page size. Default: A4.
	DefaultPageSize pdfmerge.PageSize

	// DefaultFileName sets the initial filename for new mergers. Default: "undefined.pdf".
	DefaultFileName string

	// Compress enables FlateDecode compression on newly written content streams. Default: true.
	Compress bool

	// Disk names an optional default go.laravel.com/storage disk used by [Merger.SaveContext].
	Disk string
}

// DefaultConfig returns the default Laravel PDF merger configuration matching FPDF and
// webklex/laravel-pdfmerger defaults with conservative untrusted-PDF security limits.
func DefaultConfig() Config {
	return Config{
		Limits:             pdfmerge.DefaultLimits(),
		DefaultOrientation: pdfmerge.OrientationPortrait,
		DefaultUnit:        pdfmerge.UnitMM,
		DefaultPageSize:    pdfmerge.PageSizeA4,
		DefaultFileName:    "undefined.pdf",
		Compress:           true,
	}
}

// Clone returns a value copy of c.
func (c Config) Clone() Config {
	return c
}

// Validate checks that every field of c is valid.
func (c Config) Validate() error {
	if err := c.Limits.Validate(); err != nil {
		return err
	}
	if _, err := pdfmerge.NewDocument(c.coreOptions(nil)...); err != nil {
		return err
	}
	if strings.ContainsAny(c.DefaultFileName, "\r\n\x00") {
		return fmt.Errorf("%w: DefaultFileName must not contain control characters", pdfmerge.ErrInvalidOption)
	}
	return nil
}

func (c Config) coreOptions(extra []pdfmerge.Option) []pdfmerge.Option {
	opts := make([]pdfmerge.Option, 0, 5+len(extra))
	opts = append(opts,
		pdfmerge.WithLimits(c.Limits),
		pdfmerge.WithCompression(c.Compress),
	)
	if c.DefaultOrientation != pdfmerge.OrientationAuto {
		opts = append(opts, pdfmerge.WithOrientation(c.DefaultOrientation))
	}
	if c.DefaultUnit != "" {
		opts = append(opts, pdfmerge.WithUnit(c.DefaultUnit))
	}
	if c.DefaultPageSize.Name != "" || c.DefaultPageSize.Width != 0 || c.DefaultPageSize.Height != 0 {
		opts = append(opts, pdfmerge.WithPageSize(c.DefaultPageSize))
	}
	opts = append(opts, extra...)
	return opts
}
