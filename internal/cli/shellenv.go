package cli

import (
	"bytes"
	"context"
	"flag"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"time"
)

const (
	shellEnvBeginMarker = "__GODE_ENV_BEGIN__"
	shellEnvEndMarker   = "__GODE_ENV_END__"
	shellEnvTimeout     = 3 * time.Second
)

// transientShellVars are session-scoped shell variables that must never be
// imported from a subshell into the IDE process environment.
var transientShellVars = map[string]bool{
	"PWD":                  true,
	"OLDPWD":               true,
	"SHLVL":                true,
	"_":                    true,
	"PS1":                  true,
	"PS2":                  true,
	"PROMPT":               true,
	"RPROMPT":              true,
	"TERM":                 true,
	"TERM_PROGRAM":         true,
	"TERM_PROGRAM_VERSION": true,
	"TERM_SESSION_ID":      true,
	"ITERM_SESSION_ID":     true,
	"SECURITYSESSIONID":    true,
	"HOME":                 true,
	"USER":                 true,
	"LOGNAME":              true,
	"TMPDIR":               true,
	"SSH_AUTH_SOCK":        true,
}

// hydrateLoginShellEnv restores the user's interactive login-shell environment
// (PATH, GOROOT, GOPATH, GOPROXY, GOPRIVATE, JAVA_HOME, SDKMAN, nvm/bun, etc.)
// when Gode is launched as a macOS/Linux GUI bundle (Finder, Dock, Spotlight,
// `open gode.app`), where launchd provides only `/usr/bin:/bin:/usr/sbin:/sbin`.
func hydrateLoginShellEnv() {
	if runtime.GOOS == "windows" || flag.Lookup("test.v") != nil || os.Getenv("GODE_SKIP_SHELL_ENV") == "1" {
		return
	}
	if !shouldHydrateShellEnv(os.Getenv("PATH"), os.Getenv("XPC_SERVICE_NAME"), os.Getenv("TERM")) {
		return
	}

	shell := strings.TrimSpace(os.Getenv("SHELL"))
	if shell == "" {
		if runtime.GOOS == "darwin" {
			shell = "/bin/zsh"
		} else {
			shell = "/bin/sh"
		}
	}

	ctx, cancel := context.WithTimeout(context.Background(), shellEnvTimeout)
	defer cancel()

	captured := captureShellEnv(ctx, shell)
	applyCapturedShellEnv(captured, os.Getenv("PATH"), os.Getenv, os.Setenv)
}

func shouldHydrateShellEnv(pathEnv, xpcService, term string) bool {
	if runtime.GOOS == "darwin" && strings.HasPrefix(strings.TrimSpace(xpcService), "application.") {
		return true
	}
	if hasDeveloperPath(pathEnv) {
		return false
	}
	if strings.TrimSpace(term) == "" {
		return true
	}
	return true
}

func hasDeveloperPath(pathEnv string) bool {
	for _, dir := range filepath.SplitList(pathEnv) {
		clean := filepath.Clean(strings.TrimSpace(dir))
		switch clean {
		case "", ".", "/usr/bin", "/bin", "/usr/sbin", "/sbin", "/System/Cryptexes/App/usr/bin":
			continue
		default:
			return true
		}
	}
	return false
}

func captureShellEnv(ctx context.Context, shell string) map[string]string {
	// Prefer interactive login shell (-ilc) so ~/.zshrc / ~/.bashrc toolchain managers
	// (voidint/g, sdkman, nvm, volta, pyenv, cargo, GOPATH/GOROOT/GOPRIVATE) are loaded.
	for _, flagArg := range []string{"-ilc", "-lc"} {
		if ctx.Err() != nil {
			return nil
		}
		if parsed := runShellEnvProbe(ctx, shell, flagArg, "/usr/bin/env -0", true); len(parsed) > 0 {
			return parsed
		}
		if ctx.Err() != nil {
			return nil
		}
		if parsed := runShellEnvProbe(ctx, shell, flagArg, "env", false); len(parsed) > 0 {
			return parsed
		}
	}
	return nil
}

func runShellEnvProbe(ctx context.Context, shell, flagArg, envCmd string, nulDelim bool) map[string]string {
	probeCtx, cancel := context.WithTimeout(ctx, 1500*time.Millisecond)
	defer cancel()

	script := `printf '` + shellEnvBeginMarker + `'; ` + envCmd + `; printf '` + shellEnvEndMarker + `'`
	cmd := exec.CommandContext(probeCtx, shell, flagArg, script)
	cmd.Stdin = nil
	startInOwnProcessGroup(cmd)
	cmd.WaitDelay = 300 * time.Millisecond
	cmd.Cancel = func() error {
		killProcessGroup(cmd)
		return nil
	}
	out, _ := cmd.Output()
	killProcessGroup(cmd)
	return parseMarkedShellEnv(out, nulDelim)
}

func parseMarkedShellEnv(out []byte, nulDelim bool) map[string]string {
	start := bytes.Index(out, []byte(shellEnvBeginMarker))
	if start < 0 {
		return nil
	}
	rest := out[start+len(shellEnvBeginMarker):]
	end := bytes.Index(rest, []byte(shellEnvEndMarker))
	if end < 0 {
		return nil
	}
	payload := rest[:end]
	if len(payload) == 0 {
		return nil
	}

	var entries [][]byte
	if nulDelim {
		entries = bytes.Split(payload, []byte{0})
	} else {
		entries = bytes.Split(payload, []byte{'\n'})
	}

	envMap := make(map[string]string, len(entries))
	for _, raw := range entries {
		line := strings.TrimRight(string(raw), "\r")
		if line == "" {
			continue
		}
		k, v, ok := strings.Cut(line, "=")
		if !ok || k == "" || strings.ContainsAny(k, " \t\r\n") {
			continue
		}
		envMap[k] = v
	}
	if len(envMap) == 0 {
		return nil
	}
	return envMap
}

func applyCapturedShellEnv(captured map[string]string, currentPath string, getenv func(string) string, setenv func(string, string) error) {
	mergedPath := mergeDeveloperPath(captured["PATH"], currentPath)
	if mergedPath != "" {
		_ = setenv("PATH", mergedPath)
	}
	for k, v := range captured {
		if k == "PATH" || transientShellVars[k] {
			continue
		}
		if strings.HasPrefix(k, "XPC_") || strings.HasPrefix(k, "__CF") || strings.HasPrefix(k, "GODE_") {
			continue
		}
		if getenv(k) == "" {
			_ = setenv(k, v)
		}
	}
}

func mergeDeveloperPath(shellPath, currentPath string) string {
	var dirs []string
	appendUnique := func(raw string) {
		for _, d := range filepath.SplitList(raw) {
			d = strings.TrimSpace(d)
			if d == "" {
				continue
			}
			if !slices.Contains(dirs, d) {
				dirs = append(dirs, d)
			}
		}
	}

	appendUnique(shellPath)
	appendUnique(currentPath)

	home, _ := os.UserHomeDir()
	var fallbacks []string
	if home != "" {
		fallbacks = append(fallbacks,
			filepath.Join(home, ".g", "go", "bin"),
			filepath.Join(home, ".g", "bin"),
			filepath.Join(home, "go", "bin"),
			filepath.Join(home, "go_path", "bin"),
			filepath.Join(home, "gopath", "bin"),
			filepath.Join(home, ".local", "bin"),
			filepath.Join(home, ".cargo", "bin"),
			filepath.Join(home, ".bun", "bin"),
			filepath.Join(home, ".volta", "bin"),
			filepath.Join(home, ".asdf", "shims"),
			filepath.Join(home, ".mise", "shims"),
		)
	}
	fallbacks = append(fallbacks,
		"/opt/homebrew/bin",
		"/usr/local/go/bin",
		"/usr/local/bin",
		"/usr/bin",
		"/bin",
		"/usr/sbin",
		"/sbin",
	)
	for _, d := range fallbacks {
		if info, err := os.Stat(d); err == nil && info.IsDir() {
			if !slices.Contains(dirs, d) {
				dirs = append(dirs, d)
			}
		}
	}
	return strings.Join(dirs, string(filepath.ListSeparator))
}
