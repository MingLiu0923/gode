# Changelog

## v0.3.0 (2026-12-06)

- Initial public release of **Gode**, a pure-Go AI-native Go IDE built on MyGo.
- **Winc Floating-Island UI & OKLCH Themes**: Dark/Light/Mocha/Nord presets, tab reorder, provisional preview tabs, side-by-side Split Editor with full LSP/gutter/context-menu parity, and Markdown/Image/SVG preview.
- **GoLand Developer Ergonomics**: `gopls` LSP integration (hover, completion, inlay hints, error lens + `F2`/`⇧F2`, quick definition peek `⌘Y`, find usages, rename, quick fix, workspace symbols `⌘⌥O`), GoLand-style emerald gutter `▶` play buttons for `func main()` / `Test*` / `Benchmark*`, Run/Debug Configurations, Delve DAP debugger (breakpoints, call stack, variable inspector, attach PID), streaming `go test` + coverage overlay, and `pprof` profiling.
- **Full Git & Search Suite**: Global Replace in Files (`⇧⌘R`), Recent Files (`⌘E`), Bookmarks (`F3`/`⌘F3`), branch/worktree picker, inline Git Blame, Bezier split/unified Diff viewer, and 3-way merge conflict resolver.
- **Passenger AI-Native MCP Gateway**: 38-tool stdio MCP server with live GUI auto-attach over IPC, Ask/Auto permission guard, AI Review Queue, and exact LCS lavender line highlights.
- **In-App Update Checker & Self-Updater**: Automatic startup update check against GitHub Releases (`banmashushu/gode`), About & Updates panel in Settings, SHA256-verified self-update, and multi-platform CI/Release pipeline.
