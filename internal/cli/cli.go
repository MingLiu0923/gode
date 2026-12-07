// Package cli implements Gode's entry point for both GUI and stdio MCP modes.
package cli

import (
	"context"
	"flag"
	"fmt"
	"log"
	"os"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"gode/internal/buildinfo"
	"gode/internal/config"
	"gode/internal/engine"
	"gode/internal/ipc"
	"gode/internal/lsp"
	"gode/internal/mcpserver"
	godeui "gode/internal/ui"
)

// Run parses command-line flags and launches Gode in GUI or MCP mode.
func Run() {
	mcpMode := flag.Bool("mcp", false, "run as an MCP server over stdio (attaches/late-attaches to live GUI if open, otherwise runs headless)")
	headless := flag.Bool("headless", false, "force standalone headless engine in --mcp mode even if GUI is open")
	showVersion := flag.Bool("version", false, "print Gode version and build info")
	flag.Parse()

	if *showVersion {
		info := buildinfo.Current()
		fmt.Printf("Gode %s (%s/%s, %s)\n", info.Label(), info.OS, info.Arch, info.GoVersion)
		return
	}

	rawArg := "."
	if flag.NArg() > 0 {
		rawArg = flag.Arg(0)
	}
	rootDir, initFile, initLine, initCol := resolveCLIArg(rawArg)

	if *mcpMode {
		runMCP(rootDir, *headless)
		return
	}

	// If a live Gode GUI is already serving this workspace and user passed a file[:line[:col]],
	// jump directly inside the existing GUI window instead of opening a duplicate instance.
	if initFile != "" {
		if cli, err := ipc.Dial(rootDir); err == nil {
			ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
			_, openErr := cli.OpenFile(ctx, initFile, max(1, initLine), max(1, initCol))
			cancel()
			_ = cli.Close()
			if openErr == nil {
				return
			}
		}
	}

	runGUI(rootDir, initFile, initLine, initCol)
}

// resolveCLIArg supports:
//   - gode /path/to/repo
//   - gode /path/to/repo/main.go
//   - gode /path/to/repo/main.go:42
//   - gode /path/to/repo/main.go:42:10
func resolveCLIArg(arg string) (rootDir, filePath string, line, col int) {
	pathPart := arg
	// Parse trailing :line[:col] only when the whole string doesn't exist verbatim on disk.
	if _, err := os.Stat(arg); err != nil {
		if parts := strings.Split(arg, ":"); len(parts) >= 2 {
			if n, err := strconv.Atoi(parts[len(parts)-1]); err == nil && n > 0 {
				if len(parts) >= 3 {
					if ln, err2 := strconv.Atoi(parts[len(parts)-2]); err2 == nil && ln > 0 {
						cand := strings.Join(parts[:len(parts)-2], ":")
						if _, sErr := os.Stat(cand); sErr == nil {
							pathPart, line, col = cand, ln, n
						}
					}
				}
				if line == 0 {
					cand := strings.Join(parts[:len(parts)-1], ":")
					if _, sErr := os.Stat(cand); sErr == nil {
						pathPart, line, col = cand, n, 1
					}
				}
			}
		}
	}

	abs, err := filepath.Abs(pathPart)
	if err != nil {
		log.Fatalf("resolve target path: %v", err)
	}
	info, err := os.Stat(abs)
	if err != nil || info.IsDir() {
		return abs, "", 0, 0
	}
	return findWorkspaceRoot(filepath.Dir(abs)), abs, line, col
}

func findWorkspaceRoot(dir string) string {
	cur := dir
	for {
		if _, err := os.Stat(filepath.Join(cur, "go.mod")); err == nil {
			return cur
		}
		if _, err := os.Stat(filepath.Join(cur, ".git")); err == nil {
			return cur
		}
		parent := filepath.Dir(cur)
		if parent == cur {
			return dir
		}
		cur = parent
	}
}

func runGUI(rootDir, initFile string, initLine, initCol int) {
	eng, err := engine.New(rootDir, "gui")
	if err != nil {
		log.Fatalf("init engine: %v", err)
	}
	defer eng.Close()

	// Start gopls asynchronously so the GUI window opens immediately (~100ms).
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		cfg := config.Load(config.DefaultPath())
		lspCfg := lsp.GoplsConfig()
		lspCfg.DisableAutoModReadonly = !cfg.AutoModReadonly
		if err := eng.StartLSP(ctx, lspCfg); err != nil {
			log.Printf("gopls startup warning: %v", err)
		}
	}()

	// Expose local Unix Socket IPC so `gode --mcp <dir>` seamlessly attaches to this GUI.
	mcpLabel := "MCP: off"
	ipcSrv, err := ipc.Listen(rootDir, eng)
	if err != nil {
		log.Printf("ipc listen warning: %v", err)
	} else {
		mcpLabel = "MCP: ready"
	}
	cleanupIPC := func() {
		if ipcSrv != nil {
			_ = ipcSrv.Close()
			ipcSrv = nil
		}
	}
	defer cleanupIPC()

	// Graceful SIGINT / SIGTERM cleanup so Unix sockets never leak on Ctrl-C / kill.
	sigCh := make(chan os.Signal, 1)
	signal.Notify(sigCh, os.Interrupt, syscall.SIGTERM)
	go func() {
		<-sigCh
		cleanupIPC()
		_ = eng.Close()
		os.Exit(0)
	}()

	onSwitch := func(newEng *engine.Engine) {
		cleanupIPC()
		if srv, lErr := ipc.Listen(newEng.RootDir(), newEng); lErr == nil {
			ipcSrv = srv
		} else {
			log.Printf("ipc re-listen warning: %v", lErr)
		}
	}

	opts := godeui.RunOptions{
		InitialFile:       initFile,
		InitialLine:       initLine,
		InitialCol:        initCol,
		OnWorkspaceSwitch: onSwitch,
	}
	if err := godeui.RunWithOptions(eng, mcpLabel, opts); err != nil {
		log.Fatal(err)
	}
}

func runMCP(rootDir string, forceHeadless bool) {
	// MCP uses stdout for JSON-RPC framing; send all logs to stderr.
	log.SetOutput(os.Stderr)

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	eng, err := engine.New(rootDir, "headless")
	if err != nil {
		log.Fatalf("init headless engine: %v", err)
	}
	defer eng.Close()

	// Start gopls for headless fallback (skipped if we immediately attach to GUI).
	var svc engine.Service = eng
	if !forceHeadless {
		auto := ipc.NewAutoAttach(rootDir, eng)
		defer auto.Close()
		svc = auto
		if auto.Attached() {
			log.Printf("gode MCP attached to live GUI for %s", rootDir)
		} else {
			log.Printf("gode MCP running headless for %s (will auto-attach when GUI opens)", rootDir)
			go func() {
				lspCtx, cancel := context.WithTimeout(ctx, 20*time.Second)
				defer cancel()
				cfg := config.Load(config.DefaultPath())
				lspCfg := lsp.GoplsConfig()
				lspCfg.DisableAutoModReadonly = !cfg.AutoModReadonly
				if err := eng.StartLSP(lspCtx, lspCfg); err != nil {
					log.Printf("headless gopls startup warning: %v", err)
				}
			}()
		}
	} else {
		lspCtx, cancel := context.WithTimeout(ctx, 20*time.Second)
		cfg := config.Load(config.DefaultPath())
		lspCfg := lsp.GoplsConfig()
		lspCfg.DisableAutoModReadonly = !cfg.AutoModReadonly
		if err := eng.StartLSP(lspCtx, lspCfg); err != nil {
			log.Printf("headless gopls startup warning: %v", err)
		}
		cancel()
		log.Printf("gode MCP running forced headless for %s", rootDir)
	}

	srv := mcpserver.New(svc)
	if err := srv.Run(ctx, &mcp.StdioTransport{}); err != nil {
		fmt.Fprintf(os.Stderr, "gode MCP exited: %v\n", err)
		os.Exit(1)
	}
}
