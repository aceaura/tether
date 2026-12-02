# tether

跨平台通用远程命令桥：在远端（Windows / macOS / Linux）临时拴上一个接入器，
远端只需能上网，即可让任意 harness 里的 skill 通过命令行调试、排查远端环境。
用完即走，不残留服务。

> 源起：由 [`qcs-bridge`](https://github.com/aceaura/qcs-bridge)（AWS CloudShell 专用，
> SQS 后端）演进而来，抽象出可插拔传输层，默认改用自建 WSS relay，并新增配对授权、
> 端到端加密、能力探测与多 shell 适配。qcs-bridge 继续作为 AWS 专用特例存在。

```
 本地(harness)                         ┌───────┐                 远端主机
  skill: SKILL.md                      │       │   WSS/443        tether-agent (临时进程)
   └─ tether CLI ───── 端到端密文 ─────▶│ relay │◀── 主动外连 ────  ├─ 配对 + E2E 握手
        (本地密钥/输出落盘)             │ 只转发 │                   ├─ 能力探测
                                        └───────┘                   ├─ 执行器(多 shell 适配)
                                     relay 看不到命令与结果          ├─ 策略 readonly/confirm/auto
                                                                     └─ 审计日志 / 实时显示
```

## 组件（规划）

| 二进制 | 运行位置 | 说明 |
|---|---|---|
| `tether-agent` | 远端临时进程 | 配对、能力探测、多 shell 执行、策略、心跳、审计 |
| `tether` | 本地（harness 调用） | CLI：`connect` / `info` / `status` / `exec` / `disconnect` |
| `tether-relay` | 公网 | 配对撮合 + 会话路由 + 密文转发（无状态，可自建） |
| `tether-mcp` | 本地（可选） | MCP server 适配，非必需 |

## 状态

设计阶段。完整需求、架构与任务见 [`.kiro/specs/tether/`](.kiro/specs/tether/)：

- `requirements.md` — 需求与 EARS 验收标准
- `design.md` — 架构、传输抽象、配对/加密、多 shell 适配、平台风险
- `tasks.md` — 分阶段实现任务（MVP / v1 / v2）

## 开发

```bash
go test ./...
```
