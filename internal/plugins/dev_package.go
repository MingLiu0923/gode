package plugins

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"sync"

	gp "gode/pkg/godeplugin"
)

// DevelopmentReport contains only publishable metadata, never the source
// directory, executable arguments, credentials, UI content or file names.
type DevelopmentReport struct {
	ID          string            `json:"id"`
	Version     string            `json:"version"`
	Protocol    int               `json:"protocol"`
	Platform    string            `json:"platform"`
	Runtime     string            `json:"runtime"`
	Digest      string            `json:"sha256"`
	Permissions []string          `json:"permissions"`
	Providers   []ProviderSupport `json:"providers"`
	Compatible  bool              `json:"compatible"`
	Support     string            `json:"support"`
	Isolation   IsolationProfile  `json:"isolation"`
}
type ProviderSupport struct {
	Point    string   `json:"point"`
	ID       string   `json:"id"`
	Renderer string   `json:"renderer,omitempty"`
	Missing  []string `json:"missing,omitempty"`
}
type IsolationProfile struct {
	Process string `json:"process"`
	Sandbox bool   `json:"osSandbox"`
	Pages   string `json:"pages"`
}

func Isolation(web bool) IsolationProfile {
	p := IsolationProfile{Process: "local-user", Pages: "native-only"}
	if web && runtime.GOOS == "darwin" {
		p.Pages = "ephemeral-offline"
	}
	return p
}

type DevelopmentBuild struct {
	Report                  DevelopmentReport
	dir, version, code, web string
	caps                    []string
	manifest                gp.Manifest
}

func (b *DevelopmentBuild) Manifest() gp.Manifest { return cloneManifest(b.manifest) }
func (b *DevelopmentBuild) Directory() string     { return b.dir }
func (b *DevelopmentBuild) PagesOnly(old *DevelopmentBuild) bool {
	return b != nil && old != nil && b.dir == old.dir && b.code == old.code && b.web != old.web
}

type DeveloperGrant struct {
	id, dir, digest string
	permissions     []string
	Debug           bool
}

func (b *DevelopmentBuild) Approve(debug bool) DeveloperGrant {
	return DeveloperGrant{id: b.manifest.ID, dir: b.dir, digest: b.Report.Digest, permissions: slices.Clone(b.manifest.Permissions), Debug: debug}
}
func (g DeveloperGrant) Added(b *DevelopmentBuild) []string {
	return PermissionDiff(g.permissions, b.manifest.Permissions)
}

// A permission review names safe network targets, but never prints URL
// credentials, query strings, local files or arbitrary custom arguments.
func (g DeveloperGrant) RequestedPermissions(b *DevelopmentBuild) []string {
	perms := g.Added(b)
	names := publicPermissions(perms)
	for i, name := range perms {
		if reviewHost.MatchString(name) {
			names[i] = name
		}
	}
	return names
}

var reviewHost = regexp.MustCompile(`^network:https?://(\*\.)?[A-Za-z0-9.-]{1,253}(:[0-9]{1,5})?$`)
var reportVersion = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9._+-]{0,63}$`)

func (g DeveloperGrant) Follows(b *DevelopmentBuild) bool {
	return b != nil && g.dir == b.dir && g.id == b.manifest.ID && g.digest != "" && len(g.Added(b)) == 0
}
func (g DeveloperGrant) Allows(b *DevelopmentBuild) bool {
	return g.Follows(b) && g.digest == b.Report.Digest
}

// StableBuild requires two complete identical reads. An incomplete build
// breaks the streak. A rejected digest is not retried until it changes.
type StableBuild struct{ previous, delivered string }

func (w *StableBuild) Observe(hash string) bool {
	if hash == "" || hash != w.previous {
		w.previous = hash
		return false
	}
	if hash == w.delivered {
		return false
	}
	w.delivered = hash
	return true
}

func InspectDevelopment(ctx context.Context, dir, version string, caps []string) (*DevelopmentBuild, error) {
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	base, err := filepath.Abs(dir)
	if err != nil || strings.TrimSpace(dir) == "" {
		return nil, errors.New("invalid development directory")
	}
	base, err = filepath.EvalSymlinks(base)
	if err != nil {
		return nil, errors.New("development directory unavailable")
	}
	root, err := os.OpenRoot(base)
	if err != nil {
		return nil, errors.New("development root unavailable")
	}
	defer root.Close()
	raw, err := readPageFile(root, ManifestFilename, 1<<20)
	if err != nil {
		return nil, errors.New("gode-plugin.json must be a regular file of at most 1 MiB")
	}
	var mf gp.Manifest
	if err = decodeManifest(raw, &mf); err != nil {
		return nil, errors.New("invalid manifest JSON or extension fields")
	}
	if err = ValidateManifest(mf); err != nil {
		return nil, fmt.Errorf("invalid manifest: %s", manifestIssue(err))
	}
	if !pluginIDRe.MatchString(mf.ID) || !reportVersion.MatchString(mf.Version) || mf.Runtime.Kind != strings.TrimSpace(mf.Runtime.Kind) {
		return nil, errors.New("invalid plugin ID, version or runtime")
	}
	if !VersionSatisfies(version, mf.Engines.Gode) {
		return nil, errors.New("minimum Gode version not satisfied")
	}
	code := sha256.New()
	fmt.Fprintf(code, "manifest:%x\n", sha256.Sum256(raw))
	if mf.Runtime.Kind == "stdio-rpc" {
		rel, err := developmentEntry(mf, base)
		if err != nil {
			return nil, err
		}
		if err = streamProgram(ctx, root, rel, code); err != nil {
			return nil, err
		}
	}
	_, web, err := webPackage(base, mf)
	if err != nil {
		return nil, errors.New("invalid WebView resource list, contents or paths")
	}
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	b := &DevelopmentBuild{dir: base, manifest: mf, version: version, caps: slices.Clone(caps), code: fmt.Sprintf("%x", code.Sum(nil)), web: web}
	support := mf.CapabilityProfile().Compatibility(caps)
	b.Report = DevelopmentReport{ID: mf.ID, Version: mf.Version, Protocol: max(1, mf.Engines.Protocol), Platform: PlatformKey("", ""), Runtime: mf.Runtime.Kind,
		Digest: digest([]byte(b.code + ":" + web)), Permissions: DeveloperGrant{}.RequestedPermissions(b), Support: support, Compatible: support != "unsupported", Isolation: Isolation(slices.Contains(caps, gp.CapabilityWebView))}
	for _, e := range mf.Contributes.Editors {
		b.addSupport("editors", e.ID, e.Renderers)
	}
	for _, p := range mf.Contributes.Panels {
		b.addSupport("panels", p.ID, p.Renderers)
	}
	return b, nil
}

func (b *DevelopmentBuild) addSupport(point, id string, renderers []gp.RendererSpec) {
	kind := gp.CapabilityEditor
	if point == "panels" {
		kind = gp.CapabilityPanel
	}
	entry := ProviderSupport{Point: point, ID: id}
	for _, r := range renderers {
		require := gp.CapabilityNative
		if r.Kind == "webview" {
			require = gp.CapabilityWebView
		}
		missing := false
		for _, c := range append([]string{gp.CapabilitySurface, kind, require}, r.Requires...) {
			if !slices.Contains(b.caps, c) {
				missing = true
				if !slices.Contains(entry.Missing, c) {
					entry.Missing = append(entry.Missing, c)
				}
			}
		}
		if !missing {
			entry.Renderer = r.Kind
			break
		}
	}
	b.Report.Providers = append(b.Report.Providers, entry)
}

// A validator can name the failing field without echoing an untrusted
// value, the full source path or credential-bearing URLs.
func manifestIssue(err error) string {
	text := strings.SplitN(err.Error(), "\"", 2)[0]
	if len(text) > 150 {
		text = text[:150]
	}
	if strings.ContainsAny(text, "\r\n\\") {
		return "check fields, capability and permission declarations"
	}
	return strings.TrimSpace(text)
}
func publicPermissions(perms []string) []string {
	out := make([]string, 0, len(perms))
	for _, p := range perms {
		switch p {
		case gp.PermissionDocumentRead, gp.PermissionDocumentWrite, gp.PermissionStorage, gp.PermissionWebView, gp.PermissionWorkspaceRead, "workspace:write", "secrets:read-write", "mcp:register", "ai:invoke", "workflow:run":
			out = append(out, p)
		default:
			if strings.HasPrefix(p, "network:") {
				out = append(out, "network:[redacted]")
			} else {
				out = append(out, "custom:[redacted]")
			}
		}
	}
	return out
}

func developmentEntry(mf gp.Manifest, dir string) (string, error) {
	full, err := ResolveEntry(mf, dir, "", "")
	if err != nil {
		return "", fmt.Errorf("runtime.entry unavailable for %s", PlatformKey("", ""))
	}
	rel, err := filepath.Rel(dir, full)
	if err != nil || !filepath.IsLocal(rel) || rel == "." || strings.ContainsAny(rel, ":\x00") {
		return "", errors.New("unsafe runtime.entry")
	}
	if rel == ManifestFilename || strings.HasPrefix(filepath.ToSlash(rel), "ui/") {
		return "", errors.New("runtime.entry collides with package metadata")
	}
	return rel, nil
}

func streamProgram(ctx context.Context, root *os.Root, rel string, w io.Writer) error {
	var before os.FileInfo
	var err error
	for current := rel; ; {
		info, e := root.Lstat(current)
		if e != nil || info.Mode()&os.ModeSymlink != 0 {
			return errors.New("runtime.entry must not contain links")
		}
		if current == rel {
			before = info
		}
		if current = filepath.Dir(current); current == "." {
			break
		}
	}
	if !before.Mode().IsRegular() || before.Size() < 1 || before.Size() > maxExtractedFileBytes {
		return errors.New("invalid or oversized executable")
	}
	if runtime.GOOS != "windows" && before.Mode().Perm()&0111 == 0 {
		return errors.New("runtime.entry is not executable")
	}
	f, err := root.Open(rel)
	if err != nil {
		return errors.New("unable to open runtime.entry")
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil || !os.SameFile(before, info) {
		return errors.New("runtime.entry changed while opening")
	}
	buf := make([]byte, 128<<10)
	var total int64
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		n, e := f.Read(buf)
		total += int64(n)
		if total > before.Size() {
			return errors.New("program changed during build")
		}
		if n > 0 {
			if _, err = w.Write(buf[:n]); err != nil {
				return errors.New("copying runtime.entry failed")
			}
		}
		if e == io.EOF {
			break
		}
		if e != nil {
			return errors.New("reading runtime.entry failed")
		}
	}
	after, err := f.Stat()
	if err != nil || total != before.Size() || !before.ModTime().Equal(after.ModTime()) {
		return errors.New("unstable program")
	}
	return nil
}

type developmentSnapshot struct {
	dir     string
	build   *DevelopmentBuild
	cleanup func()
}

func (s *developmentSnapshot) close() {
	if s != nil {
		s.cleanup()
	}
}

// Build a private package from the declared inventory only. Re-inspect
// the staged bytes, including the manifest, before granting any authority.
func (b *DevelopmentBuild) stage(ctx context.Context) (snap *developmentSnapshot, err error) {
	dir, err := os.MkdirTemp("", "gode-dev-package-*")
	if err != nil {
		return nil, errors.New("cannot allocate development snapshot")
	}
	remove := sync.OnceFunc(func() {
		_ = filepath.WalkDir(dir, func(name string, d os.DirEntry, err error) error {
			if err == nil && d.Type()&os.ModeSymlink == 0 {
				if d.IsDir() {
					_ = os.Chmod(name, 0700)
				} else {
					_ = os.Chmod(name, 0600)
				}
			}
			return nil
		})
		_ = os.RemoveAll(dir)
	})
	defer func() {
		if snap == nil {
			remove()
		}
	}()
	src, err := os.OpenRoot(b.dir)
	if err != nil {
		return nil, errors.New("source unavailable")
	}
	defer src.Close()
	files, _, err := webPackage(b.dir, b.manifest)
	if err != nil {
		return nil, errors.New("unavailable page resources")
	}
	if files == nil {
		files = map[string]string{}
	}
	raw, err := readPageFile(src, ManifestFilename, 1<<20)
	if err != nil {
		return nil, errors.New("manifest changed")
	}
	files[ManifestFilename] = string(raw)
	for name, content := range files {
		dest := filepath.Join(dir, filepath.FromSlash(name))
		if err = os.MkdirAll(filepath.Dir(dest), 0700); err != nil {
			return nil, err
		}
		if err = os.WriteFile(dest, []byte(content), 0400); err != nil {
			return nil, err
		}
	}
	if b.manifest.Runtime.Kind == "stdio-rpc" {
		rel, err := developmentEntry(b.manifest, b.dir)
		if err != nil {
			return nil, err
		}
		dest := filepath.Join(dir, rel)
		if err = os.MkdirAll(filepath.Dir(dest), 0700); err != nil {
			return nil, err
		}
		f, err := os.OpenFile(dest, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0500)
		if err != nil {
			return nil, errors.New("cannot stage program")
		}
		err = streamProgram(ctx, src, rel, f)
		closeErr := f.Close()
		if err != nil || closeErr != nil {
			return nil, errors.New("incomplete program snapshot")
		}
	}
	verified, err := InspectDevelopment(ctx, dir, b.version, b.caps)
	if err != nil || verified.Report.Digest != b.Report.Digest {
		return nil, errors.New("snapshot differs from the approved build")
	}
	if runtime.GOOS != "windows" {
		err = filepath.WalkDir(dir, func(p string, d os.DirEntry, e error) error {
			if e != nil {
				return e
			}
			if d.IsDir() {
				return os.Chmod(p, 0500)
			}
			return nil
		})
		if err != nil {
			return nil, err
		}
	}
	return &developmentSnapshot{dir: dir, build: b, cleanup: remove}, nil
}

// Short manifest summaries are also suitable for the developer window.
func (b *DevelopmentBuild) JSON() ([]byte, error) { return json.MarshalIndent(b.Report, "", "  ") }

// DevelopmentLaunch belongs only to the primary window created by the CLI.
type DevelopmentLaunch struct {
	Build        *DevelopmentBuild
	Watch, Debug bool
	Approved     string
	Workspace    string
}

func (m *Manager) InspectDevelopment(ctx context.Context, dir, version string) (*DevelopmentBuild, error) {
	return InspectDevelopment(ctx, dir, version, m.hostCapabilities)
}
