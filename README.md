# tether

跨平台通用远程命令桥：在远端（Windows / macOS / Linux）临时拴上一个接入器，
远端只需能上网，即可让任意 harness 里的 skill 通过命令行调试、排查远端环境。
用完即走，不残留服务。

> 源起：由 [`qcs-bridge`](https://github.com/aceaura/qcs-bridge)（AWS CloudShell 专用，
> SQS 后端）演进而来，抽象出可插拔传输层，中转改用 **Lambda WS 模式**（API Gateway
> WebSocket + Lambda + DynamoDB，无常驻进程），并新增配对授权、端到端加密、能力探测与
> 多 shell 适配。qcs-bridge 继续作为 AWS 专用特例存在。

```
 本地(harness)        ┌─── Lambda WS 中转（运营者 AWS 账号，无常驻进程）───┐      远端主机
  skill: SKILL.md     │  API Gateway WebSocket  $connect/$disconnect/$default│   tether-agent
   └─ tether CLI ─WSS─▶          │                                           ◀WSS─ (临时进程)
        (本地密钥/     │      Lambda ──▶ DynamoDB（会话/连接/配对码哈希）     │    ├─ 配对+E2E 握手
         输出落盘)     │          └──▶ PostToConnection 投递给对端           │    ├─ 能力探测
                      └──────────────────────────────────────────────────────┘    ├─ 多 shell 执行器
        ◀══════ 端到端加密：Lambda 与 DynamoDB 只见密文与路由元数据 ══════▶        ├─ 策略 readonly/confirm/auto
                                                                                  └─ 审计日志 / 实时显示
```

两端只需要一个 `wss://` URL，**不需要 AWS 凭证或 SDK**；AWS 凭证只在部署中转栈时用一次。

## 组件

| 二进制 / 栈 | 运行位置 | 说明 |
|---|---|---|
| `tether-agent` | 远端临时进程 | 配对、能力探测、多 shell 执行、策略、心跳、审计 |
| `tether` | 本地（harness 调用） | CLI：`connect` / `ls` / `info` / `status` / `exec` / `hold` / `release` / `disconnect` / `doctor` / `daemon-stop` |
| `tetherd` | 本地守护进程 | 会话池持有者，CLI 按需自动拉起，空闲自退 |
| `relay-lambda/` | 运营者 AWS 账号 | 默认中转：WS API + 3 个 Lambda + DynamoDB，一键 SAM 部署/销毁 |
| `tether-relay` | 公网或内网（可选） | 自建单进程中继，与 Lambda 栈同一线路协议 |
| `tether-mcp` | 本地（v2 规划） | MCP server 适配，非必需 |

## 中转为什么选 Lambda WS

零运维、空置零成本、按消息数与连接分钟数计费。代价是要自己适配 API Gateway 的三个硬
限制——消息 128 KB / 帧 32 KB、空闲 10 分钟断连、单连接最长 2 小时——这些在
`internal/wire` 里用应用层分片、4 分钟保活与票据重连解决，对 harness 透明。

## 快速上手

```bash
# 0) 运营者部署中转（一次性，需要 AWS 凭证）
bash infra/build.sh v0.1.0 && cd relay-lambda && sam deploy --guided   # Outputs 给出 wss:// URL

# 1) 远端临时装接入器（无需 root，用完即走）
curl -fsSL <base>/install-agent.sh | TETHER_RELAY_URL=wss://… sh      # Unix
# Windows: $env:TETHER_RELAY_URL='wss://…'; iwr <base>/install-agent.ps1 | iex
tether-agent -relay wss://…                # 默认 confirm 策略，终端打印配对码 ABCD-EFGH

# 2) 本地配对并执行
tether connect ABCD-EFGH --name lab
tether ls --json
tether info --shells --target lab
tether exec --target lab -- "echo hello"
tether disconnect --target lab
```

harness 接入：把 [`skills/tether/SKILL.md`](skills/tether/SKILL.md) 装进任意能执行
shell 命令的 AI 编码工具即可，不绑定某家插件机制。

> macOS 提示：发布二进制对 Darwin 产物做代码签名与公证（`infra/notarize.sh`，
> 完整发布流程见 [`infra/RELEASE.md`](infra/RELEASE.md)）。
> 未公证的版本请**用 `curl` 下载**而非浏览器——`curl` 不附加隔离属性
> （com.apple.quarantine），可避开 Gatekeeper 拦截。

## 信任边界（务必知悉）

本地会话池由 `tetherd` 持有，端点仅当前用户可访问（Unix socket `0600` / Windows
命名管道 DACL 限当前用户）。**鉴权只依赖文件系统权限：同一用户的任何进程都能使用
会话池**——这与用户自己的 shell 同级信任，不提供更强隔离。不要在会话里处理不该让
本机其他程序看到的数据。远端侧：配对成功即独占，配对码一次性；relay 只见密文。

## 状态

MVP 与 v1 已实现（tasks.md 任务 1–19）：Noise_XXpsk3 端到端握手、Lambda WS 与自建
`tether-relay` 双中转、OUTBOX 补投、harness 排他锁、macOS 签名公证脚本。
v2（PTY / 异步长任务 / MCP / 多远端扇出 / 中转加固）为规划项。
完整需求、架构与任务见 [`.kiro/specs/tether/`](.kiro/specs/tether/)：

- `requirements.md` — 需求与 EARS 验收标准（含需求 3A：API Gateway WS 限制适配）
- `design.md` — 架构、Lambda WS 中转、线路协议与分片、配对/加密、多 shell 适配、平台风险
- `tasks.md` — 分阶段实现任务（MVP / v1 / v2）

## 开发

```bash
go test ./...                                                  # 单元测试
DDB_ENDPOINT=http://localhost:8000 go test ./relay-lambda/...  # 需 DynamoDB Local（未设则整包跳过）
TETHER_WSS_RELAY=real go test ./internal/transport/wss/        # 线路测试换成真 tether-relay 进程
go test -tags e2e ./test/e2e/                                  # 真二进制全链路（relay+agent+CLI）
```
