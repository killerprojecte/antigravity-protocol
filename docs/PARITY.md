# CLI 1.5.28 历史一致性核验

当前[协议基线](PROTOCOL.md)为 **CLI 1.6.2**。历史传输结果见
[1.5.32 核验](AUDIT_1.5.32.md)和 [1.5.30 核验](AUDIT_1.5.30.md)。以下保留 1.5.28 的原始观测，
不把旧版本的测试数量当作新版本测试数量。

目标版本是用户指定的 **Antigravity CLI 1.5.28 Linux x64**。本项目让 OpenCode、Pi
负责 agent，网关负责将 OpenAI Responses 转换为原生 Google 请求。核验日期为
2026-12-11。

当前结论：已对齐并实测覆盖若干应用协议和传输特征，但**没有证据证明 Google 服务端
无法区分本项目与原版客户端**。保留外部 agent 的提示词、工具和编排时，请求内容和
调用序列仍有明确差异。测试通过不等于整个客户端行为相同。

## 已验证的范围

后续增加了默认启用的 `native-base` 提示模式，旧版 passthrough 需手动选择：
保留原版短身份句及精简表达偏好，
第三方 harness 指令原文进入前置消息，工具和签名不改。它是适配后的基础提示，
不改变本页关于完整原版行为尚不相同的结论。详见
[PROMPT_COMPATIBILITY.md](PROMPT_COMPATIBILITY.md)。

| 层次 | 当前实现与结果 | 证据及限制 |
|---|---|---|
| 登录 | Consumer/Unified，PKCE、state、授权码交换、scoped refresh、token 轮换、提前刷新 | 原版静态/本地运行分析及本地 HTTP 测试；没有使用真实账号完成 Google 生产登录 |
| HTTP | 原生应用 UA、OAuth UA、HTTP/1、ALPN、请求头、条件 gzip、401/415 重放 | 15 个相同输入的传输回放中，请求行及有序头部、线上 body 均匹配；不等于网关自行生成了全部原版请求 |
| TLS | Linux x64 native 构建匹配捕获中提取的 ClientHello 稳定字段 | 固定公共 Go 提交、boringcrypto、Go 1.28 默认值；排除随机材料，未覆盖全部 TLS 分支 |
| 推理编码 | CCPA/AICode 独立 schema、protobuf presence、数字枚举、thinking、工具声明、session/hash、labels | 完整 178 文件 descriptor，以及 5 份原版请求 golden；未覆盖全部可能字段组合 |
| 模型默认值 | 目录输出上限为 0 时发送 16384；provider 分类及累计 usage labels | 8 次原版运行、10 个推理请求投影；不把模型名称当成唯一 provider 依据 |
| Quota project | 导入的 token project 与发现的 body project 分离；初始化 header 快照跨 refresh 保留 | 原版运行与刷新/重启测试；显式配置优先 |
| 签名与历史 | 文字签名字节拼接、消息级签名、调用自身签名、thought/text/call 原生重排 | 16 次原版工具第二轮运行，10 CCPA + 6 AICode；所有投影还经过 reasoning capsule 往返 |
| 输出与恢复 | SSE、usage、continuation/checkpoint、响应存储、后台任务和取消 | 本地协议/集成测试；不承诺不同模型调用输出相同 |
| 下游客户端 | OpenAI Node、Pi、OpenCode 的 Responses 流及工具回传 | 使用已发布真实 SDK 的往返；不是 Google 服务端验收 |

原始样本身份和完整协议说明见 [PROTOCOL.md](PROTOCOL.md)。传输捕获方法、编译器
来源、比对规则和命令见 [TRANSPORT_PARITY.md](TRANSPORT_PARITY.md)。

## 这次修正的实际差异

### 1. 普通编译器会改变 TLS

Go 1.27.5 的普通构建缺少原版的 ECH GREASE 扩展 `65037`，并带有原版没有的
certificate signature algorithms 扩展 `50`。改 User-Agent 无法解决这两个差异。

根据样本的 Go build string，找到公开提交
`747bcf6f41386dd1d2338bb8a0aad2301cc614b9`。使用这个提交、`boringcrypto`、CGO
和 `godebug default=go1.28` 后，本次提取的稳定 ClientHello 字段匹配。仅换编译器
还不够：Go 会按 module 版本保留旧默认值，所以构建脚本使用临时 module 文件明确
启用 Go 1.28 的默认行为，不改变普通构建的 go.mod。

`scripts/build-native.sh` 在生成程序前，实际发出 ClientHello 并与原版 fixture
比较。CI 提供 `native-linux-amd64` artifact；默认 Dockerfile 也使用这个构建。
普通 `go build`、`binaries` artifact 和 `Dockerfile.standard` 不附带该 TLS 匹配结论。

这不是 Google 内部编译器的完整复制。原版还标有内部 changelist 和其他 experiments。
因此结论来自实际捕获匹配，不能从公共提交相同推导出所有运行时行为都相同。

### 2. thoughtSignature 不是简单保留原来的 part

原版会把文字 part 上收到的签名提升为消息级状态。多段签名先解码为字节，再拼接：
例如 `AQ==` 与 `AgM=` 合成 `AQID`。functionCall 自带签名独立保留，不被后续文字
签名覆盖。工具第二轮历史的顺序是合并 thought、合并可见 text、然后 calls。

网关已按实测行为修正 native history 和加密 reasoning capsule。对客户端的 SSE
仍按到达顺序发送；改变的是下一次 Google 请求中的原生历史表示。没有解密或重签
Google 的 opaque 签名。

这项修正作用于升级后收到的新输出。已有的 `previous_response_id` 记录和旧 capsule
继续保留其历史内容，不会擅自改写签名布局；旧实现曾丢失的尾签名字节也不能从存储
中重新生成。需要整段历史都经过新规则时，应在升级后建立新会话。

### 3. 模型标记是 trajectory 历史

`used_claude`、`used_claude_conservative`、`used_non_gemini_model` 从目录 provider
及历史状态得到。原版的 Anthropic planner → Google executor → Anthropic planner
实验中，三个标记都持续为 true。根据当前模型名每轮重算会丢失这个特征。

网关现在把这组累计状态同时保存在会话、响应记录和 reasoning capsule 中。恢复旧
历史而字段缺失时，使用原版的保守默认。新会话与缺少字段的旧会话不是同一情况。
跨模型调用可以在明确关联的 session 中累计这些标记，但必须建立该模型自己的输入
上下文；已有 `previous_response_id` 和签名 capsule 仍绑定原模型，不能跨模型回放。

### 4. Project 字段有不同来源

原版 token 导入时的 `project_id` 能成为 quota header；`loadCodeAssist` 返回的 body
project 不会自动成为这个 header。Consumer refresh 清空持久凭据中的 project，
已建立 provider 的 header 快照仍继续有效；重启后的新 provider 不再使用它。

网关已分开这两个字段和生命周期，避免发现 project 后凭空增加
`X-Goog-User-Project`，也避免 refresh 时错误地删除仍应有效的 provider 快照。

## 已知尚不相同的服务器可见行为

| 观察点 | 原版 1.5.28 | 本项目保留 OpenCode/Pi 时 |
|---|---|---|
| 系统提示词 | 原版 OneHarness/Cortex 提示词与运行上下文 | 默认精简 base 与可选 guardrails；调用方指令原文在前置 user content。手动选择旧 passthrough 时，调用方指令在 systemInstruction |
| 用户消息包装 | 观测路径包含原版 `USER_REQUEST` 与 `ADDITIONAL_METADATA` 包装 | 按 Responses 输入语义转换，不复制原版全部上下文注入器 |
| 工具清单 | 原版内置工具及其 schema、描述、调用约定 | OpenCode/Pi 向网关提交的 function tools |
| 首次推理前的请求 | 实验、userinfo、admin、quota、trajectory ACL 等原版模块调用 | 实现登录、eligibility、模型目录、license、推理所需调用 |
| trajectory step | 来自原版内部事件日志，工具和规划会插入额外事件 | 根据转换后的内容序列推进，不等价于原版 Cortex 事件日志 |
| 子代理 | 原版 planner/executor、SubagentHub/Swarmboard 等调度及内部事件 | 外部 agent 调度；网关传递明确提供的 parent/root/type labels |
| 遥测 | 原版后台事件及独立传输 | 没有复刻原版完整遥测系统 |
| 调用时序 | 受原版调度、并发、缓存和服务端实验影响 | 受调用方、网关和运行环境影响 |

在一组冷启动 consumer mock 场景里，原版首次推理之前观测到 15 次控制面/用户信息
请求：`listExperiments` 4、`loadCodeAssist` 3、`fetchUserInfo` 2、OAuth userinfo 2、
模型目录 1、admin 1、quota 1、trajectory ACL 1。之后还有 2–3 次日志调用。
这些是特定场景的观测次数，**不是对所有账号和每次启动都固定成立的发送模板**；
并发顺序也会变化。网关没有为凑次数伪造实验、ACL 或日志操作。

在模型切换的三轮原版轨迹中，contents 数量为 `1/3/5`，request step 是 `1/4/7`，
`last_step_index` 是 `0/3/6`。外部 agent 仅提供对话内容时，缺少原版内部事件，
因此不能从内容条数恢复同一份 step 历史。该差异在 fixture 中明确保留，未将其归入
“已对齐”的字段。

即使把固定字符串补入请求，提示词语义、工具结果、状态演化及真实事件仍由不同 agent
产生。要让 Google 侧沿用原版的整套编排，应让原版运行时负责其 Google 会话，再把
外部工具/任务接到该运行时；那将是另一种架构，而不是通用 Responses 协议转换。

## 尚未取得的证据

所有原版动态实验使用合成凭据和只有 loopback 的隔离网络。真实 Google 生产登录、
eligibility、推理、服务端签名校验以及服务端实验选择没有在此次工作中运行。

TLS 回放服务器强制关闭连接，所以没有验证连接池复用、session resumption、
HelloRetryRequest、真实服务器证书选择、代理行为、TCP 分包与时序分布。ClientHello
匹配排除了随机数、session ID 内容、临时密钥、ECH GREASE config ID 和密文等随机
材料；这些字段本来就不会在两次合法连接中逐字节相同。

服务端还知道账号、授权、订阅、IP 和历史信息；本地捕获无法观察其判断规则。已知
请求差异说明不能承诺不可区分，但也不能据此断言 Google 一定识别或拒绝本项目。

## 复核入口

| 内容 | 仓库路径 |
|---|---|
| 5 份原版请求 golden | `internal/wire/testdata/original-wire-goldens.json` |
| 模型目录与历史标记 | `internal/wire/testdata/native-model-policy.json` |
| 16 份签名回传投影 | `internal/responses/testdata/original-signature-replay.json` |
| TLS gate fixture | `internal/wire/testdata/native-tls-clienthello.json` |
| 15 次传输回放摘要 | `internal/wire/testdata/transport-parity-1.5.28.json` |
| 固定 native 编译 | `scripts/build-native.sh` |
| 隔离捕获与差分 | `scripts/parity/` |
| 实际下游 SDK 往返 | `scripts/test-sdks.sh` |

```sh
go test -race ./...
go vet ./...
./scripts/build-native.sh test
./scripts/test-sdks.sh
```

以上命令使用本地 fixtures 或 SDK，不需要 Google token。换版本、修改编译器、
transport、schema 或签名逻辑后，应重新运行对应的差分和原版捕获，不能自动把
1.5.28 的结论延伸到其他原版版本。
