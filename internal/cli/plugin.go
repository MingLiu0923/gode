package cli

import (
	"bufio"
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"gode/internal/buildinfo"
	"gode/internal/plugins"
)

const pluginHelp = `Usage:
  gode plugin validate <dir> [--json] [--native]
  gode plugin test <dir> [--json] [--native] [--approve SHA256]
  gode plugin dev <dir> [--watch] [--debug] [--workspace DIR] [--approve SHA256]

Validate reads the finished package only. Test runs the approved executable
against package fixtures in private temporary directories. Dev opens a
window-local override, never a build script. --debug permits attachment to
this development process only. Native programs run with your OS identity.
Use --approve only after reviewing the exact build and its permissions.`

type pluginArgs struct {
	command, dir, approval, workspace string
	debug, watch, native, json        bool
}

func parsePluginArgs(argv []string) (pluginArgs, error) {
	var cfg pluginArgs
	if len(argv) == 0 {
		return cfg, errors.New("missing plugin command")
	}
	cfg.command = argv[0]
	switch cfg.command {
	case "validate", "test", "dev":
	default:
		return cfg, errors.New("unknown plugin command")
	}
	for i := 1; i < len(argv); i++ {
		arg := argv[i]
		switch arg {
		case "--debug":
			cfg.debug = true
		case "--watch":
			cfg.watch = true
		case "--json":
			cfg.json = true
		case "--native":
			cfg.native = true
		case "--workspace", "--approve":
			i++
			if i >= len(argv) || strings.HasPrefix(argv[i], "-") || argv[i] == "" {
				return cfg, errors.New("missing option value")
			}
			if arg == "--workspace" {
				cfg.workspace = argv[i]
			} else {
				if _, err := hex.DecodeString(argv[i]); err != nil || len(argv[i]) != 64 {
					return cfg, errors.New("expected a SHA-256 digest")
				}
				cfg.approval = strings.ToLower(argv[i])
			}
		default:
			if cfg.dir != "" || strings.HasPrefix(arg, "-") || arg == "" {
				return cfg, errors.New("unexpected argument")
			}
			cfg.dir = arg
		}
	}
	if cfg.dir == "" || cfg.command != "dev" && (cfg.watch || cfg.debug || cfg.workspace != "") ||
		cfg.command == "validate" && cfg.approval != "" || cfg.command == "dev" && (cfg.json || cfg.native) {
		return cfg, errors.New("invalid options for plugin command")
	}
	return cfg, nil
}

func runPlugin(ctx context.Context, args []string, in io.Reader, out, errOut io.Writer, launch func(plugins.DevelopmentLaunch) error) int {
	if len(args) > 0 && (args[0] == "help" || args[0] == "--help" || args[len(args)-1] == "--help") {
		fmt.Fprintln(out, pluginHelp)
		return 0
	}
	opts, err := parsePluginArgs(args)
	if err != nil {
		fmt.Fprintln(errOut, err)
		fmt.Fprintln(errOut, pluginHelp)
		return 2
	}
	fail := func(msg string) int {
		if opts.json {
			_ = json.NewEncoder(errOut).Encode(map[string]string{"error": msg})
		} else {
			fmt.Fprintln(errOut, "gode plugin:", msg)
		}
		return 1
	}
	b, err := plugins.InspectDevelopment(ctx, opts.dir, buildinfo.Current().Version, plugins.DesktopCapabilities(!opts.native && runtime.GOOS == "darwin"))
	if err != nil {
		return fail(err.Error())
	}
	r := b.Report
	printReview := func(w io.Writer) {
		fmt.Fprintf(w, "%s v%s  ·  %s  ·  protocol %d\nSHA-256 %s\n", r.ID, r.Version, r.Platform, r.Protocol, r.Digest)
		fmt.Fprintf(w, "Permissions %s\nCompatibility %s\nLocal process, no OS sandbox. Page policy %s\n", strings.Join(r.Permissions, ", "), r.Support, r.Isolation.Pages)
		for _, p := range r.Providers {
			fmt.Fprintf(w, "  %s/%s  %s", p.Point, p.ID, p.Renderer)
			if len(p.Missing) > 0 {
				fmt.Fprint(w, "  unavailable ", strings.Join(p.Missing, ", "))
			}
			fmt.Fprintln(w)
		}
	}
	if opts.command == "validate" {
		if opts.json {
			if json.NewEncoder(out).Encode(r) != nil {
				return 1
			}
		} else {
			printReview(out)
		}
		if !r.Compatible {
			return 1
		}
		return 0
	}
	if !r.Compatible {
		return fail("missing required capabilities, run plugin validate")
	}
	if opts.approval != "" && opts.approval != r.Digest {
		return fail("approval digest differs from current build")
	}
	if opts.command == "dev" {
		if launch == nil {
			return fail("graphical development window unavailable")
		}
		target := ""
		if opts.workspace != "" {
			target, err = filepath.Abs(opts.workspace)
			if err != nil {
				return fail("invalid workspace")
			}
			if st, err := os.Stat(target); err != nil || !st.IsDir() {
				return fail("workspace directory unavailable")
			}
		}
		if err = launch(plugins.DevelopmentLaunch{Build: b, Watch: opts.watch, Debug: opts.debug, Approved: opts.approval, Workspace: target}); err != nil {
			return fail("development window could not be opened")
		}
		return 0
	}
	if opts.approval == "" {
		printReview(errOut)
		fmt.Fprint(errOut, "Run this trusted test build? [yes/no] ")
		line, _ := bufio.NewReader(io.LimitReader(in, 64)).ReadString('\n')
		if strings.TrimSpace(line) != "yes" {
			return fail("test not approved")
		}
	}
	ctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	result, err := plugins.ReplayDevelopment(ctx, b, b.Approve(false))
	if opts.json {
		if json.NewEncoder(out).Encode(result) != nil {
			return 1
		}
	} else {
		for _, c := range result.Cases {
			fmt.Fprintf(out, "%s  %s\n", c.Provider, strings.Join(c.Checks, " · "))
		}
	}
	if err != nil {
		return fail(err.Error())
	}
	return 0
}

func launchPluginDevelopment(dev plugins.DevelopmentLaunch) error {
	if dev.Workspace == "" {
		root, err := developmentWorkspace(dev.Build)
		if err != nil {
			return err
		}
		dev.Workspace = root
	}
	runGUIWithDevelopment(dev.Workspace, "", 0, 0, nil, true, &dev)
	return nil
}

// Retain a successfully opened lab so the user's saved edits survive quit.
// Never leave a partially populated workspace when a sample is invalid.
func developmentWorkspace(b *plugins.DevelopmentBuild) (string, error) {
	suite, err := b.Samples()
	if err != nil {
		return "", err
	}
	root, err := os.MkdirTemp("", "Gode-Plugin-Lab-*")
	if err != nil {
		return "", err
	}
	copied := map[string]bool{}
	for _, c := range suite.Cases {
		if copied[c.Sample] {
			continue
		}
		data, err := b.ReadSample(c)
		if err == nil {
			err = os.WriteFile(filepath.Join(root, c.Sample), data, 0600)
		}
		if err != nil {
			_ = os.RemoveAll(root)
			return "", err
		}
		copied[c.Sample] = true
	}
	return root, nil
}
