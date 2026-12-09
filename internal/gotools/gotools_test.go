package gotools

import (
	"context"
	"testing"
)

func TestRunTestsAndProfileRejectFlagInjectionAndPathTraversal(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()

	if _, err := RunTests(ctx, dir, TestRequest{Package: "-exec=sh -c echo"}); err == nil {
		t.Fatalf("expected RunTests to reject leading '-' package flag injection")
	}
	if _, err := RunProfile(ctx, dir, ProfileRequest{Kind: "../../../../tmp/pwn", Package: "."}); err == nil {
		t.Fatalf("expected RunProfile to reject non-allowlisted profile kind with path traversal")
	}
	if _, err := RunProfile(ctx, dir, ProfileRequest{Kind: "cpu", Package: "-exec=sh -c echo"}); err == nil {
		t.Fatalf("expected RunProfile to reject leading '-' package flag injection")
	}
	if _, err := RunProfile(ctx, dir, ProfileRequest{URL: "-output=/tmp/pwn"}); err == nil {
		t.Fatalf("expected RunProfile to reject leading '-' pprof URL flag injection")
	}
}
