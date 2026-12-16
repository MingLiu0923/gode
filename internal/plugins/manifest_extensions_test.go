package plugins

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"gode/pkg/godeplugin"
)

func loadExtensionJSON(t *testing.T, body string) (godeplugin.Manifest, error) {
	t.Helper()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, ManifestFilename), []byte(body), 0600); err != nil {
		t.Fatal(err)
	}
	return LoadManifest(dir)
}

func TestLoadManifestExtensionShape(t *testing.T) {
	const prefix = `{"id":"test.sample","name":"Sample","version":"1","engines":{"protocol":1},
		"runtime":{"kind":"stdio-rpc","entry":{"any":"bin/sample"}},"contributes":{`
	const panel = `"panels":[{"id":"tools","title":"Tools","location":"sidebar","renderers":[{"kind":"native"}]}]`
	for _, tc := range []struct{ name, fields, want string }{
		{"null provider list", `"editors":null`, "editors"},
		{"empty provider list", `"panels":[]`, "panels"},
		{"invalid provider list", `"editors":{}`, "editors"},
		{"duplicate provider list", panel + "," + panel, "panels"},
		{"duplicate masked by null", panel + `,"panels":null`, "panels"},
		{"null list and duplicate v1 key", `"editors":null,"unknown":1,"unknown":2`, "unknown"},
		{"wrong provider case", strings.Replace(panel, `"panels"`, `"Panels"`, 1), "Panels"},
		{"null optional list", panel + `,"menus":null`, "menus"},
		{"provider typo", strings.Replace(panel, `"id"`, `"extra":true,"id"`, 1), "extra"},
		{"renderer typo", strings.Replace(panel, `"kind"`, `"script":"x","kind"`, 1), "script"},
		{"wrong field case", strings.Replace(panel, `"title"`, `"Title"`, 1), "Title"},
		{"null requires", strings.Replace(panel, `"kind"`, `"requires":null,"kind"`, 1), "requires"},
		{"native entry", strings.Replace(panel, `"kind"`, `"entry":"","kind"`, 1), "entry"},
		{"duplicate member", strings.Replace(panel, `"id"`, `"id":"bad","id"`, 1), "id"},
		{"subscriptions alone", `"subscriptions":[{"topic":"theme.changed","scope":"window"}]`, "contributes"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := loadExtensionJSON(t, prefix+tc.fields+"}}")
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("want error identifying %q, got %v", tc.want, err)
			}
		})
	}
	if _, err := loadExtensionJSON(t, strings.Replace(prefix, `"runtime"`, `"permissions":null,"runtime"`, 1)+panel+"}}"); err == nil || !strings.Contains(err.Error(), "permissions") {
		t.Fatalf("null permissions: %v", err)
	}
	if _, err := loadExtensionJSON(t, prefix+panel+`,"commands":[{"id":"help","title":"Help","future":true}],"future":{"something":true}}}`); err != nil {
		t.Fatalf("legacy and unknown contribution fields in a mixed plugin: %v", err)
	}
	if _, err := loadExtensionJSON(t, strings.Replace(prefix, `"contributes"`, `"Contributes"`, 1)+panel+`,"menus":null}}`); err == nil {
		t.Fatal("a case-folded v1 field bypassed the new array checks")
	}
}

func TestLoadManifestKeepsV1Compatibility(t *testing.T) {
	for _, runtime := range []string{`{"kind":"declarative"}`, `{"kind":"stdio-rpc","entry":{"any":"dummy"}}`} {
		body := `{"id":"test.legacy","name":"Legacy","version":"dev","unrelated":true,"runtime":` + runtime + `,
			"contributes":{"unknown":["extra"],"commands":[{"id":"oauth.login","title":"Log in","future":true}],
			"settingsActions":[{"id":"oauth.login","label":"Log in"}]}}`
		m, err := loadExtensionJSON(t, body)
		if err != nil || len(m.Contributes.Commands) != 1 || len(m.Contributes.SettingsActions) != 1 {
			t.Fatalf("legacy contributions were lost: %v, %v", m, err)
		}
	}
}

func exampleManifest(t *testing.T, name string) godeplugin.Manifest {
	t.Helper()
	data, err := os.ReadFile(filepath.Join("..", "..", "docs", "plugin-extension", name+".json"))
	if err != nil {
		t.Fatal(err)
	}
	m, err := loadExtensionJSON(t, string(data))
	if err != nil {
		t.Fatal(err)
	}
	return m
}

func TestValidateManifestExtensions(t *testing.T) {
	type manifest = godeplugin.Manifest
	for _, tc := range []struct {
		name, field string
		change      func(*manifest)
	}{
		{"implicit protocol", "engines.protocol", func(m *manifest) { m.Engines.Protocol = 0 }},
		{"invalid minimum version", "engines.gode", func(m *manifest) { m.Engines.Gode = ">=not-a-version" }},
		{"multiline permission", "permissions", func(m *manifest) { m.Permissions = append(m.Permissions, "network:ok\npermission") }},
		{"unsupported protocol", "engines.protocol", func(m *manifest) { m.Engines.Protocol = 2 }},
		{"declarative runtime", "runtime.kind", func(m *manifest) { m.Runtime.Kind = "declarative" }},
		{"invalid platform", "runtime.entry", func(m *manifest) { m.Runtime.Entry["windows/amd64"] = "bin/properties.exe" }},
		{"foreign platform traversal", "runtime.entry", func(m *manifest) { m.Runtime.Entry["windows-amd64"] = "../elsewhere" }},
		{"windows absolute", "runtime.entry", func(m *manifest) { m.Runtime.Entry["any"] = "C:/elsewhere" }},
		{"control character", "runtime.entry", func(m *manifest) { m.Runtime.Entry["any"] = "bin/sub\ncommand" }},
		{"backslash", "runtime.entry", func(m *manifest) { m.Runtime.Entry["any"] = `bin\..\escape` }},
		{"missing read", "document:read", func(m *manifest) { m.Permissions = []string{"document:write"} }},
		{"missing write", "document:write", func(m *manifest) { m.Permissions = []string{"document:read"} }},
		{"permission duplicated", "permissions", func(m *manifest) { m.Permissions = append(m.Permissions, "document:read") }},
		{"ID contains slash", "editors[0].id", func(m *manifest) { m.Contributes.Editors[0].ID = "other/tool" }},
		{"provider collision", "panels[0].id", func(m *manifest) { m.Contributes.Panels[0].ID = "properties" }},
		{"blank title", "panels[0].title", func(m *manifest) { m.Contributes.Panels[0].Title = " " }},
		{"panel location", "panels[0].location", func(m *manifest) { m.Contributes.Panels[0].Location = "floating" }},
		{"empty selectors", "extensions", func(m *manifest) { m.Contributes.Editors[0].Extensions = nil }},
		{"wildcard", "extensions", func(m *manifest) { m.Contributes.Editors[0].Extensions = []string{"*.txt"} }},
		{"uppercase", "extensions", func(m *manifest) { m.Contributes.Editors[0].Extensions = []string{".TXT"} }},
		{"duplicate selector", "extensions", func(m *manifest) { m.Contributes.Editors[0].Extensions = []string{".txt", ".txt"} }},
		{"unknown source", "editors[0].source", func(m *manifest) { m.Contributes.Editors[0].Source = "file" }},
		{"unknown access", "editors[0].access", func(m *manifest) { m.Contributes.Editors[0].Access = "write" }},
		{"no renderer", "renderers", func(m *manifest) { m.Contributes.Editors[0].Renderers = nil }},
		{"unknown renderer", "kind", func(m *manifest) { m.Contributes.Panels[0].Renderers[0].Kind = "script" }},
		{"duplicate kind", "renderers", func(m *manifest) {
			p := &m.Contributes.Panels[0]
			p.Renderers = append(p.Renderers, godeplugin.RendererSpec{Kind: "native", Requires: []string{"future/1"}})
		}},
		{"malformed capability", "requires", func(m *manifest) { m.Contributes.Panels[0].Renderers[0].Requires = []string{"ui.grid/0"} }},
		{"duplicate capability", "requires", func(m *manifest) { m.Contributes.Panels[0].Renderers[0].Requires = []string{"future/1", "future/1"} }},
		{"duplicate command", "commands[1].id", func(m *manifest) { m.Contributes.Commands = append(m.Contributes.Commands, m.Contributes.Commands[0]) }},
		{"unknown command", "menus[0].command", func(m *manifest) { m.Contributes.Menus[0].Command = "undeclared" }},
		{"external target", "menus[0].target", func(m *manifest) { m.Contributes.Menus[0].Target = "elsewhere" }},
		{"panel in file menu", "menus[0].target", func(m *manifest) {
			m.Contributes.Menus[0].Location = "files.context"
			m.Contributes.Menus[0].Target = "help"
		}},
		{"duplicate menu", "menus[1]", func(m *manifest) { m.Contributes.Menus = append(m.Contributes.Menus, m.Contributes.Menus[0]) }},
		{"unknown topic", "subscriptions[0].topic", func(m *manifest) { m.Contributes.Subscriptions[0].Topic = "arbitrary" }},
		{"wrong scope", "subscriptions[0].scope", func(m *manifest) { m.Contributes.Subscriptions[0].Scope = "workspace" }},
		{"workspace permission", "workspace:read", func(m *manifest) {
			m.Contributes.Subscriptions[0] = godeplugin.SubscriptionContribution{Topic: "workspace.filesChanged", Scope: "workspace"}
		}},
		{"duplicate subscription", "subscriptions[1]", func(m *manifest) {
			m.Contributes.Subscriptions = append(m.Contributes.Subscriptions, m.Contributes.Subscriptions[0])
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m := exampleManifest(t, "properties")
			tc.change(&m)
			if err := ValidateManifest(m); err == nil || !strings.Contains(err.Error(), tc.field) {
				t.Fatalf("want an error identifying %q, got %v", tc.field, err)
			}
		})
	}
}

func TestExtensionBindingValidation(t *testing.T) {
	m := exampleManifest(t, "properties")
	binding := godeplugin.KeybindingContribution{Target: "properties", Command: "properties.reference", Key: "Alt+Shift+X"}
	m.Contributes.Keybindings = []godeplugin.KeybindingContribution{binding}
	m.Contributes.Editors[0].Extensions = []string{".a+b", ".tar.gz"}
	m.Contributes.Editors[0].Renderers[0].Requires = []string{"ui.future/22"}
	m.Contributes.Editors[0].Access = "read"
	m.Permissions = []string{"document:read"}
	if err := ValidateManifest(m); err != nil {
		t.Fatal(err)
	}
	binding.Command = "foreign.command"
	m.Contributes.Keybindings[0] = binding
	if err := ValidateManifest(m); err == nil || !strings.Contains(err.Error(), "keybindings[0].command") {
		t.Errorf("unknown binding command: %v", err)
	}
	binding.Command = "properties.reference"
	for _, key := range []string{"   ", "bogus", "⌘S", "Command+Shift+S", "Cmd+Z", "⇧⌘Z", "⌘W", "⇧⌥X"} {
		binding.Key = key
		m.Contributes.Keybindings = []godeplugin.KeybindingContribution{{Target: "properties", Command: "properties.reference", Key: "Alt+Shift+X"}, binding}
		if err := ValidateManifest(m); err == nil || !strings.Contains(err.Error(), "keybindings[1]") {
			t.Errorf("binding %q should be rejected, got %v", key, err)
		}
	}
}

func TestValidateExtensionPackage(t *testing.T) {
	dir := t.TempDir()
	if err := validateExtensionPackage(godeplugin.Manifest{Runtime: godeplugin.RuntimeSpec{Kind: "stdio-rpc", Entry: map[string]string{"any": "dummy"}}}, dir, "0.1.0"); err != nil {
		t.Fatal("v1 entry must still be resolved lazily", err)
	}
	m := exampleManifest(t, "spreadsheet")
	m.Runtime.Entry = map[string]string{"any": "generic", "linux-arm64": "foreign"}
	m.Engines.Gode = ">=1.2.3"
	write := func(name string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, name), []byte("placeholder"), 0755); err != nil {
			t.Fatal(err)
		}
	}
	write("generic")
	if err := validateExtensionPackage(m, dir, "1.2.2"); err == nil || !strings.Contains(err.Error(), "engines.gode") {
		t.Errorf("minimum version ignored: %v", err)
	}
	m.Runtime.Entry[PlatformKey("", "")] = "current"
	if err := validateExtensionPackage(m, dir, "1.2.3"); err == nil {
		t.Error("missing platform entry fell through to any")
	}
	write("current")
	if err := validateExtensionPackage(m, dir, "1.2.3"); err != nil {
		t.Fatal("checking a foreign binary", err)
	}
	delete(m.Runtime.Entry, PlatformKey("", ""))
	if err := validateExtensionPackage(m, dir, "1.2.3"); err != nil {
		t.Fatal("any entry unavailable", err)
	}
	delete(m.Runtime.Entry, "any")
	if err := validateExtensionPackage(m, dir, "1.2.3"); err == nil {
		t.Fatal("missing platform accepted")
	}
	other := filepath.Join(t.TempDir(), "outside")
	if err := os.WriteFile(other, nil, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(other, filepath.Join(dir, "redirect")); err != nil {
		t.Skipf("symlink unavailable: %v", err)
	}
	m.Runtime.Entry["any"] = "redirect"
	if err := validateExtensionPackage(m, dir, "1.2.3"); err == nil {
		t.Fatal("outside executable accepted")
	}
}

func TestValidateWebViewResources(t *testing.T) {
	m := exampleManifest(t, "canvas")
	r := &m.Contributes.Editors[0].Renderers[0]
	r.Entry = "ui/../index.html"
	if err := ValidateManifest(m); err == nil || !strings.Contains(err.Error(), "entry") {
		t.Errorf("invalid page path accepted: %v", err)
	}
	r.Entry = "ui/index.html"
	m.Permissions = m.Permissions[:2]
	if err := ValidateManifest(m); err == nil || !strings.Contains(err.Error(), "ui:webview") {
		t.Errorf("missing permission accepted: %v", err)
	}
	m.Permissions = append(m.Permissions, "ui:webview")
	m.Runtime.Entry["any"] = "program"
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "program"), []byte("placeholder"), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(dir, "ui"), 0755); err != nil {
		t.Fatal(err)
	}
	if err := validateExtensionPackage(m, dir, "dev"); err == nil {
		t.Error("missing page accepted")
	}
	if err := os.WriteFile(filepath.Join(dir, "ui", "index.html"), []byte("<html>"), 0644); err != nil {
		t.Fatal(err)
	}
	if err := validateExtensionPackage(m, dir, "dev"); err != nil {
		t.Fatal(err)
	}
	for _, link := range []struct{ name, target string }{
		{"ui/outside.html", "../program"},
		{"ui/redirect", t.TempDir()},
	} {
		if err := os.Symlink(link.target, filepath.Join(dir, link.name)); err != nil {
			t.Skipf("symlink unavailable: %v", err)
		}
		r.Entry = link.name
		if link.name == "ui/redirect" {
			r.Entry += "/index.html"
			if err := os.WriteFile(filepath.Join(link.target, "index.html"), nil, 0644); err != nil {
				t.Fatal(err)
			}
		}
		if err := validateExtensionPackage(m, dir, "dev"); err == nil {
			t.Errorf("accepted escaped page %q", r.Entry)
		}
	}
}
