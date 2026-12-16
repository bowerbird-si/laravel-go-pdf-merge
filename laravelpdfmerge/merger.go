package laravelpdfmerge

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"go.laravel.com/storage"
	"go.laravel.com/web"

	"github.com/bowerbird-si/laravel-go-pdf-merge"
)

// Merger wraps [*pdfmerge.Merger] with Laravel HTTP response helpers, multipart upload
// intake, and go.laravel.com/storage disk output.
//
// PHP equivalent: Webklex\PDFMerger\PDFMerger.
type Merger struct {
	core   *pdfmerge.Merger
	config Config
}

// Init resets the merger with a fresh internal document and clears queued inputs.
//
// PHP equivalent: Webklex\PDFMerger\PDFMerger::init().
func (m *Merger) Init() (*Merger, error) {
	if _, err := m.core.Init(); err != nil {
		return nil, err
	}
	return m, nil
}

// Core returns the underlying framework-free [*pdfmerge.Merger].
func (m *Merger) Core() *pdfmerge.Merger {
	return m.core
}

// Document returns the underlying FPDI [*pdfmerge.Document].
func (m *Merger) Document() *pdfmerge.Document {
	return m.core.Document()
}

// SetFileName sets the output filename used by [Merger.Save], [Merger.Stream], and [Merger.Download].
//
// PHP equivalent: Webklex\PDFMerger\PDFMerger::setFileName().
func (m *Merger) SetFileName(name string) *Merger {
	m.core.SetFileName(name)
	return m
}

// FileName returns the configured output filename.
func (m *Merger) FileName() string {
	return m.core.FileName()
}

// AddPDF queues a PDF file on disk for merging.
// Applications must validate and confine untrusted file paths before calling AddPDF.
//
// PHP equivalent: Webklex\PDFMerger\PDFMerger::addPDF().
func (m *Merger) AddPDF(filePath string, pages pdfmerge.PageSelection, orientation pdfmerge.Orientation) error {
	return m.core.AddPDF(filePath, pages, orientation)
}

// AddBytes queues raw PDF bytes in memory for merging.
//
// PHP equivalent: Webklex\PDFMerger\PDFMerger::addString().
func (m *Merger) AddBytes(data []byte, pages pdfmerge.PageSelection, orientation pdfmerge.Orientation) error {
	return m.core.AddBytes(data, pages, orientation)
}

// AddString queues raw PDF bytes supplied as a string in memory for merging.
//
// PHP equivalent: Webklex\PDFMerger\PDFMerger::addString().
func (m *Merger) AddString(data string, pages pdfmerge.PageSelection, orientation pdfmerge.Orientation) error {
	return m.core.AddString(data, pages, orientation)
}

// AddReader reads a PDF from r and queues it for merging.
func (m *Merger) AddReader(r io.Reader, pages pdfmerge.PageSelection, orientation pdfmerge.Orientation) error {
	return m.core.AddReader(r, pages, orientation)
}

// AddUpload safely opens a Laravel multipart [*web.Upload] (refusing symlinks and non-regular
// files) and queues its bytes for merging.
func (m *Merger) AddUpload(upload *web.Upload, pages pdfmerge.PageSelection, orientation pdfmerge.Orientation) error {
	file, err := openUpload(upload)
	if err != nil {
		return err
	}
	defer func() { _ = file.Close() }()

	if m.config.Limits.MaxInputBytes > 0 {
		if st, statErr := file.Stat(); statErr == nil && st.Size() > m.config.Limits.MaxInputBytes {
			return fmt.Errorf("%w: upload exceeds %d bytes", pdfmerge.ErrInputSizeExceeded, m.config.Limits.MaxInputBytes)
		}
	}
	return m.core.AddReader(file, pages, orientation)
}

// Merge merges all queued PDFs.
//
// PHP equivalent: Webklex\PDFMerger\PDFMerger::merge().
func (m *Merger) Merge(orientation ...pdfmerge.Orientation) error {
	return m.core.Merge(orientation...)
}

// DuplexMerge merges all queued PDFs, inserting blank pages where needed for duplex printing.
//
// PHP equivalent: Webklex\PDFMerger\PDFMerger::duplexMerge().
func (m *Merger) DuplexMerge(orientation ...pdfmerge.Orientation) error {
	return m.core.DuplexMerge(orientation...)
}

// Output returns the serialized merged PDF bytes.
//
// PHP equivalent: Webklex\PDFMerger\PDFMerger::output().
func (m *Merger) Output() ([]byte, error) {
	return m.core.Output()
}

// Save writes the merged PDF to filePath (or to [Merger.FileName] when omitted).
//
// PHP equivalent: Webklex\PDFMerger\PDFMerger::save().
func (m *Merger) Save(filePath ...string) error {
	return m.core.Save(filePath...)
}

// SaveToDisk writes the merged PDF bytes to a Laravel storage disk.
func (m *Merger) SaveToDisk(ctx context.Context, disk *storage.Disk, path string) error {
	if disk == nil {
		return fmt.Errorf("%w: storage disk is nil", pdfmerge.ErrInvalidOption)
	}
	data, err := m.Output()
	if err != nil {
		return err
	}
	return disk.Put(ctx, path, data)
}

// SaveContext writes the merged PDF to diskName (if non-empty), the configured default [Config.Disk],
// or the local filesystem.
func (m *Merger) SaveContext(ctx context.Context, path, diskName string) error {
	effectiveDisk := strings.TrimSpace(diskName)
	if effectiveDisk == "" {
		effectiveDisk = strings.TrimSpace(m.config.Disk)
	}
	if effectiveDisk != "" {
		disk := storage.From(ctx).Disk(effectiveDisk)
		return m.SaveToDisk(ctx, disk, path)
	}
	return m.Save(path)
}

// Stream returns an HTTP 200 inline [*web.Response] with Content-Type application/pdf
// and safe Content-Disposition headers.
//
// PHP equivalent: Webklex\PDFMerger\PDFMerger::stream().
func (m *Merger) Stream(filename ...string) (*web.Response, error) {
	name := m.resolveFileName(filename)
	disp, err := buildContentDisposition("inline", name)
	if err != nil {
		return nil, err
	}
	data, err := m.Output()
	if err != nil {
		return nil, err
	}
	hdr := http.Header{}
	hdr.Set("Content-Type", "application/pdf")
	hdr.Set("Content-Disposition", disp)
	hdr.Set("Cache-Control", "private, max-age=0, must-revalidate")
	hdr.Set("Pragma", "public")
	hdr.Set("Content-Length", strconv.Itoa(len(data)))
	return &web.Response{
		Status: http.StatusOK,
		Header: hdr,
		Body:   data,
	}, nil
}

// Download returns an HTTP 200 attachment [*web.Response] with Content-Type application/pdf,
// safe Content-Disposition, and Content-Length.
//
// PHP equivalent: Webklex\PDFMerger\PDFMerger::download().
func (m *Merger) Download(filename ...string) (*web.Response, error) {
	name := m.resolveFileName(filename)
	disp, err := buildContentDisposition("attachment", name)
	if err != nil {
		return nil, err
	}
	data, err := m.Output()
	if err != nil {
		return nil, err
	}
	hdr := http.Header{}
	hdr.Set("Content-Type", "application/pdf")
	hdr.Set("Content-Disposition", disp)
	hdr.Set("Content-Length", strconv.Itoa(len(data)))
	return &web.Response{
		Status: http.StatusOK,
		Header: hdr,
		Body:   data,
	}, nil
}

func (m *Merger) resolveFileName(override []string) string {
	if len(override) > 0 && override[0] != "" {
		return override[0]
	}
	if name := m.core.FileName(); name != "" {
		return name
	}
	return "undefined.pdf"
}

func buildContentDisposition(disposition, filename string) (string, error) {
	if strings.ContainsAny(filename, "\r\n\x00") {
		return "", fmt.Errorf("%w: filename contains control characters", pdfmerge.ErrInvalidOption)
	}
	base := filepath.Base(strings.ReplaceAll(filename, "\\", "/"))
	if base == "" || base == "." || base == "/" {
		base = "undefined.pdf"
	}

	isASCII := true
	for i := 0; i < len(base); i++ {
		if base[i] < 0x20 || base[i] > 0x7e {
			isASCII = false
			break
		}
	}
	if isASCII {
		escaped := strings.ReplaceAll(strings.ReplaceAll(base, `\`, `\\`), `"`, `\"`)
		return fmt.Sprintf(`%s; filename="%s"`, disposition, escaped), nil
	}

	// Provide safe ASCII fallback plus RFC 5987 UTF-8 filename* parameter.
	var fallback strings.Builder
	for i := 0; i < len(base); i++ {
		c := base[i]
		if c >= 0x20 && c <= 0x7e && c != '"' && c != '\\' && c != ';' {
			fallback.WriteByte(c)
		} else {
			fallback.WriteByte('_')
		}
	}
	encoded := strings.ReplaceAll(url.QueryEscape(base), "+", "%20")
	return fmt.Sprintf(`%s; filename="%s"; filename*=UTF-8''%s`, disposition, fallback.String(), encoded), nil
}

func openUpload(upload *web.Upload) (*os.File, error) {
	if upload == nil {
		return nil, fmt.Errorf("%w: nil upload", pdfmerge.ErrFileNotFound)
	}
	file, err := openUploadFile(upload.Path())
	if err != nil {
		return nil, fmt.Errorf("%w: open upload: %v", pdfmerge.ErrFileNotFound, err)
	}
	info, err := file.Stat()
	if err != nil {
		_ = file.Close()
		return nil, fmt.Errorf("%w: stat upload: %v", pdfmerge.ErrFileNotFound, err)
	}
	if !info.Mode().IsRegular() {
		_ = file.Close()
		return nil, fmt.Errorf("%w: upload is not a regular file", pdfmerge.ErrInvalidOption)
	}
	return file, nil
}
