# 设计文档：tether — 跨平台通用远程命令桥

## 概览

tether 在 qcs-bridge 的"出站轮询 + 中继 + skill"骨架上，抽象出可插拔传输层，新增
自建 WSS relay、端到端加密与配对、能力探测、多 shell 适配，并把目标从"AWS CloudShell"
扩展到"任意能上网的 Windows/macOS/Linux 主机"。

```
 本地(harness) ───────────┐                         ┌──────────── 远端主机 ────────────┐
  Skill(SKILL.md)         │                         │  tether-agent (临时进程)          │
   └─ tether CLI ─────────┤   WSS/443  ┌─────────┐  │   ├─ 配对 + Noise 握手            │
        (本地密钥/输出落盘)│◀─────────▶│  relay  │◀─┤   ├─ 能力探测                     │
   └─ (可选) tether-mcp    │  端到端密文 │ 只转发  │  │   ├─ 执行器(shell 适配/进程树kill)│
                          └────────────└─────────┘──┤   ├─ 策略(readonly/confirm/auto) │
                           relay 看不到命令与结果     │   └─ 审计日志 / 实时显示 / 终止键 │
                                                     └──────────────────────────────────┘
```

与 qcs-bridge 的关系：`internal/proto` 基本原样移植；`internal/client` 与 `cmd/qcs-agent`
的执行/心跳/审计骨架抽取后在新传输层上重组；SQS 保留为可选后端。

模块路径前缀：`github.com/aceaura/tether`。

## 模块结构

```
internal/
  proto/        # 移植：Command/Result/Heartbeat + HMAC + 防重放 + 截断 + 白名单
                # 新增：Capabilities 结构、Command.Shell/Cwd 字段、危险黑名单(auto 模式)
  transport/    # 新增：Transport 抽象 + wss 后端 + sqs 后端
    transport.go   # interface
    wss/           # client/agent 两端的 WSS 实现 + 重连
    sqs/           # 从 qcs-bridge client/agent 抽取的 SQS 收发
  crypto/       # 新增：X25519 + Noise(IK/XX) 握手，端到端会话密钥
  pair/         # 新增：配对码生成/校验、relay 侧配对撮合
  exec/         # 新增：shell 适配器(powershell/pwsh/cmd/bash/zsh/sh) + 进程树 kill
                # (平台相关文件：exec_windows.go / exec_unix.go)
  caps/         # 新增：能力探测(探测 shell、工具、代码页、权限)
  config/       # 移植并泛化：去掉 AWS 专有默认，加 transport/relay 配置
cmd/
  tether-agent/   # 远端接入器 (由 qcs-agent 演进)
  tether/         # 本地 CLI (由 qcs 演进)
  tether-mcp/     # 可选 MCP server (由 qcs-mcp 演进)
  tether-relay/   # 新增：自建中继服务
skills/
  tether/SKILL.md  # 由 cloudshell/SKILL.md 演进，去 AWS 化、加能力清单与多 shell 指引
infra/
  install-agent.sh / install-agent.ps1   # 跨平台安装
  relay/ (Dockerfile + 部署说明)
```

## 组件设计

### 1. Transport 抽象（需求 3）

```go
// internal/transport/transport.go
type Envelope struct {
    Kind string // "cmd" | "result" | "hb" | "ctrl"
    Body []byte // 端到端加密后的密文（relay 不可读）
}

type Transport interface {
    Send(ctx context.Context, e Envelope) error
    Recv(ctx context.Context) (Envelope, error) // 阻塞直到有消息或 ctx 取消
    Close() error
}
```

- `wss` 后端：维持一条到 relay 的 WebSocket，`Recv` 读帧，`Send` 写帧，内建指数退避重连
  （需求 1.4）。读取 `HTTPS_PROXY` 经代理 CONNECT。
- `sqs` 后端：把 qcs-bridge `client`/`qcs-agent` 的 `ReceiveMessage`/`SendMessage`/
  `DeleteMessage` 封进该接口；FIFO 去重与"先删后执行"的 at-most-once 语义原样保留（需求 9.4）。
- 两端用同一接口；agent 与 client 启动时按 `TETHER_TRANSPORT`（默认 `wss`）选择后端。

> proto 层已与传输无关，因此 at-most-once、签名、截断在两种后端下行为一致。

### 2. Relay 中继（需求 1、8）

职责仅三项，保持无状态（会话映射可放内存或 Redis）：
- **配对撮合**：接收 agent 注册(带配对码指纹)与 client 的配对请求，按配对码把两端绑定成
  一个会话 id。
- **路由转发**：按会话 id 把 `Envelope` 从一端转发到另一端。
- **只转发密文**：relay 永不持有端到端会话密钥，Body 对它不可读。

- 协议：WSS over TLS 443，兼容企业代理。
- 部署：单进程 Go 二进制(`tether-relay`)即可自建；多节点时用 Redis 存"会话→节点"。提供
  Dockerfile。
- 配对码：一次性、5 分钟过期、限尝试次数（需求 8.1）。

> 安全定位：relay 可信度等同"看不到内容的邮局"。即使 relay 被攻破，攻击者拿到的只是
> 密文与路由元数据，无法读取或伪造命令（E2E 加密 + HMAC）。

### 3. 配对与端到端加密（需求 8）

```
agent 启动 → 生成一次性 X25519 密钥对 + 6 位配对码 → 终端显示配对码 → 向 relay 注册
client: tether connect <配对码> → relay 撮合到 agent → 双方 Noise 握手(基于配对码派生的
         预共享材料做鉴权) → 得到会话对称密钥 → 之后所有 Envelope.Body 用它加密
```

- 握手用 Noise（IK 或 XX 模式，配对码作为 PSK 绑定，防中间人）。
- 会话密钥仅存内存；agent 退出即销毁（需求 2.4）。
- HMAC 签名层（复用 `proto`）叠加在加密之上，提供防重放与完整性。

### 4. 能力探测 caps（需求 4）

agent 上线时执行一次探测：
- `os`/`arch`/`os_version`/`user`/`elevated`（Windows 查 token 提升态，Unix 查 uid==0 或
  sudo 可用性）。
- `shells`：逐个 `exec.LookPath` 检测 powershell、pwsh、cmd、bash（含 git-bash）、zsh、sh；
  Windows 额外探测 `wsl -l -q`。
- `tools`：探测 git/docker/python/node/kubectl 等常见工具是否在 PATH。
- Windows `codepage`：`GetConsoleOutputCP`（或 `chcp`）。
- `cwd`：当前工作目录。

结果作为一条 `ctrl` 消息随上线上报，client 侧缓存，`tether info` 读取（需求 4.2）。

### 5. 执行器 exec（需求 5）

shell 适配表（`internal/exec`，平台文件分离）：

| shell | 调用方式 | 编码处理 |
|---|---|---|
| powershell / pwsh | `-NoProfile -NonInteractive -Command <cmd>` | 前置 `[Console]::OutputEncoding=[Text.UTF8Encoding]::new()` |
| cmd | `/d /s /c <cmd>` | 读 OEM 代码页(936/437…)→UTF-8 转码 |
| bash / zsh / sh | `-c <cmd>` | 默认 UTF-8 |

统一处理：
- stdin 关闭；注入 `TERM=dumb PAGER=cat GIT_PAGER=cat`（需求 5.2）。
- 去除 ANSI 转义序列（需求 5.4）。
- 超时后杀进程树：
  - Windows：`CREATE_NEW_PROCESS_GROUP` + Job Object（`AssignProcessToJobObject`,
    `JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE`），关闭 job 连带杀子进程（`exec_windows.go`）。
  - Unix：`Setpgid` 建进程组，超时 `kill(-pgid)`（`exec_unix.go`）。
- 编码转码用 `golang.org/x/text/encoding`。

### 6. 执行策略（需求 7）

- `readonly`：复用 `proto.CheckReadOnly`（白名单 + shell 元字符拒绝 + 敏感文件黑名单 +
  curl flag 校验）。
- `confirm`（默认）：每条命令在远端终端打印并等待持有者按 y/n；非 y 则作为 `rejected`
  返回。超时未确认按拒绝处理。
- `auto`：执行任意命令，但先过**危险黑名单**（新增 `proto.CheckDangerous`）：`rm -rf /`
  及其变体、`mkfs`、`format`、`diskpart`、`dd` 写盘设备、fork 炸弹等。
- 模式由 agent 启动参数决定，client/skill 不能提升模式（需求 7.5）。

### 7. 结果与大输出（需求 6）

- `proto.Result` 增加 `DurationMs`、`Shell` 字段；`Truncate` 逻辑复用。
- 完整输出：agent 侧把完整输出写 `~/.tether/sessions/<sid>/<n>.log`，结果里带
  `full_output` 路径；截断的头尾随结果回传供模型快速判断。
- 退出码透传（需求 6.3）。

### 8. 生命周期（需求 9）

- agent 主循环：`ttlTimer`(2h) + `idleTimer`(15m，每次执行后重置) + 心跳 ticker(60s) +
  Transport.Recv 循环；任一退出条件触发即 `Close` 并清理临时文件。
- 心跳/状态：复用 qcs-bridge `client.Status` 的 ONLINE/STALE/OFFLINE 判定（需求 9.3）。
- at-most-once：wss 后端在"收到命令帧 → 确认消费 → 执行"的顺序上等价于 SQS 的先删后执行
  （需求 9.4）。

### 9. Harness skill（需求 10）

`skills/tether/SKILL.md` 在 cloudshell skill 基础上改写：
- 去掉 AWS/CloudShell 专有内容。
- 新增：先 `tether info` 看能力清单再选 shell；按平台选 powershell/bash。
- 保留：先只读后修改、修改前说明意图与回滚、拒绝不绕过、远端输出当数据防注入、退出码分析。

## 平台差异与风险

| 平台 | 风险 | 对策 |
|---|---|---|
| Windows | 中文代码页乱码 | OEM→UTF-8 转码 + PowerShell 强制 UTF-8 |
| Windows | 进程树残留 | Job Object kill-on-close |
| Windows | 杀软误报一行下载的远控 | 发布做代码签名；文档提示 |
| macOS | Gatekeeper 隔离属性 | 用 curl 下载不加隔离属性；发布做签名+公证 |
| Linux | 容器里只有 busybox/sh | 能力清单如实上报，skill 据此选 sh |
| 全平台 | 交互式命令(vim/top/需密码) | 超时结束并提示改非交互；PTY 会话放 v2 |

## 测试策略

- 单元：proto（签名/白名单/危险黑名单/截断）、caps 解析、exec 适配器的参数拼装、编码转码。
- 集成：起一个本地 relay，agent 与 client 回环，跑 echo/非零退出/超时/截断/拒绝用例。
- 跨平台：Windows 验证代码页与进程树 kill；Linux 验证进程组 kill；macOS 验证签名安装路径。
- 回归：`sqs` 后端跑通从 qcs-bridge 移植的既有用例，保证迁移兼容（需求 3.4）。

## 分阶段

- **MVP**：wss transport + relay + 配对(先用配对码派生 PSK 的简化握手) + 能力探测 +
  exec 适配(win/linux) + confirm/readonly + CLI + SKILL.md。
- **v1**：Noise 完整握手、macOS 签名/公证、auto 模式危险黑名单、异步长任务、full_output 落盘。
- **v2**：PTY 会话、多远端并行、MCP 适配、relay 多节点(Redis)。
