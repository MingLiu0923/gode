//go:build !darwin

package docfmt

import "image"

func inspectPDFNative(_ string) (int, bool) {
	return 0, false
}

func renderPDFPageNative(_ string, _ int, _ float64) (*image.RGBA, error) {
	return nil, nil
}
