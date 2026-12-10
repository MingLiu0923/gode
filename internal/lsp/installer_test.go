package lsp

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/gzip"
	"context"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func buildTestTarGz(t *testing.T, files map[string]string) []byte {
	t.Helper()
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	for name, body := range files {
		hdr := &tar.Header{
			Name: name,
			Mode: 0o755,
			Size: int64(len(body)),
		}
		if err := tw.WriteHeader(hdr); err != nil {
			t.Fatalf("tar write header %s: %v", name, err)
		}
		if _, err := tw.Write([]byte(body)); err != nil {
			t.Fatalf("tar write body %s: %v", name, err)
		}
	}
	if err := tw.Close(); err != nil {
		t.Fatalf("tar close: %v", err)
	}
	if err := gz.Close(); err != nil {
		t.Fatalf("gzip close: %v", err)
	}
	return buf.Bytes()
}

func buildTestZip(t *testing.T, files map[string]string) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for name, body := range files {
		w, err := zw.Create(name)
		if err != nil {
			t.Fatalf("zip create %s: %v", name, err)
		}
		if _, err := w.Write([]byte(body)); err != nil {
			t.Fatalf("zip write %s: %v", name, err)
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatalf("zip close: %v", err)
	}
	return buf.Bytes()
}

func TestManagedBinaryOverridesPATHAndFallsBackOnUninstall(t *testing.T) {
	managedRoot := t.TempDir()
	sysBinDir := t.TempDir()
	t.Setenv("GODE_LSP_DIR", managedRoot)
	t.Setenv("PATH", sysBinDir+string(os.PathListSeparator)+os.Getenv("PATH"))

	binName := "vtsls"
	if runtime.GOOS == "windows" {
		binName = "vtsls.cmd"
	}
	sysBin := filepath.Join(sysBinDir, binName)
	if err := writeExecutableFile(sysBin, []byte("#!/bin/sh\necho system-vtsls\n"), 0o755); err != nil {
		t.Fatalf("write system vtsls: %v", err)
	}

	// 1. Before managed install: resolves to PATH binary, IsManagedBinary is false.
	if got := ResolveBinary("vtsls"); got != sysBin {
		t.Fatalf("before managed install: ResolveBinary(vtsls) = %q, want system PATH %q", got, sysBin)
	}
	if IsManagedBinary("vtsls") {
		t.Fatal("expected IsManagedBinary(vtsls) false when only PATH binary exists")
	}

	// 2. After installing into ManagedBinDir: ManagedBinDir takes priority over PATH!
	managedBin := filepath.Join(ManagedBinDir(), binName)
	if err := writeExecutableFile(managedBin, []byte("#!/bin/sh\necho managed-vtsls\n"), 0o755); err != nil {
		t.Fatalf("write managed vtsls: %v", err)
	}
	if got := ResolveBinary("vtsls"); got != managedBin {
		t.Fatalf("after managed install: ResolveBinary(vtsls) = %q, want ManagedBinDir %q", got, managedBin)
	}
	if !IsManagedBinary("vtsls") {
		t.Fatal("expected IsManagedBinary(vtsls) true when managed shim exists")
	}
	// BuiltinServerConfigs should resolve typescript preset to primary candidate "vtsls".
	foundTS := false
	for _, cfg := range BuiltinServerConfigs(true) {
		if cfg.LanguageID == "typescript" {
			foundTS = true
			if cfg.Command != "vtsls" {
				t.Fatalf("BuiltinServerConfigs typescript command = %q, want vtsls", cfg.Command)
			}
		}
	}
	if !foundTS {
		t.Fatal("expected typescript preset in BuiltinServerConfigs")
	}

	// 3. After uninstalling managed copy: cleanly falls back to system PATH binary.
	if err := UninstallManagedServer("typescript"); err != nil {
		t.Fatalf("UninstallManagedServer(typescript): %v", err)
	}
	if IsManagedBinary("vtsls") {
		t.Fatal("expected IsManagedBinary(vtsls) false after uninstall")
	}
	if got := ResolveBinary("vtsls"); got != sysBin {
		t.Fatalf("after uninstall: ResolveBinary(vtsls) = %q, want fallback PATH %q", got, sysBin)
	}
}

func TestManagedBinaryResolutionAndPriority(t *testing.T) {
	root := t.TempDir()
	t.Setenv("GODE_LSP_DIR", root)

	if ManagedRootDir() != root {
		t.Fatalf("ManagedRootDir() = %q, want %q", ManagedRootDir(), root)
	}
	if IsManagedBinary("jdtls") {
		t.Fatal("expected IsManagedBinary(jdtls) false before install")
	}

	shimName := "jdtls"
	if runtime.GOOS == "windows" {
		shimName = "jdtls.cmd"
	}
	shimPath := filepath.Join(ManagedBinDir(), shimName)
	if err := writeExecutableFile(shimPath, []byte("#!/bin/sh\necho ok\n"), 0o755); err != nil {
		t.Fatalf("write shim: %v", err)
	}

	if got := ManagedBinaryPath("jdtls"); got != shimPath {
		t.Fatalf("ManagedBinaryPath(jdtls) = %q, want %q", got, shimPath)
	}
	if !IsManagedBinary("jdtls") {
		t.Fatal("expected IsManagedBinary(jdtls) true after creating shim")
	}
	if got := ResolveBinary("jdtls"); got != shimPath {
		t.Fatalf("ResolveBinary(jdtls) = %q, want managed shim %q", got, shimPath)
	}

	// Verify PresetInstallSpec covers all 5 built-in languages.
	for _, lang := range []string{"go", "typescript", "python", "rust", "java"} {
		spec, ok := PresetInstallSpec(lang)
		if !ok || !spec.Supported || spec.BinaryName == "" {
			t.Fatalf("PresetInstallSpec(%q) = (%+v, %v), want supported", lang, spec, ok)
		}
	}

	if err := UninstallManagedServer("java"); err != nil {
		t.Fatalf("UninstallManagedServer(java): %v", err)
	}
	if IsManagedBinary("jdtls") {
		t.Fatal("expected IsManagedBinary(jdtls) false after uninstall")
	}
}

func TestInstallManagedJDTLSWithAutoJDKDownload(t *testing.T) {
	root := t.TempDir()
	t.Setenv("GODE_LSP_DIR", root)

	jdkArchive := buildTestTarGz(t, map[string]string{
		"jdk-21.0.5+11/bin/java": "#!/bin/sh\necho 'openjdk version \"21.0.5\"'\n",
	})
	jdtlsArchive := buildTestTarGz(t, map[string]string{
		"plugins/org.eclipse.equinox.launcher_1.6.900.jar": "fake-jar-bytes",
		"config_mac_arm/config.ini":                        "osgi.bundles=ok\n",
		"config_mac/config.ini":                            "osgi.bundles=ok\n",
		"config_linux/config.ini":                          "osgi.bundles=ok\n",
		"config_linux_arm/config.ini":                      "osgi.bundles=ok\n",
		"config_win/config.ini":                            "osgi.bundles=ok\n",
	})

	client := &http.Client{
		Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			var payload []byte
			switch r.URL.String() {
			case "https://mock.local/jdk21.tar.gz":
				payload = jdkArchive
			case "https://mock.local/jdtls.tar.gz":
				payload = jdtlsArchive
			default:
				return &http.Response{StatusCode: http.StatusNotFound, Body: io.NopCloser(strings.NewReader("not found"))}, nil
			}
			return &http.Response{
				StatusCode:    http.StatusOK,
				ContentLength: int64(len(payload)),
				Body:          io.NopCloser(bytes.NewReader(payload)),
			}, nil
		}),
	}

	var stages []string
	res, err := InstallServerWithOptions(context.Background(), "java", InstallOptions{
		RootDir:        root,
		HTTPClient:     client,
		JDKURL:         "https://mock.local/jdk21.tar.gz",
		JDTLSURL:       "https://mock.local/jdtls.tar.gz",
		SkipSystemJava: true,
		GOOS:           "darwin",
		GOARCH:         "arm64",
	}, func(p InstallProgress) {
		stages = append(stages, p.Stage)
	})
	if err != nil {
		t.Fatalf("InstallServerWithOptions(java): %v", err)
	}
	if res.BinaryName != "jdtls" || !strings.Contains(res.RuntimeInfo, "Temurin JDK 21") {
		t.Fatalf("unexpected jdtls InstallResult: %+v", res)
	}
	rawShim, err := os.ReadFile(res.BinaryPath)
	if err != nil {
		t.Fatalf("read jdtls shim: %v", err)
	}
	shimText := string(rawShim)
	if !strings.Contains(shimText, "org.eclipse.equinox.launcher_1.6.900.jar") ||
		!strings.Contains(shimText, "config_mac_arm") ||
		!strings.Contains(shimText, filepath.Join("packages", "java", "jdk")) {
		t.Fatalf("unexpected jdtls shim content:\n%s", shimText)
	}
	if len(stages) == 0 || stages[len(stages)-1] != "done" {
		t.Fatalf("expected progress stages ending in done, got %v", stages)
	}
	if runtime.GOOS != "windows" && ResolveBinary("jdtls") != res.BinaryPath {
		t.Fatalf("ResolveBinary(jdtls) = %q, want %q", ResolveBinary("jdtls"), res.BinaryPath)
	}
}

func TestInstallManagedJDTLSReusesJavaAndSupportsWindowsZip(t *testing.T) {
	t.Run("reuses-provided-java-skips-jdk-download", func(t *testing.T) {
		root := t.TempDir()
		jdkRequested := false
		jdtlsArchive := buildTestTarGz(t, map[string]string{
			"plugins/org.eclipse.equinox.launcher_1.7.0.jar": "jar",
			"config_linux/config.ini":                        "ok",
		})
		client := &http.Client{
			Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
				if strings.Contains(r.URL.String(), "jdk") {
					jdkRequested = true
					return &http.Response{StatusCode: http.StatusInternalServerError, Body: io.NopCloser(strings.NewReader("should not download jdk"))}, nil
				}
				return &http.Response{
					StatusCode:    http.StatusOK,
					ContentLength: int64(len(jdtlsArchive)),
					Body:          io.NopCloser(bytes.NewReader(jdtlsArchive)),
				}, nil
			}),
		}

		res, err := InstallServerWithOptions(context.Background(), "java", InstallOptions{
			RootDir:    root,
			HTTPClient: client,
			JDKURL:     "https://mock.local/jdk21.tar.gz",
			JDTLSURL:   "https://mock.local/jdtls.tar.gz",
			JavaBinary: "/opt/jdk-21/bin/java",
			GOOS:       "linux",
			GOARCH:     "amd64",
		}, nil)
		if err != nil {
			t.Fatalf("InstallServerWithOptions(java reuse): %v", err)
		}
		if jdkRequested {
			t.Fatal("expected JDK download skipped when JavaBinary is provided")
		}
		raw, err := os.ReadFile(res.BinaryPath)
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(string(raw), "/opt/jdk-21/bin/java") || !strings.Contains(string(raw), "JAVA_HOME='/opt/jdk-21'") {
			t.Fatalf("expected shim to reuse custom JDK, got:\n%s", string(raw))
		}
	})

	t.Run("windows-zip-jdk-and-cmd-shim", func(t *testing.T) {
		root := t.TempDir()
		jdkZip := buildTestZip(t, map[string]string{
			"jdk-21.0.5/bin/java.exe": "fake-exe",
		})
		jdtlsTar := buildTestTarGz(t, map[string]string{
			"plugins/org.eclipse.equinox.launcher_1.6.900.jar": "jar",
			"config_win/config.ini":                            "ok",
		})
		client := &http.Client{
			Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
				var payload []byte
				if strings.Contains(r.URL.String(), "adoptium") {
					payload = jdkZip
				} else {
					payload = jdtlsTar
				}
				return &http.Response{
					StatusCode:    http.StatusOK,
					ContentLength: int64(len(payload)),
					Body:          io.NopCloser(bytes.NewReader(payload)),
				}, nil
			}),
		}

		res, err := InstallServerWithOptions(context.Background(), "java", InstallOptions{
			RootDir:        root,
			HTTPClient:     client,
			JDKURL:         "https://mock.local/adoptium-win", // no .zip extension -> tests PK magic detection!
			JDTLSURL:       "https://mock.local/jdtls.tar.gz",
			SkipSystemJava: true,
			GOOS:           "windows",
			GOARCH:         "amd64",
		}, nil)
		if err != nil {
			t.Fatalf("InstallServerWithOptions(java windows): %v", err)
		}
		if !strings.HasSuffix(res.BinaryPath, "jdtls.cmd") {
			t.Fatalf("expected Windows jdtls.cmd shim, got %q", res.BinaryPath)
		}
		raw, err := os.ReadFile(res.BinaryPath)
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(string(raw), "@echo off") || !strings.Contains(string(raw), "config_win") || !strings.Contains(string(raw), "%*") {
			t.Fatalf("unexpected Windows jdtls.cmd content:\n%s", string(raw))
		}
	})

	t.Run("corrupt-jdtls-archive-leaves-no-shim", func(t *testing.T) {
		root := t.TempDir()
		badJDTLS := buildTestTarGz(t, map[string]string{
			"README.txt": "missing launcher jar",
		})
		client := &http.Client{
			Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
				return &http.Response{
					StatusCode:    http.StatusOK,
					ContentLength: int64(len(badJDTLS)),
					Body:          io.NopCloser(bytes.NewReader(badJDTLS)),
				}, nil
			}),
		}
		_, err := InstallServerWithOptions(context.Background(), "java", InstallOptions{
			RootDir:    root,
			HTTPClient: client,
			JDTLSURL:   "https://mock.local/jdtls.tar.gz",
			JavaBinary: "/opt/jdk-21/bin/java",
			GOOS:       "darwin",
			GOARCH:     "arm64",
		}, nil)
		if err == nil || !strings.Contains(err.Error(), "org.eclipse.equinox.launcher") {
			t.Fatalf("expected missing launcher jar error, got %v", err)
		}
		if _, statErr := os.Stat(filepath.Join(root, "bin", "jdtls")); !os.IsNotExist(statErr) {
			t.Fatal("expected no jdtls shim created after corrupt archive failure")
		}
	})
}

func TestInstallManagedVTSLS(t *testing.T) {
	root := t.TempDir()
	t.Setenv("GODE_LSP_DIR", root)

	var gotArgs []string
	res, err := InstallServerWithOptions(context.Background(), "typescript", InstallOptions{
		RootDir: root,
		GOOS:    "darwin",
		ResolveTool: func(name string) string {
			switch name {
			case "npm":
				return "/opt/node/bin/npm"
			case "node":
				return "/opt/node/bin/node"
			default:
				return ""
			}
		},
		Runner: func(ctx context.Context, dir string, env []string, name string, args ...string) ([]byte, error) {
			gotArgs = append([]string{name}, args...)
			binPath := filepath.Join(dir, "node_modules", ".bin", "vtsls")
			if err := writeExecutableFile(binPath, []byte("#!/usr/bin/env node\n"), 0o755); err != nil {
				return nil, err
			}
			return []byte("added 2 packages"), nil
		},
	}, nil)
	if err != nil {
		t.Fatalf("InstallServerWithOptions(typescript): %v", err)
	}
	if res.BinaryName != "vtsls" || res.RuntimeInfo != "npm" {
		t.Fatalf("unexpected vtsls result: %+v", res)
	}
	if len(gotArgs) < 4 || gotArgs[0] != "/opt/node/bin/npm" || !strings.Contains(strings.Join(gotArgs, " "), "@vtsls/language-server") {
		t.Fatalf("unexpected npm command: %v", gotArgs)
	}
	rawShim, err := os.ReadFile(res.BinaryPath)
	if err != nil {
		t.Fatalf("read vtsls shim: %v", err)
	}
	if !strings.Contains(string(rawShim), "/opt/node/bin") || !strings.Contains(string(rawShim), filepath.Join("packages", "typescript", "node_modules", ".bin", "vtsls")) {
		t.Fatalf("unexpected vtsls shim:\n%s", string(rawShim))
	}
}

func TestInstallManagedVTSLSErrorsAndWindowsShim(t *testing.T) {
	t.Run("missing-npm-returns-actionable-error", func(t *testing.T) {
		root := t.TempDir()
		_, err := InstallServerWithOptions(context.Background(), "typescript", InstallOptions{
			RootDir:    root,
			DisableNPM: true,
		}, nil)
		if err == nil || !strings.Contains(err.Error(), "npm") {
			t.Fatalf("expected missing npm error, got %v", err)
		}
	})

	t.Run("npm-failure-cleans-staging", func(t *testing.T) {
		root := t.TempDir()
		_, err := InstallServerWithOptions(context.Background(), "typescript", InstallOptions{
			RootDir: root,
			ResolveTool: func(name string) string {
				if name == "npm" {
					return "/opt/node/bin/npm"
				}
				return ""
			},
			Runner: func(ctx context.Context, dir string, env []string, name string, args ...string) ([]byte, error) {
				return []byte("ERR! E404 Not Found"), errors.New("exit status 1")
			},
		}, nil)
		if err == nil || !strings.Contains(err.Error(), "E404 Not Found") {
			t.Fatalf("expected npm failure output tail, got %v", err)
		}
		if _, statErr := os.Stat(filepath.Join(root, "bin", "vtsls")); !os.IsNotExist(statErr) {
			t.Fatal("expected no vtsls shim after failed npm install")
		}
		if _, statErr := os.Stat(filepath.Join(root, "packages", "typescript")); !os.IsNotExist(statErr) {
			t.Fatal("expected no partial packages/typescript dir after failed npm install")
		}
	})

	t.Run("windows-cmd-shim", func(t *testing.T) {
		root := t.TempDir()
		res, err := InstallServerWithOptions(context.Background(), "typescript", InstallOptions{
			RootDir: root,
			GOOS:    "windows",
			ResolveTool: func(name string) string {
				switch name {
				case "npm":
					return `C:\nodejs\npm.cmd`
				case "node":
					return `C:\nodejs\node.exe`
				default:
					return ""
				}
			},
			Runner: func(ctx context.Context, dir string, env []string, name string, args ...string) ([]byte, error) {
				binPath := filepath.Join(dir, "node_modules", ".bin", "vtsls.cmd")
				return []byte("ok"), writeExecutableFile(binPath, []byte("@echo off\r\n"), 0o755)
			},
		}, nil)
		if err != nil {
			t.Fatalf("windows vtsls install failed: %v", err)
		}
		if !strings.HasSuffix(res.BinaryPath, "vtsls.cmd") {
			t.Fatalf("expected vtsls.cmd, got %q", res.BinaryPath)
		}
	})
}

func TestInstallManagedBasedpyrightStrategies(t *testing.T) {
	t.Run("uv-venv", func(t *testing.T) {
		root := t.TempDir()
		res, err := InstallServerWithOptions(context.Background(), "python", InstallOptions{
			RootDir: root,
			GOOS:    "linux",
			ResolveTool: func(name string) string {
				if name == "uv" {
					return "/usr/local/bin/uv"
				}
				return ""
			},
			Runner: func(ctx context.Context, dir string, env []string, name string, args ...string) ([]byte, error) {
				if len(args) >= 2 && args[0] == "pip" {
					binPath := filepath.Join(dir, "venv", "bin", "basedpyright-langserver")
					return []byte("installed"), writeExecutableFile(binPath, []byte("#!/bin/sh\n"), 0o755)
				}
				return []byte("venv ok"), nil
			},
		}, nil)
		if err != nil {
			t.Fatalf("basedpyright uv install failed: %v", err)
		}
		if res.BinaryName != "basedpyright-langserver" || res.RuntimeInfo != "uv venv" {
			t.Fatalf("unexpected basedpyright result: %+v", res)
		}
	})

	t.Run("npm-fallback", func(t *testing.T) {
		root := t.TempDir()
		res, err := InstallServerWithOptions(context.Background(), "python", InstallOptions{
			RootDir:       root,
			GOOS:          "darwin",
			DisableUV:     true,
			DisablePython: true,
			ResolveTool: func(name string) string {
				if name == "npm" {
					return "/opt/node/bin/npm"
				}
				if name == "node" {
					return "/opt/node/bin/node"
				}
				return ""
			},
			Runner: func(ctx context.Context, dir string, env []string, name string, args ...string) ([]byte, error) {
				binPath := filepath.Join(dir, "node_modules", ".bin", "basedpyright-langserver")
				return []byte("added 1 package"), writeExecutableFile(binPath, []byte("#!/usr/bin/env node\n"), 0o755)
			},
		}, nil)
		if err != nil {
			t.Fatalf("basedpyright npm fallback failed: %v", err)
		}
		if res.RuntimeInfo != "npm" {
			t.Fatalf("expected npm fallback RuntimeInfo, got %+v", res)
		}
	})

	t.Run("python3-venv-and-uv-failure-fallback", func(t *testing.T) {
		root := t.TempDir()
		var calls []string
		res, err := InstallServerWithOptions(context.Background(), "python", InstallOptions{
			RootDir: root,
			GOOS:    "darwin",
			ResolveTool: func(name string) string {
				switch name {
				case "uv":
					return "/usr/local/bin/uv"
				case "python3":
					return "/opt/homebrew/bin/python3"
				default:
					return ""
				}
			},
			Runner: func(ctx context.Context, dir string, env []string, name string, args ...string) ([]byte, error) {
				calls = append(calls, filepath.Base(name)+" "+strings.Join(args, " "))
				if filepath.Base(name) == "uv" {
					return []byte("uv network error"), errors.New("uv failed")
				}
				if len(args) >= 3 && args[0] == "-m" && args[1] == "pip" {
					binPath := filepath.Join(dir, "venv", "bin", "basedpyright-langserver")
					return []byte("Successfully installed basedpyright"), writeExecutableFile(binPath, []byte("#!/bin/sh\n"), 0o755)
				}
				return []byte("venv created"), nil
			},
		}, nil)
		if err != nil {
			t.Fatalf("basedpyright python3 fallback failed: %v (calls=%v)", err, calls)
		}
		if res.BinaryName != "basedpyright-langserver" || res.RuntimeInfo != "python venv" {
			t.Fatalf("expected python venv fallback, got %+v", res)
		}
		rawShim, err := os.ReadFile(res.BinaryPath)
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(string(rawShim), filepath.Join("packages", "python", "venv", "bin", "basedpyright-langserver")) {
			t.Fatalf("unexpected basedpyright shim:\n%s", string(rawShim))
		}
	})

	t.Run("all-runtimes-missing", func(t *testing.T) {
		root := t.TempDir()
		_, err := InstallServerWithOptions(context.Background(), "python", InstallOptions{
			RootDir:       root,
			DisableUV:     true,
			DisablePython: true,
			DisableNPM:    true,
		}, nil)
		if err == nil || !strings.Contains(err.Error(), "uv") || !strings.Contains(err.Error(), "python3") {
			t.Fatalf("expected missing runtimes error, got %v", err)
		}
	})
}

func TestInstallManagedRustAnalyzerAndGopls(t *testing.T) {
	root := t.TempDir()

	// Rust: prebuilt .gz stream
	var gzBuf bytes.Buffer
	gw := gzip.NewWriter(&gzBuf)
	_, _ = gw.Write([]byte("#!/bin/sh\necho rust-analyzer\n"))
	_ = gw.Close()

	client := &http.Client{
		Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			return &http.Response{
				StatusCode:    http.StatusOK,
				ContentLength: int64(gzBuf.Len()),
				Body:          io.NopCloser(bytes.NewReader(gzBuf.Bytes())),
			}, nil
		}),
	}
	rustRes, err := InstallServerWithOptions(context.Background(), "rust", InstallOptions{
		RootDir:         root,
		HTTPClient:      client,
		RustAnalyzerURL: "https://mock.local/rust-analyzer.gz",
		GOOS:            "darwin",
		GOARCH:          "arm64",
	}, nil)
	if err != nil {
		t.Fatalf("rust install failed: %v", err)
	}
	if _, err := os.Stat(rustRes.BinaryPath); err != nil {
		t.Fatalf("expected rust-analyzer binary at %s: %v", rustRes.BinaryPath, err)
	}

	// Go: go install with GOBIN=<root>/bin
	goRes, err := InstallServerWithOptions(context.Background(), "go", InstallOptions{
		RootDir: root,
		GOOS:    "darwin",
		ResolveTool: func(name string) string {
			if name == "go" {
				return "/usr/local/go/bin/go"
			}
			return ""
		},
		Runner: func(ctx context.Context, dir string, env []string, name string, args ...string) ([]byte, error) {
			gobin := ""
			for _, kv := range env {
				if strings.HasPrefix(kv, "GOBIN=") {
					gobin = strings.TrimPrefix(kv, "GOBIN=")
				}
			}
			if gobin == "" {
				t.Fatalf("expected GOBIN set in env")
			}
			return []byte("ok"), writeExecutableFile(filepath.Join(gobin, "gopls"), []byte("#!/bin/sh\n"), 0o755)
		},
	}, nil)
	if err != nil {
		t.Fatalf("gopls install failed: %v", err)
	}
	if goRes.BinaryName != "gopls" {
		t.Fatalf("unexpected gopls result: %+v", goRes)
	}
}

func TestParseJavaMajorVersionAndArchiveTraversalGuard(t *testing.T) {
	cases := []struct {
		raw  string
		want int
	}{
		{`openjdk version "21.0.5" 2024-10-15 LTS`, 21},
		{`java version "17.0.10" 2024-01-16 LTS`, 17},
		{`java version "1.8.0_392"`, 8},
		{`openjdk 22.0.1 2024-04-16`, 22},
		{`not java output`, 0},
	}
	for _, tc := range cases {
		if got := parseJavaMajorVersion(tc.raw); got != tc.want {
			t.Errorf("parseJavaMajorVersion(%q) = %d, want %d", tc.raw, got, tc.want)
		}
	}

	// ZipSlip path traversal must be rejected.
	badTar := buildTestTarGz(t, map[string]string{"../../escape.txt": "pwn"})
	tmpFile := filepath.Join(t.TempDir(), "bad.tar.gz")
	if err := os.WriteFile(tmpFile, badTar, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := extractTarGz(tmpFile, filepath.Join(t.TempDir(), "out")); err == nil {
		t.Fatal("expected path traversal error from extractTarGz")
	}
}
