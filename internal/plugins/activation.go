package plugins

import (
	"context"
	"fmt"
	"slices"

	"gode/pkg/godeplugin"
)

// ProviderActivation describes a successful capability handshake. It carries
// no document authority: resource grants and surface/open belong to the
// document controller, not to the registration API.
type ProviderActivation struct {
	ExtensionRef
	Mode     string // read, edit or panel
	Renderer godeplugin.RendererSpec
	// Optional declarations that survived this handshake. No handlers are
	// mounted or events sent as part of activation.
	Menus         []godeplugin.MenuContribution
	Keybindings   []godeplugin.KeybindingContribution
	Subscriptions []godeplugin.SubscriptionContribution
}

// ActivateProvider is the first operation that may start a provider process.
// Never use declarations supplied by the caller, even from a previous lookup.
func (m *Manager) ActivateProvider(ctx context.Context, ref ExtensionRef, readOnly bool) (ProviderActivation, error) {
	if err := ctx.Err(); err != nil {
		return ProviderActivation{}, err
	}
	r := m.snapshot()
	p := r.plugins[ref.PluginID]
	if p == nil || p.generation != ref.Generation || !m.current(p) {
		return ProviderActivation{}, fmt.Errorf("provider %q is disabled or no longer registered", ref.QualifiedID())
	}
	if !p.trusted {
		return ProviderActivation{}, fmt.Errorf("plugin %s has not been approved", ref.PluginID)
	}
	if _, err := r.selectProvider(ref, readOnly, m.hostCapabilities); err != nil {
		return ProviderActivation{}, err
	}
	if err := p.instance.EnsureStarted(ctx); err != nil {
		return ProviderActivation{}, err
	}
	if !m.current(p) {
		return ProviderActivation{}, fmt.Errorf("plugin %s changed during initialization", ref.PluginID)
	}
	// A plugin can support fewer capabilities than either the host or the
	// manifest. Reconsider all renderers, not just the first static match.
	caps := p.instance.providerCapabilities(ref)
	active, err := r.selectProvider(ref, readOnly, caps)
	if err != nil {
		return ProviderActivation{}, err
	}
	// Keep the scope local to the selected provider. An editor and a panel
	// in the same package can contribute different bindings for one command.
	c := p.manifest.Contributes
	if slices.Contains(caps, godeplugin.CapabilityMenus) {
		for _, menu := range c.Menus {
			if menu.Target == ref.ID {
				active.Menus = append(active.Menus, menu)
			}
		}
	}
	if slices.Contains(caps, godeplugin.CapabilityKeybindings) {
		for _, binding := range c.Keybindings {
			if binding.Target == ref.ID {
				active.Keybindings = append(active.Keybindings, binding)
			}
		}
	}
	if slices.Contains(caps, godeplugin.CapabilityEvents) {
		for _, sub := range c.Subscriptions {
			if sub.Scope == "session" && active.Mode == "panel" || sub.Scope == "workspace" && !hasPermission(p.permissions, "workspace:read") {
				continue
			}
			active.Subscriptions = append(active.Subscriptions, sub)
		}
	}
	return active, nil
}

func (r *ExtensionRegistry) selectProvider(ref ExtensionRef, readOnly bool, caps []string) (ProviderActivation, error) {
	owner := r.plugins[ref.PluginID]
	mode, requires := "panel", godeplugin.CapabilityPanel
	var renderers []godeplugin.RendererSpec
	switch ref.Point {
	case "editors":
		if !hasPermission(owner.permissions, godeplugin.PermissionDocumentRead) {
			return ProviderActivation{}, fmt.Errorf("editor %q requires document:read", ref.QualifiedID())
		}
		if e, ok := r.Editors.Lookup(ref.PluginID, ref.ID); ok {
			mode, requires = "read", godeplugin.CapabilityEditor
			if !readOnly && e.Value.Access == "edit" && hasPermission(owner.permissions, godeplugin.PermissionDocumentWrite) {
				mode = "edit"
			}
			renderers = e.Value.Renderers
		}
	case "panels":
		if panel, ok := r.Panels.Lookup(ref.PluginID, ref.ID); ok {
			renderers = panel.Value.Renderers
		}
	}
	if len(renderers) == 0 {
		return ProviderActivation{}, fmt.Errorf("no provider %q for point %q", ref.QualifiedID(), ref.Point)
	}
	if !slices.Contains(caps, godeplugin.CapabilitySurface) || !slices.Contains(caps, requires) {
		return ProviderActivation{}, fmt.Errorf("provider %q needs surface/1 and %s", ref.QualifiedID(), requires)
	}
	for _, renderer := range renderers {
		if renderer.Kind == "native" && !slices.Contains(caps, godeplugin.CapabilityNative) {
			continue
		}
		if renderer.Kind == "webview" && (owner.webDigest == "" || !slices.Contains(caps, godeplugin.CapabilityWebView) || !hasPermission(owner.permissions, godeplugin.PermissionWebView)) {
			continue
		}
		if slices.ContainsFunc(renderer.Requires, func(name string) bool { return !slices.Contains(caps, name) }) {
			continue
		}
		return ProviderActivation{ExtensionRef: ref, Mode: mode, Renderer: renderer}, nil
	}
	return ProviderActivation{}, fmt.Errorf("provider %q has no compatible, authorized renderer", ref.QualifiedID())
}
