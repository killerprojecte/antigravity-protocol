# OAuth、身份与 HTTP 传输审计

审计日期：2026-12-12（Asia/Shanghai）。目标是 Linux/amd64 Antigravity CLI **1.5.28**，原版文件 SHA-256：

```text
ac7c7ffdd49aad6a38cf7c71177782c29d2e8d6d7c7508951ba8674cca3dfb16
```

本轮同时检查了原版可执行文件、原版在隔离 mock 服务上的实际请求、现有实现和回归测试。结论只适用于下列已覆盖的路径；不能由这些结果推出完整 CLI 已重建，或 Google 服务器无法区分客户端。

## 1. 证据与覆盖范围

可提交的原版观察记录在 [native-auth-transport-1.5.28.json](../internal/auth/testdata/native-auth-transport-1.5.28.json)。它包含每次 capture 的原始轨迹 SHA-256、请求字段、按线上顺序记录的 header、压缩前后 body 指纹、OAuth client 指纹、刷新后的原生存储字段和 TLS 稳定字段核对结果。`headers` 是对同文件 `header_profiles` 的引用；其中 `Authorization` 的值已替换为 SHA-256。没有收录 client secret、access/refresh token、PKCE verifier/state 或提示词正文。

所有动态 capture 都运行未修改的原版 binary，使用仅有 loopback 的独立 network namespace、隔离 HOME 和合成凭据；域名只解析到本地 TLS mock。**没有使用真实账号，也没有连接 Google 生产服务。** 本地 mock 的成功代表客户端完成了该分支，不代表 Google 授权、套餐资格或推理许可已通过。

下表中，“动态”表示本轮原版实际运行观察，“静态”表示原版函数及调用分支检查，“回归”表示本项目的本地自动测试。静态证据与项目测试不能替代原版端到端观察。

| 范围 | 原版证据 | 当前覆盖与边界 |
|---|---|---|
| Consumer 手动登录 | 动态 `consumer-login`、`consumer-login-oidc` | hosted redirect、授权参数、S256、code exchange、条件 userinfo |
| Consumer loopback 登录 | 动态 `consumer-loopback-display`、`consumer-loopback-state` | 用本地 browser shim 回调；错误 state 400 后正确 state 200；没有真实浏览器批准页面 |
| Consumer 过期刷新 | 动态 `consumer-refresh` | refresh form、rotation、元数据清空、当前客户端快照保留 |
| Consumer 控制面 401 | 动态 `consumer-401` | 刷新后重放 load 请求；这个 fixture 没有完成有效推理，不能当推理成功证据 |
| Consumer 推理 401 | 动态 `consumer-inference-401` | 首次 401、刷新、相同 payload 重放成功 |
| Unified consumer / GCP 基础刷新 | 动态 `unified-consumer-refresh`、`unified-gcp-refresh` | 两个 scope 集合和已存 unified token 的刷新；GCP 后续 BAIC mock 配置不完整，完整业务推理未建立 |
| Unified 初次交互授权 | 静态 `OAuthFlow.StartInteractive` / `exchangeAndScope`，本地回归 | flexible-api、32-byte state、S256、business scope 尝试与受限 consumer fallback；未得到原版完整交互动态 capture |
| 显式 named-scope token | 静态 `UnifiedTokenSource.TokenForScopes` 与 `savingTokenSource.TokenForScopes`，本地回归 | 每次刷新但不改基础凭据；可正常触发该路径的原版 plan-picker / entitlement 交互入口未覆盖 |
| 原生导入、磁盘身份来源 | 动态刷新前后存储，Import / UpdateIdentity 回归 | native project/tier 来源与 discovery 返回值分开；多账号加密存储是本项目实现 |
| Header | Consumer / unified consumer / unified GCP 动态，静态 header 构造 | OAuth 与推理 UA 不同；GCP auth_method 与 Account-Track 取值不同 |
| gzip 与 OAuth 嵌套重试 | 动态 `consumer-gzip-415`、`consumer-gzip-401-415-401` | 415 后重新进入独立 OAuth 重放层；gzip host 禁用、drain 上限另有静态与回归证据 |
| HTTP/1 与 TLS | 本轮 81 个原版目标-host ClientHello；本轮 pinned 编译器 gate | 稳定字段相符；未测试生产代理、连接复用时序、TLS 恢复和其他平台 |

`AGY_UNIFIED_LOGIN=1` 加 `login --no-browser` 的额外探测仍走 consumer client，记录名为 `unified-login`，文件明确标注这一限制。`unified-gcp-fresh` 因缺少所需的 GCP project/region 在发起网络前退出。这两项不能用于宣称 unified 交互授权或 named-scope 动态验证通过。

## 2. 本轮确认并修复的差异

| 修复 | 修复前的行为 | 原版与修复后的行为 |
|---|---|---|
| OIDC 身份优先 | 登录总是 GET userinfo | Consumer 有 OIDC email 时不发 userinfo；unified 依次采用 scoped token email、初始 token email，再调用 userinfo |
| 导入 entitlement 来源 | native `user_tier` 只进入一般 UserTier | 同时保留 `EntitlementUserTier`，不被 loadCodeAssist 的 current/paid tier 覆盖 |
| Consumer 刷新清理 | 新增的 entitlement 来源可能残留 | 与 project、quota、region、一般 tier 一同清空；GCP 保留 |
| Named-scope rotation | 将临时 scoped 返回的 refresh token、ID token 和附加过期信息写回基础账户 | 原版 `TokenForScopes` 不保存这些值；基础 Token 的普通 rotation 仍保存 |
| OAuth HTTP client / deadline | 客户端固定 30s timeout，默认每 host 2 个 idle connection | 原版 client timeout 为 0、每 host 100；基础 Token 外层限制 30s，named-scope refresh 只在调用方没有 deadline 时补 30s |
| Unified GCP header | `X-Aicode-Account-Track: gcp` | 实际应为 `business`；UA 的 `auth_method=gcp` 保持不变 |
| gzip / OAuth 层次 | 整次 do 共享一次 401 重放额度 | 每个 compressed / uncompressed HTTP leg 各有一次 OAuth 重放额度 |
| gzip 415 body drain | 沿用 401 的 4 KiB drain，没有 gzip 独立时间界限 | gzip 为最多 64 KiB / 500ms；401 路径仍为 4 KiB |
| gzip host 禁用键 | 大小写敏感 | 原版按小写 host（包括其 port）记忆禁用状态 |

实现位置：`internal/auth/{config,login,token,source,import}.go`、`internal/wire/transport.go`。CLI proxy OAuth client 的 timeout 也同步移除。相关回归在 `internal/auth/native_audit_test.go`、`internal/auth/auth_test.go`、`internal/wire/transport_native_audit_test.go`。没有修改服务器返回的资格、套餐或授权结果来让请求通过。

## 3. OAuth 请求与身份生命周期

### 3.1 Consumer 授权与 callback

授权 endpoint 为 `https://accounts.google.com/o/oauth2/auth`。原版动态观察到九个 query 字段：

```text
access_type, client_id, code_challenge, code_challenge_method,
prompt, redirect_uri, response_type, scope, state
```

其中 `access_type=offline`、`prompt=consent`、`response_type=code`、`code_challenge_method=S256`。consumer state 是 16 个随机字节的 raw URL-base64（22 个字符）；verifier 是 32 个随机字节的 raw URL-base64（43 个字符）。本轮对实际 code exchange 中的 verifier 重新计算 SHA-256，确认与授权 URL 的 challenge 对应，而不是仅检查了长度。

| 登录方式 | 原版 redirect |
|---|---|
| Browser loopback | `http://localhost:<临时端口>/auth/callback` |
| `--no-browser` / 手动输入 | `https://antigravity.google/oauth-callback` |

Consumer scopes 的顺序如下。Unified 刷新使用它们的前 5 或前 6 项；不能把 `openid` 无条件加回所有 refresh 请求。

1. `https://www.googleapis.com/auth/cloud-platform`
2. `https://www.googleapis.com/auth/userinfo.email`
3. `https://www.googleapis.com/auth/userinfo.profile`
4. `https://www.googleapis.com/auth/cclog`
5. `https://www.googleapis.com/auth/experimentsandconfigs`
6. `https://www.googleapis.com/auth/aicode`
7. `openid`

Loopback 动态负例依次提交错误 state、正确 state：callback 返回 400、200，随后只出现一次 token exchange。当前实现同样在 state 不匹配时保留会话，不向 token endpoint 发送错误 code。手动完整 callback URL 验证 state；裸 authorization code 没有可携带的 state，沿用原版粘贴流程。Callback 的成功页面样式和本地错误文案属于本地界面，不是已建立的字节级兼容面。

### 3.2 Code exchange 与 refresh form

Token endpoint 为 `https://oauth2.googleapis.com/token`，使用 POST 和 `application/x-www-form-urlencoded`。安装式 client 凭据放在表单，不使用 HTTP Basic。原版 header 中没有额外的 Authorization、Google SDK 标识或推理 UA。

| 请求 | 表单字段 |
|---|---|
| Code exchange | `client_id`, `client_secret`, `code`, `code_verifier`, `grant_type=authorization_code`, `redirect_uri` |
| 普通 consumer refresh | `client_id`, `client_secret`, `grant_type=refresh_token`, `refresh_token`；没有 scope |
| Unified consumer refresh | 普通 refresh 字段，加上述前 6 项按空格连接的 scope |
| Unified GCP / business refresh | 普通 refresh 字段，加上述前 5 项按空格连接的 scope |

当前默认 consumer/unified client ID 和 secret 已分别与原版比对指纹，回归测试也读这些捕获指纹进行比较。报告不输出 secret。仅有 client identity 相符不代表账号有权使用某条服务路径。

Token 响应可为 JSON 或 OAuth 库支持的 form/plain 形式；当前实现有对应回归。普通刷新遇到省略 refresh token 时保留原 refresh token；返回 rotation 时保存新值。缺少新 ID token 时保留已有 ID token。解析 `expires_in` 和 token extra 的本地回归不能被写成已测试 Google 生产端所有响应形式。

### 3.3 Unified 初次授权与 fallback

静态证据确认 unified 使用独立 installed client，授权 scope 为 `https://www.googleapis.com/auth/flexible-api`，state 来自 32 个随机字节（43 个 raw URL-base64 字符），使用 hosted redirect 和 S256。Code exchange 后先以初始 refresh token 请求 business scope；只在原版认定的 scope refusal 上尝试 consumer scope。

Fallback 要同时满足 HTTP **400 或 403** 与以下错误代码之一：

```text
org_internal
access_denied
invalid_scope
policy_enforced
restricted_client
access_not_configured
admin_policy_enforced
insufficient_scope_authorize
```

`invalid_grant`、任意其他 403、5xx 和网络错误都不属于这个集合。当前实现与本地回归按此区分，不把授权失败通用地转换成另一个账号路线。

这部分的直接证据是原版 `unified.(*OAuthFlow).StartInteractive`（`0xbe66900`）、`exchangeAndScope`（`0xbe67500`）、`codeassistclient.ScopeUnifiedToken`（`0xb40e500`）和 `isScopeRefusal`（`0xb40e880`）。已存 unified token 的两种 refresh form 另有动态观察；**完整 unified 登录、真实 consent 和真实企业许可未动态验证**。

### 3.4 OIDC email 与 userinfo

Consumer `consumer-login` fixture 的 token 没有 ID token，因此原版发送一次 `/oauth2/v2/userinfo`。`consumer-login-oidc` 提供含 email 的合成 ID token，原版只发送 `/token`，没有 userinfo 请求。这是本轮新增的请求数量证据。

Unified 的静态 `exchangeAndScope` 先解析最终 scoped token 的 OIDC email，缺少时解析最初授权 token 的 email，仍缺少时才调用可选 identity fetcher。当前实现按相同优先级选择；测试分别覆盖 scoped email、initial email 和 userinfo fallback，避免始终多发 GET，也避免以 userinfo 返回值覆盖已经选中的 OIDC email。

### 3.5 过期、rotation、named scopes 与并发

原版 `newRefreshingTokenSource` 设置 **300 秒**刷新提前量。`validLocked` 用 `Expiry.Round(0).Add(-margin).Before(now)` 判断，恰好相等时仍有效；零 expiry 的非空 access token 被视为有效。当前 Source 与边界回归一致。

| 路径 | 是否请求 refresh | 是否保存返回的 rotation / ID token |
|---|---|---|
| 基础 Token 仍有效 | 否 | 不变 |
| 基础 Token 过期 / 被 401 invalidation | 是 | 是；普通 rotation 保留 |
| 显式 unified `ScopedToken` / 原生 `TokenForScopes` | 每次调用都刷新指定 scope | **否**，只返回临时 access token；基础账户不变 |
| Unified 初次登录的 scope 选择 | 初始授权后做 scope refresh | 保存选中的基础凭据；不能和后续临时 `TokenForScopes` 混为一谈 |

Named-scope 的不持久化结论来自原版 `UnifiedTokenSource.TokenForScopes`（`0xb40d580`）以及 `auth.(*savingTokenSource).TokenForScopes`（`0xbe6f7c0`）：前者取基础 refresh token 并返回 scoped refresh 结果，后者只转发，没有普通 `Token` 的保存逻辑。本轮没有从原版 CLI 交互正常触发这个方法，故标为静态确认；实现修复有本地回归，未冒称动态 capture。

当前 `ScopedToken` 只提供这个底层认证原语。BAIC `FetchLicenses`（`0xb3b3f80`）与
`SearchGCPProjects`（`0xb3c2ec0`）会附加 business entitlement scope，但现有 AICode
许可入口对应的是独立 `FetchLicensesFromAICode`（`0xb380740`），其已核对调用链不
附加该 scope，不能因为方法名字相近就把它改成每次 scoped refresh。原版还存在
`cliEntitlementTokenSource.Token`（`0xb4104e0`）的同 scope 有效基础 token / 临时
cache 复用，以及 `InvalidateToken`（`0xb410160`）的相符缓存清除和失效转发。
这些 BAIC/plan-picker 入口及包装层尚未接入网关，不能声称 named entitlement
flow 已端到端完成，也不能在将来接入时仅机械替换 Token 调用。

Deadline 也分两层：consumer / unified 基础 Token 的 `newRefreshingTokenSourceWith.func1`（`0xb421000`）会施加配置的 30s timeout，即使调用方 deadline 更长；更早的调用方 deadline 仍优先。直接 named-scope `refreshUnifiedToken` 只在没有现成 deadline 时补 30s。本项目以独立 context 实现两种规则，没有用 HTTPClient.Timeout 将所有 OAuth 请求一并截断，回归通过观测 request context 验证选择规则，不等待真实 30 秒。

本项目保留跨协程与进程的刷新锁、刷新前重读磁盘、并发新登录优先、只使指定旧 access token 失效等并发保证。这些是网关多账户/多进程部署所需的实现；不以文件格式或锁细节与原版相同为目标。

### 3.6 Project、quota 与 tier 的来源

本轮与控制面审计共同确认，必须区分“原生持久化上下文”与“这次 discovery 得到的上下文”。详细 load/model 行为见 [AUDIT_MODELS_CONTROL.md](AUDIT_MODELS_CONTROL.md)。

| 来源 / 生命周期 | project | quota header | entitlement tier |
|---|---|---|---|
| Import 原生 token 文件 | `project_id` 导入一般 ProjectID，同时保留原始来源 | QuotaProject 保存同一原生 `project_id` | `user_tier` 单独保存为 EntitlementUserTier |
| loadCodeAssist 返回 | 可更新一般 ProjectID / UserTier | 不据此推导 quota | 不把 currentTier / paidTier 回灌成 imported entitlement |
| Consumer 基础 refresh 后磁盘 | 清空 | 清空 | 清空 |
| GCP 基础 refresh 后磁盘 | 保留 | 保留 | 保留 |
| 已创建的原版 provider | 使用初始化快照 | 使用初始化快照 | 使用初始化快照 |

`consumer-refresh` 直接观察到：磁盘清掉 project/tier 后，同一个原版进程的 `loadCodeAssist`、`fetchAvailableModels`、`X-Goog-User-Project` 仍使用初始化的 fixture project/tier。不能在每次刷新后把这组请求字段也立即删掉。

控制面实现用不可由 discovery 覆盖的来源字段建立 provider 快照。`opts.QuotaProject` 是显式 header override，不能反向变成原生 body project。网关自己存下的 discovered ProjectID 也不能在下次 NewClient 时被误认为原生导入上下文。

## 4. Header、压缩和重放

### 4.1 按请求种类区分 header

| 请求 | User-Agent | 认证与其他主要 header |
|---|---|---|
| OAuth token POST | `Go-http-client/1.1` | Form Content-Type；没有 Authorization |
| OAuth userinfo GET | `Go-http-client/1.1` | Bearer；没有 JSON Content-Type |
| Consumer 控制 / 推理 POST | 原生 CLI UA | Bearer、JSON Content-Type；已存 quota 非空时加 X-Goog-User-Project |
| Unified consumer 控制 / 推理 | 原生 CLI UA，auth_method=consumer | 加 `X-Aicode-Account-Track: consumer` |
| Unified GCP 请求 | 原生 CLI UA，auth_method=gcp | 加 `X-Aicode-Account-Track: business`，不是 gcp |
| 请求压缩后的推理 POST | 保留以上 header | 加 `Content-Encoding: gzip`，Content-Length 为压缩长度 |

Consumer 原版 UA 为：

```text
antigravity/cli/1.5.28 (aidev_client; os_type=linux; arch=amd64; cl=1040625269; auth_method=consumer)
```

原生普通 POST 的典型线上顺序为 `Host`、`User-Agent`、`Content-Length`、`Authorization`、`Content-Type`、可选账户/quota header、`Accept-Encoding`。gzip 的 `Content-Encoding` 位于 Authorization 与 Content-Type 之间。这个顺序由实际 Go HTTP 序列化产生，完整观察见 evidence JSON，不能只比较无序 Header map。

本轮普通请求的 `Accept-Encoding: gzip` 是响应压缩协商，与请求的 `Content-Encoding: gzip` 是两回事。没有观察到 `Accept: text/event-stream`、`X-Goog-Api-Client` 或自造的客户端指纹 header。`X-Goog-Request-Reason` 的非空条件在原版 `setHeaders` 静态确认；本轮没有带该 context reason 的原版正向动态样本，配置支持不应写成该正例已验证。

### 4.2 401、415 与 payload 保持

原版 OAuth transport 仅对 401 做一次重放；要求请求可重放、context 未取消、刷新得到非空且不同的 access token。旧 response 最多 drain 4 KiB 后关闭，再用相同请求 body 发送。刷新失败、返回相同 token 或第二次 401 不继续无限刷新。

原版 gzip wrapper 在 OAuth transport 外。隔离 fixture 的实际顺序如下：

| 推理发送次序 | 请求编码 | access token 指纹关系 | mock 返回 |
|---|---|---|---|
| 1 | gzip | A | 401 |
| 2 | gzip | B，经过一次基础 refresh | 415 |
| 3 | 无请求压缩 | B | 401 |
| 4 | 无请求压缩 | C，经过第二次基础 refresh | 200 |

这四次解压后 payload 的 SHA-256 相同，两次 gzip body 字节也相同。415 回退不是新的模型生成或消息重组，不能重新产生 requestId、改消息或重新估算 thinking 参数。当前 `do` / `doOAuth` 的分层与该观察一致。

gzip 415 会禁用当前 wrapper 对该 host 的后续压缩。原版 `checkHostAllowed` 对 host 做小写归一；本项目已对齐。原版 gzip `drainAndCloseBody`（`0xab9b400`）为最多 64 KiB，使用 500ms context timeout 并关闭阻塞 body；项目增加了相应读取上限与阻塞释放测试。

`shouldCompress` / `compressRequestBody` 的静态条件包括：POST、body/GetBody 可用、context 有效、已有 Content-Encoding 时跳过、阈值为正、body 至少达到阈值且不超过 128 MiB、压缩至少节省 `max(1, size/16)` 字节。当前 CCPA / AICode 支持路径遵循这些阈值和收益条件。原版完整 URL 谓词还包括其他 Google API suffix 与 Vertex publisher 路径；本项目只实现已支持的 CCPA / AICode inference URL 子集，不据此宣称 Vertex 全兼容。

## 5. HTTP transport 与 TLS 证据

原版 `newCloudCodeTransport`（`0xb3cf800`）显式使用 HTTP/1，关闭 HTTP/2 路由，去掉 h2 ALPN，`MaxIdleConnsPerHost=100`，`ResponseHeaderTimeout=0`。`CreateCloudCodeHTTPClient`（`0xb3cffe0`）创建的 OAuth client 只设置 transport，不设置整体 30s timeout；基础 Token 与 named-scope 的 deadline 是另外两层行为，见 3.5。本轮已修正 OAuth 默认 client 和 proxy 分支。

本轮六组包含 daily-host 请求的原版 capture，共 **81/81** 个 `daily-cloudcode-pa.googleapis.com` ClientHello，在剔除随机值和按既有 gate 规则处理 ECH GREASE AEAD 后，与 [native-tls-clienthello.json](../internal/wire/testdata/native-tls-clienthello.json) 的稳定字段相同。Mock 同时提供 h2 和 http/1.1，原版均使用 HTTP/1.1。这里比较的是 cipher 顺序、extension 顺序/长度、groups、signature algorithms、ALPN、versions 与 key-share 结构等稳定字段，不比较随机密钥本身。

本轮还重新构建了 pinned compiler，并由根任务运行 `scripts/build-native.sh probe`，**实际 compiled `TestNativeTLSProfile` gate 通过，非 skip**。编译 profile 是 Go 源码 revision `747bcf6f41386dd1d2338bb8a0aad2301cc614b9`、Linux/amd64、`GOEXPERIMENT=boringcrypto`、`CGO_ENABLED=1`、独立 modfile 的 `godebug default=go1.28`。这是对该构建与该环境的测试结果；普通 Go `go test` 中这个可选 gate 会 skip，不能替代 pinned 构建证据。构建与既有 raw transport 比较方法见 [TRANSPORT_PARITY.md](TRANSPORT_PARITY.md)。

所有 capture server 都主动 `Connection: close`。因此没有建立连接池复用、连接最大寿命、TLS session resumption、长连接跨请求时序或代理 CONNECT/TLS 的动态等价性。即使相同编译器在当前硬件通过稳定 profile gate，也不应承诺不同机器、系统信任库、代理环境和未来 Go 构建始终相同。

## 6. 验证结果与仍未覆盖的内容

本轮 auth 全套测试通过，新增/更新的关键回归包含：

- 原版 installed-client 指纹和 consumer/unified scope 顺序。
- Consumer loopback PKCE、错误 state 不消费会话、粘贴 callback 验证、会话单次使用。
- OIDC email 优先级的五种登录组合。
- 普通 refresh 的 rotation、跨 Manager 并发刷新、旧 401 invalidation 与 expiry 边界。
- Named-scope 不保存 rotation/ID token/extras，也不更新账户时间或替换基础 access token。
- Consumer / unified consumer 清除导入上下文，GCP 保留；discovery 更新不能污染原生 entitlement/quota 来源。
- OAuth HTTP client 的 HTTP/1、idle pool 与 timeout profile。
- Unified GCP `business` account-track header。
- 原版 `401→415→401→200` 嵌套重放与 payload 不变；415 后 host 大小写归一的禁用状态。
- gzip drain 的 64 KiB 上限和阻塞 response 的释放。

还需要明确保留以下边界：

1. **真实授权和访问资格。** 没有真实 consent、验证码、企业许可、Google 侧 refresh rotation 策略、撤销传播或账号策略验证。只有服务端成功返回的真实授权结果才代表这些资格。
2. **Unified 交互与计划选择。** 授权构造、scope/fallback 和 named-scope 持久化语义有静态证据与回归；真实 plan-picker、切换 plan、企业 self-assign license 等完整流程未在原版动态覆盖。
3. **其他认证/推理提供方。** 原版还存在 ADC、WIF、SSO、Vertex、Gemini API key、Hub 等实现；当前 OAuth gateway 的本次验证不覆盖它们，也不因导入 gcp token 就宣称 BAIC 端到端可用。
4. **本地生命周期差异。** 本项目使用加密多账户文件、管理 API、额外的进程锁、网关登录会话 timeout；原版使用自己的 token slot/keyring 和前端流程。Consumer callback 的本地页面、错误提示、自动检测无图形环境和监听地址细节也不保证逐字相同。
5. **完整协议特征。** 本报告没有覆盖 agent/subagent 调度、提示词、遥测、完整控制面调用集合、推理流重试/continuation 和所有后端错误。它们需要各自的原版证据，不能由 OAuth/headers/TLS 相符推导。

这些限制不影响已列出的修复结论，但限定了“对齐”的含义：在同一原版版本、同一受支持路线和已观察到的输入条件下，具体字段、header 与状态机分支已逐项修正；没有形成服务器不可区分性的证明。
