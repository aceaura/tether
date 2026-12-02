# 设计文档：tether — 跨平台通用远程命令桥

## 概览

tether 在 qcs-bridge 的"出站轮询 + 中继 + skill"骨架上，抽象出可插拔传输层，中转改为
**Lambda WS 模式**（API Gateway WebSocket + Lambda + DynamoDB，无常驻进程），新增端到端
加密与配对、能力探测、多 shell 适配，并把目标从"AWS CloudShell"扩展到"任意能上网的
Windows/macOS/Linux 主机"。

```
 本地(harness)            ┌──────── Lambda WS 中转 (运营者的 AWS 账号) ────────┐   ┌──── 远端主机 ────┐
  Skill(SKILL.md)         │                                                    │   │ tether-agent     │
   └─ tether CLI ────WSS──▶  API Gateway WebSocket API  (wss://…/prod)          │   │  ├─ 配对+握手    │
        (本地密钥/输出落盘) │    $connect / $disconnect / $default               ◀─WSS─┤  ├─ 能力探测     │
   └─ (可选) tether-mcp    │         │            │              │             │   │  ├─ 执行器       │
                           │     Lambda:connect  Lambda:disc.  Lambda:route    │   │  ├─ 策略         │
                           │         └────────────┴──────┬───────┘             │   │  └─ 审计/终止键  │
                           │              DynamoDB ◀─────┤  PostToConnection   │   └──────────────────┘
                           │        (会话/连接/配对码哈希) └──▶ 投递给对端连接   │
                           └────────────────────────────────────────────────────┘
        ◀════════ 端到端加密：Lambda 与 DynamoDB 都只看到密文和路由元数据 ════════▶
```

两端只需要一个 `wss://` URL，不需要 AWS 凭证或 SDK；AWS 凭证只在部署这套栈时用一次。

与 qcs-bridge 的关系：`internal/proto` 基本原样移植；`internal/client` 与 `cmd/qcs-agent`
的执行/心跳/审计骨架抽取后在新传输层上重组；SQS 保留为可选后端。

关键取舍：Lambda 无法持有长连接，所以"relay 进程"被拆成**无状态函数 + DynamoDB 状态表**。
这换来零运维与按量计费，代价是必须自己处理 API Gateway 的三个硬限制——消息 128 KB /
帧 32 KB、空闲 10 分钟断连、单连接最长 2 小时（详见下文"中继"与"平台限制"两节）。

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
  wire/         # 新增：线路协议——分片(msg_id/seq/last)、重组、会话票据、控制帧
cmd/
  tether-agent/   # 远端接入器 (由 qcs-agent 演进)
  tether/         # 本地 CLI (由 qcs 演进)
  tether-mcp/     # 可选 MCP server (由 qcs-mcp 演进)
  tether-relay/   # 可选：自建单进程中继，与 Lambda 栈同一线路协议(v1)
relay-lambda/     # 新增(默认中转)：Lambda WS 栈
  handler/        # Go Lambda：connect / disconnect / route 三个入口(可合为一个二进制)
  store/          # DynamoDB 访问层：会话、连接、配对码、票据
  template.yaml   # SAM 模板：WS API + 3 路由 + Lambda + DynamoDB + IAM + 输出 wss URL
  README.md       # 一键部署/销毁、成本说明
skills/
  tether/SKILL.md  # 由 cloudshell/SKILL.md 演进，去 AWS 化、加能力清单与多 shell 指引
infra/
  install-agent.sh / install-agent.ps1   # 跨平台安装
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

- `wss` 后端（默认）：维持一条到 API Gateway WS 端点的 WebSocket，`Send`/`Recv` 经
  `internal/wire` 做分片与重组，内建指数退避重连 + `resume` 恢复会话（需求 1.4、3A.4）。
  读取 `HTTPS_PROXY` 经代理 CONNECT。它不感知对端是 Lambda 栈还是自建 relay。
- `sqs` 后端：把 qcs-bridge `client`/`qcs-agent` 的 `ReceiveMessage`/`SendMessage`/
  `DeleteMessage` 封进该接口；FIFO 去重与"先删后执行"的 at-most-once 语义原样保留（需求 9.4）。
- 两端用同一接口；agent 与 client 启动时按 `TETHER_TRANSPORT`（默认 `wss`）选择后端。

> proto 层已与传输无关，因此 at-most-once、签名、截断在两种后端下行为一致。

### 2. 中继：Lambda WS 模式（需求 1、3、3A、8）

职责仍是三项——配对撮合、按会话路由、**只转发密文**——但承载方式从常驻进程换成
API Gateway WebSocket API + 三个 Lambda + 一张 DynamoDB 表。

#### 路由与处理函数

| 路由 | Lambda 行为 |
|---|---|
| `$connect` | 不挂 IAM/授权（两端无 AWS 凭证）。只记一条 `conn#<connId>` 待鉴权记录，`authed=false`，TTL 10 秒。连上但不在 10 秒内出示配对码/票据的连接会被回收（需求 8.7） |
| `$default` | 唯一数据面入口。按首字节控制类型分流：`hello`(agent 注册) / `pair`(client 配对) / `resume`(重连复session) / `data`(密文分片转发) / `ping` |
| `$disconnect` | 删除 `conn#` 记录，把会话里对应一端标记 `detached`，但**保留会话记录**直到会话 TTL，以支持重连恢复 |

#### DynamoDB 单表设计

| PK | SK | 属性 | TTL |
|---|---|---|---|
| `SESS#<sid>` | `META` | `agent_conn`、`client_conn`、`pair_hash`、`ticket_hash`、`state`、`created_at` | 会话 TTL（随 agent TTL，默认 2h+宽限） |
| `SESS#<sid>` | `OUTBOX#<ts>#<msgid>#<seq>` | 密文分片（对端 detached 时暂存，上限可配） | 15 分钟 |
| `PAIR#<code_hash>` | `META` | `sid`、`attempts`、`expires_at` | 5 分钟（需求 8.1） |
| `CONN#<connId>` | `META` | `sid`、`role`(agent/client)、`authed` | 10 秒→鉴权后续期 |

只存路由与鉴权元数据和**密文**分片，不存明文、不存端到端会话密钥（需求 8.8）。配对码按
哈希存储，`attempts` 用条件更新做原子限流。

#### 转发路径

`$default` 的 Lambda 查 `SESS#<sid>` 拿到对端 `connId`，用 `ApiGatewayManagementApi.
PostToConnection` 投递。`GoneException`（对端已断）时把分片写入 `OUTBOX`，对端 `resume`
成功后按序补投（需求 3A.4）。

#### 安全定位

Lambda 与 DynamoDB 都只接触密文与元数据。即使整个 AWS 账号被攻破，攻击者拿到的是密文和
路由信息，无法读取或伪造命令（E2E 加密 + HMAC，需求 8.2/8.3）。URL 不是秘密，配对码才是。

#### 可选自建 relay

`cmd/tether-relay` 以同一线路协议提供单进程实现，给不愿用 AWS 或需要内网闭环的场景；
排在 v1，不进 MVP。

### 2A. 线路协议 wire：分片、心跳、重连（需求 3A）

API Gateway 的限制决定了线路协议，不能直接把一条 `Envelope` 当一帧发。

```go
// internal/wire
type Frame struct {
    T     string `json:"t"`              // hello|pair|resume|data|ping|ctrl|err
    Sid   string `json:"sid,omitempty"`
    MsgID string `json:"mid,omitempty"`  // 一条逻辑消息的 id
    Seq   int    `json:"seq,omitempty"`  // 分片序号，从 0
    Last  bool   `json:"last,omitempty"` // 末片标记
    Body  string `json:"b,omitempty"`    // base64(密文分片)，每片明文 ≤ 24KB
}
```

- **分片**：单帧有效负载上限取 **24 KB**，为 JSON 包装与 base64 的 4/3 膨胀留余量，确保
  封装后稳在 32 KB 帧限内；一条逻辑消息跨多帧，接收端按 `MsgID` 聚合，`Last` 到齐后解密。
  分片不全或 30 秒未齐则丢弃并回 `err`（需求 3A.1、3A.2）。
- **乱序**：按 `Seq` 落位重组，不假设 API Gateway 保序（需求 3A.6）。
- **心跳**：两端空闲时每 **4 分钟**发 `ping`，低于 10 分钟空闲断连阈值；同时兼作
  需求 9.2 的存活心跳。
- **重连与恢复**：配对成功时 relay 下发一次性**会话票据**（随机 32 字节，relay 只存哈希）。
  连接被 2 小时上限或网络中断掉线后，两端重连并发 `resume{sid,ticket}`，relay 校验哈希后
  把新 `connId` 绑回会话，并补投 `OUTBOX`。会话总时长由 agent TTL 决定，不受单连接 2 小时
  限制（需求 3A.4、3A.5）。
- **幂等**：`MsgID` 同时作为去重键，重连补投导致的重复帧在接收端被丢弃，保证命令
  at-most-once（需求 9.4）。

### 3. 配对与端到端加密（需求 8）

```
agent 启动 → 生成一次性 X25519 密钥对 + 6 位配对码 → 终端显示配对码
          → 连 wss://… 并发 hello{pair_hash} → relay 建 SESS#<sid> + PAIR#<code_hash>
client: tether connect <配对码>
          → 连同一个 wss://… 并发 pair{code} → relay 比对哈希、撮合两端、各发一张会话票据
          → 双方 Noise 握手(配对码派生的预共享材料做鉴权) → 得到会话对称密钥
          → 之后所有 Envelope.Body 用它加密，再交给 wire 分片
```

- 握手用 Noise（IK 或 XX 模式，配对码作为 PSK 绑定，防中间人）。relay 只见握手密文。
- 会话密钥仅存内存；agent 退出即销毁（需求 2.4）。会话票据只用于**重新绑定连接**，
  不能用来重建加密会话——票据泄露最多造成拒绝服务，不会泄露明文。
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

- `proto.Result` 增加 `DurationMs`、`Shell` 字段；`Truncate` 逻辑复用（qcs-bridge 为适配
  SQS 的 256 KB 限制截到 200 KB；这里改为按"面向 LLM 的可读量"截断，默认 64 KB，与中转的
  128 KB 消息上限解耦——超过上限的部分靠 wire 分片而非截断来承载）。
- 完整输出：agent 侧把完整输出写 `~/.tether/sessions/<sid>/<n>.log`，结果里带
  `full_output` 路径；截断的头尾随结果回传供模型快速判断。
- 退出码透传（需求 6.3）。

### 8. 生命周期（需求 9）

- agent 主循环：`ttlTimer`(2h) + `idleTimer`(15m，每次执行后重置) + 心跳 ticker(60s) +
  Transport.Recv 循环；任一退出条件触发即 `Close` 并清理临时文件。
- 心跳/状态：复用 qcs-bridge `client.Status` 的 ONLINE/STALE/OFFLINE 判定（需求 9.3）。
  注意 `ping` 帧的 4 分钟节奏是为了防空闲断连，状态心跳仍按 60 秒口径带 uptime/host。
- at-most-once：由 wire 的 `MsgID` 去重保证——agent 在"重组完成 → 记录 MsgID 已消费 →
  执行"的顺序上等价于 SQS 的先删后执行；重连补投的重复帧被 MsgID 挡掉（需求 9.4）。
- 单连接 2 小时上限与会话 TTL 2 小时同量级，所以 MVP 阶段至少要发生一次 `resume`；
  这条路径必须在集成测试里强制覆盖（主动断连后验证会话延续）。

### 9. Harness skill（需求 10）

`skills/tether/SKILL.md` 在 cloudshell skill 基础上改写：
- 去掉 AWS/CloudShell 专有内容。
- 新增：先 `tether info` 看能力清单再选 shell；按平台选 powershell/bash。
- 保留：先只读后修改、修改前说明意图与回滚、拒绝不绕过、远端输出当数据防注入、退出码分析。

## 中转平台限制与成本

| 限制 | 值 | 能否调高 | 对策 |
|---|---|---|---|
| 消息负载上限 | 128 KB | 否 | wire 分片；超限会以关闭码 1009 断连 |
| 单帧上限 | 32 KB | 否 | 每片明文 ≤ 24 KB，封装后留足余量 |
| 空闲连接超时 | 10 分钟 | 否 | 两端 4 分钟 `ping` |
| 单连接最长时长 | 2 小时 | 否 | `resume` 票据重连恢复会话 |
| Lambda 冷启动 | 首帧额外数百毫秒 | — | 可接受；排查命令本身耗时远大于此。不建议为此开预置并发 |
| Lambda 执行时长 | 最长 15 分钟 | 可调低 | 路由函数只做一次转发，设 10 秒超时即可 |

> 限制值引自 AWS 文档：[WebSocket API 配额](https://docs.aws.amazon.com/apigateway/latest/developerguide/apigateway-execution-service-websocket-limits-table.html)、[API Gateway 重要说明](https://docs.aws.amazon.com/apigateway/latest/developerguide/api-gateway-known-issues.html)。内容已改写以符合引用规范。

成本量级：API Gateway WebSocket 按**消息数**与**连接分钟数**计费，Lambda 与 DynamoDB
按量计费。一次排查会话通常只有几百条消息和两条连接各一两小时，属于"几分钱"量级；空置时
无常驻成本——这是选 Lambda WS 而非常驻 relay 的主要理由。部署前应在 `relay-lambda/README.md`
里以当前官方价目核算并写明，不在 spec 里写死单价。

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

- 单元：proto（签名/白名单/危险黑名单/截断）、wire（分片/重组/乱序/缺片超时/MsgID 去重）、
  caps 解析、exec 适配器的参数拼装、编码转码。
- 中继单测：三个 Lambda handler 以直接调用 + DynamoDB Local 跑配对、限流、`resume`、
  `GoneException` 入 OUTBOX、TTL 字段写入等用例，不依赖真实 API Gateway。
- 集成（本地优先）：用一个 WS 测试桩实现同一线路协议，让 agent 与 client 回环，跑
  echo / 非零退出 / 超时 / 大输出分片 / 断连 resume / 拒绝 等用例。这条路径不花钱、可进 CI。
- 集成（真实栈）：`sam deploy` 一套临时栈，跑同一组用例，重点验收 128 KB 以上输出、
  10 分钟空闲不断连、主动断连后 `resume` 续会话，跑完 `sam delete`。
- 跨平台：Windows 验证代码页与进程树 kill；Linux 验证进程组 kill；macOS 验证签名安装路径。
- 回归：`sqs` 后端跑通从 qcs-bridge 移植的既有用例，保证迁移兼容（需求 3.6）。

## 分阶段

- **MVP**：proto 移植 + wire 分片/心跳/resume + Lambda WS 中转栈(SAM) + wss transport +
  配对(配对码派生 PSK 的简化握手) + 能力探测 + exec 适配(win/linux) + confirm/readonly +
  CLI + SKILL.md。
- **v1**：Noise 完整握手、auto 模式危险黑名单、full_output 落盘、macOS 签名/公证、
  可选自建 `tether-relay`（同线路协议）、OUTBOX 补投的完整边界处理。
- **v2**：PTY 会话、多远端并行、MCP 适配、自定义域名与 WAF、`sqs` 后端的长期去留决策。
