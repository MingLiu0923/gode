package plugins

import (
	"encoding/json"
	"encoding/json/jsontext"
	jsonv2 "encoding/json/v2"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"gode/internal/keymap"
	"gode/pkg/godeplugin"
)

// Keep v1's open-ended manifest and existing contributions. Decode the
// extension lists separately so null, duplicate and unknown fields are
// detected before the typed manifest loses that information.
func decodeManifest(data []byte, m *godeplugin.Manifest) error {
	var raw struct {
		Permissions jsontext.Value            `json:"permissions"`
		Contributes map[string]jsontext.Value `json:"contributes"`
	}
	if err := json.Unmarshal(data, m); err != nil {
		return err
	}
	c := &m.Contributes
	fields := map[string]any{
		"editors": &c.Editors, "panels": &c.Panels, "menus": &c.Menus,
		"keybindings": &c.Keybindings, "subscriptions": &c.Subscriptions,
	}
	// Preserve v1's lenient decoding only when there really is no extension
	// key. A duplicate entry ending in null can erase the typed slice.
	if err := jsonv2.Unmarshal(data, &raw, jsonv2.MatchCaseInsensitiveNames(true), json.MatchCaseSensitiveDelimiter(true)); err != nil {
		if c.HasExtensions() {
			return err
		}
		var legacy struct{ Contributes map[string]json.RawMessage }
		if json.Unmarshal(data, &legacy) != nil {
			return err
		}
		for name := range legacy.Contributes {
			if _, ok := fields[strings.ToLower(name)]; ok {
				return err
			}
		}
		return nil
	}
	for _, name := range slices.Sorted(maps.Keys(raw.Contributes)) {
		canonical := strings.ToLower(name)
		dst, ok := fields[canonical]
		if !ok {
			continue
		}
		if name != canonical {
			return fmt.Errorf("contributes.%s: expected %s", name, canonical)
		}
		if err := jsonv2.Unmarshal(raw.Contributes[name], dst, jsonv2.RejectUnknownMembers(true), extensionValues); err != nil {
			return fmt.Errorf("contributes.%s: %w", name, err)
		}
	}
	if c.HasExtensions() && raw.Permissions.Kind() == 'n' {
		return errors.New("permissions must be an array")
	}
	return nil
}

// Reject null and empty strings before they can collapse to an omitted
// field, e.g. a native renderer with an explicit empty entry.
var extensionValues = jsonv2.WithUnmarshalers(jsonv2.UnmarshalFromFunc(func(d *jsontext.Decoder, dst any) error {
	if d.PeekKind() == 'n' {
		return errors.New("null is not allowed")
	}
	if s, ok := dst.(*string); ok && d.PeekKind() == '"' {
		token, err := d.ReadToken()
		if err != nil {
			return err
		}
		if token.String() == "" {
			return errors.New("empty string is not allowed")
		}
		*s = token.String()
		return nil
	}
	return errors.ErrUnsupported
}))

var (
	localIDPattern    = regexp.MustCompile(`^[a-zA-Z][a-zA-Z0-9._-]{0,63}$`)
	extensionPattern  = regexp.MustCompile(`^\.[a-z0-9][a-z0-9_+-]*(\.[a-z0-9][a-z0-9_+-]*)*$`)
	pagePattern       = regexp.MustCompile(`^ui/([A-Za-z0-9_-]+/)*[A-Za-z0-9_-]+\.html$`)
	platformPattern   = regexp.MustCompile(`^(any|[a-z][a-z0-9]*-[a-z0-9]+)$`)
	minVersionPattern = regexp.MustCompile(`^(>= *)?[vV]?[0-9]+\.[0-9]+\.[0-9]+$`)
)

func validateExtensions(m godeplugin.Manifest) error {
	if !pluginIDRe.MatchString(m.ID) {
		return fmt.Errorf("invalid plugin id %q", m.ID)
	}
	if utf8.RuneCountInString(m.Name) > 128 {
		return errors.New("name exceeds 128 characters")
	}
	if m.Engines.Protocol != godeplugin.ProtocolVersion {
		return fmt.Errorf("engines.protocol: extensions require %d", godeplugin.ProtocolVersion)
	}
	if v := m.Engines.Gode; v != "" && !minVersionPattern.MatchString(v) {
		return errors.New("engines.gode: expected a minimum version such as >=0.7.0")
	}
	if m.Runtime.Kind != "stdio-rpc" {
		return errors.New("runtime.kind: extensions require stdio-rpc")
	}
	for _, platform := range slices.Sorted(maps.Keys(m.Runtime.Entry)) {
		entry := m.Runtime.Entry[platform]
		if !platformPattern.MatchString(platform) || !fs.ValidPath(entry) || entry == "." ||
			strings.TrimSpace(entry) != entry || strings.ContainsAny(entry, "\\:") || strings.IndexFunc(entry, unicode.IsControl) >= 0 {
			return fmt.Errorf("runtime.entry[%q]: invalid platform or relative path %q", platform, entry)
		}
	}
	perms := make(map[string]bool)
	for i, name := range m.Permissions {
		if name == "" || name != strings.TrimSpace(name) || strings.IndexFunc(name, unicode.IsControl) >= 0 || perms[name] {
			return fmt.Errorf("permissions[%d]: invalid or duplicate permission %q", i, name)
		}
		perms[name] = true
	}
	c := m.Contributes
	if c.Editors == nil && c.Panels == nil {
		return errors.New("contributes must include editors or panels")
	}
	if c.Editors != nil && len(c.Editors) == 0 {
		return errors.New("contributes.editors must be nonempty")
	}
	if c.Panels != nil && len(c.Panels) == 0 {
		return errors.New("contributes.panels must be nonempty")
	}
	providers := make(map[string]string)
	for i, e := range c.Editors {
		field := fmt.Sprintf("contributes.editors[%d]", i)
		if err := validateProvider(field, "editor", e.ID, e.Title, e.Renderers, providers, perms); err != nil {
			return err
		}
		if e.Source != "text" && e.Source != "bytes" {
			return fmt.Errorf("%s.source: expected text or bytes", field)
		}
		if e.Access != "read" && e.Access != "edit" {
			return fmt.Errorf("%s.access: expected read or edit", field)
		}
		if !perms[godeplugin.PermissionDocumentRead] {
			return fmt.Errorf("%s requires permission %s", field, godeplugin.PermissionDocumentRead)
		}
		if e.Access == "edit" && !perms[godeplugin.PermissionDocumentWrite] {
			return fmt.Errorf("%s requires permission %s", field, godeplugin.PermissionDocumentWrite)
		}
		if len(e.Extensions) == 0 {
			return fmt.Errorf("%s.extensions must be nonempty", field)
		}
		seen := make(map[string]bool)
		for j, ext := range e.Extensions {
			if !extensionPattern.MatchString(ext) || seen[ext] {
				return fmt.Errorf("%s.extensions[%d]: invalid or duplicate suffix %q", field, j, ext)
			}
			seen[ext] = true
		}
	}
	for i, p := range c.Panels {
		field := fmt.Sprintf("contributes.panels[%d]", i)
		if err := validateProvider(field, "panel", p.ID, p.Title, p.Renderers, providers, perms); err != nil {
			return err
		}
		switch p.Location {
		case "sidebar", "bottom", "tab":
		default:
			return fmt.Errorf("%s.location: unknown panel location %q", field, p.Location)
		}
	}
	return validateExtensionReferences(c, providers, perms)
}

func validateProvider(field, kind, id, title string, renderers []godeplugin.RendererSpec, providers map[string]string, perms map[string]bool) error {
	if !localIDPattern.MatchString(id) || providers[id] != "" {
		return fmt.Errorf("%s.id: invalid or duplicate provider %q", field, id)
	}
	providers[id] = kind
	if strings.TrimSpace(title) == "" || utf8.RuneCountInString(title) > 128 {
		return fmt.Errorf("%s.title: expected 1 to 128 characters", field)
	}
	if len(renderers) == 0 {
		return fmt.Errorf("%s.renderers must be nonempty", field)
	}
	seen := make(map[string]bool)
	for i, r := range renderers {
		path := fmt.Sprintf("%s.renderers[%d]", field, i)
		if seen[r.Kind] {
			return fmt.Errorf("%s.kind: duplicate renderer %q", path, r.Kind)
		}
		seen[r.Kind] = true
		switch r.Kind {
		case "native":
			if r.Entry != "" || r.Resources != nil {
				return fmt.Errorf("%s.entry is not allowed on native renderers", path)
			}
		case "webview":
			if !pagePattern.MatchString(r.Entry) {
				return fmt.Errorf("%s.entry: invalid UI path %q", path, r.Entry)
			}
			if err := validatePageAssets(r); err != nil {
				return fmt.Errorf("%s.resources: %w", path, err)
			}
			if !perms[godeplugin.PermissionWebView] {
				return fmt.Errorf("%s requires permission %s", path, godeplugin.PermissionWebView)
			}
		default:
			return fmt.Errorf("%s.kind: unknown renderer %q", path, r.Kind)
		}
		required := make(map[string]bool)
		for j, capability := range r.Requires {
			if !godeplugin.ValidCapability(capability) || required[capability] {
				return fmt.Errorf("%s.requires[%d]: invalid or duplicate capability %q", path, j, capability)
			}
			required[capability] = true
		}
	}
	return nil
}

func validateExtensionReferences(c godeplugin.ContributesSpec, providers map[string]string, perms map[string]bool) error {
	commands := make(map[string]bool)
	for i, cmd := range c.Commands {
		if !localIDPattern.MatchString(cmd.ID) || commands[cmd.ID] {
			return fmt.Errorf("contributes.commands[%d].id: invalid or duplicate command %q", i, cmd.ID)
		}
		commands[cmd.ID] = true
	}
	reference := func(path, target, command string) error {
		if providers[target] == "" {
			return fmt.Errorf("%s.target: unknown provider %q", path, target)
		}
		if !commands[command] {
			return fmt.Errorf("%s.command: unknown command %q", path, command)
		}
		return nil
	}
	menus := make(map[godeplugin.MenuContribution]bool)
	for i, menu := range c.Menus {
		path := fmt.Sprintf("contributes.menus[%d]", i)
		if err := reference(path, menu.Target, menu.Command); err != nil {
			return err
		}
		want := "editor"
		switch menu.Location {
		case "editor.title", "editor.context", "files.context":
		case "panel.title":
			want = "panel"
		default:
			return fmt.Errorf("%s.location: unknown menu location %q", path, menu.Location)
		}
		if providers[menu.Target] != want {
			return fmt.Errorf("%s.target: %s requires a target of type %s", path, menu.Location, want)
		}
		if menus[menu] {
			return fmt.Errorf("%s: duplicate menu item", path)
		}
		menus[menu] = true
	}
	keys := make(map[[2]string]bool)
	for i, b := range c.Keybindings {
		path := fmt.Sprintf("contributes.keybindings[%d]", i)
		if err := reference(path, b.Target, b.Command); err != nil {
			return err
		}
		key, err := normalizedBindingKey(b.Key)
		if err != nil {
			return fmt.Errorf("%s.key: %w", path, err)
		}
		pair := [2]string{b.Target, key}
		if keys[pair] {
			return fmt.Errorf("%s.key: duplicate shortcut %q for %s", path, b.Key, b.Target)
		}
		keys[pair] = true
	}
	topics := map[string]string{
		"theme.changed": "window", "locale.changed": "window",
		"document.saved": "session", "document.externalChange": "session",
		"workspace.filesChanged": "workspace",
	}
	seen := make(map[godeplugin.SubscriptionContribution]bool)
	for i, s := range c.Subscriptions {
		path := fmt.Sprintf("contributes.subscriptions[%d]", i)
		scope, ok := topics[s.Topic]
		if !ok {
			return fmt.Errorf("%s.topic: unknown event %q", path, s.Topic)
		}
		if scope != s.Scope {
			return fmt.Errorf("%s.scope: %s requires %s", path, s.Topic, scope)
		}
		if scope == "workspace" && !perms["workspace:read"] {
			return fmt.Errorf("%s requires permission workspace:read", path)
		}
		if scope == "session" && len(c.Editors) == 0 {
			return fmt.Errorf("%s requires a document editor", path)
		}
		if seen[s] {
			return fmt.Errorf("%s: duplicate subscription %q", path, s.Topic)
		}
		seen[s] = true
	}
	return nil
}

func normalizedBindingKey(key string) (string, error) {
	mods, code, ok := keymap.ParseStroke(key)
	if !ok || utf8.RuneCountInString(key) > 64 {
		return "", fmt.Errorf("invalid shortcut %q", key)
	}
	for _, reserved := range []string{"⌘S", "⇧⌘S", "⌘Z", "⇧⌘Z", "⌘W", "Ctrl+Y"} {
		rm, rc, _ := keymap.ParseStroke(reserved)
		if mods == rm && code == rc {
			return "", fmt.Errorf("reserved shortcut %q", key)
		}
	}
	return keymap.FormatStroke(mods, code), nil
}

// validateExtensionPackage checks the selected artifact after manifest validation.
func validateExtensionPackage(m godeplugin.Manifest, dir, godeVersion string) error {
	_, err := extensionPackageDigest(m, dir, godeVersion)
	return err
}

func extensionPackageDigest(m godeplugin.Manifest, dir, godeVersion string) (string, error) {
	if !m.Contributes.HasExtensions() {
		return "", nil
	}
	if !VersionSatisfies(godeVersion, m.Engines.Gode) {
		return "", fmt.Errorf("engines.gode: requires %s, current version %s", m.Engines.Gode, godeVersion)
	}
	if _, err := ResolveEntry(m, dir, "", ""); err != nil {
		return "", fmt.Errorf("runtime.entry: %w", err)
	}
	_, sum, err := webPackage(dir, m)
	return sum, err
}

// Root.Stat follows links only inside the package. Pages are also confined
// to their own resource directory, even when ui itself is a symlink.
func checkExtensionFile(dir, subdir, name string) error {
	root, err := os.OpenRoot(dir)
	if err != nil {
		return err
	}
	defer root.Close()
	if subdir != "" {
		root, err = root.OpenRoot(subdir)
		if err != nil {
			return err
		}
		defer root.Close()
	}
	info, err := root.Stat(filepath.FromSlash(name))
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() {
		return fmt.Errorf("%q is not a regular file", name)
	}
	return nil
}
