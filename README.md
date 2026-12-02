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

## 组件（规划）

| 二进制 / 栈 | 运行位置 | 说明 |
|---|---|---|
| `tether-agent` | 远端临时进程 | 配对、能力探测、多 shell 执行、策略、心跳、审计 |
| `tether` | 本地（harness 调用） | CLI：`connect` / `info` / `status` / `exec` / `disconnect` |
| `relay-lambda/` | 运营者 AWS 账号 | 默认中转：WS API + 3 个 Lambda + DynamoDB，一键 SAM 部署/销毁 |
| `tether-relay` | 公网（可选，v1） | 自建单进程中继，与 Lambda 栈同一线路协议 |
| `tether-mcp` | 本地（可选） | MCP server 适配，非必需 |

## 中转为什么选 Lambda WS

零运维、空置零成本、按消息数与连接分钟数计费。代价是要自己适配 API Gateway 的三个硬
限制——消息 128 KB / 帧 32 KB、空闲 10 分钟断连、单连接最长 2 小时——这些在
`internal/wire` 里用应用层分片、4 分钟保活与票据重连解决，对 harness 透明。

## 状态

设计阶段。完整需求、架构与任务见 [`.kiro/specs/tether/`](.kiro/specs/tether/)：

- `requirements.md` — 需求与 EARS 验收标准（含需求 3A：API Gateway WS 限制适配）
- `design.md` — 架构、Lambda WS 中转、线路协议与分片、配对/加密、多 shell 适配、平台风险
- `tasks.md` — 分阶段实现任务（MVP / v1 / v2）

## 开发

```bash
go test ./...
```
