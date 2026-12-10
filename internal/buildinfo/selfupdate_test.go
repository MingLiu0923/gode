package buildinfo

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"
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

func TestMacOpenArgsAndShellSetArgs(t *testing.T) {
	appPath := "/Applications/My Gode's.app"
	if got := macOpenArgs(appPath, ""); !slices.Equal(got, []string{appPath}) {
		t.Fatalf("macOpenArgs(empty) = %#v, want [%q]", got, appPath)
	}
	wsPath := "/Users/dev/my project's repo"
	want := []string{appPath, "--args", wsPath}
	if got := macOpenArgs(appPath, wsPath); !slices.Equal(got, want) {
		t.Fatalf("macOpenArgs(ws) = %#v, want %#v", got, want)
	}
	for _, a := range gotArgsCheck(appPath, wsPath) {
		if a == "-n" {
			t.Fatalf("macOpenArgs must never pass -n (causes duplicate instances / Dock tiles)")
		}
	}

	// Verify shellSetArgs round-trips spaces and single quotes cleanly through /bin/sh.
	if runtime.GOOS == "windows" {
		return
	}
	script := shellSetArgs(want) + `printf '%s\n' "$@"`
	out, err := exec.Command("/bin/sh", "-c", script).Output()
	if err != nil {
		t.Fatalf("sh eval shellSetArgs: %v", err)
	}
	lines := strings.Split(strings.TrimSuffix(string(out), "\n"), "\n")
	if !slices.Equal(lines, want) {
		t.Fatalf("shellSetArgs round-trip = %#v, want %#v", lines, want)
	}
}

func gotArgsCheck(app, ws string) []string {
	return append(macOpenArgs(app, ""), macOpenArgs(app, ws)...)
}

func TestStagedMacAppBundleSwapsAndRelaunchesAfterExit(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX /bin/sh post-exit helper test")
	}

	tmp := t.TempDir()
	appsDir := filepath.Join(tmp, "My Apps")
	targetApp := filepath.Join(appsDir, "gode.app")
	workDir := filepath.Join(appsDir, ".gode.app.update-test")
	stagedApp := filepath.Join(workDir, "gode.app")

	if err := os.MkdirAll(filepath.Join(targetApp, "Contents"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(stagedApp, "Contents"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(targetApp, "Contents", "version.txt"), []byte("0.6.9"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(stagedApp, "Contents", "version.txt"), []byte("0.6.10"), 0o644); err != nil {
		t.Fatal(err)
	}

	// Fake `open` records all received arguments atomically one per line to a marker file.
	openArgsFile := filepath.Join(tmp, "open_args.txt")
	openArgsTmp := openArgsFile + ".tmp"
	fakeOpen := filepath.Join(tmp, "fake-open.sh")
	fakeOpenScript := "#!/bin/sh\nprintf '%s\\n' \"$@\" > '" + strings.ReplaceAll(openArgsTmp, "'", `'\''`) + "' && mv '" +
		strings.ReplaceAll(openArgsTmp, "'", `'\''`) + "' '" + strings.ReplaceAll(openArgsFile, "'", `'\''`) + "'\n"
	if err := os.WriteFile(fakeOpen, []byte(fakeOpenScript), 0o755); err != nil {
		t.Fatal(err)
	}

	prevOpen := macOpenBinary
	macOpenBinary = fakeOpen
	stagedUpdateMu.Lock()
	prevPending := pendingMacUpdate
	pendingMacUpdate = nil
	stagedUpdateMu.Unlock()
	t.Cleanup(func() {
		macOpenBinary = prevOpen
		stagedUpdateMu.Lock()
		cur := pendingMacUpdate
		pendingMacUpdate = prevPending
		stagedUpdateMu.Unlock()
		if cur != nil && cur.helper != nil && cur.helper.Process != nil {
			_ = cur.helper.Process.Kill()
		}
	})

	// Spawn a dummy target process representing the running Gode process.
	dummy := exec.Command("sleep", "30")
	if err := dummy.Start(); err != nil {
		t.Fatalf("start dummy process: %v", err)
	}
	t.Cleanup(func() {
		if dummy.Process != nil {
			_ = dummy.Process.Kill()
			_ = dummy.Wait()
		}
	})

	if err := stageMacAppBundle(dummy.Process.Pid, targetApp, stagedApp, workDir); err != nil {
		t.Fatalf("stageMacAppBundle: %v", err)
	}

	// While the dummy process is alive, the live bundle MUST remain completely untouched.
	time.Sleep(150 * time.Millisecond)
	liveVer, err := os.ReadFile(filepath.Join(targetApp, "Contents", "version.txt"))
	if err != nil {
		t.Fatalf("read live bundle version: %v", err)
	}
	if string(liveVer) != "0.6.9" {
		t.Fatalf("live bundle was modified before exit: got %q, want 0.6.9", string(liveVer))
	}

	// Arm relaunch, verify CancelPendingRelaunch removes trigger, then re-arm with spaces in workspace path.
	wsWithSpaces := filepath.Join(tmp, "my workspace")
	if ok, err := armStagedMacRelaunch(""); err != nil || !ok {
		t.Fatalf("armStagedMacRelaunch(empty) = (%v, %v), want (true, nil)", ok, err)
	}
	CancelPendingRelaunch()
	if _, err := os.Stat(filepath.Join(workDir, "relaunch")); !os.IsNotExist(err) {
		t.Fatalf("expected CancelPendingRelaunch to remove trigger file, stat err=%v", err)
	}
	if ok, err := armStagedMacRelaunch(wsWithSpaces); err != nil || !ok {
		t.Fatalf("armStagedMacRelaunch(ws) = (%v, %v), want (true, nil)", ok, err)
	}

	// Terminate and reap the dummy process to simulate Gode exiting.
	_ = dummy.Process.Kill()
	_ = dummy.Wait()

	// Wait for the detached post-exit helper to swap bundles, clean up workDir, and invoke fake open.
	deadline := time.Now().Add(10 * time.Second)
	var recorded []byte
	for time.Now().Before(deadline) {
		if b, err := os.ReadFile(openArgsFile); err == nil && len(b) > 0 {
			recorded = b
			break
		}
		time.Sleep(40 * time.Millisecond)
	}
	if len(recorded) == 0 {
		verBytes, _ := os.ReadFile(filepath.Join(targetApp, "Contents", "version.txt"))
		_, workErr := os.Stat(workDir)
		t.Fatalf("post-exit helper did not invoke fake open within timeout (targetVer=%q workDirErr=%v)", string(verBytes), workErr)
	}

	newVer, err := os.ReadFile(filepath.Join(targetApp, "Contents", "version.txt"))
	if err != nil {
		t.Fatalf("read swapped bundle version: %v", err)
	}
	if string(newVer) != "0.6.10" {
		t.Fatalf("swapped bundle version = %q, want 0.6.10", string(newVer))
	}
	if _, err := os.Stat(workDir); !os.IsNotExist(err) {
		t.Fatalf("expected staging workDir to be removed, stat err=%v", err)
	}
	gotArgs := strings.Split(strings.TrimSuffix(string(recorded), "\n"), "\n")
	wantArgs := []string{targetApp, "--args", wsWithSpaces}
	if !slices.Equal(gotArgs, wantArgs) {
		t.Fatalf("fake open args = %#v, want %#v", gotArgs, wantArgs)
	}
}

func TestStalledReadCloserCancelsWedgedStream(t *testing.T) {
	pr, pw := io.Pipe()
	defer pw.Close()

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	// Closing pr when ctx cancels mirrors http.Response.Body aborting on request cancel.
	go func() {
		<-ctx.Done()
		_ = pr.CloseWithError(ctx.Err())
	}()

	sr := newStalledReadCloser(pr, cancel, 80*time.Millisecond)
	defer sr.Close()

	start := time.Now()
	buf := make([]byte, 32)
	_, err := sr.Read(buf)
	elapsed := time.Since(start)
	if err == nil || !strings.Contains(err.Error(), "download stalled") {
		t.Fatalf("expected download stalled error, got: %v", err)
	}
	if elapsed > 2*time.Second {
		t.Fatalf("stalled read took too long: %v", elapsed)
	}
}
