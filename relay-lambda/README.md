# tether relay（Lambda WS 中转栈）

API Gateway WebSocket API + 单个 Lambda（按 `routeKey` 分流）+ DynamoDB 单表。
两端（agent/client）只需要 Outputs 里的 `wss://` URL，不需要任何 AWS 凭证。
relay 只转发密文分片与路由元数据，永远看不到命令与结果明文。

## 一键部署

```sh
bash infra/build.sh v0.1.0          # 先产出 dist/relay-lambda.zip（linux/arm64 bootstrap）
cd relay-lambda
sam deploy --guided                 # 首次；之后 sam deploy
```

部署完成后 Outputs 给出：

- `WssUrl`：`wss://<apiId>.execute-api.<region>.amazonaws.com/prod`
- `RelayToken`：`tether1:<region>:<apiId>`（与 URL 等价的单值写法）
- `TableName`：DynamoDB 状态表

**前置条件（一次性）**：WebSocket stage 的访问日志要求账号级 CloudWatch Logs 角色。
若部署报 `CloudWatch Logs role ARN must be set in account settings`，先创建一个
信任 `apigateway.amazonaws.com`、挂 `AmazonAPIGatewayPushToCloudWatchLogs` 的角色，然后：

```sh
aws apigateway update-account --patch-operations \
  op=replace,path=/cloudwatchRoleArn,value=<role-arn>
```

## 模板参数

| 参数 | 默认 | 环境变量 | 说明 |
|---|---|---|---|
| `SessionTTLSec` | 7200 | `SESSION_TTL_SEC` | **仅临时会话**：`exp = now + ttl + grace` |
| `LeaseSec` | 7200 | `LEASE_SEC` | 长期会话（`hello.long`）租约长度，按活动续期 |
| `DetachedGraceSec` | 1800 | `DETACHED_GRACE_SEC` | 长期会话两端都 detached 后的保留时间 |
| `ConnectMaxPerIP` | 600 | `CONNECT_MAX_PER_IP` | 每 IP 每 10 分钟的 `$connect` 拨号预算（独立于 hello 预算） |
| `LogLevel` | info | `LOG_LEVEL` | `debug` / `info` |

## 会话模式：临时 / 长期

- **临时**（hello 不带 `long`，默认）：行为不变，`exp = now + SESSION_TTL_SEC + 10m`，
  到期后 resume 即 `session_not_found`。
- **长期**（hello 带 `long: true`）：会话记录 `exp = now + LEASE_SEC`，并在 data / ping /
  resume 有活动时续期。续期是**条件写**（`exp < now + LEASE_SEC/2` 才落盘），因此每会话
  最短写间隔为 `LEASE_SEC/2`（≥ 需求要求的 `LEASE_SEC/4`）；两端都 detached 时 `exp`
  被压到 `now + DETACHED_GRACE_SEC`；任一方 `bye` 立即回收会话与 OUTBOX（不变）。
  `paired` / `resumed` 帧回显 `long`，两端以回显为准。
- 两种会话的客户端均每 4 分钟固定发 ping（业务流量不延后）；Lambda 只有确认 CONN 绑定和 SESS 记录仍存在时才回 pong，
  记录缺失回 `session_not_found`。ping 的 `GetConn + GetSession` 会产生 DynamoDB 读请求，长期会话仅在达到续期阈值时写库。
- `$connect` 使用独立的 `CONNECT` 限流维度（默认 600 / 10 分钟），长期会话的 resume 重拨
  不再消耗 hello 预算（hello 仍是 200 / 10 分钟）。



```sh
cd relay-lambda && sam delete
```

## IAM 最小权限

Lambda 执行角色只有两组权限（见 `template.yaml`）：

- `execute-api:ManageConnections` → 本 API 的 `POST/@connections/*`
- `dynamodb:GetItem PutItem UpdateItem DeleteItem Query BatchWriteItem` → 本表

外加 `AWSLambdaBasicExecutionRole` 写日志。**没有** `dynamodb:Scan`、
`execute-api:Invoke` 或通配资源。

## 成本估算（按部署时官方价目核算）

计费维度：API Gateway WebSocket **消息数 + 连接分钟数**、Lambda **调用次数 + GB-秒**、
DynamoDB **按需读写请求**。以 us-east-1 当前价目为例（部署时请以
[AWS 官方价目页](https://aws.amazon.com/api-gateway/pricing/) 与
[Lambda 价目页](https://aws.amazon.com/lambda/pricing/) 为准复核）：

- 一次典型排查会话：几百条消息（每 4 分钟一次保活 ping 也计消息）、两条连接各
  1–2 小时、几百次 Lambda 调用（arm64 256MB，每次 <100ms）、几千次 DynamoDB 按需请求。
- 量级为**几美分**；空置时（无连接、无消息、TTL 清空的表）接近零成本。
- 不配预置并发，冷启动数百毫秒可接受。

## 本地测试（无 AWS 账号）

```sh
docker run -d -p 8000:8000 amazon/dynamodb-local
DDB_ENDPOINT=http://localhost:8000 go test ./... -count=1
```

未设置 `DDB_ENDPOINT` 时 handler 测试整包跳过。真实栈端到端测试带 `e2e` build tag，
默认不参与 `go test ./...`。

## 硬限制与对策

| 限制 | 对策 |
|---|---|
| 单帧 32 KB | 密文按 16 KiB 分片，每片独立成 WebSocket 消息 |
| 消息负载 128 KB | 分片后永不触发 |
| 空闲 10 分钟断连 | 应用层 ping 每 4 分钟 |
| 单连接 2 小时 | 票据 resume 续会话，OUTBOX 补投；长期会话另有按活动续期的租约 |
| DynamoDB TTL 最终一致 | 鉴权窗口显式查 CONN# 状态，不依赖 TTL |