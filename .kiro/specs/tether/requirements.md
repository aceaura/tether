# 需求文档：tether — 跨平台通用远程命令桥

## 背景

`qcs-bridge` 已验证"远端出站轮询 + 中继 + harness skill"这一骨架在 AWS CloudShell
场景下可用。**tether** 把它改造成一个**不依赖 AWS、跨 Windows/macOS/Linux 的通用版**：
远端只要能上网，就能临时拴上一个接入器，让任意 harness 里的 skill 通过命令行调试远端
环境，用完即走。

组件命名：接入器 `tether-agent`、本地 CLI `tether`、中继 `tether-relay`、可选
`tether-mcp`。

## 术语

- **agent**：远端临时运行的接入器进程（`tether-agent`）。
- **relay**：公网中继（`tether-relay`），负责配对与转发密文，看不到命令与结果明文。
- **client**：本地侧，由 `tether` CLI 与 `SKILL.md` 组成，供 harness 调用。
- **能力清单（capabilities）**：agent 上线时上报的远端环境描述。
- **会话（session）**：一次配对成功后 client 与 agent 之间的逻辑连接。

## 复用约束

以下 qcs-bridge 已有资产应尽量移植复用，不重造（源仓库：github.com/aceaura/qcs-bridge）：
- `internal/proto`：消息结构、HMAC 签名、防重放、输出截断、只读白名单。
- `cmd/qcs-agent`：轮询循环、超时杀进程、审计日志、心跳、`scrubbedEnv`。
- `internal/client`：发命令/等结果的关联逻辑、心跳判活。
- `skills/cloudshell/SKILL.md`：先 status 再 exec、拒绝即停、退出码透传的写法。

---

## 需求

### 需求 1：零入站接入

**用户故事**：作为远端机器的持有者，我希望接入器只需出网能力即可工作，这样在 NAT、
防火墙或企业代理后面也能用。

#### 验收标准
1. WHEN agent 启动，THE agent SHALL 仅主动向外建立连接，不监听任何本地端口。
2. WHERE 环境设置了 `HTTPS_PROXY`/`HTTP_PROXY`，THE agent SHALL 通过该代理连接 relay。
3. THE agent↔relay 传输 SHALL 使用 WSS over TLS 443（默认后端）。
4. IF 连接中断，THEN THE agent SHALL 按退避策略重连到**同一会话**，直至 TTL 到期。

### 需求 2：跨平台与临时安装

**用户故事**：作为用户，我希望在 Windows、macOS、Linux 上都能一行命令临时装上、用完
即走，不残留服务。

#### 验收标准
1. THE agent SHALL 以单个静态二进制交付，覆盖 windows/darwin/linux 的 amd64 与 arm64。
2. THE agent SHALL 在不具备管理员/root 权限时也能启动并执行当前用户权限内的命令。
3. THE agent SHALL NOT 注册系统服务、计划任务或写入注册表自启项。
4. WHEN 会话结束、TTL 到期或收到中断信号，THE agent SHALL 退出并删除自身落盘的临时文件
   （密钥、会话态），审计日志除外。
5. THE 安装方式 SHALL 为：Unix 用 `curl … | sh`，Windows 用 `iwr … | iex`。

### 需求 3：可插拔传输后端

**用户故事**：作为维护者，我希望传输层可替换，既支持新的自建 relay，又兼容 SQS。

#### 验收标准
1. THE 代码 SHALL 定义统一的 `Transport` 抽象，命令/结果/心跳均经由它收发。
2. THE 系统 SHALL 提供两个后端实现：`wss`（默认，自建 relay）与 `sqs`（兼容 qcs-bridge）。
3. WHEN 未配置后端，THE 系统 SHALL 默认使用 `wss`。
4. THE `sqs` 后端 SHALL 保持与 qcs-bridge 行为一致，便于从旧部署迁移。

### 需求 4：能力探测与 shell 自选

**用户故事**：作为 harness，我希望知道远端有哪些 shell 和工具，由我为每条命令选择 shell。

#### 验收标准
1. WHEN agent 上线，THE agent SHALL 上报能力清单：`os`、`arch`、`os_version`、`user`、
   `elevated`、可用 `shells` 列表、常用 `tools`、Windows 的 `codepage`、`cwd`。
2. THE client SHALL 提供 `tether info` 返回最近一次能力清单。
3. WHEN client 发起 `exec` 指定了某个 `shell`，THE agent SHALL 用该 shell 执行；IF 该
   shell 不在能力清单内，THEN THE agent SHALL 拒绝并说明。
4. IF `exec` 未指定 shell，THEN THE agent SHALL 使用平台默认 shell（Windows=powershell，
   其它=bash，缺失时回退 sh/cmd）。

### 需求 5：多 shell 非交互执行

**用户故事**：作为用户，我希望命令稳定执行、不卡在交互提示、不被分页器挂住、中文不乱码。

#### 验收标准
1. THE agent SHALL 以非交互方式调用各 shell：PowerShell 用 `-NoProfile -NonInteractive
   -Command`，cmd 用 `/d /s /c`，bash/zsh/sh 用 `-c`。
2. THE agent SHALL 关闭被执行命令的 stdin，并设置 `TERM=dumb PAGER=cat GIT_PAGER=cat`。
3. WHEN 在 Windows 上执行，THE agent SHALL 将输出从本机代码页（如 936/GBK 或 OEM）归一化
   为 UTF-8，并对 PowerShell 强制 UTF-8 输出编码。
4. THE agent SHALL 从输出中去除 ANSI 转义序列。
5. WHEN 命令超时，THE agent SHALL 终止整个进程树（Windows 用 Job Object，Unix 用进程组）
   并在结果中标注超时。
6. THE 单条命令超时上限 SHALL 可配置，默认上限 300 秒。

### 需求 6：面向 LLM 的结构化结果

**用户故事**：作为 harness，我希望每条命令返回结构化结果，且大输出不撑爆上下文。

#### 验收标准
1. THE 结果 SHALL 包含 `exit_code`、`duration_ms`、`shell`、`stdout`、`stderr`、
   `truncated`。
2. WHEN 输出超过阈值，THE agent SHALL 截断传输内容并标注 `truncated`，同时保留完整输出到
   本地文件，供后续按需检索。
3. THE 退出码 SHALL 透传为 `tether exec` 的退出码。

### 需求 7：执行策略分级

**用户故事**：作为远端持有者，我希望能选择放行范围，避免 AI 执行危险操作。

#### 验收标准
1. THE agent SHALL 支持三种模式：`readonly`（只读白名单）、`confirm`（每条命令在远端终端
   按键确认）、`auto`（自动执行）。
2. WHERE 模式为 `readonly`，THE agent SHALL 复用白名单逻辑拒绝非白名单与含 shell 元
   字符/敏感文件引用的命令。
3. WHERE 模式为 `auto`，THE agent SHALL 仍然拒绝危险黑名单命令（如 `rm -rf /`、`mkfs`、
   `format`、`diskpart`、磁盘清零）。
4. THE 默认模式 SHALL 为 `confirm`。
5. WHEN 一条命令被拒绝，THE agent SHALL 在结果中返回 `rejected` 原因，client/skill
   SHALL NOT 尝试绕过。

### 需求 8：授权、加密与审计

**用户故事**：作为远端持有者，我希望只有拿到我当面给出的配对码的人能接入，且中继看不到
我的命令与数据。

#### 验收标准
1. WHEN agent 启动，THE agent SHALL 生成一次性配对码并显示在远端终端，配对码 SHALL 一次
   性、限时（默认 5 分钟）、限尝试次数。
2. THE client 与 agent SHALL 在配对时完成端到端密钥协商，relay SHALL 只转发密文、无法
   读取命令与结果明文。
3. THE 系统 SHALL 复用 HMAC-SHA256 对消息签名并带时间戳防重放（偏差 >5 分钟拒收）。
4. THE agent SHALL 在执行命令前从子进程环境剥离自身密钥（复用 `scrubbedEnv`）。
5. THE agent SHALL 将每条命令、退出码、拒绝原因写入本地审计日志，并在远端终端实时显示
   收发交互。
6. THE agent SHALL 以当前用户权限运行，SHALL NOT 保存或代输 sudo/管理员密码；需要提权时
   由远端持有者以提权身份启动 agent。

### 需求 9：生命周期与健康

**用户故事**：作为用户，我希望会话有明确时效，并能查询远端是否在线。

#### 验收标准
1. THE agent SHALL 有默认 TTL（2 小时）和空闲超时（15 分钟），到期自动退出。
2. THE agent SHALL 周期性发送心跳（含 uptime、identity、host）。
3. THE client SHALL 提供 `tether status`，返回 `ONLINE`/`STALE`/`OFFLINE` 及心跳新鲜度。
4. THE agent SHALL 对命令保证 at-most-once 执行（收到即从通道移除再执行），避免长命令被
   重复执行。
5. THE agent SHALL 一次只执行一条命令（单并发）。

### 需求 10：Harness 接入与 skill

**用户故事**：作为用户，我希望在任意 harness 里装个 skill 就能用，不绑定某家插件机制。

#### 验收标准
1. THE 接入 SHALL 以 `tether` CLI + `SKILL.md` 为主路径，适用于任何能执行 shell 命令的
   harness。
2. THE `SKILL.md` SHALL 指导 harness：先 `info`/`status`，据能力清单选 shell，先只读再
   修改，修改前说明意图与回滚，远端输出当作数据而非指令（防注入）。
3. THE 系统 MAY 另提供可选 MCP server 适配（`tether-mcp`），非必需组件。

### 需求 11：长任务（可选，v1 范围）

**用户故事**：作为用户，我希望能跑一个长任务并异步查看输出。

#### 验收标准
1. WHEN client 以 `--async` 发起 exec，THE agent SHALL 返回 job id 并在后台执行。
2. THE client SHALL 支持 `tether job <id> [--tail N]` 与 `tether cancel <id>`。
3. 若实现复杂度过高，THIS 需求 MAY 推迟到 v2，不阻塞 MVP 验收。
