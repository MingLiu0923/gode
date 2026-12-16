package plugins

import (
	"context"
	"encoding/json"
	"fmt"
	"sync"

	"gode/pkg/godeplugin"
)

// ListAllMCPTools is explicit discovery. Only trusted, enabled stdio plugins
// with mcp:register permission may be started here.
func (m *Manager) ListAllMCPTools(ctx context.Context) []godeplugin.MCPToolDef {
	if m.closed.Load() {
		return nil
	}
	catalog := m.snapshot()

	results := make([][]godeplugin.MCPToolDef, len(catalog.ordered))
	var wg sync.WaitGroup
	for i, owner := range catalog.ordered {
		if !owner.trusted || !m.isEnabled(owner.manifest.ID) || owner.manifest.Runtime.Kind != "stdio-rpc" {
			continue
		}
		if !hasPermission(owner.permissions, "mcp:register") {
			continue
		}
		wg.Go(func() {
			if tools, err := owner.instance.ListMCPTools(ctx); err == nil {
				results[i] = tools
			}
		})
	}
	wg.Wait()

	newIndex := make(map[string]*catalogPlugin)
	var all []godeplugin.MCPToolDef
	for i, tools := range results {
		for _, t := range tools {
			if t.Name == "" {
				continue
			}
			if _, dup := newIndex[t.Name]; dup {
				continue
			}
			newIndex[t.Name] = catalog.ordered[i]
			all = append(all, t)
		}
	}

	m.mu.Lock()
	if m.registry != catalog {
		m.mu.Unlock()
		return nil
	}
	m.toolIndex = newIndex
	m.mu.Unlock()
	return all
}

// CallPluginMCPTool routes an MCP tool invocation to the owning plugin.
func (m *Manager) CallPluginMCPTool(ctx context.Context, toolName string, rawArgs json.RawMessage) (godeplugin.MCPToolCallResult, error) {
	m.mu.RLock()
	p := m.toolIndex[toolName]
	m.mu.RUnlock()
	if p == nil {
		// Refresh tool index once on miss in case a plugin was freshly activated.
		m.ListAllMCPTools(ctx)
		m.mu.RLock()
		p = m.toolIndex[toolName]
		m.mu.RUnlock()
	}
	if p == nil {
		return godeplugin.MCPToolCallResult{}, fmt.Errorf("plugin MCP tool %q not found", toolName)
	}
	if !p.trusted || !m.current(p) || !hasPermission(p.permissions, "mcp:register") {
		return godeplugin.MCPToolCallResult{}, fmt.Errorf("plugin %s is no longer authorized for %q", p.manifest.ID, toolName)
	}
	return p.instance.CallMCPTool(ctx, toolName, rawArgs)
}

func hasPermission(perms []string, want string) bool {
	for _, p := range perms {
		if p == want {
			return true
		}
	}
	return false
}
