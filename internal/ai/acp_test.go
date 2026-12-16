package ai

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"gode/internal/config"
)

func TestDiscoverACPCLIs(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX script stub discovery test")
	}

	binDir := t.TempDir()
	writeStub := func(name, body string, mode os.FileMode) string {
		p := filepath.Join(binDir, name)
		if err := os.WriteFile(p, []byte("#!/bin/sh\n"+body+"\n"), mode); err != nil {
			t.Fatalf("write stub %s: %v", name, err)
		}
		return p
	}

	writeStub("agy", "echo 'Usage: agy acp'", 0o755)
	writeStub("cursor-agent", "echo 'cursor-agent acp'", 0o755)
	writeStub("codex-acp", "echo 'codex-acp'", 0o755)
	writeStub("mytool-acp", "echo 'mytool-acp'", 0o755)
	writeStub("other-acp-server", "echo 'other-acp-server'", 0o755)
	// Redundant Claude ACP wrappers must be ignored because Gode has native ClaudeCLIBackend.
	writeStub("claude-code-acp", "echo 'claude-code-acp'", 0o755)
	writeStub("claude-agent-acp", "echo 'claude-agent-acp'", 0o755)
	// Non-executable file must be ignored.
	writeStub("nonexec-acp", "echo 'nope'", 0o644)
	// Simulate Go SQL migration tool pressly/goose (no "acp" in --help) -> must NOT match Block's Goose AI!
	writeStub("goose", "echo 'Usage: goose [OPTIONS] DRIVER DBSTRING COMMAND (sql migrations)'", 0o755)
	// Simulate Gemini CLI WITH --experimental-acp in --help -> SHOULD match!
	writeStub("gemini", "echo 'Usage: gemini --experimental-acp'", 0o755)

	found := DiscoverACPCLIs(context.Background(), DiscoverACPOptions{
		SearchDirs:       []string{binDir},
		SkipDefaultPaths: true,
		SkipProbe:        false,
		DisabledCLIs: map[string]bool{
			"acp:cursor": true,
		},
		CustomACPs: []config.CustomACPConfig{
			{
				ID:      "acp:custom:mycustom",
				Name:    "My Custom ACP",
				Command: filepath.Join(binDir, "mytool-acp"),
				Args:    []string{"--stdio"},
			},
		},
	})

	byID := make(map[string]DiscoveredACP, len(found))
	for _, item := range found {
		byID[item.ID] = item
	}

	// Curated catalog checks
	if agy, ok := byID["acp:antigravity"]; !ok || !agy.Enabled || len(agy.Args) != 2 || agy.Args[0] != "acp" {
		t.Fatalf("expected acp:antigravity enabled with [acp --stdio], got %+v (ok=%v)", agy, ok)
	}
	if cur, ok := byID["acp:cursor"]; !ok || cur.Enabled {
		t.Fatalf("expected acp:cursor discovered but disabled, got %+v (ok=%v)", cur, ok)
	}
	if _, ok := byID["acp:codex-acp"]; !ok {
		t.Fatalf("expected acp:codex-acp discovered, got %+v", found)
	}
	if _, ok := byID["acp:gemini"]; !ok {
		t.Fatalf("expected acp:gemini discovered via --help probe, got %+v", found)
	}

	// False positive & redundant exclusion checks
	if _, ok := byID["acp:goose"]; ok {
		t.Fatalf("expected SQL migration goose binary to be rejected by --help probe, got %+v", byID["acp:goose"])
	}
	for _, forbidden := range []string{"acp:claude-code-acp", "acp:claude-agent-acp", "acp:nonexec-acp"} {
		if _, ok := byID[forbidden]; ok {
			t.Fatalf("expected %s to be excluded, got %+v", forbidden, byID[forbidden])
		}
	}

	// Wildcard & custom checks
	if _, ok := byID["acp:mytool-acp"]; !ok {
		t.Fatalf("expected wildcard acp:mytool-acp, got %+v", found)
	}
	if _, ok := byID["acp:other-acp-server"]; !ok {
		t.Fatalf("expected wildcard acp:other-acp-server, got %+v", found)
	}
	if cust, ok := byID["acp:custom:mycustom"]; !ok || cust.Source != "custom" || !cust.Enabled {
		t.Fatalf("expected custom ACP entry, got %+v (ok=%v)", cust, ok)
	}
}

// TestHelperACPServer acts as a real ACP JSON-RPC 2.0 stdio subprocess when
// invoked with GO_WANT_ACP_HELPER=1 by TestACPBackendEndToEndStdioAndPermissionBroker.
func TestHelperACPServer(t *testing.T) {
	if os.Getenv("GO_WANT_ACP_HELPER") != "1" {
		return
	}
	reader := bufio.NewReader(os.Stdin)
	writeMsg := func(v any) {
		raw, _ := json.Marshal(v)
		fmt.Fprintln(os.Stdout, string(raw))
	}

	var mcpCount int
	var permCounter int64 = 100
	pendingPerm := make(map[int64]chan string)

	readLine := func() ([]byte, error) {
		return reader.ReadBytes('\n')
	}

	for {
		line, err := readLine()
		if err != nil {
			os.Exit(0)
		}
		var msg struct {
			ID     json.RawMessage `json:"id"`
			Method string          `json:"method"`
			Params json.RawMessage `json:"params"`
			Result json.RawMessage `json:"result"`
		}
		if json.Unmarshal(line, &msg) != nil {
			continue
		}

		// Handle response to our reverse permission request.
		if msg.Method == "" && len(msg.ID) > 0 {
			var id int64
			if json.Unmarshal(msg.ID, &id) == nil {
				if ch, ok := pendingPerm[id]; ok {
					var res struct {
						Outcome struct {
							Outcome  string `json:"outcome"`
							OptionID string `json:"optionId"`
						} `json:"outcome"`
					}
					_ = json.Unmarshal(msg.Result, &res)
					ch <- res.Outcome.Outcome + ":" + res.Outcome.OptionID
					delete(pendingPerm, id)
				}
			}
			continue
		}

		switch msg.Method {
		case "initialize":
			writeMsg(map[string]any{
				"jsonrpc": "2.0",
				"id":      msg.ID,
				"result": map[string]any{
					"protocolVersion": 1,
					"agentCapabilities": map[string]any{
						"loadSession": true,
					},
				},
			})

		case "session/new":
			var p struct {
				Cwd        string `json:"cwd"`
				MCPServers []struct {
					Name string `json:"name"`
				} `json:"mcpServers"`
			}
			_ = json.Unmarshal(msg.Params, &p)
			mcpCount = len(p.MCPServers)
			if mcpCount > 0 && os.Getenv("GODE_TEST_ACP_REJECT_MCP") == "1" {
				writeMsg(map[string]any{"jsonrpc": "2.0", "id": msg.ID, "error": map[string]any{"code": -32602, "message": "MCP unsupported"}})
				continue
			}
			writeMsg(map[string]any{
				"jsonrpc": "2.0",
				"id":      msg.ID,
				"result": map[string]any{
					"sessionId": "acp-sess-42",
					"modes": map[string]any{
						"currentModeId": "agent",
						"availableModes": []map[string]any{
							{"id": "read-only", "name": "Read-only"},
							{"id": "workspace-write", "name": "Workspace write"},
							{"id": "agent", "name": "Auto"},
							{"id": "agent-full-access", "name": "Full access"},
						},
					},
					"models": map[string]any{
						"currentModelId": "gemini-3-pro[high]",
						"availableModels": []map[string]any{
							{"modelId": "gemini-3-pro[low]", "name": "Gemini 3 Pro (low)"},
							{"modelId": "gemini-3-pro[high]", "name": "Gemini 3 Pro (high)"},
							{"modelId": "claude-sonnet-4-6[high]", "name": "Claude Sonnet 4.6 (high)"},
						},
					},
					"configOptions": []map[string]any{
						{
							"id":           "model",
							"category":     "model",
							"currentValue": "gemini-3-pro",
							"options": []map[string]any{
								{"value": "gemini-3-pro", "name": "Gemini 3 Pro"},
								{"value": "claude-sonnet-4-6", "name": "Claude Sonnet 4.6"},
							},
						},
						{
							"id":           "thought_level",
							"category":     "thought_level",
							"currentValue": "high",
							"options": []map[string]any{
								{"value": "low", "name": "Low"},
								{"value": "medium", "name": "Medium"},
								{"value": "high", "name": "High"},
							},
						},
						{
							"id":           "fast-mode",
							"category":     "speed",
							"currentValue": "off",
							"options": []map[string]any{
								{"value": "off", "name": "Off"},
								{"value": "on", "name": "On"},
							},
						},
					},
				},
			})
			writeMsg(map[string]any{
				"jsonrpc": "2.0",
				"method":  "session/update",
				"params": map[string]any{
					"sessionId": "acp-sess-42",
					"update": map[string]any{
						"sessionUpdate": "available_commands_update",
						"availableCommands": []map[string]any{
							{"name": "acp-review", "description": "ACP review"},
						},
					},
				},
			})

		case "session/set_mode", "session/set_config_option", "session/set_model":
			writeMsg(map[string]any{
				"jsonrpc": "2.0",
				"id":      msg.ID,
				"result":  map[string]any{},
			})

		case "session/prompt":
			// Emit thought + read tool + interactive execute permission request.
			writeMsg(map[string]any{
				"jsonrpc": "2.0",
				"method":  "session/update",
				"params": map[string]any{
					"sessionId": "acp-sess-42",
					"update": map[string]any{
						"sessionUpdate": "agent_thought_chunk",
						"content":       map[string]any{"type": "text", "text": "Analyzing workspace"},
					},
				},
			})
			writeMsg(map[string]any{
				"jsonrpc": "2.0",
				"method":  "session/update",
				"params": map[string]any{
					"sessionId": "acp-sess-42",
					"update": map[string]any{
						"sessionUpdate": "tool_call",
						"toolCallId":    "tc-exec-1",
						"name":          "run_command",
						"title":         "go test ./...",
						"kind":          "execute",
						"rawInput":      map[string]any{"command": "go test ./..."},
					},
				},
			})

			permCounter++
			pid := permCounter
			ch := make(chan string, 1)
			pendingPerm[pid] = ch
			writeMsg(map[string]any{
				"jsonrpc": "2.0",
				"id":      pid,
				"method":  "session/request_permission",
				"params": map[string]any{
					"sessionId": "acp-sess-42",
					"toolCall": map[string]any{
						"toolCallId": "tc-exec-1",
						"name":       "run_command",
						"title":      "go test ./...",
						"kind":       "execute",
						"rawInput":   map[string]any{"command": "go test ./..."},
					},
					"options": []map[string]any{
						{"optionId": "opt-once", "name": "Allow once", "kind": "allow_once"},
						{"optionId": "opt-always", "name": "Allow always", "kind": "allow_always"},
						{"optionId": "opt-deny", "name": "Reject", "kind": "reject_once"},
					},
				},
			})

			// Read lines until our permission response arrives.
			for len(ch) == 0 {
				nextLine, err := readLine()
				if err != nil {
					os.Exit(0)
				}
				var rmsg struct {
					ID     json.RawMessage `json:"id"`
					Method string          `json:"method"`
					Result json.RawMessage `json:"result"`
				}
				if json.Unmarshal(nextLine, &rmsg) == nil && rmsg.Method == "" && len(rmsg.ID) > 0 {
					var rid int64
					if json.Unmarshal(rmsg.ID, &rid) == nil && rid == pid {
						var res struct {
							Outcome struct {
								Outcome  string `json:"outcome"`
								OptionID string `json:"optionId"`
							} `json:"outcome"`
						}
						_ = json.Unmarshal(rmsg.Result, &res)
						ch <- res.Outcome.Outcome + ":" + res.Outcome.OptionID
					}
				}
			}
			permDecision := <-ch

			writeMsg(map[string]any{
				"jsonrpc": "2.0",
				"method":  "session/update",
				"params": map[string]any{
					"sessionId": "acp-sess-42",
					"update": map[string]any{
						"sessionUpdate": "tool_call_update",
						"toolCallId":    "tc-exec-1",
						"status":        "completed",
						"rawOutput":     "PASS",
					},
				},
			})
			writeMsg(map[string]any{
				"jsonrpc": "2.0",
				"method":  "session/update",
				"params": map[string]any{
					"sessionId": "acp-sess-42",
					"update": map[string]any{
						"sessionUpdate": "agent_message_chunk",
						"content": map[string]any{
							"type": "text",
							"text": fmt.Sprintf("mcp=%d perm=%s", mcpCount, permDecision),
						},
					},
				},
			})
			writeMsg(map[string]any{
				"jsonrpc": "2.0",
				"id":      msg.ID,
				"result": map[string]any{
					"stopReason": "end_turn",
					"usage": map[string]any{
						"inputTokens":  42,
						"outputTokens": 18,
					},
				},
			})
		}
	}
}

func TestACPCommandsDuringTurnSetup(t *testing.T) {
	proc := &acpSessionProc{}
	notify := func(name string) {
		msg := fmt.Sprintf(`{"update":{"sessionUpdate":"available_commands_update","availableCommands":[{"name":%q}]}}`, name)
		proc.handleNotify("session/update", json.RawMessage(msg))
	}
	// RunTurn drains the initial list before applying session configuration.
	notify("initial")
	if got := proc.takePendingCommands(); !slices.Equal(got, []string{"initial"}) {
		t.Fatalf("initial commands = %v", got)
	}
	notify("/acp-review")
	var got []string
	turn := &acpTurnState{emit: func(ev Event) {
		if ev.Kind != EventSessionInit {
			t.Fatalf("unexpected event kind %v", ev.Kind)
		}
		got = append(got, ev.SlashCommands...)
		if len(got) == 1 && got[0] == "acp-review" {
			notify("during-delivery")
		}
	}}
	proc.setActiveTurn(turn)
	notify("live")
	proc.clearActiveTurn(turn)
	if !slices.Equal(got, []string{"acp-review", "during-delivery", "live"}) {
		t.Fatalf("current turn got commands %v", got)
	}
	if pending := proc.takePendingCommands(); len(pending) != 0 {
		t.Fatalf("commands leaked into the next turn: %v", pending)
	}
}

func TestACPBackendEndToEndStdioAndPermissionBroker(t *testing.T) {
	ws := t.TempDir()
	broker := NewApprovalBroker(nil)
	backend := &ACPBackend{
		Info: DiscoveredACP{
			ID:      "acp:antigravity",
			Name:    "Antigravity",
			Binary:  "agy",
			Path:    os.Args[0],
			Args:    []string{"-test.run=^TestHelperACPServer$"},
			Env:     map[string]string{"GO_WANT_ACP_HELPER": "1"},
			Source:  "catalog",
			Enabled: true,
		},
		GodeBinaryPath: "/usr/local/bin/gode",
		Broker:         broker,
	}
	defer backend.Close()

	// 0. ProbeCapabilities BEFORE the first turn -> verifies models, efforts, Fast Mode, and warm session reuse!
	probeCtx, probeCancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer probeCancel()
	if err := backend.ProbeCapabilities(probeCtx, ws); err != nil {
		t.Fatalf("ProbeCapabilities failed: %v", err)
	}
	if st := backend.ProbeStatus(); !st.Probed || !st.Connected || st.ModelCount != 2 || st.CurrentModel != "gemini-3-pro" {
		t.Fatalf("unexpected ProbeStatus: %+v", st)
	}
	// Deduplication check: configOptions had 2 clean models (must NOT include the 3 legacy Cartesian models.availableModels!).
	if avail := backend.AvailableModels(); len(avail) != 2 || avail[0].ID != "gemini-3-pro" || avail[0].FastTier != "fast" {
		t.Fatalf("expected 2 clean deduplicated models with fast-mode support, got %+v", avail)
	}
	if !backend.Capabilities().SupportsServiceTier {
		t.Fatal("expected Capabilities().SupportsServiceTier == true when ACP advertises fast-mode")
	}

	// Run turn 1 in ApprovalReview mode: claims the warm proc and MUST block on ApprovalBroker until user clicks Allow!
	var events []Event
	errCh := make(chan error, 1)
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		errCh <- backend.RunTurn(ctx, TurnRequest{
			SessionID:   "gode-sess-1",
			TurnID:      "t-1",
			Prompt:      "Run tests",
			Mode:        ModeAgent,
			Approval:    ApprovalReview,
			Model:       "gemini-3-pro",
			Effort:      "high",
			PrimaryRoot: ws,
		}, func(ev Event) {
			events = append(events, ev)
		})
	}()

	// Wait for Sticky Approval Card to appear on ApprovalBroker.
	deadline := time.Now().Add(6 * time.Second)
	var pending *PendingApproval
	for time.Now().Before(deadline) {
		pending = broker.Pending("gode-sess-1")
		if pending != nil {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}
	if pending == nil {
		select {
		case err := <-errCh:
			t.Fatalf("RunTurn exited before requesting permission: %v", err)
		default:
			t.Fatal("timed out waiting for ACP session/request_permission on ApprovalBroker")
		}
	}
	if pending.Category != "exec" {
		t.Fatalf("expected pending approval category exec, got %+v", pending)
	}
	if !broker.RememberCommand("gode-sess-1", pending.ID, false) {
		t.Fatal("expected a local session grant for go test")
	}

	if err := <-errCh; err != nil {
		t.Fatalf("RunTurn 1 failed: %v", err)
	}

	var gotInit, gotThink, gotToolStart, gotToolDone, gotUsage, gotDone bool
	var gotText strings.Builder
	var gotCommands []string
	for _, ev := range events {
		switch ev.Kind {
		case EventSessionInit:
			if ev.CLISessionID == "acp-sess-42" {
				gotInit = true
			}
			gotCommands = append(gotCommands, ev.SlashCommands...)
		case EventThinkingDelta:
			if strings.Contains(ev.Text, "Analyzing") {
				gotThink = true
			}
		case EventToolStart:
			if ev.ToolCallID == "tc-exec-1" {
				gotToolStart = true
			}
		case EventToolDone:
			if ev.ToolCallID == "tc-exec-1" && !ev.IsError && ev.Output == "PASS" {
				gotToolDone = true
			}
		case EventTextDelta:
			gotText.WriteString(ev.Text)
		case EventUsage:
			if ev.InputTokens == 42 && ev.OutputTokens == 18 {
				gotUsage = true
			}
		case EventDone:
			gotDone = true
		}
	}

	if !gotInit || !gotThink || !gotToolStart || !gotToolDone || !gotUsage || !gotDone {
		t.Fatalf("missing ACP events: init=%v think=%v toolStart=%v toolDone=%v usage=%v done=%v events=%+v",
			gotInit, gotThink, gotToolStart, gotToolDone, gotUsage, gotDone, events)
	}
	if !strings.Contains(gotText.String(), "mcp=1") || !strings.Contains(gotText.String(), "perm=selected:opt-once") {
		t.Fatalf("unexpected assistant response: %q", gotText.String())
	}
	if len(gotCommands) == 0 || gotCommands[0] != "acp-review" {
		t.Fatalf("expected ACP available_commands_update [acp-review], got %v", gotCommands)
	}

	// Verify models learned dynamically from session/new!
	avail := backend.AvailableModels()
	if len(avail) != 2 || avail[0].ID != "gemini-3-pro" || len(avail[0].Efforts) != 3 {
		t.Fatalf("expected dynamically discovered ACP models & efforts, got %+v", avail)
	}
	rec := RecommendedModelsForBackend(backend, nil, nil)
	if len(rec) != 3 || rec[0].ID != "" || rec[1].ID != "gemini-3-pro" {
		t.Fatalf("RecommendedModelsForBackend = %+v", rec)
	}

	// Run turn 2 on the SAME session under ApprovalAuto: reuses live process and does NOT block!
	var text2 strings.Builder
	ctx2, cancel2 := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel2()
	if err := backend.RunTurn(ctx2, TurnRequest{
		SessionID:    "gode-sess-1",
		CLISessionID: "acp-sess-42",
		TurnID:       "t-2",
		Prompt:       "Second turn",
		Mode:         ModeAgent,
		Approval:     ApprovalAuto,
		PrimaryRoot:  ws,
	}, func(ev Event) {
		if ev.Kind == EventTextDelta {
			text2.WriteString(ev.Text)
		}
	}); err != nil {
		t.Fatalf("RunTurn 2 failed: %v", err)
	}
	if !strings.Contains(text2.String(), "perm=selected:opt-always") {
		t.Fatalf("expected ApprovalAuto to select opt-always immediately, got %q", text2.String())
	}
}
