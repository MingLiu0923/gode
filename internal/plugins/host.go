package plugins

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os/exec"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"gode/pkg/godeplugin"
)

const (
	defaultRPCTimeout    = 30 * time.Second
	shutdownGraceTimeout = 1500 * time.Millisecond
	stderrRingCapacity   = 1000
	crashWindow          = 60 * time.Second
	maxCrashesInWindow   = 3
)

// InstanceState describes the lifecycle state of one running plugin host instance.
type InstanceState string

const (
	StateStopped  InstanceState = "stopped"
	StateStarting InstanceState = "starting"
	StateRunning  InstanceState = "running"
	StateFaulted  InstanceState = "faulted" // tripped circuit breaker
)

// PluginSource indicates where a discovered plugin came from.
type PluginSource string

const (
	SourceInstalled PluginSource = "installed" // ~/.config/gode/plugins/<id>
	SourceDev       PluginSource = "dev"       // cfg.Plugins.DevPluginDirs
	SourceBundled   PluginSource = "bundled"   // <app>/plugins/<id>
)

type rpcPending struct {
	ch chan rpcResult
}

type rpcResult struct {
	raw json.RawMessage
	err error
}

// Instance supervises one out-of-process stdio-rpc plugin subprocess.
type Instance struct {
	Manifest godeplugin.Manifest
	Dir      string
	Source   PluginSource

	onNotify       func(pluginID string, n godeplugin.HostNotifyParams)
	onPersistState func(pluginID string, st godeplugin.HostPersistStateParams)

	lifecycleMu   sync.Mutex
	mu            sync.Mutex
	state         InstanceState
	lastErr       string
	statusText    string
	connected     bool
	cmd           *exec.Cmd
	stdin         io.WriteCloser
	wmu           sync.Mutex
	pending       map[int64]*rpcPending
	nextID        atomic.Int64
	stderrLines   []string
	crashTimes    []time.Time
	cachedTools   []godeplugin.MCPToolDef
	toolsLoaded   bool
	extraEnv      []string
	overrideCmd   string   // test/override hook
	overrideArgs  []string // test/override hook
	initParamsFn  func() godeplugin.InitParams
	shutdownDone  chan struct{}
	stoppingClean bool
}

// NewInstance constructs an unstarted Instance for manifest located in dir.
func NewInstance(m godeplugin.Manifest, dir string, src PluginSource, initFn func() godeplugin.InitParams, onNotify func(string, godeplugin.HostNotifyParams)) *Instance {
	return &Instance{
		Manifest:     m,
		Dir:          dir,
		Source:       src,
		state:        StateStopped,
		pending:      make(map[int64]*rpcPending),
		initParamsFn: initFn,
		onNotify:     onNotify,
	}
}

// SetPersistStateHandler wires a callback invoked when the plugin sends host/persistState.
func (p *Instance) SetPersistStateHandler(fn func(string, godeplugin.HostPersistStateParams)) {
	p.mu.Lock()
	p.onPersistState = fn
	p.mu.Unlock()
}

// SetTestCommand overrides the plugin executable, args, and extra env vars for tests.
func (p *Instance) SetTestCommand(cmd string, args, extraEnv []string) {
	p.mu.Lock()
	p.overrideCmd = cmd
	p.overrideArgs = append([]string(nil), args...)
	p.extraEnv = append([]string(nil), extraEnv...)
	p.mu.Unlock()
}

// State returns the current lifecycle state and last error message.
func (p *Instance) State() (InstanceState, string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.state, p.lastErr
}

// StatusInfo returns the plugin's status text and connected flag from initialize/views.
func (p *Instance) StatusInfo() (string, bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.statusText, p.connected
}

// Logs returns a copy of captured stderr lines (ring buffer up to 1000 lines).
func (p *Instance) Logs() []string {
	p.mu.Lock()
	defer p.mu.Unlock()
	out := make([]string, len(p.stderrLines))
	copy(out, p.stderrLines)
	return out
}

// ResetCircuitBreaker clears crash history so the user can manually retry starting a faulted plugin.
func (p *Instance) ResetCircuitBreaker() {
	p.mu.Lock()
	p.crashTimes = nil
	if p.state == StateFaulted {
		p.state = StateStopped
		p.lastErr = ""
	}
	p.mu.Unlock()
}

func (p *Instance) appendLog(line string) {
	line = strings.TrimRight(line, "\r\n")
	if line == "" {
		return
	}
	p.mu.Lock()
	if len(p.stderrLines) >= stderrRingCapacity {
		copy(p.stderrLines, p.stderrLines[1:])
		p.stderrLines[len(p.stderrLines)-1] = line
	} else {
		p.stderrLines = append(p.stderrLines, line)
	}
	p.mu.Unlock()
}

// EnsureStarted lazily launches the subprocess and runs plugin/initialize if not already running.
func (p *Instance) EnsureStarted(ctx context.Context) error {
	if p.Manifest.Runtime.Kind != "stdio-rpc" {
		return nil
	}
	p.mu.Lock()
	if p.state == StateRunning && p.cmd != nil {
		p.mu.Unlock()
		return nil
	}
	p.mu.Unlock()

	p.lifecycleMu.Lock()
	defer p.lifecycleMu.Unlock()

	p.mu.Lock()
	if p.state == StateRunning && p.cmd != nil {
		p.mu.Unlock()
		return nil
	}
	if p.state == StateFaulted {
		errMsg := p.lastErr
		p.mu.Unlock()
		return fmt.Errorf("插件 %s 连续崩溃已熔断，请在设置中查看日志并手动重启: %s", p.Manifest.ID, errMsg)
	}
	p.state = StateStarting
	p.lastErr = ""
	p.stoppingClean = false
	p.mu.Unlock()

	if err := p.startLocked(ctx); err != nil {
		p.mu.Lock()
		if p.state != StateFaulted {
			p.recordCrashLocked(err.Error())
		} else {
			p.lastErr = err.Error()
		}
		p.mu.Unlock()
		return err
	}
	return nil
}

func (p *Instance) recordCrashLocked(reason string) {
	now := time.Now()
	cutoff := now.Add(-crashWindow)
	kept := p.crashTimes[:0]
	for _, ts := range p.crashTimes {
		if ts.After(cutoff) {
			kept = append(kept, ts)
		}
	}
	kept = append(kept, now)
	p.crashTimes = kept
	p.lastErr = reason
	if len(kept) >= maxCrashesInWindow {
		p.state = StateFaulted
	} else {
		p.state = StateStopped
	}
}

func (p *Instance) startLocked(ctx context.Context) error {
	var exePath string
	var args []string
	if p.overrideCmd != "" {
		exePath = p.overrideCmd
		args = append([]string(nil), p.overrideArgs...)
	} else {
		var err error
		exePath, err = ResolveEntry(p.Manifest, p.Dir, runtime.GOOS, runtime.GOARCH)
		if err != nil {
			return err
		}
		args = append([]string(nil), p.Manifest.Runtime.Args...)
	}

	cmd := exec.Command(exePath, args...)
	cmd.Dir = p.Dir
	cmd.WaitDelay = 500 * time.Millisecond
	if len(p.extraEnv) > 0 {
		cmd.Env = append(cmd.Environ(), p.extraEnv...)
	}
	configureCmdProcGroup(cmd)

	stdin, err := cmd.StdinPipe()
	if err != nil {
		return fmt.Errorf("stdin pipe: %w", err)
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		_ = stdin.Close()
		return fmt.Errorf("stdout pipe: %w", err)
	}
	stderr, err := cmd.StderrPipe()
	if err != nil {
		_ = stdin.Close()
		_ = stdout.Close()
		return fmt.Errorf("stderr pipe: %w", err)
	}

	if err := cmd.Start(); err != nil {
		return fmt.Errorf("start plugin %s: %w", p.Manifest.ID, err)
	}

	doneCh := make(chan struct{})
	stderrDone := make(chan struct{})
	p.mu.Lock()
	p.cmd = cmd
	p.stdin = stdin
	p.pending = make(map[int64]*rpcPending)
	p.shutdownDone = doneCh
	p.toolsLoaded = false
	p.cachedTools = nil
	p.mu.Unlock()

	go func() {
		defer close(stderrDone)
		p.stderrLoop(stderr)
	}()
	go p.readLoop(stdout, stdin, cmd, stderrDone, doneCh)

	// Perform plugin/initialize handshake.
	initParams := godeplugin.InitParams{ProtocolVersion: godeplugin.ProtocolVersion}
	if p.initParamsFn != nil {
		initParams = p.initParamsFn()
	}
	initCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	var initRes godeplugin.InitResult
	if err := p.callRaw(initCtx, godeplugin.MethodInitialize, initParams, &initRes); err != nil {
		p.abortStartLocked(cmd, stdin, doneCh)
		return fmt.Errorf("initialize plugin %s: %w", p.Manifest.ID, err)
	}

	p.mu.Lock()
	p.state = StateRunning
	p.statusText = initRes.StatusText
	p.connected = initRes.Connected
	p.lastErr = ""
	p.mu.Unlock()
	return nil
}

func (p *Instance) stderrLoop(r io.Reader) {
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 0, 16*1024), 256*1024)
	for sc.Scan() {
		p.appendLog(sc.Text())
	}
}

func (p *Instance) readLoop(r io.Reader, stdin io.WriteCloser, cmd *exec.Cmd, stderrDone, doneCh chan struct{}) {
	defer close(doneCh)
	br := bufio.NewReaderSize(r, 64*1024)
	var readErr error
	for {
		raw, err := godeplugin.ReadMessage(br)
		if err != nil {
			readErr = err
			break
		}
		var msg godeplugin.RPCMessage
		if err := json.Unmarshal(raw, &msg); err != nil {
			p.appendLog("host: invalid JSON-RPC message: " + err.Error())
			continue
		}
		// Notification from plugin to host.
		if len(msg.ID) == 0 && msg.Method != "" {
			switch msg.Method {
			case godeplugin.MethodHostNotify:
				if p.onNotify != nil {
					var n godeplugin.HostNotifyParams
					if json.Unmarshal(msg.Params, &n) == nil {
						p.onNotify(p.Manifest.ID, n)
					}
				}
			case godeplugin.MethodHostPersistState:
				var st godeplugin.HostPersistStateParams
				if json.Unmarshal(msg.Params, &st) == nil {
					p.mu.Lock()
					if st.StatusText != "" {
						p.statusText = st.StatusText
					}
					if st.Connected != nil {
						p.connected = *st.Connected
					}
					cb := p.onPersistState
					p.mu.Unlock()
					if cb != nil {
						cb(p.Manifest.ID, st)
					}
				}
			}
			continue
		}
		// Response to a pending request.
		id, err := parseRPCID(msg.ID)
		if err != nil {
			continue
		}
		p.mu.Lock()
		pend, ok := p.pending[id]
		if ok {
			delete(p.pending, id)
		}
		p.mu.Unlock()
		if !ok {
			continue
		}
		if msg.Error != nil {
			pend.ch <- rpcResult{err: msg.Error}
		} else {
			pend.ch <- rpcResult{raw: msg.Result}
		}
	}

	// If framing broke while process is still alive, terminate it before Wait so we never deadlock.
	if readErr != nil && !errors.Is(readErr, io.EOF) {
		if stdin != nil {
			_ = stdin.Close()
		}
		killCmdProcGroup(cmd)
	}
	// Drain stderr before Wait to satisfy os/exec.Cmd.StderrPipe contract.
	select {
	case <-stderrDone:
	case <-time.After(500 * time.Millisecond):
	}
	waitErr := cmd.Wait()

	p.mu.Lock()
	clean := p.stoppingClean
	// Fail all in-flight RPC calls.
	errReason := "plugin process exited"
	if waitErr != nil {
		errReason = fmt.Sprintf("plugin process exited: %v", waitErr)
	} else if readErr != nil && !errors.Is(readErr, io.EOF) {
		errReason = fmt.Sprintf("plugin read error: %v", readErr)
	}
	for id, pend := range p.pending {
		pend.ch <- rpcResult{err: errors.New(errReason)}
		delete(p.pending, id)
	}
	if p.cmd == cmd {
		p.cmd = nil
		p.stdin = nil
	}
	if clean {
		p.state = StateStopped
	} else if p.state == StateRunning {
		// Post-initialize unexpected crash; startup crashes are accounted by EnsureStarted.
		p.recordCrashLocked(errReason)
	}
	p.mu.Unlock()
}

func (p *Instance) abortStartLocked(cmd *exec.Cmd, stdin io.WriteCloser, doneCh chan struct{}) {
	if stdin != nil {
		_ = stdin.Close()
	}
	killCmdProcGroup(cmd)
	if doneCh != nil {
		select {
		case <-doneCh:
		case <-time.After(500 * time.Millisecond):
		}
	}
	p.mu.Lock()
	if p.cmd == cmd {
		p.cmd = nil
		p.stdin = nil
	}
	p.mu.Unlock()
}

func parseRPCID(raw json.RawMessage) (int64, error) {
	s := strings.TrimSpace(string(raw))
	s = strings.Trim(s, `"`)
	return strconv.ParseInt(s, 10, 64)
}

// Call invokes a JSON-RPC method on the plugin, lazily starting it first.
func (p *Instance) Call(ctx context.Context, method string, params any, out any) error {
	if err := p.EnsureStarted(ctx); err != nil {
		return err
	}
	return p.callRaw(ctx, method, params, out)
}

func (p *Instance) callRaw(ctx context.Context, method string, params any, out any) error {
	if _, hasDeadline := ctx.Deadline(); !hasDeadline {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, defaultRPCTimeout)
		defer cancel()
	}

	id := p.nextID.Add(1)
	pend := &rpcPending{ch: make(chan rpcResult, 1)}

	p.mu.Lock()
	stdin := p.stdin
	if stdin == nil {
		p.mu.Unlock()
		return fmt.Errorf("plugin %s is not running", p.Manifest.ID)
	}
	p.pending[id] = pend
	p.mu.Unlock()

	var rawParams json.RawMessage
	if params != nil {
		b, err := json.Marshal(params)
		if err != nil {
			p.removePending(id)
			return err
		}
		rawParams = b
	}
	req := godeplugin.RPCMessage{
		JSONRPC: "2.0",
		ID:      json.RawMessage(strconv.FormatInt(id, 10)),
		Method:  method,
		Params:  rawParams,
	}

	p.wmu.Lock()
	writeErr := godeplugin.WriteMessage(stdin, req)
	p.wmu.Unlock()
	if writeErr != nil {
		p.removePending(id)
		return fmt.Errorf("write rpc %s to %s: %w", method, p.Manifest.ID, writeErr)
	}

	select {
	case <-ctx.Done():
		p.removePending(id)
		return fmt.Errorf("plugin %s rpc %s: %w", p.Manifest.ID, method, ctx.Err())
	case res := <-pend.ch:
		if res.err != nil {
			return res.err
		}
		if out != nil && len(res.raw) > 0 && string(res.raw) != "null" {
			if err := json.Unmarshal(res.raw, out); err != nil {
				return fmt.Errorf("decode rpc %s response: %w", method, err)
			}
		}
		return nil
	}
}

func (p *Instance) removePending(id int64) {
	p.mu.Lock()
	delete(p.pending, id)
	p.mu.Unlock()
}

// Stop gracefully shuts down the plugin subprocess with a bounded timeout,
// falling back to killing the process group so no orphan processes remain.
func (p *Instance) Stop() error {
	p.lifecycleMu.Lock()
	defer p.lifecycleMu.Unlock()

	p.mu.Lock()
	cmd := p.cmd
	stdin := p.stdin
	doneCh := p.shutdownDone
	if cmd == nil {
		p.state = StateStopped
		p.mu.Unlock()
		return nil
	}
	p.stoppingClean = true
	p.mu.Unlock()

	// Best-effort plugin/shutdown RPC.
	shutCtx, cancel := context.WithTimeout(context.Background(), shutdownGraceTimeout)
	_ = p.callRaw(shutCtx, godeplugin.MethodShutdown, nil, nil)
	cancel()

	if stdin != nil {
		_ = stdin.Close()
	}

	if doneCh != nil {
		select {
		case <-doneCh:
		case <-time.After(shutdownGraceTimeout):
			killCmdProcGroup(cmd)
			select {
			case <-doneCh:
			case <-time.After(500 * time.Millisecond):
			}
		}
	} else {
		killCmdProcGroup(cmd)
	}

	p.mu.Lock()
	if p.cmd == cmd {
		p.state = StateStopped
		p.cmd = nil
		p.stdin = nil
	}
	p.mu.Unlock()
	return nil
}

// PushConfig sends updated config + secrets if the plugin is already running.
func (p *Instance) PushConfig(ctx context.Context, cfg, sec map[string]string) error {
	p.mu.Lock()
	running := p.state == StateRunning
	p.mu.Unlock()
	if !running {
		return nil
	}
	return p.callRaw(ctx, godeplugin.MethodConfigChanged, godeplugin.ConfigChangedParams{
		Config:  cfg,
		Secrets: sec,
	}, nil)
}

// TestConnection invokes plugin/testConnection.
func (p *Instance) TestConnection(ctx context.Context) (godeplugin.TestConnectionResult, error) {
	var res godeplugin.TestConnectionResult
	err := p.Call(ctx, godeplugin.MethodTestConn, nil, &res)
	if err == nil {
		p.mu.Lock()
		p.connected = res.OK
		if res.Account != "" {
			p.statusText = res.Account
		}
		p.mu.Unlock()
	}
	return res, err
}

// QueryView invokes view/query.
func (p *Instance) QueryView(ctx context.Context, params godeplugin.ViewQueryParams) (godeplugin.ViewQueryResult, error) {
	var res godeplugin.ViewQueryResult
	err := p.Call(ctx, godeplugin.MethodViewQuery, params, &res)
	if err == nil && res.StatusText != "" {
		p.mu.Lock()
		p.statusText = res.StatusText
		p.mu.Unlock()
	}
	return res, err
}

// OpenDocument invokes document/open.
func (p *Instance) OpenDocument(ctx context.Context, params godeplugin.DocumentOpenParams) (godeplugin.DocumentView, error) {
	var res godeplugin.DocumentView
	err := p.Call(ctx, godeplugin.MethodDocumentOpen, params, &res)
	return res, err
}

// ResolveAsset invokes asset/resolve.
func (p *Instance) ResolveAsset(ctx context.Context, rawURL string) (godeplugin.AssetResolveResult, error) {
	var res godeplugin.AssetResolveResult
	err := p.Call(ctx, godeplugin.MethodAssetResolve, godeplugin.AssetResolveParams{URL: rawURL}, &res)
	return res, err
}

// ExecuteAction invokes action/execute.
func (p *Instance) ExecuteAction(ctx context.Context, params godeplugin.ActionExecuteParams) (godeplugin.ActionExecuteResult, error) {
	var res godeplugin.ActionExecuteResult
	err := p.Call(ctx, godeplugin.MethodActionExecute, params, &res)
	return res, err
}

// ListMCPTools invokes mcp/listTools and caches the tool declarations per process lifecycle.
func (p *Instance) ListMCPTools(ctx context.Context) ([]godeplugin.MCPToolDef, error) {
	p.mu.Lock()
	if p.toolsLoaded && p.state == StateRunning {
		out := append([]godeplugin.MCPToolDef(nil), p.cachedTools...)
		p.mu.Unlock()
		return out, nil
	}
	p.mu.Unlock()

	var res godeplugin.MCPListToolsResult
	if err := p.Call(ctx, godeplugin.MethodMCPListTools, nil, &res); err != nil {
		return nil, err
	}
	p.mu.Lock()
	p.cachedTools = append([]godeplugin.MCPToolDef(nil), res.Tools...)
	p.toolsLoaded = true
	p.mu.Unlock()
	return res.Tools, nil
}

// CallMCPTool invokes mcp/callTool.
func (p *Instance) CallMCPTool(ctx context.Context, name string, args json.RawMessage) (godeplugin.MCPToolCallResult, error) {
	var res godeplugin.MCPToolCallResult
	err := p.Call(ctx, godeplugin.MethodMCPCallTool, godeplugin.MCPToolCallParams{
		Name:      name,
		Arguments: args,
	}, &res)
	return res, err
}
