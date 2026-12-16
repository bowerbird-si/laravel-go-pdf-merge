package laravelpdfmerge_test

import (
	"bytes"
	"errors"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	laravel "go.laravel.com"
	"go.laravel.com/config"
	"go.laravel.com/laraveltest"
	"go.laravel.com/routing"
	"go.laravel.com/storage"
	"go.laravel.com/web"

	"github.com/bowerbird-si/laravel-go-pdf-merge"
	"github.com/bowerbird-si/laravel-go-pdf-merge/laravelpdfmerge"
)

func makeSamplePDF(t *testing.T, pages int) []byte {
	t.Helper()
	doc, err := pdfmerge.NewDocument()
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < pages; i++ {
		if err := doc.AddPage(pdfmerge.OrientationPortrait, pdfmerge.PageSizeA4, 0); err != nil {
			t.Fatal(err)
		}
	}
	out, err := doc.Output()
	if err != nil {
		t.Fatal(err)
	}
	return out
}

type mergeUploadForm struct {
	First  *web.Upload `json:"first"`
	Second *web.Upload `json:"second"`
}

func TestPackageRegistrationHTTPResponsesUploadAndStorage(t *testing.T) {
	pdfA := makeSamplePDF(t, 1)
	pdfB := makeSamplePDF(t, 2)
	diskRoot := t.TempDir()

	cfg := laraveltest.Config()
	if cfg.Filesystems.Disks == nil {
		cfg.Filesystems.Disks = make(map[string]config.Disk)
	}
	cfg.Filesystems.Disks["pdfs"] = config.LocalDisk{
		Root: diskRoot,
	}

	app, err := laravel.New(laravel.Options{
		Config: cfg,
		Packages: []laravel.Package{
			laravelpdfmerge.New(func(c *laravelpdfmerge.Config) {
				c.DefaultFileName = "bundle.pdf"
				c.Disk = "pdfs"
				c.Limits.MaxInputBytes = 4 * 1024 * 1024
			}),
		},
		Routes: laravel.Routes{
			Bare: func(router *routing.Router, _ *config.Config) {
				router.Get("/merge/download", func(r *web.Request) *web.Response {
					active := laravelpdfmerge.ConfigFrom(r)
					if active.DefaultFileName != "bundle.pdf" {
						return web.Text("bad config").WithStatus(http.StatusInternalServerError)
					}
					merger, err := laravelpdfmerge.From(r).Init()
					if err != nil {
						return web.Text(err.Error()).WithStatus(http.StatusInternalServerError)
					}
					if err := merger.AddBytes(pdfA, pdfmerge.AllPages(), pdfmerge.OrientationAuto); err != nil {
						return web.Text(err.Error()).WithStatus(http.StatusBadRequest)
					}
					if err := merger.AddBytes(pdfB, pdfmerge.Pages(1, 2), pdfmerge.OrientationAuto); err != nil {
						return web.Text(err.Error()).WithStatus(http.StatusBadRequest)
					}
					if err := merger.Merge(); err != nil {
						return web.Text(err.Error()).WithStatus(http.StatusUnprocessableEntity)
					}
					resp, err := merger.Download()
					if err != nil {
						return web.Text(err.Error()).WithStatus(http.StatusInternalServerError)
					}
					return resp
				})

				router.Get("/merge/stream", func(r *web.Request) *web.Response {
					merger, err := laravelpdfmerge.From(r).Init()
					if err != nil {
						return web.Text(err.Error()).WithStatus(http.StatusInternalServerError)
					}
					if err := merger.AddBytes(pdfA, pdfmerge.AllPages(), pdfmerge.OrientationAuto); err != nil {
						return web.Text(err.Error()).WithStatus(http.StatusBadRequest)
					}
					if err := merger.DuplexMerge(); err != nil {
						return web.Text(err.Error()).WithStatus(http.StatusUnprocessableEntity)
					}
					resp, err := merger.Stream("inline-view.pdf")
					if err != nil {
						return web.Text(err.Error()).WithStatus(http.StatusInternalServerError)
					}
					return resp
				})

				router.Post("/merge/upload", func(r *web.Request) *web.Response {
					form, err := r.Bind[mergeUploadForm]()
					if err != nil {
						return web.Text(err.Error()).WithStatus(http.StatusBadRequest)
					}
					merger, err := laravelpdfmerge.From(r).Init()
					if err != nil {
						return web.Text(err.Error()).WithStatus(http.StatusInternalServerError)
					}
					if err := merger.AddUpload(form.First, pdfmerge.AllPages(), pdfmerge.OrientationAuto); err != nil {
						return web.Text(err.Error()).WithStatus(http.StatusUnprocessableEntity)
					}
					if err := merger.AddUpload(form.Second, pdfmerge.Pages(2), pdfmerge.OrientationAuto); err != nil {
						return web.Text(err.Error()).WithStatus(http.StatusUnprocessableEntity)
					}
					if err := merger.Merge(); err != nil {
						return web.Text(err.Error()).WithStatus(http.StatusUnprocessableEntity)
					}
					if err := merger.SaveContext(r.Context(), "merged/uploaded.pdf", ""); err != nil {
						return web.Text(err.Error()).WithStatus(http.StatusInternalServerError)
					}
					disk := storage.From(r.Context()).Disk("pdfs")
					if err := merger.SaveToDisk(r.Context(), disk, "merged/direct.pdf"); err != nil {
						return web.Text(err.Error()).WithStatus(http.StatusInternalServerError)
					}
					return web.Text("saved")
				})
			},
		},
	})
	if err != nil {
		t.Fatalf("laravel.New failed: %v", err)
	}
	t.Cleanup(func() {
		if err := app.Close(); err != nil {
			t.Error(err)
		}
	})

	// Test Download endpoint.
	rec := httptest.NewRecorder()
	app.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/merge/download", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("download status = %d, want 200 (body=%q)", rec.Code, rec.Body.String())
	}
	if ct := rec.Header().Get("Content-Type"); ct != "application/pdf" {
		t.Fatalf("Content-Type = %q, want application/pdf", ct)
	}
	if cd := rec.Header().Get("Content-Disposition"); cd != `attachment; filename="bundle.pdf"` {
		t.Fatalf("Content-Disposition = %q", cd)
	}
	p, err := pdfmerge.ParseBytes(rec.Body.Bytes())
	if err != nil {
		t.Fatalf("ParseBytes download body failed: %v", err)
	}
	r, err := pdfmerge.NewReader(p)
	if err != nil {
		t.Fatal(err)
	}
	if cnt, err := r.PageCount(); err != nil || cnt != 3 {
		t.Fatalf("download page count = (%d, %v), want 3", cnt, err)
	}

	// Test Stream endpoint (duplex padded 1 page -> 2 pages).
	rec2 := httptest.NewRecorder()
	app.ServeHTTP(rec2, httptest.NewRequest(http.MethodGet, "/merge/stream", nil))
	if rec2.Code != http.StatusOK {
		t.Fatalf("stream status = %d, want 200", rec2.Code)
	}
	if cd := rec2.Header().Get("Content-Disposition"); cd != `inline; filename="inline-view.pdf"` {
		t.Fatalf("stream Content-Disposition = %q", cd)
	}
	if cc := rec2.Header().Get("Cache-Control"); !strings.Contains(cc, "must-revalidate") {
		t.Fatalf("stream Cache-Control = %q", cc)
	}
	p2, err := pdfmerge.ParseBytes(rec2.Body.Bytes())
	if err != nil {
		t.Fatalf("ParseBytes stream body failed: %v", err)
	}
	r2, err := pdfmerge.NewReader(p2)
	if err != nil {
		t.Fatal(err)
	}
	if cnt, err := r2.PageCount(); err != nil || cnt != 2 {
		t.Fatalf("stream duplex page count = (%d, %v), want 2", cnt, err)
	}

	// Test multipart upload + SaveContext + SaveToDisk.
	var body bytes.Buffer
	mw := multipart.NewWriter(&body)
	fw1, err := mw.CreateFormFile("first", "one.pdf")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := fw1.Write(pdfA); err != nil {
		t.Fatal(err)
	}
	fw2, err := mw.CreateFormFile("second", "two.pdf")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := fw2.Write(pdfB); err != nil {
		t.Fatal(err)
	}
	if err := mw.Close(); err != nil {
		t.Fatal(err)
	}

	req := httptest.NewRequest(http.MethodPost, "/merge/upload", &body)
	req.Header.Set("Content-Type", mw.FormDataContentType())
	rec3 := httptest.NewRecorder()
	app.ServeHTTP(rec3, req)
	if rec3.Code != http.StatusOK || rec3.Body.String() != "saved" {
		t.Fatalf("/merge/upload: status=%d body=%q", rec3.Code, rec3.Body.String())
	}

	for _, rel := range []string{"merged/uploaded.pdf", "merged/direct.pdf"} {
		savedBytes, err := os.ReadFile(filepath.Join(diskRoot, rel))
		if err != nil {
			t.Fatalf("read %s: %v", rel, err)
		}
		sp, err := pdfmerge.ParseBytes(savedBytes)
		if err != nil {
			t.Fatalf("parse %s: %v", rel, err)
		}
		sr, err := pdfmerge.NewReader(sp)
		if err != nil {
			t.Fatal(err)
		}
		if cnt, err := sr.PageCount(); err != nil || cnt != 2 {
			t.Fatalf("%s page count = (%d, %v), want 2", rel, cnt, err)
		}
	}
}

func TestFilenameHeaderInjectionRejectedAndUnicodeEncoded(t *testing.T) {
	svc, err := laravelpdfmerge.NewService(laravelpdfmerge.DefaultConfig())
	if err != nil {
		t.Fatal(err)
	}
	m, err := svc.Init()
	if err != nil {
		t.Fatal(err)
	}
	if err := m.AddBytes(makeSamplePDF(t, 1), pdfmerge.AllPages(), pdfmerge.OrientationAuto); err != nil {
		t.Fatal(err)
	}
	if err := m.Merge(); err != nil {
		t.Fatal(err)
	}

	if _, err := m.Download("bad\r\nX-Injected: 1.pdf"); !errors.Is(err, pdfmerge.ErrInvalidOption) {
		t.Fatalf("expected ErrInvalidOption on CRLF filename, got %v", err)
	}
	resp, err := m.Download("résumé 2026.pdf")
	if err != nil {
		t.Fatalf("unicode filename failed: %v", err)
	}
	cd := resp.Header.Get("Content-Disposition")
	if !strings.Contains(cd, "filename*=UTF-8''") {
		t.Fatalf("expected RFC 5987 filename* in %q", cd)
	}
}

func TestConfigValidationAndNilGuards(t *testing.T) {
	var nilPkg *laravelpdfmerge.Package
	if err := nilPkg.Register(nil); !errors.Is(err, pdfmerge.ErrInvalidOption) {
		t.Fatalf("nil Package.Register got %v, want ErrInvalidOption", err)
	}

	bad := laravelpdfmerge.DefaultConfig()
	bad.DefaultFileName = "evil\n.pdf"
	if err := bad.Validate(); !errors.Is(err, pdfmerge.ErrInvalidOption) {
		t.Fatalf("invalid DefaultFileName got %v", err)
	}

	// Fallback From(nil) uses DefaultConfig.
	if cfg := laravelpdfmerge.ConfigFrom(nil); cfg.DefaultFileName != "undefined.pdf" {
		t.Fatalf("ConfigFrom(nil) = %q, want undefined.pdf", cfg.DefaultFileName)
	}

	svc, err := laravelpdfmerge.NewService(laravelpdfmerge.DefaultConfig())
	if err != nil {
		t.Fatal(err)
	}
	m, err := svc.Init()
	if err != nil {
		t.Fatal(err)
	}
	if err := m.AddUpload(nil, pdfmerge.AllPages(), pdfmerge.OrientationAuto); !errors.Is(err, pdfmerge.ErrFileNotFound) {
		t.Fatalf("nil upload got %v, want ErrFileNotFound", err)
	}
}
