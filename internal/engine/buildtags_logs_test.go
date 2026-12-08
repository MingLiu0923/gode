package engine

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"gode/internal/lsp"
)

func TestExtractGoBuildTags(t *testing.T) {
	cases := []struct {
		name string
		src  string
		want []string
	}{
		{
			name: "wireinject go:build and +build",
			src:  "//go:build wireinject\n// +build wireinject\n\npackage main\n",
			want: []string{"wireinject"},
		},
		{
			name: "legacy +build only",
			src:  "// +build wireinject\n\npackage main\n",
			want: []string{"wireinject"},
		},
		{
			name: "negated wireinject already satisfied",
			src:  "//go:build !wireinject\n// +build !wireinject\n\npackage main\n",
			want: nil,
		},
		{
			name: "compound custom tag with negated default-false tag",
			src:  "//go:build integration && !short\n\npackage main\n",
			want: []string{"integration"},
		},
		{
			name: "or expression picks minimal custom tag",
			src:  "//go:build wireinject || (alpha && beta)\n\npackage main\n",
			want: []string{"wireinject"},
		},
		{
			name: "ignore tag is skipped",
			src:  "//go:build ignore\n\npackage main\n",
			want: nil,
		},
		{
			name: "normal file without build tags",
			src:  "package main\n\nfunc main() {}\n",
			want: nil,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := extractGoBuildTags(tc.src)
			if !slices.Equal(got, tc.want) {
				t.Fatalf("extractGoBuildTags = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestBuildTagsAlreadyConfigured(t *testing.T) {
	t.Setenv("GOFLAGS", "")
	cfg := lsp.GoplsConfig()
	if buildTagsAlreadyConfigured([]string{"wireinject"}, cfg) {
		t.Fatalf("expected wireinject not configured by default")
	}

	cfgWithFlags := lsp.GoplsConfig()
	cfgWithFlags.Settings = map[string]any{"buildFlags": []string{"-tags=wireinject,integration"}}
	if !buildTagsAlreadyConfigured([]string{"wireinject"}, cfgWithFlags) {
		t.Fatalf("expected wireinject configured via Settings.buildFlags")
	}

	t.Setenv("GOFLAGS", "-mod=readonly -tags=wireinject")
	if !buildTagsAlreadyConfigured([]string{"wireinject"}, cfg) {
		t.Fatalf("expected wireinject configured via GOFLAGS")
	}
}

func TestEngineLogBufferAndUnreadCounts(t *testing.T) {
	eng, err := New(t.TempDir(), "headless")
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	defer eng.Close()

	eng.Log("info", "LSP", "started", "gopls ready")
	eng.LogAt("error", "Navigation", "Jump failed", "no package metadata for file", "/tmp/init.go", 34)
	eng.Log("warn", "Git", "Slow fetch", "network timeout")

	total, unread := eng.ErrorLogCount()
	if total != 2 || unread != 2 {
		t.Fatalf("ErrorLogCount = (%d, %d), want (2, 2)", total, unread)
	}

	logs := eng.Logs()
	if len(logs) != 3 {
		t.Fatalf("len(Logs) = %d, want 3", len(logs))
	}
	// Newest-first ordering.
	if logs[0].Source != "Git" || logs[1].FilePath != "/tmp/init.go" || logs[1].Line != 34 {
		t.Fatalf("unexpected log order/fields: %+v", logs)
	}

	eng.MarkLogsRead()
	total, unread = eng.ErrorLogCount()
	if total != 2 || unread != 0 {
		t.Fatalf("after MarkLogsRead: ErrorLogCount = (%d, %d), want (2, 0)", total, unread)
	}

	eng.ClearLogs()
	if len(eng.Logs()) != 0 {
		t.Fatalf("expected 0 logs after ClearLogs")
	}
}

func TestWireInjectFileNavigationWithRealGopls(t *testing.T) {
	if lsp.ResolveBinary("gopls") == "" {
		t.Skip("gopls not installed in PATH")
	}

	ws := t.TempDir()
	mustWrite := func(rel, content string) string {
		t.Helper()
		full := filepath.Join(ws, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
		return full
	}

	mustWrite("go.mod", "module example.com/wiredemo\n\ngo 1.24\n")
	svcFile := mustWrite("pkg/svc/svc.go", `package svc

type Greeter interface {
	Greet() string
}

type DefaultGreeter struct{}

func NewGreeter() Greeter {
	return &DefaultGreeter{}
}

func (g *DefaultGreeter) Greet() string {
	return "hello"
}
`)
	initSrc := `//go:build wireinject
// +build wireinject

package main

import "example.com/wiredemo/pkg/svc"

type App struct {
	greeter svc.Greeter
}

func InitApp() *App {
	g := svc.NewGreeter()
	return &App{greeter: g}
}
`
	initFile := mustWrite("cmd/web/init.go", initSrc)
	wireGenFile := mustWrite("cmd/web/wire_gen.go", `//go:build !wireinject
// +build !wireinject

package main

import "example.com/wiredemo/pkg/svc"

type App struct {
	greeter svc.Greeter
}

func InitApp() *App {
	return &App{greeter: svc.NewGreeter()}
}
`)

	eng, err := New(ws, "headless")
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	defer eng.Close()
	eng.ConfigureLSPs([]lsp.ServerConfig{lsp.GoplsConfig()})
	eng.SetAutoStartLSP(true)

	initDoc, err := eng.GetOrOpenDocument(initFile)
	if err != nil {
		t.Fatalf("GetOrOpenDocument(init.go): %v", err)
	}
	wireGenDoc, err := eng.GetOrOpenDocument(wireGenFile)
	if err != nil {
		t.Fatalf("GetOrOpenDocument(wire_gen.go): %v", err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	// Jump from `svc.NewGreeter` inside //go:build wireinject init.go.
	off := strings.Index(initSrc, "NewGreeter")
	if off < 0 {
		t.Fatalf("missing NewGreeter in initSrc")
	}
	locs, err := eng.DefinitionAtOffset(ctx, initDoc, off+2)
	if err != nil {
		t.Fatalf("DefinitionAtOffset in wireinject init.go failed: %v", err)
	}
	if len(locs) == 0 || filepath.Clean(locs[0].Path) != filepath.Clean(svcFile) {
		t.Fatalf("DefinitionAtOffset in init.go = %+v, want %s", locs, svcFile)
	}

	// SmartDefinitionAtOffset on `svc.Greeter` interface inside init.go resolves straight to implementation!
	ifaceOff := strings.Index(initSrc, "Greeter")
	smartRes, err := eng.SmartDefinitionAtOffset(ctx, initDoc, ifaceOff+2)
	if err != nil {
		t.Fatalf("SmartDefinitionAtOffset in wireinject init.go failed: %v", err)
	}
	if smartRes == nil || smartRes.Direct == nil || filepath.Clean(smartRes.Direct.Path) != filepath.Clean(svcFile) {
		t.Fatalf("SmartDefinitionAtOffset in init.go = %+v, want %s", smartRes, svcFile)
	}

	// Meanwhile, normal !wireinject wire_gen.go continues to navigate cleanly on default gopls!
	genOff := strings.Index(wireGenDoc.Buffer.String(), "NewGreeter")
	genLocs, err := eng.DefinitionAtOffset(ctx, wireGenDoc, genOff+2)
	if err != nil {
		t.Fatalf("DefinitionAtOffset in wire_gen.go failed: %v", err)
	}
	if len(genLocs) == 0 || filepath.Clean(genLocs[0].Path) != filepath.Clean(svcFile) {
		t.Fatalf("DefinitionAtOffset in wire_gen.go = %+v, want %s", genLocs, svcFile)
	}
}
