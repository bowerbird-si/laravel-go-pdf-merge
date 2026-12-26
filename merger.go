package pdfmerge

import (
	"fmt"
	"io"
	"os"
	"strconv"
	"strings"
)

// PageSelection specifies which 1-based pages to include from a source PDF in [Merger].
type PageSelection struct {
	all   bool
	pages []int
}

// AllPages selects every page of a source PDF in order.
// PHP equivalent: 'all' passed to PDFMerger::addPDF() / addString().
func AllPages() PageSelection {
	return PageSelection{all: true}
}

// Pages selects an explicit list of 1-based page numbers (duplicates and custom order are preserved).
// PHP equivalent: [1, 3, 2] passed to PDFMerger::addPDF() / addString().
func Pages(numbers ...int) PageSelection {
	cp := make([]int, len(numbers))
	copy(cp, numbers)
	return PageSelection{pages: cp}
}

// maxSelectedPages is the number of pages one parsed page selection may name, ranges counted one
// page at a time. FPDI has no such limit; it keeps a selection from turning a short string into a
// list of any size.
const maxSelectedPages = 100_000

// ParsePageRange parses "all" (case-insensitive) or a comma-separated list of 1-based page
// numbers and inclusive ranges such as "1, 3, 6, 12-16".
func ParsePageRange(spec string) (PageSelection, error) {
	trimmed := strings.TrimSpace(spec)
	if trimmed == "" {
		return PageSelection{}, fmt.Errorf("%w: empty page specification", ErrInvalidPages)
	}
	if strings.EqualFold(trimmed, "all") {
		return AllPages(), nil
	}
	// The pages named so far are counted before any list is made for them.
	named := 0
	charge := func(more int) error {
		named += more
		if named > maxSelectedPages {
			return fmt.Errorf("%w: page selection %q names more than %d pages", ErrObjectCountExceeded, spec, maxSelectedPages)
		}
		return nil
	}
	var out []int
	for _, part := range strings.Split(trimmed, ",") {
		token := strings.TrimSpace(part)
		if token == "" {
			return PageSelection{}, fmt.Errorf("%w: empty range item in %q", ErrInvalidPages, spec)
		}
		if dash := strings.IndexByte(token, '-'); dash >= 0 {
			startStr := strings.TrimSpace(token[:dash])
			endStr := strings.TrimSpace(token[dash+1:])
			start, err1 := strconv.Atoi(startStr)
			end, err2 := strconv.Atoi(endStr)
			if err1 != nil || err2 != nil || start < 1 || end < start {
				return PageSelection{}, fmt.Errorf("%w: invalid page range %q", ErrInvalidPages, token)
			}
			if err := charge(end - start + 1); err != nil {
				return PageSelection{}, err
			}
			for p := start; p <= end; p++ {
				out = append(out, p)
			}
		} else {
			p, err := strconv.Atoi(token)
			if err != nil || p < 1 {
				return PageSelection{}, fmt.Errorf("%w: invalid page number %q", ErrInvalidPages, token)
			}
			if err := charge(1); err != nil {
				return PageSelection{}, err
			}
			out = append(out, p)
		}
	}
	if len(out) == 0 {
		return PageSelection{}, fmt.Errorf("%w: no pages selected", ErrInvalidPages)
	}
	return PageSelection{pages: out}, nil
}

// IsAll reports whether s selects all pages of a PDF.
func (s PageSelection) IsAll() bool {
	return s.all
}

// Numbers returns a copy of the explicit page numbers (nil when [PageSelection.IsAll] is true).
func (s PageSelection) Numbers() []int {
	if s.all {
		return nil
	}
	cp := make([]int, len(s.pages))
	copy(cp, s.pages)
	return cp
}

func (s PageSelection) validate() error {
	if s.all {
		return nil
	}
	if len(s.pages) == 0 {
		return fmt.Errorf("%w: page selection is empty", ErrInvalidPages)
	}
	for _, p := range s.pages {
		if p < 1 {
			return fmt.Errorf("%w: page number %d must be >= 1", ErrInvalidPages, p)
		}
	}
	return nil
}

type mergeInput struct {
	name        string
	path        string
	data        []byte
	pages       PageSelection
	orientation Orientation
}

// Merger combines multiple PDFs and page ranges into a single output PDF document.
//
// PHP equivalent: Webklex\PDFMerger\PDFMerger.
type Merger struct {
	opts     []Option
	limits   Limits
	doc      *Document
	files    []mergeInput
	fileName string
}

// NewMerger creates a new [Merger] initialized with default filename "undefined.pdf".
//
// PHP equivalent: Webklex\PDFMerger\PDFMerger::__construct() / PDFMerger::init().
func NewMerger(opts ...Option) (*Merger, error) {
	cfg, err := applyOptions(opts)
	if err != nil {
		return nil, err
	}
	doc, err := NewDocument(opts...)
	if err != nil {
		return nil, err
	}
	cpOpts := make([]Option, len(opts))
	copy(cpOpts, opts)
	return &Merger{
		opts:     cpOpts,
		limits:   cfg.limits,
		doc:      doc,
		fileName: "undefined.pdf",
	}, nil
}

// Init resets the merger with a fresh internal [*Document] and clears queued inputs.
//
// PHP equivalent: Webklex\PDFMerger\PDFMerger::init().
func (m *Merger) Init() (*Merger, error) {
	doc, err := NewDocument(m.opts...)
	if err != nil {
		return nil, err
	}
	m.doc = doc
	m.files = nil
	return m, nil
}

// SetFileName sets the default output filename used by [Merger.Save] and HTTP adapters.
//
// PHP equivalent: Webklex\PDFMerger\PDFMerger::setFileName().
func (m *Merger) SetFileName(name string) *Merger {
	m.fileName = name
	return m
}

// FileName returns the configured output filename (default "undefined.pdf").
func (m *Merger) FileName() string {
	return m.fileName
}

// Document returns the underlying FPDI [*Document] for setting metadata, compression, or overlays.
func (m *Merger) Document() *Document {
	return m.doc
}

// AddPDF queues a PDF file on disk for merging.
// Applications must validate and confine untrusted file paths before calling AddPDF.
//
// PHP equivalent: Webklex\PDFMerger\PDFMerger::addPDF($filePath, $pages, $orientation).
func (m *Merger) AddPDF(filePath string, pages PageSelection, orientation Orientation) error {
	info, err := os.Stat(filePath)
	if err != nil || info.IsDir() {
		return fmt.Errorf("%w: %s", ErrFileNotFound, filePath)
	}
	if info.Size() > m.limits.MaxInputBytes {
		return fmt.Errorf("%w: %s exceeds %d bytes", ErrInputSizeExceeded, filePath, m.limits.MaxInputBytes)
	}
	if err := pages.validate(); err != nil {
		return err
	}
	ori, err := normalizeOptionalOrientation(orientation)
	if err != nil {
		return err
	}
	m.files = append(m.files, mergeInput{
		name:        filePath,
		path:        filePath,
		pages:       pages,
		orientation: ori,
	})
	return nil
}

// AddBytes queues raw PDF bytes in memory for merging (without writing temporary files to disk).
//
// PHP equivalent: Webklex\PDFMerger\PDFMerger::addString($string, $pages, $orientation).
func (m *Merger) AddBytes(data []byte, pages PageSelection, orientation Orientation) error {
	if int64(len(data)) > m.limits.MaxInputBytes {
		return fmt.Errorf("%w: input size %d exceeds %d bytes", ErrInputSizeExceeded, len(data), m.limits.MaxInputBytes)
	}
	if err := pages.validate(); err != nil {
		return err
	}
	ori, err := normalizeOptionalOrientation(orientation)
	if err != nil {
		return err
	}
	cp := make([]byte, len(data))
	copy(cp, data)
	m.files = append(m.files, mergeInput{
		name:        "<bytes>",
		data:        cp,
		pages:       pages,
		orientation: ori,
	})
	return nil
}

// AddString queues raw PDF content supplied as a string in memory for merging.
//
// PHP equivalent: Webklex\PDFMerger\PDFMerger::addString($string, $pages, $orientation).
func (m *Merger) AddString(data string, pages PageSelection, orientation Orientation) error {
	return m.AddBytes([]byte(data), pages, orientation)
}

// AddReader reads a PDF from r (bounded by [Limits.MaxInputBytes]) and queues it for merging.
func (m *Merger) AddReader(r io.Reader, pages PageSelection, orientation Orientation) error {
	if r == nil {
		return fmt.Errorf("%w: nil reader", ErrInvalidOption)
	}
	limited := io.LimitReader(r, m.limits.MaxInputBytes+1)
	data, err := io.ReadAll(limited)
	if err != nil {
		return err
	}
	if int64(len(data)) > m.limits.MaxInputBytes {
		return fmt.Errorf("%w: input size exceeds %d bytes", ErrInputSizeExceeded, m.limits.MaxInputBytes)
	}
	return m.AddBytes(data, pages, orientation)
}

// Merge combines all queued PDFs into the merger's [*Document].
// An optional default orientation overrides auto-detected orientation for files that did not specify one.
//
// PHP equivalent: Webklex\PDFMerger\PDFMerger::merge($orientation).
func (m *Merger) Merge(orientation ...Orientation) error {
	var ori Orientation
	if len(orientation) > 0 {
		var err error
		ori, err = normalizeOptionalOrientation(orientation[0])
		if err != nil {
			return err
		}
	}
	return m.doMerge(ori, false)
}

// DuplexMerge combines all queued PDFs and inserts a blank page after any source PDF that leaves
// the merged document with an odd page count so double-sided printing starts each document on a fresh sheet.
// Defaults orientation to [OrientationPortrait] ("P") when omitted, matching PHP's duplexMerge($orientation = 'P').
//
// PHP equivalent: Webklex\PDFMerger\PDFMerger::duplexMerge($orientation).
func (m *Merger) DuplexMerge(orientation ...Orientation) error {
	ori := OrientationPortrait
	if len(orientation) > 0 && strings.TrimSpace(string(orientation[0])) != "" {
		var err error
		ori, err = normalizeOrientation(orientation[0])
		if err != nil {
			return err
		}
	}
	return m.doMerge(ori, true)
}

func (m *Merger) doMerge(defaultOrientation Orientation, duplexSafe bool) error {
	if len(m.files) == 0 {
		return ErrNoPDFs
	}

	for _, file := range m.files {
		fileOri := file.orientation
		if fileOri == OrientationAuto {
			fileOri = defaultOrientation
		}

		var (
			count int
			err   error
		)
		if file.data != nil {
			count, err = m.doc.SetSourceBytes(file.data)
		} else {
			count, err = m.doc.SetSourceFile(file.path)
		}
		if err != nil {
			return err
		}

		// PHP merges `for ($i = 1; $i <= $count; $i++)`: a declared count beyond the pages that
		// exist ends the merge at the first page that is missing, and no list of that many page
		// numbers is made.
		var lastSize TemplateSize
		hasPage := false
		mergePage := func(pageNum int) error {
			if pageNum < 1 || pageNum > count {
				return fmt.Errorf("%w: page number \"%d\" out of available page range (1 - %d) in '%s'", ErrPageOutOfRange, pageNum, count, file.name)
			}
			tpl, err := m.doc.ImportPage(pageNum)
			if err != nil {
				return err
			}
			size, err := m.doc.GetTemplateSize(tpl, 0, 0)
			if err != nil {
				return err
			}
			autoOri := size.Orientation
			if fileOri != OrientationAuto {
				autoOri = fileOri
			}
			if err := m.doc.AddPage(autoOri, CustomPageSize(size.Width, size.Height), 0); err != nil {
				return err
			}
			if _, err := m.doc.UseTemplate(tpl); err != nil {
				return err
			}
			lastSize, hasPage = size, true
			return nil
		}
		if file.pages.all {
			for pageNum := 1; pageNum <= count; pageNum++ {
				if err := mergePage(pageNum); err != nil {
					return err
				}
			}
		} else {
			for _, pageNum := range file.pages.pages {
				if err := mergePage(pageNum); err != nil {
					return err
				}
			}
		}

		if duplexSafe && hasPage && m.doc.PageCount()%2 != 0 {
			blankOri := fileOri
			if blankOri == OrientationAuto {
				blankOri = lastSize.Orientation
			}
			if err := m.doc.AddPage(blankOri, CustomPageSize(lastSize.Width, lastSize.Height), 0); err != nil {
				return err
			}
		}
	}

	return nil
}

// Output returns the serialized merged PDF bytes.
//
// PHP equivalent: Webklex\PDFMerger\PDFMerger::output().
func (m *Merger) Output() ([]byte, error) {
	return m.doc.Output()
}

// Save writes the merged PDF bytes to filePath (or to [Merger.FileName] when omitted or empty).
//
// PHP equivalent: Webklex\PDFMerger\PDFMerger::save($filePath).
func (m *Merger) Save(filePath ...string) error {
	target := m.fileName
	if len(filePath) > 0 && filePath[0] != "" {
		target = filePath[0]
	}
	return m.doc.SaveFile(target)
}

// WriteTo writes the merged PDF bytes to w.
func (m *Merger) WriteTo(w io.Writer) (int64, error) {
	return m.doc.WriteTo(w)
}
