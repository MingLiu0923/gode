package buildinfo

import (
	"archive/tar"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

const (
	updateDownloadTimeout = 10 * time.Minute
	updateHeaderTimeout   = 30 * time.Second
)

var (
	// startExe captures the executable path before any in-place self-update
	// renames or replaces files on disk (critical on Linux where os.Executable
	// appends " (deleted)" after rename, and on macOS).
	startExe = resolveStartExecutable()

	// Testable knobs for self-update download stall detection and relaunch helpers.
	updateStallTimeout   = 60 * time.Second
	macOpenBinary        = "/usr/bin/open"
	currentPIDFunc       = os.Getpid
	relaunchExecPathFunc = currentExecutablePath

	defaultUpdateClientOnce sync.Once
	defaultUpdateClient     *http.Client

	stagedUpdateMu   sync.Mutex
	pendingMacUpdate *stagedMacUpdate
)

// stagedMacUpdate represents an extracted & verified macOS .app bundle staged
// next to the running bundle, together with a detached helper process that
// atomically swaps the bundle only AFTER the current Gode process exits.
// Swapping the .app bundle while running unlinks the active Mach-O / dylib
// vnodes and breaks macOS TCC / LaunchServices responsible-process checks.
type stagedMacUpdate struct {
	workDir   string
	stagedApp string
	targetApp string
	helper    *exec.Cmd
}

func resolveStartExecutable() string {
	exe, err := os.Executable()
	if err != nil {
		return ""
	}
	if real, err := filepath.EvalSymlinks(exe); err == nil && real != "" {
		return real
	}
	return exe
}

func currentExecutablePath() (string, error) {
	if startExe != "" {
		return startExe, nil
	}
	exe, err := os.Executable()
	if err != nil {
		return "", err
	}
	if real, err := filepath.EvalSymlinks(exe); err == nil && real != "" {
		return real, nil
	}
	return exe, nil
}

func updateHTTPClient() *http.Client {
	// Respect test-injected http.DefaultClient transports.
	if http.DefaultClient != nil && http.DefaultClient.Transport != nil {
		return http.DefaultClient
	}
	defaultUpdateClientOnce.Do(func() {
		tr := http.DefaultTransport.(*http.Transport).Clone()
		tr.TLSHandshakeTimeout = 15 * time.Second
		tr.ResponseHeaderTimeout = updateHeaderTimeout
		defaultUpdateClient = &http.Client{Transport: tr}
	})
	return defaultUpdateClient
}

// DownloadAndApplyUpdate downloads res.AssetURL from GitHub Releases, verifies
// its SHA256 digest against res.ChecksumURL when available, and installs (or
// stages on macOS) the update for the current platform:
//   - macOS: unpacks the .zip, clears quarantine, and stages the .app beside
//     the running bundle so a detached post-exit helper swaps it atomically
//     once Gode exits (never unlinking the live bundle while running)
//   - Windows: launches the downloaded NSIS setup .exe installer
//   - Linux: unpacks the .tar.gz and atomically replaces the running executable
//
// It reports needsRelaunch=true when the caller should offer or invoke a
// restart to run the newly installed binary.
func DownloadAndApplyUpdate(ctx context.Context, res UpdateResult, onProgress func(done, total int64)) (needsRelaunch bool, err error) {
	if strings.TrimSpace(res.AssetURL) == "" {
		return false, fmt.Errorf("no downloadable release asset for %s/%s", runtime.GOOS, runtime.GOARCH)
	}
	dlCtx, cancel := context.WithTimeout(ctx, updateDownloadTimeout)
	defer cancel()

	tmpDir, err := os.MkdirTemp("", "gode-update-*")
	if err != nil {
		return false, err
	}
	keepTmp := false
	defer func() {
		if !keepTmp {
			_ = os.RemoveAll(tmpDir)
		}
	}()

	name := filepath.Base(res.AssetName)
	if name == "" || name == "." || name == "/" {
		name = "update.bin"
	}
	assetPath := filepath.Join(tmpDir, name)
	gotHash, err := downloadFileWithSHA256(dlCtx, res.AssetURL, assetPath, onProgress)
	if err != nil {
		return false, err
	}
	if res.ChecksumURL != "" {
		if err := verifyChecksum(dlCtx, res.ChecksumURL, res.AssetName, gotHash); err != nil {
			return false, err
		}
	}

	switch runtime.GOOS {
	case "darwin":
		if !strings.HasSuffix(strings.ToLower(name), ".zip") {
			return false, fmt.Errorf("unsupported macOS update asset %q", name)
		}
		if err := applyMacAppZip(dlCtx, assetPath, tmpDir); err != nil {
			return false, err
		}
		return true, nil
	case "windows":
		if strings.HasSuffix(strings.ToLower(name), ".exe") {
			keepTmp = true // installer stays on disk while running
			cmd := exec.Command(assetPath)
			if err := cmd.Start(); err != nil {
				keepTmp = false
				return false, fmt.Errorf("launch installer: %w", err)
			}
			return false, nil
		}
		return false, fmt.Errorf("open release page to install %q", name)
	case "linux":
		if !strings.HasSuffix(strings.ToLower(name), ".tar.gz") {
			return false, fmt.Errorf("unsupported Linux update asset %q", name)
		}
		if err := applyLinuxTarGz(assetPath); err != nil {
			return false, err
		}
		return true, nil
	default:
		return false, fmt.Errorf("in-app updates are not supported on %s", runtime.GOOS)
	}
}

// OpenURL opens a web URL (such as a GitHub Release page) in the system browser.
func OpenURL(rawURL string) error {
	rawURL = strings.TrimSpace(rawURL)
	if rawURL == "" {
		return fmt.Errorf("empty URL")
	}
	switch runtime.GOOS {
	case "darwin":
		return exec.Command(macOpenBinary, rawURL).Start()
	case "windows":
		return exec.Command("rundll32", "url.dll,FileProtocolHandler", rawURL).Start()
	default:
		return exec.Command("xdg-open", rawURL).Start()
	}
}

// CancelPendingRelaunch clears any armed post-exit relaunch trigger file (e.g.
// if a quit sequence was canceled), while keeping a staged macOS bundle update
// ready to install on the next exit.
func CancelPendingRelaunch() {
	stagedUpdateMu.Lock()
	p := pendingMacUpdate
	stagedUpdateMu.Unlock()
	if p != nil && p.workDir != "" {
		_ = os.Remove(filepath.Join(p.workDir, "relaunch"))
	}
}

// Relaunch schedules a fresh instance of Gode to start right after the current
// process exits (preserving multi-window restoration when workspaceDir is empty,
// or targeting workspaceDir when specified).
//
// On macOS, when an in-app update was staged, Relaunch arms the detached
// post-exit helper to swap the .app bundle and then exec `/usr/bin/open` once
// this PID exits — avoiding live bundle replacement, duplicate Dock tiles, and
// Unix IPC socket races.
func Relaunch(workspaceDir string) error {
	if runtime.GOOS == "darwin" {
		if ok, err := armStagedMacRelaunch(workspaceDir); ok || err != nil {
			return err
		}
	}

	exe, err := relaunchExecPathFunc()
	if err != nil {
		return err
	}
	if runtime.GOOS == "darwin" {
		if appBundle, ok := findMacAppBundle(exe); ok {
			return startPostExitHelper(
				relaunchAfterExitScript,
				"gode-relaunch",
				append([]string{strconv.Itoa(currentPIDFunc()), macOpenBinary}, macOpenArgs(appBundle, workspaceDir)...)...,
			)
		}
		var args []string
		if strings.TrimSpace(workspaceDir) != "" {
			args = append(args, workspaceDir)
		}
		return startPostExitHelper(
			relaunchAfterExitScript,
			"gode-relaunch",
			append([]string{strconv.Itoa(currentPIDFunc()), exe}, args...)...,
		)
	}
	if runtime.GOOS == "linux" {
		var args []string
		if strings.TrimSpace(workspaceDir) != "" {
			args = append(args, workspaceDir)
		}
		return startPostExitHelper(
			relaunchAfterExitScript,
			"gode-relaunch",
			append([]string{strconv.Itoa(currentPIDFunc()), exe}, args...)...,
		)
	}

	var args []string
	if strings.TrimSpace(workspaceDir) != "" {
		args = append(args, workspaceDir)
	}
	cmd := exec.Command(exe, args...)
	detachProcess(cmd)
	if err := cmd.Start(); err != nil {
		return err
	}
	_ = cmd.Process.Release()
	return nil
}

// installMacAfterExitScript waits for the running Gode PID to exit, atomically
// swaps the staged .app bundle into place (rolling back on failure), cleans up
// the staging directory, and launches the updated bundle via Launch Services
// when Relaunch armed `$work/relaunch`.
const installMacAfterExitScript = `pid=$1 target=$2 new=$3 work=$4 openbin=$5
trap '' HUP INT TERM
while kill -0 "$pid" 2>/dev/null; do sleep 0.05; done
if mv "$target" "$work/old"; then
	mv "$new" "$target" || mv "$work/old" "$target"
fi
relaunch=
if [ -e "$work/relaunch" ]; then relaunch=1; . "$work/relaunch"; fi
rm -rf "$work"
if [ -n "$relaunch" ]; then exec "$openbin" "$@"; fi
`

// relaunchAfterExitScript waits for pid to exit, then execs the target binary
// (or `/usr/bin/open`) cleanly outside the exiting process's session.
const relaunchAfterExitScript = `pid=$1 bin=$2
shift 2
trap '' HUP INT TERM
while kill -0 "$pid" 2>/dev/null; do sleep 0.05; done
exec "$bin" "$@"
`

func startPostExitHelper(script, name string, args ...string) error {
	shArgs := append([]string{"-c", script, name}, args...)
	cmd := exec.Command("/bin/sh", shArgs...)
	cmd.Stdin = nil
	cmd.Stdout = nil
	cmd.Stderr = nil
	detachProcess(cmd)
	if err := cmd.Start(); err != nil {
		return err
	}
	_ = cmd.Process.Release()
	return nil
}

func macOpenArgs(appBundle, workspaceDir string) []string {
	if strings.TrimSpace(workspaceDir) != "" {
		return []string{appBundle, "--args", workspaceDir}
	}
	return []string{appBundle}
}

func shellSetArgs(args []string) string {
	var b strings.Builder
	b.WriteString("set --")
	for _, a := range args {
		b.WriteString(" '")
		b.WriteString(strings.ReplaceAll(a, "'", `'\''`))
		b.WriteString("'")
	}
	b.WriteString("\n")
	return b.String()
}

func armStagedMacRelaunch(workspaceDir string) (bool, error) {
	stagedUpdateMu.Lock()
	p := pendingMacUpdate
	stagedUpdateMu.Unlock()
	if p == nil || p.workDir == "" || p.targetApp == "" {
		return false, nil
	}
	// Verify the detached helper is still alive before delegating relaunch to it.
	if p.helper == nil || p.helper.Process == nil || !isProcessAlive(p.helper.Process.Pid) {
		return false, nil
	}
	content := shellSetArgs(macOpenArgs(p.targetApp, workspaceDir))
	tmp := filepath.Join(p.workDir, ".relaunch.tmp")
	dst := filepath.Join(p.workDir, "relaunch")
	if err := os.WriteFile(tmp, []byte(content), 0o600); err != nil {
		return false, fmt.Errorf("arm staged relaunch: %w", err)
	}
	if err := os.Rename(tmp, dst); err != nil {
		_ = os.Remove(tmp)
		return false, fmt.Errorf("arm staged relaunch: %w", err)
	}
	return true, nil
}

func stageMacAppBundle(pid int, targetApp, stagedApp, workDir string) error {
	shArgs := []string{
		"-c",
		installMacAfterExitScript,
		"gode-update",
		strconv.Itoa(pid),
		targetApp,
		stagedApp,
		workDir,
		macOpenBinary,
	}
	cmd := exec.Command("/bin/sh", shArgs...)
	cmd.Stdin = nil
	cmd.Stdout = nil
	cmd.Stderr = nil
	detachProcess(cmd)
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("start post-exit updater: %w", err)
	}
	// Reap the helper asynchronously if it exits while we're still alive.
	go func(c *exec.Cmd) { _ = c.Wait() }(cmd)

	next := &stagedMacUpdate{
		workDir:   workDir,
		stagedApp: stagedApp,
		targetApp: targetApp,
		helper:    cmd,
	}
	stagedUpdateMu.Lock()
	old := pendingMacUpdate
	pendingMacUpdate = next
	stagedUpdateMu.Unlock()

	if old != nil {
		if old.helper != nil && old.helper.Process != nil {
			_ = old.helper.Process.Kill()
		}
		if old.workDir != "" && old.workDir != workDir {
			_ = os.RemoveAll(old.workDir)
		}
	}
	return nil
}

// stalledReadCloser cancels the underlying HTTP request if no bytes arrive for
// stallTimeout, preventing a silently wedged CDN socket from hanging updates.
type stalledReadCloser struct {
	rc      io.ReadCloser
	cancel  context.CancelFunc
	timeout time.Duration
	last    atomic.Int64
	stalled atomic.Bool
	done    atomic.Bool
	mu      sync.Mutex
	timer   *time.Timer
}

func newStalledReadCloser(rc io.ReadCloser, cancel context.CancelFunc, timeout time.Duration) *stalledReadCloser {
	if timeout <= 0 {
		timeout = 60 * time.Second
	}
	s := &stalledReadCloser{rc: rc, cancel: cancel, timeout: timeout}
	s.last.Store(time.Now().UnixNano())
	checkEvery := max(timeout/4, 25*time.Millisecond)
	s.mu.Lock()
	s.timer = time.AfterFunc(checkEvery, func() { s.check(checkEvery) })
	s.mu.Unlock()
	return s
}

func (s *stalledReadCloser) check(checkEvery time.Duration) {
	if s.done.Load() {
		return
	}
	if time.Since(time.Unix(0, s.last.Load())) >= s.timeout {
		s.stalled.Store(true)
		s.cancel()
		return
	}
	s.mu.Lock()
	if !s.done.Load() && s.timer != nil {
		s.timer.Reset(checkEvery)
	}
	s.mu.Unlock()
}

func (s *stalledReadCloser) Read(p []byte) (int, error) {
	n, err := s.rc.Read(p)
	if n > 0 {
		s.last.Store(time.Now().UnixNano())
	}
	if err != nil && s.stalled.Load() {
		return n, errors.New("download stalled: connection stopped sending data")
	}
	return n, err
}

func (s *stalledReadCloser) Close() error {
	s.done.Store(true)
	s.mu.Lock()
	if s.timer != nil {
		s.timer.Stop()
	}
	s.mu.Unlock()
	s.cancel()
	return s.rc.Close()
}

func downloadFileWithSHA256(ctx context.Context, rawURL, dst string, onProgress func(done, total int64)) (string, error) {
	reqCtx, cancel := context.WithCancel(ctx)
	defer cancel()

	req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, rawURL, nil)
	if err != nil {
		return "", err
	}
	req.Header.Set("User-Agent", "gode/"+Current().Version)
	resp, err := updateHTTPClient().Do(req)
	if err != nil {
		return "", err
	}
	body := newStalledReadCloser(resp.Body, cancel, updateStallTimeout)
	defer body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("download failed: HTTP %d", resp.StatusCode)
	}
	f, err := os.OpenFile(dst, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o700)
	if err != nil {
		return "", err
	}
	h := sha256.New()
	total := resp.ContentLength
	buf := make([]byte, 64<<10)
	var written int64
	lastReport := time.Now()
	for {
		n, rerr := body.Read(buf)
		if n > 0 {
			if _, werr := f.Write(buf[:n]); werr != nil {
				_ = f.Close()
				return "", werr
			}
			_, _ = h.Write(buf[:n])
			written += int64(n)
			if onProgress != nil && (time.Since(lastReport) >= 120*time.Millisecond || rerr == io.EOF) {
				onProgress(written, total)
				lastReport = time.Now()
			}
		}
		if rerr == io.EOF {
			break
		}
		if rerr != nil {
			_ = f.Close()
			return "", rerr
		}
	}
	if err := f.Close(); err != nil {
		return "", err
	}
	if onProgress != nil {
		onProgress(written, total)
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

func verifyChecksum(ctx context.Context, checksumURL, assetName, gotHex string) error {
	reqCtx, cancel := context.WithTimeout(ctx, updateHeaderTimeout)
	defer cancel()

	req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, checksumURL, nil)
	if err != nil {
		return err
	}
	req.Header.Set("User-Agent", "gode/"+Current().Version)
	resp, err := updateHTTPClient().Do(req)
	if err != nil {
		return fmt.Errorf("fetch SHA256SUMS: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("fetch SHA256SUMS: HTTP %d", resp.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, 256<<10))
	if err != nil {
		return err
	}
	want, ok := parseChecksumFor(string(body), assetName)
	if !ok {
		return fmt.Errorf("SHA256SUMS does not contain a checksum entry for %s", filepath.Base(assetName))
	}
	if !strings.EqualFold(want, gotHex) {
		gotShort := gotHex
		if len(gotShort) > 12 {
			gotShort = gotShort[:12]
		}
		wantShort := want
		if len(wantShort) > 12 {
			wantShort = wantShort[:12]
		}
		return fmt.Errorf("SHA256 mismatch for %s (got %s, want %s)", assetName, gotShort, wantShort)
	}
	return nil
}

func parseChecksumFor(sumsText, assetName string) (string, bool) {
	target := filepath.Base(assetName)
	for _, line := range strings.Split(sumsText, "\n") {
		fields := strings.Fields(line)
		if len(fields) < 2 {
			continue
		}
		name := strings.TrimPrefix(fields[1], "*")
		if filepath.Base(name) == target && len(fields[0]) == 64 {
			return fields[0], true
		}
	}
	return "", false
}

func findMacAppBundle(exePath string) (string, bool) {
	cur := filepath.Clean(exePath)
	for {
		if strings.HasSuffix(cur, ".app") {
			return cur, true
		}
		parent := filepath.Dir(cur)
		if parent == cur {
			return "", false
		}
		cur = parent
	}
}

func applyMacAppZip(ctx context.Context, zipPath, tmpDir string) error {
	exe, err := relaunchExecPathFunc()
	if err != nil {
		return err
	}
	targetApp, ok := findMacAppBundle(exe)
	if !ok {
		return fmt.Errorf("cannot locate running .app bundle from %s", exe)
	}
	extractDir := filepath.Join(tmpDir, "unpacked")
	if err := os.MkdirAll(extractDir, 0o755); err != nil {
		return err
	}
	if out, err := exec.CommandContext(ctx, "ditto", "-x", "-k", zipPath, extractDir).CombinedOutput(); err != nil {
		return fmt.Errorf("extract update: %w (%s)", err, strings.TrimSpace(string(out)))
	}
	newApp := filepath.Join(extractDir, filepath.Base(targetApp))
	if _, err := os.Stat(newApp); err != nil {
		matches, _ := filepath.Glob(filepath.Join(extractDir, "*.app"))
		if len(matches) == 0 {
			return fmt.Errorf("update archive does not contain an .app bundle")
		}
		newApp = matches[0]
	}
	// Clear quarantine attributes so Gatekeeper does not block relaunch.
	_ = exec.CommandContext(ctx, "xattr", "-cr", newApp).Run()

	// Stage beside targetApp on the same filesystem so the post-exit helper's
	// mv swap is atomic, while leaving the running .app bundle intact until exit.
	parentDir := filepath.Dir(targetApp)
	workDir, err := os.MkdirTemp(parentDir, "."+filepath.Base(targetApp)+".update-")
	if err != nil {
		return fmt.Errorf("cannot write update next to %s: %w", targetApp, err)
	}
	stagedApp := filepath.Join(workDir, filepath.Base(targetApp))
	if out, err := exec.CommandContext(ctx, "ditto", newApp, stagedApp).CombinedOutput(); err != nil {
		_ = os.RemoveAll(workDir)
		return fmt.Errorf("stage update: %w (%s)", err, strings.TrimSpace(string(out)))
	}
	if err := stageMacAppBundle(currentPIDFunc(), targetApp, stagedApp, workDir); err != nil {
		_ = os.RemoveAll(workDir)
		return err
	}
	return nil
}

func applyLinuxTarGz(tarGzPath string) error {
	exe, err := relaunchExecPathFunc()
	if err != nil {
		return err
	}
	f, err := os.Open(tarGzPath)
	if err != nil {
		return err
	}
	defer f.Close()
	gz, err := gzip.NewReader(f)
	if err != nil {
		return err
	}
	defer gz.Close()
	tr := tar.NewReader(gz)
	targetName := filepath.Base(exe)
	staged := exe + ".new"
	defer os.Remove(staged)
	found := false
	for {
		hdr, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			return err
		}
		if hdr.Typeflag == tar.TypeReg && (filepath.Base(hdr.Name) == targetName || strings.EqualFold(filepath.Base(hdr.Name), "gode")) {
			out, err := os.OpenFile(staged, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o755)
			if err != nil {
				return err
			}
			if _, err := io.Copy(out, tr); err != nil {
				_ = out.Close()
				return err
			}
			if err := out.Close(); err != nil {
				return err
			}
			found = true
			break
		}
	}
	if !found {
		return fmt.Errorf("gode binary not found inside %s", filepath.Base(tarGzPath))
	}
	return os.Rename(staged, exe)
}
