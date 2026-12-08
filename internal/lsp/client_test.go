package lsp

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"io"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"
)

func TestEnsureEnvPathDir(t *testing.T) {
	env := []string{"HOME=/Users/dev", "PATH=/usr/bin:/bin"}
	got := ensureEnvPathDir(env, "/Users/dev/.g/go/bin")
	var pathVal string
	for _, kv := range got {
		if strings.HasPrefix(kv, "PATH=") {
			pathVal = kv[len("PATH="):]
		}
	}
	parts := filepath.SplitList(pathVal)
	if len(parts) != 3 || parts[0] != "/Users/dev/.g/go/bin" {
		t.Fatalf("expected prepended dir in PATH, got %q", pathVal)
	}

	// Idempotent when already present.
	got2 := ensureEnvPathDir(got, "/Users/dev/.g/go/bin")
	for _, kv := range got2 {
		if strings.HasPrefix(kv, "PATH=") {
			if kv[len("PATH="):] != pathVal {
				t.Fatalf("expected idempotent PATH, got %q vs %q", kv[len("PATH="):], pathVal)
			}
		}
	}
}

func TestDefaultGoplsSettingsIncludesFiltersAndBuildFlags(t *testing.T) {
	c := &Client{buildFlags: []string{"-mod=readonly"}}
	opts := c.defaultGoplsSettings()
	filters, ok := opts["directoryFilters"].([]string)
	if !ok || !slices.Contains(filters, "-**/node_modules") || !slices.Contains(filters, "-**/vendor") {
		t.Fatalf("unexpected directoryFilters: %#v", opts["directoryFilters"])
	}
	flags, ok := opts["buildFlags"].([]string)
	if !ok || !slices.Equal(flags, []string{"-mod=readonly"}) {
		t.Fatalf("unexpected buildFlags: %#v", opts["buildFlags"])
	}
	if opts["diagnosticsDelay"] != "400ms" {
		t.Fatalf("unexpected diagnosticsDelay: %#v", opts["diagnosticsDelay"])
	}
}

func TestApplyGoplsMemoryEnv(t *testing.T) {
	t.Setenv("GOMEMLIMIT", "")
	t.Setenv("GOGC", "")

	env := applyGoplsMemoryEnv([]string{"PATH=/usr/bin"})
	var gotMemLimit, gotGOGC string
	for _, kv := range env {
		if strings.HasPrefix(kv, "GOMEMLIMIT=") {
			gotMemLimit = kv[len("GOMEMLIMIT="):]
		}
		if strings.HasPrefix(kv, "GOGC=") {
			gotGOGC = kv[len("GOGC="):]
		}
	}
	if gotMemLimit != defaultGoplsMemLimit {
		t.Fatalf("GOMEMLIMIT = %q, want %q", gotMemLimit, defaultGoplsMemLimit)
	}
	if gotGOGC != "" {
		t.Fatalf("expected GOGC to remain unset for gopls, got %q", gotGOGC)
	}

	// User-supplied GOMEMLIMIT must be respected.
	t.Setenv("GOMEMLIMIT", "4GiB")
	env2 := applyGoplsMemoryEnv([]string{"PATH=/usr/bin", "GOMEMLIMIT=4GiB"})
	for _, kv := range env2 {
		if strings.HasPrefix(kv, "GOMEMLIMIT=") && kv != "GOMEMLIMIT=4GiB" {
			t.Fatalf("expected user GOMEMLIMIT to be preserved, got %q", kv)
		}
	}
}

func TestClientProgressTracking(t *testing.T) {
	c := &Client{progressItems: make(map[string]progressEntry)}
	var events []string
	c.SetProgressHandler(func(summary string) {
		events = append(events, summary)
	})

	c.handleNotification(rpcMessage{
		Method: "$/progress",
		Params: json.RawMessage(`{"token":"ws-1","value":{"kind":"begin","title":"Setting up workspace"}}`),
	})
	if got := c.ProgressStatus(); got != "Setting up workspace" {
		t.Fatalf("ProgressStatus after begin = %q, want %q", got, "Setting up workspace")
	}

	c.handleNotification(rpcMessage{
		Method: "$/progress",
		Params: json.RawMessage(`{"token":"ws-1","value":{"kind":"report","message":"Loading packages..."}}`),
	})
	if got := c.ProgressStatus(); got != "Setting up workspace: Loading packages..." {
		t.Fatalf("ProgressStatus after report = %q, want %q", got, "Setting up workspace: Loading packages...")
	}

	// Overlapping numeric token takes precedence until ended.
	c.handleNotification(rpcMessage{
		Method: "$/progress",
		Params: json.RawMessage(`{"token":42,"value":{"kind":"begin","title":"Indexing"}}`),
	})
	if got := c.ProgressStatus(); got != "Indexing" {
		t.Fatalf("ProgressStatus with nested token = %q, want %q", got, "Indexing")
	}

	c.handleNotification(rpcMessage{
		Method: "$/progress",
		Params: json.RawMessage(`{"token":42,"value":{"kind":"end"}}`),
	})
	if got := c.ProgressStatus(); got != "Setting up workspace: Loading packages..." {
		t.Fatalf("ProgressStatus after nested end = %q, want %q", got, "Setting up workspace: Loading packages...")
	}

	c.handleNotification(rpcMessage{
		Method: "$/progress",
		Params: json.RawMessage(`{"token":"ws-1","value":{"kind":"end"}}`),
	})
	if got := c.ProgressStatus(); got != "" {
		t.Fatalf("ProgressStatus after all ended = %q, want empty", got)
	}

	wantEvents := []string{
		"Setting up workspace",
		"Setting up workspace: Loading packages...",
		"Indexing",
		"Setting up workspace: Loading packages...",
		"",
	}
	if !slices.Equal(events, wantEvents) {
		t.Fatalf("progress events = %#v, want %#v", events, wantEvents)
	}
}

func TestClientCallSendsCancelRequestOnTimeout(t *testing.T) {
	srvRead, cliWrite := io.Pipe()
	defer srvRead.Close()
	defer cliWrite.Close()

	c := &Client{
		stdin:         cliWrite,
		pending:       make(map[int64]chan pendingResponse),
		progressItems: make(map[string]progressEntry),
		done:          make(chan struct{}),
	}

	received := make(chan rpcMessage, 4)
	go func() {
		r := bufio.NewReader(srvRead)
		for {
			contentLen := -1
			for {
				line, err := r.ReadString('\n')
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
			body := make([]byte, contentLen)
			if _, err := io.ReadFull(r, body); err != nil {
				return
			}
			var msg rpcMessage
			if err := json.Unmarshal(body, &msg); err == nil {
				received <- msg
			}
		}
	}()

	ctx, cancel := context.WithTimeout(context.Background(), 40*time.Millisecond)
	defer cancel()
	err := c.Call(ctx, "textDocument/definition", map[string]any{"x": 1}, nil)
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("Call err = %v, want context.DeadlineExceeded", err)
	}

	var first, second rpcMessage
	select {
	case first = <-received:
	case <-time.After(time.Second):
		t.Fatalf("timed out waiting for initial RPC request")
	}
	if first.Method != "textDocument/definition" || first.ID == nil {
		t.Fatalf("unexpected first message: %+v", first)
	}

	select {
	case second = <-received:
	case <-time.After(time.Second):
		t.Fatalf("timed out waiting for $/cancelRequest notification")
	}
	if second.Method != "$/cancelRequest" {
		t.Fatalf("second message method = %q, want $/cancelRequest", second.Method)
	}
	var cancelParams struct {
		ID int64 `json:"id"`
	}
	if err := json.Unmarshal(second.Params, &cancelParams); err != nil {
		t.Fatalf("unmarshal cancel params: %v", err)
	}
	var wantID int64
	if err := json.Unmarshal(*first.ID, &wantID); err != nil {
		t.Fatalf("unmarshal first id: %v", err)
	}
	if cancelParams.ID != wantID {
		t.Fatalf("cancelRequest id = %d, want %d", cancelParams.ID, wantID)
	}
}
