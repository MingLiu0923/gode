package plugins

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"time"

	gp "gode/pkg/godeplugin"
)

type RPCSample struct {
	Method string  `json:"method"`
	Millis float64 `json:"ms"`
	Result string  `json:"result"`
}
type PluginDiagnostics struct {
	ID                                           string
	Version                                      string
	Generation                                   uint64
	Source                                       PluginSource
	State                                        InstanceState
	Trusted                                      bool
	Permissions, Denied, Capabilities, Providers []string
	Sessions, Views, Pending, Queued, DebugPID   int
	Recent                                       []RPCSample
	Exit                                         string
	Isolation                                    IsolationProfile
}

// Never summarize a payload or an error message. Even a filename, status
// line, URL or custom method name can contain a credential or business data.
func safeMethod(method string) string {
	switch method {
	case gp.MethodInitialize, gp.MethodConfigChanged, gp.MethodShutdown, gp.MethodTestConn,
		gp.MethodViewQuery, gp.MethodDocumentOpen, gp.MethodAssetResolve, gp.MethodActionExecute,
		gp.MethodMCPListTools, gp.MethodMCPCallTool, gp.MethodSurfaceOpen, gp.MethodSurfaceLoad,
		gp.MethodSurfaceView, gp.MethodSurfaceEvent, gp.MethodSurfaceQuery, gp.MethodSurfaceStatus,
		gp.MethodSurfacePrepareSave, gp.MethodSurfaceReadOutput, gp.MethodSurfaceFinishSave,
		gp.MethodSurfaceEffectResult, gp.MethodSurfaceDetach, gp.MethodSurfaceClose:
		return method
	default:
		return "other"
	}
}
func outcome(err error) string {
	var rpc *gp.RPCError
	switch {
	case err == nil:
		return "ok"
	case errors.Is(err, context.DeadlineExceeded):
		return "timeout"
	case errors.Is(err, context.Canceled):
		return "cancelled"
	case errors.Is(err, errInstanceRetired):
		return "retired"
	case errors.As(err, &rpc):
		return fmt.Sprintf("rpc %d", rpc.Code)
	default:
		return "failed"
	}
}

func (p *Instance) recordRPC(method string, start time.Time, err error) {
	row := RPCSample{Method: safeMethod(method), Millis: float64(time.Since(start).Microseconds()) / 1000, Result: outcome(err)}
	p.mu.Lock()
	defer p.mu.Unlock()
	if len(p.recentRPC) == 32 {
		copy(p.recentRPC, p.recentRPC[1:])
		p.recentRPC = p.recentRPC[:31]
	}
	p.recentRPC = append(p.recentRPC, row)
}

// Diagnostics is window-local and never launches a process. Only the
// developer who explicitly enabled attachment gets the supervised PID.
func (m *Manager) Diagnostics(id string) (PluginDiagnostics, bool) {
	p := m.snapshot().plugins[id]
	if p == nil {
		return PluginDiagnostics{}, false
	}
	mf := p.manifest
	d := PluginDiagnostics{ID: id, Version: mf.Version, Source: p.source, Generation: p.generation,
		Permissions: publicPermissions(p.permissions), Denied: publicPermissions(PermissionDiff(p.permissions, mf.Permissions)), Trusted: p.trusted,
		Isolation: Isolation(slices.Contains(m.hostCapabilities, gp.CapabilityWebView))}
	for _, e := range mf.Contributes.Editors {
		d.Providers = append(d.Providers, "editor/"+e.ID)
	}
	for _, v := range mf.Contributes.Panels {
		d.Providers = append(d.Providers, "panel/"+v.ID)
	}
	inst := p.instance
	inst.mu.Lock()
	d.State = inst.state
	d.Recent = slices.Clone(inst.recentRPC)
	d.Pending = len(inst.pending)
	d.Queued = int(inst.waiters.Load())
	d.Exit = inst.exitCategory
	d.Capabilities = slices.Clone(inst.capabilities)
	cmd := inst.cmd
	if inst.debugAttach && cmd != nil && cmd.Process != nil && inst.state == StateRunning {
		d.DebugPID = cmd.Process.Pid
	}
	inst.mu.Unlock()
	m.mu.RLock()
	defer m.mu.RUnlock()
	if m.registry.plugins[id] != p {
		return PluginDiagnostics{}, false
	}
	for s := range m.editorSessions {
		if s.owner == p && cmd != nil && s.cmd == cmd && !s.stopped.Load() {
			d.Sessions++
			d.Views += int(s.viewCount.Load())
		}
	}
	return d, true
}
