# Tether Desktop（`client/`）

Flutter 桌面壳（方案 C「深空仪表舱」），启动时二选一：

- **代理端**：托管 Go `tether-agent` 子进程，配置 relay / 模式 / 策略 → 点启动 → 通讯日志界面
  （配对码、倒计时、确认条、过滤），可随时关闭主窗口缩到托盘常驻。
- **操控端**：填远端配对码建立会话，看与代理端同构的日志，并一键复制 skill 文本到剪贴板。

三端适配：Windows / macOS / Linux。角色可随时在配置页「← 切换角色」回到选择页。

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
go build -o client/assets/bin/windows/tether-control.exe         ./cmd/tether-control         # 操控端用
go build -o client/assets/bin/windows/tether-control-daemon.exe  ./cmd/tether-control-daemon  # 须与 tether-control 同目录
go build -o client/assets/bin/macos/tether-agent      ./cmd/tether-agent
go build -o client/assets/bin/linux/tether-agent      ./cmd/tether-agent
```

macOS / Linux 产物需要可执行位（`chmod +x`）；缺失时 UI 会拒绝启动并提示。

## 配对码有效期（高级选项）

配置页「高级选项」里的「配对码有效期」默认 `5m`，启动时以 `-pair-ttl` 传给 agent：
agent 校验 1m–30m，经 hello 的 `pttl` 字段向 relay 申请，relay 侧同样钳制到 1m–30m。
agent 横幅打印实际生效值（`  valid 10m0s; …`），UI 的 PAIR 卡倒计时以该值为准。
越界或格式非法时 agent 启动失败并在窗口显示错误，不会静默回落默认值；
早于该字段的 relay 保持自身默认 5m。

## 日志里的目的与缩略图

- 键鼠：`tether-control input --purpose "把鼠标移到窗口中部，准备点击配对页" -- mouse:move:640,400`。
  目的句随批次签名上送，两端审计行都带 `purpose="…"`，日志在对应行下方显示「目的：…」。
  原始事件 token 序列不进日志。
- 截屏：agent 截屏后额外写一张压缩缩略图到 `<TETHER_HOME>/screens/<sha12>.jpg`
  （长边 320px、JPEG q72），审计行带 `thumb="…"`，日志在对应行下方直接显示缩略图。
- 代理端日志来自 agent stdout，操控端日志来自 daemon 的 `<TETHER_HOME>/client-audit.log`；
  两者行形态一致，同一解析器与同一日志视图渲染（过滤 chips、目的行、缩略图都一样）。

## 操控端

- 连接：填配对码（+ 可选 relay、会话别名）→「连接远端」。内部执行
  `tether-control connect <码> [--relay R] [--name N]`，随后每 2s `tether-control ls --json` 轮询会话态。
- 会话绑定以 connect 返回的 sid 为准，池里存在同名旧会话也不会抢错。
- 「复制 skill 文本」：把当前会话事实（target / sid / 主机 / 策略 / 模式 / shell）与操作纪律
  （选靶机、读环境、命令表、键鼠与截屏、退出码分流、防注入）拼成可直接粘贴的 skill 文本写入剪贴板。
- 实际操作仍走 `tether-control` CLI（exec / screen / input），窗口只负责会话与日志。


## 打包预置参数（`--dart-define`）

| define | 作用 |
|---|---|
| `TETHER_RELAY` | 预置 relay（`wss://…` 或 `tether1:<region>:<apiId>`）。非空时作为配置页 relay 输入框的**默认值**，输入框仍显示且可改 |
| `TETHER_POLICY` | 预置策略 `readonly` / `confirm` / `auto` |
| `TETHER_HOME` | agent、CLI 与状态镜像的 `TETHER_HOME`（默认 `~/.tether`） |
| `TETHER_AGENT_BIN` | 直接指定 agent 可执行文件路径（优先级最高，跳过 assets 查找） |
| `TETHER_CLI_BIN` | 直接指定 `tether-control` CLI 路径（操控端用；优先级最高） |
| `TETHER_AUTOSTART` | `true` 且已预置 `TETHER_RELAY` 时，启动后自动以代理端开始会话（无人值守冒烟用；默认不自动启动） |

```bash
flutter build windows --release \
  --dart-define=TETHER_RELAY=tether1:ap-east-1:x6gt57fq2e \
  --dart-define=TETHER_POLICY=confirm
```

## confirm 策略与 `-confirm-stdio`

UI 以子进程方式启动 agent。`confirm` 策略默认要求可控终端（Windows 走 `CONIN$`），
在 GUI 管道下会直接失败，因此 UI 在 `policy=confirm` 时自动追加 `-confirm-stdio`：
提示走 stdout、`y`/`n` 走 stdin。窗口内确认条展示命令全文与 60s 倒计时，
超时由 agent 自行拒绝，UI 记录一条 warn。

## 权限显示与提权会话（PRIVILEGE）

agent **没有** `-admin` 标志：权限就是启动它的进程身份，协议内也没有提权通道（配对码是唯一凭据）。
UI 做的是把「持有者另起一个提权 agent」（SKILL §19.1 双 agent 模式）做成开关：

- 配置页 `PRIVILEGE` 卡显示本进程权限（启动时探测：Windows `IsInRole(Administrator)`、Unix `id -u`）；
  已提权时隐藏开关并说明无需另起会话。
- 打开开关后点「启动会话」：普通会话照常启动，同时另起一个**以管理员/root 身份运行**的 agent，
  会话名 `<主机名或配置名>-admin`，两个会话并存、各自独立配对。
- 提权会话固定 `auto` 策略（危险命令黑名单仍拦截）：提权进程拿不到 stdin 管道，
  `-confirm-stdio` 的确认条无法在窗口内回答；开关打开且普通会话为 `confirm` 时卡片会给出这条提示。
- 运行视图出现「普通会话 / 提权会话」标签页，日志、配对码、倒计时、停止都跟随当前标签；
  「停止会话」与退出应用会同时停两个会话（停提权会话需要**第二次**系统授权）。
- 提权必须由持有者本人在系统授权框里确认（Windows UAC / macOS `osascript … with administrator privileges` /
  Linux `pkexec`）；agent 自身不提权，UI 不代输也不保存任何密码。
- 实现上提权进程无法重定向句柄，所以 UI 生成包装脚本把输出写文件再 tail：
  `<TETHER_HOME>/elevated/` 下的 `run.cmd` + `launch.ps1`（Windows）或 `run.sh`（Unix）、
  `agent.log`、`pid.txt`、`exit.txt`；父进程的 `HTTPS_PROXY` / `HTTP_PROXY` / `NO_PROXY` 会并入脚本。
  启动器非 0 退出（UAC 被取消）时该会话记错误日志并置为 error，普通会话不受影响。

## 提示小窗

配置页的校验提示（例如「relay 地址不能为空」）以**右下角小窗**呈现：3 秒后自动消失，
小窗右上角 ✕ 可提前关闭；关闭后同一条错误会在下次尝试时重新弹出。缺二进制的红卡
（含 `go build` 命令）仍是常驻卡片，不走小窗。

## 托盘与窗口行为

- 运行态（starting / pairing / retrying / paired）关闭主窗口 = **隐藏到托盘**；配置态关闭 = 退出。
- 关闭拦截走 `WindowCloseRequestedEvent`（nativeapi）：标题栏 ✕ / Alt+F4 / 任务栏关闭
  （`SC_CLOSE`）都会被拦下并取消；裸 `WM_CLOSE`（如 PowerShell `CloseMainWindow()`、
  `taskkill` 不带 `/F`）不被 nativeapi 拦截，会直接销毁窗口并结束进程。
  L2 冒烟因此用 `PostMessage(hwnd, WM_SYSCOMMAND, SC_CLOSE, 0)` 模拟真实关闭。
- 托盘图标按状态切换：灰（未启动/已停止）、青（连接中/等待配对）、绿（已配对）、红（重连/异常）。
- 托盘菜单：状态行 / 显示主窗口 / 复制（代理端=配对码，操控端=skill 文本）/ 停止会话或断开连接 / 退出 Tether Desktop。
- 单实例：第二次启动会唤醒已有实例窗口并自行退出（loopback `127.0.0.1:47821`）。
- Linux 无托盘环境自动降级为「关闭即最小化」。

## 状态镜像（供脚本观测）

- `<TETHER_HOME>/ui-state.json`：原子写（tmp + rename），字段含 `status`、`pairCode`、
  `pairExpiresAt`、`sid`、`mode`、`policy`、`relayPreset`、`ttlSec`、`idleSec`、
  `outBytes`、`inBytes`、`agentPid`、`agentVersion`、`confirmPending`、`elevated`。
- `<TETHER_HOME>/ui-comm.log`：每事件一行 `<RFC3339> <tag> <msg>`。
- 提权会话用独立前缀：`ui-elevated-state.json` / `ui-elevated-comm.log`，互不覆盖。

## 冒烟（连线上 AWS relay）

```bash
# L1：真 UI + 真子进程 + 真 CLI，覆盖 confirm 放行 / gui screen+input / shell 拒 screen / 停止
cd client && flutter test integration_test/live_smoke_test.dart -d windows

# L2：release exe（预置 relay + policy=auto）+ 状态镜像轮询 + 托盘存活断言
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
- relay 按**源 IP** 限流：每 10 分钟 20 次 hello/connect、10 次配对尝试
  （`relay-lambda/store/store.go`）。agent 与 CLI 经同一个 `HTTPS_PROXY` 出口，agent
  重连时每 3s 再 hello 一次，连续重跑会打满预算，表现为
  `unauthenticated: connection unknown or auth window elapsed`。红的时候先等 10 分钟再重跑。

## 本地校验

```bash
flutter analyze          # 0 issue
flutter test             # 56 例：解析器 25 + 状态机 9 + widget 流程 1 + 角色流程 2 + 提权脚本 6 + 提权会话 9 + 日志尾读 4
go test ./... -count=1   # 仓库侧（含 -confirm-stdio、stdio TTY、thumb、daemon 审计用例）
```

设计契约（stdout 文法表、状态机、色板）见
[`.kiro/specs/agent-ui-client/design.md`](../.kiro/specs/agent-ui-client/design.md)。
