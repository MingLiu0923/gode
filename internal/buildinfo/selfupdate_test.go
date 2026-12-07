package buildinfo

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"
)

func mockChecksumHTTP(t *testing.T, status int, body string) {
	t.Helper()
	prev := http.DefaultClient
	http.DefaultClient = &http.Client{Transport: fakeTransport(func(r *http.Request) (*http.Response, error) {
		return &http.Response{
			StatusCode: status,
			Header:     make(http.Header),
			Body:       io.NopCloser(strings.NewReader(body)),
		}, nil
	})}
	t.Cleanup(func() { http.DefaultClient = prev })
}

func TestVerifyChecksumFailClosedAndMatch(t *testing.T) {
	payload := []byte("gode-release-archive-bytes")
	sum := sha256.Sum256(payload)
	validHex := hex.EncodeToString(sum[:])
	wrongHex := strings.Repeat("0", 64)
	const sumsURL = "https://github.com/banmashushu/gode/releases/download/v1.0.0/SHA256SUMS.txt"

	t.Run("valid match succeeds", func(t *testing.T) {
		mockChecksumHTTP(t, http.StatusOK, fmt.Sprintf("%s  gode-darwin-arm64.zip\n", validHex))
		if err := verifyChecksum(context.Background(), sumsURL, "gode-darwin-arm64.zip", validHex); err != nil {
			t.Fatalf("expected valid checksum to pass, got: %v", err)
		}
	})

	t.Run("mismatch fails", func(t *testing.T) {
		mockChecksumHTTP(t, http.StatusOK, fmt.Sprintf("%s  gode-darwin-arm64.zip\n", validHex))
		err := verifyChecksum(context.Background(), sumsURL, "gode-darwin-arm64.zip", wrongHex)
		if err == nil || !strings.Contains(err.Error(), "SHA256 mismatch") {
			t.Fatalf("expected SHA256 mismatch error, got: %v", err)
		}
	})

	t.Run("missing asset in SHA256SUMS fails closed", func(t *testing.T) {
		mockChecksumHTTP(t, http.StatusOK, fmt.Sprintf("%s  gode-linux-amd64.tar.gz\n", validHex))
		err := verifyChecksum(context.Background(), sumsURL, "gode-darwin-arm64.zip", validHex)
		if err == nil {
			t.Fatalf("expected fail-closed error when asset is missing from SHA256SUMS, got nil")
		}
		if !strings.Contains(err.Error(), "gode-darwin-arm64.zip") {
			t.Fatalf("expected error to mention missing asset name, got: %v", err)
		}
	})

	t.Run("empty SHA256SUMS fails closed", func(t *testing.T) {
		mockChecksumHTTP(t, http.StatusOK, "")
		if err := verifyChecksum(context.Background(), sumsURL, "gode-darwin-arm64.zip", validHex); err == nil {
			t.Fatalf("expected fail-closed error for empty SHA256SUMS, got nil")
		}
	})
}
