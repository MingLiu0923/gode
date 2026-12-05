# Gode — AI-Native Go IDE (MyGo + gopls + MCP)

**Gode** combines two core ideas:
1. **Winc-style native speed**: Pure Go, zero-CGo, GPU-accelerated native desktop UI powered by [`egoist/mygo`](https://github.com/egoist/mygo) (`ui/editor` + `DiffView`).
2. **Passenger-style AI-native MCP kernel**: A single binary that runs either as a native GUI (`gode <dir>`) or as an MCP Server (`gode --mcp <dir>`). When both run on the same workspace, `--mcp` automatically bridges to the live GUI over a local Unix domain socket so humans and external AI coding agents (Claude Code, Codex, Antigravity, etc.) share the exact same buffers, diagnostics, navigation, and breakpoints.

---

## Architecture

```text
  External AI Agent (Claude Code / Codex / Antigravity)
                        │ MCP (stdio JSON-RPC)
                        ▼
               gode --mcp <workspace>
                ├── GUI running? ──▶ Unix Socket IPC Proxy (/tmp/gode-<hash>.sock)
                └── No GUI?      ──▶ Standalone Headless Engine
                                              │
                                              ▼
┌──────────────────────────────────────────────────────────────────────┐
│                   Core Engine (internal/engine)                      │
│  • Shared live editor.Buffer + Original disk baseline (for DiffView) │
│  • Active context (active file, cursor, open files)                  │
│  • Shared breakpoints (user = red gutter dot, AI = violet gutter dot)│
│  • LSP Hub (internal/lsp) ──▶ gopls (extensible via ServerConfig)    │
│  • [M2] DAP Hub (internal/dap) ──▶ dlv dap                           │
│  • [M2] Test & Profiler Hub ──▶ go test -json / pprof                │
└──────────────────────────────────▲───────────────────────────────────┘
                                   │ Direct in-process calls + Window.Update
                                   ▼
┌──────────────────────────────────────────────────────────────────────┐
│                MyGo Native GUI (internal/ui)                         │
│  • Workspace file sidebar (modified dot + diagnostic error count)    │
│  • ui/editor.View (completions, hover, Cmd+Click def, gutter BPs)    │
│  • ui/editor.DiffView (Split / Unified live review of AI edits)      │
│  • [M2] plugins/terminal (Ghostty core) + Debug/Goroutine panel      │
└──────────────────────────────────────────────────────────────────────┘
```

---

## Directory Structure

```text
gode/
├── ARCHITECTURE.md            # This document
├── go.mod / go.sum
├── cmd/
│   └── gode/
│       └── main.go            # Single binary: GUI mode vs --mcp (bridge or headless)
└── internal/
    ├── lsp/
    │   ├── types.go           # LSP 3.17 protocol types + ServerConfig (GoplsConfig)
    │   └── client.go          # JSON-RPC 2.0 stdio LSP client
    ├── engine/
    │   ├── types.go           # engine.Service interface & shared DTOs
    │   └── engine.go          # Workspace engine, shared editor.Buffer, LSP sync, breakpoints
    ├── ipc/
    │   └── ipc.go             # Local Unix Socket HTTP+JSON bridge (Server + Client proxy)
    ├── mcpserver/
    │   └── server.go          # MCP Server (official Go SDK) exposing 15 IDE tools
    └── ui/
        └── app.go             # MyGo native GUI (sidebar, ui/editor, DiffView, status bar)
```

---

## Implemented MCP Tools (MVP v0.1)

| Category | Tool | Description |
|---|---|---|
| Workspace & Buffer | `workspace_files` | List workspace files with dirty & diagnostic counts |
| Workspace & Buffer | `editor_context` | Active file, cursor `Ln/Col`, open files, `gopls` status, breakpoints |
| Workspace & Buffer | `editor_open` | Open file in IDE (and jump GUI viewport to `line:col`) |
| Workspace & Buffer | `editor_read` | Read live buffer content (including unsaved GUI edits) |
| Workspace & Buffer | `editor_edit` | Apply edit directly to live buffer (visible in GUI + DiffView) |
| Workspace & Buffer | `editor_save` | Flush live buffer to disk and notify `gopls` |
| Go LSP (`gopls`) | `lsp_diagnostics` | Compiler errors and analyzer warnings for file or workspace |
| Go LSP (`gopls`) | `lsp_hover` | Type signature and doc comment at `file:line:col` |
| Go LSP (`gopls`) | `lsp_definition` | Jump to symbol definition |
| Go LSP (`gopls`) | `lsp_references` | Find all references |
| Go LSP (`gopls`) | `lsp_implementations` | Find Go interface implementations |
| Go LSP (`gopls`) | `lsp_symbols` | Structured document symbol outline |
| Go LSP (`gopls`) | `lsp_format` | Format Go buffer via `gopls` |
| Shared Debug State | `debug_toggle_breakpoint` | Toggle AI-marked breakpoint (violet dot in GUI gutter) |
| Shared Debug State | `debug_list_breakpoints` | List all user + AI breakpoints |

---

## Build & Run

```bash
go build -o bin/gode ./cmd/gode

# 1. Launch native MyGo IDE window (also opens Unix Socket IPC for MCP)
./bin/gode /path/to/your/go-project

# 2. Connect Claude Code / Codex / Antigravity as an MCP server
# (Auto-attaches to the running GUI if open, or runs headless if not)
./bin/gode --mcp /path/to/your/go-project
```

Example MCP client config:
```json
{
  "mcpServers": {
    "gode": {
      "command": "/Users/zhangchuan/GolandProjects/gode/bin/gode",
      "args": ["--mcp", "/path/to/your/go-project"]
    }
  }
}
```

---

## Roadmap

- **Milestone 2 (Native Go Debugging & Terminal)**:
  - `internal/dap`: `google/go-dap` client driving `dlv dap` (launch/attach, step in/over/out, goroutines, stack frames, locals, eval)
  - GUI debug panel + `LineBackgrounds` execution-line highlight + `mygo/plugins/terminal`
  - Session-level permission approval dialog for write/exec MCP tools
- **Milestone 3 (Go Profiling & Multi-Language)**:
  - `internal/testrunner` (`go test -json`) & `internal/profiler` (`pprof` CPU/heap/goroutine top-N + flamegraph view)
  - Language profiles for Rust (`rust-analyzer`), Python (`pyright`), TypeScript (`typescript-language-server`)
