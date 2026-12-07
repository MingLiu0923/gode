package dap

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// LaunchConfig configures a Delve DAP debug session (launch or attach).
type LaunchConfig struct {
	Mode        string            `json:"mode"`                   // "debug" (default), "test", or "attach"
	Program     string            `json:"program"`                // package path or dir (default ".")
	ProcessID   int               `json:"process_id,omitempty"`   // target PID when Mode == "attach"
	Args        []string          `json:"args,omitempty"`         // program args (e.g. ["-test.run", "^TestFoo$"])
	Env         map[string]string `json:"env,omitempty"`          // optional environment variables
	WorkDir     string            `json:"work_dir,omitempty"`     // optional working directory override
	BuildFlags  string            `json:"build_flags,omitempty"`  // extra go build flags (e.g. "-mod=readonly")
	StopOnEntry bool              `json:"stop_on_entry,omitempty"`
}

// BreakpointSpec is a source breakpoint sent to Delve.
type BreakpointSpec struct {
	Line      int    `json:"line"`
	Condition string `json:"condition,omitempty"`
}

// Goroutine represents a Go goroutine / DAP thread.
type Goroutine struct {
	ID   int    `json:"id"`
	Name string `json:"name"`
}

// StackFrame represents one frame in a paused call stack.
type StackFrame struct {
	ID      int    `json:"id"`
	Name    string `json:"name"`
	Path    string `json:"path"`
	RelPath string `json:"rel_path"`
	Line    int    `json:"line"`
	Col     int    `json:"col"`
}

// Variable represents a local variable, argument, or struct field.
type Variable struct {
	Name  string `json:"name"`
	Value string `json:"value"`
	Type  string `json:"type,omitempty"`
	Ref   int    `json:"variables_reference,omitempty"`
}

// Snapshot is an immutable view of the active debug session for GUI and MCP.
type Snapshot struct {
	State           string       `json:"state"` // "idle", "running", "paused", "exited"
	Mode            string       `json:"mode,omitempty"`
	Program         string       `json:"program,omitempty"`
	StopReason      string       `json:"stop_reason,omitempty"`
	StoppedThreadID int          `json:"stopped_thread_id,omitempty"`
	CurrentPath     string       `json:"current_path,omitempty"`
	CurrentRelPath  string       `json:"current_rel_path,omitempty"`
	CurrentLine     int          `json:"current_line,omitempty"`
	Goroutines      []Goroutine  `json:"goroutines,omitempty"`
	Stack           []StackFrame `json:"stack,omitempty"`
	Variables       []Variable   `json:"variables,omitempty"`
	Output          []string     `json:"output,omitempty"`
}

type dapMessage struct {
	Seq        int             `json:"seq"`
	Type       string          `json:"type"` // "request", "response", "event"
	Command    string          `json:"command,omitempty"`
	Arguments  json.RawMessage `json:"arguments,omitempty"`
	RequestSeq int             `json:"request_seq,omitempty"`
	Success    bool            `json:"success,omitempty"`
	Message    string          `json:"message,omitempty"`
	Body       json.RawMessage `json:"body,omitempty"`
	Event      string          `json:"event,omitempty"`
}

type pendingResp struct {
	body json.RawMessage
	err  error
}

// Client manages a single Delve DAP debug session over TCP.
type Client struct {
	rootDir string
	cmd     *exec.Cmd
	conn    net.Conn
	reader  *bufio.Reader

	writeMu sync.Mutex
	nextSeq atomic.Int64

	pendingMu sync.Mutex
	pending   map[int]chan pendingResp

	initializedCh chan struct{}
	initOnce      sync.Once

	stateMu sync.RWMutex
	snap    Snapshot

	onChange func(Snapshot)
	closing  atomic.Bool
	closed   atomic.Bool
	done     chan struct{}
}

// Start launches `dlv dap`, connects over TCP, sets initial breakpoints, and starts execution.
func Start(ctx context.Context, rootDir string, cfg LaunchConfig, breakpoints map[string][]BreakpointSpec, onChange func(Snapshot)) (*Client, error) {
	absRoot, err := filepath.Abs(rootDir)
	if err != nil {
		return nil, err
	}
	if resolved, err := filepath.EvalSymlinks(absRoot); err == nil {
		absRoot = resolved
	}

	dlvPath, err := findDlv()
	if err != nil {
		return nil, err
	}

	if cfg.Mode == "" {
		cfg.Mode = "debug"
	}
	if cfg.Program == "" {
		cfg.Program = "."
	}

	cmd := exec.Command(dlvPath, "dap", "--listen=127.0.0.1:0", "--check-go-version=false")
	cmd.Dir = absRoot
	cmd.Env = os.Environ()

	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, fmt.Errorf("dlv stdout pipe: %w", err)
	}
	stderr, err := cmd.StderrPipe()
	if err != nil {
		return nil, fmt.Errorf("dlv stderr pipe: %w", err)
	}

	if err := cmd.Start(); err != nil {
		return nil, fmt.Errorf("start dlv dap: %w", err)
	}

	// Read the listening address printed by dlv dap.
	addrCh := make(chan string, 1)
	errCh := make(chan error, 1)
	go func() {
		sc := bufio.NewScanner(stdout)
		for sc.Scan() {
			line := sc.Text()
			if idx := strings.Index(line, "DAP server listening at:"); idx >= 0 {
				addr := strings.TrimSpace(line[idx+len("DAP server listening at:"):])
				addrCh <- addr
				// Keep draining stdout so dlv never blocks.
				for sc.Scan() {
				}
				return
			}
		}
		errCh <- errors.New("dlv dap exited before printing listen address")
	}()
	go io.Copy(io.Discard, stderr)

	var addr string
	select {
	case addr = <-addrCh:
	case e := <-errCh:
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
		return nil, e
	case <-ctx.Done():
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
		return nil, ctx.Err()
	}

	conn, err := net.DialTimeout("tcp", addr, 5*time.Second)
	if err != nil {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
		return nil, fmt.Errorf("dial dlv dap %s: %w", addr, err)
	}

	c := &Client{
		rootDir:       absRoot,
		cmd:           cmd,
		conn:          conn,
		reader:        bufio.NewReaderSize(conn, 64*1024),
		pending:       make(map[int]chan pendingResp),
		initializedCh: make(chan struct{}),
		onChange:      onChange,
		done:          make(chan struct{}),
		snap: Snapshot{
			State:   "running",
			Mode:    cfg.Mode,
			Program: cfg.Program,
		},
	}

	go c.readLoop()

	// 1. initialize
	if _, err := c.request(ctx, "initialize", map[string]any{
		"clientID":                     "gode",
		"clientName":                   "Gode IDE",
		"adapterID":                    "dlv-dap",
		"linesStartAt1":                true,
		"columnsStartAt1":              true,
		"pathFormat":                   "path",
		"supportsVariableType":         true,
		"supportsRunInTerminalRequest": false,
	}); err != nil {
		_ = c.Close()
		return nil, fmt.Errorf("dap initialize: %w", err)
	}

	// 2. launch or attach (async: dlv emits `initialized` event before completing)
	reqCmd := "launch"
	cwd := absRoot
	if strings.TrimSpace(cfg.WorkDir) != "" {
		if filepath.IsAbs(cfg.WorkDir) {
			cwd = cfg.WorkDir
		} else {
			cwd = filepath.Join(absRoot, cfg.WorkDir)
		}
	}
	launchArgs := map[string]any{
		"request":     "launch",
		"mode":        cfg.Mode,
		"program":     cfg.Program,
		"cwd":         cwd,
		"stopOnEntry": cfg.StopOnEntry,
	}
	if cfg.Mode == "attach" || cfg.ProcessID > 0 {
		reqCmd = "attach"
		launchArgs = map[string]any{
			"request":   "attach",
			"mode":      "local",
			"processId": cfg.ProcessID,
			"cwd":       cwd,
		}
	} else {
		if len(cfg.Args) > 0 {
			launchArgs["args"] = cfg.Args
		}
		if len(cfg.Env) > 0 {
			launchArgs["env"] = cfg.Env
		}
		if strings.TrimSpace(cfg.BuildFlags) != "" {
			launchArgs["buildFlags"] = cfg.BuildFlags
		}
	}

	launchDone := make(chan error, 1)
	go func() {
		_, lErr := c.request(ctx, reqCmd, launchArgs)
		launchDone <- lErr
	}()

	// 3. wait for `initialized` event (or early launch failure, e.g. build error)
	select {
	case <-c.initializedCh:
	case lErr := <-launchDone:
		if lErr != nil {
			_ = c.Close()
			return nil, fmt.Errorf("dap launch: %w", lErr)
		}
	case <-ctx.Done():
		_ = c.Close()
		return nil, ctx.Err()
	}

	// 4. send initial breakpoints
	for filePath, specs := range breakpoints {
		if len(specs) == 0 {
			continue
		}
		_ = c.SetBreakpoints(ctx, filePath, specs)
	}

	// 5. configurationDone
	if _, err := c.request(ctx, "configurationDone", nil); err != nil {
		_ = c.Close()
		return nil, fmt.Errorf("dap configurationDone: %w", err)
	}

	// 6. await launch confirmation
	select {
	case lErr := <-launchDone:
		if lErr != nil {
			_ = c.Close()
			return nil, fmt.Errorf("dap launch: %w", lErr)
		}
	case <-ctx.Done():
		_ = c.Close()
		return nil, ctx.Err()
	}

	c.emitChange()
	return c, nil
}

func findDlv() (string, error) {
	if p, err := exec.LookPath("dlv"); err == nil {
		return p, nil
	}
	home, _ := os.UserHomeDir()
	candidates := []string{
		filepath.Join(home, "go", "bin", "dlv"),
		filepath.Join(home, "go_path", "bin", "dlv"),
		filepath.Join(home, "gopath", "bin", "dlv"),
		"/opt/homebrew/bin/dlv",
		"/usr/local/bin/dlv",
	}
	for _, p := range candidates {
		if info, err := os.Stat(p); err == nil && !info.IsDir() {
			return p, nil
		}
	}
	return "", errors.New("dlv (Delve) not found in PATH or GOPATH/bin")
}

// Snapshot returns a copy of the current debug state.
func (c *Client) Snapshot() Snapshot {
	c.stateMu.RLock()
	defer c.stateMu.RUnlock()
	s := c.snap
	s.Goroutines = append([]Goroutine(nil), c.snap.Goroutines...)
	s.Stack = append([]StackFrame(nil), c.snap.Stack...)
	s.Variables = append([]Variable(nil), c.snap.Variables...)
	s.Output = append([]string(nil), c.snap.Output...)
	return s
}

// SetBreakpoints updates all source breakpoints for a single file.
func (c *Client) SetBreakpoints(ctx context.Context, absPath string, specs []BreakpointSpec) error {
	if resolved, err := filepath.EvalSymlinks(absPath); err == nil {
		absPath = resolved
	}
	bps := make([]map[string]any, 0, len(specs))
	for _, s := range specs {
		m := map[string]any{"line": s.Line}
		if s.Condition != "" {
			m["condition"] = s.Condition
		}
		bps = append(bps, m)
	}
	_, err := c.request(ctx, "setBreakpoints", map[string]any{
		"source":      map[string]any{"path": absPath},
		"breakpoints": bps,
	})
	return err
}

func (c *Client) Continue(ctx context.Context) error {
	tid := c.activeThreadID()
	_, err := c.request(ctx, "continue", map[string]any{"threadId": tid})
	if err == nil {
		c.markRunning()
	}
	return err
}

func (c *Client) StepOver(ctx context.Context) error {
	tid := c.activeThreadID()
	_, err := c.request(ctx, "next", map[string]any{"threadId": tid})
	if err == nil {
		c.markRunning()
	}
	return err
}

// StepInTarget represents one callable target on the paused line (DAP stepInTargets).
type StepInTarget struct {
	ID    int    `json:"id"`
	Label string `json:"label"`
}

func (c *Client) StepIn(ctx context.Context) error {
	tid := c.activeThreadID()
	_, err := c.request(ctx, "stepIn", map[string]any{"threadId": tid})
	if err == nil {
		c.markRunning()
	}
	return err
}

// StepInTargets queries DAP stepInTargets for the given stack frame (GoLand ⇧F7 Smart Step Into).
func (c *Client) StepInTargets(ctx context.Context, frameID int) ([]StepInTarget, error) {
	if frameID <= 0 {
		c.stateMu.RLock()
		if len(c.snap.Stack) > 0 {
			frameID = c.snap.Stack[0].ID
		}
		c.stateMu.RUnlock()
	}
	if frameID <= 0 {
		return nil, nil
	}
	raw, err := c.request(ctx, "stepInTargets", map[string]any{"frameId": frameID})
	if err != nil {
		return nil, err
	}
	var body struct {
		Targets []StepInTarget `json:"targets"`
	}
	if err := json.Unmarshal(raw, &body); err != nil {
		return nil, err
	}
	return body.Targets, nil
}

// StepInTarget executes stepIn directly into targetID returned by StepInTargets.
func (c *Client) StepInTarget(ctx context.Context, targetID int) error {
	tid := c.activeThreadID()
	args := map[string]any{"threadId": tid}
	if targetID > 0 {
		args["targetId"] = targetID
	}
	_, err := c.request(ctx, "stepIn", args)
	if err == nil {
		c.markRunning()
	}
	return err
}

func (c *Client) StepOut(ctx context.Context) error {
	tid := c.activeThreadID()
	_, err := c.request(ctx, "stepOut", map[string]any{"threadId": tid})
	if err == nil {
		c.markRunning()
	}
	return err
}

func (c *Client) Pause(ctx context.Context) error {
	_, err := c.request(ctx, "pause", map[string]any{"threadId": c.activeThreadID()})
	return err
}

// Evaluate evaluates a Go expression in the top paused stack frame (or frameID if > 0).
func (c *Client) Evaluate(ctx context.Context, expr string, frameID int) (string, string, error) {
	if frameID <= 0 {
		c.stateMu.RLock()
		if len(c.snap.Stack) > 0 {
			frameID = c.snap.Stack[0].ID
		}
		c.stateMu.RUnlock()
	}
	args := map[string]any{
		"expression": expr,
		"context":    "repl",
	}
	if frameID > 0 {
		args["frameId"] = frameID
	}
	raw, err := c.request(ctx, "evaluate", args)
	if err != nil {
		return "", "", err
	}
	var res struct {
		Result string `json:"result"`
		Type   string `json:"type"`
	}
	if err := json.Unmarshal(raw, &res); err != nil {
		return "", "", err
	}
	return res.Result, res.Type, nil
}

// SelectFrame switches the inspected stack frame and reloads its local variables.
func (c *Client) SelectFrame(ctx context.Context, frameID int) error {
	vars, err := c.fetchFrameVariables(ctx, frameID)
	if err != nil {
		return err
	}
	c.stateMu.Lock()
	c.snap.Variables = vars
	for _, f := range c.snap.Stack {
		if f.ID == frameID && f.Path != "" {
			c.snap.CurrentPath = f.Path
			c.snap.CurrentRelPath = f.RelPath
			c.snap.CurrentLine = f.Line
			break
		}
	}
	c.stateMu.Unlock()
	c.emitChange()
	return nil
}

// SelectThread switches the inspected goroutine/thread, reloads its stackTrace
// and top frame variables, and updates the live snapshot.
func (c *Client) SelectThread(ctx context.Context, threadID int) error {
	if threadID <= 0 {
		return errors.New("invalid thread id")
	}
	stack := c.fetchStackTrace(ctx, threadID)
	var vars []Variable
	var curPath, curRel string
	var curLine int
	if len(stack) > 0 {
		curPath = stack[0].Path
		curRel = stack[0].RelPath
		curLine = stack[0].Line
		vars, _ = c.fetchFrameVariables(ctx, stack[0].ID)
	}
	c.stateMu.Lock()
	c.snap.StoppedThreadID = threadID
	c.snap.Stack = stack
	c.snap.Variables = vars
	if curPath != "" {
		c.snap.CurrentPath = curPath
		c.snap.CurrentRelPath = curRel
		c.snap.CurrentLine = curLine
	}
	c.stateMu.Unlock()
	c.emitChange()
	return nil
}

// ExpandVariable fetches child fields/elements for a compound variable reference (struct/map/slice).
func (c *Client) ExpandVariable(ctx context.Context, varRef int) ([]Variable, error) {
	if varRef <= 0 {
		return nil, nil
	}
	raw, err := c.request(ctx, "variables", map[string]any{
		"variablesReference": varRef,
	})
	if err != nil {
		return nil, err
	}
	var vb struct {
		Variables []struct {
			Name               string `json:"name"`
			Value              string `json:"value"`
			Type               string `json:"type"`
			VariablesReference int    `json:"variablesReference"`
		} `json:"variables"`
	}
	if err := json.Unmarshal(raw, &vb); err != nil {
		return nil, err
	}
	out := make([]Variable, 0, len(vb.Variables))
	for _, v := range vb.Variables {
		out = append(out, Variable{
			Name:  v.Name,
			Value: v.Value,
			Type:  v.Type,
			Ref:   v.VariablesReference,
		})
	}
	return out, nil
}

// Close terminates the debug session gracefully by sending a DAP disconnect
// request before marking the client closed and reaping the dlv subprocess.
func (c *Client) Close() error {
	if !c.closing.CompareAndSwap(false, true) {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 1500*time.Millisecond)
	_, _ = c.request(ctx, "disconnect", map[string]any{"terminateDebuggee": true})
	cancel()

	c.closed.Store(true)
	if c.conn != nil {
		_ = c.conn.Close()
	}
	if c.cmd != nil && c.cmd.Process != nil {
		waitCh := make(chan error, 1)
		go func() {
			waitCh <- c.cmd.Wait()
		}()
		select {
		case <-waitCh:
		case <-time.After(500 * time.Millisecond):
			_ = c.cmd.Process.Kill()
			<-waitCh
		}
	}
	c.stateMu.Lock()
	c.snap.State = "exited"
	c.snap.CurrentPath = ""
	c.snap.CurrentRelPath = ""
	c.snap.CurrentLine = 0
	c.stateMu.Unlock()
	c.emitChange()
	return nil
}

func (c *Client) activeThreadID() int {
	c.stateMu.RLock()
	defer c.stateMu.RUnlock()
	if c.snap.StoppedThreadID > 0 {
		return c.snap.StoppedThreadID
	}
	return 1
}

func (c *Client) markRunning() {
	c.stateMu.Lock()
	c.snap.State = "running"
	c.snap.CurrentPath = ""
	c.snap.CurrentRelPath = ""
	c.snap.CurrentLine = 0
	c.stateMu.Unlock()
	c.emitChange()
}

func (c *Client) emitChange() {
	if c.onChange != nil {
		c.onChange(c.Snapshot())
	}
}

func (c *Client) request(ctx context.Context, command string, args any) (json.RawMessage, error) {
	if c.closed.Load() {
		return nil, errors.New("debug session closed")
	}
	seq := int(c.nextSeq.Add(1))
	var rawArgs json.RawMessage
	if args != nil {
		b, err := json.Marshal(args)
		if err != nil {
			return nil, err
		}
		rawArgs = b
	}
	ch := make(chan pendingResp, 1)
	c.pendingMu.Lock()
	c.pending[seq] = ch
	c.pendingMu.Unlock()

	msg := dapMessage{
		Seq:       seq,
		Type:      "request",
		Command:   command,
		Arguments: rawArgs,
	}
	if err := c.writeMessage(msg); err != nil {
		c.pendingMu.Lock()
		delete(c.pending, seq)
		c.pendingMu.Unlock()
		return nil, err
	}

	select {
	case r := <-ch:
		return r.body, r.err
	case <-ctx.Done():
		c.pendingMu.Lock()
		delete(c.pending, seq)
		c.pendingMu.Unlock()
		return nil, ctx.Err()
	case <-c.done:
		return nil, errors.New("dlv dap connection closed")
	}
}

func (c *Client) writeMessage(msg dapMessage) error {
	body, err := json.Marshal(msg)
	if err != nil {
		return err
	}
	header := fmt.Sprintf("Content-Length: %d\r\n\r\n", len(body))
	c.writeMu.Lock()
	defer c.writeMu.Unlock()
	if _, err := io.WriteString(c.conn, header); err != nil {
		return err
	}
	_, err = c.conn.Write(body)
	return err
}

func (c *Client) readLoop() {
	defer func() {
		close(c.done)
		c.pendingMu.Lock()
		for seq, ch := range c.pending {
			ch <- pendingResp{err: errors.New("dlv dap closed")}
			delete(c.pending, seq)
		}
		c.pendingMu.Unlock()
		c.stateMu.Lock()
		if c.snap.State != "exited" {
			c.snap.State = "exited"
			c.snap.CurrentPath = ""
			c.snap.CurrentRelPath = ""
			c.snap.CurrentLine = 0
		}
		c.stateMu.Unlock()
		c.emitChange()
	}()

	for {
		contentLen := -1
		for {
			line, err := c.reader.ReadString('\n')
			if err != nil {
				return
			}
			line = strings.TrimRight(line, "\r\n")
			if line == "" {
				break
			}
			if strings.HasPrefix(strings.ToLower(line), "content-length:") {
				n, err := strconv.Atoi(strings.TrimSpace(line[len("content-length:"):]))
				if err == nil {
					contentLen = n
				}
			}
		}
		if contentLen <= 0 {
			continue
		}
		buf := make([]byte, contentLen)
		if _, err := io.ReadFull(c.reader, buf); err != nil {
			return
		}
		var msg dapMessage
		if err := json.Unmarshal(buf, &msg); err != nil {
			continue
		}

		switch msg.Type {
		case "response":
			c.pendingMu.Lock()
			ch, ok := c.pending[msg.RequestSeq]
			if ok {
				delete(c.pending, msg.RequestSeq)
			}
			c.pendingMu.Unlock()
			if ok {
				var err error
				if !msg.Success {
					errMsg := msg.Message
					var errBody struct {
						Error struct {
							Format string `json:"format"`
						} `json:"error"`
					}
					if json.Unmarshal(msg.Body, &errBody) == nil && errBody.Error.Format != "" {
						errMsg = errBody.Error.Format
					}
					err = errors.New(errMsg)
				}
				ch <- pendingResp{body: msg.Body, err: err}
			}
		case "event":
			c.handleEvent(msg)
		}
	}
}

func (c *Client) handleEvent(msg dapMessage) {
	switch msg.Event {
	case "initialized":
		c.initOnce.Do(func() { close(c.initializedCh) })
	case "output":
		var body struct {
			Category string `json:"category"`
			Output   string `json:"output"`
		}
		if json.Unmarshal(msg.Body, &body) == nil && body.Output != "" {
			c.stateMu.Lock()
			lines := strings.Split(strings.TrimRight(body.Output, "\n"), "\n")
			c.snap.Output = append(c.snap.Output, lines...)
			if len(c.snap.Output) > 300 {
				c.snap.Output = c.snap.Output[len(c.snap.Output)-300:]
			}
			c.stateMu.Unlock()
			c.emitChange()
		}
	case "stopped":
		var body struct {
			Reason   string `json:"reason"`
			ThreadID int    `json:"threadId"`
		}
		if json.Unmarshal(msg.Body, &body) == nil {
			go c.refreshPausedState(body.ThreadID, body.Reason)
		}
	case "continued":
		c.markRunning()
	case "terminated", "exited":
		c.stateMu.Lock()
		c.snap.State = "exited"
		c.snap.CurrentPath = ""
		c.snap.CurrentRelPath = ""
		c.snap.CurrentLine = 0
		c.stateMu.Unlock()
		c.emitChange()
	}
}

func (c *Client) refreshPausedState(threadID int, reason string) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	goroutines := c.fetchThreads(ctx)
	if threadID <= 0 && len(goroutines) > 0 {
		threadID = goroutines[0].ID
	}
	stack := c.fetchStackTrace(ctx, threadID)
	var vars []Variable
	var curPath, curRel string
	var curLine int
	if len(stack) > 0 {
		curPath = stack[0].Path
		curRel = stack[0].RelPath
		curLine = stack[0].Line
		vars, _ = c.fetchFrameVariables(ctx, stack[0].ID)
	}

	c.stateMu.Lock()
	c.snap.State = "paused"
	c.snap.StopReason = reason
	c.snap.StoppedThreadID = threadID
	c.snap.CurrentPath = curPath
	c.snap.CurrentRelPath = curRel
	c.snap.CurrentLine = curLine
	c.snap.Goroutines = goroutines
	c.snap.Stack = stack
	c.snap.Variables = vars
	c.stateMu.Unlock()
	c.emitChange()
}

func (c *Client) fetchThreads(ctx context.Context) []Goroutine {
	raw, err := c.request(ctx, "threads", nil)
	if err != nil {
		return nil
	}
	var body struct {
		Threads []Goroutine `json:"threads"`
	}
	if json.Unmarshal(raw, &body) != nil {
		return nil
	}
	return body.Threads
}

func (c *Client) fetchStackTrace(ctx context.Context, threadID int) []StackFrame {
	raw, err := c.request(ctx, "stackTrace", map[string]any{
		"threadId":   threadID,
		"startFrame": 0,
		"levels":     30,
	})
	if err != nil {
		return nil
	}
	var body struct {
		StackFrames []struct {
			ID     int    `json:"id"`
			Name   string `json:"name"`
			Line   int    `json:"line"`
			Column int    `json:"column"`
			Source struct {
				Path string `json:"path"`
			} `json:"source"`
		} `json:"stackFrames"`
	}
	if json.Unmarshal(raw, &body) != nil {
		return nil
	}
	out := make([]StackFrame, 0, len(body.StackFrames))
	for _, f := range body.StackFrames {
		p := filepath.Clean(f.Source.Path)
		rel := p
		if f.Source.Path != "" {
			if r, err := filepath.Rel(c.rootDir, p); err == nil {
				rel = filepath.ToSlash(r)
			}
		} else {
			p = ""
			rel = ""
		}
		out = append(out, StackFrame{
			ID:      f.ID,
			Name:    f.Name,
			Path:    p,
			RelPath: rel,
			Line:    f.Line,
			Col:     f.Column,
		})
	}
	return out
}

func (c *Client) fetchFrameVariables(ctx context.Context, frameID int) ([]Variable, error) {
	raw, err := c.request(ctx, "scopes", map[string]any{"frameId": frameID})
	if err != nil {
		return nil, err
	}
	var scopesBody struct {
		Scopes []struct {
			Name               string `json:"name"`
			VariablesReference int    `json:"variablesReference"`
		} `json:"scopes"`
	}
	if err := json.Unmarshal(raw, &scopesBody); err != nil {
		return nil, err
	}

	var all []Variable
	for _, sc := range scopesBody.Scopes {
		if sc.VariablesReference == 0 {
			continue
		}
		// Skip huge Globals scope unless there are no Locals; keep Locals & Arguments crisp.
		if strings.EqualFold(sc.Name, "Globals") {
			continue
		}
		vraw, err := c.request(ctx, "variables", map[string]any{
			"variablesReference": sc.VariablesReference,
		})
		if err != nil {
			continue
		}
		var vb struct {
			Variables []struct {
				Name               string `json:"name"`
				Value              string `json:"value"`
				Type               string `json:"type"`
				VariablesReference int    `json:"variablesReference"`
			} `json:"variables"`
		}
		if json.Unmarshal(vraw, &vb) != nil {
			continue
		}
		for _, v := range vb.Variables {
			all = append(all, Variable{
				Name:  v.Name,
				Value: v.Value,
				Type:  v.Type,
				Ref:   v.VariablesReference,
			})
		}
	}
	return all, nil
}
