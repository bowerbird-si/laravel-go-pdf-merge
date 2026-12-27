package pdfmerge

import (
	"bytes"
	"compress/zlib"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf16"
)

// Unit identifies the user coordinate unit used by [Document].
//
// PHP equivalent: FPDF::__construct(..., $unit, ...).
type Unit string

const (
	// UnitPT is PostScript points (1/72 inch).
	UnitPT Unit = "pt"
	// UnitMM is millimeters (FPDF default).
	UnitMM Unit = "mm"
	// UnitCM is centimeters.
	UnitCM Unit = "cm"
	// UnitIN is inches (72 points).
	UnitIN Unit = "in"
)

func unitScaleFactor(u Unit) (float64, error) {
	switch Unit(strings.ToLower(string(u))) {
	case "", UnitMM:
		return 72.0 / 25.4, nil
	case UnitPT:
		return 1.0, nil
	case UnitCM:
		return 72.0 / 2.54, nil
	case UnitIN:
		return 72.0, nil
	default:
		return 0, fmt.Errorf("%w: %q", ErrInvalidUnit, u)
	}
}

// Orientation specifies portrait ("P"), landscape ("L"), or automatic ("") page orientation.
//
// PHP equivalent: FPDF orientation strings ('P', 'Portrait', 'L', 'Landscape').
type Orientation string

const (
	// OrientationAuto leaves orientation unset so the merger or document default decides.
	OrientationAuto Orientation = ""
	// OrientationPortrait selects vertical (portrait) orientation ("P").
	OrientationPortrait Orientation = "P"
	// OrientationLandscape selects horizontal (landscape) orientation ("L").
	OrientationLandscape Orientation = "L"
)

func normalizeOrientation(o Orientation) (Orientation, error) {
	switch strings.ToLower(strings.TrimSpace(string(o))) {
	case "p", "portrait":
		return OrientationPortrait, nil
	case "l", "landscape":
		return OrientationLandscape, nil
	default:
		return "", fmt.Errorf("%w: %q", ErrInvalidOrientation, o)
	}
}

func normalizeOptionalOrientation(o Orientation) (Orientation, error) {
	if strings.TrimSpace(string(o)) == "" {
		return OrientationAuto, nil
	}
	return normalizeOrientation(o)
}

// PageSize specifies either a standard named FPDF page size or custom dimensions in the document's unit.
//
// PHP equivalent: FPDF page size parameter ('A3', 'A4', 'A5', 'Letter', 'Legal', or [width, height]).
type PageSize struct {
	Name   string
	Width  float64
	Height float64
}

var (
	// PageSizeA3 is ISO A3 (841.89 x 1190.55 pt).
	PageSizeA3 = PageSize{Name: "A3"}
	// PageSizeA4 is ISO A4 (595.28 x 841.89 pt), FPDF's default.
	PageSizeA4 = PageSize{Name: "A4"}
	// PageSizeA5 is ISO A5 (420.94 x 595.28 pt).
	PageSizeA5 = PageSize{Name: "A5"}
	// PageSizeLetter is US Letter (612 x 792 pt).
	PageSizeLetter = PageSize{Name: "Letter"}
	// PageSizeLegal is US Legal (612 x 1008 pt).
	PageSizeLegal = PageSize{Name: "Legal"}
)

var stdPageSizesPt = map[string][2]float64{
	"a3":     {841.89, 1190.55},
	"a4":     {595.28, 841.89},
	"a5":     {420.94, 595.28},
	"letter": {612, 792},
	"legal":  {612, 1008},
}

// CustomPageSize constructs a custom [PageSize] in the document's user unit.
func CustomPageSize(width, height float64) PageSize {
	return PageSize{Width: width, Height: height}
}

func (s PageSize) isZero() bool {
	return s.Name == "" && s.Width == 0 && s.Height == 0
}

func (s PageSize) validate() error {
	if s.Name != "" {
		if _, ok := stdPageSizesPt[strings.ToLower(s.Name)]; !ok {
			return fmt.Errorf("%w: unknown page size %q", ErrInvalidPageSize, s.Name)
		}
		return nil
	}
	if !isPositiveFinite(s.Width) || !isPositiveFinite(s.Height) {
		return fmt.Errorf("%w: custom page size must have positive finite width and height", ErrInvalidPageSize)
	}
	return nil
}

// resolve returns [shorter, longer] in user units, matching FPDF::_getpagesize().
func (s PageSize) resolve(k float64) ([2]float64, error) {
	if err := s.validate(); err != nil {
		return [2]float64{}, err
	}
	if s.Name != "" {
		pt := stdPageSizesPt[strings.ToLower(s.Name)]
		return [2]float64{pt[0] / k, pt[1] / k}, nil
	}
	if s.Width > s.Height {
		return [2]float64{s.Height, s.Width}, nil
	}
	return [2]float64{s.Width, s.Height}, nil
}

func isPositiveFinite(v float64) bool {
	return !math.IsNaN(v) && !math.IsInf(v, 0) && v > 0
}

func isFinite(v float64) bool {
	return !math.IsNaN(v) && !math.IsInf(v, 0)
}

// TemplateID uniquely identifies an imported page or user-defined Form XObject template.
type TemplateID string

// TemplateSize holds the calculated size and orientation of a template in user units.
//
// PHP equivalent: return array of Fpdi::getTemplateSize() (width, height, orientation).
type TemplateSize struct {
	Width       float64
	Height      float64
	Orientation Orientation
}

// ImportOption configures [Document.ImportPage].
type ImportOption func(*importConfig)

type importConfig struct {
	box                 PageBox
	groupXObject        bool
	importExternalLinks bool
}

// WithPageBox selects which PDF page boundary box to import (default: [CropBox]).
func WithPageBox(box PageBox) ImportOption {
	return func(c *importConfig) {
		c.box = box
	}
}

// WithGroupXObject controls whether the imported Form XObject declares a Transparency /Group dictionary (default: true).
func WithGroupXObject(enabled bool) ImportOption {
	return func(c *importConfig) {
		c.groupXObject = enabled
	}
}

// WithImportExternalLinks controls whether external URI link annotations are extracted and re-emitted (default: false).
func WithImportExternalLinks(enabled bool) ImportOption {
	return func(c *importConfig) {
		c.importExternalLinks = enabled
	}
}

// UseOption configures [Document.UseTemplate].
type UseOption func(*useConfig)

type useConfig struct {
	x              float64
	y              float64
	width          *float64
	height         *float64
	adjustPageSize bool
}

// WithPosition sets the upper-left placement coordinates (x, y) in user units.
func WithPosition(x, y float64) UseOption {
	return func(c *useConfig) {
		c.x = x
		c.y = y
	}
}

// WithWidth sets the target template width in user units; height is auto-scaled if unset.
func WithWidth(width float64) UseOption {
	return func(c *useConfig) {
		c.width = &width
	}
}

// WithHeight sets the target template height in user units; width is auto-scaled if unset.
func WithHeight(height float64) UseOption {
	return func(c *useConfig) {
		c.height = &height
	}
}

// WithAdjustPageSize resizes and reorients the current page to match the placed template.
func WithAdjustPageSize(adjust bool) UseOption {
	return func(c *useConfig) {
		c.adjustPageSize = adjust
	}
}

type pageLink struct {
	xPt          float64
	yPt          float64
	wPt          float64
	hPt          float64
	uri          string
	internalID   int
	objNum       int
	importedLink *ExternalLink
	quadPoints   []float64
}

type internalLinkTarget struct {
	page int
	y    float64
}

type pageRecord struct {
	content  strings.Builder
	sizePt   *[2]float64
	rotation int
	objNum   int
	links    []pageLink
}

type userTemplate struct {
	id           string
	objectNumber int
	buffer       strings.Builder
	width        float64
	height       float64
	groupXObject bool
	savedState   templateSavedState
}

type templateSavedState struct {
	x, y      float64
	w, h      float64
	wPt, hPt  float64
	lMargin   float64
	tMargin   float64
	rMargin   float64
	bMargin   float64
	lineWidth float64
	drawColor string
	fillColor string
	autoBreak bool
}

type importedPageRecord struct {
	id            string
	readerID      string
	objectNumber  int
	width         float64
	height        float64
	stream        *Stream
	externalLinks []ExternalLink
}

// Document is the minimal FPDF 1.9.0 writer extended with FpdfTpl templates and FPDI page import.
//
// PHP equivalent: setasign\Fpdi\Fpdi (extending setasign\Fpdi\FpdfTpl and FPDF).
type Document struct {
	limits Limits

	// FPDF state (0=initial, 1=between pages, 2=in page, 3=closed)
	state   int
	page    int
	n       int
	offsets map[int]int
	buf     bytes.Buffer
	// numBuf holds a number while it is written.
	numBuf   [32]byte
	pages    []*pageRecord
	compress bool
	k        float64

	defOrientation Orientation
	curOrientation Orientation
	defPageSize    [2]float64
	curPageSize    [2]float64
	curRotation    int
	w, h           float64
	wPt, hPt       float64

	lMargin, tMargin, rMargin, bMargin float64
	autoPageBreak                      bool
	x, y                               float64
	lineWidth                          float64
	drawColor                          string
	fillColor                          string

	zoomMode     string
	zoomPercent  float64
	hasZoomPct   bool
	layoutMode   string
	metadata     []DictEntry
	creationDate *time.Time
	pdfVersion   string

	links []internalLinkTarget

	// FpdfTpl state
	templates         map[TemplateID]*userTemplate
	templateOrder     []TemplateID
	currentTemplateID TemplateID
	templateSeq       int

	// FPDI state
	readers         map[string]*Reader
	readerOrder     []string
	currentReaderID string
	importedPages   map[TemplateID]*importedPageRecord
	importedOrder   []TemplateID
	objectMap       map[string]map[int]int
	objectsToCopy   map[string][]int
	copiedCount     int
	writeErr        error
	// Bytes held for the output so far: imported page streams and template buffers.
	heldBytes int
}

// NewDocument creates a new FPDI/FPDF [Document] with default settings (Portrait, mm, A4, compression enabled).
//
// PHP equivalent: new \setasign\Fpdi\Fpdi($orientation, $unit, $size).
func NewDocument(opts ...Option) (*Document, error) {
	cfg, err := applyOptions(opts)
	if err != nil {
		return nil, err
	}
	k, err := unitScaleFactor(cfg.unit)
	if err != nil {
		return nil, err
	}
	pageSize, err := cfg.pageSize.resolve(k)
	if err != nil {
		return nil, err
	}
	ori, err := normalizeOrientation(cfg.orientation)
	if err != nil {
		return nil, err
	}

	compress := true
	if cfg.compress != nil {
		compress = *cfg.compress
	}

	w, h := pageSize[0], pageSize[1]
	if ori == OrientationLandscape {
		w, h = pageSize[1], pageSize[0]
	}
	margin := 28.35 / k

	doc := &Document{
		limits:         cfg.limits,
		state:          0,
		n:              2,
		offsets:        make(map[int]int),
		compress:       compress,
		k:              k,
		defOrientation: ori,
		curOrientation: ori,
		defPageSize:    pageSize,
		curPageSize:    pageSize,
		w:              w,
		h:              h,
		wPt:            w * k,
		hPt:            h * k,
		lMargin:        margin,
		tMargin:        margin,
		rMargin:        margin,
		bMargin:        2 * margin,
		autoPageBreak:  true,
		lineWidth:      0.567 / k,
		drawColor:      "0 G",
		fillColor:      "0 g",
		zoomMode:       "default",
		layoutMode:     "default",
		metadata:       []DictEntry{{Key: "Producer", Value: String{Value: "laravel-go-pdf-merge"}}},
		pdfVersion:     "1.3",
		templates:      make(map[TemplateID]*userTemplate),
		readers:        make(map[string]*Reader),
		importedPages:  make(map[TemplateID]*importedPageRecord),
		objectMap:      make(map[string]map[int]int),
		objectsToCopy:  make(map[string][]int),
	}
	return doc, nil
}

// PageNo returns the current 1-based page number (0 before any page is added).
// PHP equivalent: FPDF::PageNo().
func (d *Document) PageNo() int {
	return d.page
}

// PageCount returns the total number of pages added so far.
func (d *Document) PageCount() int {
	return d.page
}

// PDFVersion returns the minimum PDF version that will be written to the output header.
func (d *Document) PDFVersion() string {
	return d.pdfVersion
}

// SetCompression enables or disables FlateDecode compression on written content streams.
// PHP equivalent: FPDF::SetCompression().
func (d *Document) SetCompression(compress bool) {
	d.compress = compress
}

// SetTitle sets the PDF document /Title metadata entry.
// PHP equivalent: FPDF::SetTitle().
func (d *Document) SetTitle(title string) {
	d.setMetadata("Title", title)
}

// SetAuthor sets the PDF document /Author metadata entry.
// PHP equivalent: FPDF::SetAuthor().
func (d *Document) SetAuthor(author string) {
	d.setMetadata("Author", author)
}

// SetSubject sets the PDF document /Subject metadata entry.
// PHP equivalent: FPDF::SetSubject().
func (d *Document) SetSubject(subject string) {
	d.setMetadata("Subject", subject)
}

// SetKeywords sets the PDF document /Keywords metadata entry.
// PHP equivalent: FPDF::SetKeywords().
func (d *Document) SetKeywords(keywords string) {
	d.setMetadata("Keywords", keywords)
}

// SetCreator sets the PDF document /Creator metadata entry.
// PHP equivalent: FPDF::SetCreator().
func (d *Document) SetCreator(creator string) {
	d.setMetadata("Creator", creator)
}

// SetProducer overrides the PDF document /Producer metadata entry.
func (d *Document) SetProducer(producer string) {
	d.setMetadata("Producer", producer)
}

// SetCreationDate fixes the /CreationDate timestamp written into the Info dictionary.
func (d *Document) SetCreationDate(t time.Time) {
	tc := t
	d.creationDate = &tc
}

func (d *Document) setMetadata(key, value string) {
	for i := range d.metadata {
		if d.metadata[i].Key == key {
			d.metadata[i].Value = String{Value: value}
			return
		}
	}
	d.metadata = append(d.metadata, DictEntry{Key: key, Value: String{Value: value}})
}

// SetDisplayMode sets the PDF viewer zoom ("fullpage", "fullwidth", "real", "default")
// and page layout ("single", "continuous", "two", "default").
//
// PHP equivalent: FPDF::SetDisplayMode().
func (d *Document) SetDisplayMode(zoom, layout string) error {
	switch zoom {
	case "fullpage", "fullwidth", "real", "default":
		d.zoomMode = zoom
		d.hasZoomPct = false
	default:
		pct, err := strconv.ParseFloat(zoom, 64)
		if err != nil || !isPositiveFinite(pct) {
			return fmt.Errorf("%w: invalid zoom mode %q", ErrInvalidOption, zoom)
		}
		d.zoomMode = ""
		d.zoomPercent = pct
		d.hasZoomPct = true
	}
	if layout == "" {
		layout = "default"
	}
	switch layout {
	case "single", "continuous", "two", "default":
		d.layoutMode = layout
	default:
		return fmt.Errorf("%w: invalid layout mode %q", ErrInvalidOption, layout)
	}
	return nil
}

// SetDrawColor sets the stroking color in grayscale (1 value) or RGB (3 values, 0..255).
// PHP equivalent: FPDF::SetDrawColor().
func (d *Document) SetDrawColor(r int, gb ...int) {
	if len(gb) < 2 || (r == 0 && gb[0] == 0 && gb[1] == 0) {
		d.drawColor = fmt.Sprintf("%.3f G", float64(r)/255.0)
	} else {
		d.drawColor = fmt.Sprintf("%.3f %.3f %.3f RG", float64(r)/255.0, float64(gb[0])/255.0, float64(gb[1])/255.0)
	}
	if d.page > 0 || d.currentTemplateID != "" {
		_ = d.out(d.drawColor)
	}
}

// SetFillColor sets the non-stroking fill color in grayscale (1 value) or RGB (3 values, 0..255).
// PHP equivalent: FPDF::SetFillColor().
func (d *Document) SetFillColor(r int, gb ...int) {
	if len(gb) < 2 || (r == 0 && gb[0] == 0 && gb[1] == 0) {
		d.fillColor = fmt.Sprintf("%.3f g", float64(r)/255.0)
	} else {
		d.fillColor = fmt.Sprintf("%.3f %.3f %.3f rg", float64(r)/255.0, float64(gb[0])/255.0, float64(gb[1])/255.0)
	}
	if d.page > 0 || d.currentTemplateID != "" {
		_ = d.out(d.fillColor)
	}
}

// SetLineWidth sets the line width in user units.
// PHP equivalent: FPDF::SetLineWidth().
func (d *Document) SetLineWidth(width float64) {
	d.lineWidth = width
	if d.page > 0 || d.currentTemplateID != "" {
		_ = d.out(fmt.Sprintf("%.2f w", width*d.k))
	}
}

// WriteRaw appends raw PDF content stream operators to the current page or open user template.
// Useful for vector overlays, stamps, and watermarks without a font engine.
func (d *Document) WriteRaw(operators string) error {
	return d.out(operators)
}

func (d *Document) out(s string) error {
	if d.currentTemplateID != "" {
		// Pages that share one content stream get a copy of it each: what is held for the
		// output is counted before it is written, as for an imported page.
		added := len(s) + 1
		if saturatingAdd(d.heldBytes, added) > int(d.limits.MaxOutputBytes) {
			return d.heldTooMuch()
		}
		tpl := d.templates[d.currentTemplateID]
		tpl.buffer.WriteString(s)
		tpl.buffer.WriteByte('\n')
		d.heldBytes += added
		return nil
	}
	switch d.state {
	case 2:
		d.pages[d.page-1].content.WriteString(s)
		d.pages[d.page-1].content.WriteByte('\n')
		return nil
	case 3:
		return ErrDocumentClosed
	default:
		return fmt.Errorf("%w: no page has been added yet", ErrInvalidPDF)
	}
}

// AddPage starts a new page in the document with optional orientation, size, and rotation (multiple of 90).
// Zero orientation/size values inherit the document defaults.
//
// PHP equivalent: FPDF::AddPage($orientation, $size, $rotation).
func (d *Document) AddPage(orientation Orientation, size PageSize, rotation int) error {
	if d.currentTemplateID != "" {
		return ErrInTemplate
	}
	if d.state == 3 {
		return ErrDocumentClosed
	}
	if d.page >= d.limits.MaxPageCount {
		return fmt.Errorf("%w: exceeded MaxPageCount (%d)", ErrObjectCountExceeded, d.limits.MaxPageCount)
	}
	if rotation%90 != 0 {
		return fmt.Errorf("%w: %d", ErrInvalidRotation, rotation)
	}

	ori := d.defOrientation
	if strings.TrimSpace(string(orientation)) != "" {
		var err error
		ori, err = normalizeOrientation(orientation)
		if err != nil {
			return err
		}
	}

	resolvedSize := d.defPageSize
	if !size.isZero() {
		var err error
		resolvedSize, err = size.resolve(d.k)
		if err != nil {
			return err
		}
	}

	if d.page > 0 {
		d.state = 1
	}

	d.page++
	rec := &pageRecord{rotation: rotation}
	d.pages = append(d.pages, rec)
	d.state = 2
	d.x = d.lMargin
	d.y = d.tMargin

	if ori != d.curOrientation || resolvedSize[0] != d.curPageSize[0] || resolvedSize[1] != d.curPageSize[1] {
		if ori == OrientationPortrait {
			d.w = resolvedSize[0]
			d.h = resolvedSize[1]
		} else {
			d.w = resolvedSize[1]
			d.h = resolvedSize[0]
		}
		d.wPt = d.w * d.k
		d.hPt = d.h * d.k
		d.curOrientation = ori
		d.curPageSize = resolvedSize
	}

	if ori != d.defOrientation || resolvedSize[0] != d.defPageSize[0] || resolvedSize[1] != d.defPageSize[1] {
		sz := [2]float64{d.wPt, d.hPt}
		rec.sizePt = &sz
	}
	d.curRotation = rotation

	// Standard FPDF page prologue.
	_ = d.out("2 J")
	_ = d.out(fmt.Sprintf("%.2f w", d.lineWidth*d.k))
	if d.drawColor != "0 G" {
		_ = d.out(d.drawColor)
	}
	if d.fillColor != "0 g" {
		_ = d.out(d.fillColor)
	}
	return nil
}

// SetPageFormat changes the size and orientation of the current page.
//
// PHP equivalent: setasign\Fpdi\FpdfTplTrait::setPageFormat().
func (d *Document) SetPageFormat(size PageSize, orientation Orientation) error {
	if d.currentTemplateID != "" {
		return ErrInTemplate
	}
	if d.page == 0 {
		return fmt.Errorf("%w: no current page", ErrInvalidPDF)
	}
	ori, err := normalizeOrientation(orientation)
	if err != nil {
		return err
	}
	resolved, err := size.resolve(d.k)
	if err != nil {
		return err
	}
	if ori != d.curOrientation || resolved[0] != d.curPageSize[0] || resolved[1] != d.curPageSize[1] {
		if ori == OrientationPortrait {
			d.w = resolved[0]
			d.h = resolved[1]
		} else {
			d.w = resolved[1]
			d.h = resolved[0]
		}
		d.wPt = d.w * d.k
		d.hPt = d.h * d.k
		d.curOrientation = ori
		d.curPageSize = resolved
		sz := [2]float64{d.wPt, d.hPt}
		d.pages[d.page-1].sizePt = &sz
	}
	return nil
}

// AddLink creates a new internal link identifier and returns it (1-based).
// PHP equivalent: FPDF::AddLink().
func (d *Document) AddLink() int {
	d.links = append(d.links, internalLinkTarget{})
	return len(d.links)
}

// SetLink defines the target page and vertical position of an internal link.
// If page <= 0, the current page is used.
// PHP equivalent: FPDF::SetLink().
func (d *Document) SetLink(linkID int, y float64, page int) error {
	if d.currentTemplateID != "" {
		return ErrInTemplate
	}
	if linkID < 1 || linkID > len(d.links) {
		return fmt.Errorf("%w: link %d does not exist", ErrInvalidOption, linkID)
	}
	if y == -1 {
		y = d.y
	}
	if page <= 0 {
		page = d.page
	}
	d.links[linkID-1] = internalLinkTarget{page: page, y: y}
	return nil
}

// Link adds an external URI clickable link rectangle to the current page.
// PHP equivalent: FPDF::Link($x, $y, $w, $h, $uri).
func (d *Document) Link(x, y, w, h float64, uri string) error {
	if d.currentTemplateID != "" {
		return ErrInTemplate
	}
	if d.page == 0 {
		return fmt.Errorf("%w: no page has been added yet", ErrInvalidPDF)
	}
	d.pages[d.page-1].links = append(d.pages[d.page-1].links, pageLink{
		xPt: x * d.k,
		yPt: d.hPt - y*d.k,
		wPt: w * d.k,
		hPt: h * d.k,
		uri: uri,
	})
	return nil
}

// InternalLink adds a clickable link rectangle targeting an internal link ID created by [Document.AddLink].
func (d *Document) InternalLink(x, y, w, h float64, linkID int) error {
	if d.currentTemplateID != "" {
		return ErrInTemplate
	}
	if d.page == 0 {
		return fmt.Errorf("%w: no page has been added yet", ErrInvalidPDF)
	}
	if linkID < 1 || linkID > len(d.links) {
		return fmt.Errorf("%w: link %d does not exist", ErrInvalidOption, linkID)
	}
	d.pages[d.page-1].links = append(d.pages[d.page-1].links, pageLink{
		xPt:        x * d.k,
		yPt:        d.hPt - y*d.k,
		wPt:        w * d.k,
		hPt:        h * d.k,
		internalID: linkID,
	})
	return nil
}

// BeginTemplate starts recording a reusable Form XObject template (for stamps or overlays).
// Zero width/height inherit the current page dimensions.
//
// PHP equivalent: setasign\Fpdi\FpdfTplTrait::beginTemplate().
func (d *Document) BeginTemplate(width, height float64, groupXObject bool) (TemplateID, error) {
	if d.state == 3 {
		return "", ErrDocumentClosed
	}
	if width == 0 {
		width = d.w
	}
	if height == 0 {
		height = d.h
	}
	if !isPositiveFinite(width) || !isPositiveFinite(height) {
		return "", ErrInvalidDimension
	}
	seq := d.nextTemplateSeq()
	tplKey := TemplateID(fmt.Sprintf("USER|%d", seq))
	tplName := fmt.Sprintf("TPL%d", seq)

	tpl := &userTemplate{
		id:           tplName,
		width:        width,
		height:       height,
		groupXObject: groupXObject,
		savedState: templateSavedState{
			x:         d.x,
			y:         d.y,
			w:         d.w,
			h:         d.h,
			wPt:       d.wPt,
			hPt:       d.hPt,
			lMargin:   d.lMargin,
			tMargin:   d.tMargin,
			rMargin:   d.rMargin,
			bMargin:   d.bMargin,
			lineWidth: d.lineWidth,
			drawColor: d.drawColor,
			fillColor: d.fillColor,
			autoBreak: d.autoPageBreak,
		},
	}

	tpl.buffer.WriteString("2 J\n")
	fmt.Fprintf(&tpl.buffer, "%.2f w\n", d.lineWidth*d.k)
	if d.drawColor != "0 G" {
		tpl.buffer.WriteString(d.drawColor)
		tpl.buffer.WriteByte('\n')
	}
	if d.fillColor != "0 g" {
		tpl.buffer.WriteString(d.fillColor)
		tpl.buffer.WriteByte('\n')
	}

	if groupXObject {
		d.setMinPDFVersion("1.4")
	}

	d.templates[tplKey] = tpl
	d.templateOrder = append(d.templateOrder, tplKey)
	d.currentTemplateID = tplKey
	d.autoPageBreak = false
	d.w = width
	d.h = height
	d.wPt = width * d.k
	d.hPt = height * d.k
	d.x = d.lMargin
	d.y = d.tMargin
	d.rMargin = d.w - width + d.rMargin

	return tplKey, nil
}

// EndTemplate finishes recording the active user template and restores the previous graphics/page state.
//
// PHP equivalent: setasign\Fpdi\FpdfTplTrait::endTemplate().
func (d *Document) EndTemplate() (TemplateID, bool) {
	if d.currentTemplateID == "" {
		return "", false
	}
	key := d.currentTemplateID
	st := d.templates[key].savedState
	d.x = st.x
	d.y = st.y
	d.w = st.w
	d.h = st.h
	d.wPt = st.wPt
	d.hPt = st.hPt
	d.lMargin = st.lMargin
	d.tMargin = st.tMargin
	d.rMargin = st.rMargin
	d.bMargin = st.bMargin
	d.lineWidth = st.lineWidth
	d.drawColor = st.drawColor
	d.fillColor = st.fillColor
	d.autoPageBreak = st.autoBreak
	d.currentTemplateID = ""
	return key, true
}

func (d *Document) nextTemplateSeq() int {
	seq := d.templateSeq
	d.templateSeq++
	return seq
}

func (d *Document) setMinPDFVersion(version string) {
	if comparePDFVersion(version, d.pdfVersion) > 0 {
		d.pdfVersion = version
	}
}

func comparePDFVersion(a, b string) int {
	pa := strings.Split(a, ".")
	pb := strings.Split(b, ".")
	var aMaj, aMin, bMaj, bMin int
	if len(pa) >= 2 {
		aMaj, _ = strconv.Atoi(pa[0])
		aMin, _ = strconv.Atoi(pa[1])
	}
	if len(pb) >= 2 {
		bMaj, _ = strconv.Atoi(pb[0])
		bMin, _ = strconv.Atoi(pb[1])
	}
	if aMaj != bMaj {
		if aMaj > bMaj {
			return 1
		}
		return -1
	}
	if aMin != bMin {
		if aMin > bMin {
			return 1
		}
		return -1
	}
	return 0
}

// SetSourceBytes sets the active source PDF from raw bytes and returns its page count.
//
// PHP equivalent: setasign\Fpdi\FpdiTrait::setSourceFile(StreamReader::createByString($bytes)).
func (d *Document) SetSourceBytes(data []byte) (int, error) {
	if d.state == 3 {
		return 0, ErrDocumentClosed
	}
	sum := sha256.Sum256(data)
	readerID := "bytes:" + hex.EncodeToString(sum[:16])
	if existing, ok := d.readers[readerID]; ok {
		d.currentReaderID = readerID
		if _, exists := d.objectsToCopy[readerID]; !exists {
			d.objectsToCopy[readerID] = nil
		}
		ver, err := existing.PDFVersion()
		if err != nil {
			return 0, err
		}
		d.setMinPDFVersion(ver)
		return existing.PageCount()
	}

	parser, err := ParseBytes(data, WithLimits(d.limits))
	if err != nil {
		return 0, err
	}
	return d.attachReader(readerID, parser)
}

// SetSourceReader sets the active source PDF by reading from r (bounded by [Limits.MaxInputBytes])
// and returns its page count.
func (d *Document) SetSourceReader(r io.Reader) (int, error) {
	if r == nil {
		return 0, fmt.Errorf("%w: nil reader", ErrInvalidOption)
	}
	limited := io.LimitReader(r, d.limits.MaxInputBytes+1)
	data, err := io.ReadAll(limited)
	if err != nil {
		return 0, err
	}
	if int64(len(data)) > d.limits.MaxInputBytes {
		return 0, fmt.Errorf("%w: input size exceeds limit %d", ErrInputSizeExceeded, d.limits.MaxInputBytes)
	}
	return d.SetSourceBytes(data)
}

// SetSourceFile sets the active source PDF from a file path on disk and returns its page count.
// Applications must validate and confine untrusted file paths before calling SetSourceFile.
//
// PHP equivalent: setasign\Fpdi\FpdiTrait::setSourceFile($path).
func (d *Document) SetSourceFile(path string) (int, error) {
	f, err := os.Open(path)
	if err != nil {
		if os.IsNotExist(err) {
			return 0, fmt.Errorf("%w: %s", ErrFileNotFound, path)
		}
		return 0, err
	}
	defer func() { _ = f.Close() }()
	return d.SetSourceReader(f)
}

func (d *Document) attachReader(readerID string, parser *Parser) (int, error) {
	reader, err := NewReader(parser)
	if err != nil {
		return 0, err
	}
	ver, err := reader.PDFVersion()
	if err != nil {
		return 0, err
	}
	count, err := reader.PageCount()
	if err != nil {
		return 0, err
	}
	d.readers[readerID] = reader
	d.readerOrder = append(d.readerOrder, readerID)
	d.currentReaderID = readerID
	d.objectsToCopy[readerID] = nil
	d.setMinPDFVersion(ver)
	return count, nil
}

// ImportPage imports a 1-based page from the active source PDF as a reusable Form XObject template.
// Defaults match FPDI: box=[CropBox], groupXObject=true, importExternalLinks=false.
//
// PHP equivalent: setasign\Fpdi\FpdiTrait::importPage().
func (d *Document) ImportPage(pageNumber int, opts ...ImportOption) (TemplateID, error) {
	if d.state == 3 {
		return "", ErrDocumentClosed
	}
	if d.currentReaderID == "" {
		return "", ErrNoSourceFile
	}

	cfg := importConfig{
		box:                 CropBox,
		groupXObject:        true,
		importExternalLinks: false,
	}
	for _, opt := range opts {
		if opt != nil {
			opt(&cfg)
		}
	}

	box, err := normalizePageBox(cfg.box)
	if err != nil {
		return "", err
	}

	groupFlag := "0"
	if cfg.groupXObject {
		groupFlag = "1"
	}
	linkFlag := "0"
	if cfg.importExternalLinks {
		linkFlag = "1"
	}
	pageID := TemplateID(fmt.Sprintf("%s|%d|%s|%s|%s", d.currentReaderID, pageNumber, groupFlag, linkFlag, box))
	if _, exists := d.importedPages[pageID]; exists {
		return pageID, nil
	}

	reader := d.readers[d.currentReaderID]
	page, err := reader.Page(pageNumber)
	if err != nil {
		return "", err
	}

	bbox, hasBox, err := page.Boundary(box, true)
	if err != nil {
		return "", err
	}
	if !hasBox {
		return "", fmt.Errorf("%w: %s", ErrMissingBoundary, box)
	}

	dict := NewDictionary()
	dict.Set("Type", Name{Value: "XObject"})
	dict.Set("Subtype", Name{Value: "Form"})
	dict.Set("FormType", Integer{Value: 1})
	dict.Set("BBox", bbox.ToPDFArray())

	if cfg.groupXObject {
		d.setMinPDFVersion("1.4")
		groupDict := NewDictionary()
		groupDict.Set("Type", Name{Value: "Group"})
		groupDict.Set("S", Name{Value: "Transparency"})
		dict.Set("Group", groupDict)
	}

	if resources, hasRes, rerr := page.Attribute("Resources", true); rerr != nil {
		return "", rerr
	} else if hasRes {
		dict.Set("Resources", resources)
	}

	widthPt, heightPt, _, err := page.WidthAndHeight(box, true)
	if err != nil {
		return "", err
	}

	a, b, c, dm := 1.0, 0.0, 0.0, 1.0
	e, f := -bbox.LLX, -bbox.LLY

	rotation, err := page.Rotation()
	if err != nil {
		return "", err
	}
	if rotation != 0 {
		negRot := -rotation
		angle := float64(negRot) * math.Pi / 180.0
		a = math.Cos(angle)
		b = math.Sin(angle)
		c = -b
		dm = a
		switch negRot {
		case -90:
			e = -bbox.LLY
			f = bbox.URX
		case -180:
			e = bbox.URX
			f = bbox.URY
		case -270:
			e = bbox.URY
			f = -bbox.LLX
		}
	}

	if a != 1 || b != 0 || c != 0 || dm != 1 || e != 0 || f != 0 {
		dict.Set("Matrix", &Array{
			Items: []Value{
				Real{Value: a},
				Real{Value: b},
				Real{Value: c},
				Real{Value: dm},
				Real{Value: e},
				Real{Value: f},
			},
		})
	}

	formStream, err := d.buildImportedPageStream(page, reader.Parser(), dict)
	if err != nil {
		return "", err
	}
	// Pages that share one content stream get a copy of it each, so what the streams hold is
	// counted against the limit on the size of the output before any page is written.
	d.heldBytes = saturatingAdd(d.heldBytes, len(formStream.raw))
	if d.heldBytes > int(d.limits.MaxOutputBytes) {
		return "", d.heldTooMuch()
	}

	var extLinks []ExternalLink
	if cfg.importExternalLinks {
		extLinks, err = page.ExternalLinks(box)
		if err != nil {
			return "", err
		}
	}

	rec := &importedPageRecord{
		id:            fmt.Sprintf("TPL%d", d.nextTemplateSeq()),
		readerID:      d.currentReaderID,
		width:         widthPt / d.k,
		height:        heightPt / d.k,
		stream:        formStream,
		externalLinks: extLinks,
	}
	d.importedPages[pageID] = rec
	d.importedOrder = append(d.importedOrder, pageID)
	return pageID, nil
}

// buildImportedPageStream makes the Form XObject stream of an imported page (FpdiTrait::importPage).
//
// A page with one content stream passes it through as it is, with its filters. A page with
// several has their content decoded and joined, compressed again when asked for. A page whose
// content cannot be read gets an empty stream, as in PHP; the limits of this port end the import.
func (d *Document) buildImportedPageStream(page *Page, parser *Parser, dict *Dictionary) (*Stream, error) {
	empty := func() (*Stream, error) {
		dict.Set("Length", Integer{Value: 0})
		return NewStream(dict, nil), nil
	}

	// PHP catches every FPDI exception from here on and imports the page with empty content.
	// Without /Contents the page has no content, which PHP handles like any other.
	contentsValue := Value(Null{})
	object, err := page.dictionaryObject()
	if err == nil {
		if pageDict, err := dictionaryOf(object); err == nil {
			if value, has := pageDict.Lookup("Contents"); has {
				contentsValue = value
			}
		}
	}
	contents, err := parser.resolveNode(contentsValue)
	if err != nil {
		if isLimitError(err) {
			return nil, err
		}
		return empty()
	}

	// A single stream is passed through with its filters (FpdiTrait::importPage).
	singleStream, isStream := contents.(*Stream)
	if items, isArr := contents.(*Array); isArr && len(items.Items) == 1 && !isStream {
		resolved, err := parser.resolveNode(items.Items[0])
		if err != nil {
			if isLimitError(err) {
				return nil, err
			}
			return empty()
		}
		// PHP asks the item for a dictionary it does not have.
		singleStream, isStream = resolved.(*Stream)
		if !isStream {
			return empty()
		}
	}
	if isStream {
		if filter, has := singleStream.Dict.Lookup("Filter"); has {
			if _, isNull := filter.(Null); !isNull {
				dict.Set("Filter", filter)
			}
		}
		if decodeParms, has := singleStream.Dict.Lookup("DecodeParms"); has {
			if _, isNull := decodeParms.(Null); !isNull {
				dict.Set("DecodeParms", decodeParms)
			}
		}
		// PHP writes the resolved /Length into the copy. The stream itself is kept as it was
		// read: one without `endstream` fails when it is written, as it does in PHP.
		length := Value(Null{})
		if value, has := singleStream.Dict.Lookup("Length"); has {
			resolved, err := parser.Resolve(value)
			if err != nil {
				if isLimitError(err) {
					return nil, err
				}
				return empty()
			}
			length = resolved
		}
		dict.Set("Length", length)
		if singleStream.unextractable {
			return &Stream{Dict: dict, unextractable: true, parser: parser}, nil
		}
		return NewStream(dict, singleStream.raw), nil
	}

	// Several streams: decode and join them, compressed again when asked for.
	unfiltered, err := page.ContentStream()
	if err != nil {
		if isLimitError(err) {
			return nil, err
		}
		return empty()
	}
	finalBytes := unfiltered
	if d.compress {
		compressed, err := zlibCompress(unfiltered)
		if err != nil {
			return nil, err
		}
		finalBytes = compressed
	}
	// PHP writes /Length first and /Filter after it.
	dict.Set("Length", Integer{Value: int64(len(finalBytes))})
	if d.compress {
		dict.Set("Filter", Name{Value: "FlateDecode"})
	}
	return NewStream(dict, finalBytes), nil
}

// GetTemplateSize returns the size and orientation of a user template or imported page in user units.
// Pass a positive width or height (or both) to scale; passing 0 for one dimension preserves aspect ratio.
// Passing negative values returns [ErrInvalidDimension].
//
// PHP equivalent: setasign\Fpdi\Fpdi::getTemplateSize().
func (d *Document) GetTemplateSize(tpl TemplateID, width, height float64) (TemplateSize, error) {
	if !isFinite(width) || !isFinite(height) || width < 0 || height < 0 {
		return TemplateSize{}, ErrInvalidDimension
	}
	var origW, origH float64
	if rec, ok := d.templates[tpl]; ok {
		origW, origH = rec.width, rec.height
	} else if rec, ok := d.importedPages[tpl]; ok {
		origW, origH = rec.width, rec.height
	} else {
		return TemplateSize{}, fmt.Errorf("%w: %s", ErrTemplateNotFound, tpl)
	}

	if origW <= 0 || origH <= 0 {
		return TemplateSize{}, ErrInvalidDimension
	}

	w, h := width, height
	switch {
	case w == 0 && h == 0:
		w = origW
		h = origH
	case w == 0:
		w = h * origW / origH
	case h == 0:
		h = w * origH / origW
	}

	if !isPositiveFinite(w) || !isPositiveFinite(h) {
		return TemplateSize{}, ErrInvalidDimension
	}

	ori := OrientationPortrait
	if w > h {
		ori = OrientationLandscape
	}
	return TemplateSize{
		Width:       w,
		Height:      h,
		Orientation: ori,
	}, nil
}

// GetTemplateSizeWith computes the template size using functional [UseOption] parameters
// ([WithWidth] and [WithHeight]). Unlike [Document.GetTemplateSize], explicitly passing
// `WithWidth(0)` or `WithHeight(0)` returns [ErrInvalidDimension], matching PHP FPDI.
func (d *Document) GetTemplateSizeWith(tpl TemplateID, opts ...UseOption) (TemplateSize, error) {
	var cfg useConfig
	for _, opt := range opts {
		if opt != nil {
			opt(&cfg)
		}
	}
	var w, h float64
	if cfg.width != nil {
		if !isPositiveFinite(*cfg.width) {
			return TemplateSize{}, ErrInvalidDimension
		}
		w = *cfg.width
	}
	if cfg.height != nil {
		if !isPositiveFinite(*cfg.height) {
			return TemplateSize{}, ErrInvalidDimension
		}
		h = *cfg.height
	}
	return d.GetTemplateSize(tpl, w, h)
}

// UseTemplate places a user template or imported page onto the current page (or active user template)
// and returns the placed [TemplateSize].
//
// PHP equivalent: setasign\Fpdi\Fpdi::useTemplate() and useImportedPage().
func (d *Document) UseTemplate(tpl TemplateID, opts ...UseOption) (TemplateSize, error) {
	if d.state == 3 {
		return TemplateSize{}, ErrDocumentClosed
	}

	var cfg useConfig
	for _, opt := range opts {
		if opt != nil {
			opt(&cfg)
		}
	}
	if !isFinite(cfg.x) || !isFinite(cfg.y) {
		return TemplateSize{}, ErrInvalidDimension
	}

	var targetW, targetH float64
	if cfg.width != nil {
		if !isPositiveFinite(*cfg.width) {
			return TemplateSize{}, ErrInvalidDimension
		}
		targetW = *cfg.width
	}
	if cfg.height != nil {
		if !isPositiveFinite(*cfg.height) {
			return TemplateSize{}, ErrInvalidDimension
		}
		targetH = *cfg.height
	}

	origSize, err := d.GetTemplateSize(tpl, 0, 0)
	if err != nil {
		return TemplateSize{}, err
	}
	newSize, err := d.GetTemplateSize(tpl, targetW, targetH)
	if err != nil {
		return TemplateSize{}, err
	}

	if cfg.adjustPageSize {
		if err := d.SetPageFormat(CustomPageSize(newSize.Width, newSize.Height), newSize.Orientation); err != nil {
			return TemplateSize{}, err
		}
	}

	scaleX := newSize.Width / origSize.Width
	scaleY := newSize.Height / origSize.Height
	xPt := cfg.x * d.k
	yPt := cfg.y * d.k
	newHeightPt := newSize.Height * d.k

	var xobjID string
	var extLinks []ExternalLink
	if imp, ok := d.importedPages[tpl]; ok {
		xobjID = imp.id
		extLinks = imp.externalLinks
	} else if ut, ok := d.templates[tpl]; ok {
		xobjID = ut.id
	} else {
		return TemplateSize{}, fmt.Errorf("%w: %s", ErrTemplateNotFound, tpl)
	}

	op := fmt.Sprintf(
		"q 0 J 1 w 0 j 0 G 0 g %.4f 0 0 %.4f %.4f %.4f cm /%s Do Q",
		scaleX,
		scaleY,
		xPt,
		d.hPt-yPt-newHeightPt,
		xobjID,
	)
	if err := d.out(op); err != nil {
		return TemplateSize{}, err
	}

	if len(extLinks) > 0 && d.currentTemplateID == "" && d.page > 0 {
		for i := range extLinks {
			el := extLinks[i]
			elCopy := el
			lx := cfg.x + el.Rect.LLX/d.k*scaleX
			ly := cfg.y + newSize.Height - (el.Rect.LLY+el.Rect.Height())/d.k*scaleY
			lw := el.Rect.Width() / d.k * scaleX
			lh := el.Rect.Height() / d.k * scaleY

			pl := pageLink{
				xPt:          lx * d.k,
				yPt:          d.hPt - ly*d.k,
				wPt:          lw * d.k,
				hPt:          lh * d.k,
				uri:          el.URI,
				importedLink: &elCopy,
			}
			if len(el.QuadPoints) > 0 {
				qps := make([]float64, 0, len(el.QuadPoints))
				for j := 0; j+1 < len(el.QuadPoints); j += 2 {
					qps = append(qps,
						xPt+el.QuadPoints[j]*scaleX,
						d.hPt-yPt-newHeightPt+el.QuadPoints[j+1]*scaleY,
					)
				}
				pl.quadPoints = qps
			}
			d.pages[d.page-1].links = append(d.pages[d.page-1].links, pl)
		}
	}

	return newSize, nil
}

// Close finalizes the PDF structure in memory. Calling Close more than once is a no-op.
//
// PHP equivalent: FPDF::Close().
func (d *Document) Close() error {
	if d.state == 3 {
		return d.writeErr
	}
	if d.currentTemplateID != "" {
		return ErrInTemplate
	}
	if d.page == 0 {
		if err := d.AddPage(OrientationAuto, PageSize{}, 0); err != nil {
			return err
		}
	}
	d.state = 1
	return d.endDoc()
}

// heldTooMuch is the error of a document that holds more for its output than Limits.MaxOutputBytes.
func (d *Document) heldTooMuch() error {
	return fmt.Errorf("%w: streams held for the output exceed %d bytes", ErrOutputSizeExceeded, d.limits.MaxOutputBytes)
}

// CleanUp releases parsed source PDF readers held by the document.
//
// PHP equivalent: setasign\Fpdi\FpdiTrait::cleanUp().
func (d *Document) CleanUp() {
	d.readers = make(map[string]*Reader)
	d.readerOrder = nil
	d.currentReaderID = ""
	d.objectMap = make(map[string]map[int]int)
	d.objectsToCopy = make(map[string][]int)
	d.heldBytes = 0
}

// Output finalizes the document and returns the complete PDF byte slice.
//
// PHP equivalent: FPDF::Output('S').
func (d *Document) Output() ([]byte, error) {
	if err := d.Close(); err != nil {
		return nil, err
	}
	out := make([]byte, d.buf.Len())
	copy(out, d.buf.Bytes())
	return out, nil
}

// WriteTo finalizes the document and writes the PDF bytes to w.
func (d *Document) WriteTo(w io.Writer) (int64, error) {
	if w == nil {
		return 0, fmt.Errorf("%w: nil writer", ErrInvalidOption)
	}
	data, err := d.Output()
	if err != nil {
		return 0, err
	}
	n, err := w.Write(data)
	return int64(n), err
}

// SaveFile finalizes the document and writes it to path on disk.
//
// PHP equivalent: FPDF::Output('F', $path).
func (d *Document) SaveFile(path string) error {
	data, err := d.Output()
	if err != nil {
		return err
	}
	return os.WriteFile(path, data, 0o644)
}

func (d *Document) endDoc() error {
	d.buf.Reset()
	d.offsets = make(map[int]int)
	d.n = 2
	d.writeErr = nil

	d.putLine("%PDF-" + d.pdfVersion)
	if err := d.putPages(); err != nil {
		d.writeErr = err
		return err
	}
	if err := d.putResources(); err != nil {
		d.writeErr = err
		return err
	}

	// Info dictionary
	infoObjNum := d.newObj(0)
	d.putLine("<<")
	d.putInfo()
	d.putLine(">>")
	d.putLine("endobj")

	// Catalog dictionary
	catalogObjNum := d.newObj(0)
	d.putLine("<<")
	d.putCatalog()
	d.putLine(">>")
	d.putLine("endobj")

	// Cross-reference table
	xrefOffset := d.buf.Len()
	d.putLine("xref")
	d.putLine(fmt.Sprintf("0 %d", d.n+1))
	d.putLine("0000000000 65535 f ")
	for i := 1; i <= d.n; i++ {
		d.putLine(fmt.Sprintf("%010d 00000 n ", d.offsets[i]))
	}

	// Trailer
	d.putLine("trailer")
	d.putLine("<<")
	d.putLine(fmt.Sprintf("/Size %d", d.n+1))
	d.putLine(fmt.Sprintf("/Root %d 0 R", catalogObjNum))
	d.putLine(fmt.Sprintf("/Info %d 0 R", infoObjNum))
	d.putLine(">>")
	d.putLine("startxref")
	d.putLine(strconv.Itoa(xrefOffset))
	d.putLine("%%EOF")

	d.state = 3
	if d.writeErr != nil {
		return d.writeErr
	}
	d.CleanUp()
	return nil
}

func (d *Document) checkOutputLimit(add int) {
	if d.writeErr != nil {
		return
	}
	if int64(d.buf.Len())+int64(add) > d.limits.MaxOutputBytes {
		d.writeErr = fmt.Errorf("%w: output exceeded %d bytes", ErrOutputSizeExceeded, d.limits.MaxOutputBytes)
	}
}

func (d *Document) putRaw(s string) {
	d.checkOutputLimit(len(s))
	if d.writeErr != nil {
		return
	}
	d.buf.WriteString(s)
}

func (d *Document) putBytes(b []byte) {
	d.checkOutputLimit(len(b))
	if d.writeErr != nil {
		return
	}
	d.buf.Write(b)
}

func (d *Document) putByte(b byte) {
	d.checkOutputLimit(1)
	if d.writeErr != nil {
		return
	}
	d.buf.WriteByte(b)
}

func (d *Document) putLine(s string) {
	d.checkOutputLimit(len(s) + 1)
	if d.writeErr != nil {
		return
	}
	d.buf.WriteString(s)
	d.buf.WriteByte('\n')
}

func (d *Document) newObj(explicit int) int {
	n := explicit
	if n == 0 {
		if d.n >= maxInt {
			d.writeErr = fmt.Errorf("%w: PDF object number overflow", ErrOutputSizeExceeded)
			return maxInt
		}
		d.n++
		n = d.n
	}
	if _, seen := d.offsets[n]; !seen && len(d.offsets) >= d.limits.MaxObjectCount {
		d.writeErr = fmt.Errorf("%w: output PDF object count exceeds maximum (%d)", ErrObjectCountExceeded, d.limits.MaxObjectCount)
	}
	d.offsets[n] = d.buf.Len()
	d.putLine(fmt.Sprintf("%d 0 obj", n))
	return n
}

func (d *Document) putStream(data []byte) {
	d.putLine("stream")
	d.putBytes(data)
	d.putLine("")
	d.putLine("endstream")
}

func (d *Document) putStreamObject(data []byte) error {
	payload := data
	entries := ""
	if d.compress {
		compressed, err := zlibCompress(data)
		if err != nil {
			return err
		}
		payload = compressed
		entries = "/Filter /FlateDecode "
	}
	entries += fmt.Sprintf("/Length %d", len(payload))
	d.newObj(0)
	d.putLine("<<" + entries + ">>")
	d.putStream(payload)
	d.putLine("endobj")
	return d.writeErr
}

func (d *Document) putPages() error {
	// Pre-assign page and link annotation object numbers (matching FPDF::_putpages).
	n := d.n
	for _, pg := range d.pages {
		n++
		pg.objNum = n
		n++ // content stream object
		for i := range pg.links {
			n++
			pg.links[i].objNum = n
		}
	}

	for _, pg := range d.pages {
		d.newObj(0)
		d.putLine("<</Type /Page")
		d.putLine("/Parent 1 0 R")
		if pg.sizePt != nil {
			d.putLine(fmt.Sprintf("/MediaBox [0 0 %.2f %.2f]", pg.sizePt[0], pg.sizePt[1]))
		}
		if pg.rotation != 0 {
			d.putLine(fmt.Sprintf("/Rotate %d", pg.rotation))
		}
		d.putLine("/Resources 2 0 R")
		if len(pg.links) > 0 {
			var annots strings.Builder
			annots.WriteString("/Annots [")
			for _, pl := range pg.links {
				fmt.Fprintf(&annots, "%d 0 R ", pl.objNum)
			}
			annots.WriteByte(']')
			d.putLine(annots.String())
		}
		d.putLine(fmt.Sprintf("/Contents %d 0 R>>", d.n+1))
		d.putLine("endobj")

		if err := d.putStreamObject([]byte(pg.content.String())); err != nil {
			return err
		}
		if err := d.putLinks(pg.links); err != nil {
			return err
		}
	}

	// Pages root (object 1)
	d.newObj(1)
	d.putLine("<</Type /Pages")
	var kids strings.Builder
	kids.WriteString("/Kids [")
	for _, pg := range d.pages {
		fmt.Fprintf(&kids, "%d 0 R ", pg.objNum)
	}
	kids.WriteByte(']')
	d.putLine(kids.String())
	d.putLine(fmt.Sprintf("/Count %d", len(d.pages)))
	w, h := d.defPageSize[0], d.defPageSize[1]
	if d.defOrientation == OrientationLandscape {
		w, h = d.defPageSize[1], d.defPageSize[0]
	}
	d.putLine(fmt.Sprintf("/MediaBox [0 0 %.2f %.2f]", w*d.k, h*d.k))
	d.putLine(">>")
	d.putLine("endobj")
	return d.writeErr
}

func (d *Document) putLinks(links []pageLink) error {
	for _, pl := range links {
		d.newObj(0)
		rect := fmt.Sprintf("%.2f %.2f %.2f %.2f", pl.xPt, pl.yPt, pl.xPt+pl.wPt, pl.yPt-pl.hPt)
		d.putRaw("<</Type /Annot /Subtype /Link /Rect [" + rect + "]")
		if pl.internalID == 0 {
			if pl.importedLink != nil {
				d.putLine("/A <</S /URI /URI (" + fpdfEscape(pl.uri) + ")>>")
				if pl.importedLink.Extra != nil {
					for _, e := range pl.importedLink.Extra.Entries {
						d.putRaw("/" + e.Key + " ")
						if err := d.writePDFValue(e.Value, 0); err != nil {
							return err
						}
					}
				}
				if len(pl.quadPoints) > 0 {
					var qp strings.Builder
					qp.WriteString("/QuadPoints[")
					for _, v := range pl.quadPoints {
						fmt.Fprintf(&qp, "%.2f ", v)
					}
					qp.WriteByte(']')
					d.putLine(qp.String())
				}
			} else {
				d.putLine("/A <</S /URI /URI " + fpdfTextString(pl.uri) + ">>")
				d.putRaw("/Border [0 0 0]")
			}
			d.putLine(">>")
		} else {
			d.putRaw("/Border [0 0 0] ")
			target := d.links[pl.internalID-1]
			targetPage := target.page
			if targetPage < 1 || targetPage > len(d.pages) {
				targetPage = 1
			}
			pg := d.pages[targetPage-1]
			var hPt float64
			if pg.sizePt != nil {
				hPt = pg.sizePt[1]
			} else if d.defOrientation == OrientationPortrait {
				hPt = d.defPageSize[1] * d.k
			} else {
				hPt = d.defPageSize[0] * d.k
			}
			d.putLine(fmt.Sprintf("/Dest [%d 0 R /XYZ 0 %.2f null]>>", pg.objNum, hPt-target.y*d.k))
		}
		d.putLine("endobj")
		if d.writeErr != nil {
			return d.writeErr
		}
	}
	return nil
}

func (d *Document) putResources() error {
	// User templates (FpdfTpl)
	for _, key := range d.templateOrder {
		tpl := d.templates[key]
		objNum := d.newObj(0)
		tpl.objectNumber = objNum
		d.putLine("<</Type /XObject /Subtype /Form /FormType 1")
		d.putLine(fmt.Sprintf("/BBox[0 0 %.2f %.2f]", tpl.width*d.k, tpl.height*d.k))
		d.putLine("/Resources 2 0 R")
		raw := []byte(tpl.buffer.String())
		payload := raw
		if d.compress {
			compressed, err := zlibCompress(raw)
			if err != nil {
				return err
			}
			payload = compressed
			d.putLine("/Filter/FlateDecode")
		}
		d.putLine(fmt.Sprintf("/Length %d", len(payload)))
		if tpl.groupXObject {
			d.putLine("/Group <</Type/Group/S/Transparency>>")
		}
		d.putLine(">>")
		d.putStream(payload)
		d.putLine("endobj")
		if d.writeErr != nil {
			return d.writeErr
		}
	}

	// Imported page Form XObjects
	for _, key := range d.importedOrder {
		imp := d.importedPages[key]
		objNum := d.newObj(0)
		imp.objectNumber = objNum
		d.currentReaderID = imp.readerID
		if err := d.writePDFValue(imp.stream, 0); err != nil {
			return err
		}
		d.putLine("endobj")
		if d.writeErr != nil {
			return d.writeErr
		}
	}

	// Referenced indirect objects copied from each source PDF
	for _, readerID := range d.readerOrder {
		reader := d.readers[readerID]
		if reader == nil {
			continue
		}
		parser := reader.Parser()
		d.currentReaderID = readerID
		for len(d.objectsToCopy[readerID]) > 0 {
			// PHP takes the last object whose turn it got (array_pop).
			stack := d.objectsToCopy[readerID]
			objNum := stack[len(stack)-1]
			d.objectsToCopy[readerID] = stack[:len(stack)-1]
			destNum, copied := d.objectMap[readerID][objNum]
			if !copied {
				continue
			}

			obj, err := parser.IndirectObject(objNum)
			if err != nil {
				// An object PHP does not find is written as null.
				if errors.Is(err, ErrObjectNotFound) || errors.Is(err, ErrInvalidXref) {
					obj = &IndirectObject{ObjectNumber: objNum, Value: Null{}}
				} else {
					return err
				}
			}
			d.newObj(destNum)
			if err := d.writePDFValue(obj.Value, 0); err != nil {
				return err
			}
			switch obj.Value.(type) {
			case *Array, *Dictionary, Token, *Stream:
				// already ends with a newline
			default:
				d.putRaw("\n")
			}
			d.putLine("endobj")
			if d.writeErr != nil {
				return d.writeErr
			}
		}
	}
	d.currentReaderID = ""

	// Resource dictionary (object 2)
	d.newObj(2)
	d.putLine("<<")
	d.putLine("/ProcSet [/PDF /Text /ImageB /ImageC /ImageI]")
	d.putLine("/Font <<")
	d.putLine(">>")
	d.putLine("/XObject <<")
	for _, key := range d.importedOrder {
		imp := d.importedPages[key]
		d.putLine(fmt.Sprintf("/%s %d 0 R", imp.id, imp.objectNumber))
	}
	for _, key := range d.templateOrder {
		tpl := d.templates[key]
		d.putLine(fmt.Sprintf("/%s %d 0 R", tpl.id, tpl.objectNumber))
	}
	d.putLine(">>")
	d.putLine(">>")
	d.putLine("endobj")
	return d.writeErr
}

func (d *Document) writePDFValue(v Value, depth int) error {
	if d.writeErr != nil {
		return d.writeErr
	}
	// A value that was read holds at most MaxNestedObjectDepth heads around containers nested
	// MaxNestedObjectDepth deep, under a few of the writer's own.
	if depth > 2*d.limits.MaxNestedObjectDepth+4 {
		return fmt.Errorf("%w: write nesting exceeded %d", ErrNestingDepthExceeded, 2*d.limits.MaxNestedObjectDepth+4)
	}
	switch val := v.(type) {
	case Integer:
		d.putBytes(strconv.AppendInt(d.numBuf[:0], val.Value, 10))
		d.putByte(' ')
	case Real:
		d.putBytes(appendPDFReal(d.numBuf[:0], val.Value))
		d.putByte(' ')
	case Name:
		d.putByte('/')
		d.putRaw(val.Value)
		d.putByte(' ')
	case String:
		d.putByte('(')
		d.putRaw(val.Value)
		d.putByte(')')
	case HexString:
		d.putByte('<')
		d.putRaw(val.Value)
		d.putByte('>')
	case Boolean:
		if val.Value {
			d.putRaw("true ")
		} else {
			d.putRaw("false ")
		}
	case Null:
		d.putRaw("null ")
	case Token:
		d.putLine(val.Value)
	case *Array:
		d.putRaw("[")
		for _, item := range val.Items {
			if err := d.writePDFValue(item, depth+1); err != nil {
				return err
			}
		}
		d.putLine("]")
	case *Dictionary:
		d.putRaw("<<")
		for _, entry := range val.Entries {
			d.putByte('/')
			d.putRaw(entry.Key)
			d.putByte(' ')
			if err := d.writePDFValue(entry.Value, depth+1); err != nil {
				return err
			}
		}
		d.putLine(">>")
	case *Stream:
		raw, err := val.RawBytes()
		if err != nil {
			return err
		}
		// The dictionary is written as it is, its /Length included: PHP writes the length it
		// resolved into the copy of a page's stream, and nothing into that of any other.
		if err := d.writePDFValue(val.Dict, depth+1); err != nil {
			return err
		}
		d.putStream(raw)
	case IndirectRef:
		if d.objectMap[d.currentReaderID] == nil {
			d.objectMap[d.currentReaderID] = make(map[int]int)
		}
		mapped, exists := d.objectMap[d.currentReaderID][val.ObjectNumber]
		if !exists {
			d.copiedCount++
			if d.copiedCount > d.limits.MaxObjectCount {
				return fmt.Errorf("%w: copied object count exceeded %d", ErrObjectCountExceeded, d.limits.MaxObjectCount)
			}
			d.n++
			mapped = d.n
			d.objectMap[d.currentReaderID][val.ObjectNumber] = mapped
			d.objectsToCopy[d.currentReaderID] = append(d.objectsToCopy[d.currentReaderID], val.ObjectNumber)
		}
		d.putBytes(strconv.AppendInt(d.numBuf[:0], int64(mapped), 10))
		d.putRaw(" 0 R ")
	case *IndirectObject:
		// An `N G obj` head around a value is no value of its own.
		return d.writePDFValue(val.Value, depth+1)
	}
	return d.writeErr
}

func (d *Document) putInfo() {
	for _, entry := range d.metadata {
		s, _ := entry.Value.(String)
		d.putLine("/" + entry.Key + " " + fpdfTextString(s.Value))
	}
	// FPDF adds the date after the other entries (FPDF::_putinfo()).
	t := time.Now()
	if d.creationDate != nil {
		t = *d.creationDate
	}
	d.putLine("/CreationDate (" + formatPDFDate(t) + ")")
}

// formatPDFDate is the date as FPDF writes it: PHP's date('YmdHisO'), which ends in the offset
// from UTC, with a `D:` in front. The time is UTC, so the offset is +00'00'.
func formatPDFDate(t time.Time) string {
	return "D:" + t.UTC().Format("20060102150405") + "+00'00'"
}

func (d *Document) putCatalog() {
	firstPageObj := 3
	if len(d.pages) > 0 {
		firstPageObj = d.pages[0].objNum
	}
	d.putLine("/Type /Catalog")
	d.putLine("/Pages 1 0 R")
	if d.hasZoomPct {
		d.putLine(fmt.Sprintf("/OpenAction [%d 0 R /XYZ null null %.2f]", firstPageObj, d.zoomPercent/100.0))
	} else {
		switch d.zoomMode {
		case "fullpage":
			d.putLine(fmt.Sprintf("/OpenAction [%d 0 R /Fit]", firstPageObj))
		case "fullwidth":
			d.putLine(fmt.Sprintf("/OpenAction [%d 0 R /FitH null]", firstPageObj))
		case "real":
			d.putLine(fmt.Sprintf("/OpenAction [%d 0 R /XYZ null null 1]", firstPageObj))
		}
	}
	switch d.layoutMode {
	case "single":
		d.putLine("/PageLayout /SinglePage")
	case "continuous":
		d.putLine("/PageLayout /OneColumn")
	case "two":
		d.putLine("/PageLayout /TwoColumnLeft")
	}
}

func fpdfEscape(s string) string {
	// A byte that needs no backslash is written with the run it is in, not on its own.
	var b strings.Builder
	b.Grow(len(s))
	for {
		i := strings.IndexAny(s, "\\()\r")
		if i < 0 {
			b.WriteString(s)
			return b.String()
		}
		b.WriteString(s[:i])
		b.WriteByte('\\')
		if s[i] == '\r' {
			b.WriteByte('r')
		} else {
			b.WriteByte(s[i])
		}
		s = s[i+1:]
	}
}

func fpdfTextString(s string) string {
	isASCII := true
	for i := range s {
		if s[i] > 127 {
			isASCII = false
			break
		}
	}
	if isASCII {
		return "(" + fpdfEscape(s) + ")"
	}
	// UTF-16BE with BOM, matching FPDF::_UTF8toUTF16().
	encoded := utf16.Encode([]rune(s))
	buf := make([]byte, 2+len(encoded)*2)
	buf[0] = 0xFE
	buf[1] = 0xFF
	for i, u := range encoded {
		buf[2+i*2] = byte(u >> 8)
		buf[2+i*2+1] = byte(u)
	}
	return "(" + fpdfEscape(string(buf)) + ")"
}

// zlibWriters lends zlib writers out: a new one allocates its compression tables afresh, which costs
// more than compressing the content of one page.
var zlibWriters = sync.Pool{New: func() any {
	writer, _ := zlib.NewWriterLevel(io.Discard, zlib.DefaultCompression)
	return writer
}}

func zlibCompress(data []byte) ([]byte, error) {
	var buf bytes.Buffer
	writer, _ := zlibWriters.Get().(*zlib.Writer)
	if writer == nil {
		writer = zlib.NewWriter(io.Discard)
	}
	writer.Reset(&buf)
	_, err := writer.Write(data)
	if err == nil {
		err = writer.Close()
	}
	if err == nil {
		zlibWriters.Put(writer)
	} else {
		// A writer that failed is not lent out again.
		_ = writer.Close()
	}
	if err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}
