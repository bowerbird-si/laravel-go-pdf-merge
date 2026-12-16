package pdfmerge

import (
	"bytes"
	"errors"
	"fmt"
	"math"
	"strings"
)

// PageBox names one of the five standard PDF page boundary boxes (ISO 32000-1 §14.11.2).
//
// PHP equivalent: setasign\Fpdi\PdfReader\PageBoundaries.
type PageBox string

const (
	// MediaBox defines the physical medium on which the page is to be printed.
	MediaBox PageBox = "MediaBox"
	// CropBox defines the region to which page contents are clipped when displayed or printed.
	CropBox PageBox = "CropBox"
	// BleedBox defines the clipping region in a production environment.
	BleedBox PageBox = "BleedBox"
	// TrimBox defines the intended dimensions of the finished page after trimming.
	TrimBox PageBox = "TrimBox"
	// ArtBox defines the extent of the page's meaningful content.
	ArtBox PageBox = "ArtBox"
)

// AllPageBoxes returns all five standard PDF page boundary names.
// PHP equivalent: setasign\Fpdi\PdfReader\PageBoundaries::$all.
func AllPageBoxes() []PageBox {
	return []PageBox{MediaBox, CropBox, BleedBox, TrimBox, ArtBox}
}

// IsValidPageBox reports whether name is one of the five standard page boundary boxes.
// PHP equivalent: setasign\Fpdi\PdfReader\PageBoundaries::isValidName().
func IsValidPageBox(name PageBox) bool {
	switch name {
	case MediaBox, CropBox, BleedBox, TrimBox, ArtBox:
		return true
	default:
		return false
	}
}

func normalizePageBox(box PageBox) (PageBox, error) {
	b := PageBox(strings.TrimLeft(string(box), "/"))
	if !IsValidPageBox(b) {
		return "", fmt.Errorf("%w: %q", ErrInvalidBoxName, box)
	}
	return b, nil
}

// Rectangle represents a normalized PDF rectangle [llx, lly, urx, ury] in points.
//
// PHP equivalent: setasign\Fpdi\PdfReader\DataStructure\Rectangle.
type Rectangle struct {
	LLX float64
	LLY float64
	URX float64
	URY float64
}

// NewRectangle constructs a normalized [Rectangle] from two opposite corner points.
func NewRectangle(ax, ay, bx, by float64) Rectangle {
	return Rectangle{
		LLX: math.Min(ax, bx),
		LLY: math.Min(ay, by),
		URX: math.Max(ax, bx),
		URY: math.Max(ay, by),
	}
}

// RectangleFromValue resolves and converts a 4-element PDF numeric array into a [Rectangle].
// PHP equivalent: setasign\Fpdi\PdfReader\DataStructure\Rectangle::byPdfArray().
func RectangleFromValue(v Value, p *Parser) (Rectangle, error) {
	resolved := v
	if p != nil {
		var err error
		resolved, err = p.Resolve(v)
		if err != nil {
			return Rectangle{}, err
		}
	}
	arr, ok := resolved.(*Array)
	if !ok || len(arr.Items) != 4 {
		return Rectangle{}, fmt.Errorf("%w: expected 4-element rectangle array", ErrInvalidType)
	}
	var coords [4]float64
	for i := 0; i < 4; i++ {
		item := arr.Items[i]
		if p != nil {
			var err error
			item, err = p.Resolve(item)
			if err != nil {
				return Rectangle{}, err
			}
		}
		f, okNum := NumericFloat(item)
		if !okNum {
			return Rectangle{}, fmt.Errorf("%w: rectangle coordinate %d is not numeric", ErrInvalidType, i)
		}
		coords[i] = f
	}
	return NewRectangle(coords[0], coords[1], coords[2], coords[3]), nil
}

// Width returns the horizontal extent of the rectangle in points.
func (r Rectangle) Width() float64 {
	return r.URX - r.LLX
}

// Height returns the vertical extent of the rectangle in points.
func (r Rectangle) Height() float64 {
	return r.URY - r.LLY
}

// ToPDFArray converts r into a 4-element PDF [*Array].
func (r Rectangle) ToPDFArray() *Array {
	return &Array{
		Items: []Value{
			Real{Value: r.LLX},
			Real{Value: r.LLY},
			Real{Value: r.URX},
			Real{Value: r.URY},
		},
	}
}

// Matrix represents a 2D affine transformation matrix [a b c d e f].
// PHP equivalent: setasign\Fpdi\Math\Matrix.
type Matrix struct {
	A, B, C, D, E, F float64
}

// IdentityMatrix returns the identity 2D transformation matrix.
func IdentityMatrix() Matrix {
	return Matrix{A: 1, D: 1}
}

// Multiply multiplies m by by (matching FPDI's Matrix::multiply).
func (m Matrix) Multiply(by Matrix) Matrix {
	return Matrix{
		A: m.A*by.A + m.B*by.C,
		B: m.A*by.B + m.B*by.D,
		C: m.C*by.A + m.D*by.C,
		D: m.C*by.B + m.D*by.D,
		E: m.E*by.A + m.F*by.C + by.E,
		F: m.E*by.B + m.F*by.D + by.F,
	}
}

// Vector represents a 2D point (X, Y).
// PHP equivalent: setasign\Fpdi\Math\Vector.
type Vector struct {
	X, Y float64
}

// MultiplyMatrix transforms v by matrix m.
func (v Vector) MultiplyMatrix(m Matrix) Vector {
	return Vector{
		X: m.A*v.X + m.C*v.Y + m.E,
		Y: m.B*v.X + m.D*v.Y + m.F,
	}
}

// GraphicsState tracks a current transformation matrix for coordinate normalization.
// PHP equivalent: setasign\Fpdi\GraphicsState.
type GraphicsState struct {
	CTM Matrix
}

// NewGraphicsState creates a [GraphicsState] with an identity CTM.
func NewGraphicsState() *GraphicsState {
	return &GraphicsState{CTM: IdentityMatrix()}
}

// Add prepends matrix m to the current transformation matrix.
func (g *GraphicsState) Add(m Matrix) *GraphicsState {
	g.CTM = m.Multiply(g.CTM)
	return g
}

// Translate translates the coordinate system by (dx, dy).
func (g *GraphicsState) Translate(dx, dy float64) *GraphicsState {
	return g.Add(Matrix{A: 1, D: 1, E: dx, F: dy})
}

// Scale scales the coordinate system by (sx, sy).
func (g *GraphicsState) Scale(sx, sy float64) *GraphicsState {
	return g.Add(Matrix{A: sx, D: sy})
}

// Rotate rotates the coordinate system around (x, y) by angleDegrees.
func (g *GraphicsState) Rotate(x, y, angleDegrees float64) *GraphicsState {
	if math.Abs(angleDegrees) < 1e-5 {
		return g
	}
	rad := angleDegrees * math.Pi / 180.0
	c := math.Cos(rad)
	s := math.Sin(rad)
	g.Add(Matrix{A: c, B: s, C: -s, D: c, E: x, F: y})
	return g.Translate(-x, -y)
}

// ToUserSpace transforms v through the current transformation matrix.
func (g *GraphicsState) ToUserSpace(v Vector) Vector {
	return v.MultiplyMatrix(g.CTM)
}

// ExternalLink represents an extracted external URI link annotation on a source page.
// Coordinates are normalized relative to the requested page boundary and rotation.
type ExternalLink struct {
	Rect       Rectangle
	QuadPoints []float64
	URI        string
	Extra      *Dictionary
}

// Reader reads pages, dimensions, rotations, content streams, and links from a parsed PDF.
//
// PHP equivalent: setasign\Fpdi\PdfReader\PdfReader.
type Reader struct {
	parser        *Parser
	pageCount     int
	pageCountRead bool
	pages         []*IndirectObject
	pagesLoaded   bool
}

// NewReader creates a [Reader] wrapping p.
func NewReader(p *Parser) (*Reader, error) {
	if p == nil {
		return nil, fmt.Errorf("%w: nil parser", ErrInvalidOption)
	}
	return &Reader{parser: p}, nil
}

// Parser returns the underlying [*Parser].
func (r *Reader) Parser() *Parser {
	return r.parser
}

// PDFVersion returns the PDF version string (for example "1.4").
// PHP equivalent: setasign\Fpdi\PdfReader\PdfReader::getPdfVersion().
func (r *Reader) PDFVersion() (string, error) {
	maj, min, err := r.parser.PDFVersion()
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("%d.%d", maj, min), nil
}

// PageCount returns the number of pages in the document.
// PHP equivalent: setasign\Fpdi\PdfReader\PdfReader::getPageCount().
func (r *Reader) PageCount() (int, error) {
	if r.pageCountRead {
		return r.pageCount, nil
	}
	catalog, err := r.parser.Catalog()
	if err != nil {
		return 0, err
	}
	pagesVal, err := r.parser.Resolve(catalog.Get("Pages"))
	if err != nil {
		return 0, err
	}
	pagesDict, ok := pagesVal.(*Dictionary)
	if !ok {
		return 0, fmt.Errorf("%w: catalog /Pages is not a dictionary", ErrInvalidType)
	}
	countVal, err := r.parser.Resolve(pagesDict.Get("Count"))
	if err != nil {
		return 0, err
	}
	count, okCount := NumericInt(countVal)
	if !okCount || count < 0 {
		return 0, fmt.Errorf("%w: /Pages /Count must be a non-negative integer", ErrInvalidType)
	}
	if count > int64(r.parser.limits.MaxPageCount) {
		return 0, fmt.Errorf("%w: page count %d exceeds MaxPageCount (%d)", ErrObjectCountExceeded, count, r.parser.limits.MaxPageCount)
	}
	r.pageCount = int(count)
	r.pageCountRead = true
	return r.pageCount, nil
}

// Page returns the 1-based page from the document.
// PHP equivalent: setasign\Fpdi\PdfReader\PdfReader::getPage().
func (r *Reader) Page(pageNumber int) (*Page, error) {
	count, err := r.PageCount()
	if err != nil {
		return nil, err
	}
	if pageNumber < 1 || pageNumber > count {
		return nil, fmt.Errorf("%w: page %d not in 1..%d", ErrPageOutOfRange, pageNumber, count)
	}
	if err := r.loadPages(); err != nil {
		return nil, err
	}
	if pageNumber-1 >= len(r.pages) {
		return nil, fmt.Errorf("%w: page %d not found in page tree", ErrPageNotFound, pageNumber)
	}
	return &Page{
		pageObj: r.pages[pageNumber-1],
		parser:  r.parser,
	}, nil
}

func (r *Reader) loadPages() error {
	if r.pagesLoaded {
		return nil
	}
	expected, err := r.PageCount()
	if err != nil {
		return err
	}
	catalog, err := r.parser.Catalog()
	if err != nil {
		return err
	}
	pagesRef := catalog.Get("Pages")
	visited := make(map[int]bool)
	if ref, ok := pagesRef.(IndirectRef); ok {
		visited[ref.ObjectNumber] = true
	}
	pagesVal, err := r.parser.Resolve(pagesRef)
	if err != nil {
		return err
	}
	pagesDict, ok := pagesVal.(*Dictionary)
	if !ok {
		return fmt.Errorf("%w: /Pages is not a dictionary", ErrInvalidType)
	}

	var walk func(node *Dictionary, depth int) error
	walk = func(node *Dictionary, depth int) error {
		if depth > r.parser.limits.MaxPageTreeDepth {
			return fmt.Errorf("%w: page tree depth exceeded %d", ErrNestingDepthExceeded, r.parser.limits.MaxPageTreeDepth)
		}
		kidsVal, err := r.parser.Resolve(node.Get("Kids"))
		if err != nil {
			return err
		}
		kidsArr, ok := kidsVal.(*Array)
		if !ok {
			return fmt.Errorf("%w: /Kids is not an array", ErrInvalidType)
		}
		for _, entry := range kidsArr.Items {
			if len(r.pages) >= expected {
				return nil
			}
			ref, okRef := entry.(IndirectRef)
			if !okRef {
				return fmt.Errorf("%w: /Kids entry must be an indirect reference", ErrInvalidType)
			}
			if visited[ref.ObjectNumber] {
				return fmt.Errorf("%w: object %d already visited in page tree", ErrCyclicPageTree, ref.ObjectNumber)
			}
			visited[ref.ObjectNumber] = true

			obj, err := r.parser.IndirectObject(ref.ObjectNumber)
			if err != nil {
				return err
			}
			dictVal, err := r.parser.Resolve(obj.Value)
			if err != nil {
				return err
			}
			dict, okDict := dictVal.(*Dictionary)
			if !okDict {
				return fmt.Errorf("%w: page tree node %d is not a dictionary", ErrInvalidType, ref.ObjectNumber)
			}
			typeVal, err := r.parser.Resolve(dict.Get("Type"))
			if err != nil {
				return err
			}
			if name, isName := typeVal.(Name); isName && name.Unescape() == "Pages" {
				if err := walk(dict, depth+1); err != nil {
					return err
				}
			} else {
				if len(r.pages) >= r.parser.limits.MaxPageCount {
					return fmt.Errorf("%w: exceeded MaxPageCount (%d)", ErrObjectCountExceeded, r.parser.limits.MaxPageCount)
				}
				r.pages = append(r.pages, obj)
			}
		}
		return nil
	}

	if err := walk(pagesDict, 0); err != nil {
		return err
	}
	r.pagesLoaded = true
	return nil
}

// Page represents a single page of a parsed PDF document.
//
// PHP equivalent: setasign\Fpdi\PdfReader\Page.
type Page struct {
	pageObj   *IndirectObject
	pageDict  *Dictionary
	parser    *Parser
	inherited map[string]Value
}

// Object returns the underlying indirect page object.
func (pg *Page) Object() *IndirectObject {
	return pg.pageObj
}

// Dictionary returns the resolved page dictionary.
// PHP equivalent: setasign\Fpdi\PdfReader\Page::getPageDictionary().
func (pg *Page) Dictionary() (*Dictionary, error) {
	if pg.pageDict != nil {
		return pg.pageDict, nil
	}
	val, err := pg.parser.Resolve(pg.pageObj)
	if err != nil {
		return nil, err
	}
	dict, ok := val.(*Dictionary)
	if !ok {
		return nil, fmt.Errorf("%w: page object is not a dictionary", ErrInvalidType)
	}
	pg.pageDict = dict
	return pg.pageDict, nil
}

// Attribute returns a page dictionary attribute, optionally walking /Parent nodes for
// inheritable keys (Resources, MediaBox, CropBox, Rotate).
//
// PHP equivalent: setasign\Fpdi\PdfReader\Page::getAttribute().
func (pg *Page) Attribute(name string, inherited bool) (Value, bool, error) {
	dict, err := pg.Dictionary()
	if err != nil {
		return nil, false, err
	}
	if val, ok := dict.Lookup(name); ok {
		return val, true, nil
	}

	if !inherited || !isInheritablePageAttr(name) {
		return nil, false, nil
	}

	if pg.inherited == nil {
		pg.inherited = make(map[string]Value)
		missing := map[string]bool{
			"Resources": !dict.Has("Resources"),
			"MediaBox":  !dict.Has("MediaBox"),
			"CropBox":   !dict.Has("CropBox"),
			"Rotate":    !dict.Has("Rotate"),
		}
		visited := map[int]bool{pg.pageObj.ObjectNumber: true}
		cur := dict
		for depth := 0; depth < pg.parser.limits.MaxPageTreeDepth && hasAnyTrue(missing); depth++ {
			parentRef, hasParent := cur.Lookup("Parent")
			if !hasParent {
				break
			}
			if ref, ok := parentRef.(IndirectRef); ok {
				if visited[ref.ObjectNumber] {
					return nil, false, fmt.Errorf("%w: cycle in /Parent chain at object %d", ErrCyclicPageTree, ref.ObjectNumber)
				}
				visited[ref.ObjectNumber] = true
			}
			parentVal, perr := pg.parser.Resolve(parentRef)
			if perr != nil {
				return nil, false, perr
			}
			parentDict, ok := parentVal.(*Dictionary)
			if !ok {
				break
			}
			for key := range missing {
				if !missing[key] {
					continue
				}
				if v, okKey := parentDict.Lookup(key); okKey {
					pg.inherited[key] = v
					missing[key] = false
				}
			}
			cur = parentDict
		}
		if hasAnyTrue(missing) {
			if _, hasMoreParent := cur.Lookup("Parent"); hasMoreParent {
				return nil, false, fmt.Errorf("%w: /Parent chain exceeded %d hops", ErrNestingDepthExceeded, pg.parser.limits.MaxPageTreeDepth)
			}
		}
	}

	val, ok := pg.inherited[name]
	return val, ok, nil
}

func isInheritablePageAttr(name string) bool {
	switch name {
	case "Resources", "MediaBox", "CropBox", "Rotate":
		return true
	default:
		return false
	}
}

func hasAnyTrue(m map[string]bool) bool {
	for _, v := range m {
		if v {
			return true
		}
	}
	return false
}

// Rotation returns the page's rotation angle in degrees normalized to [0, 360).
// PHP equivalent: setasign\Fpdi\PdfReader\Page::getRotation().
func (pg *Page) Rotation() (int, error) {
	val, ok, err := pg.Attribute("Rotate", true)
	if err != nil {
		return 0, err
	}
	if !ok {
		return 0, nil
	}
	resolved, err := pg.parser.Resolve(val)
	if err != nil {
		return 0, err
	}
	n, okNum := NumericInt(resolved)
	if !okNum {
		return 0, fmt.Errorf("%w: /Rotate is not numeric", ErrInvalidType)
	}
	rot := int(n % 360)
	if rot < 0 {
		rot += 360
	}
	return rot, nil
}

// Boundary returns the requested page boundary box in points.
// When fallback is true, BleedBox/TrimBox/ArtBox fall back to CropBox, and CropBox falls back to MediaBox.
//
// PHP equivalent: setasign\Fpdi\PdfReader\Page::getBoundary().
func (pg *Page) Boundary(box PageBox, fallback bool) (Rectangle, bool, error) {
	norm, err := normalizePageBox(box)
	if err != nil {
		return Rectangle{}, false, err
	}
	val, ok, err := pg.Attribute(string(norm), true)
	if err != nil {
		return Rectangle{}, false, err
	}
	if ok {
		rect, rerr := RectangleFromValue(val, pg.parser)
		if rerr != nil {
			return Rectangle{}, false, rerr
		}
		return rect, true, nil
	}
	if !fallback {
		return Rectangle{}, false, nil
	}
	switch norm {
	case BleedBox, TrimBox, ArtBox:
		return pg.Boundary(CropBox, true)
	case CropBox:
		return pg.Boundary(MediaBox, true)
	default:
		return Rectangle{}, false, nil
	}
}

// WidthAndHeight returns the page's display width and height in points, accounting for rotation.
//
// PHP equivalent: setasign\Fpdi\PdfReader\Page::getWidthAndHeight().
func (pg *Page) WidthAndHeight(box PageBox, fallback bool) (width, height float64, found bool, err error) {
	rect, ok, err := pg.Boundary(box, fallback)
	if err != nil || !ok {
		return 0, 0, ok, err
	}
	rot, err := pg.Rotation()
	if err != nil {
		return 0, 0, false, err
	}
	if (rot/90)%2 != 0 {
		return rect.Height(), rect.Width(), true, nil
	}
	return rect.Width(), rect.Height(), true, nil
}

// ContentStream returns the unfiltered page content stream bytes, joining arrays of streams with '\n'.
//
// PHP equivalent: setasign\Fpdi\PdfReader\Page::getContentStream().
func (pg *Page) ContentStream() ([]byte, error) {
	dict, err := pg.Dictionary()
	if err != nil {
		return nil, err
	}
	contents, err := pg.parser.Resolve(dict.Get("Contents"))
	if err != nil {
		return nil, err
	}
	switch c := contents.(type) {
	case Null:
		return []byte{}, nil
	case *Stream:
		out, derr := c.UnfilteredBytes()
		if derr != nil {
			if isResourceLimitError(derr) {
				return nil, derr
			}
			if errors.Is(derr, ErrFilterDecode) || errors.Is(derr, ErrUnsupportedFilter) {
				return []byte{}, nil
			}
			return nil, derr
		}
		return out, nil
	case *Array:
		var parts [][]byte
		for _, item := range c.Items {
			resolved, rerr := pg.parser.Resolve(item)
			if rerr != nil {
				return nil, rerr
			}
			stm, isStm := resolved.(*Stream)
			if !isStm {
				continue
			}
			decoded, derr := stm.UnfilteredBytes()
			if derr != nil {
				if isResourceLimitError(derr) {
					return nil, derr
				}
				if errors.Is(derr, ErrFilterDecode) || errors.Is(derr, ErrUnsupportedFilter) {
					continue
				}
				return nil, derr
			}
			parts = append(parts, decoded)
		}
		return bytes.Join(parts, []byte("\n")), nil
	default:
		return nil, fmt.Errorf("%w: page /Contents must be a stream or array", ErrInvalidType)
	}
}

func isResourceLimitError(err error) bool {
	return errors.Is(err, ErrDecompressedSizeExceeded) ||
		errors.Is(err, ErrFilterChainExceeded) ||
		errors.Is(err, ErrObjectCountExceeded) ||
		errors.Is(err, ErrNestingDepthExceeded) ||
		errors.Is(err, ErrCyclicReference) ||
		errors.Is(err, ErrCyclicPageTree)
}

// ExternalLinks extracts all external URI link annotations on the page normalized to box and rotation.
//
// PHP equivalent: setasign\Fpdi\PdfReader\Page::getExternalLinks().
func (pg *Page) ExternalLinks(box PageBox) ([]ExternalLink, error) {
	dict, err := pg.Dictionary()
	if err != nil {
		return nil, err
	}
	annotsVal, err := pg.parser.Resolve(dict.Get("Annots"))
	if err != nil {
		return nil, nil
	}
	annots, ok := annotsVal.(*Array)
	if !ok {
		return nil, nil
	}

	bbox, hasBox, err := pg.Boundary(box, true)
	if err != nil || !hasBox {
		return nil, err
	}
	rotation, err := pg.Rotation()
	if err != nil {
		return nil, err
	}

	var links []ExternalLink
	for _, entry := range annots.Items {
		annotVal, aerr := pg.parser.Resolve(entry)
		if aerr != nil {
			if isResourceLimitError(aerr) {
				return nil, aerr
			}
			continue
		}
		annot, okDict := annotVal.(*Dictionary)
		if !okDict {
			continue
		}
		subtype, serr := pg.parser.Resolve(annot.Get("Subtype"))
		if serr != nil {
			continue
		}
		if name, okName := subtype.(Name); !okName || name.Unescape() != "Link" {
			continue
		}
		dest, derr := pg.parser.Resolve(annot.Get("Dest"))
		if derr != nil {
			continue
		}
		if _, isNull := dest.(Null); !isNull {
			continue
		}
		actionVal, actErr := pg.parser.Resolve(annot.Get("A"))
		if actErr != nil {
			continue
		}
		action, okAct := actionVal.(*Dictionary)
		if !okAct {
			continue
		}
		actionType, atErr := pg.parser.Resolve(action.Get("S"))
		if atErr != nil {
			continue
		}
		if name, okName := actionType.(Name); !okName || name.Unescape() != "URI" {
			continue
		}
		uriVal, uErr := pg.parser.Resolve(action.Get("URI"))
		if uErr != nil {
			continue
		}
		var uriStr string
		switch u := uriVal.(type) {
		case String:
			uriStr = u.Unescape()
		case HexString:
			decoded, herr := u.Decode()
			if herr != nil {
				continue
			}
			uriStr = string(decoded)
		default:
			continue
		}

		rectVal, rErr := pg.parser.Resolve(annot.Get("Rect"))
		if rErr != nil {
			continue
		}
		rect, rectErr := RectangleFromValue(rectVal, pg.parser)
		if rectErr != nil || rect.Width() == 0 || rect.Height() == 0 {
			continue
		}

		gs := NewGraphicsState()
		gs.Translate(-bbox.LLX, -bbox.LLY)
		gs.Rotate(bbox.LLX, bbox.LLY, float64(-rotation))
		switch rotation {
		case 90:
			gs.Translate(-bbox.Width(), 0)
		case 180:
			gs.Translate(-bbox.Width(), -bbox.Height())
		case 270:
			gs.Translate(0, -bbox.Height())
		}

		ll := gs.ToUserSpace(Vector{X: rect.LLX, Y: rect.LLY})
		ur := gs.ToUserSpace(Vector{X: rect.URX, Y: rect.URY})
		normRect := NewRectangle(ll.X, ll.Y, ur.X, ur.Y)

		var normQuads []float64
		if qpVal, qErr := pg.parser.Resolve(annot.Get("QuadPoints")); qErr == nil {
			if qpArr, okArr := qpVal.(*Array); okArr && len(qpArr.Items) > 0 && len(qpArr.Items)%8 == 0 {
				valid := true
				tmp := make([]float64, 0, len(qpArr.Items))
				for i := 0; i+1 < len(qpArr.Items); i += 2 {
					xv, err1 := pg.parser.Resolve(qpArr.Items[i])
					yv, err2 := pg.parser.Resolve(qpArr.Items[i+1])
					xf, ok1 := NumericFloat(xv)
					yf, ok2 := NumericFloat(yv)
					if err1 != nil || err2 != nil || !ok1 || !ok2 {
						valid = false
						break
					}
					v := gs.ToUserSpace(Vector{X: xf, Y: yf})
					tmp = append(tmp, v.X, v.Y)
				}
				if valid {
					normQuads = tmp
				}
			}
		}

		extra := annot.Clone()
		for _, drop := range []string{
			"P", "NM", "AP", "AS", "Type", "Subtype", "Rect", "A",
			"QuadPoints", "Rotate", "M", "StructParent", "OC",
		} {
			extra.Delete(drop)
		}
		flatVal, fErr := pg.parser.Flatten(extra)
		if fErr != nil {
			if isResourceLimitError(fErr) {
				return nil, fErr
			}
			continue
		}
		flatDict, _ := flatVal.(*Dictionary)

		links = append(links, ExternalLink{
			Rect:       normRect,
			QuadPoints: normQuads,
			URI:        uriStr,
			Extra:      flatDict,
		})
	}

	return links, nil
}
