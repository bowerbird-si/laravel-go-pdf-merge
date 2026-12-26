package pdfmerge

import "testing"

func TestOctalEscapeIsReadAsFPDIReadsIt(t *testing.T) {
	// The bytes FPDI 2.6.12 gives, measured with PHP 8.5.12: up to three digits, and a digit above
	// 7 counts for nothing.
	for _, c := range []struct{ text, want string }{
		{`\8`, "\x00"},
		{`\9`, "\x00"},
		{`\18`, "\x01"},
		{`\128`, "\n"},
		{`\90`, "\x00"},
		{`\912`, "\n"},
		{`\400`, "\x00"},
		{`\777`, "\xff"},
		{`\53`, "+"},
		{`\1234`, "S4"},
		{`\x41`, "x41"},
		{`\41x`, "!x"},
		{`a\8b\9c`, "a\x00b\x00c"},
	} {
		if got := UnescapeString(c.text); got != c.want {
			t.Errorf("%q: got %x, want %x", c.text, got, c.want)
		}
	}
}
