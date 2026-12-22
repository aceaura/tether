# Tether Desktop（`client/`）

Flutter 桌面壳（方案 C「深空仪表舱」），**单实例 + 托盘常驻**，一个进程同时管理
**多个被控端会话 + 多个控制端会话**。界面是两页：

- **会话管理页（方案 I 单页骨架）**：顶部单行 **tab 条**混排全部会话（序号 + 状态点 + 名称 +
  会话模式徽标 + 关闭 ×（任意状态保留，点击立即关闭标签，停止 / 断开在后台处理）；连续矩形无间距 + 右侧细分隔线；
  选中 = C.panel2 整块底色 + 加粗 + 身份色 + 底部 2px 下划线；
  Left / Right / Home / End / Enter 键盘导航；
  右侧「⌄」索引列出全部会话）。最后一个 tab 后是**透明底的暗色「＋」新建入口**（不是 tab、
  随会话区滚动；永远显示并排在最后一个 tab 后，含草稿），点击新增独立「新会话」**草稿 tab**（名称 / 下划线跟随各自表单身份色；
  × 丢弃回落；切走独立保留各草稿与已填表单；创建成功只把对应草稿变成真实会话 tab，其余草稿保留）。详情头只保留「移除」，
  启动 / 重连 / 停止等会话操作统一由右栏底部按钮完成；右栏停止 / 断开进行中时，标签 × 与详情头「移除」不可点击。
  控制端重连优先按 sid 接管，失败后正常配对，不停止远端 agent。
  临时会话的标签与右栏 TTL 每秒刷新；控制端在两次远端 `ls` 校准之间也在本地逐秒递减；未启动时右栏显示「未开始」，
  不从创建条目时起消耗 TTL。详情其余部分 = 冷却 / 异常 / 预算风险 warnbar + **通讯日志左主位 + 256px 状态卡右栏**（被控端：复制配对码 / 停止 / 重启；
  控制端：复制会话名 / skill 文本 / 会话上下文 / 断开；SKILL 卡说明完整操作手册用途，
  CONTEXT 卡说明包含 Desktop 当前 `TETHER_HOME`、目标、sid 与 CLI 入口且不含 relay 密钥；harness 必须使用同一 home
  接管当前 daemon 会话，不得换 home、另起 daemon 或重新 connect；右栏底部只保留一个状态切换按钮：
  运行中为红色停止 / 断开，首次未运行为身份色建立连接，之后为重新连接）+ 底部 26px 状态条（relay / 版本 / 关闭行为 + 配额常量）。首次启动且零会话时自动显示选中的「新会话」草稿 tab 和创建页（默认不预选身份），不再渲染
  「还没有会话」空态；之后可同时保留多个未配置草稿。移除最后一个真实会话时自动进入「新会话」创建页（没有草稿则补建一个）；
  只有在没有任何真实会话时关闭最后一个草稿才退出程序。
- **会话创建页**：以草稿 tab 形式挂在 tab 条上，未选身份时居中显示身份二选一（**被控端 / 控制端，默认不预选**）；
  选中后移除身份选择区，只显示对应表单，可用「重新选择身份」返回。窗口默认与最小尺寸为 **1180×800**，
  两种身份在高级选项折叠时均完整显示、无垂直滚动条；展开高级选项后仍可按需滚动。

三端适配：Windows / macOS / Linux。在两页之间切换**不影响任何存活会话**。

## 会话创建页字段顺序与会话模式

| 身份 | 字段顺序 |
|---|---|
| 被控端（本机被远端操控） | RELAY → MODE（shell / gui）→ PRIVILEGE（当前用户 / 管理员）→ **会话模式（临时 / 长期，紧跟 PRIVILEGE 下方，不在高级选项内）** → 会话名 → 高级选项 |
| 控制端（操控远端） | 配对码 → RELAY（留空用本机配置）→ 会话别名 → 被控端模式说明 → 高级选项 |

**被控端高级选项在两种模式下都默认折叠**（`▸ 高级选项`，点标题行展开 / 收起），内容随模式不同：

| 身份 · 模式 | 高级选项内容 |
|---|---|
| 被控端 · 临时 | TTL、空闲超时、配对码有效期 |
| 被控端 · 长期 | 配对码有效期 + 一行「长期会话不设 TTL / 空闲超时」说明（**不显示** TTL / 空闲输入框，提交**不传** `-ttl` / `-idle`） |
| 控制端（与模式无关） | 连接超时 |

被控端切换模式时保持当前展开 / 折叠状态并即时替换内容。控制端没有 shell / gui 或临时 / 长期选择项。校验失败走右下角提示小窗（3 秒自动消失，可提前关闭），
不 spawn 进程、不发起 connect；创建成功跳回管理页、选中新会话并立即自动启动被控端或连接控制端，无需再次点击；失败留在创建页并保留已填参数。

### 临时 / 长期

- **临时**（默认）：agent 带 `-ttl`（默认 2h）与 `-idle`（默认 15m），到期以 `ttl_expired` / `idle_timeout` 退出；
  relay 侧 `exp = now + ttl + grace`，行为不变。
- **长期**：agent 带 `-long`（env `TETHER_LONG`），不设 TTL / 空闲上限、持续心跳、断线自动 resume
  （指数退避 + 抖动）；resume 被 relay 永久拒绝（`session_not_found` / `bad_ticket`）时**自动重新配对**
  （轮换新配对码），遇 `rate_limited` / `unauthenticated` 退避到配额窗口之后重试、**不退出进程**，直到一方主动断开。
  `-ttl` / `-idle` 在 `-long` 下**不生效**（仍校验为正数）。
- 线路协议**仍是 v3**，`Frame` 新增可选字段 `long`（`json:"long,omitempty"`）：老 relay 忽略它，
  两端以 `paired` / `resumed` 的**回显为准**；relay 未回显时按临时会话运行并打印降级提示。
- 两种模式均每 4 分钟固定向 relay 发 ping 校验会话存在性；业务流量不会延后检查。relay 会话记录异常丢失时，
  agent 自动重新配对并轮换新配对码，UI 立即离开「已配对」；临时会话的 TTL / 空闲自然到期、主动停止和 peer bye 不重配。
  控制端仅在 daemon 回报 `ONLINE` 时显示「已配对」，`STALE` 显示重试中，`OFFLINE` 显示已停止。
- shell / gui 与临时 / 长期均由被控端决定；控制端只按远端 agent 的 caps / `ls --json` 回报展示，
  远端尚未回报时显示「由被控端决定」。临时会话到期结束会标成「远端到期」而非「本端断开」。
  对长期会话执行停止 / 断开**立即结束**该会话（发 bye、清理该会话目录）。
- 中转：自托管 `tether-relay` 新增 `-lease`（默认 2h）、`-detached-grace`（默认 30m）、
  `-connect-max-per-ip`（默认 600 / 10min），**resume 帧不计 hello 预算**；
  `relay-lambda` 的 `template.yaml` 新增参数 `LeaseSec`(7200) / `DetachedGraceSec`(1800) / `ConnectMaxPerIP`(600)，
  注入 `LEASE_SEC` / `DETACHED_GRACE_SEC` / `CONNECT_MAX_PER_IP`，`SESSION_TTL_SEC` 语义与默认 7200 不变；
  `$connect` 改用独立连接预算（`RLKindConnect`），resume 拨号不再消耗 hello 预算。

## 构建

```bash
cd client
flutter pub get
flutter build windows --release
flutter build macos --release
flutter build linux --release
```

打包前必须先把二进制放进 assets（否则对应角色会显示「缺二进制」红卡）：

```bash
go build -o client/assets/bin/windows/tether-agent.exe ./cmd/tether-agent
go build -o client/assets/bin/windows/tether-control.exe         ./cmd/tether-control         # 控制端用
go build -o client/assets/bin/windows/tether-control-daemon.exe  ./cmd/tether-control-daemon  # 须与 tether-control 同目录
go build -o client/assets/bin/macos/tether-agent      ./cmd/tether-agent
go build -o client/assets/bin/linux/tether-agent      ./cmd/tether-agent
```

macOS / Linux 产物需要可执行位（`chmod +x`）；缺失时 UI 会拒绝启动并提示。

### 三端安装包与二进制定位

```bash
bash infra/build-desktop.sh <version> [windows|macos|linux] [--dart-define=K=V]
```

（**默认不预置 relay token**；产物校验和为 `SHA256SUMS-desktop` 与 `MANIFEST-desktop.tsv`。）

| 平台 | 安装位置 | 三个二进制 |
|---|---|---|
| Windows（Inno Setup，`infra/desktop/tether-desktop.iss`） | `%LOCALAPPDATA%\Programs\Tether Desktop\` | `bin\tether-agent.exe`、`bin\tether-control.exe`、`bin\tether-control-daemon.exe`（同目录） |
| macOS（`hdiutil` 产 dmg；签名/公证走 `infra/notarize.sh`，无凭据时产 `*-unsigned.dmg` 并附说明） | `Tether Desktop.app` | `Contents/Resources/bin/` 三个二进制（0755） |
| Linux（AppImage + `.deb`） | `/opt/tether-desktop/` | `/opt/tether-desktop/bin/` 三个二进制 + `/usr/share/applications/tether-desktop.desktop` |

**安装后不必把 `bin` 加进 PATH**：用绝对路径，或用 `tether-control which`：

```bash
tether-control which --json
# {"order":["env","path","install","assets"],"binaries":[{"name","path","source","found"}…]}
```

解析顺序：`TETHER_CLI_BIN` / `TETHER_AGENT_BIN`（daemon 取 CLI 同目录）> PATH > 三端安装目录固定路径 >
桌面端内置 assets；找不到记 `found:false` / `source:"missing"`，**永不失败（exit 0）**。
**`tether-control-daemon` 必须与 `tether-control` 同目录**（`findDaemonBinary()` 先找 CLI 自身同目录，再找 PATH）。
`doctor` 由八项变**九项**（新增「binary sources」）。桌面端自身按
define > `<exe>/data/flutter_assets/assets/bin/<os>/` > `<exe>/bin/` 解析，
macOS 另需探测 `../Resources/bin`（`resolvedExecutable` 在 `Contents/MacOS`，二进制在 `Contents/Resources/bin`）。

## 配对码有效期（高级选项）

配置页「高级选项」里的「配对码有效期」默认 `5m`，启动时以 `-pair-ttl` 传给 agent：
agent 校验 1m–30m，经 hello 的 `pttl` 字段向 relay 申请，relay 侧同样钳制到 1m–30m。
agent 横幅打印实际生效值（`  valid 10m0s; …`），UI 的 PAIR 卡倒计时以该值为准。
越界或格式非法时 agent 启动失败并在窗口显示错误，不会静默回落默认值；
早于该字段的 relay 保持自身默认 5m。

## 日志里的键鼠明细、目的与缩略图

- 键鼠：`tether-control input --purpose "把鼠标移到窗口中部，准备点击配对页" -- mouse:move:640,400`。
  目的句随批次签名上送，两端审计行都带 `purpose="…"`，日志在对应行下方显示「目的：…」。
- 键鼠明细：两端审计行都带一行 `N events: …` 汇总，日志把它渲染成可读的「键鼠：…」行
  （在目的行上方），例如 `键鼠：按键 ctrl+c；鼠标移动到 (640,400)；鼠标左键点击（640,400）；
  输入文本「hello」 +12 字符`。文本只显示首行前 1024 个字符，其余以「+N 字符」标注；
  点击坐标取自同批内最近一次 `mouse:move`，批次里没有前置移动时写「（当前光标处）」。
  原始 token 序列（`key ctrl down; key c down; …`）不直接打到日志上。
- 截屏：agent 截屏后额外写一张压缩缩略图到 `<TETHER_HOME>/screens/<sha12>.jpg`
  （长边 320px、JPEG q72），审计行带 `thumb="…"`，日志在对应行下方直接显示缩略图。
- 被控端日志来自 agent stdout，控制端日志来自**该会话自己的** `<TETHER_HOME>/client-audit-<sid8>.log`
  （daemon 级事件仍写 `client-audit.log`）；两者行形态一致，同一解析器与同一日志视图渲染
  （过滤 chips、键鼠明细行、目的行、缩略图都一样）。
- cmd↔result 对应与回复正文：cmd 行带 `id=`，result 行按同一 id 在下方显示「命令：<命令首行>」，
  再显示回复正文块（`stdout:` / `stderr:` 分段、原样多行）；正文超过 1024 字符时只留前 1024 字符并标注
  「… +N 字符」，两段都为空时不显示正文块。agent 侧正文来自 `ShowResult` 打印的块，
  控制端来自 daemon 写在 `RECV res` 审计行之后的同形块。

## 控制端（多条会话）

- 连接：在会话创建页填配对码（+ 可选 relay、会话别名）。内部执行
  `tether-control connect <码> [--relay R] [--name N]`，随后每 2s `tether-control ls --json` 轮询会话态。
- 多条控制端会话共享一个 daemon，**一律按 sid 绑定**（池里存在同名旧会话也不会抢错；没有 sid 直接判错，
  不再按名称或「唯一会话」回落）；审计文件由 sid 派生（`client-audit-<sid8>.log`），拿到 sid 之后才开始 tail。
- `ls --json` 每条会话新增 `long`(bool)、`invalid`(bool)、`invalid_reason`（`session_not_found` / `bad_ticket`，
  omitempty），长期会话 `ttl_left_sec = -1`；**失效会话保留在池中**（`state` 保持 `OFFLINE`），
  `disconnect` / `release` 仍可移除，恢复需重新配对。
- 「复制 skill 文本」：复制一份**完整的、名为 `tether` 的技能文件**（内置 `skills/tether/SKILL.md` 手册全文 +
  生成时会话快照 + 「保存为 `skills/tether/SKILL.md`」的指示），让 harness 重新保存同名技能。
- 会话名旁的「复制」按钮（点会话名本身也行）：把会话名（target）写入剪贴板，粘进对话即可指定靶机；
  技能手册里的靶机纪律仍生效（用户给名字 → `--target <名字>`；没给 → 先 `ls --json`，多台必须让用户选）。
- 「复制会话上下文」（CONTEXT 卡，在 SKILL 卡下方）：复制「会话事实表 + 一句让 harness 接手这台已配对会话的指令」
  （不要重新 connect、先 `ls --json` 确认 ONLINE、命令带 `--target <名字>`、mode 限制、离线/池中缺失时不得自行 connect、
  `tether-control` 不在 PATH 时的绝对路径）。relay token 不进该文本；粘进对话发送即可接手。
- 实际操作仍走 `tether-control` CLI（exec / screen / input），窗口只负责会话与日志。


## 打包预置参数（`--dart-define`）

| define | 作用 |
|---|---|
| `TETHER_RELAY` | 预置 relay（`wss://…` 或 `tether1:<region>:<apiId>`）。非空时作为 relay 输入框的**默认值**，输入框仍显示且可改；安装包**默认不预置** |
| `TETHER_HOME` | agent、CLI 与状态镜像的 `TETHER_HOME`（默认 `~/.tether`） |
| `TETHER_AGENT_BIN` | 直接指定 agent 可执行文件路径（优先级最高，跳过 assets 查找） |
| `TETHER_CLI_BIN` | 直接指定 `tether-control` CLI 路径（控制端用；优先级最高） |
| `TETHER_AUTOSTART` | `true` 且已预置 `TETHER_RELAY` 时，启动后自动开始会话（无人值守冒烟用；默认不自动启动） |

```bash
flutter build windows --release \
  --dart-define=TETHER_RELAY=tether1:ap-east-1:x6gt57fq2e
```

## 运行身份（PRIVILEGE）

agent **没有**任何提权标志：权限就是启动它的进程身份，协议内也没有提权通道（配对码是唯一凭据）。
UI 只决定**这一条** agent 会话用哪个宿主启动（多条被控端会话各自独立）：

- 创建页 `PRIVILEGE` 是与 MODE 同款的两选框：左「当前用户」（说明 `以当前用户权限运行`）、
  右「管理员」（说明 `以管理员权限运行，需系统授权`），默认「当前用户」，选中态与 MODE 一致。
- 选「当前用户」并启动：用管道宿主（`ProcessHost`）启动这条 agent 会话。
- 选「管理员」并启动：用提权宿主（`ElevatedHost`，包装脚本 + 系统授权框）启动**这条** agent 会话，
  **会话名不加任何后缀**；客户端进程本身已是管理员/root 时直接走管道宿主，不弹授权框。
- 详情轨权限行按实际运行身份显示（普通用户 / 管理员·root）。
- 提权必须由持有者本人在系统授权框里确认（Windows UAC / macOS `osascript … with administrator privileges` /
  Linux `pkexec`）；agent 自身不提权，UI 不代输也不保存任何密码。停止「管理员」会话需要**第二次**系统授权。
- 实现上提权进程无法重定向句柄，所以 UI 生成包装脚本把输出写文件再 tail：
  **每条会话独立目录** `<TETHER_HOME>/elevated/<会话ID>/` 下的 `run.cmd` + `launch.ps1`（Windows）或 `run.sh`（Unix）、
  `agent.log`、`pid.txt`、`exit.txt`；父进程的 `HTTPS_PROXY` / `HTTP_PROXY` / `NO_PROXY` 会并入脚本。
  启动器非 0 退出（UAC 被取消）或 20s 内拿不到 pid 时该会话记错误日志并置为 error。

## 提示小窗

创建页的校验提示（例如「relay 地址不能为空」）以**右下角小窗**呈现：3 秒后自动消失，
小窗右上角 ✕ 可提前关闭；关闭后同一条错误会在下次尝试时重新弹出。缺二进制的红卡
（含 `go build` 命令）仍是常驻卡片，不走小窗。

## 托盘与窗口行为

- 任一会话处于存活态时关闭主窗口 = **隐藏到托盘**；全部会话都不在运行态时关闭 = 退出。
- 关闭拦截走 `WindowCloseRequestedEvent`（nativeapi）：标题栏 ✕ / Alt+F4 / 任务栏关闭
  （`SC_CLOSE`）都会被拦下并取消；裸 `WM_CLOSE`（如 PowerShell `CloseMainWindow()`、
  `taskkill` 不带 `/F`）不被 nativeapi 拦截，会直接销毁窗口并结束进程。
  L2 冒烟因此用 `PostMessage(hwnd, WM_SYSCOMMAND, SC_CLOSE, 0)` 模拟真实关闭。
- 托盘图标按最严重状态切换：灰（未启动/已停止）、青（连接中/等待配对）、绿（已配对）、红（重连/异常）。
- 托盘菜单：列出**全部会话**（状态 + 名称）并可逐条停止 / 断开，另有「显示主窗口」「退出 Tether Desktop」。
- 单实例：第二次启动会唤醒已有实例窗口并自行退出。监听端口按 `TETHER_HOME` 派生：未设置或为空时用历史固定端口 `127.0.0.1:47821`（兼容旧版本已在运行的实例），设置了 `TETHER_HOME` 时由 home 字符串 FNV-1a 派生到 `47822..48821`，因此不同 home（隔离数据根）的桌面端可以并存。
- Linux 无托盘环境自动降级为「关闭即最小化」。

## 每会话路径与状态镜像（供脚本观测）

```
<TETHER_HOME>/sessions.json                     会话清单（tmp + rename 原子写）
<TETHER_HOME>/agents/<会话ID>/                  被控端会话独立 TETHER_HOME（config/audit.log/sessions/screens）
<TETHER_HOME>/elevated/<会话ID>/                该会话的提权包装脚本
<TETHER_HOME>/ui-<会话ID>-state.json / ui-<会话ID>-comm.log   每会话状态镜像
<TETHER_HOME>/ui-state.json / ui-comm.log       兼容镜像（最近一次会话）
<TETHER_HOME>/client-audit.log                  daemon 级事件
<TETHER_HOME>/client-audit-<sid8>.log           每条控制端会话审计
```

- 每个被控端会话用**独立的 `TETHER_HOME` 子目录**（`<TETHER_HOME>/agents/<会话ID>`）：agent 退出时会
  `RemoveAll(SessionDir)`，共用一个 home 会互相清理。
- 状态镜像按会话隔离（`ui-<会话ID>-state.json` / `ui-<会话ID>-comm.log`），同时保留无前缀的
  `ui-state.json` / `ui-comm.log` 作为「最近一次会话」的兼容镜像；字段含 `status`、`pairCode`、
  `pairExpiresAt`、`sid`、`mode`、`privilege`（`user`/`admin`）、`relayPreset`、`ttlSec`、`idleSec`、
  `outBytes`、`inBytes`、`agentPid`、`agentVersion`、`elevated`；`ui-comm.log` 每事件一行 `<RFC3339> <tag> <msg>`。
- 应用重启从 `sessions.json` 恢复清单（身份 / 名称 / relay / 模式 / 高级参数 / 上次状态）：
  **长期被控端会话自动重新启动并保留原模式**；临时会话与控制端会话保持「已停止」不自动连接
  （避免消耗 relay 每 IP 配额）。控制端会话若仍在 daemon 会话池里，可按 sid 重新接管（不重新配对、不消耗配对配额）。

## 冒烟（连线上 AWS relay）

```bash
# L1：真 UI + 真子进程 + 真 CLI，覆盖 gui screen+input / shell 拒 screen / 停止
cd client && flutter test integration_test/live_smoke_test.dart -d windows

# L2：release exe（预置 relay）+ 状态镜像轮询 + 托盘存活断言
bash client/scripts/smoke_live.sh
```

- 两者默认使用线上 token `tether1:ap-east-1:x6gt57fq2e`（`TETHER_RELAY` 可覆盖）。
- 跨境直连很慢且易超时，需要 `HTTPS_PROXY=http://127.0.0.1:7897`；
  L1 在父环境未设置时会自动为 agent 与 CLI 注入。
- CLI 侧使用 `client/.smoke/bin/{tether-control,tether-control-daemon}.exe`
  （`go build -o client/.smoke/bin/tether-control.exe ./cmd/tether-control` 等），每个阶段独立 `TETHER_HOME`。
- relay 在会话拆除时会异步回收配对槽位，紧接着注册的新 agent 可能在握手途中遇到
  `pair_not_found: pair slot gone`，随后 agent 轮换配对码，而 daemon 仍在重试旧码。
  因此 L1/L2 都在阶段之间留结算窗口，并在 connect 失败后改用**新轮换的配对码**重试
  （最多 3 次）。
- relay 按**源 IP** 限流：每 10 分钟 200 次 hello、100 次配对尝试（`relay-lambda/store/store.go`），
  `$connect` 另有独立连接预算（`ConnectMaxPerIP` 默认 600 / 10min），**resume 帧不计 hello 预算**。
  agent 与 CLI 经同一个 `HTTPS_PROXY` 出口，agent 重连时每 3s 再 hello 一次，连续重跑会打满预算，表现为
  `unauthenticated: connection unknown or auth window elapsed`。红的时候先等 10 分钟再重跑。

## 本地校验

```bash
flutter analyze          # 0 issue
flutter test             # 91 例全绿（解析器 / 状态机 / widget 流程 / 角色流程 / 提权 / 日志尾读 / 键鼠明细 / result 正文 / 技能与上下文文本）
go test ./... -count=1   # 仓库侧（含 thumb、daemon 审计用例）
```

设计契约（stdout 文法表、状态机、色板）见
[`.kiro/specs/agent-ui-client/design.md`](../.kiro/specs/agent-ui-client/design.md)。
