package cli

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"gode/internal/plugins"
)

func TestPluginCLIParsing(t *testing.T) {
	for _, args := range [][]string{{"dev", "local", "--watch", "--debug"}, {"dev", "--watch", "local", "--debug"}, {"dev", "--debug", "--watch", "local"}} {
		cfg, err := parsePluginArgs(args)
		if err != nil || !cfg.watch || !cfg.debug || cfg.dir != "local" {
			t.Fatal(cfg, err)
		}
	}
	for _, args := range [][]string{{}, {"validate"}, {"dev", "a", "b"}, {"test", "a", "--debug"}, {"dev", "--watch"}, {"validate", "a", "--approve", "abc"}, {"unknown", "a"}, {"validate", "--watch", "a"}, {"dev", "a", "--approve", "not-a-digest"}} {
		if _, err := parsePluginArgs(args); err == nil {
			t.Errorf("accepted %v", args)
		}
	}
}
func TestPluginValidateIsReadOnlyAndTestRequiresExplicitApproval(t *testing.T) {
	dir := t.TempDir()
	mf := `{"id":"demo.form","version":"1.0.0","name":"Local","runtime":{"kind":"stdio-rpc","entry":{"any":"run"}},"engines":{"protocol":1},"permissions":["document:read"],"contributes":{"editors":[{"id":"sample","title":"Form","access":"read","source":"text","extensions":[".abc"],"renderers":[{"kind":"native"}]}]}}`
	put := func(name, data string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, name), []byte(data), 0700); err != nil {
			t.Fatal(err)
		}
	}
	put("gode-plugin.json", mf)
	put("run", "#!/bin/sh\ntouch called\nexit 1\n")
	var out, errOut bytes.Buffer
	run := func(args ...string) int {
		out.Reset()
		errOut.Reset()
		return runPlugin(t.Context(), args, strings.NewReader("no\n"), &out, &errOut, nil)
	}
	if code := run("validate", dir, "--json"); code != 0 {
		t.Fatal(code, errOut.String())
	}
	var r struct {
		ID, SHA256 string
		Compatible bool
	}
	if err := json.Unmarshal(out.Bytes(), &r); err != nil || r.ID != "demo.form" || len(r.SHA256) != 64 || !r.Compatible || strings.Contains(out.String(), dir) {
		t.Fatal(r, out.String(), err)
	}
	if run("test", dir) == 0 || run("test", dir, "--approve", strings.Repeat("a", 64)) == 0 {
		t.Fatal("test started without consent")
	}
	if files, _ := os.ReadDir(dir); len(files) != 2 {
		t.Fatal("validation changed directory")
	}
	put("gode-plugin.json", strings.Replace(mf, `"kind":"native"`, `"kind":"native","requires":["ui.future/2"]`, 1))
	if run("validate", dir, "--json") == 0 || !strings.Contains(out.String(), "ui.future/2") {
		t.Fatal(out.String(), errOut.String())
	}
	put("gode-plugin.json", strings.Replace(mf, `"any":"run"`, `"any":"../private-credential"`, 1))
	if run("validate", dir) == 0 || strings.Contains(errOut.String(), "private-credential") || strings.Contains(errOut.String(), dir) {
		t.Fatal("unsafe or misleading failure", errOut.String())
	}
}

func TestPluginDevelopmentUsesACopyAndCleansPartialWorkspace(t *testing.T) {
	dir, scratch := t.TempDir(), t.TempDir()
	for _, name := range []string{"TMPDIR", "TMP", "TEMP"} {
		t.Setenv(name, scratch)
	}
	for _, name := range []string{"gode-plugin.json", "gode-plugin.test.json", "app.properties"} {
		raw, err := os.ReadFile(filepath.Join("../../examples/plugins/properties", name))
		if err != nil {
			t.Fatal(err)
		}
		if err = os.WriteFile(filepath.Join(dir, name), raw, 0600); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Mkdir(filepath.Join(dir, "bin"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "bin", "properties.exe"), []byte("do not run"), 0700); err != nil {
		t.Fatal(err)
	}
	b, err := plugins.InspectDevelopment(t.Context(), dir, "dev", plugins.DesktopCapabilities(false))
	if err != nil {
		t.Fatal(err)
	}
	path, err := developmentWorkspace(b)
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(path)
	if items, err := os.ReadDir(path); err != nil || len(items) != 1 || items[0].Name() != "app.properties" {
		t.Fatal("unexpected lab contents", items, err)
	}
	if err := os.WriteFile(filepath.Join(path, "app.properties"), []byte("private edit"), 0600); err != nil {
		t.Fatal(err)
	}
	if original, err := os.ReadFile(filepath.Join(dir, "app.properties")); err != nil || !bytes.Contains(original, []byte("localhost")) {
		t.Fatal("developer source changed")
	}
	spec := `{"cases":[{"providerId":"properties","sample":"app.properties"},{"providerId":"properties","sample":"missing.properties"}]}`
	if err := os.WriteFile(filepath.Join(dir, "gode-plugin.test.json"), []byte(spec), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := developmentWorkspace(b); err == nil {
		t.Fatal("accepted incomplete sample set")
	}
	if items, err := os.ReadDir(scratch); err != nil || len(items) != 1 || items[0].Name() != filepath.Base(path) {
		t.Fatal("partial workspace was left on disk", items, err)
	}
}
