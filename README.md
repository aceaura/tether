# tether

跨平台通用远程命令桥：在远端（Windows / macOS / Linux）临时拴上一个接入器，
远端只需能上网，即可让任意 harness 里的 skill 通过命令行调试、排查远端环境。
用完即走，不残留服务。

## 一键安装

无需 root / 管理员，自动识别系统与 CPU 架构（amd64 / arm64），下载后逐个核对 SHA256。

**本地（harness 所在机器）**：安装 `tether-control` + `tether-control-daemon`

Linux / macOS：

```bash
curl -fsSL https://raw.githubusercontent.com/aceaura/tether/main/infra/install.sh | sh
```

Windows（PowerShell）：

```powershell
irm https://raw.githubusercontent.com/aceaura/tether/main/infra/install.ps1 | iex
```

**远端（被调试的主机）**：安装 `tether-agent`

Linux / macOS：

```bash
curl -fsSL https://raw.githubusercontent.com/aceaura/tether/main/infra/install.sh | sh -s -- agent
```

Windows（PowerShell）：

```powershell
$env:TETHER_COMPONENT='agent'; irm https://raw.githubusercontent.com/aceaura/tether/main/infra/install.ps1 | iex
```

装完后远端运行 `tether-agent` 得到配对码，本地运行 `tether-control connect <配对码>`。
更多选项见下方[安装选项](#安装选项)。

**远端需要管理员权限时**：在远端普通 PowerShell 里执行下面一行。未提权时会自动弹 UAC（由远端持有者点「是」），在管理员窗口里完成安装并启动 agent；已提权则直接执行。会话名自动取本机主机名，始终只有这一个会话：

```powershell
$c='$env:TETHER_COMPONENT=''agent''; irm https://raw.githubusercontent.com/aceaura/tether/main/infra/install.ps1 | iex; tether-agent -name "$(hostname)"'; if(([Security.Principal.WindowsPrincipal][Security.Principal.WindowsIdentity]::GetCurrent()).IsInRole([Security.Principal.WindowsBuiltInRole]::Administrator)){iex $c}else{$e=[Convert]::ToBase64String([Text.Encoding]::Unicode.GetBytes($c)); Start-Process powershell -Verb RunAs -ArgumentList '-NoExit','-NoProfile','-EncodedCommand',$e}
```

提权分支用 `-EncodedCommand` 传命令：`-Command` 经 `Start-Process` 会剥掉内层双引号，把带引号的参数拆成两个（报 `flag provided but not defined`）；`-NoExit` 保留窗口以便查看报错或配对码。若所在网络缓存了旧的 latest 资产（表现为版本号不对），在 `$c` 里加 `$env:TETHER_VERSION=''v0.2.0''; ` 固定走 tag 地址。

Linux / macOS 对应为（`sudo` 会重置 PATH 和 HOME，所以用绝对路径并显式传 relay）：

```bash
sudo "$(command -v tether-agent)" -relay "$(sed -n 's/^TETHER_RELAY_URL=//p' ~/.tether/config)" -name "$(hostname)"
```

> 源起：由 [`qcs-bridge`](https://github.com/aceaura/qcs-bridge)（AWS CloudShell 专用，
> SQS 后端）演进而来，抽象出可插拔传输层，中转改用 **Lambda WS 模式**（API Gateway
> WebSocket + Lambda + DynamoDB，无常驻进程），并新增配对授权、端到端加密、能力探测与
> 多 shell 适配。qcs-bridge 继续作为 AWS 专用特例存在。

```
 本地(harness)        ┌─── Lambda WS 中转（运营者 AWS 账号，无常驻进程）───┐      远端主机
  skill: SKILL.md     │  API Gateway WebSocket  $connect/$disconnect/$default│   tether-agent
   └─ tether-control CLI ─WSS─▶  │                                           ◀WSS─ (临时进程)
        (本地密钥/     │      Lambda ──▶ DynamoDB（会话/连接/配对码哈希）     │    ├─ 配对+E2E 握手
         输出落盘)     │          └──▶ PostToConnection 投递给对端           │    ├─ 能力探测
                      └──────────────────────────────────────────────────────┘    ├─ 多 shell 执行器
        ◀══════ 端到端加密：Lambda 与 DynamoDB 只见密文与路由元数据 ══════▶        ├─ 键鼠注入 / 截屏
                                                                                  └─ 审计日志 / 实时显示
```

两端只需要一个 `wss://` URL，**不需要 AWS 凭证或 SDK**；AWS 凭证只在部署中转栈时用一次。

## 组件

| 二进制 / 栈 | 运行位置 | 说明 |
|---|---|---|
| `tether-agent` | 远端临时进程 | 配对、能力探测、多 shell 执行、心跳、审计 |
| `tether-control` | 本地（harness 调用） | CLI：`connect` / `ls` / `info` / `status` / `exec` / `input` / `screen` / `hold` / `release` / `disconnect` / `doctor` / `which` / `daemon-stop` |
| `tether-control-daemon` | 本地守护进程 | 会话池持有者，CLI 按需自动拉起，空闲自退 |
| `relay-lambda/` | 运营者 AWS 账号 | 默认中转：WS API + 3 个 Lambda + DynamoDB，一键 SAM 部署/销毁 |
| `tether-relay` | 公网或内网（可选） | 自建单进程中继，与 Lambda 栈同一线路协议 |
| `tether-mcp` | 本地（v2 规划） | MCP server 适配，非必需 |

## 中转为什么选 Lambda WS

零运维、空置零成本、按消息数与连接分钟数计费。代价是要自己适配 API Gateway 的三个硬
限制——消息 128 KB / 帧 32 KB、空闲 10 分钟断连、单连接最长 2 小时——这些在
`internal/wire` 里用应用层分片、每 4 分钟固定 ping 与票据重连解决，对 harness 透明。业务流量不会延后
ping；relay 仅在调用方绑定关系和会话记录都存在时回 pong，记录缺失回 `session_not_found`，避免界面继续显示已连接。
临时与长期 agent 都会因 relay 记录异常丢失而重新配对，临时会话的 TTL / 空闲自然到期和主动 bye 除外。分片块取
90000 B（base64 后 120256 B < 128 KB），写侧再把超过 32 KB 的消息拆成 WebSocket 续帧，
避免 API Gateway 以 1009 关闭连接；相比 16 KiB 块消息数减少约 5.5×。

> 跨境链路提示：从中国大陆直连海外 relay 时，大传输（如 `screen` 高分辨率重传）的
> 下行吞吐可能低至 ~13 KB/s，导致 75s 等待超时（小消息不受影响）。这是链路拥塞而非协议
> 问题——给 CLI/daemon 设 `HTTPS_PROXY=http://127.0.0.1:7897`（Clash 等本地代理）走代理
> 出口后，level 1/3 截屏可在 ~3s 内完成。

## 快速上手

```bash
# 0) 运营者部署中转（一次性，需要 AWS 凭证）
bash infra/build.sh v0.1.0 && cd relay-lambda && sam deploy --guided   # Outputs 给出 wss:// URL

# 1) 远端临时装接入器（无需 root，用完即走；见顶部「一键安装」）
curl -fsSL https://raw.githubusercontent.com/aceaura/tether/main/infra/install.sh | TETHER_RELAY_URL=wss://… sh -s -- agent
tether-agent                               # 终端打印配对码 ABCD-EFGH

# 2) 本地配对并执行
tether-control connect ABCD-EFGH --name lab
tether-control ls --json
tether-control info --shells --target lab
tether-control exec --target lab -- "echo hello"
tether-control input --target lab -- key:ctrl+a text:hello   # 键鼠注入（事件语法见 SKILL §22）
tether-control screen --target lab --o shot.png              # 单张截屏，sha256 校验+原子写
tether-control screen --target lab --level 2 --o zoom.png    # 看不清时分级重传（0..3）
tether-control disconnect --target lab
```

**选靶句柄**：`--target` 接受 `connect --name` 的别名或 sid 前 8 位。别名不会占用别的会话的 sid 句柄
（撞上时自动改名，以 `connect` 回显的最终别名为准）；若别名与另一条会话的 sid 句柄相同，`--target`
报 exit 4 歧义并列出候选，不会静默挑一条。细则见 SKILL §5。

**子命令帮助**：`tether-control <子命令> -h`（或 `-help` / `--help`）只打印该子命令的 flag 清单并以
**exit 0** 退出，**绝不执行命令本身**——`doctor -h` 不跑自检、`daemon-stop -h` 不停 daemon、
`daemon -h` 不起 daemon，其余子命令也不连 daemon。`exec` / `input` 的 `--` 之后的 `-h` 属于远端命令
（`exec -- -h` 是在远端跑帮助），未知 flag 仍是 exit 2。

键鼠与截屏的平台支持：Windows 原生 API；macOS 需辅助功能/屏幕录制授权；Linux 仅 X11
（xdotool + scrot 等候选工具），Wayland 不支持。

会话分 **gui / shell 两种模式**：agent `-mode auto|gui|shell`（默认 auto 自动探测图形
会话），配对后 `connect`/`info` 输出 `mode`。gui 模式键鼠+截屏+exec 全量可用；shell 模式
（服务/无头 SSH/无 DISPLAY）仅 exec，input/screen 以 `shell_mode` 原因预检拒绝。截屏在
远端按四级画质阶梯做 PNG 无损降采样：默认 level 0「长边 ≤1568px + ≤256KiB」（文字锐利、
体积适配视觉模型）；看不清时 `--level 1/2/3` 显式重传逐级提升（2048px/1MiB →
3136px/2MiB → 原图/4MiB 硬上限）。线路协议现为 v3（大帧分片），**不向后兼容**：
relay/CLI/agent 须同版部署，旧版端点握手即被 `bad_version` 拒绝。

### 会话时长：临时 / 长期两种会话模式

| 模式 | agent | relay 侧会话记录 |
|---|---|---|
| **临时**（默认） | 受 `-ttl`（默认 2h）+ `-idle`（默认 15m）双时长限制，到期以 `ttl_expired` / `idle_timeout` 退出 | `exp = now + ttl + grace`，到期后 resume 即 `session_not_found`（行为不变） |
| **长期** | `-long`（env `TETHER_LONG`）：不设 TTL / 空闲上限、持续心跳、断线自动 resume（指数退避 + 抖动）；resume 被 relay 永久拒绝（`session_not_found` / `bad_ticket`）时**自动重新配对**（轮换新配对码）；遇 `rate_limited` / `unauthenticated` 退避到配额窗口之后重试，**不退出进程**，直到一方主动断开 | 按活动续期（剩余 < lease/2 才续期）、双方 detached 超 grace 才回收、`bye` 立即回收 |

- 两种模式均每 4 分钟固定向 relay 发 ping 校验会话存在性。relay 会话记录异常丢失时，agent 重新配对并轮换新配对码；
  临时会话的 TTL / 空闲自然到期、主动停止和 peer bye 不重配。
- `-ttl` / `-idle` 在 `-long` 下**不生效**（仍校验为正数）；`-pair-ttl` 不变。
- 线路协议**仍是 v3**，`Frame` 新增可选字段 `long`（`json:"long,omitempty"`）：老 relay 忽略它，
  两端以 `paired` / `resumed` 的**回显为准**；relay 未回显时按临时会话运行并打印降级提示。
- 取证：agent `START` 审计行带 `long=%v`、caps 带 `long`；`tether-control ls --json` 每条会话新增
  `long`(bool)、`invalid`(bool)、`invalid_reason`（`session_not_found` / `bad_ticket`，omitempty），
  长期会话 `ttl_left_sec = -1`。**失效会话保留在池中**（`state` 保持 `OFFLINE`），`disconnect` / `release` 仍可移除。
- 中转参数：自托管 `tether-relay` 新增 `-lease`（默认 2h）、`-detached-grace`（默认 30m）、
  `-connect-max-per-ip`（默认 600 / 10min），**resume 帧不计 hello 预算**；
  `relay-lambda` 的 `template.yaml` 新增参数 `LeaseSec`(7200) / `DetachedGraceSec`(1800) / `ConnectMaxPerIP`(600)，
  注入环境变量 `LEASE_SEC` / `DETACHED_GRACE_SEC` / `CONNECT_MAX_PER_IP`，`SESSION_TTL_SEC` 语义与默认 7200 不变；
  `$connect` 改用独立连接预算（`RLKindConnect`），resume 拨号不再消耗 hello 预算。

### agent 命令行高级参数（与 Tether Desktop 配置页等价）

二进制命令行覆盖桌面配置页的全部选项，且每个参数都有环境变量 / `~/.tether/config` 回退；
**显式 flag > 环境变量 > 配置文件**。`tether-agent -h` 列出全部参数并以 0 退出。

| 桌面配置页 | flag | 环境变量 / 配置键 | 默认 |
|---|---|---|---|
| RELAY | `-relay` | `TETHER_RELAY_URL` | 必填 |
| MODE | `-mode auto\|gui\|shell` | `TETHER_MODE` | `auto` |
| 会话模式 · 长期 | `-long` | `TETHER_LONG` | 关（临时） |
| 高级选项 · TTL | `-ttl`（`-long` 下不生效） | `TETHER_TTL` | `2h` |
| 高级选项 · 空闲超时 | `-idle`（`-long` 下不生效） | `TETHER_IDLE_TIMEOUT` | `15m` |
| 高级选项 · 主机名 | `-name` | `TETHER_NAME` | 主机名 |
| 高级选项 · 配对码有效期 | `-pair-ttl`（1m–30m，越界报错退出） | `TETHER_PAIR_TTL` | `5m` |
| — | `-v` / `-h` | — | — |

> `PRIVILEGE`（当前用户 / 管理员）没有对应的 agent 标志：agent 一律以启动它的进程身份运行，
> 需要管理员/root 权限时由持有者以管理员身份启动 agent（见下方「需要管理员权限时」）。

```bash
tether-agent -mode shell -pair-ttl 10m -ttl 4h -idle 30m -name lab   # 临时会话
tether-agent -long -name lab                                        # 长期会话（不设 TTL / 空闲上限）
```

安装脚本（`infra/install.sh` / `install.ps1`）只下载、校验 SHA256 并把 relay 写进
`~/.tether/config`，**不启动 agent、也不转发 agent 参数**（`sh -s -- agent` 后面的额外
参数会被丢弃），所以高级参数一律在启动 `tether-agent` 那一步给。

**首启配置向导**：交互终端下启动且未配置 relay 时，`tether-agent` 自动进入交互向导，
依次询问 relay（默认线上公共端点）/ mode / 是否长期 / 主机名，回车取默认值，答案写入
`~/.tether/config` 后继续启动，之后裸跑 `tether-agent` 即可；`tether-agent config`
可随时重走向导。管道/脚本等非终端环境不弹向导，仍按原规则报 `-relay is required`。

### 需要管理员权限时（单会话）

agent 一律以启动它的进程身份运行，**没有**任何提权标志，也不会保存或代输密码；协议内同样没有提权通道（配对码是唯一凭据）。需要管理员/root 权限时，**由持有者以管理员身份启动 agent**，始终只存在**一个**会话，会话名不加任何后缀：

- 命令行：在**管理员 PowerShell**（Windows）/ `sudo`（Linux、macOS）里直接跑 `tether-agent`，
  顶部「一键安装」给出了可直接粘贴的提权启动一行。
- 桌面端：在**会话创建页**身份选「被控端」、`PRIVILEGE` 选「管理员」，客户端经系统授权框
  （Windows UAC / macOS `osascript … with administrator privileges` / Linux `pkexec`）启动**这一条**会话；
  选「当前用户」则用管道启动同一条会话。多条被控端会话各自独立，每条需要提权的会话用独立的
  `<TETHER_HOME>/elevated/<会话ID>` 包装脚本目录。
- 提权进程无法继承管道，所以桌面端的输出走 `<TETHER_HOME>/elevated/` 下的包装脚本（`run.cmd` + `launch.ps1`
  或 `run.sh`）重定向到 `agent.log`，父进程 tail 后回显；`pid.txt` / `exit.txt` 记录进程号与退出码。
  父进程的 `HTTPS_PROXY` / `HTTP_PROXY` / `NO_PROXY` / `TETHER_HOME` 会显式并入脚本。
- 停止「管理员」会话需要**第二次**系统授权（非提权进程无法结束提权进程）；父进程退出时会自动请求一次，
  取消则打印进程号供手动结束。
- 授权必须由持有者本人在系统框里确认；agent 自身不提权、不代输也不保存任何密码。

## 安装选项

一键脚本（顶部「一键安装」）从 GitHub Releases 下载对应平台的二进制，逐个核对
`SHA256SUMS`，装到 `~/.tether/bin` 并接入 PATH。组件：`client`（默认，`tether-control`+`tether-control-daemon`）、
`agent`（`tether-agent`）、`all`（三者都装）。Unix 用 `sh -s -- <组件>`，Windows 用
`$env:TETHER_COMPONENT='<组件>'`。Apple Silicon 在 Rosetta 终端下也会装 arm64 版。

在 Windows 的 Git Bash 里运行 `install.sh` 会自动转交给 `install.ps1`，所以
`curl … | sh` 一行三端都能用。可选环境变量：`TETHER_RELAY_URL`（写入
`~/.tether/config`，CLI 与 agent 共用）、`TETHER_VERSION=v0.1.0`（固定版本，默认 latest）、
`TETHER_INSTALL_DIR`、`TETHER_RELEASE_BASE`（自建镜像）。

发布：推送 `v*` tag 会触发 `.github/workflows/release.yml`，构建全部产物并创建 Release。

harness 接入：把 [`skills/tether/SKILL.md`](skills/tether/SKILL.md) 装进任意能执行
shell 命令的 AI 编码工具即可，不绑定某家插件机制。

## 三端安装包与二进制定位

Tether Desktop 提供 Windows / macOS / Linux 三端安装包，包内含桌面端与三个二进制：

| 平台 | 产物 | 安装位置 | 三个二进制 |
|---|---|---|---|
| Windows | `TetherDesktop-<版本>-windows-x64-setup.exe`（Inno Setup，`infra/desktop/tether-desktop.iss`） | `%LOCALAPPDATA%\Programs\Tether Desktop\` | `bin\tether-agent.exe`、`bin\tether-control.exe`、`bin\tether-control-daemon.exe`（同目录） |
| macOS | `TetherDesktop-<版本>-macos-<arch>.dmg`（`hdiutil`） | `Tether Desktop.app` | `Contents/Resources/bin/` 下三个二进制（0755）；签名/公证走 `infra/notarize.sh`，**无凭据时产 `*-unsigned.dmg` 并附说明** |
| Linux | `TetherDesktop-<版本>-linux-x86_64.AppImage` + `.deb` | `/opt/tether-desktop/` | `/opt/tether-desktop/bin/` 三个二进制 + `/usr/share/applications/tether-desktop.desktop` |

构建：`bash infra/build-desktop.sh <version> [windows|macos|linux] [--dart-define=K=V]`
（**默认不预置 relay token**）；产物校验和为 `SHA256SUMS-desktop` 与 `MANIFEST-desktop.tsv`。

**安装后不必把 `bin` 加进 PATH**：用绝对路径调用，或用 `tether-control which`：

```bash
tether-control which --json
# {"order":["env","path","install","assets"],"binaries":[{"name","path","source","found"}…]}
```

- 解析顺序：`TETHER_CLI_BIN` / `TETHER_AGENT_BIN`（daemon 取 CLI 同目录）> PATH > 三端安装目录固定路径 > 桌面端内置 assets。
- 找不到的项记 `found:false` / `source:"missing"`，**永不失败（exit 0）**。
- **`tether-control-daemon` 必须与 `tether-control` 同目录**（`findDaemonBinary()` 先找 CLI 自身同目录，再找 PATH）。
- `tether-control doctor` 由八项变**九项**（新增「binary sources」）。

> macOS 提示：发布二进制对 Darwin 产物做代码签名与公证（`infra/notarize.sh`，
> 完整发布流程见 [`infra/RELEASE.md`](infra/RELEASE.md)）。
> 未公证的版本请**用 `curl` 下载**而非浏览器——`curl` 不附加隔离属性
> （com.apple.quarantine），可避开 Gatekeeper 拦截。

## 信任边界（务必知悉）

本地会话池由 `tether-control-daemon` 持有，端点仅当前用户可访问（Unix socket `0600` / Windows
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

## 桌面客户端 Tether Desktop（Flutter）

`client/` 是一个 Flutter 桌面壳（Windows / macOS / Linux），**单实例 + 托盘常驻**，一个进程同时管理
**多个被控端会话 + 多个控制端会话**（每条被控端会话是独立的 `tether-agent` 子进程，每条控制端会话是
daemon 会话池里独立的一条）。界面是两页：

- **会话管理页（方案 I 单页骨架：标题栏 → tab 条 → 详情 → 状态条）**：顶部单行 **tab 条**混排全部会话
  （每格 = 序号 + 状态点 + 名称 + 会话模式徽标 + 关闭 ×（任意状态保留，点击立即关闭标签，停止 / 断开在后台处理）；
  连续矩形无间距 + 右侧细分隔线；选中 = C.panel2 整块底色 +
  名称加粗 + 身份色 + 底部 2px 下划线；
  Left / Right / Home / End / Enter 键盘导航；右侧「⌄」索引列出全部会话）。最后一个 tab 后是
  **透明底的暗色「＋」新建入口**（不是 tab、随会话区滚动；永远显示并排在最后一个 tab 后，含草稿），
  点击新增一个独立的「新会话」**草稿 tab**（名称与下划线跟随各自表单
  所选身份的身份色，未选身份为中性色；× 丢弃并回落，切到其它会话时各草稿与已填表单独立保留，创建成功只把对应草稿
  变成真实会话 tab 并选中，其余草稿保留；被控端立即启动并生成配对码，控制端立即发起连接，无需再点启动 / 重连）。选中会话的详情 = 详情头（身份徽标 + 名称 + 模式徽标 + relay / sid 前 8 位等
  元信息 + 移除）+ 冷却 / 异常 / 预算风险 warnbar + **通讯日志左主位 + 256px 状态卡右栏**。
  启动 / 重连 / 停止等会话操作统一由右栏底部按钮完成；右栏停止 / 断开进行中时，标签 × 与详情头「移除」不可点击。
  控制端重连优先按 sid 接管，接管失败后正常配对，不停止远端 agent。临时会话的标签与右栏 TTL 每秒刷新；控制端在两次远端 `ls` 校准之间
  也在本地逐秒递减；未启动时右栏显示「未开始」，不从创建条目时起消耗 TTL。右栏（卡片标题行 + 键值两列；被控端：配对码 / 复制配对码 / 停止 / 重启等，控制端：
  复制会话名 / 复制 skill 文本 / 复制会话上下文 / 断开）+ 底部 26px 状态条（左段 relay / agent 版本 /
  关闭行为，右段每 IP 配额常量 hello 200/10min · pair 100/10min）。动作只作用于被选中的那条会话；
  任一会话存活时关闭主窗口 = 隐藏到托盘，托盘菜单列出全部会话并可逐条停止 / 断开。
  **首次启动且零会话**时自动显示选中的「新会话」草稿 tab 和创建页（默认不预选身份），不再渲染
  「还没有会话」空态；之后可同时保留多个未配置草稿。移除最后一个真实会话时自动进入「新会话」创建页
  （没有草稿则补建一个）；只有在没有任何真实会话时丢弃最后一个草稿才退出程序。
- **会话创建页**：以「新会话」草稿 tab 形式挂在管理页 tab 条上，未选身份时居中显示身份二选一
  （**被控端 / 控制端，默认不预选**）；选中后移除身份选择区，只显示对应表单，可用「重新选择身份」返回。
  窗口默认与最小尺寸为 **1180×800**，两种身份在高级选项折叠时均完整显示、无垂直滚动条；展开后仍可按需滚动。
  被控端顺序：RELAY → MODE → PRIVILEGE → **会话模式（临时 / 长期，紧跟 PRIVILEGE 下方，不在高级选项内）** →
  会话名 → 高级选项；控制端顺序：配对码 → RELAY → 会话别名 → 被控端模式说明 → 高级选项。
  **被控端高级选项两种模式都默认折叠**且内容不同：被控端临时 = TTL / 空闲超时 / 配对码有效期，
  长期 = 配对码有效期 + 说明行（**不显示** TTL / 空闲，提交不传 `-ttl` / `-idle`）；
  控制端高级选项只有连接超时，与模式无关。

shell / gui 与临时 / 长期均由被控端决定，控制端没有模式选择项，只按远端 agent 的 caps / `ls --json`
回报展示；远端尚未回报时显示「由被控端决定」。临时会话到期结束会标成「远端到期」而非「本端断开」。
控制端仅在 daemon 回报 `ONLINE` 时显示「已配对」，`STALE` 显示重试中，`OFFLINE` 显示已停止。

```bash
go build -o client/assets/bin/windows/tether-agent.exe ./cmd/tether-agent
go build -o client/assets/bin/windows/tether-control.exe         ./cmd/tether-control         # 控制端用
go build -o client/assets/bin/windows/tether-control-daemon.exe  ./cmd/tether-control-daemon  # 须与 tether-control 同目录
cd client && flutter pub get && flutter build windows --release \
  --dart-define=TETHER_RELAY=tether1:ap-east-1:x6gt57fq2e
```

- 预置 `TETHER_RELAY` 只作为 relay 输入框的默认值（输入框仍可改；安装包**默认不预置**）；另有 `TETHER_HOME`、
  `TETHER_AGENT_BIN`、`TETHER_CLI_BIN`、`TETHER_AUTOSTART`（`true` 且已预置 relay 时启动即自动开会话）几个预置参数。
- 高级选项可设「配对码有效期」（默认 5m，agent 与 relay 两侧都钳制在 1m–30m）。
- `PRIVILEGE` 是与 MODE 同款的两选框：左「当前用户」（以当前用户权限运行）、右「管理员」
  （以管理员权限运行，需系统授权）。选哪个就决定**这一条** agent 会话用哪个宿主启动——「管理员」经系统授权框
  启动，会话名不加后缀；提权由持有者本人在授权框里确认，agent 自身不提权、UI 不代输密码，停止该会话需要第二次授权。
- 日志会显示键鼠操作的可读明细（「键鼠：按键 ctrl+c；鼠标左键点击（640,400）；输入文本「hello」 +12 字符」，
  文本只留首行前 1024 字符）、目的句（`tether-control input --purpose "…"`）与截屏缩略图；两端日志行形态一致。
- result 行按 `id=` 挂回它回答的 cmd（日志里先「命令：…」再回复正文块，stdout/stderr 分段多行显示，
  超 1024 字符标注「… +N 字符」）；控制端的正文由 daemon 写在 `RECV res` 审计行之后。
- 控制端会话**一律按 sid 绑定**（不按名称回落），审计文件由 sid 派生。

### 每会话路径（`<TETHER_HOME>`，默认 `~/.tether`）

```
<TETHER_HOME>/sessions.json                     会话清单（tmp + rename 原子写）
<TETHER_HOME>/agents/<会话ID>/                  被控端会话独立 TETHER_HOME（config/audit.log/sessions/screens）
<TETHER_HOME>/elevated/<会话ID>/                该会话的提权包装脚本
<TETHER_HOME>/ui-<会话ID>-state.json / ui-<会话ID>-comm.log   每会话状态镜像
<TETHER_HOME>/ui-state.json / ui-comm.log       兼容镜像（最近一次会话）
<TETHER_HOME>/client-audit.log                  daemon 级事件
<TETHER_HOME>/client-audit-<sid8>.log           每条控制端会话审计
```

agent 退出时会 `RemoveAll(SessionDir)`，所以每个被控端会话必须用独立的 `TETHER_HOME` 子目录；
应用重启从 `sessions.json` 恢复清单，长期被控端会话自动重新启动并保留原模式，临时会话与控制端会话保持
「已停止」不自动连接；控制端会话若仍在 daemon 会话池里，可按 sid 重新接管（不重新配对、不消耗配对配额）。

冒烟见 `client/README.md`（`integration_test/live_smoke_test.dart` 与 `scripts/smoke_live.sh`，连线上 AWS relay）。
