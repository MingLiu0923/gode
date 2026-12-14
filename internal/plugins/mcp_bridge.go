package plugins

import (
	"context"
	"encoding/json"
	"fmt"
	"sync"

	"gode/pkg/godeplugin"
)

// ListAllMCPTools discovers MCP tools across all enabled stdio-rpc plugins.
// Plugins that are not yet running are started lazily only when startLazy is true;
// otherwise already-running or configured plugins with mcp:register permission are queried.
func (m *Manager) ListAllMCPTools(ctx context.Context) []godeplugin.MCPToolDef {
	if m.closed.Load() {
		return nil
	}
	m.mu.RLock()
	ids := append([]string(nil), m.order...)
	insts := make([]*Instance, 0, len(ids))
	for _, id := range ids {
		insts = append(insts, m.instances[id])
	}
	m.mu.RUnlock()

	type pluginTools struct {
		pluginID string
		tools    []godeplugin.MCPToolDef
	}
	results := make([]pluginTools, len(insts))
	var wg sync.WaitGroup
	for i, inst := range insts {
		if !m.isEnabled(inst.Manifest.ID) || inst.Manifest.Runtime.Kind != "stdio-rpc" {
			continue
		}
		if !hasPermission(m.EffectivePermissions(inst), "mcp:register") {
			continue
		}
		wg.Add(1)
		go func(idx int, p *Instance) {
			defer wg.Done()
			tools, err := p.ListMCPTools(ctx)
			if err != nil {
				return
			}
			results[idx] = pluginTools{pluginID: p.Manifest.ID, tools: tools}
		}(i, inst)
	}
	wg.Wait()

	newIndex := make(map[string]string)
	var all []godeplugin.MCPToolDef
	for _, r := range results {
		for _, t := range r.tools {
			if t.Name == "" {
				continue
			}
			if _, dup := newIndex[t.Name]; dup {
				continue
			}
			newIndex[t.Name] = r.pluginID
			all = append(all, t)
		}
	}

	m.mu.Lock()
	m.toolIndex = newIndex
	m.toolDefs = append([]godeplugin.MCPToolDef(nil), all...)
	m.toolIndexGen++
	m.mu.Unlock()
	return all
}

// CallPluginMCPTool routes an MCP tool invocation to the owning plugin.
func (m *Manager) CallPluginMCPTool(ctx context.Context, toolName string, rawArgs json.RawMessage) (godeplugin.MCPToolCallResult, error) {
	m.mu.RLock()
	pluginID, ok := m.toolIndex[toolName]
	m.mu.RUnlock()
	if !ok {
		// Refresh tool index once on miss in case a plugin was freshly activated.
		m.ListAllMCPTools(ctx)
		m.mu.RLock()
		pluginID, ok = m.toolIndex[toolName]
		m.mu.RUnlock()
	}
	if !ok {
		return godeplugin.MCPToolCallResult{}, fmt.Errorf("plugin MCP tool %q not found", toolName)
	}
	if !m.isEnabled(pluginID) {
		return godeplugin.MCPToolCallResult{}, fmt.Errorf("plugin %s is disabled", pluginID)
	}
	inst, ok := m.Instance(pluginID)
	if !ok {
		return godeplugin.MCPToolCallResult{}, fmt.Errorf("plugin %s is not installed", pluginID)
	}
	return inst.CallMCPTool(ctx, toolName, rawArgs)
}

func hasPermission(perms []string, want string) bool {
	for _, p := range perms {
		if p == want {
			return true
		}
	}
	return false
}
