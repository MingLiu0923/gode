# Gode — AI-Native Go IDE (MyGo + gopls + Delve + MCP)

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
                ├── GUI running? ──▶ Unix Socket IPC Proxy (gode-<hash>.sock in the temp dir)
                └── No GUI?      ──▶ Standalone Headless Engine (late-attaches if a GUI opens later)
                                              │
                                              ▼
┌──────────────────────────────────────────────────────────────────────┐
│                   Core Engine (internal/engine)                      │
│  • Shared live editor.Buffer + on-disk baseline (for DiffView)       │
│  • Active context (active file, cursor, open files)                  │
│  • Shared breakpoints (user = red gutter dot, AI = violet gutter dot)│
│  • LSP hub (internal/lsp): gopls + TS/JS, Python, Rust, Java, custom │
│    servers, lazy start and idle reap                                 │
│  • DAP hub (internal/dap): dlv dap launch/attach, steps, eval        │
│  • Go tools (internal/gotools): go test -json, pprof, build, vet     │
│  • Git (internal/git), file watcher, workspace search, refactors     │
│  • Passenger permission broker + MCP activity log                    │
└──────────────────────────────────▲───────────────────────────────────┘
                                   │ Direct in-process calls + Window.Update
                                   ▼
┌──────────────────────────────────────────────────────────────────────┐
│                MyGo Native GUI (internal/ui)                         │
│  • File tree, tabs, split editor, minimap, diff / 3-way merge        │
│  • Terminal (Ghostty), Debug / Tests / Profiler / Problems / MCP     │
│  • Markdown, CSV, image, Office (xlsx/docx), PDF and JSONL previews  │
│  • Settings, themes, keymaps (IDEA / Winc / VS Code presets)         │
└──────────────────────────────────────────────────────────────────────┘
```

---

## Directory Structure

```text
gode/
├── main.go                    # Entry point: embeds mygo.json + CHANGELOG.md, calls cli.Run()
├── cmd/gode/main.go           # Thin alias of the root entry point
├── mygo.json                  # App manifest (version, identifier, file associations)
├── scripts/                   # release.sh, macOS packaging, icon generation
└── internal/
    ├── buildinfo/             # Version + VCS metadata, update checker, self-updater
    ├── cli/                   # Flag parsing, GUI vs --mcp modes, gode:// URLs, --install-cli
    ├── config/                # Settings, run configurations, per-workspace session state
    ├── dap/                   # Delve DAP client (launch/attach, steps, stack, variables, eval)
    ├── docfmt/                # XLSX / DOCX / JSONL parsers, PDF rendering (CoreGraphics on macOS)
    ├── engine/                # Workspace engine: buffers, LSP/DAP hubs, search, fs ops, watcher
    ├── git/                   # Status, diff, blame, log graph, branches, merge, undoable diff ops
    ├── gotools/               # go test -json runner, pprof profiling, build/vet checks
    ├── ipc/                   # Unix-socket bridge between --mcp and a live GUI (auto-attach)
    ├── keymap/                # Shortcut presets, platform translation, IDEA XML import
    ├── lsp/                   # JSON-RPC LSP client, server presets, protocol types
    ├── mcpserver/             # MCP server exposing 39 IDE tools behind the permission guard
    ├── theme/                 # Palettes, custom/VS Code themes, icons, metrics
    └── ui/                    # MyGo GUI (all panels, dialogs and previews)
```

---

## MCP Tools (39)

Tools marked **write**, **debug** or **exec** go through the Passenger permission broker: the GUI shows an approval dialog (120 s timeout, per-tool session approval), while a standalone headless engine auto-allows them. The rest are read-only.

| Category | Tools |
|---|---|
| Workspace & buffers | `workspace_files`, `workspace_search`, `editor_context`, `editor_open`, `editor_read`, `editor_edit` (write), `editor_save` (write) |
| Workspace files | `workspace_create_file` (write), `workspace_rename_path` (write), `workspace_delete_path` (write) |
| Language server | `lsp_diagnostics`, `lsp_hover`, `lsp_definition`, `lsp_type_definition`, `lsp_references`, `lsp_implementations`, `lsp_symbols`, `lsp_workspace_symbols`, `lsp_code_actions`, `lsp_apply_code_action` (write), `lsp_rename` (write), `lsp_format` (write) |
| Debugger (Delve) | `debug_toggle_breakpoint` (debug), `debug_list_breakpoints`, `debug_launch` (debug), `debug_state`, `debug_control` (debug), `debug_eval` (debug), `debug_select_frame` |
| Go toolchain | `go_test_run` (exec), `go_profile` (exec), `go_build` (exec), `go_vet` (exec) |
| Git | `git_status`, `git_diff`, `git_log`, `git_blame`, `git_stage` (write), `git_commit` (write) |

Step-style debug actions (`step_over`, `step_in`, `step_out`, `pause`) wait for Delve to stop again and return the new paused location, so an agent can issue the next command right away.

---

## Build & Run

```bash
go build -o bin/gode .

# 1. Launch the native IDE window (also opens the Unix-socket IPC for MCP)
./bin/gode /path/to/your/go-project

# 2. Connect Claude Code / Codex / Antigravity as an MCP server
# (auto-attaches to the running GUI if open, otherwise runs headless)
./bin/gode --mcp /path/to/your/go-project
```

Example MCP client config:
```json
{
  "mcpServers": {
    "gode": {
      "command": "/path/to/gode/bin/gode",
      "args": ["--mcp", "/path/to/your/go-project"]
    }
  }
}
```

See `AGENTS.md` for the verification checklist and the tag-driven release pipeline.
