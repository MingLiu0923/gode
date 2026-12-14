# Gode 官方插件市场 (`banmashushu/gode-plugins`) 与零 Secret 自动发布流程

Gode 本体仓库 (`banmashushu/gode`) 与官方插件市场仓库 (`banmashushu/gode-plugins`) 完全解耦：

- **`banmashushu/gode`**：仅包含 IDE 本体、插件宿主 (`internal/plugins`)、插件市场客户端、本地任务流水线 (`internal/workflow`) 与公共协议定义 (`pkg/godeplugin`)。
- **`banmashushu/gode-plugins`**：独立的官方插件源码仓库与静态市场源，托管所有官方插件（如 `plugins/gode.atlassian`）、无状态 OAuth 代理 Worker (`workers/atlassian-oauth-proxy`)、市场主索引 `index.json` 及 5 平台 GitHub Release 安装包。

## 默认官方源地址

Gode 客户端默认内置如下静态索引 URL：

```text
https://raw.githubusercontent.com/banmashushu/gode-plugins/main/index.json
```

所有从市场安装或升级的插件包都会经过 **SHA-256 摘要校验 + 显式权限确认弹窗** 才会解压激活。

## 零 Secret 全自动发布流程（在 `banmashushu/gode-plugins` 仓库执行）

无需配置任何 PAT 或外部 Secret，`banmashushu/gode-plugins/.github/workflows/release-plugin.yml` 直接使用 GitHub Actions 内置 `GITHUB_TOKEN`（`contents: write`）：

1. 修改目标插件（如 `plugins/gode.atlassian/gode-plugin.json`）中的 `"version"` 并提交到 `main`。
2. 推送 `<slug>-v<X.Y.Z>` 格式的 Tag：
   ```bash
   git tag -a atlassian-v0.1.1 -m "Release gode.atlassian v0.1.1"
   git push origin main --tags
   ```
3. GitHub Actions 自动完成：
   - 运行 `go test -race -count=1 ./pkg/... ./plugins/gode.atlassian/...`；
   - 交叉编译 5 平台归档（`darwin-arm64`、`darwin-amd64`、`linux-amd64`、`linux-arm64`、`windows-amd64`）与 `SHA256SUMS.txt`；
   - 自动创建或更新 `atlassian-v0.1.1` GitHub Release 并上传全部产物；
   - 自动把最新版本号、下载地址与 SHA-256 写入 `registry/<id>.json` 并重新聚合生成 `main` 分支的 `index.json`。
4. 也可在 `banmashushu/gode-plugins` 的 **Actions → Release Plugin → Run workflow** 手动触发。

## 社区外部贡献者 PR 流程（0 冲突 + 自动供应链校验）

- 根目录 `index.json` 为自动聚合产物，**PR 禁止直接修改 `index.json`**，每个插件维护独立分片文件 `registry/<owner>.<slug>.json`（防多人 PR 冲突）。
- **外部仓库插件 PR**：贡献者在自己仓库发 HTTPS Release，提 PR 仅新增/更新 `registry/<owner>.<slug>.json`。`PR Plugin Check` 会自动真实下载每个平台压缩包，校验 SHA-256、体积、路径穿越/符号链接安全及压缩包内 `gode-plugin.json` 权限 100% 一致，并输出权限审查摘要；维护者合入 `main` 后，`Sync Marketplace Index` 自动重新聚合 `index.json`。
- **源码托管插件 PR**：提交源码至 `plugins/<owner>.<slug>/`，`PR Plugin Check` 自动执行 `gofmt`、`go vet`、`go test -race` 与 5 平台交叉编译校验。
- 详情见 `banmashushu/gode-plugins` 仓库内的 `CONTRIBUTING.md`。

## 企业内部私有插件源（Private Registry）

企业内网团队可使用相同的 `index.json`（`schemaVersion: 1`）格式托管在内部 GitLab / Nginx / S3，然后在 Gode **设置 → 插件市场 → 插件源与本地加载** 中添加私有源 URL 及可选 Bearer Token（存入系统钥匙串或 `$ENV_VAR`，仅向同源 HTTPS 发送）。
