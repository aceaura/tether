# 发布流程（v1 任务 16）

发布产物全部由脚本生成，不手工拼二进制。版本号经 `-ldflags -X` 注入
`internal/version.Version`，`tether-agent -version` 可核对。

## 1. 构建与校验和

```bash
bash infra/build.sh v0.1.0
```

产出（`dist/`）：

- 6 目标 × 3 二进制：`{tether-agent,tether-control-daemon,tether-control}-{windows,darwin,linux}-{amd64,arm64}`
  （Windows 带 `.exe`），全部 `CGO_ENABLED=0 -trimpath`。
- `relay-lambda.zip`：Lambda `bootstrap`（linux/arm64，provided.al2023）。
- `SHA256SUMS`：对 `dist/` 内全部产物逐一 sha256。

`tether-relay`（自建中继）不进发布矩阵，运营者从源码构建：
`go build ./cmd/tether-relay`。

## 2. macOS 签名与公证（仅 Darwin 产物）

前置：Xcode command line tools、`Developer ID Application` 证书，以及
App Store Connect API key **或** Apple ID + app-specific password。

```bash
APPLE_TEAM_ID=XXXX \
APPLE_API_KEY=/path/AuthKey_XXXX.p8 APPLE_API_KEY_ID=XXXX APPLE_API_ISSUER=xxxx \
bash infra/notarize.sh v0.1.0
# 或：APPLE_ID=you@example.com APPLE_APP_PASSWORD=xxxx bash infra/notarize.sh v0.1.0
```

脚本对 6 个 Darwin 二进制逐个 `codesign --options runtime --timestamp` 并
`--verify --strict`，然后打包 `tether-darwin-<version>.zip` 一次性
`notarytool submit --wait`。裸 Mach-O 不做 stapling，Gatekeeper 在线查票。

**分发必须引导用户用 `curl` 下载**（不附加 com.apple.quarantine 隔离属性）；
浏览器下载未 stapled 的二进制会被 Gatekeeper 拦截。README 已含此提示。

## 3. Windows / Linux 说明

- Windows 产物未做 Authenticode 签名：SmartScreen 可能提示，发布页注明
  校验 `SHA256SUMS` 后运行。
- Linux 产物无签名要求；发布页附 `SHA256SUMS` 供用户下载后核对。

## 4. 发布与验证

1. 上传 `dist/` 全部产物与 `SHA256SUMS` 到发布页（GitHub Releases 等）。
2. 中转栈部署：`cd relay-lambda && sam deploy --guided`
   （`template.yaml` 的 CodeUri 指向 `../dist/relay-lambda.zip`，必须先跑 build.sh）。
3. 发布后抽验：下载任一平台产物 → 核对 sha256 → `-version` 输出版本号 →
   按 README「快速上手」走一遍配对 + exec。