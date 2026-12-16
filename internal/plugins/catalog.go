package plugins

import (
	"maps"
	"slices"
	"strings"

	"gode/pkg/godeplugin"
)

// ExtensionRef identifies a declaration within one installation. Persist only
// QualifiedID for user preferences. Re-resolve that ID after a reload.
type ExtensionRef struct {
	PluginID   string
	Point      string
	ID         string
	Generation uint64
}

func (ref ExtensionRef) QualifiedID() string {
	if ref.PluginID == "" {
		return ""
	}
	return ref.PluginID + "/" + ref.ID
}

// Registration is a copy. Looking up a declaration never starts a process
// and does not imply that the plugin may access any documents.
type Registration[T any] struct {
	ExtensionRef
	Source  PluginSource
	Version string
	Value   T
}

// ExtensionPoint is a typed index owned by one registry snapshot. Enablement
// is dynamic: toggling a plugin does not require rediscovering its files.
type ExtensionPoint[T any] struct {
	entries []Registration[T]
	byID    map[string]int
	enabled func(string) bool
}

// Entries preserves plugin ID order, then declaration order within the manifest.
func (p ExtensionPoint[T]) Entries() []Registration[T] {
	var out []Registration[T]
	for _, e := range p.entries {
		if p.enabled(e.PluginID) {
			e.Value = cloneContribution(e.Value)
			out = append(out, e)
		}
	}
	return out
}

func (p ExtensionPoint[T]) Lookup(pluginID, id string) (Registration[T], bool) {
	if i, ok := p.byID[pluginID+"/"+id]; ok && p.entries[i].PluginID == pluginID && p.enabled(pluginID) {
		e := p.entries[i]
		e.Value = cloneContribution(e.Value)
		return e, true
	}
	return Registration[T]{}, false
}

func indexPoint[T any](r *ExtensionRegistry, name string, items func(*godeplugin.ContributesSpec) []T, localID func(T) string) ExtensionPoint[T] {
	p := ExtensionPoint[T]{enabled: r.enabled}
	for _, owner := range r.ordered {
		for _, item := range items(&owner.manifest.Contributes) {
			ref := ExtensionRef{PluginID: owner.manifest.ID, Point: name, ID: localID(item), Generation: owner.generation}
			// v1 tolerated duplicate IDs. Preserve its listing and make a
			// lookup resolve deterministically to the first declaration.
			if p.byID == nil {
				p.byID = make(map[string]int)
			}
			id := ref.QualifiedID()
			if _, exists := p.byID[id]; !exists {
				p.byID[id] = len(p.entries)
			}
			p.entries = append(p.entries, Registration[T]{ref, owner.source, owner.manifest.Version, item})
		}
	}
	return p
}

// ManifestDiagnostic describes a skipped package, without exposing its contents.
type ManifestDiagnostic struct {
	Dir     string
	Source  PluginSource
	Message string
}

// ExtensionRegistry is built in full before publication. All maps and backing
// slices are private and never mutated after the snapshot is published.
type ExtensionRegistry struct {
	Version         uint64
	SidebarViews    ExtensionPoint[godeplugin.SidebarViewContribution]
	Commands        ExtensionPoint[godeplugin.CommandContribution]
	StatusBar       ExtensionPoint[godeplugin.StatusBarContribution]
	SettingsSchema  ExtensionPoint[godeplugin.SettingField]
	SettingsActions ExtensionPoint[godeplugin.ActionButton]
	URLHosts        ExtensionPoint[string]
	Editors         ExtensionPoint[godeplugin.EditorContribution]
	Panels          ExtensionPoint[godeplugin.PanelContribution]
	Menus           ExtensionPoint[godeplugin.MenuContribution]
	Keybindings     ExtensionPoint[godeplugin.KeybindingContribution]
	Subscriptions   ExtensionPoint[godeplugin.SubscriptionContribution]

	enabled     func(string) bool
	plugins     map[string]*catalogPlugin
	ordered     []*catalogPlugin
	diagnostics []ManifestDiagnostic
	bySuffix    map[string][]int
}

func (r ExtensionRegistry) Diagnostics() []ManifestDiagnostic { return slices.Clone(r.diagnostics) }

type catalogPlugin struct {
	record      InstalledRecord
	development *developmentRuntime
	workspace   string
	hints       surfaceHints
	webDigest   string
	manifest    godeplugin.Manifest
	dir         string
	source      PluginSource
	permissions []string
	trusted     bool
	generation  uint64
	instance    *Instance
}

func newRegistry(version uint64, plugins map[string]*catalogPlugin, diagnostics []ManifestDiagnostic, enabled func(string) bool) *ExtensionRegistry {
	r := &ExtensionRegistry{Version: version, plugins: plugins, diagnostics: diagnostics, enabled: enabled, bySuffix: make(map[string][]int)}
	for _, id := range slices.Sorted(maps.Keys(plugins)) {
		r.ordered = append(r.ordered, plugins[id])
	}
	type spec = godeplugin.ContributesSpec
	r.SidebarViews = indexPoint(r, "sidebarViews",
		func(c *spec) []godeplugin.SidebarViewContribution { return c.SidebarViews },
		func(x godeplugin.SidebarViewContribution) string { return x.ID },
	)
	r.Commands = indexPoint(r, "commands",
		func(c *spec) []godeplugin.CommandContribution { return c.Commands },
		func(x godeplugin.CommandContribution) string { return x.ID },
	)
	r.StatusBar = indexPoint(r, "statusBar",
		func(c *spec) []godeplugin.StatusBarContribution { return c.StatusBar },
		func(x godeplugin.StatusBarContribution) string { return x.ID },
	)
	r.SettingsSchema = indexPoint(r, "settingsSchema",
		func(c *spec) []godeplugin.SettingField { return c.SettingsSchema },
		func(x godeplugin.SettingField) string { return x.Key },
	)
	r.SettingsActions = indexPoint(r, "settingsActions",
		func(c *spec) []godeplugin.ActionButton { return c.SettingsActions },
		func(x godeplugin.ActionButton) string { return x.ID },
	)
	r.URLHosts = indexPoint(r, "urlHosts",
		func(c *spec) []string { return c.URLHosts },
		strings.ToLower,
	)
	r.Editors = indexPoint(r, "editors",
		func(c *spec) []godeplugin.EditorContribution { return c.Editors },
		func(x godeplugin.EditorContribution) string { return x.ID },
	)
	r.Panels = indexPoint(r, "panels",
		func(c *spec) []godeplugin.PanelContribution { return c.Panels },
		func(x godeplugin.PanelContribution) string { return x.ID },
	)
	r.Menus = indexPoint(r, "menus",
		func(c *spec) []godeplugin.MenuContribution { return c.Menus },
		func(x godeplugin.MenuContribution) string { return x.Location + "/" + x.Target + "/" + x.Command },
	)
	r.Keybindings = indexPoint(r, "keybindings",
		func(c *spec) []godeplugin.KeybindingContribution { return c.Keybindings },
		func(x godeplugin.KeybindingContribution) string {
			key, _ := normalizedBindingKey(x.Key) // validated before registration
			return x.Target + "/" + key
		},
	)
	r.Subscriptions = indexPoint(r, "subscriptions",
		func(c *spec) []godeplugin.SubscriptionContribution { return c.Subscriptions },
		func(x godeplugin.SubscriptionContribution) string { return x.Topic + "/" + x.Scope },
	)
	for i, editor := range r.Editors.entries {
		for _, suffix := range editor.Value.Extensions {
			r.bySuffix[suffix] = append(r.bySuffix[suffix], i)
		}
	}
	for _, ids := range r.bySuffix {
		slices.SortFunc(ids, func(a, b int) int {
			return strings.Compare(r.Editors.entries[a].QualifiedID(), r.Editors.entries[b].QualifiedID())
		})
	}
	return r
}

func cloneRenderers(rs []godeplugin.RendererSpec) []godeplugin.RendererSpec {
	out := slices.Clone(rs)
	for i := range out {
		out[i].Requires = slices.Clone(out[i].Requires)
		out[i].Resources = slices.Clone(out[i].Resources)
	}
	return out
}

// Most contributions consist entirely of strings. Detach nested mutable
// fields on the way out of both the typed indexes and v1 List.
func cloneContribution[T any](v T) T {
	switch e := any(&v).(type) {
	case *godeplugin.EditorContribution:
		e.Extensions = slices.Clone(e.Extensions)
		e.Renderers = cloneRenderers(e.Renderers)
	case *godeplugin.PanelContribution:
		e.Renderers = cloneRenderers(e.Renderers)
	case *godeplugin.SettingField:
		e.Options = slices.Clone(e.Options)
		e.ShowWhen = maps.Clone(e.ShowWhen)
	}
	return v
}

func cloneContributions[T any](values []T) []T {
	out := slices.Clone(values)
	for i := range out {
		out[i] = cloneContribution(out[i])
	}
	return out
}

func cloneManifest(m godeplugin.Manifest) godeplugin.Manifest {
	m.Tags = slices.Clone(m.Tags)
	m.Permissions = slices.Clone(m.Permissions)
	m.Metadata = maps.Clone(m.Metadata)
	m.Runtime.Entry = maps.Clone(m.Runtime.Entry)
	m.Runtime.Args = slices.Clone(m.Runtime.Args)
	c := &m.Contributes
	c.SidebarViews = slices.Clone(c.SidebarViews)
	c.Commands = slices.Clone(c.Commands)
	c.StatusBar = slices.Clone(c.StatusBar)
	c.SettingsSchema = cloneContributions(c.SettingsSchema)
	c.SettingsActions = slices.Clone(c.SettingsActions)
	c.URLHosts = slices.Clone(c.URLHosts)
	c.Editors = cloneContributions(c.Editors)
	c.Panels = cloneContributions(c.Panels)
	c.Menus = slices.Clone(c.Menus)
	c.Keybindings = slices.Clone(c.Keybindings)
	c.Subscriptions = slices.Clone(c.Subscriptions)
	return m
}
