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

**远端需要管理员权限时**：在远端普通 PowerShell 里执行下面一行。未提权时会自动弹 UAC（由远端持有者点「是」），在管理员窗口里完成安装并启动 `-admin` 会话；已提权则直接执行。会话名自动取本机主机名加 `-admin`：

```powershell
$c='$env:TETHER_COMPONENT=''agent''; irm https://raw.githubusercontent.com/aceaura/tether/main/infra/install.ps1 | iex; tether-agent -name "$(hostname)-admin" -policy auto'; if(([Security.Principal.WindowsPrincipal][Security.Principal.WindowsIdentity]::GetCurrent()).IsInRole([Security.Principal.WindowsBuiltInRole]::Administrator)){iex $c}else{$e=[Convert]::ToBase64String([Text.Encoding]::Unicode.GetBytes($c)); Start-Process powershell -Verb RunAs -ArgumentList '-NoExit','-NoProfile','-EncodedCommand',$e}
```

提权分支用 `-EncodedCommand` 传命令：`-Command` 经 `Start-Process` 会剥掉内层双引号，把 `"$(hostname)-admin"` 拆成两个参数（报 `flag provided but not defined: -admin`）；`-NoExit` 保留窗口以便查看报错或配对码。若所在网络缓存了旧的 latest 资产（表现为版本号或默认策略不对），在 `$c` 里加 `$env:TETHER_VERSION=''v0.2.0''; ` 固定走 tag 地址。

Linux / macOS 对应为（`sudo` 会重置 PATH 和 HOME，所以用绝对路径并显式传 relay）：

```bash
sudo "$(command -v tether-agent)" -relay "$(sed -n 's/^TETHER_RELAY_URL=//p' ~/.tether/config)" -name "$(hostname)-admin" -policy auto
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
        ◀══════ 端到端加密：Lambda 与 DynamoDB 只见密文与路由元数据 ══════▶        ├─ 策略 readonly/confirm/auto
                                                                                  └─ 审计日志 / 实时显示
```

两端只需要一个 `wss://` URL，**不需要 AWS 凭证或 SDK**；AWS 凭证只在部署中转栈时用一次。

## 组件

| 二进制 / 栈 | 运行位置 | 说明 |
|---|---|---|
| `tether-agent` | 远端临时进程 | 配对、能力探测、多 shell 执行、策略、心跳、审计 |
| `tether-control` | 本地（harness 调用） | CLI：`connect` / `ls` / `info` / `status` / `exec` / `input` / `screen` / `hold` / `release` / `disconnect` / `doctor` / `daemon-stop` |
| `tether-control-daemon` | 本地守护进程 | 会话池持有者，CLI 按需自动拉起，空闲自退 |
| `relay-lambda/` | 运营者 AWS 账号 | 默认中转：WS API + 3 个 Lambda + DynamoDB，一键 SAM 部署/销毁 |
| `tether-relay` | 公网或内网（可选） | 自建单进程中继，与 Lambda 栈同一线路协议 |
| `tether-mcp` | 本地（v2 规划） | MCP server 适配，非必需 |

## 中转为什么选 Lambda WS

零运维、空置零成本、按消息数与连接分钟数计费。代价是要自己适配 API Gateway 的三个硬
限制——消息 128 KB / 帧 32 KB、空闲 10 分钟断连、单连接最长 2 小时——这些在
`internal/wire` 里用应用层分片、4 分钟保活与票据重连解决，对 harness 透明。分片块取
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
tether-agent                               # 默认 auto 策略（危险命令仍拦截），终端打印配对码 ABCD-EFGH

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

键鼠与截屏的平台支持：Windows 原生 API；macOS 需辅助功能/屏幕录制授权；Linux 仅 X11
（xdotool + scrot 等候选工具），Wayland 不支持。远端 `readonly` 策略拒注入、允截屏。

会话分 **gui / shell 两种模式**：agent `-mode auto|gui|shell`（默认 auto 自动探测图形
会话），配对后 `connect`/`info` 输出 `mode`。gui 模式键鼠+截屏+exec 全量可用；shell 模式
（服务/无头 SSH/无 DISPLAY）仅 exec，input/screen 以 `shell_mode` 原因预检拒绝。截屏在
远端按四级画质阶梯做 PNG 无损降采样：默认 level 0「长边 ≤1568px + ≤256KiB」（文字锐利、
体积适配视觉模型）；看不清时 `--level 1/2/3` 显式重传逐级提升（2048px/1MiB →
3136px/2MiB → 原图/4MiB 硬上限）。线路协议现为 v3（大帧分片），**不向后兼容**：
relay/CLI/agent 须同版部署，旧版端点握手即被 `bad_version` 拒绝。

### agent 命令行高级参数（与 Tether Desktop 配置页等价）

二进制命令行覆盖桌面配置页的全部选项，且每个参数都有环境变量 / `~/.tether/config` 回退；
**显式 flag > 环境变量 > 配置文件**。`tether-agent -h` 列出全部参数并以 0 退出。

| 桌面配置页 | flag | 环境变量 / 配置键 | 默认 |
|---|---|---|---|
| RELAY | `-relay` | `TETHER_RELAY_URL` | 必填 |
| MODE | `-mode auto\|gui\|shell` | `TETHER_MODE` | `auto` |
| POLICY | `-policy readonly\|confirm\|auto` | `TETHER_POLICY` | `auto` |
| 高级选项 · TTL | `-ttl` | `TETHER_TTL` | `2h` |
| 高级选项 · 空闲超时 | `-idle` | `TETHER_IDLE_TIMEOUT` | `15m` |
| 高级选项 · 主机名 | `-name` | `TETHER_NAME` | 主机名 |
| 高级选项 · 配对码有效期 | `-pair-ttl`（1m–30m，越界报错退出） | `TETHER_PAIR_TTL` | `5m` |
| confirm 策略在 GUI/管道宿主 | `-confirm-stdio`（须配 `-policy confirm`） | — | 关 |
| PRIVILEGE · 提权会话 | `-elevate` | — | 关 |
| — | `-v` / `-h` | — | — |

```bash
tether-agent -mode shell -policy auto -pair-ttl 10m -ttl 4h -idle 30m -name lab
```

安装脚本（`infra/install.sh` / `install.ps1`）只下载、校验 SHA256 并把 relay 写进
`~/.tether/config`，**不启动 agent、也不转发 agent 参数**（`sh -s -- agent` 后面的额外
参数会被丢弃），所以高级参数一律在启动 `tether-agent` 那一步给。

### 提权会话（`-elevate`）

`-elevate` 是桌面「提权会话」开关的命令行等价物：除自己的普通会话外，再**经系统授权框**
（Windows UAC / macOS `osascript … with administrator privileges` / Linux `pkexec`）另起一个
以管理员/root 身份运行的 agent，会话名 `<主机名或 -name>-admin`，与普通会话并存、各自独立配对。

- 提权 agent 固定 `auto` 策略：提权进程拿不到 stdin 管道，无法回答 confirm 确认条（危险命令黑名单仍拦截）。
- 授权必须由持有者本人在系统框里确认；agent 自身不提权、不代输也不保存任何密码。当前进程已是
  管理员/root 时 `-elevate` 直接忽略并提示。
- 提权进程无法继承管道，所以输出走 `<TETHER_HOME>/elevated/` 下的包装脚本（`run.cmd` + `launch.ps1`
  或 `run.sh`）重定向到 `agent.log`，父进程 tail 后以 `[admin] …` 前缀回显；`pid.txt` / `exit.txt`
  记录进程号与退出码。父进程的 `HTTPS_PROXY` / `HTTP_PROXY` / `NO_PROXY` / `TETHER_HOME` 会显式并入脚本。
- 停止提权会话需要**第二次**系统授权（非提权进程无法结束提权进程）；父进程退出时会自动请求一次，
  取消则打印进程号供手动结束。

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

`client/` 是一个 Flutter 桌面壳（Windows / macOS / Linux），启动时二选一：

- **代理端**：托管 `tether-agent` 子进程，配置 relay / 模式（shell、gui）/ 策略 → 点启动 → 通讯日志界面，
  配对码、TTL/空闲倒计时、confirm 确认条、日志过滤都在窗口内；运行中关闭主窗口会缩到托盘常驻。
- **操控端**：填远端配对码建立会话，看与代理端同构的日志，并一键复制 skill 文本到剪贴板；
  实际命令仍走 `tether-control` CLI。角色可随时在配置页「← 切换角色」切换。

```bash
go build -o client/assets/bin/windows/tether-agent.exe ./cmd/tether-agent
go build -o client/assets/bin/windows/tether-control.exe         ./cmd/tether-control         # 操控端用
go build -o client/assets/bin/windows/tether-control-daemon.exe  ./cmd/tether-control-daemon  # 须与 tether-control 同目录
cd client && flutter pub get && flutter build windows --release \
  --dart-define=TETHER_RELAY=tether1:ap-east-1:x6gt57fq2e \
  --dart-define=TETHER_POLICY=confirm
```

- 预置 `TETHER_RELAY` 只作为配置页 relay 输入框的默认值（输入框仍可改）；另有 `TETHER_POLICY`、`TETHER_HOME`、
  `TETHER_AGENT_BIN`、`TETHER_CLI_BIN`、`TETHER_AUTOSTART`（`true` 且已预置 relay 时启动即自动开会话）几个预置参数。
- `policy=confirm` 时 UI 自动以 `-confirm-stdio` 启动 agent（提示走 stdout、y/n 走 stdin），
  确认条在窗口内完成，不再要求可控终端。
- 高级选项可设「配对码有效期」（默认 5m，agent 与 relay 两侧都钳制在 1m–30m）。
- 配置页 `PRIVILEGE` 卡显示本进程权限（普通用户 / 管理员·root），并提供「提权会话」开关：打开后启动会话会另起一个
  以管理员/root 身份运行的 agent（`<主机名>-admin`，固定 `auto` 策略），与普通会话并存；运行视图用标签页切换两者。
  提权由持有者本人在系统授权框（UAC / `osascript` / `pkexec`）里确认，agent 自身不提权、UI 不代输密码。
- 日志会显示键鼠操作的目的句（`tether-control input --purpose "…"`）与截屏缩略图；两端日志行形态一致。
- 状态镜像 `<TETHER_HOME>/ui-state.json` + `ui-comm.log` 供脚本观测；
  冒烟见 `client/README.md`（`integration_test/live_smoke_test.dart` 与 `scripts/smoke_live.sh`，连线上 AWS relay）。
