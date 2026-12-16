package laravelpdfmerge

import (
	"context"
	"fmt"
	"io"
	"slices"

	laravel "go.laravel.com"
	"go.laravel.com/web"

	"github.com/bowerbird-si/laravel-go-pdf-merge"
)

// Package installs the PDF merger service in a Laravel for Go application.
// Its zero value installs [DefaultConfig].
//
// PHP equivalent: Webklex\PDFMerger\Providers\PDFMergerServiceProvider.
type Package struct {
	configure []func(*Config)
}

var _ laravel.Package = (*Package)(nil)

// New creates a Laravel package for PDF merging. Callbacks amend [DefaultConfig]
// in order when the application boots.
func New(configure ...func(*Config)) *Package {
	return &Package{configure: slices.Clone(configure)}
}

type serviceKey struct{}

// Register validates and installs the PDF merger [Service] on the Laravel application.
func (p *Package) Register(app *laravel.Registrar) error {
	if p == nil {
		return fmt.Errorf("laravelpdfmerge: %w: nil package", pdfmerge.ErrInvalidOption)
	}
	cfg := DefaultConfig()
	for _, change := range p.configure {
		if change != nil {
			change(&cfg)
		}
	}
	if err := cfg.Validate(); err != nil {
		return fmt.Errorf("laravelpdfmerge: %w", err)
	}

	svc := Service{config: cfg}
	app.Services(svc)
	app.Middleware(func(m *laravel.Middleware) {
		m.Global.Prepend(web.MiddlewareFunc(func(r *web.Request, next web.Next) *web.Response {
			return next(r.WithContext(context.WithValue(r.Context(), serviceKey{}, svc)))
		}))
	})
	return nil
}

// Service creates fresh, request-local [*Merger] and [*pdfmerge.Document] instances
// using the application's configured [Config] defaults. Obtain one with [From].
//
// PHP equivalent: Webklex\PDFMerger\Facades\PDFMergerFacade.
type Service struct {
	config Config
}

// NewService constructs a standalone [Service] outside a booted Laravel application.
func NewService(cfg Config) (*Service, error) {
	if err := cfg.Validate(); err != nil {
		return nil, err
	}
	return &Service{config: cfg.Clone()}, nil
}

// From returns the PDF merger [Service] for r's application. It falls back to
// [DefaultConfig] if the application did not register [Package] or r is nil.
func From(r *web.Request) *Service {
	if r != nil && r.Request != nil {
		if svc, ok := r.Context().Value(serviceKey{}).(Service); ok {
			return &svc
		}
	}
	return &Service{config: DefaultConfig()}
}

// ConfigFrom returns a copy of the active [Config] for r.
func ConfigFrom(r *web.Request) Config {
	return From(r).config.Clone()
}

// Init creates a fresh, independent [*Merger] configured with the service's defaults.
//
// PHP equivalent: PDFMergerFacade::init().
func (s *Service) Init(opts ...pdfmerge.Option) (*Merger, error) {
	return s.NewMerger(opts...)
}

// NewMerger creates a fresh, independent [*Merger] configured with the service's defaults
// plus any per-call option overrides.
func (s *Service) NewMerger(opts ...pdfmerge.Option) (*Merger, error) {
	core, err := pdfmerge.NewMerger(s.config.coreOptions(opts)...)
	if err != nil {
		return nil, err
	}
	if s.config.DefaultFileName != "" {
		core.SetFileName(s.config.DefaultFileName)
	}
	return &Merger{
		core:   core,
		config: s.config.Clone(),
	}, nil
}

// NewDocument creates a fresh FPDI [*pdfmerge.Document] configured with the service's defaults.
func (s *Service) NewDocument(opts ...pdfmerge.Option) (*pdfmerge.Document, error) {
	return pdfmerge.NewDocument(s.config.coreOptions(opts)...)
}

// ParseBytes parses raw PDF bytes with the service's configured security limits.
func (s *Service) ParseBytes(data []byte, opts ...pdfmerge.Option) (*pdfmerge.Parser, error) {
	return pdfmerge.ParseBytes(data, s.config.coreOptions(opts)...)
}

// ParseReader parses a PDF from r with the service's configured security limits.
func (s *Service) ParseReader(r io.Reader, opts ...pdfmerge.Option) (*pdfmerge.Parser, error) {
	return pdfmerge.ParseReader(r, s.config.coreOptions(opts)...)
}

// ParseFile parses a PDF file on disk with the service's configured security limits.
// Applications must validate and confine untrusted file paths before calling ParseFile.
func (s *Service) ParseFile(path string, opts ...pdfmerge.Option) (*pdfmerge.Parser, error) {
	return pdfmerge.ParseFile(path, s.config.coreOptions(opts)...)
}
