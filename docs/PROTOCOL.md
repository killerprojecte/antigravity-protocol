# 协议基线与兼容边界

本项目把 OpenAI Responses 转换为 Antigravity CLI **1.6.7** 的原生请求。
OpenCode、Pi 负责 agent 循环、工具执行、规划和子代理；网关负责 OAuth、原生传输、
请求/响应转换以及跨轮次状态。代码中的兼容声明按这个边界理解。

默认 `prompt_bridge` 使用精简基础 system，并把调用方指令原文放进一条前置 user
消息；它改变指令层级，不是完整原版 harness。旧版 passthrough 继续将调用方指令
放在 system 字段，需手动选择。选择范围和切换方式见
[PROMPT_COMPATIBILITY.md](PROMPT_COMPATIBILITY.md)。

## 证据来源

| 项目 | 固定值 |
|---|---|
| 原版发行包 | 官方更新源 `cli_linux_x64.tar.gz`，[1.6.7 发行及构建信息](evidence/official-release-1.6.7.json) |
| 原始来源与逐文件定位 | [1.6.7 extraction provenance](../internal/wire/schema/antigravity-1.6.7-provenance.json) |
| 可执行文件 SHA-256 | `aecc6f5f38c7b8176a3b8ce4e5bf43f400a07a23d81cd892cb24cfcf73ab2eb6` |
| 完整 FileDescriptorSet | 14 个显式根，179 个文件，2,070,395 字节，依赖闭包完整 |
| Descriptor SHA-256 | `09d9cfc02af779f42f4550a807a475fcfdfa83ae879f58e608549a7805af451b` |

[原版发行包](https://storage.googleapis.com/antigravity-public/antigravity-cli/1.6.7-6098544143237120/linux-x64/cli_linux_x64.tar.gz)
通过更新清单 SHA-512 和 GitHub 发行附件 SHA-256 校验。原版沿用 1.6.5 的 Go 修订 `0066243b49`，
应用 BuildCL 为 `1055525670`。[隔离实测](../internal/wire/testdata/native-user-agent-1.6.7.json)确认两条路由的应用 UA 和独立的 OAuth UA。

[Linux amd64 原生传输回放](../internal/wire/testdata/transport-parity-1.6.7.json)使用合成凭据和仅回环网络。
将原版输入交给网关传输层后，CCPA 16/16、AICode 15/15 的请求行、有序请求头、请求体（含 gzip）逐字节一致，
TLS ClientHello 稳定字段一致。两条路由各包含一次流式推理，其余为认证和控制面请求。与 [1.6.5 样本](../internal/wire/testdata/transport-parity-1.6.5.json)相比，本次 CCPA 多采集到一次 `/oauth2/v2/userinfo`，因此总数由 30 变为 31。

与 1.6.5 的[结构差异](../internal/wire/schema/antigravity-1.6.7-diff.json)显示，175 个文件逐字节相同，4 个变化。CCPA 和 AICode 推理描述符均未变。Jetski 服务移除了 `WebSearchRedirect` 消息，Cortex 和语言服务新增错误分类、计划、权限及 MCP 路由等字段。详见 [descriptor 说明](../internal/wire/schema/README.md)。

[9 组配额样本](../internal/wire/testdata/native-quota-summary-1.6.7.json)确认，`usage --json` 用最短可往返的 float32 小数输出 `remaining_fraction`。网关保留该值，百分比显示仍保留两位小数，详见[配额核验](AUDIT_QUOTA.md)。

[模型能力开关对照](evidence/native-kv-blocks-1.6.7.json)覆盖 CCPA、AICode 两条路由。切换 `supportsKvBlocks` 后，两轮工具交互的请求字段、角色和 part 结构、标签名及生成配置均未变化。

[1.6.7 推理实测](evidence/native-inference-1.6.7.json)复用了 [1.5.28 合成响应](../internal/wire/testdata/native-inference-wire-1.5.28.json)中的 15 个场景，覆盖续传、SSE 分帧、用量、思考内容和工具签名。首请求生成配置、推理次数、最终状态、文本及原有用量计数均与历史观测一致；6 个工具场景回传的模型内容也一致。
[混合搜索实测](../internal/wire/testdata/native-web-search-1.6.7.json)另含两条路由各 3 个请求。指定 `domain` 时，只有搜索请求追加 `site:`，回传摘要保留原始查询。

仓库的 `internal/wire/testdata/original-wire-goldens.json` 保留五份历史 1.5.28 脱敏实测请求，
覆盖 CCPA 普通/数字枚举/工具第二轮，以及 AICode level 7/工具第二轮。
`internal/wire/schema` 保留原始 descriptor，运行时使用 protobuf reflection 编码。

公共 Go protobuf 不接受原始 descriptor 中部分 Google 内部 metadata extensions
和未使用的 MessageSet 定义。`schema.go` 仅规范化内存中的 reflection 副本，
原始 descriptor 文件不变，推理消息的字段号、类型、枚举和 presence 保持不变。

这些证据能够验证客户端字段结构、编码和已覆盖的执行分支。它们不能证明 Google
生产账号的 eligibility、服务端实验、所有 enterprise 路由或者模型采样结果。

历史对照还包括 16 次原版签名/工具回传实验、8 次模型目录/默认值实验，以及 15 个
请求的原始 HTTP/TLS 传输回放。完整覆盖矩阵、具体差异和未验证项见
[PARITY.md](PARITY.md)；固定编译器及传输数据见
[TRANSPORT_PARITY.md](TRANSPORT_PARITY.md)。
1.5.28 模型、控制面、认证及流处理的详细历史证据见
[CLI 1.5.28 审计总表](AUDIT_1.5.28.md)。旧场景的通过只覆盖
该场景，不能推广成所有模型、身份状态或服务端行为的证明。

## OAuth

### 端点与应用参数

| 用途 | 端点 |
|---|---|
| 授权 | `https://accounts.google.com/o/oauth2/auth` |
| token 交换/刷新 | `https://oauth2.googleapis.com/token` |
| 用户信息 | `https://www.googleapis.com/oauth2/v2/userinfo` |
| 本地回调 | `http://localhost:<port>/auth/callback` |
| hosted 回调 | `https://antigravity.google/oauth-callback` |

Consumer client ID：
`1071006060591-tmhssin2h21lcre235vtolojh4g403ep.apps.googleusercontent.com`

Unified client ID：
`884354919052-36trc1jjb3tguiac32ov6cod268c5blh.apps.googleusercontent.com`

代码提供从公开安装包恢复的 installed-client 参数默认值，也允许配置自有
OAuth client。它们与用户的 access/refresh token 不同；用户 token 仅存入加密账户文件。

### Consumer

登录 scopes 按原版顺序为：

1. `https://www.googleapis.com/auth/cloud-platform`
2. `https://www.googleapis.com/auth/userinfo.email`
3. `https://www.googleapis.com/auth/userinfo.profile`
4. `https://www.googleapis.com/auth/cclog`
5. `https://www.googleapis.com/auth/experimentsandconfigs`
6. `https://www.googleapis.com/auth/aicode`
7. `openid`

PKCE verifier 使用 32 个随机字节的无 padding base64url 编码，challenge 为 SHA-256
后的无 padding base64url。Consumer state 使用 16 个随机字节，Unified 使用 32 个。
授权参数包含 `access_type=offline`、`prompt=consent`、`response_type=code` 和 `S256`。
完整 callback URL 校验 state；原版支持的 bare code 粘贴也保留。

Token 请求使用 `client_secret_post`：

```http
POST /token HTTP/1.1
User-Agent: Go-http-client/1.1
Content-Type: application/x-www-form-urlencoded
```

授权码交换 form 包含 `client_id`、`client_secret`、`code`、`code_verifier`、
`grant_type=authorization_code`、`redirect_uri`。Consumer refresh 只包含
`client_id`、`client_secret`、`grant_type=refresh_token`、`refresh_token`；
不会加入 `scope`、`redirect_uri` 或 `code_verifier`。

授权码交换得到的 OIDC id_token 已含 email 时，原版可直接取该身份信息，不再 GET
userinfo；缺失时才走用户信息端点。这是已认证 token 交换结果的身份读取顺序，
不是把客户端自行提交的任意 JWT 当作授权凭据。

### Unified

初次登录只请求 `flexible-api`，使用 hosted 回调。代码交换后先请求 business
五个基础 scopes；只有已恢复的特定 400/403 OAuth 错误码才转 consumer scoped refresh。
`invalid_grant`、网络故障和任意 403 不会被当成这种分支。

Unified 后续 scoped refresh 使用五个 form 字段，额外字段是 `scope`。
Consumer track 的 scoped refresh 使用基础五项加 `aicode`，不重新加入 `openid`。
基础 token 提前 300 秒刷新。刷新响应缺少 refresh token 时保留旧值，返回新值时原子更新。
跨线程和跨进程刷新锁防止同一账号并发重复刷新或覆盖轮换后的 token。

额外 named-scope 的 `TokenForScopes` 与基础 Token 刷新分开：原版直接返回所需
scope 的 access token，不把该次 refresh_token/IDToken/expiry 覆盖基础凭据。
本项目按该分支对齐。基础 consumer 和 unified-consumer 刷新会清空持久化
project/tier 来源；unified-gcp 保留。已有 provider 使用初始化快照，新实例重新
读取凭据，不能混为一谈。OAuth client 不设置全局 30 秒 timeout；基础 Token 的
外层刷新包装仍施加 30 秒上限，额外 named-scope 刷新则保留已有 deadline、只在
缺省时补 30 秒。这两个调用层不能由一个 HTTPClient.Timeout 取代。

### 401

上游返回 401 时，transport 对旧 token 做条件失效，获得一个不同的新 token 后，
使用相同请求体重放一次。刷新失败、token 不变或上下文已取消时，不无限循环。
OAuth 401 重放与推理层错误重试是两个独立层次。
gzip 415 的外层未压缩重放会重新进入 OAuth 层，因此可以出现
`401 → refresh → 415 → identity body → 401 → refresh → 200`；不能用一个全局
“已刷新”标记提前阻断第二个 compression leg。

## 原生 HTTP

Consumer CCPA 默认 host 为 `daily-cloudcode-pa.googleapis.com`。
AICode 默认 host 为 `aicode.googleapis.com`。端点可以通过配置覆盖。

Linux amd64 的应用 UA 基线：

```text
antigravity/cli/1.6.7 (aidev_client; os_type=linux; arch=amd64; cl=1055525670; auth_method=consumer)
```

应用 UA 按原版构造顺序生成：固定原版版本和构建 CL、编译目标的 `GOOS/GOARCH`，
再附加当前认证方式。平台取自编译时常量，不读取客户端 UA 或运行时环境变量；
GCP 认证使用 `auth_method=gcp`。其他平台构建使用自身编译目标，
不会把 Windows/macOS 冒写成 Linux。UA 与 TLS 是独立层，后者还受编译器和硬件影响。

| 请求头 | 实现条件 |
|---|---|
| `Authorization: Bearer ...` | 推理与控制面请求 |
| `User-Agent` | 原生应用 profile |
| `Content-Type: application/json` | 原生 POST |
| `Accept-Encoding: gzip` | Go HTTP transport 的正常行为 |
| `X-Aicode-Account-Track` | Unified consumer 为 consumer，GCP 为 business；不能原样发内部 gcp 字符串 |
| `X-Goog-User-Project` | 普通请求使用显式 `quota_project` 或导入 token 的项目快照；AICode 配置 GET 单独使用 `AICODE_DEV_PROJECT` |
| `X-Goog-Request-Reason` | 显式 `request_reason` |
| `Content-Encoding: gzip` | 达到阈值、收益和 host/path 条件的原生推理请求 |

请求不会因为发现了 body project 就自动增加 quota header。普通已观测路径没有额外
`X-Goog-Api-Client`、子代理专属 header 或显式 `Accept: text/event-stream`。
原生 transport 只启用 HTTP/1，关闭 HTTP/2 和 h2 ALPN，单 host 最多 100 个 idle 连接。

Quota project 的来源和寿命单独保存：原版 consumer refresh 清空 token 文件中的
project，但已建立的 provider 仍使用初始化时捕获的 quota header；进程重启后不再
从已清空的凭据恢复它。服务端新发现的 body project 不会将这个 header 重新开启。
网关保留同样的区分，普通请求的显式 `quota_project` 具有最高优先级；下述 AICode
配置 GET 使用其独立 developer project 规则。

gzip 固定使用原版的 `gzip.DefaultCompression`（`-1`，Go 内部为 level 6），复用
writer，并将压缩产物限制在 `n - max(n/16, 1)` 字节以内。达不到这个收益就保留
原始请求。网关默认不设置本地阈值：省略或 `null` 对应内部 `nil`，初始阈值为
`0`，随后使用账号远端 `gzip-request-min-bytes` 的 `intValue`。有效环境变量
`AGY_GZIP_REQUEST_MIN_BYTES` 优先于显式 JSON `gzip_min_bytes`，再优先于远端值。
旧 JSON 的 `0` 和 `1` 都继续覆盖远端；移除字段或改为 `null`，并移除有效环境覆盖，
才会跟随远端更新。固定压缩级别和收益检查不受远端阈值影响。
OAuth/STS/userinfo 等 host 不参与。415 会对同一请求未压缩重放一次，并对该 host
关闭后续压缩；响应 gzip 仍由 transport 处理。
详细原版 1.5.30 证据和迁移见 [Gzip](GZIP.md) 与
[远端配置](REMOTE_CONFIG.md)。

普通 Go 1.27.5 构建在 TLS 上缺少原版的 ECH GREASE 扩展，并多出 certificate
signature algorithms 扩展。推荐的 Linux x64 native 构建固定 Go 公共提交
`0066243b4935ff7770fb5f9d519495a2cebe15ef`、`boringcrypto` 和 Go 1.28 默认值，
已匹配本次捕获提取的 ClientHello 稳定字段。这个结论排除随机材料，不覆盖连接复用、
session resumption、时序和 Google 服务端检测逻辑。

## 控制面

CCPA 使用 `/v1internal:<action>`。首次 `loadCodeAssist` 的 metadata 仅含
`ideType: ANTIGRAVITY`，已有 project 才放入 `cloudaicompanionProject`。
只有 provider 初始没有 project、load 返回 project 且没有 paidTier 时，执行
已观测到的第二次 load。已有 provider project 优先，不被另一返回项目替换。
模型目录由 `fetchAvailableModels` 获取，project 为空时请求体省略该字段。
`entitlement.userTier` 与 `location` 也有来源条件：只有原版
`CLIAuthProvider.GetEntitlement()` 返回非空 userTier 时才加入 entitlement，并读取
`GetGCPLocation()` 作为可选 location。它们不是从 `loadCodeAssist.paidTier/currentTier`
直接复制；没有独立 entitlement 时不会补造 tier。目录请求不填
`requestId`。

首次目录请求后，缺少 `currentTier` 对象会触发 free-tier onboarding；存在该对象
但 project 为空时不会仅因此 onboard。操作未完成时约一秒轮询 typed long-running
operation；HTTP 或 operation error 阻断推理。成功后重新 load，当前 body project
来自重新查询或原有 provider，不能直接用 onboarding operation 的 project 替换，
也不能把新发现项目升级成 token 文件来源。显式 `onboard_tier` 是网关扩展。
`projectValidationError` 字段本身不被改造成额外的本地 403 门槛，上游实际拒绝仍
按原响应返回。具体 fresh/cached/restart/onboard 分支见
[模型与控制面审计](AUDIT_MODELS_CONTROL.md)。

AICode 的原版实测路径通过 `v1alpha:fetchLicenses` 获得 userTier，并转换为内部
cached entitlement。它不会先额外调用 CCPA `loadCodeAssist`。
显式刷新模型目录也重新执行 eligibility/load，避免账户计划更新后一直使用旧 tier。

### 原版远端配置路径

账号初始化后，独立 worker 立即尝试 `POST /v1internal:listExperiments`，之后
每 60 秒刷新。首轮等待的是本次尝试结束，失败也允许继续；没有有效值时 Gzip 为
`0`。成功响应完整替换 flags，缺失或错误 oneof 的 Gzip 值归零；HTTP、网络或
ProtoJSON 解析失败保留旧快照。CCPA 不额外编造固定超时，生命周期 context 可取消；
调用方可以取消自己的等待。

Consumer 的 `use-aicode-mendel: boolValue=true` 可将配置获取切到
`GET /v1alpha:fetchConfig`，取 `experimentConfig.experimentFlags` 与
`enabledExperimentIds`。首轮 CCPA→AICode handoff 使用 `1.5 秒 - CCPA 已耗时`，
常规 AICode 请求上限 10 秒，配置缓存 30 秒；失败回 CCPA，同轮最多一次 AICode。
成功空快照不会人为保留迁移开关。AICode 配置 GET 使用原版 UA/OAuth，quota header
只使用非空 `AICODE_DEV_PROJECT`；未设置时删除该 header。

凭据变化会废弃过时响应、清理 AICode 缓存与 scope 冷却，撤销三个原版凭据敏感
flags；Gzip 和 preprod flag 保留。Lazy token refresh 会合并调度一次 10 秒上限的
异步刷新。账号替换、删除或服务关闭会停止相应 worker。

实际执行的远端控制是全局 Gzip、Mendel 配置来源和配置端点的 preprod 选择。
下载其他已知类型 flags 不表示执行它们；显式推理 `route`、模型实验执行器、shadow
请求和企业 BAIC 配置不在该实现范围内。原版把模型目录和 experiments 并行放在同一
poll 中；网关保留现有模型目录缓存，两者生命周期独立。字段、错误分支、环境优先级、
动态证据及升级说明见 [REMOTE_CONFIG.md](REMOTE_CONFIG.md)。

### 模型目录与 thinking

模型名、模型枚举、thinking 能力和预算、输出上限来自真实目录；在线可选性由
agentModelSorts 与 disabled 控制。deprecated alias 的接受是明确的网关扩展，
不能当成原版 CLI 一定接受的模型名。

Hydrogen 变体按 effort 聚合：对外公开 `gemini-4-hydrogen` 与
`gemini-4-hydrogen-tiered`，内部保留各档位对应的原生模型 ID 和 model enum。
Responses 的 `reasoning.effort` 在请求转换前选定具体目录变体；XHigh 的目录
等级 `100` 在 CCPA 请求中原样保留，并触发整条请求的数字枚举序列化，不能改成 `7`。
缺失档位或显式变体与 effort 冲突时返回错误，不静默降档。聚合也遵循通用后缀和
原版静态兼容名称。1.5.31 省略 effort 时，首先采用可用的
`groupedModels[family].defaultThinkingSuffix`，再采用同族全局默认，最后才是
medium 或原版档位顺序中的首个可用项。服务端后缀按原版去除首尾空白并转小写；
缺失、无效或 disabled 档位不能成为默认。缺少 defaultAgentModelId 时仍需从
agentModelSorts 恢复全局默认，而非固定 high。显式 effort / 变体仍然优先。
平面目录模型 supportsThinking=true 不代表可显式调档。
原版二进制隔离捕获、AICode 差异及 Sub2API 实现对照见
[thinking compatibility](THINKING_COMPATIBILITY.md)。
显式模型覆盖用于修正元数据，不能替代服务端账号授权。
目录 `maxOutputTokens` 为 0 时，普通原生 builder 的发送默认值为 16384；非零值
原样保留，调用方显式指定的输出上限优先。目录本身仍保留 0，不把发送默认值误报为
已发现的模型最大容量。

## CCPA 推理

```http
POST /v1internal:streamGenerateContent?alt=sse
```

结构示意：

```json
{
  "project": "ACCOUNT_PROJECT",
  "requestId": "agent/CONVERSATION/MILLIS/TRAJECTORY/STEP",
  "request": {
    "contents": [],
    "systemInstruction": {"role":"user","parts":[{"text":"CALLER_INSTRUCTIONS"}]},
    "tools": [{"functionDeclarations":[]}],
    "generationConfig": {"thinkingConfig":{"includeThoughts":true,"thinkingLevel":"HIGH"}},
    "labels": {},
    "sessionId": "SIGNED_FNV1A64_DECIMAL"
  },
  "model": "CATALOG_MODEL_ID",
  "userAgent": "antigravity",
  "requestType": "agent"
}
```

实际字段由 protobuf presence 决定，示例中的空数组不是要求全部输出。
`userPromptId`、`serviceAccount` 不由普通 caller 加入。Credits 只在显式启用时加入。

### ID 与 labels

`sessionId` 是原始 conversation ID UTF-8 的 FNV-1a 64 位结果，转换为有符号
int64 十进制字符串；不能用语言默认 hash，也不能先规范化 UUID。
例如 `abc` → `-1792535898324117685`。

外层 requestId 与 `labels.request_id` 不同。后者使用 trajectory ID 加本次模型调用
序号，前者包含请求类型、时间、trajectory 和 step。Gateway 保持 conversation/trajectory
关联，但本地 step 按转换后的内容序列计算。外部 agent 的 compaction、工具事件和子代理
调度与原版不同，因此 step 计数并不代表完整复刻了原版内部 agent 事件日志。

常用 labels 包括 `cascade_id`、`root_cascade_id`、`trajectory_id`、`last_step_index`、
`request_id`、`trajectory_source`、`model_enum`、模型族标记；子代理的 parent/root/type
可以通过下面的 metadata 显式提供。所有 label 值是字符串。

`used_claude`、`used_claude_conservative`、`used_non_gemini_model` 是 trajectory
历史标记，不能只根据当前 model 名称重算。新会话从 false 开始；当前目录的
`API_PROVIDER_ANTHROPIC_VERTEX` 会设置前两个标记，非 `MODEL_PROVIDER_GOOGLE`
会设置第三个；一旦为 true，在后续调用中保持。恢复的旧历史缺少字段时，原版默认
`used_claude=false`，另两项为 true。网关在会话、存储记录和加密 reasoning envelope
中维护这组累计值。Gemini target 的判断是另一套 provider/name 规则，不能把两者混用。

### Thinking 和 Schema

原版基本 builder 根据目录生成 `includeThoughts` 和 thinking level/budget。
optional `false`、`0` 的存在性被保留。CCPA thinking level 大于 4 时，整条消息切换为
数字枚举输出，包含工具 Schema 的 `type`，不能只转换 thinkingLevel 一个字段。

| Native level | 数值 |
|---|---:|
| LOW | 1 |
| MEDIUM | 2 |
| HIGH | 3 |
| MINIMAL | 4 |
| EXTRA_HIGH | 5 |
| MAX | 6 |
| XHIGH | 7 |

未显式指定 temperature/top_p/JSON 输出格式时，网关保留原版默认省略。
调用方显式传入这些配置时，使用原生 schema 支持的字段表达它们；这是协议可表达的
兼容扩展，并非声称原版 agent 默认会发送这些参数。

## AICode 推理

```http
POST /v1alpha:streamGenerateContent?alt=sse
```

它是独立的平铺 schema，不能把 CCPA 请求直接换 URL：

```json
{
  "aicode": {"experience":"chat-gemini-3.1-pro-low"},
  "contents": [],
  "systemInstruction": {"role":"user","parts":[]},
  "tools": [],
  "labels": {},
  "generationConfig": {"responseMimeType":"","thinkingConfig":{"includeThoughts":true}},
  "sessionId": "SIGNED_FNV1A64_DECIMAL",
  "entitlement": {"userTier":"ACCOUNT_TIER"}
}
```

`experience` 是已恢复的 1.5.28 普通调用路径固定值，不能凭模型目录名称推测或改写。
这条路由的模型选择由该 experience 和服务端 entitlement/配置决定；不能把 Responses
的任意 model 名称当成 AICode 平铺请求中的 model 字段。

1.5.31 的 AICode Part 已包含 `mediaResolution`；Responses 图片的 `detail`
映射在两条路由中均保留，不再被旧版 AICode 兼容代码删除。新增 audio/document/
spreadsheet metadata 与 function-response fileData 定义也已收录；这不表示网关新增
了上传服务、实时语音或媒体输出接口。

AICode 使用默认字符串枚举，丢弃不支持的 thinking level，按原版转换补齐
`responseMimeType: ""` 以及 Schema 部分 optional 零值。其 functionCall 没有 CCPA
的 partialArgs/willContinue，finish reason 也没有 CCPA 的 CONTINUATION。
响应是平铺 `candidates`/`usageMetadata`，没有 CCPA 的外层 `response`。

## 流、工具与签名

CCPA SSE data 是 `{response:{candidates,usageMetadata,...},...}`，AICode 是平铺响应。
解析支持 CRLF、未知 protobuf 字段和 normal EOF；CCPA 拼接同一 block 的多行 data，
AICode 仅取最后一行，两者不能共用一种 SSE 假设。普通裸 JSON 不作 data event。
原版 `[DONE]` 不是合法
protobuf JSON，因此不会把它当作上游成功结束标记。

两条路由的 `stream_idle_timeout_seconds` 默认均为 300 秒。每次推理从发起请求计到收到响应头，
之后每次阻塞读取都有独立的 300 秒。收到 SSE 注释（如 `: keep-alive`）也算读到了字节，
不产生模型输出；本地处理事件期间停表。Responses 请求从模型发现开始计入 `request_timeout_seconds`，
首轮远程配置等待、排队与后续推理共用这个截止时间。每段续接都必须收到自己的候选；
只有 trace 或 usage 的段按 `EMPTY_UPSTREAM_STREAM` 失败，不能将前一段的部分输出标为完成。
网关向 Responses 客户端每 15 秒发送的注释、每账号 60 秒的远程配置轮询均不能延长上游读取时限。
原版计时器和回环观测见 [1.5.32 流式时序](AUDIT_1.5.32.md#流式时序)。

工具历史保留以下原生形态：

1. `user` 内容。
2. `model` 的 thought/text/functionCall parts。
3. `model` role 的 functionResponse，保留相同 function ID。

Google 返回的真实 thoughtSignature 保持 opaque，不重签或用占位值覆盖。对原版
Gemini thinking builder 已证实的无调用签名分支，按其条件给第一条调用加入原版
固定占位值；这不是从 reasoning 文本重新生成真实签名。文字 part 上的
签名按原版提升为消息级状态；多片段先 base64 解码，再按到达顺序拼接字节并重新编码，
不是拼接 base64 字符串，也不能只保留第一段。functionCall 自带的签名保持独立。
原版下一轮的 model parts 先合并 thought，再合并可见 text，最后放 functionCall；
网关的原生历史按这个顺序回传，而面向 Responses 的流式事件仍按实际到达顺序输出。
Responses 下游通过 `reasoning.encrypted_content` 保存完整 native assistant turn，
同时绑定账户、模型、item/call IDs 和可见内容 hash，防止重复回放或者把修改后的工具参数
悄悄替换回旧的签名内容。丢弃 reasoning 的客户端可以在限定保留期内按相同 call ID、
name、args 找回原始签名，但跨账号或跨模型不能复用。

`partialArgs` 只支持原版已验证的字符串参数片段拼接，不把任意 JSON-path patch 当成
完整参数。参数必须组成有效对象，才会成功结束调用。

Usage 是每个流阶段的累计快照。OpenAI `input_tokens` 含缓存子集，`output_tokens`
含 reasoning 子集；不能逐条累加 SSE 的 usage。Continuation 保留初次输入账目，
输出和 reasoning 按已提交阶段累计。

CCPA 保留 continuation token、原有 contents/system/tools/config，重新生成 requestId。
只有已提交 checkpoint 的中断可恢复，避免重复输出或重复执行工具；没有 checkpoint 的
已输出内容不会被当成可安全重试。AICode 没有套用这套 CCPA continuation orchestration。
即使 HTTP 客户端将 TLS 证书校验失败包装为网络错误，也不重试。调用上下文仍有效时，临时传输超时可按原有条件从 checkpoint 恢复。
[地域限制实测](evidence/native-location-1.6.7.json)中，两条路由都将 `google.rpc.ErrorInfo.reason = LOCATION_NOT_ELIGIBLE` 显示为 `This feature is not available in your location.`。网关保留 HTTP 状态和上游状态码，不转发 `Retry-After`，即使 CCPA 在 checkpoint 后收到此类 503 也不再续传。仅凭错误文本或无类型的 `reason` 字段不会触发该规则。
首包 429/503 直接交给调用方 harness，不在 Generate 内快速重发；401/415 属于
传输层重放，checkpoint 后恢复属于另一分支。终止原因按各路由 descriptor 解析后
转成 completed/incomplete/failed，未知终止不再错误地作为成功。详见
[推理 wire 审计](AUDIT_INFERENCE_WIRE.md)和 [Responses/harness 审计](AUDIT_RESPONSES_HARNESS.md)。

## 会话、子代理和编排边界

网关按以下信息维护会话：`previous_response_id`、原始输出 item/call ID、加密 reasoning
envelope，以及显式 `metadata.agp_session_id` / `X-Agp-Session-ID`。
`prompt_cache_key` 是客户端缓存亲和提示，`Session-ID` / `X-Session-ID` 也可能被多个
独立请求共用；它们不会被提升为原生 conversation identity。
完全不带关联信息的两次请求无法可靠判断是否属于同一会话，会各自建立会话。

需要显式标注子代理关系时，可发送：

```json
{
  "metadata": {
    "agp_session_id": "CHILD_CONVERSATION_ID",
    "agp_parent_cascade_id": "PARENT_CONVERSATION_ID",
    "agp_root_cascade_id": "ROOT_CONVERSATION_ID",
    "agp_subagent_type": "research"
  }
}
```

每个子代理使用独立 session；父代理通过自己的工具机制启动、等待和收集结果。
网关只把显式 parent/root/type 关系转换成原生 labels。它不会推测隐藏子代理关系，也
不会注入原版 `invoke_subagent` 工具、系统提示词、Swarmboard 或内部调度事件。

因此可实现的是 **原生传输及消息特征的兼容**。使用不同 agent、不同提示词和不同
工具编排时，不能承诺与 Google 原版 agent 的完整推理行为、采样输出和服务器侧
不可见状态达到 100% 相同。
