# 实现任务：tether — 跨平台通用远程命令桥

> 任务按依赖排序。MVP = 任务 1–9；v1 = 10–13；v2 = 14–16。
> 每个任务后括号标注对应需求编号。移植项的源仓库为 github.com/aceaura/qcs-bridge。

## MVP

- [ ] 1. 移植并泛化 proto 层
  - [ ] 1.1 从 qcs-bridge 移植 `internal/proto`（Command/Result/Heartbeat、HMAC、防重放、
        Truncate、CheckReadOnly），改 module 路径为 `github.com/aceaura/tether`。（复用约束）
  - [ ] 1.2 给 `Command` 增加 `Shell`、`Cwd` 字段，`Result` 增加 `DurationMs`、`Shell`、
        `FullOutput` 字段；更新签名 payload 与 proto 单测。（需求 4、6）
  - [ ] 1.3 新增 `CheckDangerous`（auto 模式危险黑名单）与其单测。（需求 7.3）

- [ ] 2. Transport 抽象与 SQS 后端（迁移兼容先行）
  - [ ] 2.1 定义 `internal/transport.Transport` 接口与 `Envelope`。（需求 3.1）
  - [ ] 2.2 从 qcs-bridge `client`/`qcs-agent` 的 SQS 收发抽到 `transport/sqs`，保留先删
        后执行的 at-most-once 语义。（需求 3.4、9.4）
  - [ ] 2.3 用 `sqs` 后端跑通移植过来的回归用例。（需求 3.4）

- [ ] 3. 能力探测 caps
  - [ ] 3.1 实现 shells/tools 的 LookPath 探测、Windows codepage、elevated、cwd。（需求 4.1）
  - [ ] 3.2 上线时作为 `ctrl` 消息上报；client 缓存并由 `tether info` 读取。（需求 4.2）

- [ ] 4. 执行器 exec（跨平台）
  - [ ] 4.1 shell 适配表：powershell/pwsh/cmd/bash/zsh/sh 的非交互调用与环境注入。（需求 5.1、5.2）
  - [ ] 4.2 `exec_windows.go`：Job Object 进程树 kill + OEM→UTF-8 转码 + PS UTF-8。（需求 5.3、5.5）
  - [ ] 4.3 `exec_unix.go`：Setpgid 进程组 + 超时 kill(-pgid)。（需求 5.5）
  - [ ] 4.4 ANSI 转义去除、超时标注、按 `Command.Shell`/`Cwd` 执行与校验。（需求 4.3、4.4、5.4）

- [ ] 5. WSS transport + relay
  - [ ] 5.1 `cmd/tether-relay`：配对撮合 + 会话路由 + 密文转发，无状态(内存会话表)。（需求 1.3、8.2）
  - [ ] 5.2 `transport/wss` 两端实现：读写帧 + 指数退避重连 + 读 `HTTPS_PROXY`。（需求 1.1、1.2、1.4）

- [ ] 6. 配对与端到端加密
  - [ ] 6.1 `internal/pair`：配对码生成(一次性/5min/限次)与 relay 侧校验。（需求 8.1）
  - [ ] 6.2 `internal/crypto`：MVP 用配对码派生 PSK 的简化握手得到会话对称密钥，Body 加密。（需求 8.2）
  - [ ] 6.3 会话密钥仅驻内存，agent 退出即销毁。（需求 2.4）

- [ ] 7. 执行策略 confirm / readonly
  - [ ] 7.1 `confirm`（默认）：远端终端逐条按键确认，非 y 作为 `rejected` 返回。（需求 7.1、7.4、7.5）
  - [ ] 7.2 `readonly`：接入 `CheckReadOnly`。（需求 7.2）

- [ ] 8. agent / tether CLI 组装
  - [ ] 8.1 `cmd/tether-agent`：主循环(TTL+idle+心跳+Recv) + 配对码显示 + 审计日志 +
        `scrubbedEnv` + 退出清理。（需求 2.3、2.4、8.4、8.5、9.1、9.2）
  - [ ] 8.2 `cmd/tether`：`connect`/`info`/`status`/`exec --shell --cwd --timeout`/
        `disconnect`，退出码透传。（需求 4.2、6.3、9.3、10.1）
  - [ ] 8.3 泛化 `internal/config`：去掉 AWS 专有默认，加 `TETHER_TRANSPORT`、relay 地址等。（需求 3.3）

- [ ] 9. skill 与安装
  - [ ] 9.1 `skills/tether/SKILL.md`：去 AWS 化、先 info 选 shell、先只读再改、防注入、退出码分析。（需求 10.2）
  - [ ] 9.2 `infra/install-agent.sh` 与 `install-agent.ps1`：跨平台一行安装，curl 下载(免 Gatekeeper 隔离)。（需求 2.5）
  - [ ] 9.3 交叉编译 win/darwin/linux × amd64/arm64 静态二进制的构建脚本。（需求 2.1）

## v1

- [ ] 10. Noise 完整握手(IK/XX + 配对码 PSK 防中间人)替换 MVP 简化握手。（需求 8.2）
- [ ] 11. `auto` 模式接入 `CheckDangerous`。（需求 7.3）
- [ ] 12. 大输出 `full_output` 落盘 + 结果带路径。（需求 6.2）
- [ ] 13. macOS 代码签名与公证、发布流程文档。（设计：平台风险）

## v2

- [ ] 14. 异步长任务：`exec --async` + `tether job/cancel`。（需求 11）
- [ ] 15. PTY 会话(Unix PTY / Windows ConPTY)支持交互式命令。（设计：平台风险）
- [ ] 16. 可选 `cmd/tether-mcp` MCP 适配 + relay 多节点(Redis)。（需求 10.3）
