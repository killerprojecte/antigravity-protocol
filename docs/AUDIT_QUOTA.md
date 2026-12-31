# 账号额度：原版 CLI 核验与 panel 映射

当前基线为 **CLI 1.6.7**。[重新采集的 9 组 `usage --json` 样本](../internal/wire/testdata/native-quota-summary-1.6.7.json)中，`remaining_fraction` 按 protobuf float32 的最短往返小数输出，例如 `0.9798726`，不再扩展为 `0.9798725843429565`。百分比显示仍保留两位小数。只含旧版顶层 `buckets` 的响应现在正常返回空 `groups`；同一桶同时设置余额和比例仍会触发 oneof 错误。

## 1.5.28 历史核验

以下记录以 **Google 官方 Antigravity CLI 1.5.28 的实际执行结果、
内嵌 protobuf descriptor 和已定位函数**为依据。没有用第三方管理器的配额
分组表、模型名称推测或本地 token 消耗估算账号剩余额度。

## 原版来源与复查

| 项目 | 值 |
|---|---|
| 官方下载 | [agy_cli_linux_x64.tar.gz, 1.5.28](https://github.com/google-antigravity/antigravity-cli/releases/download/1.5.28/agy_cli_linux_x64.tar.gz) |
| 归档 SHA-256 | `b648a39bbab6d15c9b8516395cc59a14e39ae6c3ead23dc7f9d98cfe37371613` |
| 原版可执行文件 SHA-256 | `ac7c7ffdd49aad6a38cf7c71177782c29d2e8d6d7c7508951ba8674cca3dfb16` |
| 原版命令 | `agy usage --json` |
| 观测日期 | 2026-12-12 |
| 数据文件 | [native-quota-summary-1.5.28.json](../internal/wire/testdata/native-quota-summary-1.5.28.json) |

官方 GitHub 仓库发布说明和二进制，本次没有将其称作开放的 CLI 实现源码。
动态核验运行未修改的官方可执行文件，在只有 loopback 的 network namespace
内连接本地 TLS 模拟服务，并使用 bubblewrap 隔离文件系统和合成 OAuth 账号。
提交的 fixture 包含每个 case 的输入、真实发出的额度请求、原版结构化输出、
退出码和 stdout 哈希。Authorization 已替换为占位标记；没有真实账号或对话。

可以从 fixture 提取某个 `upstream_response`，包装成
`{"retrieveUserQuotaSummary": ...}` 后复查：

```sh
unshare --user --map-root-user --net python3 scripts/parity/capture.py \
  --target /absolute/path/to/official/antigravity \
  --out /absolute/path/to/quota-capture \
  --fixture-response /absolute/path/to/quota-case.json \
  --timeout 20 -- usage --json
```

这证明的是原版对明确合成响应的实际处理，不是 Google 生产账号的端到端验证。

## 请求与原生结构

实测 consumer 请求为 `POST /v1internal:retrieveUserQuotaSummary`，默认主机是
`daily-cloudcode-pa.googleapis.com`。body 使用已发现的 `project`；本次固定身份
的 body 为 `{"project":"fixture-project"}`。没有添加推测的模型列表或额度窗口。

请求继续使用现有原生认证与控制面传输：当前账号的 Bearer token、
`Content-Type: application/json`、原生 CLI User-Agent，以及独立来源的
`X-Goog-User-Project`。body 的项目与 quota header 的项目来源不能互相替代，
详见 [认证与传输审计](AUDIT_AUTH_TRANSPORT.md)。

实际解码类型为
`google.internal.cloud.code.v1internal.RetrieveUserQuotaSummaryResponse`。
实现现在复用仓库内的 1.5.28 descriptor，接受其原生 ProtoJSON 语义：

| 原生字段 | panel/API 字段及含义 |
|---|---|
| `groups[].displayName` | `groups[].display_name`，按服务端顺序保留 |
| `groups[].description` | `groups[].description`，信息组即使没有 bucket 也保留 |
| `groups[].buckets` | 原顺序逐条保留，不按模型名称或窗口合并 |
| `bucketId` / `displayName` | `id` / `display_name` |
| `description` | `description`，包括停用原因 |
| `window` | `window`，完全使用服务端标签，不预设 5 小时或周窗口 |
| `remainingFraction` | `remaining_fraction`；protobuf **float32**，有 presence |
| `remainingAmount` | `remaining_amount`；int64 计数，以十进制字符串交给网页避免精度丢失 |
| `disabled` | `disabled`；保留底层余额，但停用状态优先展示 |
| `resetTime` | `reset_time`；保留真实时间，缺失时不编造 |
| 顶层 `description` | 原样保留 |
| `modelAvailabilities` | 按 descriptor 解码后的原生 map，保留 `state` 和 `explanation` |
| `bankedResets` | 保留原生补充重置信息；本功能不发起领取操作 |

`remainingFraction` 和 `remainingAmount` 是 **oneof**。同时出现时原版会报告
ProtoJSON 错误，本实现也报错，不自行决定其中一个。未知字段由原生解码规则忽略。
CCPA 的窗口字段是 `window`；`refreshWindowLabel` 属于另一条 AICode schema，
不应该混入这个响应的字段映射。`quotaSummary`、`response` 包装也不是本端点
的根响应结构，因此不做未经原版证明的自动解包。

这里的剩余比例来自账号控制面。Responses 返回的逐请求 token usage、AI credits
余额及账号配额是不同的数据；没有把它们互相换算，也没有将本地请求统计冒充
官方剩余额度。

## 实际动态结果

9 个提交的 case 都实际观察到原版额度请求；其中 7 个命令成功，2 个为预期的
无摘要或无效 oneof 错误。不能把“进程运行过”描述成 9 个成功响应。

| Case | 原版观测及本实现处理 |
|---|---|
| `normal` | `0.9798726` 在结构化输出中是 `0.9798725843429565`；保留 float32 原值 |
| `duplicate` | 同组两个 `window=5h` 的 bucket 分别为 52% 和 23%，原版保留两条；删除原实现的 `ambiguous` 和丢弃百分比逻辑 |
| `missing-count-disabled` | 缺失余额不输出 fraction/count；计数为 120；明确 fraction=0 保留 0；disabled 保留数值并标停用 |
| `groups-info` | 空 bucket 信息组、组说明、无名称组都保留，不擅自重命名成固定模型分组 |
| `legacy-buckets` | 只有废弃的顶层 buckets 时，原版 usage 命令提示没有摘要；本实现不把旧 buckets 编造成 groups |
| `meta` | 原生模型可用状态和 banked reset 输入通过 descriptor；panel API 保留这些字段 |
| `refresh-window-label` | 原版 CCPA 忽略这个 AICode 字段，结构化输出没有 window |
| `invalid-fraction` | 原版结构化输出保留 1.1 / -0.2 的 float32 值，不能暗中改成 100% / 0%；进度条可以限制绘图宽度，显示数值仍保留 |
| `both` | fraction 和 amount 同时出现会被原版 oneof 解码拒绝，本实现同样拒绝 |

## 百分比显示与已知旧版 UI 问题

1.5.28 `UsageModel.renderQuotaGroup` 的有效比例显示公式为：

```go
fmt.Sprintf(" %.2f%%", float64(protobufFraction)*100)
```

对应静态位置：函数 `0x0da725e0`，float32 转 float64 的指令在
`0x0da7382b`，格式字符串位于 `0x0800ca54`。panel 使用同一数值与格式：
例如 `0.9798726` 显示 **97.99%**，明确 0 显示 **0.00%**。后端提供未舍入的
`remaining_percent` 给进度条，同时提供 `remaining_percent_display` 两位小数
文本，避免网页二次舍入偏差。此前四舍五入到一位小数的实现已删除。

这里有一个必须区分的原版行为：1.5.28 的 `usage --json` 数据已经能区分
缺失余额和计数余额，但旧交互 TUI 会把这些情况误画成 0%。官方
[1.5.29 CHANGELOG](https://github.com/google-antigravity/antigravity-cli/blob/c41a9ac00a3e6f59dac39b694747df65e415c404/CHANGELOG.md#1529)
明确修复了这一错误。本 panel 依据原生数据，缺失时显示
`Quota info unavailable`，计数型显示 `N remaining`，不会复刻旧 UI 的 0% 误报。
该展示修正不改变所使用的 1.5.28 原生请求、认证或响应 schema。

## 缓存、并发和范围

原版 `NewCodeAssistClient` 为 `retrieveUserQuotaSummary` 初始化缓存的
TTL 是 `0x45d964b800` 纳秒，即 **300 秒**，赋值指令位于 `0x0b3b5f40`。
`RetrieveUserQuotaSummaryResponse` 的强制刷新分支会清理缓存并调用
`ForceRefresh`。本实现因此采用每个认证 Client 独立的 300 秒成功缓存，
panel 手动刷新绕过缓存。

网关同一账号的并发请求共享当前 fetch，避免批量刷新重复请求。等待者可以由
自己的 context 取消，不会被一个持有 mutex 的上游请求卡住。网络错误返回
错误；不会更新为 0% 或覆盖最近一次成功快照。返回值做副本隔离，防止某个
panel 调用改写共享缓存。

原版 `store.Manager.shouldRefreshQuotaWhileStreaming` 还有 **60 秒**的流中
刷新门槛（`0x0d6ab646`）。这是 CLI agent 运行调度的一部分。本网关不复制
整个 agent 调度器，依赖 panel 拉取与手动刷新，因此没有声称后台流中刷新
时机也已完全复刻。

当前实现覆盖项目已有的 consumer CCPA 账号路线。企业 BAIC / Vertex、
直接 Gemini API key、AI credits 钱包查询与补充重置领取不属于本功能新增能力。
上游百分比、配额分组、重置时间和套餐变化仍以实际账号返回为准。

## 验证

```sh
go test -race ./internal/wire -run TestQuota -count=1
```

回归直接对照提交的原版 `command.data`，并检查真实方法、路径、body 和原生
header。另有账号缓存隔离、300 秒有效期、手动刷新、上游错误、并发合并和
等待取消测试。这些测试不依赖真实 Google 账号，也没有修改其他原生协议基准。
