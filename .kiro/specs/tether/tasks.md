# 实现任务：tether — 跨平台通用远程命令桥

## 给执行者的约定

- 每个任务给出**文件路径、要实现的函数、测试文件、验收命令**。签名与职责在
  `design.md` 的对应小节，任务只引用节号，不重复抄。
- 常量一律从 `requirements.md` 的「常量契约表」取名，**不得写字面量**。
- 任务按依赖排序。标注 `依赖:` 的必须等前置完成。同一阶段内无依赖关系的任务可并行。
- 每个任务的验收命令必须在该任务内跑通。全量门禁：
  `go vet ./... && go test ./... && gofmt -l . | (! read)`。
- 移植任务的源仓库是 `github.com/aceaura/qcs-bridge`（本机 `W:\github.com\aceaura\qcs-bridge`）。
  函数级移植映射见 `design.md §2` 末尾的表。
- **发现 spec 与现实冲突时先改 spec 再改代码**，不要静默偏离。

阶段划分：MVP = 任务 1–12；v1 = 13–19；v2 = 20–24。

---

## MVP

### 任务 1：仓库骨架与版本

- [x] 1.1 建 `go.mod`（module `github.com/aceaura/tether`，go 1.26.0——固定的
      依赖版本 go-winio v0.6.4 / x/crypto v0.59.0 等要求 ≥1.26，原 1.25.5 不可行），按 `design.md §0`
      的三方依赖表 `go get` 全部直接依赖并固定版本。
- [x] 1.2 建 `design.md §0` 的完整目录树，每个包放一个带包注释的占位文件。
- [x] 1.3 `internal/version/version.go`：`var Version = "dev"`，供 `-ldflags -X` 覆盖。
- [x] 1.4 `internal/config/paths.go`：`Home` `ConfigPath` `AuditPath` `SessionDir`
      `LockPath` `DaemonLogPath`。**路径只能从这里来**，其它包禁止自行拼接。
- [x] 1.5 `.github/workflows/ci.yml`：`ubuntu-latest` + `windows-latest` 跑
      `go vet ./...` 与 `go test ./...`。

测试：`internal/config/paths_test.go` — `TestHomeRespectsEnv`（设 `TETHER_HOME` 后全部
路径都在其下）、`TestPathsStable`（同一进程内两次调用返回相同值）。

验收：`go build ./... && go test ./internal/config/`

---

### 任务 2：移植并泛化 proto 层

依赖：任务 1

- [x] 2.1 `internal/proto/proto.go`：移植 `NewID` `Sign` `checkSig`，加 `Command`
      `Result` `Heartbeat` `Ctrl` 四个结构（字段见 `design.md §2`）。
- [x] 2.2 实现 `commandPayload` `resultPayload` `heartbeatPayload` `ctrlPayload`，
      字段顺序严格按 `design.md §2` 的表。
- [x] 2.3 实现 `SignCommand` `VerifyCommand` `SignResult` `VerifyResult`
      `SignHeartbeat` `VerifyHeartbeat` `SignCtrl` `VerifyCtrl`。
- [x] 2.4 `internal/proto/readonly.go`：原样移植 `shellMetachars` `deniedSubstrings`
      `readOnlyPatterns` `curlAllowedShort` `curlAllowedLong` `checkCurlFlags`
      `CheckReadOnly`。`deniedSubstrings` 追加 `tether-secret` 与 `.tether/`，保留
      `qcs-secret`（原 43 条用例含对它的拒绝断言，一条不改优先）。
- [x] 2.5 `internal/proto/truncate.go`：`capHeadTail`（头 60%/尾 40%）与 `Truncate`
      （预算分配见 `design.md §2`）。
- [x] 2.6 `internal/proto/dangerous.go`：`dangerRule` 结构、`dangerousPatterns` 表
      （13 类，见 `design.md §2`）、`CheckDangerous`。**必须写上"安全网不是安全边界"的注释**。

测试 `internal/proto/proto_test.go` — 移植 qcs-bridge 的 6 个测试并扩充：

| 测试 | 断言 |
|---|---|
| `TestCommandSignVerifyRoundTrip` | 签完能验过 |
| `TestVerifyCommandRejectsTampering` | 改 `Cmd`、改 `Shell`、改 `Client`、换密钥四种篡改均拒 |
| `TestVerifyCommandRejectsStale` | `TS` 偏 10 分钟拒；偏 -10 分钟也拒 |
| `TestResultAndHeartbeatRoundTrip` | 含新字段 `Shell` `DurationMs` `TTLLeftS` |
| `TestCtrlRoundTrip` | `Ctrl` 签验与篡改 |
| `TestReadOnlyAllowlist` | 原 18 条允许 + 25 条阻止，**一条不改**；追加 `cat ~/.tether/config` 必拒 |
| `TestTruncateKeepsHeadAndTail` | 构造 `头…尾` 超限串，断言结果同时含首尾标记与 `[truncated` |
| `TestTruncateSmallPassthrough` | 小输入原样返回且 `truncated==false` |
| `TestCheckDangerous` | 13 类各至少 2 个正例；并给 20 条正常命令作负例确认不误杀 |

验收：`go test ./internal/proto/ -run . -count=1`

---

### 任务 3：crypto 配对与会话加密

依赖：任务 1

- [x] 3.1 `internal/crypto/paircode.go`：`NewPairCode` `FormatPairCode`
      `NormalizePairCode` `PairHash`（见 `design.md §4.1`）。
- [x] 3.2 `internal/crypto/handshake.go`：`GenerateKeyPair`（`crypto/ecdh`）、
      `DerivePSK` `DeriveSessionKey` `DeriveHMACSecret`（HKDF 用标准库 `crypto/hkdf`）。
- [x] 3.3 `internal/crypto/session.go`：`NewSession` `Seal` `Open` `HMACSecret`
      `Destroy`。nonce 布局与 AAD 严格按 `design.md §4.2`。
- [x] 3.4 `internal/crypto/ticket.go`：`NewTicket` `TicketHash`。

测试 `internal/crypto/crypto_test.go`：

| 测试 | 断言 |
|---|---|
| `TestPairCodeAlphabet` | 生成 1000 个码，全部字符都在 `Alphabet` 内、长度为 `PairCodeLen` |
| `TestNormalizePairCode` | `"abcd-efgh"`→`"ABCD-EFGH"` 归一；`"ab cd ef gh"` 可接受；含 `U` 报错；长度不符报错；`I`→`1`、`O`→`0` |
| `TestPairHashStable` | 同码同哈希；归一化前后哈希一致 |
| `TestSealOpenRoundTrip` | 两端用同码同 sid 派生，client 封 agent 能开 |
| `TestWrongCodeFailsToOpen` | 配对码差一位 → `Open` 返错（握手隐式失败，需求 §4.3） |
| `TestNonceMonotonic` | 连封 3 条，断言计数器 0/1/2，密文两两不同 |
| `TestReplayRejected` | 重放第 1 条密文，`Open` 返错 |
| `TestOutOfOrderRejected` | 先开第 2 条再开第 1 条，后者被拒（计数器必须严格递增） |
| `TestDirectionSeparation` | client→agent 与 agent→client 的 nonce 首字节不同，交叉解密失败 |
| `TestDestroyZeroizes` | `Destroy` 后再 `Seal` 返错 |
| `TestTicketHashNotReversible` | 哈希长度固定、不等于原票据 |

验收：`go test ./internal/crypto/ -count=1`

---

### 任务 4：线路协议 wire

依赖：任务 3

- [x] 4.1 `internal/wire/frame.go`：`Type` 枚举（11 个）、`Frame` 结构（全部字段见
      `design.md §3.1`）、错误码表常量、`Validate` `Encode` `Decode` `IsControl`。
- [x] 4.2 `internal/wire/split.go`：`Split`。**必须把 `design.md §3.3` 的尺寸推导写进
      注释**，并在 `Encode` 里断言不超 `MaxFrameBytes`。
- [x] 4.3 `internal/wire/reassemble.go`：`NewReassembler` `Add` `Sweep` `Pending`。
- [x] 4.4 `internal/wire/dedupe.go`：`NewDedupe` `Seen` `Sweep`。
- [x] 4.5 `internal/wire/keepalive.go`：`NewKeepalive` `Run` `Touch` `OnPong`。
- [x] 4.6 `internal/wire/codec.go`：`Marshal` `Unmarshal`。顺序严格为
      **签名 → Envelope → JSON → AEAD → 切密文 → base64 → 帧**，入站逆序。

测试 `internal/wire/wire_test.go`：

| 测试 | 断言 |
|---|---|
| `TestFrameSizeUnderLimit` | 满载 `ChunkBytes` 的 `data` 帧 `Encode` 后 < `MaxFrameBytes`，且余量 > 5%（分片后用满 128 KB 消息预算） |
| `TestValidateRejectsMissingFields` | `data` 缺 `sid`/`mid`、`pair` 缺 `ph` 均返错 |
| `TestSplitSingleChunk` | 小密文切出 1 帧且 `Last==true`、`Seq==0` |
| `TestSplitManyChunks` | 100 KB 密文切出 2 帧，仅末帧 `Last==true`，`Seq` 连续 |
| `TestSplitExceedsMaxChunks` | 超 `MaxChunksPerMsg` 返错而非切出巨量帧 |
| `TestReassembleInOrder` | 顺序喂入，末帧返回完整密文且字节级等于原文 |
| `TestReassembleOutOfOrder` | 打乱顺序喂入，结果仍正确（需求 3A.6） |
| `TestReassembleTimeout` | 缺末帧，推进注入时钟过 `ReassembleTimeout`，`Sweep` 返回该 `mid` 且 `Pending()==0` |
| `TestReassembleDuplicateChunk` | 同一 `seq` 重复喂入不破坏结果 |
| `TestDedupeSeen` | 首次 `false`、再次 `true`；`Sweep` 后又 `false` |
| `TestKeepalivePingOnIdle` | 空闲到 `PingInterval` 时发出 `ping` |
| `TestKeepaliveTouchResets` | 持续 `Touch` 时不发 `ping` |
| `TestKeepalivePongTimeout` | 发 `ping` 后不回 `pong`，`PongTimeout` 到时 `Run` 返错 |
| `TestCodecRoundTrip` | `Marshal` → 帧序列 → `Unmarshal` 得到相同 `Envelope` |
| `TestCodecTamperedChunkFails` | 篡改任一分片的 `Body`，`Unmarshal` 返错 |

验收：`go test ./internal/wire/ -count=1`

---

### 任务 5：能力探测与 shell 方言识别

依赖：任务 1

- [x] 5.1 `internal/caps/caps.go`：`Capabilities` `Family`（7 个枚举）`Shell` `Probed`
      `Tool` 四个结构 + `Probe` `ShellByName` `ShellNames`（见 `design.md §5.1`）。
- [x] 5.2 `internal/caps/shells.go`：`candidate` 结构、Unix 11 条与 Windows 7 条候选表
      （`design.md §5.3`）、`probeShells` `disambiguate` `markDefault` `markRecommended`
      `probeShellFeatures`。
- [x] 5.3 `internal/caps/probe.go`：`probeTools` `probeVersion` `parseSemver`。
      工具候选表：`git docker kubectl python3 python node go systemctl journalctl ss
      netstat curl jq rg tar`。
- [x] 5.4 `internal/caps/probe_unix.go`：`osVersion` `isElevated` `consoleCodepage`。
- [x] 5.5 `internal/caps/probe_windows.go`：`osVersion` `isElevated` `consoleCodepage`
      `wslDistros`。**`wsl -l -q` 必须按 UTF-16LE 解码**。
- [x] 5.6 探测总预算 10 秒、单项 2 秒，超时项以空 `Version` 上报并写入 `ProbeWarnings`。
- [x] 5.7 填 `ShellDefault` 与 `ShellRecommended` 两个顶层字段（需求 4A.9）。

测试 `internal/caps/caps_test.go` — 用 `design.md §5.5` 的 8 个用例，另加：

| 测试 | 断言 |
|---|---|
| `TestProbeNeverPanics` | 在 PATH 为空的环境下 `Probe` 仍返回可用结构 |
| `TestShellDefaultAlwaysSet` | 任何平台下 `ShellDefault` 非空 |
| `TestFamilyClassification` | `fish`→`fish`、`tcsh`→`csh`、`busybox`→`busybox`，均不等于 `posix`（需求 4A.3） |

验收：`go test ./internal/caps/ -count=1`（Windows 与 Linux 各跑一次）

---

### 任务 6：client 侧静态方言表

依赖：任务 5

- [x] 6.1 `internal/shelldoc/dialect.go`：`Dialect` 结构、7 个 family 的方言表
      （`design.md §5.4` 的表格逐行落实）、`For` `Render` `VersionNotes`。
- [x] 6.2 `VersionNotes` 必须覆盖四条：bash ≤ 3、powershell ≤ 5、fish/csh 非 POSIX、
      未知 family 不猜。

测试 `internal/shelldoc/dialect_test.go`：

| 测试 | 断言 |
|---|---|
| `TestForAllFamilies` | 7 个 family 全部有表且 `Chain`/`EnvRef`/`ExitCodeVar` 非空 |
| `TestForUnknownFamily` | 未知 family 返回 `false` |
| `TestVersionNotesBash32` | bash `Major==3` 的提示含 `declare -A` |
| `TestVersionNotesPowerShell51` | powershell `Major==5` 的提示含 `&&` |
| `TestVersionNotesFish` | fish 的提示含"非 POSIX" |
| `TestRenderOnlyPresentFamilies` | 只传入 posix shell 时输出不含 PowerShell 行 |

验收：`go test ./internal/shelldoc/ -count=1`

---

### 任务 7：执行器 shell

依赖：任务 5

- [x] 7.1 `internal/shell/shell.go`：`Request` `Outcome` 结构 + `Run` `ScrubEnv`
      `InjectEnv` `ValidateCwd`。`ScrubEnv` 剥离四个 `TETHER_*`（移植 `scrubbedEnv`）。
- [x] 7.2 `internal/shell/argv.go`：`Build` `encodePowerShell` `psPreamble`。argv 表
      8 行严格按 `design.md §6.2`。
- [x] 7.3 `internal/shell/run_unix.go`：`setProcAttr`（`Setpgid`）与 `killTree`
      （`SIGTERM` → `KillGraceTimeout` → `SIGKILL`）。
- [x] 7.4 `internal/shell/run_windows.go`：`setProcAttr` `newJob` `assignJob` `killTree`
      `prepareCmdLine`（cmd family 走 `SysProcAttr.CmdLine` 原始命令行，见 design §6.2）。
      **必须写上进程树时序注释（任务 15 后竞态已消除）与 Win8 回退 `taskkill` 的分支**。
- [x] 7.5 `internal/shell/encoding.go` + `encoding_windows.go`：`DecodeOutput`
      `decoderFor`（13 行映射表）`fallbackDecode`。
- [x] 7.6 `internal/shell/ansi.go`：`Strip`（4 条正则）`NormalizeNewlines`。
- [x] 7.7 `Run` 里串起全链路：`Build` → `setProcAttr` → `Start` →（Windows）`assignJob`
      → 收输出 → 超时 `killTree` → `DecodeOutput` → `Strip` → `NormalizeNewlines`。

测试 `internal/shell/shell_test.go` + `run_unix_test.go` + `run_windows_test.go` —
用 `design.md §6.7` 的 17 个用例。平台专属用例以 `runtime.GOOS` 跳过而非失败。

验收：`go test ./internal/shell/ -count=1`（Windows 与 Linux 各跑一次）

---

### 任务 8：执行策略 policy

依赖：任务 2

- [x] 8.1 `internal/policy/policy.go`：`Mode` 枚举、`Decision` `Policy` 接口、
      `ParseMode` `New`。
- [x] 8.2 `internal/policy/readonly.go`：`readonlyPolicy`，`Check` 调 `proto.CheckReadOnly`。
- [x] 8.3 `internal/policy/auto.go`：`autoPolicy`，`Check` 调 `proto.CheckDangerous`。
- [x] 8.4 `internal/policy/confirm.go`：`confirmPolicy`，在 tty 打印命令与来源 `client`，
      等 `y`/`n`，`ConfirmTimeout` 超时按拒。
- [x] 8.5 `internal/policy/tty.go`：`TTY` 接口、`OpenTTY`（Unix `/dev/tty`，Windows
      `CONIN$`）、`NewFakeTTY`。
- [x] 8.6 `New` 在 `ModeConfirm` 且 `OpenTTY` 失败时**返回错误**，由 agent 启动时报错退出
      （需求 7.7），绝不降级为 `auto`。

测试 `internal/policy/policy_test.go`：

| 测试 | 断言 |
|---|---|
| `TestParseModeValid` | 三个合法值解析成功 |
| `TestParseModeInvalid` | `"yolo"` 返错且错误文案列出三个合法值 |
| `TestReadonlyRejectsWrite` | `rm -rf /tmp/x` 被拒，`Reason` 非空 |
| `TestReadonlyAllowsRead` | `kubectl get pods` 放行 |
| `TestAutoRejectsDangerous` | `rm -rf /` 被拒 |
| `TestAutoAllowsNormal` | `systemctl status nginx` 放行 |
| `TestConfirmYesAllows` | `FakeTTY("y")` → 放行 |
| `TestConfirmNoRejects` | `FakeTTY("n")` → 拒绝 |
| `TestConfirmOtherKeyRejects` | `FakeTTY("x")` → 拒绝 |
| `TestConfirmTimeoutRejects` | 不喂按键，推进时钟过 `ConfirmTimeout` → 拒绝 |
| `TestConfirmShowsClient` | 输出中含 `client=kiro` |
| `TestNewConfirmWithoutTTYFails` | `OpenTTY` 失败时 `New` 返错 |

验收：`go test ./internal/policy/ -count=1`

---

### 任务 9：Lambda WS 中转栈

依赖：任务 4

- [x] 9.1 `relay-lambda/store/`：`store.go` `keys.go` `pair.go` `session.go` `conn.go`
      `outbox.go` `ratelimit.go`，函数清单见 `design.md §8.3`（共 18 个方法）。
      条目形状严格按 `design.md §8.2` 的五类。
- [x] 9.2 `relay-lambda/handler/router.go`：`Handle` 按 `RouteKey` 分流，统一兜错为
      200 + `err` 帧（不能让 Lambda 抛错导致 API Gateway 断连）。
- [x] 9.3 `relay-lambda/handler/connect.go`：`handleConnect`。**不得尝试向该连接投递消息**。
- [x] 9.4 `relay-lambda/handler/disconnect.go`：`handleDisconnect`，保留 `SESS#` 以支持 resume。
- [x] 9.5 `relay-lambda/handler/defaultroute.go`：`handleDefault` + `onHello` `onPair`
      `onResume` `onData` `onPing` `onBye`。按 `design.md §3.2` 的连接状态机校验帧类型。
- [x] 9.6 `relay-lambda/handler/forward.go`：`NewPoster` `Post` `PostErr`。
      `BaseEndpoint` 用事件里的 `domainName`/`stage` 拼。
- [x] 9.7 `relay-lambda/handler/ratelimit.go`：`checkIP`，`PAIR` 与 `HELLO` 两个维度。
- [x] 9.8 `relay-lambda/handler/logging.go`：`logJSON`。**断言式保证不写 `Body`**。
- [x] 9.9 `relay-lambda/template.yaml`：8 类资源 + 3 个 Outputs，严格按 `design.md §8.6`。
      `RouteSelectionExpression` 必须是 `"$request.body.action"`。
- [x] 9.10 `relay-lambda/README.md`：一键部署/销毁命令、IAM 权限说明、按当前官方价目核算
      的成本估算（**不要抄 spec 里的数字**）。

测试 `relay-lambda/handler/handler_test.go` — 用 `design.md §8.8` 的 16 个用例，
存储用 DynamoDB Local（`docker run -p 8000:8000 amazon/dynamodb-local`），
通过 `DDB_ENDPOINT` 环境变量切换；未设置时整包 `t.Skip`。

验收：
```
cd relay-lambda && go vet ./... && DDB_ENDPOINT=http://localhost:8000 go test ./... -count=1
sam validate --lint
```

---

### 任务 10：transport 抽象、wss 后端与 stub relay

依赖：任务 4、任务 9

- [x] 10.1 `internal/transport/transport.go`：`Kind` 枚举、`Envelope` `Transport` 接口、
      `ErrClosed` `ErrReconnecting`。
- [x] 10.2 `internal/transport/stub/stub.go`：`NewRelay` `URL` `DropNext` `KillConn`
      `Reorder`。实现 `design.md §3.2` 的同一状态机与 `§8` 的同一撮合语义。
      **先做 stub，后做 wss**——这样 wss 有可对照的参考实现。
- [x] 10.3 `internal/transport/wss/dial.go`：`Pair` `Hello` `dialWS` `backoff`。
      `dialWS` 用 `coder/websocket` + `http.ProxyFromEnvironment`（需求 1.2）。
- [x] 10.4 `internal/transport/wss/conn.go`：`Send` `Recv` `readLoop` `resumeLoop`
      `keepaliveLoop` `Close`（6 个方法，见 `design.md §1`）。
- [x] 10.5 `resumeLoop` 实现退避序列 `1s 2s 4s 8s 16s 30s…` 带 ±20% 抖动（需求 1.4），
      `resume` 成功后换新票据、**不重置 nonce 计数器**（需求 3A.7）。

测试 `internal/transport/wss/wss_test.go`（全部对 stub relay 跑）：

| 测试 | 断言 |
|---|---|
| `TestPairHelloHandshake` | agent `Hello` + client `Pair` 后双方 `SessionID()` 相同 |
| `TestWrongPairCodeFails` | 码不匹配时第一条 `data` 解密失败并返错 |
| `TestSendRecvRoundTrip` | 发 `Envelope` 对端收到相同内容 |
| `TestLargePayloadChunked` | 发 200 KB 载荷，对端完整收到；stub 侧观察到多帧 |
| `TestReorderTolerated` | `Reorder(true)` 下仍正确重组 |
| `TestDroppedChunkTimesOut` | `DropNext(1)` 后该消息超时丢弃并回 `err`，后续消息不受影响 |
| `TestResumeAfterKill` | `KillConn` 后 `Send` 阻塞而非报错，重连成功后消息送达 |
| `TestNonceSurvivesResume` | 重连前后计数器连续，无重放被拒 |
| `TestBackoffJitter` | `backoff` 的 100 次采样落在名义值 ±20% 内且序列递增 |
| `TestProxyEnvHonored` | 设 `HTTPS_PROXY` 指向一个记账代理，断言建连走了代理 |
| `TestCloseSendsBye` | `Close` 后 stub 侧收到 `bye` |

验收：`go test ./internal/transport/... -count=1`

---

### 任务 11：agent 组装

依赖：任务 5、7、8、10

- [x] 11.1 `internal/agentcore/audit.go`：`NewAudit` `Logf` `Close`。文件权限 `0600`，
      打不开时降级为仅终端并返回警告（不中断启动）。行格式严格按 `design.md §7.4` 的 10 行模板。
- [x] 11.2 `internal/agentcore/agent.go`：`Agent` 结构、`New` `Run` `handleEnvelope`。
- [x] 11.3 `internal/agentcore/exec.go`：`handleCommand` `writeFullOutput` `reject`。
      **9 步顺序不可调整**（`design.md §10.2`），尤其 `dedupe.Seen` 必须在执行之前。
- [x] 11.4 `internal/agentcore/heartbeat.go`：`heartbeatLoop` `sendHeartbeat`
      （移植 `runHeartbeatLoop`）。
- [x] 11.5 `internal/agentcore/lifecycle.go`：`lifecycleLoop` `touchIdle` `cleanup`。
      退出时发 `bye{reason}`（需求 9.5）、删 `~/.tether/sessions/`、**保留审计日志**。
- [x] 11.6 `cmd/tether-agent/flags.go`：`parseFlags`（6 个 flag）。
- [x] 11.7 `cmd/tether-agent/pairing.go`：`pairLoop` `showPairCode`。未配对时每
      `PairCodeTTL` 轮换重印；`pair_collision` 时换码重试 ≤3 次（需求 8.1b、8.1c）。
- [x] 11.8 `cmd/tether-agent/display.go`：`ShowResult`（移植 `displayResult`，加
      `client` 与 `shell`）。
- [x] 11.9 `cmd/tether-agent/run.go` + `main.go`：串起 配对 → 探测 → `New` → `Run`。

测试 `internal/agentcore/agent_test.go`（对 stub relay + `FakeTTY`）：

| 测试 | 断言 |
|---|---|
| `TestHandleCommandHappyPath` | `echo hi` → `ExitCode==0`、stdout 含 `hi`、审计有 `EXEC` 行 |
| `TestDedupeBeforeExec` | 同一 `msgID` 投两次，命令只执行一次（用计数脚本断言） |
| `TestBusyRejectsSecond` | 占住 `busy` 后第二条返回 `rejected` 含 `busy` |
| `TestUnknownShellRejected` | `--shell nosuch` 被拒，`Reason` 列出可用候选（需求 4.3） |
| `TestShellDefaultUsed` | 不指定 shell 时用 `ShellDefault`，`Result.Shell` 回填该名 |
| `TestBadCwdRejected` | 不存在的 `cwd` 被拒而非回退（需求 4.6） |
| `TestPolicyRejectWritesAudit` | 被拒命令在审计里有 `REJECTED` 行且含原因 |
| `TestLargeOutputSpillsToFile` | 超 `MaxOutputBytes` 时 `FullOutput` 指向的文件存在且内容完整 |
| `TestTTLExpiryEmitsBye` | 注入短 TTL，断言发出 `bye{reason:"ttl_expired"}` 并退出 |
| `TestIdleExpiryEmitsBye` | 注入短空闲超时，同上 |
| `TestCleanupKeepsAudit` | 退出后 `session/` 消失、`audit.log` 仍在 |
| `TestHeartbeatInterval` | 注入短间隔，断言按期发出且含 `TTLLeftS` |
| `TestScrubEnvInChild` | 执行 `env`（或 `Get-ChildItem Env:`），断言输出不含四个 `TETHER_*` |

验收：`go test ./internal/agentcore/ -count=1 && go build ./cmd/tether-agent/`

---

### 任务 12：守护进程、CLI 与 skill

依赖：任务 6、10、11

- [x] 12.1 `internal/daemon/sock_unix.go` + `sock_windows.go`：`Endpoint` `Listen` `Dial`。
      Unix 父目录 `0700`、socket `0600`、清理陈旧文件；Windows 命名管道 DACL 限当前用户。
- [x] 12.2 `internal/daemon/rpc.go`：`Request` `Response` `RPCError` + `dispatch`
      `NewClient` `Call`。9 个 method 见 `design.md §9.3`。
- [x] 12.3 `internal/daemon/naming.go`：`DeriveName` `Uniquify`。
- [x] 12.4 `internal/daemon/pool.go`：`SessionInfo` 结构 + `Add` `Resolve` `List` `Remove`。
      `Resolve` 支持别名与 `sid` 前 `HandleLen` 位；空池/歧义分别返回
      `ErrNoSession`/`ErrAmbiguousTarget`。
- [x] 12.5 `internal/daemon/queue.go`：`NewQueue` `Acquire` `Depth`。等待上限 =
      命令 `timeout` + `ResultWaitBuffer`；`noWait` 忙则 `ErrBusy`；满则 `ErrQueueFull`。
- [x] 12.6 `internal/daemon/session.go`：`Connect` `Exec` `Status` `Caps` `recvLoop`
      `Close`。`Exec` 移植 `waitResult` 的 `ID` 关联；`Status` 沿用 `StaleAfter` 阈值。
- [x] 12.7 `internal/daemon/daemon.go`：`Run` `serve` `idleWatch`。
- [x] 12.8 `internal/daemon/launch.go`：`Ensure` `spawn` `waitReady` `acquireLock`。
      Unix `Setsid` + `flock`；Windows `DETACHED_PROCESS` + 命名管道原子性。
- [x] 12.9 `cmd/tetherd/`：`main.go` `flags.go`，调 `daemon.Run`。
- [x] 12.10 `cmd/tether/`：9 个文件（`design.md §11` 的表），含 `resolveTarget`
      `clientID` `FormatResult` `FormatSessions` `FormatCaps`。退出码严格按需求 6.6 的表。
- [x] 12.11 `internal/config/relayurl.go`：`ParseRelayURL` `FormatRelayToken`。
- [x] 12.12 `skills/tether/SKILL.md`：frontmatter + `design.md §13` 的 12 个章节要点。
      **第一条纪律必须是"先 `tether ls --json` 选靶机，多于一个且用户未指明时问用户"**。
- [x] 12.13 `infra/install-agent.sh` + `install-agent.ps1`：移植 `design.md §14` 的
      四个工程细节；`TETHER_RELAY_URL` 预置时免交互。
- [x] 12.14 `infra/build.sh`：`build_matrix`（6 目标 × 3 二进制）+ `build_lambda` +
      `checksums`。

测试：
- `internal/daemon/daemon_test.go` — `design.md §9.6` 的 15 个用例，全部经
  `TETHER_HOME` 重定向。
- `cmd/tether/format_test.go` — `TestFormatResultThreeSections`（`[REJECTED]`/
  `[stderr]`/`[exit_code=N]` 三段齐备）、`TestFormatSessionsStableColumns`、
  `TestExitCodeMapping`（9 个码逐一验证）。
- `internal/config/relayurl_test.go` — `TestParseRelayTokenExpands`
  （`tether1:us-east-1:abc` → 正确 wss URL）、`TestParseRelayURLPassthrough`、
  `TestParseRelayURLRejectsHTTP`。

验收：
```
go test ./... -count=1
go build ./cmd/...
bash infra/build.sh v0.1.0-dev && ls dist/SHA256SUMS
```

手动端到端（stub 或真实栈各一遍）：
```
tether-agent -relay <url> -policy confirm      # 远端，记下配对码
tether connect ABCD-EFGH --name lab            # 本地
tether ls && tether info --shells --target lab
tether exec --target lab -- "echo hello"
tether disconnect --target lab
```

真实栈路径已自动化为 `test/e2e/`（build tag `e2e`，TestMain 现编 relay+agent
二进制，真 WS 全链路：配对→caps→exec→bye；另含错码拒绝）：
`go test -tags e2e ./test/e2e/ -count=1`。注意 agent 先打印码后注册 hello，
客户端对 `pair_not_found` 需短暂重试（daemon Connect 同样适用）。

---

## v1

### 任务 13：完整 Noise 握手

按 `design.md §4.5` 实现 Noise_XXpsk3（`github.com/flynn/noise`，需 `go get` 并
固定版本）：新增 `internal/crypto/noise.go`（`NewNoiseHandshake` `Write` `Read`
`SessionKey`）；`wire` 加 `TypeHS`、`ProtocolVersion=2`、hello/pair 的 pk 放宽；
`wss`/`stub`/`relay-lambda/handler`/`cmd/tether-relay` 按 §4.5 时序改造。
`handshake.go` 的 4 个函数原样保留（原位替换不可行，理由见 §4.5）。（需求 8.2）

验收：任务 3 的全部测试不改一行仍通过；任务 10 的握手测试按新时序更新后全绿；
新增 Noise 测试：错 PSK 握手失败、transcript 篡改失败、两端 SessionKey 一致。

### 任务 14：auto 模式接入

`cmd/tether-agent/flags.go` 放开 `-policy auto`，接 `policy.autoPolicy`；
启动时在终端与审计打印醒目警告。（需求 7.3）

### 任务 15：消除 Windows 进程树竞态

`internal/shell/run_windows.go` 改为 `CREATE_SUSPENDED` 启动 → `assignJob` →
用 `CreateToolhelp32Snapshot(TH32CS_SNAPTHREAD)` 枚举该 PID 的线程并逐个
`ResumeThread`。新增 `resumeAllThreads(pid int) error`。（`design.md §6.4`，竞态已消除）

失败路径：resume 失败必须杀掉已挂起的进程并返回错误，不能留下挂起僵尸；
`assignJob` 失败（Win8 前嵌套 job 不支持）时仍要 resume 线程并走 `taskkill` 回退。

验收：新增 `TestNoGrandchildEscapesJob` — 启动一个立即派生孙进程的脚本，断言超时后
孙进程也被杀。

### 任务 16：macOS 签名与公证

`infra/notarize.sh` + 发布文档。（需求 13.4）

### 任务 17：自建 `tether-relay`

`cmd/tether-relay/main.go`：单进程实现同一线路协议与同一撮合语义，内存会话表。
给不愿用 AWS 或需要内网闭环的场景。（需求 3.4）

验收：任务 10 的全部测试把 stub 换成 `tether-relay` 后仍通过。
实现方式：`wss_test.go` 的 relay 构造抽为 `newTestRelay(t)`，默认 stub；
设 `TETHER_WSS_RELAY=real` 时 TestMain 现编 `tether-relay` 二进制并启动，
测试经一个**故障注入 WS 代理**（测试专用 helper，透传 JSON 帧）连真 relay：
`DropNext`/`Reorder` 在代理层丢弃/乱序 `data` 帧，`KillConn(role)` 按首帧
（hello→agent、pair/resume→client）识别角色后断连，计数类断言在代理层统计。
验收命令：`TETHER_WSS_RELAY=real go test ./internal/transport/wss/ -count=1`。

### 任务 18：OUTBOX 边界完善

`OutboxMaxItems` 溢出时的降级策略（§8.2：跨角色丢弃最旧并记日志，保持有界）、暂存帧的
部分投递失败重试（已成功分片精确删除，重投只补未投递分片）、会话关闭时的批量清理
幂等性（重复 bye/断连不报错、不删错条目）。

验收（DynamoDB Local 真跑）：`TestOutboxOverflowDropsOldest` — 溢出丢最旧、总数保持
`OutboxMaxItems`、记 evict 日志；`TestResumePartialFailureRetries` — 部分投递失败后
已成功分片被精确删除，再次 resume 只补投未投递分片、不重复投递；
`TestCloseCleanupIdempotent` — 重复 bye/$disconnect/CloseSession 不报错，其他会话条目不受影响。

### 任务 19：harness 排他锁

按 `design.md §9.7` 实现：`Session.hold`、`hold`/`release` RPC（§9.3 表已列）、
exec 前置锁检查（`held` → CLI 退出码 9）、`tether hold --target X [--ttl 5m]` /
`tether release --target X [--token T]`、`ls` 的 `held-by` 展示。常量
`HoldDefaultTTL`/`HoldMaxTTL` 落 daemon 包。追加 §9.7 的 4 个测试。
（非目标清单里标为 v1 的那条）

---

## v2

### 任务 20：PTY 会话

Unix PTY / Windows ConPTY，支持交互式命令。（`design.md §16` 的全平台风险行）

### 任务 21：异步长任务

`tether exec --async` + `tether job <id> [--tail N]` + `tether cancel <id>`。（需求 11）

### 任务 22：MCP 适配

`cmd/tether-mcp/main.go`，工具名 `tether_ls` `tether_info` `tether_exec` `tether_status`。
（需求 10.4）

### 任务 23：多远端并行增强

同一条命令扇出到多个 target 并汇总结果；`tether exec --target a,b,c`。

### 任务 24：中转加固与后端决策

自定义域名、WAF 速率规则、`sqs` 后端的长期去留决策。
本文件为历史执行记录；权限管理与 `-elevate` 双会话模式已被 `.kiro/specs/remove-policy-single-session/` 取代
已被 multi-session-desktop 取代（会话模型与 UI 结构），历史条目保留不改写。
