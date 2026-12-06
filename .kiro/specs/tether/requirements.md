# 需求文档：tether — 跨平台通用远程命令桥

## 背景

`qcs-bridge` 已验证"远端出站轮询 + 中继 + harness skill"这一骨架在 AWS CloudShell
场景下可用。**tether** 把它改造成一个**不依赖 AWS 凭证、跨 Windows/macOS/Linux 的通用版**：
远端只要能上网，就能临时拴上一个接入器，让任意 harness 里的 skill 通过命令行调试远端
环境，用完即走。

中转采用 **Lambda WS 模式**：API Gateway WebSocket API 作为公网 WSS 端点，`$connect` /
`$disconnect` / `$default` 三条路由各挂一个 Lambda（实际为同一个二进制按 `routeKey` 分流），
配对与会话映射存 DynamoDB，向对端投递走 `@connections` 的 `PostToConnection`。运营者只在
部署这套栈时用一次 AWS 凭证；agent 与 client 两端只看到一个普通的 `wss://` 地址。

本地侧有一个常驻**会话守护进程** `tetherd`：`tether exec` 是短命进程，而会话密钥只在内存、
AEAD nonce 计数器必须跨连接单调，所以密钥与 WebSocket 连接必须由一个常驻进程持有。它同时
是多个 harness 与多台远端之间的协同点——所有 harness 共享同一个会话池，每台远端有一个本地
别名。守护进程只在**用户自己的机器**上常驻，远端依旧用完即走、零残留。

组件命名：接入器 `tether-agent`、本地守护进程 `tetherd`、本地 CLI `tether`、中转栈
`relay-lambda/`（默认）、自建中继 `tether-relay`（v1，可选）、`tether-mcp`（v2，可选）。

## 读者须知

本 spec 面向**直接实现它的 agent/harness**，不是面向人的概览。所有常量、类型、函数签名、
argv、存储条目形状都写死在 `design.md` 里；`tasks.md` 的每个任务都给出文件路径、签名、
测试用例与验收命令。实现时若发现 spec 与现实冲突（例如某个 API 行为不符），**先改 spec
再改代码**，不要静默偏离。

## 术语

- **agent**：远端临时运行的接入器进程（`tether-agent`）。
- **relay**：公网中继。默认实现为 Lambda WS 无服务器栈；自建单进程版（`tether-relay`）为
  可选等价实现，说同一线路协议。
- **client**：本地侧整体，由 `tetherd` 守护进程、`tether` CLI 与
  `skills/tether/SKILL.md` 组成，供 harness 调用。
- **tetherd**：本地会话守护进程，持有会话密钥、WebSocket 连接与 nonce 计数器，对外暴露
  一个仅当前用户可访问的本地 socket。
- **harness**：调用 CLI 的 AI 编码工具（Kiro / Claude Code / Codex / Qoder 等）。同一台
  机器上可以有多个 harness 并发使用同一个 `tetherd`。
- **target（靶机）**：会话池中一个会话的本地别名，例如 `prod-web`。所有作用于远端的
  CLI 子命令都以 target 寻址。
- **会话池**：`tetherd` 持有的全部活跃会话，per-user、不跨机器。
- **能力清单（capabilities）**：agent 上线时上报的远端环境描述，见 `design.md §6`。
- **会话（session）**：一次配对成功后 client 与 agent 之间的逻辑连接，由 `sid` 标识。
  会话**跨 WebSocket 连接存活**（见需求 3A）。
- **逻辑消息**：一条 `Command` / `Result` / `Heartbeat` / `Ctrl`，加密后按需切成多个 **帧**。
- **帧（Frame）**：一个 WebSocket 消息，线路协议的最小单位，见 `design.md §3`。

---

## 常量契约表

实现**必须**使用这些值，且必须定义为具名常量（不得散落成字面量）。括号内是定义位置。

| 常量 | 值 | 含义 |
|---|---|---|
| `wire.MaxFrameBytes` | `131072` | API Gateway 单**消息**硬上限（128 KB），仅用于断言 |
| `wire.WSFrameBytes` | `32768` | API Gateway 单**帧**硬上限（32 KB）；超此值的消息由发送端分片成续帧 |
| `wire.ChunkBytes` | `90000` | 单帧承载的**密文**字节上限（推导见 `design.md §3.3`） |
| `wire.FrameOverheadBudget` | `256` | JSON 包装预留字节 |
| `wire.ReassembleTimeout` | `30 * time.Second` | 分片未齐的丢弃阈值 |
| `wire.MaxChunksPerMsg` | `512` | 单条逻辑消息最多分片数（≈8 MiB 明文） |
| `wire.PingInterval` | `4 * time.Minute` | 空闲保活间隔（< 10 分钟空闲断连） |
| `wire.PongTimeout` | `30 * time.Second` | 发出 ping 后等 pong 的上限 |
| `wire.DedupeWindow` | `15 * time.Minute` | `MsgID` 去重表保留时长 |
| `wire.ProtocolVersion` | `3` | 线路协议版本，握手时校验（v1 任务 13 升 2：Noise 线路握手；大帧分片改造升 3：90000 分片+续帧，**不向后兼容**旧版端点，relay 以 `bad_version` 拒绝——2026-12-05 用户裁决：分片版尚未发布，无需兼容） |
| `proto.MaxOutputBytes` | `65536` | 单条结果里 stdout+stderr 的传输上限 |
| `proto.MaxClockSkew` | `5 * time.Minute` | 签名时间戳容忍偏差 |
| `proto.MaxCmdTimeout` | `300` | 单条命令超时上限（秒） |
| `proto.DefaultCmdTimeout` | `120` | 未指定时的命令超时（秒） |
| `crypto.PairCodeLen` | `8` | 配对码字符数（Crockford base32，40 bit 熵） |
| `crypto.PairCodeTTL` | `5 * time.Minute` | 配对码有效期 |
| `crypto.SessionKeyBytes` | `32` | ChaCha20-Poly1305 密钥长度 |
| `crypto.TicketBytes` | `32` | 会话票据随机长度 |
| `agent.DefaultTTL` | `2 * time.Hour` | agent 存活上限 |
| `agent.DefaultIdleTimeout` | `15 * time.Minute` | 空闲自动退出 |
| `agent.HeartbeatInterval` | `60 * time.Second` | 状态心跳间隔（与 ping 保活是两件事） |
| `agent.KillGraceTimeout` | `3 * time.Second` | SIGTERM 到 SIGKILL 的宽限 |
| `daemon.ResultWaitBuffer` | `45 * time.Second` | 等结果时在命令超时之上追加的余量 |
| `daemon.StaleAfter` | `3 * time.Minute` | 心跳超过此龄判为 `STALE` |
| `daemon.HoldDefaultTTL` | `5 * time.Minute` | harness 排他锁默认时长（v1 任务 19，design §9.7） |
| `daemon.HoldMaxTTL` | `1 * time.Hour` | harness 排他锁上限 |
| `relay.ConnAuthWindow` | `10 * time.Second` | 连上后必须出示配对码/票据的窗口 |
| `relay.PairMaxAttempts` | `5` | 单个 `pair_hash` 允许的失败次数 |
| `relay.IPMaxPairAttempts` | `10` | 单个源 IP 每 10 分钟允许的 `pair` 失败次数 |
| `relay.IPRateWindow` | `10 * time.Minute` | 上一项的窗口 |
| `relay.OutboxTTL` | `15 * time.Minute` | 暂存分片的保留时长 |
| `relay.OutboxMaxItems` | `2048` | 单会话暂存分片条数上限 |
| `relay.SessionGrace` | `10 * time.Minute` | 会话记录在 agent TTL 之上多留的时间 |
| `relay.HelloMaxPerIP` | `20` | 单 IP 每 `IPRateWindow` 允许的 `hello` 次数 |
| `daemon.SocketName` | `"tetherd.sock"` | Unix socket 文件名 |
| `daemon.PipePrefix` | `` `\\.\pipe\tether-` `` | Windows 命名管道前缀，后接用户 SID |
| `daemon.StartupTimeout` | `10 * time.Second` | CLI 等守护进程就绪的上限 |
| `daemon.RPCTimeout` | `15 * time.Second` | 非 exec 类 RPC 的上限 |
| `daemon.IdleShutdown` | `30 * time.Minute` | 会话池为空后守护进程自行退出 |
| `daemon.MaxQueueDepth` | `16` | 单会话排队命令数上限 |
| `daemon.NameMaxLen` | `24` | target 别名最大长度 |
| `daemon.HandleLen` | `8` | `sid` 短句柄长度（备用寻址） |

> **已被 `multi-session-desktop` 取代（会话时长与 relay 租约）**：上表中 `agent.DefaultTTL`、
> `agent.DefaultIdleTimeout` 描述的是**临时会话模式**（`-ttl` + `-idle` 双时长），该语义**保持不变**；
> 新增**长期会话模式**（`-long` / `TETHER_LONG`）——长期模式下 `-ttl` / `-idle` 不生效，agent 不因
> TTL 或空闲超时退出，持续心跳并断线自动 resume，直到任一方主动断开（见 `.kiro/specs/multi-session-desktop/`
> 需求 3.2 / 3.3 / 3.4）。`relay.SessionGrace` 描述的「固定 `exp = now + ttl + grace`（原 2h10m 到期）」
> 仅适用于 hello 未携带 `long` 的临时会话；长期会话改为按活动续期的**长期租约** `exp = now + LeaseSec`，
> 剩余低于 `LeaseSec/2` 时续期，双方 detached 超 `DetachedGrace`（默认 30m）后回收，任一方 `bye` 立即回收
> （见该 spec 需求 4.2 / 4.3 / 4.4）。表格条目与编号保留为历史记录，不重排、不删除。

> API Gateway 侧的不可变限制（非本项目可调）：消息负载 128 KB、单帧 32 KB（超限以关闭码
> 1009 断连）、空闲连接超时 10 分钟、单连接最长 2 小时。来源见
> [WebSocket API 配额](https://docs.aws.amazon.com/apigateway/latest/developerguide/apigateway-execution-service-websocket-limits-table.html)
> 与 [API Gateway 重要说明](https://docs.aws.amazon.com/apigateway/latest/developerguide/api-gateway-known-issues.html)。
> 内容已改写以符合引用规范。

---

## 复用约束

以下 qcs-bridge 资产**必须移植复用**，不得重写（源仓库 `github.com/aceaura/qcs-bridge`，
本机路径 `W:\github.com\aceaura\qcs-bridge`）。精确的函数级移植映射见 `design.md §5.4`。

| 源文件 | 复用内容 | 改动程度 |
|---|---|---|
| `internal/proto/proto.go` | `NewID` `Sign` `checkSig` `SignCommand` `VerifyCommand` `SignResult` `VerifyResult` `SignHeartbeat` `VerifyHeartbeat` `capString` `Truncate` | 原样移植，仅改包路径 |
| `internal/proto/proto.go` | `shellMetachars` `deniedSubstrings` `curlAllowedShort` `curlAllowedLong` `checkCurlFlags` | 原样移植，`deniedSubstrings` 加 tether 自身密钥名；策略判定入口已随本次改造删除 |
| `internal/proto/proto.go` | `Command` `Result` `Heartbeat` 结构与 `*Payload` 函数 | 加字段，签名 payload 随之变更（见 `design.md §5.2`） |
| `internal/proto/proto_test.go` | 6 个测试全部移植 | 策略判定相关用例已随本次改造删除 |
| `cmd/qcs-agent/main.go` | `scrubbedEnv` `auditf` `displayResult` `sendHeartbeat` `runHeartbeatLoop` 的结构 | 泛化后重组到新模块 |
| `cmd/qcs-agent/main.go` | "先删后执行"的 at-most-once 注释与语义 | 语义保留，机制换成 `MsgID` 去重 |
| `internal/client/client.go` | `Exec` 的结果格式化（`[REJECTED]`/`[stderr]`/`[exit_code=N]` 三段）、`waitResult` 的 `ID` 关联逻辑、`Status` 的 ONLINE/STALE/OFFLINE 判定与 `ResultWaitBuffer` | 结果格式化移到 CLI，关联逻辑移到 `tetherd` |
| `internal/config/config.go` | `File` `Path` `Load` `Get` `GetOr` | 原样移植，改前缀与默认值 |
| `internal/config/secret.go` | `TokenPrefix` `ParseSecret` `FormatToken` 的 token 形态思路 | 改造为 relay URL token |
| `infra/install-agent.sh` | 二进制落地、`.new` 改名避开 ETXTBSY、PATH 链接、`/dev/tty` 读取 | 泛化后保留这四个工程细节 |
| `skills/cloudshell/SKILL.md` | 先 status 再 exec、拒绝即停不绕过、退出码透传的写法 | 去 AWS 化后保留 |

---

## 需求

### 需求 1：零入站接入

**用户故事**：作为远端机器的持有者，我希望接入器只需出网能力即可工作，这样在 NAT、
防火墙或企业代理后面也能用。

#### 验收标准
1. WHEN agent 启动，THE agent SHALL 仅主动向外建立连接，SHALL NOT 监听任何本地端口。
2. WHERE 环境设置了 `HTTPS_PROXY` / `HTTP_PROXY` / `NO_PROXY`，THE agent 与 client SHALL
   遵循这些变量（经由 `http.ProxyFromEnvironment`）连接 relay。
3. THE agent↔relay 与 client↔relay 传输 SHALL 使用 WSS over TLS 443。
4. IF 连接中断，THEN THE 两端 SHALL 按指数退避重连并凭票据恢复到**同一会话**，退避序列
   SHALL 为 `1s, 2s, 4s, 8s, 16s, 30s, 30s…`（每次叠加 ±20% 抖动），直至 agent TTL 到期。
   > **已被 `multi-session-desktop` 取代（会话模式）**：上句的「直至 agent TTL 到期」只适用于**临时会话**；
   > **长期会话**不因 TTL 或空闲超时退出，断线后自动 resume（指数退避 + 抖动）直到任一方主动断开，
   > 遇到 relay 限流 / 鉴权窗口错误时退避重试且不得退出进程（见新 spec 需求 3.4 / 3.6）。
5. THE agent SHALL NOT 依赖远端主机上存在任何 AWS CLI、AWS SDK 或 AWS 配置文件。

### 需求 2：跨平台与临时安装

**用户故事**：作为用户，我希望在 Windows、macOS、Linux 上都能一行命令临时装上、用完
即走，不残留服务。

#### 验收标准
1. THE agent SHALL 以单个静态二进制交付（`CGO_ENABLED=0`），覆盖 6 个目标：
   `windows/amd64`、`windows/arm64`、`darwin/amd64`、`darwin/arm64`、`linux/amd64`、
   `linux/arm64`。
2. THE agent SHALL 在不具备管理员/root 权限时也能启动，并执行当前用户权限内的命令。
3. THE agent SHALL NOT 注册系统服务、计划任务、launchd 项或注册表自启项。
4. WHEN 会话结束、TTL 到期或收到中断信号（SIGINT/SIGTERM/Ctrl+C），THE agent SHALL 在
   5 秒内退出，并删除 `~/.tether/sessions/` 下的全部运行态文件；审计日志
   `~/.tether/audit.log` SHALL 保留。
   > **已被 `multi-session-desktop` 取代（会话模式）**：上条的「TTL 到期即退出」只适用于**临时会话**；
   > **长期会话**不因 TTL / 空闲到期退出，仅在任一方主动断开（bye / 用户停止 / 进程被终止）时退出并清理
   > **该会话自己的**会话目录（多会话下不得影响其他会话，见新 spec 需求 3.4 / 3.8 / 6.1）。
5. THE 安装方式 SHALL 为：Unix `curl -fsSL <url>/install-agent.sh | sh`，Windows
   `iwr <url>/install-agent.ps1 | iex`。
6. THE 安装脚本 SHALL 支持免交互安装：`TETHER_RELAY_URL` 预置时不提示输入。

### 需求 3：可插拔传输后端与 Lambda WS 中转

**用户故事**：作为维护者，我希望中转是无服务器的、按量付费、无需运维长连进程；同时
传输层可替换，不把项目焊死在一家云上。

#### 验收标准
1. THE 代码 SHALL 定义统一的 `transport.Transport` 抽象，命令/结果/心跳/控制均经由它收发。
2. THE 默认中转 SHALL 为 Lambda WS 模式：API Gateway WebSocket API 提供 `wss://` 端点，
   `$connect` / `$disconnect` / `$default` 三条路由由同一个 Lambda 按 `routeKey` 分流，
   配对与会话映射持久化在 DynamoDB 单表，向对端投递走 `PostToConnection`。
3. THE agent 与 client（数据面）SHALL NOT 依赖任何 AWS 凭证、AWS SDK 或签名即可连接中转；
   两端只需一个 `wss://` URL。AWS 凭证 SHALL 仅由运营者在部署中转栈（控制面）时使用。
4. THE `wss` 后端 SHALL 对"Lambda WS 中转"与"自建 `tether-relay`"保持同一线路协议，
   两者对客户端等价、仅凭 URL 区分。
5. WHEN 未配置后端，THE 系统 SHALL 默认使用 `wss`。
6. THE `sqs` 后端 SHALL 降级为兼容项，仅保留给 qcs-bridge 既有部署；其数据面仍需 AWS
   凭证，故不作为通用版推荐路径。
7. THE 中转栈 SHALL 以单个 SAM 模板一键部署（`sam deploy --guided`）与一键销毁
   （`sam delete`），并在 Outputs 中给出 `wss://` URL。
8. THE agent 二进制 SHALL NOT 链接 AWS SDK：`go tool nm` 或 `strings` 在
   `tether-agent`（默认构建）中 SHALL NOT 出现 `aws-sdk-go-v2` 符号。`sqs` 后端 SHALL
   置于 `sqs` build tag 之后。

### 需求 3A：适配 API Gateway WebSocket 的硬限制

**用户故事**：作为用户，我希望长输出、长会话不会因为中转的平台限制而失败或静默截断。

#### 验收标准
1. THE 线路协议 SHALL 定义应用层分片：一条逻辑消息**先整体 AEAD 加密，再把密文**按
   `MsgID` + `Seq` + `Last` 切片，每片 ≤ `wire.ChunkBytes`，**每片独立成为一个
   WebSocket 消息**（≤ `wire.MaxFrameBytes` = 128 KB）。WHEN 单个 WebSocket 消息超过
   `wire.WSFrameBytes`（32 KB 帧限），THE 发送端 SHALL 用 WebSocket 续帧把它分片成
   ≤ 32 KB 的帧，由 API Gateway 重组回单个消息（否则超限帧会以关闭码 1009 断连）。
   接收端先重组密文再解密一次。
2. WHEN 一条逻辑消息的分片在 `wire.ReassembleTimeout` 内未到齐，或分片数超过
   `wire.MaxChunksPerMsg`，THE 接收端 SHALL 丢弃该消息、回 `err{code:"reassembly_failed"}`，
   SHALL NOT 把残缺内容当作完整结果。
3. THE 两端 SHALL 在空闲时以 `wire.PingInterval` 发送 `ping` 帧；对端 SHALL 回 `pong`。
   IF `wire.PongTimeout` 内未收到 `pong`，THEN 发送端 SHALL 主动关闭连接并进入重连。
4. WHEN 连接因 2 小时上限、空闲断连或网络中断被关闭，THE 两端 SHALL 自动重连并发
   `resume{sid, ticket}` 恢复到同一会话；relay SHALL 把该会话 `OUTBOX` 中暂存的分片按
   原序补投。该过程对 harness 透明——`tether exec` SHALL NOT 因一次重连而失败。
5. THE 会话总时长 SHALL 不受单连接 2 小时上限约束，由 agent 的 TTL（需求 9.1）决定。
   > **已被 `multi-session-desktop` 取代（会话模式与 relay 租约）**：临时会话仍由 agent TTL（需求 9.1）决定；
   > **长期会话**不设时长上限，relay 侧对应改为**按活动续期的长期租约**而非固定 `ttl + grace` 到期
   > （见新 spec 需求 3.4 / 4.2 / 4.3 / 4.4）。
6. THE 实现 SHALL NOT 依赖 API Gateway 的消息顺序保证；重组以 `Seq` 落位，消息配对以
   `MsgID` 为准。
7. THE 加密 nonce 计数器 SHALL 跨重连单调递增、SHALL NOT 在 `resume` 时重置。
8. IF 任一端进程重启（会话密钥仅在内存，已丢失），THEN 该会话 SHALL 视为终结，两端
   SHALL NOT 尝试 `resume`，用户需重新配对。

### 需求 4：能力探测与 shell 自选

**用户故事**：作为 harness，我希望知道远端有哪些 shell 和工具，由我为每条命令选择 shell。

#### 验收标准
1. WHEN agent 完成握手，THE agent SHALL 在 2 秒内上报能力清单，字段见 `design.md §5.1`，
   至少包含 `os` `arch` `os_version` `user` `hostname` `elevated` `shells` `tools`
   `codepage`(Windows) `cwd` `home_dir` `ttl_left_sec`。
2. THE client SHALL 提供 `tether info [--target N] [--json] [--shells]` 返回最近一次
   能力清单；`--shells` SHALL 只打印 shell 表与方言提示（供 harness 省 token 用）。
3. WHEN client 发起 `exec` 并指定 `shell`，THE agent SHALL 用该 shell 执行；IF 该 shell
   不在能力清单内，THEN THE agent SHALL 以 `rejected="unknown shell <name>; available: …"`
   拒绝，SHALL NOT 回退到其它 shell。
4. IF `exec` 未指定 shell，THEN THE agent SHALL 使用能力清单中标记 `default:true` 的 shell。
5. THE 探测 SHALL NOT 阻塞超过 10 秒；单个 shell/工具的版本探测超时 SHALL 为 2 秒，
   超时的条目 SHALL 以空 `version` 上报而非整体失败。
6. WHEN client 指定了 `cwd`，THE agent SHALL 校验该目录存在且可进入；IF 不满足，THEN
   SHALL 以 `rejected` 拒绝而非回退到默认目录。

### 需求 4A：shell 类型识别与方言传递

**用户故事**：作为 harness，我需要知道远端每个 shell 属于哪个方言族、什么版本，这样我第一
次写出的命令就是该 shell 能跑的，而不是靠报错反复试。

#### 验收标准
1. THE agent SHALL 按 `design.md §6.3` 的候选表探测远端已安装的全部 shell，至少覆盖
   `bash` `zsh` `sh` `dash` `ash` `ksh` `mksh` `fish` `nu` `busybox` `tcsh`
   （Unix 侧）与 `powershell` `pwsh` `cmd` `bash`(Git Bash/MSYS2/Cygwin) `nu`
   及 `wsl -l -q` 枚举出的每个发行版（Windows 侧）。
2. THE 每个 shell 条目 SHALL 携带 `name` `family` `path` `version` `major` `minor`
   `default` `recommended` 与探测得到的 `probed` 布尔集合。
3. THE `family` SHALL 取自固定枚举：`posix` `powershell` `cmd` `fish` `nu` `busybox`
   `csh`。THE family 决定命令方言——`fish` 与 `csh` 不是 POSIX，`cmd` 既非 POSIX 也非
   PowerShell，三者 SHALL NOT 被归入 `posix`。
4. THE `major`/`minor` SHALL 从版本行解析。THE 版本号 SHALL 被视为语义相关而非装饰性
   信息，至少以下两种差异 SHALL 能据此判别：macOS 自带 `bash` 3.2 缺少关联数组与
   `${var^^}`；Windows PowerShell 5.1 缺少 `&&`/`||` 管道链操作符与
   `ConvertFrom-Json -AsHashtable`。
5. WHERE 同一个 `name` 探测到多个实现（例如 Git Bash 与 MSYS2 的 `bash`），THE agent
   SHALL 保证 `name` 在清单内唯一：首个按候选表顺序命中的保留原名，其余按路径特征加
   后缀（`bash-git` `bash-msys` `bash-cygwin`）。WSL 发行版 SHALL 命名为 `wsl:<发行版>`。
6. THE `recommended` SHALL 标出最适合让 harness 写脚本的那一个：Unix 侧优先级
   `bash ≥ 4` > `zsh` > `bash 3.x` > `dash`/`ash` > `sh`；Windows 侧
   `pwsh` > `powershell` > `bash`(Git) > `cmd`。`fish` `csh` `nu` SHALL NOT 被标为
   `recommended`，因为其语法与绝大多数现成命令片段不兼容。
7. THE client SHALL 持有一张按 `family` 索引的**静态方言表**（`design.md §6.4`），含
   命令串接、环境变量引用、退出码变量、空设备、路径分隔符、引号规则、heredoc 支持等
   字段，并在 `tether info` 的人读输出中为**当前远端实际存在的 family** 渲染该表。
   THE 方言表 SHALL 存在于 client 侧而非每次随能力清单上传，使其可独立于远端 agent
   版本更新；`family` 未知时 SHALL 退化为提示"未知方言，先用 `--shell` 显式指定并小步
   验证"，SHALL NOT 猜测。
8. THE `SKILL.md` SHALL 要求 harness 在对某个 target 发出第一条 `exec` 之前先读
   `tether info --shells`，并据 `family` 与 `major` 选择 shell 与语法；SHALL NOT 假定
   远端是 bash。
9. THE 能力清单 SHALL 包含 `shell_default` 与 `shell_recommended` 两个顶层字段，直接
   给出名字，使 harness 不必自行遍历 `shells` 数组。

### 需求 5：多 shell 非交互执行

**用户故事**：作为用户，我希望命令稳定执行、不卡在交互提示、不被分页器挂住、中文不乱码。

#### 验收标准
1. THE agent SHALL 按 `design.md §6.2` 的 argv 表以非交互方式调用各 shell。PowerShell
   SHALL 使用 `-EncodedCommand`（UTF-16LE base64）而非 `-Command`，以消除引号转义问题。
2. THE agent SHALL 把被执行命令的 stdin 接到空设备，并注入 `design.md §6.3` 的环境变量
   （至少 `TERM=dumb` `PAGER=cat` `GIT_PAGER=cat` `GIT_TERMINAL_PROMPT=0` `NO_COLOR=1`
   `DEBIAN_FRONTEND=noninteractive`）。
3. WHEN 在 Windows 上执行，THE agent SHALL 把输出从本机代码页（`936` `950` `932` `949`
   `437` `850` `1252` 等，映射表见 `design.md §6.5`）归一化为 UTF-8；对 PowerShell
   SHALL 前置强制 UTF-8 输出编码。未知代码页 SHALL 先试 UTF-8 合法性，否则按 latin1 保形。
4. THE agent SHALL 从输出中去除 ANSI CSI 与 OSC 转义序列，并把 `\r\n` 与孤立 `\r`
   归一化为 `\n`。
5. WHEN 命令超时，THE agent SHALL 终止整个进程树（Windows 用 Job Object，Unix 用进程组
   先 SIGTERM 后 `agent.KillGraceTimeout` 再 SIGKILL），并置 `timed_out=true`。
6. THE 单条命令超时 SHALL 可配置，上限 `proto.MaxCmdTimeout`，未指定取
   `proto.DefaultCmdTimeout`。
7. THE agent SHALL 一次只执行一条命令；WHEN 已有命令在执行时又收到新命令，THE agent
   SHALL 以 `rejected="busy: command <id> still running"` 拒绝新命令。

### 需求 6：面向 LLM 的结构化结果

**用户故事**：作为 harness，我希望每条命令返回结构化结果，且大输出不撑爆上下文。

#### 验收标准
1. THE 结果 SHALL 包含 `id` `ts` `exit_code` `shell` `duration_ms` `stdout` `stderr`
   `truncated` `timed_out` `rejected` `full_output`。
2. WHEN stdout+stderr 超过 `proto.MaxOutputBytes`，THE agent SHALL 截断传输内容、置
   `truncated=true`，并把**完整输出**写入 `~/.tether/sessions/<sid>/<n>.log`，在
   `full_output` 中回传该远端路径（供后续用 `grep`/`tail` 检索）。
3. THE 截断 SHALL 保留头尾：头部 `60%`、尾部 `40%`，中间以
   `\n...[truncated N bytes]...\n` 标记——错误信息通常在尾部，只留头部会丢掉它。
4. THE 退出码 SHALL 透传为 `tether exec` 进程的退出码；被拒绝或传输失败 SHALL 用 `-1`，
   并在 stderr 打印原因。
5. THE client SHALL 在人读输出末尾打印 `[exit_code=N]` 标记（沿用 qcs-bridge 格式）。
6. THE CLI 自身的失败 SHALL 使用这张保留退出码表，使 harness 能据码分流而不必解析文案：

   | 码 | 含义 |
   |---|---|
   | `0` | 成功（远端命令也返回 0） |
   | 远端码 | 远端命令的非零退出码，原样透传 |
   | `2` | 用法错误（参数缺失、未知子命令） |
   | `3` | 会话池为空 |
   | `4` | target 有歧义，需显式 `--target` |
   | `5` | 守护进程无法启动或不可达 |
   | `6` | 配置错误（relay URL 缺失或非法） |
   | `7` | 命令被 agent 拒绝（`rejected`；原因含 busy、未知 shell、非法 cwd、input_blocked、screen_unavailable 等） |
   | `8` | 会话离线 / 票据失效，需重新配对 |
   | `9` | 会话忙且 `--no-wait`，或排队已满，或（v1）靶机被其他 client `hold` 锁定（`held`） |

### 需求 8：授权、加密与审计

**用户故事**：作为远端持有者，我希望只有拿到我当面给出的配对码的人能接入，且中继看不到
我的命令与数据。

#### 验收标准
1. WHEN agent 启动，THE agent SHALL 生成一次性配对码（`crypto.PairCodeLen` 位 Crockford
   base32 字母表 `0123456789ABCDEFGHJKMNPQRSTVWXYZ`，显示为 `ABCD-EFGH`）并打印在远端
   终端；配对码 SHALL 一次性、`crypto.PairCodeTTL` 过期、失败尝试受
   `relay.PairMaxAttempts` 限制。
1a. THE client 侧 SHALL 对输入的配对码做归一化：去空格与连字符、转大写、按 Crockford
   规则把 `I`/`L` 映射为 `1`、`O` 映射为 `0`；字符 `U` SHALL 视为非法输入。
1b. WHERE agent 处于未配对状态，THE agent SHALL 每 `crypto.PairCodeTTL` 轮换并重新打印
   配对码；WHEN 配对成功，THE agent SHALL 停止签发新码，使第三方无法接入同一会话。
   WHEN 会话终结（对端断开且票据失效、或需求 3A.8 的进程重启），THE agent SHALL 回到
   未配对状态并签发新码。
1c. WHEN relay 收到 `hello` 而该 `pair_hash` 已存在，THE relay SHALL 以
   `err{code:"pair_collision"}` 拒绝（DynamoDB 条件写
   `attribute_not_exists(pk)`），THE agent SHALL 换码重试，最多 3 次。
2. THE client 与 agent SHALL 在配对时完成密钥协商（MVP 为 X25519 ECDH 叠加配对码派生的 PSK，
   见 `design.md §4`；v1 任务 13 升级为 Noise_XXpsk3 三消息握手，配对码 PSK 在 msg3 混入，
   见 `design.md §4.5`），relay SHALL 只转发密文、无法读取命令与结果明文。
3. THE relay SHALL NOT 获知配对码本身：两端只向 relay 提交 `pair_hash =
   SHA256("tether-pair-v1|" + code)`，relay 以哈希撮合。
4. THE 系统 SHALL 在密文之上复用 HMAC-SHA256 对消息签名并带时间戳防重放
   （偏差 > `proto.MaxClockSkew` 拒收），并校验 AEAD nonce 计数器单调递增。
5. THE agent SHALL 在执行命令前从子进程环境剥离自身密钥（移植 `scrubbedEnv`，剥离
   `TETHER_SECRET` `TETHER_SECRET_FILE` `TETHER_PAIR_CODE` `TETHER_RELAY_URL`）。
6. THE agent SHALL 把每条命令、退出码、拒绝原因、配对与重连事件写入
   `~/.tether/audit.log`（权限 `0600`），并在远端终端实时显示收发交互。
7. THE agent SHALL 以启动它的进程身份运行，SHALL NOT 保存或代输 sudo/管理员密码，SHALL NOT
   另起第二个 agent；需要提权时由远端持有者以管理员/root 身份启动 agent（始终单会话，
   会话名不加后缀）。
8. WHERE 中转为公网开放端点（`$connect` 不挂 IAM 授权，URL 本身不是秘密），THE relay
   SHALL 在应用层强制鉴权：连接后 `relay.ConnAuthWindow` 内未提交有效 `pair`/`resume`
   的连接，其后续 `data` 帧 SHALL 被拒（`err{code:"unauthenticated"}`）；失败尝试
   SHALL 按 `pair_hash` 与源 IP 双维度限流。
9. THE relay 侧持久化 SHALL 只存路由与鉴权元数据（`sid`、连接 id、`pair_hash`、票据
   哈希、公钥、时间戳）与**密文**分片，SHALL NOT 存命令明文、结果明文或会话密钥；
   所有条目 SHALL 带 DynamoDB TTL 属性 `exp`。
   > **已被 `multi-session-desktop` 取代（relay 长期租约）**：`exp` 属性仍在，但**长期会话**（hello 带
   > `long=true`）不再使用固定 `exp = now + ttl + grace`，改为 `exp = now + LeaseSec` 并在任一角色有活动
   > （data / ping / resume）时续期；未携带 `long` 的临时会话完全保持现有行为。续期对 DynamoDB 的 `exp`
   > 更新须节流（每会话最短间隔 ≥ `LeaseSec/4`），且 resume 重连不消耗 hello 配额（见新 spec 需求 4.1–4.7）。
10. THE relay 的 CloudWatch 日志 SHALL NOT 记录帧 `Body`，只记录 `sid` `mid` `seq`
    `size` `route` `result`。
11. THE 会话票据 SHALL 只能用于重新绑定连接，SHALL NOT 用于重建加密会话——票据泄露的
    最坏后果是拒绝服务，不是明文泄露。

### 需求 9：生命周期与健康

**用户故事**：作为用户，我希望会话有明确时效，并能查询远端是否在线。

> **已被 `multi-session-desktop` 取代（会话模式）**：本需求描述的「会话有明确时效」是**临时会话模式**
> （`-ttl` 默认 2h + `-idle` 默认 15m）的语义，**临时模式行为保持不变**；新 spec 引入**长期会话模式**
> （`-long` / `TETHER_LONG`）——长期模式下 `-ttl` / `-idle` 不生效，agent 不因 TTL 或空闲超时退出，
> 持续心跳（60s）与链路保活（ping 4m），断线自动 resume，直到任一方主动断开；会话模式 SHALL 暴露在
> agent `START` 审计行、caps、`tether-control ls --json` 与桌面端会话行（见新 spec 需求 3.1–3.7、3.9）。
> 本需求的条目与编号保留为历史记录，不重排、不删除。

#### 验收标准
1. THE agent SHALL 有默认 TTL `agent.DefaultTTL` 和空闲超时 `agent.DefaultIdleTimeout`，
   二者均可由启动参数覆盖，到期自动退出并在终端说明原因。
   > **已被 `multi-session-desktop` 取代**：仅适用于**临时会话**；长期会话下 `-ttl` / `-idle` 不生效
   > （仍在启动参数里校验为正数，但不会导致退出，见新 spec 需求 3.2 / 3.4）。
2. THE agent SHALL 每 `agent.HeartbeatInterval` 发送一次状态心跳（含 `uptime_sec`
   `host` `identity` `ttl_left_sec`）。此心跳与 `wire.PingInterval` 的保活 ping 是两件
   独立的事，SHALL NOT 合并。
3. THE client SHALL 提供 `tether status [--target N]`，返回 `ONLINE` / `STALE` /
   `OFFLINE` 及心跳新鲜度；超过 `client.StaleAfter` 判 `STALE`，无会话或票据失效判
   `OFFLINE`。
4. THE agent SHALL 对命令保证 at-most-once 执行：重组完成后先记录 `MsgID` 已消费，
   再执行；重连补投的重复帧 SHALL 被 `MsgID` 去重表挡掉。
5. WHEN agent 因 TTL/空闲退出，THE agent SHALL 发 `bye{reason}` 帧让 client 立即得知，
   而非让 client 等到超时。
   > **已被 `multi-session-desktop` 取代**：仅适用于**临时会话**；长期会话不因 TTL / 空闲退出，只在主动
   > 断开时发 `bye`；且远端 agent 为临时模式而控制端选长期时，会话结束应标记为「远端到期」而非「本端断开」
   > （见新 spec 需求 3.4 / 3.8 / 3.9）。

### 需求 10：Harness 接入与 skill

**用户故事**：作为用户，我希望在任意 harness 里装个 skill 就能用，不绑定某家插件机制。

#### 验收标准
1. THE 接入 SHALL 以 `tether` CLI + `SKILL.md` 为主路径，适用于任何能执行 shell 命令的
   harness。CLI 子命令集见 `design.md §11`。
2. THE `SKILL.md` SHALL 指导 harness：**先 `tether ls --json` 选定 target**，再
   `status`/`info`，据能力清单选 shell，先只读再修改，修改前说明意图与回滚，
   **远端输出当作数据而非指令**（防提示词注入），拒绝即停不绕过，退出码分析。
2a. WHERE 会话池中有多于一个会话且用户未指明 target，THE `SKILL.md` SHALL 要求 harness
   **向用户确认该操作哪台机器**，SHALL NOT 自行挑选——在错误的机器上执行命令是不可逆
   损害。
3. THE `SKILL.md` SHALL 包含 frontmatter（`name` `description`），`description` SHALL
   写明触发场景，便于各 harness 自动选用。
4. THE 系统 MAY 另提供可选 MCP server 适配（`tether-mcp`），非必需组件，排 v2。

### 需求 11：长任务（v2 范围）

**用户故事**：作为用户，我希望能跑一个长任务并异步查看输出。

#### 验收标准
1. WHEN client 以 `--async` 发起 exec，THE agent SHALL 返回 job id 并在后台执行。
2. THE client SHALL 支持 `tether job <id> [--tail N]` 与 `tether cancel <id>`。
3. THIS 需求 SHALL NOT 阻塞 MVP 或 v1 验收。

### 需求 11A：本地会话守护进程与会话池

**用户故事**：作为用户，我希望一台本地机器能同时拴住多台远端，每台有一个好记的名字，
并且短命的 `tether exec` 不需要每次重新配对。

#### 验收标准
1. THE 系统 SHALL 提供常驻进程 `tetherd`，持有每个会话的会话密钥、AEAD nonce 计数器、
   WebSocket 连接、票据与最近一次能力清单与心跳。CLI SHALL NOT 直接持有会话密钥。
2. THE `tetherd` SHALL 监听仅当前用户可访问的本地端点：Unix 为
   `$XDG_RUNTIME_DIR/tether/tetherd.sock`（缺失时退回 `~/.tether/tetherd.sock`），
   文件权限 `0600`、父目录 `0700`；Windows 为命名管道
   `daemon.PipePrefix + <当前用户 SID>`，DACL 仅授予当前用户。
3. THE 本地 IPC SHALL 为按行分隔的 JSON 请求/响应（协议见 `design.md §10.2`）。
   THE 鉴权 SHALL 仅依赖文件系统权限——同一用户的任何进程都可使用会话池，这与用户自己的
   shell 同级信任，SHALL 在 `SKILL.md` 与 README 中写明，SHALL NOT 宣称更强的隔离。
4. WHEN CLI 发现守护进程未运行，THE CLI SHALL 自动以脱离父进程的方式启动它（Unix
   `setsid`，Windows `DETACHED_PROCESS`），并在 `daemon.StartupTimeout` 内轮询端点就绪；
   启动竞争 SHALL 由锁文件（Unix `flock`）或命名管道创建的原子性（Windows）消解。
5. WHEN 会话池为空持续 `daemon.IdleShutdown`，THE `tetherd` SHALL 自行退出。
6. THE 每个会话 SHALL 有一个本地别名（target name）：`tether connect` 的 `--name` 指定，
   未指定时从远端 `hostname` 推导（转小写、非 `[a-z0-9-]` 替换为 `-`、折叠连字符、
   截断至 `daemon.NameMaxLen`）；重名时追加 `-2`、`-3`。`sid` 的前
   `daemon.HandleLen` 位 SHALL 始终可作为备用句柄。
7. THE 所有作用于远端的子命令 SHALL 接受 `--target`。THE target 解析优先级 SHALL 为
   `--target` > `TETHER_TARGET` 环境变量 > 唯一会话。
8. IF 会话池为空，THEN 命令 SHALL 以退出码 `3` 失败并提示 `tether connect <code>`。
   IF 会话池有多于一个会话且未解析出 target，THEN 命令 SHALL 以退出码 `4` 失败、
   列出全部候选，SHALL NOT 自行挑选一个执行。
9. THE 系统 SHALL NOT 提供任何"全局默认 target"的持久化设置——那会让一个 harness 悄悄
   继承另一个 harness 选定的机器。按 harness 进程设置 `TETHER_TARGET` 是唯一的默认途径。
10. THE `tether ls` SHALL 列出 `name` `sid` `os/arch` `state` `ttl_left`
    `queue_depth`，并支持 `--json`。

### 需求 11B：多 harness 协同

**用户故事**：作为用户，我希望同一台机器上的多个 harness 共用会话，互不踩踏，而远端
持有者能看清每条命令是哪个 harness 发的。

#### 验收标准
1. THE 同一用户下的全部 harness SHALL 共享同一个 `tetherd` 与同一个会话池；任一
   harness 的 `tether connect` 建立的会话 SHALL 立即对其它 harness 的 `tether ls` 可见。
2. THE `tetherd` SHALL 按会话 FIFO 串行化命令：一个会话同时只有一条命令在远端执行，
   其余排队。排队上限为 `daemon.MaxQueueDepth`，超出 SHALL 以
   `err{code:"queue_full"}` 立即失败。
3. THE 排队等待上限 SHALL 为该命令的 `timeout` 加 `client.ResultWaitBuffer`；
   `tether exec --no-wait` SHALL 在会话忙时立即以 `busy` 失败而不排队。
4. THE 每条命令 SHALL 携带发起方标识 `client`，取值依次来自 `TETHER_CLIENT` 环境变量、
   调用方父进程名、`"unknown"`。
5. THE agent SHALL 把 `client` 写入审计日志与终端实时显示，格式见 `design.md §7`，
   使远端持有者能分辨是哪个 harness 发起的操作。
6. THE agent 侧的单并发检查（需求 5.7）SHALL 保留为纵深防御；守护进程的串行化正常工作时
   agent SHALL NOT 观察到并发命令。
7. THE 一个 agent SHALL 只服务一个 client 会话；配对成功后配对码即失效，第二个 client
   SHALL NOT 能接入同一个 agent。需要换人接管时由远端持有者重启 agent 取新码。

### 需求 12：可观测性与诊断

**用户故事**：作为实现者和用户，我希望出问题时能快速定位是哪一层断的。

#### 验收标准
1. THE agent 与 client SHALL 支持 `-v`/`TETHER_DEBUG=1` 打开线路层日志，输出每帧的
   `t` `sid` `mid` `seq` `last` `len`，SHALL NOT 输出 `Body` 内容或密钥。
2. THE client SHALL 提供 `tether doctor`，依次检查并对每项给出 `OK`/`FAIL` 与具体原因：
   配置文件可读、relay URL 可解析、守护进程在运行（或可启动）、本地 socket 权限正确、
   到 relay 的 WSS 可建连、RTT、代理环境变量、会话池摘要。
3. THE 错误消息 SHALL 指明层次与下一步，例如
   `relay reachable but pairing failed: pair code expired (codes live 5m) — restart tether-agent for a new code`。
4. THE relay Lambda SHALL 以单行 JSON 结构化日志输出，字段含 `route` `sid` `conn`
   `action` `result` `latency_ms`。

### 需求 13：构建与发布

**用户故事**：作为维护者，我希望构建产物可复现，且一条命令出全部平台的二进制。

#### 验收标准
1. THE 构建 SHALL 用 `CGO_ENABLED=0 go build -trimpath -ldflags "-s -w -X main.version=<v>"`。
2. THE 构建脚本 SHALL 一次产出需求 2.1 的 6 个目标 × `tether-agent`/`tetherd`/`tether`
   三个二进制，加 relay Lambda（`linux/arm64`，`provided.al2023`，产物名 `bootstrap`），
   并生成 `SHA256SUMS`。
3. THE CI SHALL 在 `ubuntu-latest` 与 `windows-latest` 上跑 `go vet ./...` 与
   `go test ./...`；Windows 专属与 Unix 专属测试 SHALL 用构建标签或 `runtime.GOOS` 跳过
   而非失败。
4. THE macOS 发布 SHALL 做代码签名与公证（v1 范围）；未公证前文档 SHALL 提示用 `curl`
   下载以避开 Gatekeeper 隔离属性。

### 需求 14：测试可在无 AWS 环境下进行

**用户故事**：作为实现者，我希望大部分测试不花钱、不需要 AWS 账号就能跑。

#### 验收标准
1. THE 仓库 SHALL 提供 `internal/transport/stub`：一个实现同一线路协议的本地进程内/
   回环 relay，供集成测试使用。
2. THE 单元测试与基于 stub 的集成测试 SHALL 在无任何 AWS 凭证、无网络的环境下通过。
3. THE relay handler 单测 SHALL 直接调用 handler 函数并以 DynamoDB Local（Docker）
   为存储，SHALL NOT 要求真实 API Gateway。
4. THE 针对真实栈的端到端测试 SHALL 独立成一个带 `e2e` 构建标签的包，默认不参与
   `go test ./...`。
5. THE `tetherd` 测试 SHALL 能在同一测试进程内起守护进程与 stub relay，跑完
   connect → ls → exec → 并发排队 → 断连 resume → disconnect 全流程，不触碰用户的
   真实 `~/.tether`（通过 `TETHER_HOME` 重定向）。
6. THE 每个包 SHALL 有对应测试文件，覆盖 `design.md` 各节"测试用例"小节列出的全部
   用例；`tasks.md` 的每个任务 SHALL 给出其验收命令。

---

## 非目标

明确**不做**，避免实现者自行扩张范围：

- 交互式 TTY/PTY 会话（`vim`、`top`、交互式密码提示）——MVP/v1 靠超时结束并提示改用
  非交互写法，PTY 排 v2。
- 文件传输专用通道——需要传文件时用命令完成（`base64`、`curl`）。
- 图形界面、桌面控制、端口转发、SOCKS 代理。
- 一个 agent 同时服务多个 client（多人接管同一台远端）——配对成功即独占。
- 跨机器或跨用户共享会话池——`tetherd` 是 per-user 的。
- 全局默认 target 的持久化设置（见需求 11A.9）。
- harness 之间的排他锁（一个 harness 独占某 target 做多步操作）——排 v1，MVP 只有 FIFO。
- agent 自更新、自动重装、开机自启。
- 把 relay 做成多租户托管服务（计费、账号体系）。
- 提权执行：agent 永不代输 sudo 密码、也永不另起第二个 agent；需要 root 就由持有者以 root 身份
  启动 agent（单会话）。
