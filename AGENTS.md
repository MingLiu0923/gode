# Gode — Repository Rules & Release Workflow

## Release & Publishing Standard Flow
Whenever releasing a new version of Gode, always use the automated tag-driven GitHub Actions Release pipeline:

1. **Verify before tagging**:
   - Check formatting: `gofmt -l $(git ls-files '*.go')` must print nothing
   - Run `go tool mygo vet .`
   - Run `CGO_ENABLED=0 go test -count=1 ./internal/ui/...`
   - Run `go test -race -count=1 ./internal/buildinfo/... ./internal/cli/... ./internal/config/... ./internal/dap/... ./internal/docfmt/... ./internal/engine/... ./internal/git/... ./internal/gotools/... ./internal/ipc/... ./internal/keymap/... ./internal/lsp/... ./internal/mcpserver/... ./internal/theme/... .`
   - Run the same core package list again **without** `-race` (the race detector's slowdown can hide timing bugs)
   - Verify cross-platform compilation: `GOOS=linux GOARCH=amd64 CGO_ENABLED=0 go build ./...` and `GOOS=windows GOARCH=amd64 CGO_ENABLED=0 go build ./...`
2. **Bump version, update `CHANGELOG.md`, commit, and tag**:
   - Run `./scripts/release.sh <patch|minor|major|X.Y.Z>` (updates `mygo.json`, `internal/buildinfo/buildinfo.go`, prepends `CHANGELOG.md`, commits `chore(release): vX.Y.Z`, and creates annotated tag `vX.Y.Z`).
   - **Bilingual Release Notes (Required)**: Every release entry in `CHANGELOG.md` (which `.github/workflows/release.yml` extracts verbatim as the GitHub Release notes) MUST include **both Chinese and English** sections (`### 中文` and `### English`, never using `## v...` subheadings inside an entry) covering all highlights since the previous tag. Curate `CHANGELOG.md` before tagging or amend the release commit before pushing.
3. **Push to trigger automatic GitHub Release CI**:
   - Run `git push --atomic origin refs/heads/main refs/tags/vX.Y.Z` (or run `PUSH=1 ./scripts/release.sh <patch|minor|major>`).
   - Pushing any `v*.*.*` tag automatically triggers `.github/workflows/release.yml` across `macos-15`, `ubuntu-latest`, and `windows-latest`, building macOS `.dmg`/`.zip`, Linux `.deb`/`.rpm`/`.tar.gz`, Windows `.exe` installer/`.zip`, and `SHA256SUMS.txt`, extracting release notes from `CHANGELOG.md`, and publishing the GitHub Release to `banmashushu/gode`.
   - The in-app update checker (`internal/buildinfo/update.go` + `selfupdate.go`) automatically checks `banmashushu/gode` GitHub Releases on startup and in **设置 → 关于 Gode 与更新**.

## Project Layout
- Repository root keeps a minimal entry point `main.go` (embeds `mygo.json` & `CHANGELOG.md` and calls `cli.Run()`), with `cmd/gode/main.go` preserved as a thin alias.
- Domain/engine/UI packages live under `internal/`.

## Git & Licensing Conventions
- **License**: MIT License (`LICENSE`, `Copyright (c) 2026 banmashushu`).
- **Git identity**: This repository uses local identity `banmashushu <939588372@qq.com>` and SSH remote `origin = git@gh-personal:banmashushu/gode.git`.
