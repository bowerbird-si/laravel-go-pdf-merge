//go:build !unix

package laravelpdfmerge

import (
	"fmt"
	"os"

	"github.com/bowerbird-si/laravel-go-pdf-merge"
)

func openUploadFile(path string) (*os.File, error) {
	info, err := os.Lstat(path)
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, fmt.Errorf("%w: upload is not a regular file", pdfmerge.ErrInvalidOption)
	}
	file, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	opened, err := file.Stat()
	if err != nil {
		_ = file.Close()
		return nil, err
	}
	if !os.SameFile(info, opened) {
		_ = file.Close()
		return nil, fmt.Errorf("%w: upload changed during open", pdfmerge.ErrInvalidOption)
	}
	return file, nil
}
