package plugins

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	gp "gode/pkg/godeplugin"
)

const DevelopmentTests = "gode-plugin.test.json"

type ReplayEvent struct {
	Type    string          `json:"type"`
	NodeID  string          `json:"nodeId"`
	Payload json.RawMessage `json:"payload"`
}
type ReplayCase struct {
	ProviderID string       `json:"providerId"`
	Sample     string       `json:"sample"`
	Event      *ReplayEvent `json:"event,omitempty"`
	WebEvent   *ReplayEvent `json:"webEvent,omitempty"`
	Cell       *struct {
		Row    int    `json:"row"`
		Column int    `json:"column"`
		Kind   string `json:"kind"`
		Value  string `json:"value"`
	} `json:"cell,omitempty"`
}
type ReplaySuite struct {
	Cases []ReplayCase `json:"cases"`
}
type ReplayResult struct {
	ID     string          `json:"id"`
	Digest string          `json:"sha256"`
	Cases  []ReplayOutcome `json:"cases"`
}
type ReplayOutcome struct {
	Provider string   `json:"provider"`
	Checks   []string `json:"checks"`
}

// Sample names are local to the developer's package. Nothing is discovered
// by walking a user's project. No arbitrary paths or fixture executables.
func (b *DevelopmentBuild) Samples() (ReplaySuite, error) {
	var suite ReplaySuite
	root, err := os.OpenRoot(b.dir)
	if err != nil {
		return suite, errors.New("cannot open test inventory")
	}
	defer root.Close()
	if _, err = root.Lstat(DevelopmentTests); errors.Is(err, os.ErrNotExist) {
		for _, e := range b.manifest.Contributes.Editors {
			for _, suffix := range e.Extensions {
				name := "sample" + suffix
				if _, err = root.Lstat(name); err == nil {
					suite.Cases = append(suite.Cases, ReplayCase{ProviderID: e.ID, Sample: name})
				}
			}
		}
	} else {
		raw, err := readPageFile(root, DevelopmentTests, 1<<20)
		if err != nil || !json.Valid(raw) {
			return suite, errors.New("invalid gode-plugin.test.json")
		}
		d := json.NewDecoder(bytes.NewReader(raw))
		d.DisallowUnknownFields()
		if d.Decode(&suite) != nil {
			return suite, errors.New("invalid replay fields")
		}
	}
	if len(suite.Cases) > 32 {
		return suite, errors.New("at most 32 replay cases")
	}
	for _, c := range suite.Cases {
		if c.Sample == "" || !filepath.IsLocal(c.Sample) || filepath.Base(c.Sample) != c.Sample || strings.ContainsAny(c.Sample, "\\:/") || strings.HasPrefix(c.Sample, ".") || !gp.ValidSurfaceID(c.Sample) || (c.Event != nil || c.WebEvent != nil) && c.Cell != nil {
			return ReplaySuite{}, errors.New("invalid sample name or ambiguous event")
		}
		ok := slices.ContainsFunc(b.manifest.Contributes.Editors, func(e gp.EditorContribution) bool {
			return e.ID == c.ProviderID && slices.ContainsFunc(e.Extensions, func(ext string) bool { return strings.HasSuffix(strings.ToLower(c.Sample), ext) })
		})
		if !ok {
			return ReplaySuite{}, errors.New("sample is not matched by its provider")
		}
	}
	return suite, nil
}

func (b *DevelopmentBuild) ReadSample(c ReplayCase) ([]byte, error) {
	if !filepath.IsLocal(c.Sample) || filepath.Base(c.Sample) != c.Sample || strings.ContainsAny(c.Sample, "\\:/") {
		return nil, errors.New("invalid test file")
	}
	root, err := os.OpenRoot(b.dir)
	if err != nil {
		return nil, errors.New("sample root unavailable")
	}
	defer root.Close()
	raw, err := readPageFile(root, c.Sample, gp.MaxDocumentBytes)
	if err != nil {
		return nil, errors.New("sample must be a regular package file up to 64 MiB")
	}
	return raw, nil
}

// Each run has its own installation, child home and test files. These
// restrictions limit the host's grants. They are not an OS process sandbox.
func ReplayDevelopment(ctx context.Context, b *DevelopmentBuild, g DeveloperGrant) (ReplayResult, error) {
	var report ReplayResult
	if !g.Allows(b) {
		return report, ErrDevelopmentTrust
	}
	suite, err := b.Samples()
	if err != nil {
		return report, err
	}
	if len(suite.Cases) == 0 && len(b.manifest.Contributes.Editors) > 0 {
		return report, errors.New("no replay cases: provide gode-plugin.test.json or sample.<extension>")
	}
	dir, err := os.MkdirTemp("", "gode-plugin-test-*")
	if err != nil {
		return report, errors.New("test workspace unavailable")
	}
	defer os.RemoveAll(dir)
	report.ID, report.Digest = b.Report.ID, b.Report.Digest
	for i, c := range suite.Cases {
		r := ReplayOutcome{Provider: c.ProviderID}
		err := runReplayCase(ctx, b, g, c, filepath.Join(dir, fmt.Sprint(i)), &r)
		report.Cases = append(report.Cases, r)
		if err != nil {
			return report, fmt.Errorf("case %d after %d checks: %s", i+1, len(r.Checks), outcome(err))
		}
	}
	if len(suite.Cases) == 0 || len(b.manifest.Contributes.Panels) > 0 {
		m, err := replayManager(ctx, b, g, filepath.Join(dir, "panels"))
		if err != nil {
			return report, err
		}
		defer m.Close()
		if len(b.manifest.Contributes.Panels) == 0 {
			report.Cases = append(report.Cases, ReplayOutcome{Provider: b.manifest.ID, Checks: []string{"manifest", "activate"}})
		}
		for _, p := range m.Registry().Panels.Entries() {
			s, err := m.OpenPanel(ctx, p.ExtensionRef)
			if err != nil {
				return report, errors.New("panel initialization failed")
			}
			_, err = s.View(ctx, "main")
			if err != nil {
				return report, errors.New("panel view failed")
			}
			if err = s.Close(ctx, "clean"); err != nil {
				return report, errors.New("panel close failed")
			}
			report.Cases = append(report.Cases, ReplayOutcome{Provider: p.ID, Checks: []string{"panel", "view", "close"}})
		}
	}
	return report, nil
}

func replayManager(ctx context.Context, b *DevelopmentBuild, g DeveloperGrant, parent string) (*Manager, error) {
	if err := os.MkdirAll(parent, 0700); err != nil {
		return nil, errors.New("test root unavailable")
	}
	m := NewManager(ManagerOptions{UserPluginsDir: filepath.Join(parent, "plugins"), AssetCacheDir: filepath.Join(parent, "assets"), HostCapabilities: b.caps})
	tx, err := m.PrepareDevelopment(ctx, b, g)
	if err != nil {
		m.Close()
		return nil, err
	}
	defer tx.Abort()
	if err = tx.Seal(); err == nil {
		err = tx.Probe(ctx)
	}
	if err == nil {
		err = tx.Finish()
	}
	if err != nil {
		tx.Abort()
		m.Close()
		return nil, err
	}
	return m, nil
}
func replayInput(ctx context.Context, s *EditorSession, v gp.ViewResult, c ReplayCase) (gp.EventRequest, error) {
	event := gp.EventRequest{ViewID: "main", BaseRevision: v.Revision, ViewVersion: v.ViewVersion}
	if s.Renderer() == "webview" && c.WebEvent != nil {
		c.Event = c.WebEvent
	}
	if c.Event != nil {
		event.NodeID, event.Type, event.Payload = c.Event.NodeID, c.Event.Type, c.Event.Payload
		return event, nil
	}
	if c.Cell == nil {
		return event, nil
	}
	var grid string
	var find func(*gp.Node)
	find = func(n *gp.Node) {
		if n.Type == "grid" && grid == "" {
			grid = n.ID
		}
		for i := range n.Children {
			find(&n.Children[i])
		}
	}
	find(v.Root)
	a := c.Cell
	page, err := s.Query(ctx, gp.RangeRequest{ViewID: "main", ViewVersion: v.ViewVersion, Revision: v.Revision, NodeID: grid, Row: a.Row, Col: a.Column, Rows: 1, Cols: 1})
	if err != nil || len(page.Rows) != 1 || len(page.Columns) != 1 {
		return event, ErrDevelopmentRestore
	}
	event.NodeID, event.Type = grid, "grid.edit"
	event.Payload, err = json.Marshal(gp.GridEditPayload{Edits: []gp.GridEdit{{RowID: page.Rows[0].ID, ColumnID: page.Columns[0].ID, Kind: a.Kind, Value: a.Value}}})
	return event, err
}

func runReplayCase(ctx context.Context, b *DevelopmentBuild, g DeveloperGrant, c ReplayCase, dir string, r *ReplayOutcome) error {
	data, err := b.ReadSample(c)
	if err != nil {
		return err
	}
	m, err := replayManager(ctx, b, g, dir)
	if err != nil {
		return err
	}
	defer m.Close()
	workspace := filepath.Join(dir, "workspace")
	if err = os.Mkdir(workspace, 0700); err != nil {
		return err
	}
	fixture := filepath.Join(workspace, c.Sample)
	if err = os.WriteFile(fixture, data, 0600); err != nil {
		return err
	}
	e, ok := m.Registry().Editors.Lookup(b.manifest.ID, c.ProviderID)
	if !ok {
		return ErrDevelopmentCompatibility
	}
	s, err := m.OpenEditor(ctx, e.ExtensionRef, c.Sample, data, false)
	if err != nil {
		return err
	}
	defer s.Close(ctx, "clean")
	v, err := s.View(ctx, "main")
	if err != nil {
		return err
	}
	r.Checks = append(r.Checks, "handshake", "snapshot", "view")
	// Hold just this test instance's writer. A deadline must release the
	// request without sending a partial frame or poisoning later operations.
	p := s.owner.instance
	select {
	case p.writer <- struct{}{}:
	case <-ctx.Done():
		return ctx.Err()
	}
	deadline, cancel := context.WithTimeout(ctx, 15*time.Millisecond)
	err = s.call(deadline, gp.MethodSurfaceStatus, gp.StatusRequest{SessionID: s.id}, nil)
	cancel()
	<-p.writer
	if !errors.Is(err, context.DeadlineExceeded) || !s.Alive() {
		return ErrDevelopmentRestore
	}
	r.Checks = append(r.Checks, "timeout")
	if s.readOnly {
		if _, err = s.Write(ctx, "save", func([]byte) error { return nil }); err == nil {
			return ErrDevelopmentRestore
		}
		r.Checks = append(r.Checks, "read-only")
		return nil
	}
	event, err := replayInput(ctx, s, v, c)
	if err != nil {
		return err
	}
	if event.Type != "" {
		ack, err := s.Event(ctx, event)
		if err != nil {
			return err
		}
		event.SessionID, event.OpID = s.id, ack.OpID
		var duplicate gp.EventResult
		if err = s.call(ctx, gp.MethodSurfaceEvent, event, &duplicate); err != nil || duplicate.OpID != ack.OpID || duplicate.State != ack.State || ack.Revision != 1 {
			return ErrDevelopmentRestore
		}
		r.Checks = append(r.Checks, "edit", "duplicate")
	}
	refusal := errors.New("injected failure")
	if ok, err := s.Write(ctx, "save", func([]byte) error { return refusal }); ok || !errors.Is(err, refusal) {
		return ErrDevelopmentRestore
	}
	r.Checks = append(r.Checks, "write-failure")
	backup := filepath.Join(dir, "confirmed.snapshot")
	if ok, err := s.Write(ctx, "backup", func(buf []byte) error {
		if event.Type != "" && bytes.Equal(data, buf) {
			return ErrDevelopmentRestore
		}
		return os.WriteFile(backup, buf, 0600)
	}); !ok || err != nil {
		return ErrDevelopmentRestore
	}
	r.Checks = append(r.Checks, "backup")
	external := []byte("external test edit")
	if err = os.WriteFile(fixture, external, 0600); err != nil {
		return err
	}
	conflict := errors.New("external change")
	ok, err = s.Write(ctx, "save", func(next []byte) error {
		current, err := os.ReadFile(fixture)
		if err != nil || !bytes.Equal(current, data) {
			return conflict
		}
		return atomicWriteFile(fixture, next, 0600)
	})
	if ok || !errors.Is(err, conflict) {
		return ErrDevelopmentRestore
	}
	if raw, err := os.ReadFile(fixture); err != nil || !bytes.Equal(raw, external) {
		return ErrDevelopmentRestore
	}
	r.Checks = append(r.Checks, "external-change")
	// Commit to a separate temporary sink. Losing the plugin between the
	// atomic replacement and finishSave must never replay the host write.
	destination := filepath.Join(dir, "committed.snapshot")
	writes := 0
	exited := false
	ok, err = s.Write(ctx, "save", func(next []byte) error {
		writes++
		if err := atomicWriteFile(destination, next, 0600); err != nil {
			return err
		}
		p.mu.Lock()
		done := p.shutdownDone
		if p.cmd != s.cmd || !p.activeLocked(s.cmd) {
			p.mu.Unlock()
			return errInstanceRetired
		}
		killCmdProcGroup(s.cmd)
		p.mu.Unlock()
		select {
		case <-done:
			exited = true
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(5 * time.Second):
			return ErrDevelopmentRestore
		}
		return nil
	})
	if !ok || err == nil || !exited || writes != 1 || s.Alive() {
		return ErrDevelopmentRestore
	}
	s.Retire()
	r.Checks = append(r.Checks, "process-exit", "lost-save-ack")
	image, err := os.ReadFile(backup)
	if err != nil {
		return err
	}
	if committed, err := os.ReadFile(destination); err != nil || !bytes.Equal(committed, image) {
		return ErrDevelopmentRestore
	}
	replacement, err := m.OpenEditor(ctx, e.ExtensionRef, c.Sample, image, false)
	if err != nil {
		return err
	}
	defer replacement.Close(ctx, "clean")
	if _, err = replacement.View(ctx, "main"); err != nil {
		return err
	}
	if ok, err = replacement.Write(ctx, "copy", func(data []byte) error {
		if !bytes.Equal(data, image) {
			return ErrDevelopmentRestore
		}
		return nil
	}); !ok || err != nil {
		return ErrDevelopmentRestore
	}
	r.Checks = append(r.Checks, "recover")
	return nil
}
