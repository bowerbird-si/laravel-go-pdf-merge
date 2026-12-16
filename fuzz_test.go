package pdfmerge

import (
	"testing"
)

func FuzzParseAndImport(f *testing.F) {
	// Seed with minimal valid PDF 1.4, xref stream PDF 1.5, and adversarial edge cases.
	f.Add([]byte("%PDF-1.4\n1 0 obj\n<</Type /Catalog /Pages 2 0 R>>\nendobj\n2 0 obj\n<</Type /Pages /Kids [3 0 R] /Count 1>>\nendobj\n3 0 obj\n<</Type /Page /Parent 2 0 R /MediaBox [0 0 200 200]>>\nendobj\nxref\n0 4\n0000000000 65535 f \n0000000009 00000 n \n0000000058 00000 n \n0000000115 00000 n \ntrailer\n<</Size 4 /Root 1 0 R>>\nstartxref\n182\n%%EOF\n"))
	f.Add([]byte("%PDF-1.5\n1 0 obj<</Type/XRef/Size 2/W[1 2 1]/Root 1 0 R/Length 8>>stream\n\x00\x00\x00\x00\x01\x00\x09\x00\nendstream\nendobj\nstartxref\n9\n%%EOF"))
	f.Add([]byte("%PDF-1.4\n1 0 obj\n2 0 R\nendobj\n2 0 obj\n1 0 R\nendobj\nstartxref\n0\n%%EOF"))
	f.Add([]byte{})

	limits := Limits{
		MaxInputBytes:             256 * 1024,
		MaxDecompressedBytes:      64 * 1024,
		MaxTotalDecompressedBytes: 128 * 1024,
		MaxNestedObjectDepth:      16,
		MaxNestedObjectCount:      1000,
		MaxObjectCount:            1000,
		MaxXrefChainDepth:         8,
		MaxIndirectRefDepth:       16,
		MaxPageTreeDepth:          16,
		MaxPageCount:              16,
		MaxFilterChainLength:      4,
		MaxObjectStreamObjects:    128,
		MaxOutputBytes:            512 * 1024,
	}

	f.Fuzz(func(t *testing.T, data []byte) {
		doc, err := NewDocument(WithLimits(limits))
		if err != nil {
			t.Fatal(err)
		}
		count, err := doc.SetSourceBytes(data)
		if err != nil || count == 0 {
			return
		}
		limit := count
		if limit > 3 {
			limit = 3
		}
		for i := 1; i <= limit; i++ {
			tpl, err := doc.ImportPage(i, WithImportExternalLinks(true))
			if err != nil {
				continue
			}
			sz, err := doc.GetTemplateSize(tpl, 0, 0)
			if err != nil {
				continue
			}
			if err := doc.AddPage(sz.Orientation, CustomPageSize(sz.Width, sz.Height), 0); err != nil {
				continue
			}
			_, _ = doc.UseTemplate(tpl)
		}
		_, _ = doc.Output()
	})
}

func FuzzDecodeFilters(f *testing.F) {
	f.Add([]byte("87cURD]j7BEbo80~>"))
	f.Add([]byte("48656c6c6f>"))
	f.Add([]byte{0x78, 0x9c, 0xf3, 0x48, 0xcd, 0xc9, 0xc9, 0x07, 0x00, 0x05, 0x8c, 0x01, 0xf5})
	f.Add([]byte{0x80, 0x20, 0x90, 0x60, 0x40, 0x20})

	f.Fuzz(func(t *testing.T, data []byte) {
		const capBytes = 32 * 1024
		_, _ = DecodeFlate(data, capBytes)
		_, _ = DecodeLZW(data, capBytes)
		_, _ = DecodeASCII85(data, capBytes)
		_, _ = DecodeASCIIHex(data, capBytes)
		_, _ = ApplyPredictor(data, 12, 1, 8, 4, capBytes)
		_, _ = ApplyPredictor(data, 2, 1, 8, 4, capBytes)
	})
}
