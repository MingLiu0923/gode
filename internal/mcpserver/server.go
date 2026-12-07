package mcpserver

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"gode/internal/buildinfo"
	"gode/internal/dap"
	"gode/internal/engine"
	"gode/internal/gotools"
)

// New builds an MCP Server wired to an engine.Service (either local headless
// engine or an IPC proxy connected to a running MyGo GUI window).
func New(svc engine.Service) *mcp.Server {
	srv := mcp.NewServer(&mcp.Implementation{
		Name:    "gode",
		Version: buildinfo.Current().Version,
	}, nil)

	registerWorkspaceTools(srv, svc)
	registerLSPTools(srv, svc)
	registerDebugTools(srv, svc)
	registerGoTools(srv, svc)
	registerGitTools(srv, svc)
	return srv
}

// addGuardedTool registers an MCP tool wrapped with Passenger permission brokering
// (when risk != "") and live MCP Activity Log recording.
func addGuardedTool[In any](
	srv *mcp.Server,
	svc engine.Service,
	tool *mcp.Tool,
	risk string, // "", "write", "debug", "exec"
	fn func(ctx context.Context, args In) (*mcp.CallToolResult, error),
) {
	mcp.AddTool(srv, tool, func(ctx context.Context, _ *mcp.CallToolRequest, args In) (*mcp.CallToolResult, any, error) {
		start := time.Now()
		argsBytes, _ := json.Marshal(args)
		argsStr := string(argsBytes)
		if argsStr == "null" || argsStr == "{}" {
			argsStr = ""
		}

		if risk != "" {
			if err := svc.RequestMCPPermission(ctx, tool.Name, risk, argsStr); err != nil {
				status := "error"
				if strings.Contains(err.Error(), "denied") {
					status = "denied"
				}
				_ = svc.RecordMCPCall(context.Background(), engine.MCPCallRecord{
					Tool:       tool.Name,
					Args:       argsStr,
					DurationMs: time.Since(start).Milliseconds(),
					Status:     status,
					Error:      err.Error(),
				})
				return errResult(err), nil, nil
			}
		}

		res, err := fn(ctx, args)
		rec := engine.MCPCallRecord{
			Tool:       tool.Name,
			Args:       argsStr,
			DurationMs: time.Since(start).Milliseconds(),
			Status:     "ok",
		}
		if err != nil {
			rec.Status = "error"
			rec.Error = err.Error()
			_ = svc.RecordMCPCall(context.Background(), rec)
			return errResult(err), nil, nil
		}
		if res != nil && res.IsError {
			rec.Status = "error"
		}
		_ = svc.RecordMCPCall(context.Background(), rec)
		return res, nil, nil
	})
}

func registerWorkspaceTools(srv *mcp.Server, svc engine.Service) {
	type listFilesArgs struct {
		Pattern string `json:"pattern,omitempty" jsonschema:"optional case-insensitive substring filter on relative path"`
	}
	addGuardedTool(srv, svc, &mcp.Tool{
		Name:        "workspace_files",
		Description: "List files in the IDE workspace with modified status and LSP diagnostic counts.",
	}, "", func(ctx context.Context, args listFilesArgs) (*mcp.CallToolResult, error) {
		files, err := svc.ListFiles(ctx, args.Pattern)
		if err != nil {
			return nil, err
		}
		return jsonResult(files), nil
	})

	type searchArgs struct {
		Query            string `json:"query" jsonschema:"text or regular expression to search for across workspace files"`
		FileMask         string `json:"file_mask,omitempty" jsonschema:"optional glob mask such as '*.go'"`
		PathGlob         string `json:"path_glob,omitempty" jsonschema:"optional comma-separated path globs such as '*.go,internal/**/*.go'"`
		CaseSensitive    bool   `json:"case_sensitive,omitempty" jsonschema:"match exact letter casing"`
		Regex            bool   `json:"regex,omitempty" jsonschema:"interpret query as a Go regular expression"`
		WholeWord        bool   `json:"whole_word,omitempty" jsonschema:"match whole identifier/word boundaries only"`
		RespectGitIgnore *bool  `json:"respect_gitignore,omitempty" jsonschema:"respect .gitignore rules (default true)"`
		MaxResults       int    `json:"max_results,omitempty" jsonschema:"maximum matches to return (default 2000)"`
	}
	addGuardedTool(srv, svc, &mcp.Tool{
		Name:        "workspace_search",
		Description: "Full-text or regex search across the workspace (including live unsaved GUI editor buffers, respecting .gitignore) with surrounding preview lines.",
	}, "", func(ctx context.Context, args searchArgs) (*mcp.CallToolResult, error) {
		matches, err := svc.WorkspaceSearch(ctx, engine.SearchRequest{
			Query:            args.Query,
			FileMask:         args.FileMask,
			PathGlob:         args.PathGlob,
			CaseSensitive:    args.CaseSensitive,
			Regex:            args.Regex,
			WholeWord:        args.WholeWord,
			RespectGitIgnore: args.RespectGitIgnore,
			MaxResults:       args.MaxResults,
		})
		if err != nil {
			return nil, err
		}
		return jsonResult(matches), nil
	})

	type emptyArgs struct{}
	addGuardedTool(srv, svc, &mcp.Tool{
		Name:        "editor_context",
		Description: "Get the current IDE state: active file, cursor position, open buffers, gopls status, and breakpoints.",
	}, "", func(ctx context.Context, _ emptyArgs) (*mcp.CallToolResult, error) {
		ac, err := svc.ActiveContext(ctx)
		if err != nil {
			return nil, err
		}
		return jsonResult(ac), nil
	})

	type openArgs struct {
		Path string `json:"path" jsonschema:"workspace-relative or absolute file path"`
		Line int    `json:"line,omitempty" jsonschema:"1-based line number to navigate to"`
		Col  int    `json:"col,omitempty" jsonschema:"1-based column number to navigate to"`
	}
	addGuardedTool(srv, svc, &mcp.Tool{
		Name:        "editor_open",
		Description: "Open a file in the IDE (and jump the GUI editor viewport to line/col if GUI is running).",
	}, "", func(ctx context.Context, args openArgs) (*mcp.CallToolResult, error) {
		res, err := svc.OpenFile(ctx, args.Path, args.Line, args.Col)
		if err != nil {
			return nil, err
		}
		return textResult(fmt.Sprintf("Opened %s (%d lines, modified=%v)", res.RelPath, res.LineCount, res.Modified)), nil
	})

	type readArgs struct {
		Path      string `json:"path" jsonschema:"workspace-relative or absolute file path"`
		StartLine int    `json:"start_line,omitempty" jsonschema:"optional 1-based start line"`
		EndLine   int    `json:"end_line,omitempty" jsonschema:"optional 1-based inclusive end line"`
	}
	addGuardedTool(srv, svc, &mcp.Tool{
		Name:        "editor_read",
		Description: "Read live editor buffer contents (including unsaved edits in the GUI) with line numbers.",
	}, "", func(ctx context.Context, args readArgs) (*mcp.CallToolResult, error) {
		res, err := svc.ReadFile(ctx, args.Path, args.StartLine, args.EndLine)
		if err != nil {
			return nil, err
		}
		start := args.StartLine
		if start < 1 {
			start = 1
		}
		lines := strings.Split(res.Content, "\n")
		var sb strings.Builder
		fmt.Fprintf(&sb, "// %s (lines=%d, modified=%v, version=%d)\n", res.RelPath, res.LineCount, res.Modified, res.Version)
		for i, line := range lines {
			fmt.Fprintf(&sb, "%4d | %s\n", start+i, line)
		}
		return textResult(sb.String()), nil
	})

	type editArgs struct {
		Path     string `json:"path" jsonschema:"workspace-relative or absolute file path"`
		OldText  string `json:"old_text,omitempty" jsonschema:"exact substring to replace (required unless full_file=true)"`
		NewText  string `json:"new_text" jsonschema:"replacement text"`
		FullFile bool   `json:"full_file,omitempty" jsonschema:"replace the entire buffer with new_text"`
		Save     bool   `json:"save,omitempty" jsonschema:"also write the modified buffer to disk immediately"`
	}
	addGuardedTool(srv, svc, &mcp.Tool{
		Name:        "editor_edit",
		Description: "Edit a file's live editor buffer (visible immediately in GUI and Diff view) and sync changes to gopls.",
	}, "write", func(ctx context.Context, args editArgs) (*mcp.CallToolResult, error) {
		res, err := svc.EditFile(ctx, engine.EditRequest{
			Path:     args.Path,
			OldText:  args.OldText,
			NewText:  args.NewText,
			FullFile: args.FullFile,
			Save:     args.Save,
		})
		if err != nil {
			return nil, err
		}
		return jsonResult(res), nil
	})

	type saveArgs struct {
		Path string `json:"path" jsonschema:"workspace-relative or absolute file path"`
	}
	addGuardedTool(srv, svc, &mcp.Tool{
		Name:        "editor_save",
		Description: "Save a modified editor buffer to disk and notify gopls.",
	}, "write", func(ctx context.Context, args saveArgs) (*mcp.CallToolResult, error) {
		if err := svc.SaveFile(ctx, args.Path); err != nil {
			return nil, err
		}
		return textResult("Saved " + args.Path), nil
	})
}

func registerLSPTools(srv *mcp.Server, svc engine.Service) {
	type diagArgs struct {
		Path string `json:"path,omitempty" jsonschema:"optional file path; omit for all workspace diagnostics"`
	}
	addGuardedTool(srv, svc, &mcp.Tool{
		Name:        "lsp_diagnostics",
		Description: "Get live compiler errors and analyzer warnings from gopls for a file or the entire workspace.",
	}, "", func(ctx context.Context, args diagArgs) (*mcp.CallToolResult, error) {
		diags, err := svc.Diagnostics(ctx, args.Path)
		if err != nil {
			return nil, err
		}
		if len(diags) == 0 {
			return textResult("No diagnostics."), nil
		}
		return jsonResult(diags), nil
	})

	type posArgs struct {
		Path string `json:"path" jsonschema:"workspace-relative or absolute file path"`
		Line int    `json:"line" jsonschema:"1-based line number"`
		Col  int    `json:"col" jsonschema:"1-based column number"`
	}
	addGuardedTool(srv, svc, &mcp.Tool{
		Name:        "lsp_hover",
		Description: "Get Go type signature and documentation at file:line:col via gopls.",
	}, "", func(ctx context.Context, args posArgs) (*mcp.CallToolResult, error) {
		h, err := svc.Hover(ctx, args.Path, args.Line, args.Col)
		if err != nil {
			return nil, err
		}
		if h == nil || h.Text == "" {
			return textResult("No hover info at this position."), nil
		}
		return textResult(h.Text), nil
	})

	addGuardedTool(srv, svc, &mcp.Tool{
		Name:        "lsp_definition",
		Description: "Jump to symbol definition at file:line:col via gopls.",
	}, "", func(ctx context.Context, args posArgs) (*mcp.CallToolResult, error) {
		locs, err := svc.Definition(ctx, args.Path, args.Line, args.Col)
		if err != nil {
			return nil, err
		}
		return jsonResult(locs), nil
	})

	type refsArgs struct {
		Path        string `json:"path" jsonschema:"workspace-relative or absolute file path"`
		Line        int    `json:"line" jsonschema:"1-based line number"`
		Col         int    `json:"col" jsonschema:"1-based column number"`
		IncludeDecl bool   `json:"include_declaration,omitempty" jsonschema:"include the symbol declaration in results"`
	}
	addGuardedTool(srv, svc, &mcp.Tool{
		Name:        "lsp_references",
		Description: "Find all references to the symbol at file:line:col via gopls.",
	}, "", func(ctx context.Context, args refsArgs) (*mcp.CallToolResult, error) {
		locs, err := svc.References(ctx, args.Path, args.Line, args.Col, args.IncludeDecl)
		if err != nil {
			return nil, err
		}
		return jsonResult(locs), nil
	})

	addGuardedTool(srv, svc, &mcp.Tool{
		Name:        "lsp_implementations",
		Description: "Find concrete implementations of a Go interface (or interfaces implemented by a type) at file:line:col via gopls.",
	}, "", func(ctx context.Context, args posArgs) (*mcp.CallToolResult, error) {
		locs, err := svc.Implementations(ctx, args.Path, args.Line, args.Col)
		if err != nil {
			return nil, err
		}
		return jsonResult(locs), nil
	})

	type pathArgs struct {
		Path string `json:"path" jsonschema:"workspace-relative or absolute file path"`
	}
	addGuardedTool(srv, svc, &mcp.Tool{
		Name:        "lsp_symbols",
		Description: "List functions, methods, structs, interfaces, and fields declared in a file via gopls.",
	}, "", func(ctx context.Context, args pathArgs) (*mcp.CallToolResult, error) {
		syms, err := svc.DocumentSymbols(ctx, args.Path)
		if err != nil {
			return nil, err
		}
		return jsonResult(syms), nil
	})

	addGuardedTool(srv, svc, &mcp.Tool{
		Name:        "lsp_format",
		Description: "Format a Go buffer via gopls.",
	}, "write", func(ctx context.Context, args pathArgs) (*mcp.CallToolResult, error) {
		res, err := svc.FormatFile(ctx, args.Path)
		if err != nil {
			return nil, err
		}
		return jsonResult(res), nil
	})
}

func registerDebugTools(srv *mcp.Server, svc engine.Service) {
	type bpArgs struct {
		Path      string `json:"path" jsonschema:"workspace-relative or absolute file path"`
		Line      int    `json:"line" jsonschema:"1-based line number"`
		Condition string `json:"condition,omitempty" jsonschema:"optional breakpoint condition expression"`
	}
	addGuardedTool(srv, svc, &mcp.Tool{
		Name:        "debug_toggle_breakpoint",
		Description: "Toggle a shared breakpoint at file:line (shown immediately in the GUI gutter with an AI badge).",
	}, "debug", func(ctx context.Context, args bpArgs) (*mcp.CallToolResult, error) {
		added, err := svc.ToggleBreakpoint(ctx, args.Path, args.Line, args.Condition, "ai")
		if err != nil {
			return nil, err
		}
		action := "removed"
		if added {
			action = "added"
		}
		return textResult(fmt.Sprintf("Breakpoint %s at %s:%d", action, args.Path, args.Line)), nil
	})

	type emptyArgs struct{}
	addGuardedTool(srv, svc, &mcp.Tool{
		Name:        "debug_list_breakpoints",
		Description: "List all active breakpoints across the workspace (both user-set and AI-set).",
	}, "", func(ctx context.Context, _ emptyArgs) (*mcp.CallToolResult, error) {
		bps, err := svc.ListBreakpoints(ctx)
		if err != nil {
			return nil, err
		}
		return jsonResult(bps), nil
	})

	type launchArgs struct {
		Mode        string   `json:"mode,omitempty" jsonschema:"'debug' (default) to debug a main package, or 'test' to debug go tests"`
		Program     string   `json:"program,omitempty" jsonschema:"package directory to debug, e.g. '.' or './cmd/server'"`
		Args        []string `json:"args,omitempty" jsonschema:"optional program or test arguments (e.g. ['-test.run', '^TestFoo$'])"`
		StopOnEntry bool     `json:"stop_on_entry,omitempty" jsonschema:"pause immediately on program entry"`
	}
	addGuardedTool(srv, svc, &mcp.Tool{
		Name:        "debug_launch",
		Description: "Launch a Go program or test under Delve DAP using all shared user & AI breakpoints. Synchronizes paused execution line, stack, and variables live with the GUI.",
	}, "debug", func(ctx context.Context, args launchArgs) (*mcp.CallToolResult, error) {
		snap, err := svc.DebugLaunch(ctx, dap.LaunchConfig{
			Mode:        args.Mode,
			Program:     args.Program,
			Args:        args.Args,
			StopOnEntry: args.StopOnEntry,
		})
		if err != nil {
			return nil, err
		}
		return jsonResult(snap), nil
	})

	addGuardedTool(srv, svc, &mcp.Tool{
		Name:        "debug_state",
		Description: "Inspect the shared Delve debug session: state (idle/running/paused/exited), current paused file:line, goroutines, call stack, local variables, and console output.",
	}, "", func(ctx context.Context, _ emptyArgs) (*mcp.CallToolResult, error) {
		snap, err := svc.DebugState(ctx)
		if err != nil {
			return nil, err
		}
		return jsonResult(snap), nil
	})

	type controlArgs struct {
		Action string `json:"action" jsonschema:"one of: continue, step_over, step_in, step_out, pause, stop"`
	}
	addGuardedTool(srv, svc, &mcp.Tool{
		Name:        "debug_control",
		Description: "Control execution of the active shared Delve debug session (continue, step_over, step_in, step_out, pause, stop).",
	}, "debug", func(ctx context.Context, args controlArgs) (*mcp.CallToolResult, error) {
		snap, err := svc.DebugControl(ctx, args.Action)
		if err != nil {
			return nil, err
		}
		return jsonResult(snap), nil
	})

	type evalArgs struct {
		Expression string `json:"expression" jsonschema:"Go expression to evaluate in the paused stack frame"`
		FrameID    int    `json:"frame_id,omitempty" jsonschema:"optional stack frame ID (defaults to top frame)"`
	}
	addGuardedTool(srv, svc, &mcp.Tool{
		Name:        "debug_eval",
		Description: "Evaluate a Go expression in the current paused Delve stack frame.",
	}, "debug", func(ctx context.Context, args evalArgs) (*mcp.CallToolResult, error) {
		res, err := svc.DebugEval(ctx, args.Expression, args.FrameID)
		if err != nil {
			return nil, err
		}
		return jsonResult(res), nil
	})

	type frameArgs struct {
		FrameID int `json:"frame_id" jsonschema:"stack frame ID from debug_state"`
	}
	addGuardedTool(srv, svc, &mcp.Tool{
		Name:        "debug_select_frame",
		Description: "Switch the inspected stack frame in the shared debugger, loading its local variables and navigating the GUI to that frame.",
	}, "", func(ctx context.Context, args frameArgs) (*mcp.CallToolResult, error) {
		snap, err := svc.DebugSelectFrame(ctx, args.FrameID)
		if err != nil {
			return nil, err
		}
		return jsonResult(snap), nil
	})
}

func registerGoTools(srv *mcp.Server, svc engine.Service) {
	type testArgs struct {
		Package  string `json:"package,omitempty" jsonschema:"Go package pattern (default './...')"`
		Run      string `json:"run,omitempty" jsonschema:"optional -run test name regex"`
		Race     bool   `json:"race,omitempty" jsonschema:"enable Go race detector (-race)"`
		Coverage bool   `json:"coverage,omitempty" jsonschema:"enable statement coverage profiling (-coverprofile) and return coverage_pct summary"`
	}
	addGuardedTool(srv, svc, &mcp.Tool{
		Name:        "go_test_run",
		Description: "Run `go test -json` and return structured pass/fail counts with concise failure logs and optional coverage summary (also updates the GUI Tests panel).",
	}, "exec", func(ctx context.Context, args testArgs) (*mcp.CallToolResult, error) {
		rep, err := svc.RunTests(ctx, gotools.TestRequest{
			Package:  args.Package,
			Run:      args.Run,
			Race:     args.Race,
			Coverage: args.Coverage,
		})
		if err != nil {
			return nil, err
		}
		return jsonResult(rep), nil
	})

	type profileArgs struct {
		Kind      string `json:"kind,omitempty" jsonschema:"'cpu' (default) or 'mem'"`
		Package   string `json:"package,omitempty" jsonschema:"Go package containing benchmarks (default '.')"`
		Bench     string `json:"bench,omitempty" jsonschema:"-bench regex (default '.')"`
		BenchTime string `json:"bench_time,omitempty" jsonschema:"benchmark duration, e.g. '500ms' or '2s'"`
		URL       string `json:"url,omitempty" jsonschema:"optional live pprof HTTP URL instead of running benchmarks"`
	}
	addGuardedTool(srv, svc, &mcp.Tool{
		Name:        "go_profile",
		Description: "Capture a CPU or Memory pprof profile (via Go benchmarks or a live pprof URL) and return Top-25 hotspot functions.",
	}, "exec", func(ctx context.Context, args profileArgs) (*mcp.CallToolResult, error) {
		rep, err := svc.RunProfile(ctx, gotools.ProfileRequest{
			Kind:      args.Kind,
			Package:   args.Package,
			Bench:     args.Bench,
			BenchTime: args.BenchTime,
			URL:       args.URL,
		})
		if err != nil {
			return nil, err
		}
		return jsonResult(rep), nil
	})
	type checkArgs struct {
		Package string `json:"package,omitempty" jsonschema:"Go package pattern (default './...')"`
	}
	addGuardedTool(srv, svc, &mcp.Tool{
		Name:        "go_build",
		Description: "Run `go build` (respecting -mod=readonly if needed) and return compiler diagnostics.",
	}, "exec", func(ctx context.Context, args checkArgs) (*mcp.CallToolResult, error) {
		res, err := svc.RunGoCheck(ctx, "build", args.Package)
		if err != nil {
			return nil, err
		}
		return jsonResult(res), nil
	})
	addGuardedTool(srv, svc, &mcp.Tool{
		Name:        "go_vet",
		Description: "Run `go vet` static analysis across packages (respecting -mod=readonly if needed).",
	}, "exec", func(ctx context.Context, args checkArgs) (*mcp.CallToolResult, error) {
		res, err := svc.RunGoCheck(ctx, "vet", args.Package)
		if err != nil {
			return nil, err
		}
		return jsonResult(res), nil
	})

	type createFileArgs struct {
		Path    string `json:"path" jsonschema:"workspace-relative path of the new file"`
		Content string `json:"content,omitempty" jsonschema:"optional initial UTF-8 file contents"`
	}
	addGuardedTool(srv, svc, &mcp.Tool{
		Name:        "workspace_create_file",
		Description: "Create a new file safely inside the workspace (protected by Passenger permission guard).",
	}, "write", func(ctx context.Context, args createFileArgs) (*mcp.CallToolResult, error) {
		rel, err := svc.CreateWorkspaceFile(ctx, args.Path, args.Content)
		if err != nil {
			return nil, err
		}
		return jsonResult(map[string]string{"created": rel}), nil
	})

	type renamePathArgs struct {
		OldPath string `json:"old_path" jsonschema:"existing workspace-relative file or directory path"`
		NewPath string `json:"new_path" jsonschema:"target workspace-relative path"`
	}
	addGuardedTool(srv, svc, &mcp.Tool{
		Name:        "workspace_rename_path",
		Description: "Rename or move a file/directory safely inside the workspace.",
	}, "write", func(ctx context.Context, args renamePathArgs) (*mcp.CallToolResult, error) {
		rel, err := svc.RenameWorkspacePath(ctx, args.OldPath, args.NewPath)
		if err != nil {
			return nil, err
		}
		return jsonResult(map[string]string{"renamed": rel}), nil
	})

	type deletePathArgs struct {
		Path string `json:"path" jsonschema:"workspace-relative file or directory path to delete"`
	}
	addGuardedTool(srv, svc, &mcp.Tool{
		Name:        "workspace_delete_path",
		Description: "Delete a file or directory safely inside the workspace.",
	}, "write", func(ctx context.Context, args deletePathArgs) (*mcp.CallToolResult, error) {
		if err := svc.DeleteWorkspacePath(ctx, args.Path); err != nil {
			return nil, err
		}
		return jsonResult(map[string]string{"deleted": args.Path}), nil
	})

	type renameSymArgs struct {
		Path    string `json:"path" jsonschema:"workspace-relative or absolute file path"`
		Line    int    `json:"line" jsonschema:"1-based line number"`
		Col     int    `json:"col" jsonschema:"1-based column number"`
		NewName string `json:"new_name" jsonschema:"new Go identifier name"`
	}
	addGuardedTool(srv, svc, &mcp.Tool{
		Name:        "lsp_rename",
		Description: "Perform a compiler-safe workspace-wide Go symbol rename via gopls across open buffers and files.",
	}, "write", func(ctx context.Context, args renameSymArgs) (*mcp.CallToolResult, error) {
		files, err := svc.RenameSymbol(ctx, args.Path, args.Line, args.Col, args.NewName)
		if err != nil {
			return nil, err
		}
		return jsonResult(map[string]any{"updated_files": files}), nil
	})

	type codeActArgs struct {
		Path    string `json:"path" jsonschema:"workspace-relative or absolute file path"`
		Line    int    `json:"line" jsonschema:"1-based start line"`
		Col     int    `json:"col" jsonschema:"1-based start column"`
		EndLine int    `json:"end_line,omitempty" jsonschema:"optional 1-based end line for selection refactors"`
		EndCol  int    `json:"end_col,omitempty" jsonschema:"optional 1-based end column"`
	}
	addGuardedTool(srv, svc, &mcp.Tool{
		Name:        "lsp_code_actions",
		Description: "List available gopls Quick Fixes, Organize Imports, and refactoring actions at a cursor or range.",
	}, "", func(ctx context.Context, args codeActArgs) (*mcp.CallToolResult, error) {
		acts, err := svc.CodeActions(ctx, args.Path, args.Line, args.Col, args.EndLine, args.EndCol)
		if err != nil {
			return nil, err
		}
		return jsonResult(acts), nil
	})

	type applyCodeActArgs struct {
		Path    string `json:"path" jsonschema:"workspace-relative or absolute file path"`
		Line    int    `json:"line" jsonschema:"1-based start line"`
		Col     int    `json:"col" jsonschema:"1-based start column"`
		EndLine int    `json:"end_line,omitempty" jsonschema:"optional 1-based end line for selection refactors"`
		EndCol  int    `json:"end_col,omitempty" jsonschema:"optional 1-based end column"`
		Index   *int   `json:"index,omitempty" jsonschema:"0-based index of the code action returned by lsp_code_actions"`
		Title   string `json:"title,omitempty" jsonschema:"exact or substring match on the code action title"`
	}
	addGuardedTool(srv, svc, &mcp.Tool{
		Name:        "lsp_apply_code_action",
		Description: "Apply an LSP Quick Fix, Organize Imports, or refactoring code action by index or title (routed through the workspace permission guard and live buffer edit path).",
	}, "write", func(ctx context.Context, args applyCodeActArgs) (*mcp.CallToolResult, error) {
		acts, err := svc.CodeActions(ctx, args.Path, args.Line, args.Col, args.EndLine, args.EndCol)
		if err != nil {
			return nil, err
		}
		chosen, idx, err := selectCodeAction(acts, args.Index, args.Title)
		if err != nil {
			return nil, err
		}
		var touched []string
		if applier, ok := svc.(engine.CodeActionApplier); ok {
			touched, err = applier.ApplyCodeAction(ctx, chosen)
			if err == nil {
				if marker, ok := svc.(interface {
					ResolvePath(string) (string, string, error)
					MarkAgentEdited(string)
				}); ok {
					for _, f := range touched {
						if abs, _, rErr := marker.ResolvePath(f); rErr == nil {
							marker.MarkAgentEdited(abs)
						}
					}
				}
			}
		} else {
			touched, err = engine.ApplyCodeActionViaService(ctx, svc, chosen)
		}
		if err != nil {
			return nil, err
		}
		return jsonResult(map[string]any{
			"applied":       chosen.Title,
			"kind":          chosen.Kind,
			"index":         idx,
			"updated_files": touched,
		}), nil
	})

	type typeDefArgs struct {
		Path string `json:"path" jsonschema:"workspace-relative or absolute file path"`
		Line int    `json:"line" jsonschema:"1-based line number"`
		Col  int    `json:"col" jsonschema:"1-based column number"`
	}
	addGuardedTool(srv, svc, &mcp.Tool{
		Name:        "lsp_type_definition",
		Description: "Jump to the type definition of the expression or variable at path:line:col via gopls.",
	}, "", func(ctx context.Context, args typeDefArgs) (*mcp.CallToolResult, error) {
		locs, err := svc.TypeDefinition(ctx, args.Path, args.Line, args.Col)
		if err != nil {
			return nil, err
		}
		return jsonResult(locs), nil
	})

	type wsSymArgs struct {
		Query string `json:"query" jsonschema:"substring query for workspace symbol search"`
	}
	addGuardedTool(srv, svc, &mcp.Tool{
		Name:        "lsp_workspace_symbols",
		Description: "Search symbols across the entire Go workspace via gopls workspace/symbol.",
	}, "", func(ctx context.Context, args wsSymArgs) (*mcp.CallToolResult, error) {
		syms, err := svc.WorkspaceSymbols(ctx, args.Query)
		if err != nil {
			return nil, err
		}
		return jsonResult(syms), nil
	})
}

func registerGitTools(srv *mcp.Server, svc engine.Service) {
	type emptyArgs struct{}
	addGuardedTool(srv, svc, &mcp.Tool{
		Name:        "git_status",
		Description: "Inspect the workspace Git repository status: branch, ahead/behind counts, merge conflicts, staged/unstaged changes, and stashes.",
	}, "", func(ctx context.Context, _ emptyArgs) (*mcp.CallToolResult, error) {
		snap, err := svc.GitStatus(ctx)
		if err != nil {
			return nil, err
		}
		return jsonResult(snap), nil
	})

	type diffArgs struct {
		Path   string `json:"path" jsonschema:"workspace-relative file path to inspect diff hunks for"`
		Staged bool   `json:"staged,omitempty" jsonschema:"inspect staged index diff instead of unstaged working tree diff"`
	}
	addGuardedTool(srv, svc, &mcp.Tool{
		Name:        "git_diff",
		Description: "Return structured side-by-side Git diff hunks and word-level change spans for a file.",
	}, "", func(ctx context.Context, args diffArgs) (*mcp.CallToolResult, error) {
		res, err := svc.GitDiff(ctx, args.Path, args.Staged)
		if err != nil {
			return nil, err
		}
		return jsonResult(res), nil
	})

	type logArgs struct {
		Limit int    `json:"limit,omitempty" jsonschema:"maximum commits to return (default 30)"`
		Query string `json:"query,omitempty" jsonschema:"optional commit message/author filter"`
	}
	addGuardedTool(srv, svc, &mcp.Tool{
		Name:        "git_log",
		Description: "Return recent Git commit history for the workspace.",
	}, "", func(ctx context.Context, args logArgs) (*mcp.CallToolResult, error) {
		commits, err := svc.GitLog(ctx, args.Limit, args.Query)
		if err != nil {
			return nil, err
		}
		return jsonResult(commits), nil
	})

	type blameArgs struct {
		Path string `json:"path" jsonschema:"workspace-relative file path"`
	}
	addGuardedTool(srv, svc, &mcp.Tool{
		Name:        "git_blame",
		Description: "Return line-by-line Git blame attribution (author, commit, time, summary) for a file.",
	}, "", func(ctx context.Context, args blameArgs) (*mcp.CallToolResult, error) {
		lines, err := svc.GitBlame(ctx, args.Path)
		if err != nil {
			return nil, err
		}
		return jsonResult(lines), nil
	})

	type stageArgs struct {
		Paths []string `json:"paths" jsonschema:"list of workspace-relative file paths to stage"`
	}
	addGuardedTool(srv, svc, &mcp.Tool{
		Name:        "git_stage",
		Description: "Stage one or more files into the Git index.",
	}, "write", func(ctx context.Context, args stageArgs) (*mcp.CallToolResult, error) {
		if err := svc.GitStage(ctx, args.Paths); err != nil {
			return nil, err
		}
		return jsonResult(map[string]any{"staged": args.Paths}), nil
	})

	type commitArgs struct {
		Message string `json:"message" jsonschema:"Git commit message"`
	}
	addGuardedTool(srv, svc, &mcp.Tool{
		Name:        "git_commit",
		Description: "Create a Git commit from currently staged changes.",
	}, "write", func(ctx context.Context, args commitArgs) (*mcp.CallToolResult, error) {
		if err := svc.GitCommit(ctx, args.Message); err != nil {
			return nil, err
		}
		return jsonResult(map[string]string{"committed": args.Message}), nil
	})
}

func selectCodeAction(actions []engine.CodeActionInfo, index *int, title string) (engine.CodeActionInfo, int, error) {
	if len(actions) == 0 {
		return engine.CodeActionInfo{}, -1, fmt.Errorf("no code actions available at this location")
	}
	if index != nil {
		if *index < 0 || *index >= len(actions) {
			return engine.CodeActionInfo{}, -1, fmt.Errorf("code action index %d out of range (0..%d)", *index, len(actions)-1)
		}
		return actions[*index], *index, nil
	}
	want := strings.TrimSpace(title)
	if want != "" {
		for i, act := range actions {
			if strings.EqualFold(strings.TrimSpace(act.Title), want) {
				return act, i, nil
			}
		}
		lowerWant := strings.ToLower(want)
		for i, act := range actions {
			if strings.Contains(strings.ToLower(act.Title), lowerWant) {
				return act, i, nil
			}
		}
		return engine.CodeActionInfo{}, -1, fmt.Errorf("no code action matching title %q (available: %s)", want, formatActionList(actions))
	}
	return engine.CodeActionInfo{}, -1, fmt.Errorf("either index or title is required (available: %s)", formatActionList(actions))
}

func formatActionList(actions []engine.CodeActionInfo) string {
	parts := make([]string, 0, len(actions))
	for i, a := range actions {
		parts = append(parts, fmt.Sprintf("[%d] %s", i, a.Title))
	}
	return strings.Join(parts, ", ")
}

func textResult(text string) *mcp.CallToolResult {
	return &mcp.CallToolResult{
		Content: []mcp.Content{&mcp.TextContent{Text: text}},
	}
}

func jsonResult(v any) *mcp.CallToolResult {
	b, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return errResult(err)
	}
	return textResult(string(b))
}

func errResult(err error) *mcp.CallToolResult {
	return &mcp.CallToolResult{
		IsError: true,
		Content: []mcp.Content{&mcp.TextContent{Text: err.Error()}},
	}
}
