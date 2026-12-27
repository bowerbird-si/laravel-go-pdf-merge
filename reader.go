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
		return "", fmt.Errorf("%w: invalid page boundary box name: \"%s\"", ErrInvalidBoxName, strings.TrimLeft(string(box), "/"))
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
	if v == nil {
		v = Null{}
	}
	if p != nil {
		resolved, err := p.resolveNode(v)
		if err != nil {
			return Rectangle{}, err
		}
		v = resolved
	}
	return rectangleFromResolved(v, p)
}

// rectangleFromResolved is [RectangleFromValue] for a value that is already resolved.
func rectangleFromResolved(value Value, p *Parser) (Rectangle, error) {
	arr, err := asArray(value)
	if err != nil {
		return Rectangle{}, err
	}
	if len(arr.Items) != 4 {
		return Rectangle{}, typeError(fmt.Sprintf("rectangle array must have 4 elements, got %d", len(arr.Items)))
	}
	var coords [4]float64
	for i, item := range arr.Items {
		if p != nil {
			resolved, err := p.resolveNode(item)
			if err != nil {
				return Rectangle{}, err
			}
			item = resolved
		}
		coordinate, err := asF64(item)
		if err != nil {
			return Rectangle{}, err
		}
		coords[i] = coordinate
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

// numToPDFValue is a number as FPDF writes it: an integer when it is whole.
func numToPDFValue(v float64) Value {
	if v == math.Trunc(v) && !math.IsInf(v, 0) && v >= math.MinInt64 && v <= math.MaxInt64 {
		return Integer{Value: int64(v)}
	}
	return Real{Value: v}
}

// ToPDFArray converts r into a 4-element PDF [*Array].
func (r Rectangle) ToPDFArray() *Array {
	return &Array{
		Items: []Value{
			numToPDFValue(r.LLX),
			numToPDFValue(r.LLY),
			numToPDFValue(r.URX),
			numToPDFValue(r.URY),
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
//
// PHP equivalent: the links setasign\Fpdi\PdfReader\Page::getExternalLinks() returns.
type ExternalLink struct {
	Rect       Rectangle
	QuadPoints []float64
	URI        string
	Extra      *Dictionary
}

// inheritedKeys are the keys a page inherits from its /Parent nodes (Page::$inheritedKeys in PHP).
var inheritedKeys = [...]string{"Resources", "MediaBox", "CropBox", "Rotate"}

// pageDictEntry is a dictionary entry together with the indirect object that holds it.
type pageDictEntry struct {
	object *IndirectObject
	index  int
}

// entryValue is the value of an entry found by a page attribute lookup.
func entryValue(entry pageDictEntry) (Value, error) {
	dict, err := dictionaryOf(entry.object)
	if err != nil {
		return nil, err
	}
	if entry.index < 0 || entry.index >= len(dict.Entries) {
		return nil, typeError("page object must be a dictionary")
	}
	return dict.Entries[entry.index].Value, nil
}

// dictionaryOf is the dictionary an object holds, if it holds one.
func dictionaryOf(object *IndirectObject) (*Dictionary, error) {
	if dict, ok := object.Value.(*Dictionary); ok {
		return dict, nil
	}
	return nil, typeError("dictionary value expected")
}

// isPagesNode reports whether a page tree node's /Type is Pages. PHP compares the entry itself
// with "Pages", so an indirect /Type never matches.
func isPagesNode(dict *Dictionary) bool {
	if v, ok := dict.Lookup("Type"); ok {
		name, isName := v.(Name)
		return isName && name.Value == "Pages"
	}
	return false
}

// resolvedPageObject is the object whose value a page's value resolves to
// (PdfType::resolve($page->value, $parser) in Page::getPageDictionary).
func resolvedPageObject(parser *Parser, object *IndirectObject) (*IndirectObject, error) {
	owner, _, err := parser.followOwner(object.Value, make(map[int]bool))
	if err != nil {
		return nil, err
	}
	if owner != nil {
		return owner, nil
	}
	// The value is part of the object itself: the innermost of the `N G obj` heads around it.
	return innermostObject(object), nil
}

func innermostObject(object *IndirectObject) *IndirectObject {
	current := object
	for {
		inner, ok := current.Value.(*IndirectObject)
		if !ok {
			return current
		}
		current = inner
	}
}

// pageEntry is a page as PdfReader::readPages stored it: the number of an object taken as it
// is (reference >= 0), or an object it read.
type pageEntry struct {
	reference int
	object    *IndirectObject
}

// Page represents a single page of a parsed PDF document.
//
// PHP equivalent: setasign\Fpdi\PdfReader\Page.
type Page struct {
	pageObject *IndirectObject
	// The object whose value is the page dictionary: the page object, or the one its value leads to.
	dictionaryObjectCached *IndirectObject
	// The inherited entries by key, and whether they were looked for along /Parent already.
	inherited       map[string]pageDictEntry
	inheritedLooked bool
	parser          *Parser
}

// newPage is a page of a document read by parser.
func newPage(pageObject *IndirectObject, parser *Parser) *Page {
	return &Page{pageObject: pageObject, parser: parser}
}

// Object returns the underlying indirect page object (Page::getPageObject in PHP).
func (pg *Page) Object() *IndirectObject {
	return pg.pageObject
}

// dictionaryObject is the object whose value is the page dictionary (Page::getPageDictionary in PHP).
func (pg *Page) dictionaryObject() (*IndirectObject, error) {
	if pg.dictionaryObjectCached != nil {
		return pg.dictionaryObjectCached, nil
	}
	object, err := resolvedPageObject(pg.parser, pg.pageObject)
	if err != nil {
		return nil, err
	}
	pg.dictionaryObjectCached = object
	return object, nil
}

// Dictionary returns the resolved page dictionary.
// PHP equivalent: setasign\Fpdi\PdfReader\Page::getPageDictionary().
func (pg *Page) Dictionary() (*Dictionary, error) {
	object, err := pg.dictionaryObject()
	if err != nil {
		return nil, err
	}
	return dictionaryOf(object)
}

// Attribute returns a page dictionary attribute, optionally walking /Parent nodes for
// inheritable keys (Resources, MediaBox, CropBox, Rotate).
//
// PHP equivalent: setasign\Fpdi\PdfReader\Page::getAttribute().
func (pg *Page) Attribute(name string, inherited bool) (Value, bool, error) {
	entry, found, err := pg.attributeEntry(name, inherited)
	if err != nil || !found {
		return nil, false, err
	}
	value, err := entryValue(entry)
	if err != nil {
		return nil, false, err
	}
	return value, true, nil
}

// attributeEntry is the entry a page attribute lookup finds.
func (pg *Page) attributeEntry(name string, inherited bool) (pageDictEntry, bool, error) {
	object, err := pg.dictionaryObject()
	if err != nil {
		return pageDictEntry{}, false, err
	}
	dict, err := dictionaryOf(object)
	if err != nil {
		return pageDictEntry{}, false, err
	}
	if index, ok := dict.position(name); ok {
		return pageDictEntry{object: object, index: index}, true, nil
	}
	if !inherited {
		return pageDictEntry{}, false, nil
	}
	isInherited := false
	for _, key := range inheritedKeys {
		if key == name {
			isInherited = true
			break
		}
	}
	if !isInherited {
		return pageDictEntry{}, false, nil
	}
	if !pg.inheritedLooked {
		// PHP looks for the inherited keys once. When that fails, a later lookup finds none of
		// them either.
		found := make(map[string]pageDictEntry)
		err := pg.collectInherited(object, found)
		pg.inherited, pg.inheritedLooked = found, true
		if err != nil {
			return pageDictEntry{}, false, err
		}
	}
	entry, ok := pg.inherited[name]
	return entry, ok, nil
}

// collectInherited walks /Parent for the keys the page dictionary lacks (Page::getAttribute in PHP).
func (pg *Page) collectInherited(page *IndirectObject, found map[string]pageDictEntry) error {
	missing := append([]string(nil), inheritedKeys[:]...)
	// Every object met on the way is remembered, as PHP remembers it, so that a cycle is an error.
	visited := map[int]bool{page.ObjectNumber: true}
	// The object whose dictionary is looked at.
	current := page
	// The nodes met beyond the free ones are steps of a chain.
	nodes := int64(0)
	// A parent that is no dictionary ends the walk.
	for {
		dict, err := dictionaryOf(current)
		if err != nil {
			return nil
		}
		stillMissing := missing[:0]
		for _, key := range missing {
			if index, ok := dict.position(key); ok {
				found[key] = pageDictEntry{object: current, index: index}
			} else {
				stillMissing = append(stillMissing, key)
			}
		}
		missing = stillMissing
		if len(missing) == 0 {
			return nil
		}
		parentValue, hasParent := dict.Lookup("Parent")
		if !hasParent {
			return nil
		}
		owner, resolved, err := pg.parser.followOwner(parentValue, visited)
		if err != nil {
			// A parent met twice is a cycle of the page tree.
			if errors.Is(err, ErrCyclicReference) {
				return fmt.Errorf("%w: %w", ErrCyclicPageTree, err)
			}
			return err
		}
		nodes++
		if nodes > FreeChainNodes {
			if err := pg.parser.chargeChainStep(); err != nil {
				return err
			}
		}
		if owner != nil {
			current = owner
			continue
		}
		if inline, ok := resolved.(*Dictionary); ok {
			// A parent written inline is taken as a node of its own.
			current = &IndirectObject{Value: inline}
			continue
		}
		return nil
	}
}

// Rotation returns the page's rotation angle in degrees normalized to [0, 360).
// PHP equivalent: setasign\Fpdi\PdfReader\Page::getRotation().
func (pg *Page) Rotation() (int, error) {
	entry, found, err := pg.attributeEntry("Rotate", true)
	if err != nil || !found {
		return 0, err
	}
	value, err := entryValue(entry)
	if err != nil {
		return 0, err
	}
	resolved, err := pg.parser.resolveNode(value)
	if err != nil {
		return 0, err
	}
	// PHP's % casts both operands to integer.
	raw, err := asI64Err(resolved)
	if err != nil {
		return 0, err
	}
	rotation := int(int32(raw % 360))
	if rotation < 0 {
		rotation += 360
	}
	return rotation, nil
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
	entry, found, err := pg.attributeEntry(string(norm), true)
	if err != nil {
		return Rectangle{}, false, err
	}
	if found {
		value, err := entryValue(entry)
		if err != nil {
			return Rectangle{}, false, err
		}
		resolved, err := pg.parser.resolveNode(value)
		if err != nil {
			return Rectangle{}, false, err
		}
		rect, err := rectangleFromResolved(resolved, pg.parser)
		if err != nil {
			return Rectangle{}, false, err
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
	}
	return Rectangle{}, false, nil
}

// WidthAndHeight returns the page's display width and height in points, accounting for rotation.
//
// PHP equivalent: setasign\Fpdi\PdfReader\Page::getWidthAndHeight().
func (pg *Page) WidthAndHeight(box PageBox, fallback bool) (width, height float64, found bool, err error) {
	rect, ok, err := pg.Boundary(box, fallback)
	if err != nil || !ok {
		return 0, 0, ok, err
	}
	rotation, err := pg.Rotation()
	if err != nil {
		return 0, 0, false, err
	}
	if (rotation/90)%2 != 0 {
		return rect.Height(), rect.Width(), true, nil
	}
	return rect.Width(), rect.Height(), true, nil
}

// ContentStream returns the unfiltered page content stream bytes, joining arrays of streams with '\n'.
//
// PHP equivalent: setasign\Fpdi\PdfReader\Page::getContentStream().
func (pg *Page) ContentStream() ([]byte, error) {
	object, err := pg.dictionaryObject()
	if err != nil {
		return nil, err
	}
	dict, err := dictionaryOf(object)
	if err != nil {
		return nil, err
	}
	contentsValue, has := dict.Lookup("Contents")
	if !has {
		return []byte{}, nil
	}
	contents, err := pg.parser.resolveNode(contentsValue)
	if err != nil {
		return nil, err
	}
	switch value := contents.(type) {
	case Null:
		return []byte{}, nil

	case *Stream:
		bytes, err := pg.parser.unfilterStream(value)
		if err != nil {
			if isFilterError(err) {
				return []byte{}, nil
			}
			return nil, err
		}
		return bytes, nil

	case *Array:
		var parts [][]byte
		totalBytes := 0
		for _, item := range value.Items {
			// A reference takes at least four bytes in the document.
			if err := pg.parser.chargeCovered(4); err != nil {
				return nil, err
			}
			resolved, err := pg.parser.resolveNode(item)
			if err != nil {
				return nil, err
			}
			stream, isStream := resolved.(*Stream)
			if !isStream {
				continue
			}
			decoded, err := pg.parser.unfilterStream(stream)
			if err != nil {
				if isLimitError(err) {
					return nil, err
				}
				if isFilterError(err) {
					continue
				}
				return nil, err
			}
			totalBytes = saturatingAdd(saturatingAdd(totalBytes, len(decoded)), 1)
			if int64(totalBytes) > pg.parser.limits.MaxDecompressedBytes {
				return nil, fmt.Errorf("%w: combined page content streams exceed maximum (%d bytes)", ErrDecompressedSizeExceeded, pg.parser.limits.MaxDecompressedBytes)
			}
			parts = append(parts, decoded)
		}
		return bytes.Join(parts, []byte("\n")), nil
	}
	return nil, fmt.Errorf("%w: array or stream expected for /Contents", ErrReader)
}

// ExternalLinks extracts all external URI link annotations on the page normalized to box and rotation.
// A link that cannot be read is left out, as in PHP; a limit that was passed is the error.
//
// PHP equivalent: setasign\Fpdi\PdfReader\Page::getExternalLinks().
func (pg *Page) ExternalLinks(box PageBox) ([]ExternalLink, error) {
	object, err := pg.dictionaryObject()
	if err != nil {
		return nil, err
	}
	dict, err := dictionaryOf(object)
	if err != nil {
		return nil, err
	}
	annotsValue, has := dict.Lookup("Annots")
	if !has {
		return []ExternalLink{}, nil
	}
	resolved, err := resolveOpt(pg.parser, annotsValue)
	if err != nil {
		if isLimitError(err) {
			return nil, err
		}
		return []ExternalLink{}, nil
	}
	if resolved == nil {
		return []ExternalLink{}, nil
	}
	entries, isArray := resolved.(*Array)
	if !isArray {
		return []ExternalLink{}, nil
	}

	var links []ExternalLink
	for _, entry := range entries.Items {
		// A reference takes at least four bytes in the document.
		if err := pg.parser.chargeCovered(4); err != nil {
			return nil, err
		}
		if link, ok := pg.externalLink(entry, box); ok {
			links = append(links, link)
		}
		// A link that cannot be read is left out; a limit ends the reading at once.
		if err := pg.parser.takePassedLimit(); err != nil {
			return nil, err
		}
	}
	return links, nil
}

// externalLink is one link annotation, or false when it is no URI link or cannot be read. A limit
// passed on the way is kept for [Page.ExternalLinks].
func (pg *Page) externalLink(entry Value, box PageBox) (ExternalLink, bool) {
	parser := pg.parser
	// none answers an error that only leaves the link out; a limit that was passed is kept.
	none := func(err error) (ExternalLink, bool) {
		parser.passOver(err)
		return ExternalLink{}, false
	}
	annotationValue, err := resolveOpt(parser, entry)
	if err != nil {
		return none(err)
	}
	annot, isDict := annotationValue.(*Dictionary)
	if !isDict {
		return ExternalLink{}, false
	}
	isName := func(key, expected string) bool {
		value, has := annot.Lookup(key)
		if !has {
			return false
		}
		resolved, err := resolveOpt(parser, value)
		if err != nil {
			parser.passOver(err)
			return false
		}
		name, isName := resolved.(Name)
		return isName && name.Value == expected
	}

	if !isName("Subtype", "Link") {
		return ExternalLink{}, false
	}
	// A link with a destination is an internal link.
	if dest, has := annot.Lookup("Dest"); has {
		resolved, err := resolveOpt(parser, dest)
		if err != nil {
			return none(err)
		}
		if _, isNull := resolved.(Null); !isNull {
			return ExternalLink{}, false
		}
	}
	actionValue, err := resolveOptValue(parser, annot, "A")
	if err != nil {
		return none(err)
	}
	action, isDict := actionValue.(*Dictionary)
	if !isDict {
		return ExternalLink{}, false
	}
	actionType, has := action.Lookup("S")
	if !has {
		return ExternalLink{}, false
	}
	resolvedType, err := resolveOpt(parser, actionType)
	if err != nil {
		return none(err)
	}
	if name, isName := resolvedType.(Name); !isName || name.Value != "URI" {
		return ExternalLink{}, false
	}

	uriValue, err := resolveOptValue(parser, action, "URI")
	if err != nil {
		return none(err)
	}
	var uriBytes []byte
	switch uri := uriValue.(type) {
	case String:
		uriBytes = []byte(UnescapeString(uri.Value))
	case HexString:
		// The address is charged before it is decoded.
		if err := parser.chargeCovered(len(uri.Value)); err != nil {
			return none(err)
		}
		uriBytes, _ = phpHex2Bin(uri.Value)
		if uriBytes == nil {
			return ExternalLink{}, false
		}
	default:
		return ExternalLink{}, false
	}
	// The links hold their URI for the output, as they hold the bytes of the page.
	if err := parser.chargeLinkBytes(len(uriBytes)); err != nil {
		return none(err)
	}
	uri := string(uriBytes)

	rectValue, err := resolveOptValue(parser, annot, "Rect")
	if err != nil {
		return none(err)
	}
	rectArray, isArr := rectValue.(*Array)
	if !isArr || len(rectArray.Items) != 4 {
		return ExternalLink{}, false
	}
	rect, err := rectangleFromResolved(rectValue, parser)
	if err != nil {
		return none(err)
	}
	if rect.Width() == 0 || rect.Height() == 0 {
		return ExternalLink{}, false
	}

	bbox, hasBox, err := pg.Boundary(box, true)
	if err != nil {
		return none(err)
	}
	if !hasBox {
		return ExternalLink{}, false
	}
	rotation, err := pg.Rotation()
	if err != nil {
		return none(err)
	}

	gs := NewGraphicsState()
	gs.Translate(-bbox.LLX, -bbox.LLY)
	gs.Rotate(bbox.LLX, bbox.LLY, -float64(rotation))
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
	normalizedRect := NewRectangle(ll.X, ll.Y, ur.X, ur.Y)

	// Quad points come in groups of eight. Any other number leaves the link without them; a
	// value that is not a number, or a /QuadPoints that cannot be read, drops the link.
	var normalizedQuadPoints []float64
	if quadPointsValue, has := annot.Lookup("QuadPoints"); has {
		quadPoints, err := resolveOpt(parser, quadPointsValue)
		if err != nil {
			return none(err)
		}
		if qpArray, isArr := quadPoints.(*Array); isArr && len(qpArray.Items)%8 == 0 {
			normalizedQuadPoints = []float64{}
			for i := 0; i+1 < len(qpArray.Items); i += 2 {
				x, err := resolveOpt(parser, qpArray.Items[i])
				if err != nil {
					return none(err)
				}
				y, err := resolveOpt(parser, qpArray.Items[i+1])
				if err != nil {
					return none(err)
				}
				xFloat, errX := asF64(x)
				yFloat, errY := asF64(y)
				if errX != nil || errY != nil {
					return ExternalLink{}, false
				}
				point := gs.ToUserSpace(Vector{X: xFloat, Y: yFloat})
				if err := parser.chargeLinkValue(); err != nil {
					return none(err)
				}
				if err := parser.chargeLinkValue(); err != nil {
					return none(err)
				}
				normalizedQuadPoints = append(normalizedQuadPoints, point.X, point.Y)
			}
		}
	}

	// The entries FPDI does not carry over are removed, then the rest is flattened. The dictionary
	// is gone over for that, entry by entry.
	if err := parser.chargeCovered(4 * len(annot.Entries)); err != nil {
		return none(err)
	}
	extra := annot.Clone()
	for _, drop := range []string{
		"P", "NM", "AP", "AS", "Type", "Subtype", "Rect", "A",
		"QuadPoints", "Rotate", "M", "StructParent", "OC",
	} {
		extra.Delete(drop)
	}
	flattened, err := parser.Flatten(extra)
	if err != nil {
		return none(err)
	}
	flatDict, isDict := flattened.(*Dictionary)
	if !isDict {
		return ExternalLink{}, false
	}
	// The links hold their strings for the output too.
	if err := parser.chargeLinkBytes(stringBytesIn(flatDict)); err != nil {
		return none(err)
	}

	return ExternalLink{
		Rect:       normalizedRect,
		QuadPoints: normalizedQuadPoints,
		URI:        uri,
		Extra:      flatDict,
	}, true
}

// resolveOpt resolves a reference or embedded object, or gives the error it failed with.
func resolveOpt(parser *Parser, value Value) (Value, error) {
	return parser.resolveNode(value)
}

// stringBytesIn is the number of bytes of strings a dictionary holds, literal and hexadecimal
// ones, at any depth.
func stringBytesIn(dict *Dictionary) int {
	total := 0
	for _, entry := range dict.Entries {
		total += stringBytesOf(entry.Value)
	}
	return total
}

func stringBytesOf(value Value) int {
	switch v := value.(type) {
	case String:
		return len(v.Value)
	case HexString:
		return len(v.Value)
	case *Array:
		total := 0
		for _, item := range v.Items {
			total += stringBytesOf(item)
		}
		return total
	case *Dictionary:
		return stringBytesIn(v)
	case *IndirectObject:
		return stringBytesOf(v.Value)
	}
	return 0
}

// resolveOptValue resolves the entry `key` of dict, or gives an error when it is missing or
// cannot be read.
func resolveOptValue(parser *Parser, dict *Dictionary, key string) (Value, error) {
	value, has := dict.Lookup(key)
	if !has {
		return nil, errNoSuchEntry
	}
	return parser.resolveNode(value)
}

var errNoSuchEntry = errors.New("pdfmerge: no such entry")

// isFilterError reports a stream that could not be decoded, or that names no filter this port has.
func isFilterError(err error) bool {
	return errors.Is(err, ErrFilterDecode) || errors.Is(err, ErrUnsupportedFilter)
}

// phpHex2Bin is PHP's hex2bin(): an even number of hexadecimal digits, nothing else.
func phpHex2Bin(hex string) ([]byte, bool) {
	if len(hex)%2 != 0 {
		return nil, false
	}
	out := make([]byte, 0, len(hex)/2)
	for i := 0; i+1 < len(hex); i += 2 {
		hi, ok1 := fromHexDigit(hex[i])
		lo, ok2 := fromHexDigit(hex[i+1])
		if !ok1 || !ok2 {
			return nil, false
		}
		out = append(out, hi<<4|lo)
	}
	return out, true
}

// nodeKids returns the kids of a page tree node and whether PHP treats the node as a leaf: with
// the leaf shortcut on, a node whose /Count is an integer equal to the number of its kids.
func nodeKids(parser *Parser, dict *Dictionary, leafShortcut bool) (*Array, bool, error) {
	arrayExpected := func() error { return typeError("array value expected") }
	kidsValue, has := dict.Lookup("Kids")
	if !has {
		return nil, false, arrayExpected()
	}
	kids, err := parser.resolveNode(kidsValue)
	if err != nil {
		return nil, false, err
	}
	items, isArr := kids.(*Array)
	if !isArr {
		return nil, false, arrayExpected()
	}
	isLeaf := false
	if leafShortcut {
		if countValue, has := dict.Lookup("Count"); has {
			count, err := parser.resolveNode(countValue)
			if err != nil {
				return nil, false, err
			}
			if n, isInt := count.(Integer); isInt && n.Value >= 0 && n.Value == int64(len(items.Items)) {
				isLeaf = true
			}
		}
	}
	return items, isLeaf, nil
}

// Reader reads pages, dimensions, rotations, content streams, and links from a parsed PDF.
//
// PHP equivalent: setasign\Fpdi\PdfReader\PdfReader.
type Reader struct {
	parser        *Parser
	pageCount     int
	pageCountRead bool
	pages         []pageEntry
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

// pagesDict is the /Pages dictionary the catalog names, and the number of the object holding it
// (-1 for a page tree written inline, which has no object of its own).
func (r *Reader) pagesDict() (int, *Dictionary, error) {
	catalog, err := r.parser.Catalog()
	if err != nil {
		return 0, nil, err
	}
	pagesValue, has := catalog.Lookup("Pages")
	if !has {
		return 0, nil, typeError("dictionary value expected")
	}
	owner, resolved, err := r.parser.followOwner(pagesValue, make(map[int]bool))
	if err != nil {
		return 0, nil, err
	}
	if owner != nil {
		dict, err := dictionaryOf(owner)
		if err != nil {
			return 0, nil, err
		}
		return owner.ObjectNumber, dict, nil
	}
	// A catalog with the page tree written inline has no object of its own.
	dict, isDict := resolved.(*Dictionary)
	if !isDict {
		return 0, nil, typeError("dictionary value expected")
	}
	return -1, dict, nil
}

// PageCount returns the number of pages in the document as its /Pages dictionary declares it.
//
// FPDI returns the /Count value as it is, an integer or a real, and only compares page numbers
// with it. A real counts as its whole part; one too large for that, or not finite, leaves every
// page of the tree reachable, which is what the largest integer stands for here.
//
// PHP equivalent: setasign\Fpdi\PdfReader\PdfReader::getPageCount().
func (r *Reader) PageCount() (int, error) {
	if r.pageCountRead {
		return r.pageCount, nil
	}
	_, pagesDict, err := r.pagesDict()
	if err != nil {
		return 0, err
	}
	countValue, has := pagesDict.Lookup("Count")
	if !has {
		return 0, typeError("numeric value expected")
	}
	resolved, err := r.parser.resolveNode(countValue)
	if err != nil {
		return 0, err
	}
	var count int
	switch value := resolved.(type) {
	case Integer:
		if value.Value > 0 {
			count = int(min(value.Value, int64(maxInt)))
		}
	case Real:
		whole := math.Trunc(value.Value)
		switch {
		case whole < 1:
			count = 0
		case whole >= float64(maxInt):
			count = maxInt
		default:
			count = int(whole)
		}
	default:
		return 0, typeError("numeric value expected")
	}
	r.pageCount = count
	r.pageCountRead = true
	return count, nil
}

// Page returns the 1-based page from the document.
// PHP equivalent: setasign\Fpdi\PdfReader\PdfReader::getPage().
func (r *Reader) Page(pageNumber int) (*Page, error) {
	count, err := r.PageCount()
	if err != nil {
		return nil, err
	}
	if pageNumber < 1 || pageNumber > count {
		return nil, fmt.Errorf("%w: page number \"%d\" out of available page range (1 - %d)", ErrPageOutOfRange, pageNumber, count)
	}
	if err := r.readAllPages(); err != nil {
		return nil, err
	}
	if pageNumber-1 >= len(r.pages) {
		return nil, fmt.Errorf("%w: page %d not found in the page tree", ErrPageNotFound, pageNumber)
	}
	entry := r.pages[pageNumber-1]
	object := entry.object
	if object == nil {
		object, err = r.parser.objectRC(entry.reference)
		if err != nil {
			return nil, err
		}
	}
	object, err = r.pageBelow(object, pageNumber)
	if err != nil {
		return nil, err
	}
	return newPage(object, r.parser), nil
}

// pageBelow resolves an entry of the page list that may name a /Pages node: PHP then takes the
// first page below it, and when a node on the way has no kids, it reads every page object in
// the tree instead (PdfReader::getPage).
func (r *Reader) pageBelow(entry *IndirectObject, pageNumber int) (*IndirectObject, error) {
	page, err := resolvedPageObject(r.parser, entry)
	if err != nil {
		return nil, err
	}
	dict, err := dictionaryOf(page)
	if err != nil {
		return nil, err
	}
	if !isPagesNode(dict) {
		return entry, nil
	}

	// The kids of this node are resolved; those of the nodes below are not, so a node with an
	// indirect /Kids is an error.
	kids, _, err := nodeKids(r.parser, dict, false)
	if err != nil {
		return nil, err
	}
	visited := map[int]bool{page.ObjectNumber: true}
	// The nodes met beyond the free ones are steps of a chain.
	nodes := int64(0)
	for {
		// A node without kids makes PHP read every page object in the tree.
		if len(kids.Items) == 0 {
			return r.firstPageOfEveryNode(pageNumber)
		}
		number, err := asObjectNumber(kids.Items[0])
		if err != nil {
			return nil, err
		}
		if visited[number] {
			return nil, fmt.Errorf("%w: recursive pages dictionary detected", ErrCyclicPageTree)
		}
		visited[number] = true
		object, err := r.parser.objectRC(number)
		if err != nil {
			return nil, err
		}
		dict, err := dictionaryOf(object)
		if err != nil {
			return nil, err
		}
		nodes++
		if nodes > FreeChainNodes {
			if err := r.parser.chargeChainStep(); err != nil {
				return nil, err
			}
		}
		if !isPagesNode(dict) {
			return object, nil
		}
		kidsValue, has := dict.Lookup("Kids")
		if !has {
			return nil, typeError("array value expected")
		}
		if inline, isArr := kidsValue.(*Array); isArr {
			kids = inline
		} else {
			return nil, typeError("array value expected")
		}
	}
}

// asObjectNumber is the object number a /Kids entry names.
func asObjectNumber(value Value) (int, error) {
	if ref, isRef := value.(IndirectRef); isRef {
		return ref.ObjectNumber, nil
	}
	return 0, typeError("indirect object reference expected")
}

// firstPageOfEveryNode is PHP's way out of a /Pages node without kids: the page of that number,
// once every page object in the tree has been read (PdfReaderException::KIDS_EMPTY).
func (r *Reader) firstPageOfEveryNode(pageNumber int) (*IndirectObject, error) {
	pages, err := r.allPagesExhaustive()
	if err != nil {
		return nil, err
	}
	r.pages, r.pagesLoaded = pages, true
	if pageNumber-1 < len(pages) {
		if object := pages[pageNumber-1].object; object != nil {
			return object, nil
		}
	}
	return nil, fmt.Errorf("%w: page %d not found in the page tree", ErrPageNotFound, pageNumber)
}

// readAllPages collects the entries of the page list (PdfReader::readPages in PHP).
func (r *Reader) readAllPages() error {
	if r.pagesLoaded {
		return nil
	}
	root, pagesDict, err := r.pagesDict()
	if err != nil {
		return err
	}
	visited := make(map[int]bool)
	if root >= 0 {
		visited[root] = true
	}
	collected, err := r.walkKids(pagesDict, true, visited)
	if err != nil {
		return err
	}
	r.pages, r.pagesLoaded = collected, true
	return nil
}

// allPagesExhaustive returns every page object below the root, whatever its nodes declare
// (PHP's readPages(true)).
func (r *Reader) allPagesExhaustive() ([]pageEntry, error) {
	root, pagesDict, err := r.pagesDict()
	if err != nil {
		return nil, err
	}
	visited := make(map[int]bool)
	if root >= 0 {
		visited[root] = true
	}
	return r.walkKids(pagesDict, false, visited)
}

// walkKids walks the page tree from root without nesting a call per level.
//
// With the leaf shortcut, a node whose /Count equals its number of kids is a leaf and its entries
// are taken as they are, read when a page is asked for. Every other node has each entry read, so
// that a cycle is caught.
func (r *Reader) walkKids(root *Dictionary, leafShortcut bool, visited map[int]bool) ([]pageEntry, error) {
	maxPages := r.parser.limits.MaxPageCount
	tooMany := func() error {
		return fmt.Errorf("%w: page tree holds more pages than the maximum (%d)", ErrObjectCountExceeded, maxPages)
	}
	if _, err := r.PageCount(); err != nil {
		return nil, err
	}
	type node struct {
		kids   *Array
		isLeaf bool
		next   int
	}
	kids, isLeaf, err := nodeKids(r.parser, root, leafShortcut)
	if err != nil {
		return nil, err
	}
	stack := []node{{kids: kids, isLeaf: isLeaf}}
	collected := []pageEntry{}
	// The nodes met beyond the free ones are steps of a chain.
	nodes := int64(0)
	for len(stack) > 0 {
		current := &stack[len(stack)-1]
		// A node whose kids are all visited is done.
		if current.next >= len(current.kids.Items) {
			stack = stack[:len(stack)-1]
			continue
		}
		reference := current.kids.Items[current.next]
		current.next++
		number, err := asObjectNumber(reference)
		if err != nil {
			return nil, err
		}
		if current.isLeaf {
			if len(collected) >= maxPages {
				return nil, tooMany()
			}
			collected = append(collected, pageEntry{reference: number})
			continue
		}
		if visited[number] {
			return nil, fmt.Errorf("%w: recursive pages dictionary detected", ErrCyclicPageTree)
		}
		visited[number] = true
		object, err := r.parser.objectRC(number)
		if err != nil {
			return nil, err
		}
		dict, isDict := object.Value.(*Dictionary)
		if !isDict {
			// PHP asks for the object's /Type, which takes a dictionary.
			return nil, typeError("dictionary value expected")
		}
		nodes++
		if nodes > FreeChainNodes {
			if err := r.parser.chargeChainStep(); err != nil {
				return nil, err
			}
		}
		if isPagesNode(dict) {
			kids, isLeaf, err := nodeKids(r.parser, dict, leafShortcut)
			if err != nil {
				return nil, err
			}
			stack = append(stack, node{kids: kids, isLeaf: isLeaf})
		} else {
			if len(collected) >= maxPages {
				return nil, tooMany()
			}
			collected = append(collected, pageEntry{object: object})
		}
		// PHP stops reading a node's kids once it has the declared number of pages. A count that
		// is no integer, or lies outside what a page list can hold, never matches.
		if len(collected) == r.pageCount {
			stack = stack[:len(stack)-1]
		}
	}
	return collected, nil
}
