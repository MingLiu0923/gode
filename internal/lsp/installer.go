package lsp

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"time"
)

const (
	defaultJDTLSURL   = "https://download.eclipse.org/jdtls/snapshots/jdt-language-server-latest.tar.gz"
	jdtlsMinJavaMajor = 21
	maxArchiveBytes   = 600 << 20 // 600 MiB safety ceiling per extracted file
)

// InstallProgress reports live progress for an on-demand managed LSP install.
type InstallProgress struct {
	LanguageID string
	Stage      string  // "checking", "downloading", "extracting", "installing", "verifying", "done"
	Message    string  // human-readable live status
	Percent    float32 // 0..1 when known, <0 when indeterminate
}

// InstallResult summarizes a completed managed LSP installation.
type InstallResult struct {
	LanguageID  string
	BinaryName  string
	BinaryPath  string
	PackageDir  string
	RuntimeInfo string
}

// CommandRunner executes a subprocess during managed LSP installation.
// Exposed on InstallOptions so unit tests can mock npm/uv/python/go calls deterministically.
type CommandRunner func(ctx context.Context, dir string, env []string, name string, args ...string) ([]byte, error)

// InstallOptions allows overriding download URLs, HTTP client, managed root,
// or subprocess runner (mainly for unit tests and custom mirrors).
type InstallOptions struct {
	RootDir         string
	HTTPClient      *http.Client
	Runner          CommandRunner
	JDTLSURL        string
	JDKURL          string
	RustAnalyzerURL string
	JavaBinary      string // optional pre-resolved Java >=21 binary override
	SkipSystemJava  bool   // force downloading managed JDK even if host has Java (for tests)
	DisableNPM      bool
	DisablePython   bool
	DisableUV       bool
	GOOS            string
	GOARCH          string
	ResolveTool     func(name string) string
}

// InstallServer installs the built-in language server for langKey ("java",
// "typescript", "python", "rust", "go") into Gode's isolated ManagedRootDir().
func InstallServer(ctx context.Context, langKey string, onProgress func(InstallProgress)) (*InstallResult, error) {
	return InstallServerWithOptions(ctx, langKey, InstallOptions{}, onProgress)
}

// InstallServerWithOptions installs a built-in language server with customizable
// root directory, HTTP client, URLs, and command runner.
func InstallServerWithOptions(ctx context.Context, langKey string, opts InstallOptions, onProgress func(InstallProgress)) (*InstallResult, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	langKey = strings.ToLower(strings.TrimSpace(langKey))
	if opts.RootDir == "" {
		opts.RootDir = ManagedRootDir()
	}
	if opts.HTTPClient == nil {
		opts.HTTPClient = &http.Client{Timeout: 10 * time.Minute}
	}
	if opts.Runner == nil {
		opts.Runner = defaultCommandRunner
	}
	if opts.GOOS == "" {
		opts.GOOS = runtime.GOOS
	}
	if opts.GOARCH == "" {
		opts.GOARCH = runtime.GOARCH
	}
	if opts.ResolveTool == nil {
		opts.ResolveTool = ResolveBinary
	}

	report := func(stage, msg string, pct float32) {
		if onProgress != nil {
			onProgress(InstallProgress{
				LanguageID: langKey,
				Stage:      stage,
				Message:    msg,
				Percent:    pct,
			})
		}
	}

	if err := os.MkdirAll(filepath.Join(opts.RootDir, "bin"), 0o755); err != nil {
		return nil, fmt.Errorf("create managed bin dir: %w", err)
	}
	if err := os.MkdirAll(filepath.Join(opts.RootDir, "packages"), 0o755); err != nil {
		return nil, fmt.Errorf("create managed packages dir: %w", err)
	}

	switch langKey {
	case "java":
		return installManagedJDTLS(ctx, opts, report)
	case "typescript":
		return installManagedVTSLS(ctx, opts, report)
	case "python":
		return installManagedBasedpyright(ctx, opts, report)
	case "rust":
		return installManagedRustAnalyzer(ctx, opts, report)
	case "go":
		return installManagedGopls(ctx, opts, report)
	default:
		return nil, fmt.Errorf("语言 %q 暂不支持托管自动安装，请在下方手动配置自定义 LSP", langKey)
	}
}

// UninstallManagedServer removes a Gode-managed language server shim and package
// directory without touching any system-wide installation.
func UninstallManagedServer(langKey string) error {
	return UninstallManagedServerInRoot(langKey, ManagedRootDir())
}

// UninstallManagedServerInRoot removes a Gode-managed language server inside rootDir.
func UninstallManagedServerInRoot(langKey, rootDir string) error {
	langKey = strings.ToLower(strings.TrimSpace(langKey))
	spec, ok := PresetInstallSpec(langKey)
	if !ok {
		return fmt.Errorf("unsupported managed language %q", langKey)
	}
	if strings.TrimSpace(rootDir) == "" {
		rootDir = ManagedRootDir()
	}
	binDir := filepath.Join(rootDir, "bin")
	for _, suffix := range []string{"", ".exe", ".cmd", ".bat"} {
		_ = os.Remove(filepath.Join(binDir, spec.BinaryName+suffix))
	}
	pkgDir := filepath.Join(rootDir, "packages", langKey)
	if err := os.RemoveAll(pkgDir); err != nil {
		return fmt.Errorf("remove managed package dir: %w", err)
	}
	return nil
}

// --- Java (Eclipse JDT.LS + optional managed Eclipse Temurin JDK 21) ---

func installManagedJDTLS(ctx context.Context, opts InstallOptions, report func(string, string, float32)) (*InstallResult, error) {
	pkgRoot := filepath.Join(opts.RootDir, "packages", "java")
	if err := os.MkdirAll(pkgRoot, 0o755); err != nil {
		return nil, err
	}

	// 1. Ensure Java >= 21 runtime (reuse host/VS Code/JetBrains JDK if available,
	// otherwise auto-download Eclipse Temurin JDK 21 into packages/java/jdk).
	report("checking", "检测 Java 21+ 运行环境…", -1)
	javaBin := strings.TrimSpace(opts.JavaBinary)
	runtimeInfo := ""
	if javaBin != "" {
		runtimeInfo = "Java (custom)"
	} else if !opts.SkipSystemJava {
		if found, major := ResolveJavaRuntimeInRoot(jdtlsMinJavaMajor, opts.RootDir); found != "" {
			javaBin = found
			runtimeInfo = fmt.Sprintf("JDK %d", major)
		}
	}
	if javaBin == "" {
		jdkURL := strings.TrimSpace(opts.JDKURL)
		if jdkURL == "" {
			var err error
			jdkURL, err = adoptiumJDKURL(opts.GOOS, opts.GOARCH)
			if err != nil {
				return nil, err
			}
		}
		jdkDest := filepath.Join(pkgRoot, "jdk")
		jdkStage := uniqueStageDir(pkgRoot, "jdk")
		defer os.RemoveAll(jdkStage)

		tmpArc, err := downloadArchiveWithProgress(ctx, opts.HTTPClient, jdkURL, "Temurin JDK 21", func(msg string, pct float32) {
			report("downloading", msg, pct*0.55)
		})
		if err != nil {
			return nil, fmt.Errorf("下载 Temurin JDK 21 失败: %w", err)
		}
		defer os.Remove(tmpArc)

		report("extracting", "正在解压 Temurin JDK 21…", 0.58)
		if err := extractArchiveAuto(tmpArc, jdkURL, jdkStage); err != nil {
			return nil, fmt.Errorf("解压 Temurin JDK 21 失败: %w", err)
		}
		if err := atomicReplaceDir(jdkStage, jdkDest); err != nil {
			return nil, fmt.Errorf("安装 Temurin JDK 21 失败: %w", err)
		}
		javaBin = findJavaBinaryUnder(jdkDest, opts.GOOS)
		if javaBin == "" {
			return nil, errors.New("解压后的 Temurin JDK 21 中未找到 java 可执行文件")
		}
		runtimeInfo = "Temurin JDK 21 (托管)"
	}

	// 2. Download & extract Eclipse JDT.LS into packages/java/jdtls.
	jdtlsURL := strings.TrimSpace(opts.JDTLSURL)
	if jdtlsURL == "" {
		jdtlsURL = defaultJDTLSURL
	}
	jdtlsDest := filepath.Join(pkgRoot, "jdtls")
	jdtlsStage := uniqueStageDir(pkgRoot, "jdtls")
	defer os.RemoveAll(jdtlsStage)

	tmpJDT, err := downloadArchiveWithProgress(ctx, opts.HTTPClient, jdtlsURL, "Eclipse jdtls", func(msg string, pct float32) {
		report("downloading", msg, 0.60+pct*0.30)
	})
	if err != nil {
		return nil, fmt.Errorf("下载 Eclipse jdtls 失败: %w", err)
	}
	defer os.Remove(tmpJDT)

	report("extracting", "正在解压 Eclipse jdtls…", 0.92)
	if err := extractArchiveAuto(tmpJDT, jdtlsURL, jdtlsStage); err != nil {
		return nil, fmt.Errorf("解压 Eclipse jdtls 失败: %w", err)
	}
	if err := atomicReplaceDir(jdtlsStage, jdtlsDest); err != nil {
		return nil, fmt.Errorf("安装 Eclipse jdtls 失败: %w", err)
	}

	launcherJar, configDir, err := locateJDTLSAssets(jdtlsDest, opts.GOOS, opts.GOARCH)
	if err != nil {
		return nil, err
	}

	// 3. Write self-contained managed launcher shim `<root>/bin/jdtls` (.cmd on Windows).
	report("verifying", "生成 jdtls 启动器…", 0.96)
	shimPath, err := writeJDTLSShim(filepath.Join(opts.RootDir, "bin"), javaBin, launcherJar, configDir, opts.GOOS)
	if err != nil {
		return nil, fmt.Errorf("写入 jdtls 启动脚本失败: %w", err)
	}

	report("done", "Java 语言服务器 (jdtls) 已安装就绪", 1)
	return &InstallResult{
		LanguageID:  "java",
		BinaryName:  "jdtls",
		BinaryPath:  shimPath,
		PackageDir:  pkgRoot,
		RuntimeInfo: runtimeInfo,
	}, nil
}

func locateJDTLSAssets(jdtlsDir, goos, goarch string) (launcherJar, configDir string, err error) {
	matches, _ := filepath.Glob(filepath.Join(jdtlsDir, "plugins", "org.eclipse.equinox.launcher_*.jar"))
	sort.Strings(matches)
	if len(matches) == 0 {
		return "", "", errors.New("jdtls 安装包缺少 plugins/org.eclipse.equinox.launcher_*.jar")
	}
	launcherJar = matches[len(matches)-1]

	var candidates []string
	switch goos {
	case "darwin":
		if goarch == "arm64" {
			candidates = []string{"config_mac_arm", "config_mac"}
		} else {
			candidates = []string{"config_mac", "config_mac_arm"}
		}
	case "windows":
		candidates = []string{"config_win"}
	default:
		if goarch == "arm64" {
			candidates = []string{"config_linux_arm", "config_linux"}
		} else {
			candidates = []string{"config_linux", "config_linux_arm"}
		}
	}
	for _, name := range candidates {
		dir := filepath.Join(jdtlsDir, name)
		if info, statErr := os.Stat(dir); statErr == nil && info.IsDir() {
			configDir = dir
			break
		}
	}
	if configDir == "" {
		return "", "", fmt.Errorf("jdtls 安装包缺少平台配置目录 (%s)", strings.Join(candidates, "/"))
	}
	return launcherJar, configDir, nil
}

func writeJDTLSShim(binDir, javaBin, launcherJar, configDir, goos string) (string, error) {
	javaHome := javaHomeFromBinary(javaBin)
	if goos == "windows" {
		shimPath := filepath.Join(binDir, "jdtls.cmd")
		var sb strings.Builder
		sb.WriteString("@echo off\r\n")
		if javaHome != "" {
			fmt.Fprintf(&sb, "set \"JAVA_HOME=%s\"\r\n", javaHome)
		}
		fmt.Fprintf(&sb, "\"%s\" -Declipse.application=org.eclipse.jdt.ls.core.id1 -Dosgi.bundles.defaultStartLevel=4 -Declipse.product=org.eclipse.jdt.ls.core.product -Dlog.level=ALL -Xmx1G --add-modules=ALL-SYSTEM --add-opens java.base/java.util=ALL-UNNAMED --add-opens java.base/java.lang=ALL-UNNAMED -jar \"%s\" -configuration \"%s\" %%*\r\n",
			javaBin, launcherJar, configDir)
		return shimPath, writeExecutableFile(shimPath, []byte(sb.String()), 0o755)
	}
	shimPath := filepath.Join(binDir, "jdtls")
	var sb strings.Builder
	sb.WriteString("#!/bin/sh\n")
	if javaHome != "" {
		fmt.Fprintf(&sb, "export JAVA_HOME=%s\n", shellQuote(javaHome))
	}
	fmt.Fprintf(&sb, "export PATH=%s:\"$PATH\"\n", shellQuote(filepath.Dir(javaBin)))
	fmt.Fprintf(&sb, "exec %s -Declipse.application=org.eclipse.jdt.ls.core.id1 -Dosgi.bundles.defaultStartLevel=4 -Declipse.product=org.eclipse.jdt.ls.core.product -Dlog.level=ALL -Xmx1G --add-modules=ALL-SYSTEM --add-opens java.base/java.util=ALL-UNNAMED --add-opens java.base/java.lang=ALL-UNNAMED -jar %s -configuration %s \"$@\"\n",
		shellQuote(javaBin), shellQuote(launcherJar), shellQuote(configDir))
	return shimPath, writeExecutableFile(shimPath, []byte(sb.String()), 0o755)
}

func adoptiumJDKURL(goos, goarch string) (string, error) {
	var osPart, archPart string
	switch goos {
	case "darwin":
		osPart = "mac"
	case "linux":
		osPart = "linux"
	case "windows":
		osPart = "windows"
	default:
		return "", fmt.Errorf("暂不支持在 %s 上自动下载 Temurin JDK 21，请手动安装 JDK 21+", goos)
	}
	switch goarch {
	case "arm64":
		archPart = "aarch64"
	case "amd64":
		archPart = "x64"
	default:
		return "", fmt.Errorf("暂不支持在架构 %s 上自动下载 Temurin JDK 21，请手动安装 JDK 21+", goarch)
	}
	return fmt.Sprintf("https://api.adoptium.net/v3/binary/latest/21/ga/%s/%s/jdk/hotspot/normal/eclipse", osPart, archPart), nil
}

// --- TypeScript / JavaScript (@vtsls/language-server) ---

func installManagedVTSLS(ctx context.Context, opts InstallOptions, report func(string, string, float32)) (*InstallResult, error) {
	report("checking", "检测 npm / Node.js 环境…", -1)
	npmBin := ""
	if !opts.DisableNPM {
		npmBin = opts.ResolveTool("npm")
	}
	if npmBin == "" {
		return nil, errors.New("未检测到 npm（Node.js），请先安装 Node.js 18+ 后再一键安装 vtsls")
	}
	nodeBin := opts.ResolveTool("node")

	pkgRoot := filepath.Join(opts.RootDir, "packages", "typescript")
	stageDir := uniqueStageDir(filepath.Join(opts.RootDir, "packages"), "typescript")
	defer os.RemoveAll(stageDir)
	if err := os.MkdirAll(stageDir, 0o755); err != nil {
		return nil, err
	}

	env := os.Environ()
	env = ensureEnvPathDir(env, filepath.Dir(npmBin))
	if nodeBin != "" {
		env = ensureEnvPathDir(env, filepath.Dir(nodeBin))
	}

	report("installing", "正在通过 npm 安装 @vtsls/language-server…", -1)
	out, err := opts.Runner(ctx, stageDir, env, npmBin,
		"install", "--prefix", stageDir, "--no-audit", "--no-fund",
		"@vtsls/language-server", "typescript")
	if err != nil {
		return nil, fmt.Errorf("npm 安装 vtsls 失败: %w%s", err, formatCmdOutputTail(out))
	}

	if err := atomicReplaceDir(stageDir, pkgRoot); err != nil {
		return nil, fmt.Errorf("安装 vtsls 目录失败: %w", err)
	}

	targetBin := findInstalledBin(filepath.Join(pkgRoot, "node_modules", ".bin"), "vtsls", opts.GOOS)
	if targetBin == "" {
		return nil, errors.New("npm 安装完成但未找到 node_modules/.bin/vtsls")
	}

	var extraPathDirs []string
	if nodeBin != "" {
		extraPathDirs = append(extraPathDirs, filepath.Dir(nodeBin))
	}
	extraPathDirs = append(extraPathDirs, filepath.Dir(npmBin))

	report("verifying", "生成 vtsls 启动器…", 0.95)
	shimPath, err := writeWrapperShim(filepath.Join(opts.RootDir, "bin"), "vtsls", targetBin, extraPathDirs, opts.GOOS)
	if err != nil {
		return nil, fmt.Errorf("写入 vtsls 启动脚本失败: %w", err)
	}

	report("done", "TypeScript 语言服务器 (vtsls) 已安装就绪", 1)
	return &InstallResult{
		LanguageID:  "typescript",
		BinaryName:  "vtsls",
		BinaryPath:  shimPath,
		PackageDir:  pkgRoot,
		RuntimeInfo: "npm",
	}, nil
}

// --- Python (basedpyright-langserver via uv -> python3 venv -> npm) ---

func installManagedBasedpyright(ctx context.Context, opts InstallOptions, report func(string, string, float32)) (*InstallResult, error) {
	report("checking", "检测 Python / uv / npm 运行环境…", -1)
	pkgRoot := filepath.Join(opts.RootDir, "packages", "python")
	stageDir := uniqueStageDir(filepath.Join(opts.RootDir, "packages"), "python")
	defer os.RemoveAll(stageDir)
	if err := os.MkdirAll(stageDir, 0o755); err != nil {
		return nil, err
	}

	uvBin := ""
	if !opts.DisableUV {
		uvBin = opts.ResolveTool("uv")
	}
	pyBin := ""
	if !opts.DisablePython {
		pyBin = opts.ResolveTool("python3")
		if pyBin == "" {
			pyBin = opts.ResolveTool("python")
		}
	}
	npmBin := ""
	if !opts.DisableNPM {
		npmBin = opts.ResolveTool("npm")
	}

	var (
		targetRel     string
		extraPathDirs []string
		runtimeInfo   string
		installErrs   []string
	)

	// Strategy 1: uv (fastest isolated venv + basedpyright PyPI wheel)
	if uvBin != "" {
		venvDir := filepath.Join(stageDir, "venv")
		env := ensureEnvPathDir(os.Environ(), filepath.Dir(uvBin))
		report("installing", "正在通过 uv 创建隔离环境并安装 basedpyright…", -1)
		if out, err := opts.Runner(ctx, stageDir, env, uvBin, "venv", venvDir); err != nil {
			installErrs = append(installErrs, fmt.Sprintf("uv venv: %v%s", err, formatCmdOutputTail(out)))
		} else {
			venvPy := venvExecutable(venvDir, "python", opts.GOOS)
			if out, err := opts.Runner(ctx, stageDir, env, uvBin, "pip", "install", "--python", venvPy, "basedpyright"); err != nil {
				installErrs = append(installErrs, fmt.Sprintf("uv pip install: %v%s", err, formatCmdOutputTail(out)))
			} else if bin := findInstalledBin(venvBinDir(venvDir, opts.GOOS), "basedpyright-langserver", opts.GOOS); bin != "" {
				if rel, err := filepath.Rel(stageDir, bin); err == nil {
					targetRel = rel
					runtimeInfo = "uv venv"
				}
			}
		}
	}

	// Strategy 2: python3 -m venv + pip install basedpyright
	if targetRel == "" && pyBin != "" {
		_ = os.RemoveAll(filepath.Join(stageDir, "venv"))
		venvDir := filepath.Join(stageDir, "venv")
		env := ensureEnvPathDir(os.Environ(), filepath.Dir(pyBin))
		report("installing", "正在通过 python venv 安装 basedpyright…", -1)
		if out, err := opts.Runner(ctx, stageDir, env, pyBin, "-m", "venv", venvDir); err != nil {
			installErrs = append(installErrs, fmt.Sprintf("python -m venv: %v%s", err, formatCmdOutputTail(out)))
		} else {
			venvPy := venvExecutable(venvDir, "python", opts.GOOS)
			if out, err := opts.Runner(ctx, stageDir, env, venvPy, "-m", "pip", "install", "--disable-pip-version-check", "basedpyright"); err != nil {
				installErrs = append(installErrs, fmt.Sprintf("pip install: %v%s", err, formatCmdOutputTail(out)))
			} else if bin := findInstalledBin(venvBinDir(venvDir, opts.GOOS), "basedpyright-langserver", opts.GOOS); bin != "" {
				if rel, err := filepath.Rel(stageDir, bin); err == nil {
					targetRel = rel
					runtimeInfo = "python venv"
				}
			}
		}
	}

	// Strategy 3: npm install --prefix <stage> basedpyright
	if targetRel == "" && npmBin != "" {
		nodeBin := opts.ResolveTool("node")
		env := ensureEnvPathDir(os.Environ(), filepath.Dir(npmBin))
		if nodeBin != "" {
			env = ensureEnvPathDir(env, filepath.Dir(nodeBin))
			extraPathDirs = append(extraPathDirs, filepath.Dir(nodeBin))
		}
		extraPathDirs = append(extraPathDirs, filepath.Dir(npmBin))
		report("installing", "正在通过 npm 安装 basedpyright…", -1)
		if out, err := opts.Runner(ctx, stageDir, env, npmBin, "install", "--prefix", stageDir, "--no-audit", "--no-fund", "basedpyright"); err != nil {
			installErrs = append(installErrs, fmt.Sprintf("npm install: %v%s", err, formatCmdOutputTail(out)))
		} else if bin := findInstalledBin(filepath.Join(stageDir, "node_modules", ".bin"), "basedpyright-langserver", opts.GOOS); bin != "" {
			if rel, err := filepath.Rel(stageDir, bin); err == nil {
				targetRel = rel
				runtimeInfo = "npm"
			}
		}
	}

	if targetRel == "" {
		if uvBin == "" && pyBin == "" && npmBin == "" {
			return nil, errors.New("未检测到 uv、python3 或 npm，请先安装 Python 3 或 Node.js 后再一键安装 basedpyright")
		}
		return nil, fmt.Errorf("安装 basedpyright 失败: %s", strings.Join(installErrs, "; "))
	}

	if err := atomicReplaceDir(stageDir, pkgRoot); err != nil {
		return nil, fmt.Errorf("安装 basedpyright 目录失败: %w", err)
	}
	targetBin := filepath.Join(pkgRoot, targetRel)
	extraPathDirs = append([]string{filepath.Dir(targetBin)}, extraPathDirs...)

	report("verifying", "生成 basedpyright 启动器…", 0.95)
	shimPath, err := writeWrapperShim(filepath.Join(opts.RootDir, "bin"), "basedpyright-langserver", targetBin, extraPathDirs, opts.GOOS)
	if err != nil {
		return nil, fmt.Errorf("写入 basedpyright 启动脚本失败: %w", err)
	}

	report("done", "Python 语言服务器 (basedpyright) 已安装就绪", 1)
	return &InstallResult{
		LanguageID:  "python",
		BinaryName:  "basedpyright-langserver",
		BinaryPath:  shimPath,
		PackageDir:  pkgRoot,
		RuntimeInfo: runtimeInfo,
	}, nil
}

// --- Rust (rust-analyzer prebuilt GitHub release) ---

func installManagedRustAnalyzer(ctx context.Context, opts InstallOptions, report func(string, string, float32)) (*InstallResult, error) {
	dlURL := strings.TrimSpace(opts.RustAnalyzerURL)
	if dlURL == "" {
		var err error
		dlURL, err = rustAnalyzerReleaseURL(opts.GOOS, opts.GOARCH)
		if err != nil {
			return nil, err
		}
	}
	tmpArc, err := downloadArchiveWithProgress(ctx, opts.HTTPClient, dlURL, "rust-analyzer", func(msg string, pct float32) {
		report("downloading", msg, pct*0.85)
	})
	if err != nil {
		return nil, fmt.Errorf("下载 rust-analyzer 失败: %w", err)
	}
	defer os.Remove(tmpArc)

	binName := "rust-analyzer"
	if opts.GOOS == "windows" {
		binName = "rust-analyzer.exe"
	}
	destPath := filepath.Join(opts.RootDir, "bin", binName)
	report("extracting", "正在解压 rust-analyzer…", 0.90)

	if strings.HasSuffix(strings.ToLower(dlURL), ".zip") {
		stageDir := uniqueStageDir(filepath.Join(opts.RootDir, "packages"), "rust")
		defer os.RemoveAll(stageDir)
		if err := extractZip(tmpArc, stageDir); err != nil {
			return nil, fmt.Errorf("解压 rust-analyzer 失败: %w", err)
		}
		srcBin := findFileNamed(stageDir, binName)
		if srcBin == "" {
			return nil, fmt.Errorf("压缩包中未找到 %s", binName)
		}
		raw, err := os.ReadFile(srcBin)
		if err != nil {
			return nil, err
		}
		if err := writeExecutableFile(destPath, raw, 0o755); err != nil {
			return nil, err
		}
	} else {
		if err := decompressGzipFile(tmpArc, destPath); err != nil {
			return nil, fmt.Errorf("解压 rust-analyzer 失败: %w", err)
		}
	}

	report("done", "Rust 语言服务器 (rust-analyzer) 已安装就绪", 1)
	return &InstallResult{
		LanguageID:  "rust",
		BinaryName:  "rust-analyzer",
		BinaryPath:  destPath,
		PackageDir:  filepath.Join(opts.RootDir, "packages", "rust"),
		RuntimeInfo: "GitHub Releases",
	}, nil
}

func rustAnalyzerReleaseURL(goos, goarch string) (string, error) {
	switch goos + "/" + goarch {
	case "darwin/arm64":
		return "https://github.com/rust-lang/rust-analyzer/releases/latest/download/rust-analyzer-aarch64-apple-darwin.gz", nil
	case "darwin/amd64":
		return "https://github.com/rust-lang/rust-analyzer/releases/latest/download/rust-analyzer-x86_64-apple-darwin.gz", nil
	case "linux/amd64":
		return "https://github.com/rust-lang/rust-analyzer/releases/latest/download/rust-analyzer-x86_64-unknown-linux-gnu.gz", nil
	case "linux/arm64":
		return "https://github.com/rust-lang/rust-analyzer/releases/latest/download/rust-analyzer-aarch64-unknown-linux-gnu.gz", nil
	case "windows/amd64":
		return "https://github.com/rust-lang/rust-analyzer/releases/latest/download/rust-analyzer-x86_64-pc-windows-msvc.zip", nil
	case "windows/arm64":
		return "https://github.com/rust-lang/rust-analyzer/releases/latest/download/rust-analyzer-aarch64-pc-windows-msvc.zip", nil
	default:
		return "", fmt.Errorf("暂不支持在 %s/%s 上自动下载 rust-analyzer", goos, goarch)
	}
}

// --- Go (gopls via `GOBIN=<root>/bin go install`) ---

func installManagedGopls(ctx context.Context, opts InstallOptions, report func(string, string, float32)) (*InstallResult, error) {
	report("checking", "检测 Go 工具链…", -1)
	goBin := opts.ResolveTool("go")
	if goBin == "" {
		return nil, errors.New("未检测到 go 工具链，请先安装 Go 后再一键安装 gopls")
	}
	binDir := filepath.Join(opts.RootDir, "bin")
	env := ensureEnvPathDir(os.Environ(), filepath.Dir(goBin))
	env = appendOrReplaceEnv(env, "GOBIN", binDir)

	report("installing", "正在通过 go install 安装 gopls@latest…", -1)
	out, err := opts.Runner(ctx, opts.RootDir, env, goBin, "install", "golang.org/x/tools/gopls@latest")
	if err != nil {
		return nil, fmt.Errorf("go install gopls 失败: %w%s", err, formatCmdOutputTail(out))
	}
	destPath := findInstalledBin(binDir, "gopls", opts.GOOS)
	if destPath == "" {
		return nil, errors.New("go install 完成但托管目录中未找到 gopls")
	}

	report("done", "Go 语言服务器 (gopls) 已安装就绪", 1)
	return &InstallResult{
		LanguageID:  "go",
		BinaryName:  "gopls",
		BinaryPath:  destPath,
		PackageDir:  binDir,
		RuntimeInfo: "go install",
	}, nil
}

// --- Java Runtime Discovery ---

// ResolveJavaRuntime searches Gode's managed JDK directory, JAVA_HOME, PATH,
// macOS/Linux/Homebrew/SDKMAN/JetBrains/VS Code JDK locations and returns the
// first `java` binary whose major version is >= minMajor.
func ResolveJavaRuntime(minMajor int) (string, int) {
	return ResolveJavaRuntimeInRoot(minMajor, ManagedRootDir())
}

// ResolveJavaRuntimeInRoot searches managedRoot first, then host JDK locations.
func ResolveJavaRuntimeInRoot(minMajor int, managedRoot string) (string, int) {
	var candidates []string
	addIfExists := func(p string) {
		p = strings.TrimSpace(p)
		if p == "" {
			return
		}
		if info, err := os.Stat(p); err == nil && !info.IsDir() {
			candidates = append(candidates, p)
		}
	}

	// 1. Gode managed JDK (highest priority)
	if managedRoot != "" {
		if p := findJavaBinaryUnder(filepath.Join(managedRoot, "packages", "java", "jdk"), runtime.GOOS); p != "" {
			addIfExists(p)
		}
	}

	javaExe := "java"
	if runtime.GOOS == "windows" {
		javaExe = "java.exe"
	}

	// 2. JAVA_HOME & PATH
	if jh := strings.TrimSpace(os.Getenv("JAVA_HOME")); jh != "" {
		addIfExists(filepath.Join(jh, "bin", javaExe))
	}
	if p, err := exec.LookPath("java"); err == nil {
		addIfExists(p)
	}

	// 3. Common macOS / Linux / SDKMAN / VS Code / Cursor / JetBrains JDK locations
	home, _ := os.UserHomeDir()
	var globs []string
	switch runtime.GOOS {
	case "darwin":
		globs = append(globs,
			"/Library/Java/JavaVirtualMachines/*/Contents/Home/bin/java",
			"/opt/homebrew/opt/openjdk*/bin/java",
			"/opt/homebrew/opt/openjdk*/libexec/openjdk.jdk/Contents/Home/bin/java",
			"/usr/local/opt/openjdk*/bin/java",
		)
		if home != "" {
			globs = append(globs,
				filepath.Join(home, "Library", "Java", "JavaVirtualMachines", "*", "Contents", "Home", "bin", "java"),
				filepath.Join(home, "Library", "Application Support", "JetBrains", "*", "jbr", "Contents", "Home", "bin", "java"),
			)
		}
	case "linux":
		globs = append(globs, "/usr/lib/jvm/*/bin/java")
	}
	if home != "" {
		globs = append(globs,
			filepath.Join(home, ".sdkman", "candidates", "java", "*", "bin", javaExe),
			filepath.Join(home, ".vscode", "extensions", "redhat.java-*", "jre", "*", "bin", javaExe),
			filepath.Join(home, ".cursor", "extensions", "redhat.java-*", "jre", "*", "bin", javaExe),
		)
	}
	for _, g := range globs {
		if matches, err := filepath.Glob(g); err == nil {
			sort.Sort(sort.Reverse(sort.StringSlice(matches)))
			for _, m := range matches {
				addIfExists(m)
			}
		}
	}

	seen := make(map[string]bool, len(candidates))
	for _, bin := range candidates {
		clean := filepath.Clean(bin)
		if seen[clean] {
			continue
		}
		seen[clean] = true
		if major := probeJavaMajorVersion(clean); major >= minMajor {
			return clean, major
		}
	}
	return "", 0
}

func probeJavaMajorVersion(javaBin string) int {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, javaBin, "-version").CombinedOutput()
	if err != nil && len(out) == 0 {
		return 0
	}
	return parseJavaMajorVersion(string(out))
}

var javaVersionRe = regexp.MustCompile(`(?i)(?:version\s+"|openjdk\s+)(\d+)(?:\.(\d+))?`)

func parseJavaMajorVersion(output string) int {
	m := javaVersionRe.FindStringSubmatch(output)
	if len(m) < 2 {
		return 0
	}
	major, err := strconv.Atoi(m[1])
	if err != nil {
		return 0
	}
	if major == 1 && len(m) >= 3 && m[2] != "" {
		if legacy, err := strconv.Atoi(m[2]); err == nil {
			return legacy
		}
	}
	return major
}

func findJavaBinaryUnder(root, goos string) string {
	exe := "java"
	if goos == "windows" {
		exe = "java.exe"
	}
	direct := []string{
		filepath.Join(root, "bin", exe),
		filepath.Join(root, "Contents", "Home", "bin", exe),
	}
	for _, p := range direct {
		if info, err := os.Stat(p); err == nil && !info.IsDir() {
			return p
		}
	}
	// Check one nested top-level directory (e.g. jdk-21.0.5+11/Contents/Home/bin/java).
	entries, err := os.ReadDir(root)
	if err != nil {
		return ""
	}
	for _, ent := range entries {
		if !ent.IsDir() {
			continue
		}
		sub := filepath.Join(root, ent.Name())
		for _, rel := range []string{filepath.Join("bin", exe), filepath.Join("Contents", "Home", "bin", exe)} {
			p := filepath.Join(sub, rel)
			if info, err := os.Stat(p); err == nil && !info.IsDir() {
				return p
			}
		}
	}
	return ""
}

func javaHomeFromBinary(javaBin string) string {
	binDir := filepath.Dir(filepath.Clean(javaBin))
	if strings.EqualFold(filepath.Base(binDir), "bin") {
		return filepath.Dir(binDir)
	}
	return ""
}

// --- Shared Download, Archive Extraction & Shim Helpers ---

func defaultCommandRunner(ctx context.Context, dir string, env []string, name string, args ...string) ([]byte, error) {
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Dir = dir
	cmd.Env = env
	return cmd.CombinedOutput()
}

func downloadArchiveWithProgress(ctx context.Context, client *http.Client, rawURL, label string, onProgress func(msg string, pct float32)) (string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return "", err
	}
	req.Header.Set("User-Agent", "gode-lsp-installer/1.0")
	resp, err := client.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return "", fmt.Errorf("HTTP %d (%s)", resp.StatusCode, resp.Status)
	}

	tmp, err := os.CreateTemp("", "gode-lsp-dl-*")
	if err != nil {
		return "", err
	}
	tmpPath := tmp.Name()
	cleanup := true
	defer func() {
		_ = tmp.Close()
		if cleanup {
			_ = os.Remove(tmpPath)
		}
	}()

	total := resp.ContentLength
	var done int64
	buf := make([]byte, 64*1024)
	lastTick := time.Time{}

	for {
		n, rerr := resp.Body.Read(buf)
		if n > 0 {
			if _, werr := tmp.Write(buf[:n]); werr != nil {
				return "", werr
			}
			done += int64(n)
			if onProgress != nil && (lastTick.IsZero() || time.Since(lastTick) >= 120*time.Millisecond) {
				lastTick = time.Now()
				if total > 0 {
					pct := float32(done) / float32(total)
					if pct > 1 {
						pct = 1
					}
					onProgress(fmt.Sprintf("正在下载 %s (%.1f / %.1f MB · %d%%)",
						label, float64(done)/(1024*1024), float64(total)/(1024*1024), int(pct*100)), pct)
				} else {
					onProgress(fmt.Sprintf("正在下载 %s (%.1f MB)…", label, float64(done)/(1024*1024)), -1)
				}
			}
		}
		if rerr != nil {
			if errors.Is(rerr, io.EOF) {
				break
			}
			return "", rerr
		}
	}
	if err := tmp.Close(); err != nil {
		return "", err
	}
	cleanup = false
	if onProgress != nil {
		onProgress(fmt.Sprintf("已下载 %s (%.1f MB)", label, float64(done)/(1024*1024)), 1)
	}
	return tmpPath, nil
}

func extractArchiveAuto(archivePath, sourceURL, destDir string) error {
	// Detect ZIP magic header ("PK\x03\x04") so redirect URLs (like Adoptium API)
	// work regardless of URL file extension.
	f, err := os.Open(archivePath)
	if err != nil {
		return err
	}
	var hdr [4]byte
	n, _ := io.ReadFull(f, hdr[:])
	_ = f.Close()
	if n >= 2 && hdr[0] == 'P' && hdr[1] == 'K' {
		return extractZip(archivePath, destDir)
	}
	if n >= 2 && hdr[0] == 0x1f && hdr[1] == 0x8b {
		return extractTarGz(archivePath, destDir)
	}
	if strings.HasSuffix(strings.ToLower(sourceURL), ".zip") {
		return extractZip(archivePath, destDir)
	}
	return extractTarGz(archivePath, destDir)
}

func extractTarGz(archivePath, destDir string) error {
	f, err := os.Open(archivePath)
	if err != nil {
		return err
	}
	defer f.Close()
	gz, err := gzip.NewReader(f)
	if err != nil {
		return err
	}
	defer gz.Close()

	if err := os.MkdirAll(destDir, 0o755); err != nil {
		return err
	}
	tr := tar.NewReader(gz)
	for {
		hdr, err := tr.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return err
		}
		target, err := safeJoinUnder(destDir, hdr.Name)
		if err != nil {
			return err
		}
		switch hdr.Typeflag {
		case tar.TypeDir:
			if err := os.MkdirAll(target, 0o755); err != nil {
				return err
			}
		case tar.TypeReg, tar.TypeRegA:
			if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
				return err
			}
			mode := os.FileMode(hdr.Mode) & 0o777
			if mode == 0 {
				mode = 0o644
			}
			out, err := os.OpenFile(target, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, mode)
			if err != nil {
				return err
			}
			_, copyErr := io.Copy(out, io.LimitReader(tr, maxArchiveBytes))
			closeErr := out.Close()
			if copyErr != nil {
				return copyErr
			}
			if closeErr != nil {
				return closeErr
			}
		case tar.TypeSymlink:
			if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
				return err
			}
			if filepath.IsAbs(hdr.Linkname) {
				continue
			}
			if _, err := safeJoinUnder(destDir, filepath.Join(filepath.Dir(hdr.Name), hdr.Linkname)); err != nil {
				continue
			}
			_ = os.Remove(target)
			_ = os.Symlink(hdr.Linkname, target)
		}
	}
	return nil
}

func extractZip(archivePath, destDir string) error {
	zr, err := zip.OpenReader(archivePath)
	if err != nil {
		return err
	}
	defer zr.Close()

	if err := os.MkdirAll(destDir, 0o755); err != nil {
		return err
	}
	for _, zf := range zr.File {
		target, err := safeJoinUnder(destDir, zf.Name)
		if err != nil {
			return err
		}
		if zf.FileInfo().IsDir() {
			if err := os.MkdirAll(target, 0o755); err != nil {
				return err
			}
			continue
		}
		if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
			return err
		}
		rc, err := zf.Open()
		if err != nil {
			return err
		}
		mode := zf.Mode() & 0o777
		if mode == 0 {
			mode = 0o644
		}
		out, err := os.OpenFile(target, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, mode)
		if err != nil {
			_ = rc.Close()
			return err
		}
		_, copyErr := io.Copy(out, io.LimitReader(rc, maxArchiveBytes))
		closeErr := out.Close()
		_ = rc.Close()
		if copyErr != nil {
			return copyErr
		}
		if closeErr != nil {
			return closeErr
		}
	}
	return nil
}

func decompressGzipFile(gzPath, destPath string) error {
	f, err := os.Open(gzPath)
	if err != nil {
		return err
	}
	defer f.Close()
	gz, err := gzip.NewReader(f)
	if err != nil {
		return err
	}
	defer gz.Close()

	if err := os.MkdirAll(filepath.Dir(destPath), 0o755); err != nil {
		return err
	}
	tmpPath := destPath + ".tmp"
	out, err := os.OpenFile(tmpPath, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o755)
	if err != nil {
		return err
	}
	_, copyErr := io.Copy(out, io.LimitReader(gz, maxArchiveBytes))
	closeErr := out.Close()
	if copyErr != nil {
		_ = os.Remove(tmpPath)
		return copyErr
	}
	if closeErr != nil {
		_ = os.Remove(tmpPath)
		return closeErr
	}
	_ = os.Chmod(tmpPath, 0o755)
	return os.Rename(tmpPath, destPath)
}

func safeJoinUnder(baseDir, name string) (string, error) {
	cleanBase := filepath.Clean(baseDir)
	joined := filepath.Clean(filepath.Join(cleanBase, filepath.FromSlash(name)))
	rel, err := filepath.Rel(cleanBase, joined)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return "", fmt.Errorf("archive entry escapes destination: %q", name)
	}
	return joined, nil
}

func atomicReplaceDir(stageDir, destDir string) error {
	backup := destDir + ".old-" + randomHex(4)
	hadDest := false
	if _, err := os.Stat(destDir); err == nil {
		hadDest = true
		if err := os.Rename(destDir, backup); err != nil {
			if rmErr := os.RemoveAll(destDir); rmErr != nil {
				return err
			}
			hadDest = false
		}
	}
	if err := os.Rename(stageDir, destDir); err != nil {
		if hadDest {
			_ = os.Rename(backup, destDir)
		}
		return err
	}
	if hadDest {
		_ = os.RemoveAll(backup)
	}
	return nil
}

func uniqueStageDir(parent, prefix string) string {
	return filepath.Join(parent, "."+prefix+"-stage-"+randomHex(6))
}

func randomHex(nBytes int) string {
	b := make([]byte, nBytes)
	if _, err := rand.Read(b); err != nil {
		return strconv.FormatInt(time.Now().UnixNano(), 16)
	}
	return hex.EncodeToString(b)
}

func writeWrapperShim(binDir, name, targetBin string, extraPathDirs []string, goos string) (string, error) {
	if goos == "windows" {
		shimPath := filepath.Join(binDir, name+".cmd")
		var sb strings.Builder
		sb.WriteString("@echo off\r\n")
		for _, d := range extraPathDirs {
			if strings.TrimSpace(d) != "" {
				fmt.Fprintf(&sb, "set \"PATH=%s;%%PATH%%\"\r\n", d)
			}
		}
		fmt.Fprintf(&sb, "\"%s\" %%*\r\n", targetBin)
		return shimPath, writeExecutableFile(shimPath, []byte(sb.String()), 0o755)
	}
	shimPath := filepath.Join(binDir, name)
	var sb strings.Builder
	sb.WriteString("#!/bin/sh\n")
	if len(extraPathDirs) > 0 {
		var parts []string
		seen := make(map[string]bool)
		for _, d := range extraPathDirs {
			d = strings.TrimSpace(d)
			if d != "" && !seen[d] {
				seen[d] = true
				parts = append(parts, shellQuote(d))
			}
		}
		if len(parts) > 0 {
			fmt.Fprintf(&sb, "export PATH=%s:\"$PATH\"\n", strings.Join(parts, ":"))
		}
	}
	fmt.Fprintf(&sb, "exec %s \"$@\"\n", shellQuote(targetBin))
	return shimPath, writeExecutableFile(shimPath, []byte(sb.String()), 0o755)
}

func writeExecutableFile(path string, data []byte, mode os.FileMode) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	tmp := path + ".tmp-" + randomHex(4)
	if err := os.WriteFile(tmp, data, mode); err != nil {
		return err
	}
	_ = os.Chmod(tmp, mode)
	if err := os.Rename(tmp, path); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	return nil
}

func shellQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

func venvBinDir(venvDir, goos string) string {
	if goos == "windows" {
		return filepath.Join(venvDir, "Scripts")
	}
	return filepath.Join(venvDir, "bin")
}

func venvExecutable(venvDir, name, goos string) string {
	dir := venvBinDir(venvDir, goos)
	if goos == "windows" {
		return filepath.Join(dir, name+".exe")
	}
	return filepath.Join(dir, name)
}

func findInstalledBin(dir, name, goos string) string {
	names := []string{name}
	if goos == "windows" {
		names = []string{name + ".exe", name + ".cmd", name + ".bat", name}
	}
	for _, n := range names {
		p := filepath.Join(dir, n)
		if info, err := os.Stat(p); err == nil && !info.IsDir() {
			return p
		}
	}
	return ""
}

func findFileNamed(root, name string) string {
	var found string
	_ = filepath.WalkDir(root, func(p string, d os.DirEntry, err error) error {
		if err != nil || found != "" {
			return nil
		}
		if !d.IsDir() && strings.EqualFold(d.Name(), name) {
			found = p
		}
		return nil
	})
	return found
}

func formatCmdOutputTail(out []byte) string {
	s := strings.TrimSpace(string(bytes.TrimSpace(out)))
	if s == "" {
		return ""
	}
	lines := strings.Split(s, "\n")
	if len(lines) > 4 {
		lines = lines[len(lines)-4:]
	}
	tail := strings.TrimSpace(strings.Join(lines, " | "))
	if len(tail) > 260 {
		tail = tail[len(tail)-260:]
	}
	return " (" + tail + ")"
}
