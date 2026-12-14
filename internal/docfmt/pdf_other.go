//go:build !darwin

package docfmt

import "image"

// Without PDFKit, leave PDFs as local references.
func PDFText(_ string, _ int) (string, bool) { return "", false }

// nativePDF is never created where there is no native PDF renderer.
type nativePDF struct {
	pages int
}

func openNativePDF(_ string) (*nativePDF, error) {
	return nil, nil
}

func (n *nativePDF) render(_ int, _ float64) (*image.RGBA, error) {
	return nil, nil
}

func (n *nativePDF) close() {}

func inspectPDFNative(_ string) (int, bool) {
	return 0, false
}
