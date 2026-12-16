# Cookbook

End-to-end recipes for merging PDFs with page ranges, duplex printing, overlays and stamps, and Laravel for Go uploads and storage disks.

## Recipe 1: Merge selected pages with duplex blank-page padding

**Goal:** Combine multiple documents into a print-ready packet where every source document begins on an odd-numbered front page.

```go
func buildDuplexPacket(coverPDF, appendixPDF []byte) ([]byte, error) {
	merger, err := pdfmerge.NewMerger()
	if err != nil {
		return nil, err
	}
	merger.Document().SetTitle("Quarterly Packet")
	merger.Document().SetAuthor("Operations")

	if err := merger.AddBytes(coverPDF, pdfmerge.AllPages(), pdfmerge.OrientationAuto); err != nil {
		return nil, err
	}
	sel, err := pdfmerge.ParsePageRange("1, 3-4")
	if err != nil {
		return nil, err
	}
	if err := merger.AddBytes(appendixPDF, sel, pdfmerge.OrientationPortrait); err != nil {
		return nil, err
	}
	if err := merger.DuplexMerge(); err != nil {
		return nil, err
	}
	return merger.Output()
}
```

**How it works and pitfalls:** `DuplexMerge` defaults its fallback orientation to `OrientationPortrait` (`"P"`), matching PHP's `duplexMerge('P')`. If a source PDF contributes an odd page count and leaves the running total odd, a blank page with the last imported page's dimensions is appended automatically. Always check `err` on `AddBytes` and `DuplexMerge` for `ErrInvalidPages`, `ErrPageOutOfRange`, or `ErrEncrypted`.

## Recipe 2: Overlay a letterhead or stamp onto every page

**Goal:** Import a one-page stamp PDF and draw it on top of every page of a multi-page base document while preserving external URI links.

```go
func applyStamp(basePDF, stampPDF []byte) ([]byte, error) {
	doc, err := pdfmerge.NewDocument(pdfmerge.WithUnit(pdfmerge.UnitPT))
	if err != nil {
		return nil, err
	}
	if _, err := doc.SetSourceBytes(stampPDF); err != nil {
		return nil, err
	}
	stampTpl, err := doc.ImportPage(1, pdfmerge.WithGroupXObject(true))
	if err != nil {
		return nil, err
	}

	pageCount, err := doc.SetSourceBytes(basePDF)
	if err != nil {
		return nil, err
	}
	for i := 1; i <= pageCount; i++ {
		pageTpl, err := doc.ImportPage(i,
			pdfmerge.WithPageBox(pdfmerge.CropBox),
			pdfmerge.WithImportExternalLinks(true),
		)
		if err != nil {
			return nil, err
		}
		if err := doc.AddPage(pdfmerge.OrientationPortrait, pdfmerge.PageSizeA4, 0); err != nil {
			return nil, err
		}
		if _, err := doc.UseTemplate(pageTpl, pdfmerge.WithAdjustPageSize(true)); err != nil {
			return nil, err
		}
		if _, err := doc.UseTemplate(stampTpl,
			pdfmerge.WithPosition(36, 36),
			pdfmerge.WithWidth(140),
		); err != nil {
			return nil, err
		}
	}
	return doc.Output()
}
```

**How it works and pitfalls:** Call `UseTemplate(pageTpl, WithAdjustPageSize(true))` first so the output page matches the base page's exact dimensions and orientation, then place `stampTpl` at coordinates relative to the top-left corner in the document's configured unit (`UnitPT` here). Calling `ImportPage` once for `stampPDF` reuses a single Form XObject across every page without duplicating bytes.

## Recipe 3: Create a reusable vector stamp with BeginTemplate

**Goal:** Draw a bordered box once inside a custom Form XObject template and reuse it on multiple pages without a font dependency.

```go
func addVectorBadge(basePDF []byte) ([]byte, error) {
	doc, err := pdfmerge.NewDocument(pdfmerge.WithUnit(pdfmerge.UnitMM))
	if err != nil {
		return nil, err
	}
	badge, err := doc.BeginTemplate(40, 12, true)
	if err != nil {
		return nil, err
	}
	doc.SetDrawColor(180, 0, 0)
	doc.SetLineWidth(0.5)
	if err := doc.WriteRaw("0 0 113.39 34.02 re S"); err != nil {
		return nil, err
	}
	doc.EndTemplate()

	pages, err := doc.SetSourceBytes(basePDF)
	if err != nil {
		return nil, err
	}
	for i := 1; i <= pages; i++ {
		tpl, err := doc.ImportPage(i)
		if err != nil {
			return nil, err
		}
		if err := doc.AddPage(pdfmerge.OrientationPortrait, pdfmerge.PageSizeA4, 0); err != nil {
			return nil, err
		}
		if _, err := doc.UseTemplate(tpl, pdfmerge.WithAdjustPageSize(true)); err != nil {
			return nil, err
		}
		if _, err := doc.UseTemplate(badge, pdfmerge.WithPosition(10, 10)); err != nil {
			return nil, err
		}
	}
	return doc.Output()
}
```

**How it works and pitfalls:** Raw PDF operators inside `WriteRaw` use PDF points (1/72 inch), even when the document unit is millimeters. Call `EndTemplate()` before `AddPage` or `Close`; calling `AddPage` inside an open template returns `ErrInTemplate`.

## Recipe 4: Merge multipart PDF uploads and save to a Laravel storage disk

**Goal:** Accept two uploaded PDFs in a Laravel for Go route, merge them safely, persist a copy on a storage disk, and return an attachment download response.

```go
type mergeRequest struct {
	First  *web.Upload `json:"first"`
	Second *web.Upload `json:"second"`
}

func registerMergeRoute(router *routing.Router) {
	router.Post("/documents/merge", func(r *web.Request) *web.Response {
		form, err := r.Bind[mergeRequest]()
		if err != nil {
			return web.Text("missing PDF uploads").WithStatus(http.StatusBadRequest)
		}
		merger, err := laravelpdfmerge.From(r).Init()
		if err != nil {
			return web.Text(err.Error()).WithStatus(http.StatusInternalServerError)
		}
		if err := merger.AddUpload(form.First, pdfmerge.AllPages(), pdfmerge.OrientationAuto); err != nil {
			return web.Text(err.Error()).WithStatus(http.StatusUnprocessableEntity)
		}
		if err := merger.AddUpload(form.Second, pdfmerge.AllPages(), pdfmerge.OrientationAuto); err != nil {
			return web.Text(err.Error()).WithStatus(http.StatusUnprocessableEntity)
		}
		if err := merger.Merge(); err != nil {
			return web.Text(err.Error()).WithStatus(http.StatusUnprocessableEntity)
		}
		if err := merger.SaveContext(r.Context(), "packets/merged.pdf", ""); err != nil {
			return web.Text(err.Error()).WithStatus(http.StatusInternalServerError)
		}
		resp, err := merger.Download("merged.pdf")
		if err != nil {
			return web.Text(err.Error()).WithStatus(http.StatusInternalServerError)
		}
		return resp
	})
}
```

**How it works and pitfalls:** `AddUpload` enforces `O_NOFOLLOW` and regular-file checks on Unix and checks `Limits.MaxInputBytes` before reading. Always obtain a fresh merger per request via `laravelpdfmerge.From(r).Init()` instead of sharing one merger across concurrent handlers.
