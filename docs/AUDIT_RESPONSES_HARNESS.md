# CLI 1.5.28：Responses 转换、客户端配置与子代理边界

本页核对第三方 agent 到原生请求之间的转换。原版基准为 Linux x64 1.5.28，
ELF SHA-256 为 `ac7c7ffdd49aad6a38cf7c71177782c29d2e8d6d7c7508951ba8674cca3dfb16`。
原版实验均使用只有 loopback 的 network namespace、隔离文件系统、合成令牌和本地
TLS 服务；没有真实 Google 登录、推理或生产服务端验签结论。

## 审计覆盖与修复

| 边界 | 核对方法与结论 | 实现或保留的区别 |
|---|---|---|
| 模型选择 → Responses 转换 | 原版 Hydrogen 选择/序列化 fixture；真实 HTTP discovery → resolver → converter → protobuf encoder | 先解析实际模型，再转换 effort；目录 100 保持 100；未支持的选择返回 400 |
| 普通 thinking 模型 | 原版 `gemini-3-flash` 六个合法 CLI effort 均拒绝 | supportsThinking 不再自动提供调档；无原目录元数据的显式 custom 模型仍是扩展 |
| 客户端配置 | 读取发布的 Pi 1.9.1、OpenCode AI 2.5.1 和 OpenCode 配置/variant 源码 | 只公布实际支持的档位；显式 native variant 只公布自身档位 |
| candidate 数量 | 原版单 candidate 的 index=1 成功；两个 candidate 失败 | 从检查 index=0 改为检查 cardinality≤1，避免漏收合法输出或拼接两个候选 |
| finishReason | 两条路由各自的原版 descriptor；原版异常终止动态投喂 | 已知数值先由 wire 按路由正规化；过滤/长度/错误明确区分；未知终态不能 completed |
| 工具参数与工具结果 | 原版 read_file/partialArgs 工具回合；已发布 SDK 的第二轮请求 | 参数片段只接受原版支持的形态；工具结果仍使用 role=model、response.output |
| 缺省 functionCall.id | 原版 CCPA 完整/增量、AICode 完整三条工具回合 | 改为原版小写 UUID v4，去除 call_ 前缀；下游 call_id 和回放 response.id 保持关联 |
| toolResponseKey | 原版缺省、result、custom_result 三组均发送 output | 不把存在但在此路径未使用的字段当作格式规则 |
| thoughtSignature | 原版签名字节碎片、文字/思考/调用组合；两条路由工具回放投影 | 真实签名保持 opaque；消息签名与调用签名分别处理；缺省占位分支由 wire 按原版条件处理 |
| 历史与签名绑定 | HTTP 级四种回放路径，同模型与跨模型测试 | capsule、previous_response_id、item reference、call fallback 绑定实际变体及账号 |
| system/developer 指令 | 两种 prompt profile + 三种真实 SDK 第二轮 payload | native-base 按用户要求移动指令；这改变层级，是显式适配策略 |
| 子代理 | 重新运行原版 self 与 fork 两组，8 次推理请求；关键函数直接调用核验 | 子代理仍由 OpenCode/Pi 编排；网关提供会话/parent/root/type 关系转换 |
| 请求计数、时间与轨迹事件 | 原版父子会话、fork、工具轮次与本地状态代码对照 | Responses 消息不能完整恢复 Cortex 事件图，不声称 step/inbound_edges/节拍一致 |

## 1. 思考能力与调档必须分开

`wire.SupportedThinkingEfforts` 根据原版 selector 的目录规则给出可用选项。它不从
`supportsThinking=true` 推断六档，不把某个模型的 thinkingLevel 数字反解为所有模型
通用的 effort。Hydrogen 的标准 family 有 low、medium、high、xhigh；tiered family
只有 high、xhigh。实际账号缺少哪个变体，配置就不提供哪个选项。

Pi 的实现尤其需要小心：`thinkingLevelMap` **缺少** minimal/low/medium/high 键时，
Pi 会认为该选项可用；`null` 才会禁用。因此生成器先明确关闭所有选项，再只打开
已证实的 native effort。对于支持 thinking 但不能调档的平面模型，所有选项都为
null，仍保留 `reasoning:true` 以接收模型的思考输出，默认请求不发送 effort=none。
Pi 自身的 clamp 规则会把应用主动指定的不可用档位调整到可用档位；这属于 Pi 的
行为，网关收到直接请求时仍严格校验，不静默降档。

OpenCode 当前配置使用 `capabilities.reasoning.supported` 和实际 `effort` 数组。
支持思考但没有 controls 的模型不产生 variants。这里配置中的 `tools:true` 是
OpenCode 配置 schema 的布尔值，不能与底层 AI SDK 的 tools 对象混淆。旧版
`opencode-v1` 配置则覆盖 variants，并明确禁用无效的通用档位。

`client-config --model <fixed-selector>` 保留用户指定的公开地址，能力和 limits 使用
已解析的变体。既不能导出整个 canonical family 丢失固定选择，也不能盲目把公开
地址改成原生 ID：例如公开 flash-medium 对应原生 flash-low，后者作为公开名称
又表示 low 档。实际 CLI 导出后再经过 resolver 的回归覆盖了这个名称冲突。

依据与回归：

- [OpenCode 配置 reasoning schema](https://github.com/anomalyco/opencode/blob/79e3cdab47aafb40f855422926596c49b69ee25c/packages/schema/src/config/provider.ts)。
- [OpenCode variant 生成器](https://github.com/anomalyco/opencode/blob/79e3cdab47aafb40f855422926596c49b69ee25c/packages/core/src/variant.ts)。
- [生成配置的目录测试](../internal/clientconfig/catalog_controls_test.go)及[发布 SDK 请求测试](../internal/clientconfig/check-sdk-config.mjs)。
- SDK 测试固定在 [test-sdks.sh](../scripts/test-sdks.sh)：四种模型配置、22 次 Pi/OpenCode provider 请求，外加原有三种 SDK 的两轮工具/签名往返。

这些测试没有启动完整 OpenCode/Pi TUI；旧 OpenCode v1 配置是源码/文档核对，
没有把当前 OpenCode AI SDK 的通过当作旧版运行时通过。

## 2. 终止状态不能靠数字猜

两条原生路由使用不同的 Candidate.FinishReason 枚举。比如 CCPA 的 10 是
MODEL_ARMOR，AICode 的 10 是 IMAGE_SAFETY；UNEXPECTED_TOOL_CALL 分别是 15 和 14。
wire 层必须先使用该路由的 descriptor 解析，Responses 层再按名称转换。

| 正规化后的原生终态 | Responses 结果 |
|---|---|
| STOP，或有合法输出且正常 EOF、没有显式终态 | completed |
| MAX_TOKENS | incomplete，reason=max_output_tokens |
| SAFETY、RECITATION、BLOCKLIST、PROHIBITED_CONTENT、SPII、MODEL_ARMOR、图像安全/违禁/复现限制 | incomplete，reason=content_filter |
| MALFORMED_FUNCTION_CALL、UNEXPECTED_TOOL_CALL、TOO_MANY_TOOL_CALLS | failed，upstream_tool_error |
| 未被 wire 完成处理的 CONTINUATION | failed，continuation_exhausted |
| OTHER、IMAGE_OTHER、NO_IMAGE、MALFORMED_RESPONSE、未知数字或名字 | failed，upstream_finish_reason |

原版 executor 对一部分未成功终态会丢弃本轮并重新推理。网关把对应状态交给第三方
harness，不在一个 Responses 请求内偷偷运行原版的完整 agent 重试循环。因此
“原生终态解析正确”与“整个任务执行过程相同”是两个不同的结论。

原版正常 text 后没有 finishReason 也可以在 EOF 成功；不能为了严格而无证据地
要求每条成功响应都必须含 STOP。ProtoJSON 的缺省 enum 0 没有 presence，解析后
也可能被省略，不能承诺区分所有显式 0 与缺失字段的来源。

## 3. 历史、指令和工具保持到哪一层

转换保留第三方工具名称、参数 schema、工具调用 ID 和结果。只支持 Responses
function tools；Google 与 OpenAI 的 hosted tool 名称、权限和运行时不能凭名字
等同。不能承诺严格执行的附加语义会明确报错，具体参数见 [Responses 契约](RESPONSES.md)。

Google 返回的 thoughtSignature 不能从可见 reasoning 文本重建。网关保存原生
assistant turn，并放入账号绑定的加密 capsule；客户端应原样保留 encrypted_content。
父模型与子模型、不同账号、同 family 的 high 与 xhigh，都不能混用已签名历史。
此前若状态只记录 canonical family，无法可靠补出旧签名由哪个变体产生，升级后应
新开该会话，不能靠改写旧状态伪造迁移。

OpenAI 的 input_tokens 包含缓存子集，Google CLI 展示的 input_tokens 可以是扣除
缓存后的量；这是下游协议的语义换算。累计 usage 也不能把每一帧都再加一次。基础
SDK 测试已经核对缓存、推理、总计与工具第二轮回放；不代表生产服务端的真实计费。

默认 native-base 仍遵循先前确定的产品选择：精简基础 system，第三方指令原文放在
前置消息，保留必要 guardrails 的显式 system 选项。它没有复制原版完整 Cortex
system、环境和工具说明。移动指令会改变指令层级，也不会让 Google 看不见第三方
agent 的文本。旧 passthrough 需要手动开启。详见 [提示词桥接说明](PROMPT_COMPATIBILITY.md)。

## 4. 原版子代理：两组实际运行

新增证据 [native-subagent-audit-1.5.28.json](../internal/wire/testdata/native-subagent-audit-1.5.28.json)
记录 self 与 Fork=true 两组，均运行真正的原版进程，每组 4 次 inference。ID 仅为
显示关系而正规化为 PARENT/CHILD；保留原始捕获和请求 SHA-256，不包含完整提示词、
用户消息或凭据。工具由合成实验项 `invoke-subagent-config` 的 enabled/allowFork
启用，不能据此认为每个生产账号都启用了该实验。

### self 子代理

1. 父代理首次推理暴露 invoke_subagent、define_subagent、manage_subagents，以及
   send_message 等工具。该场景共 13 个工具。
2. Google 响应中的 invoke_subagent 调用由本地 handler 执行。父代理得到普通
   functionResponse.output 后可以继续请求；本次捕获中父代理的第二次请求先于
   子代理的首次请求出现，表明它不是把同一个 HTTP 请求变成嵌套子请求。
3. 子代理有独立 cascade_id 和 trajectory_id，带 parent_cascade_id、root_cascade_id、
   subagent_type=self，并增加来自父轨迹的 inbound_edges。子代理首次上下文是
   独立的 user content，而非直接复制父代理全部历史。
4. 子代理完成后，父代理后续请求出现新的 user 消息和指向子轨迹的 inbound_edges。
   父代理使用自己的 trajectory 和递增 request_id 继续推理。

```mermaid
sequenceDiagram
    participant P as 父代理执行器
    participant G as Google 推理接口
    participant C as 子代理执行器
    participant M as 本地消息系统
    P->>G: 父会话推理
    G-->>P: invoke_subagent 调用
    P->>C: 创建独立会话
    P->>G: 工具结果后继续
    C->>G: 子会话推理与关系 labels
    G-->>C: 子任务结果
    C->>M: 发送完成消息
    M-->>P: 新消息和轨迹引用
    P->>G: 带结果消息继续
```

这个图描述本地编排与已观察到的请求关系；不是服务器内另有隐藏 subagent API 的
证据。`InvokeSubagentHandler.Handle` 的直接调用还包括 FetchTieredModels 和
ResolveModelForTierFromConfig，说明选择子模型有自己的配置解析路径。本次 self
场景父子实际选同一模型，不能扩展成“所有子代理固定用同一模型”。

### fork 子代理

Fork=true 保留独立会话/轨迹，但子请求出现 `fork_source_cascade_id` 和
`fork_boundary_step_index=2`，历史为 user/model/model 三条，而普通 self 子请求
只有一条 user。该样本子请求 last_step_index=4，request_id 后缀为 1；不能假设
所有新子代理都从 last_step_index=0、后缀 0 开始。父代理收到完成消息后引用子轨迹
的 step 也不同。这些计数来自原版事件历史，不是仅按 Responses 消息数就能重建。

父代理 system text 为 10,105 字节，子代理为 10,856 字节，与此前提示词 inventory
一致。这是该 fixture 的实际长度，实际生产系统提示还受环境、配置和实验影响。

## 5. 第三方 harness 的明确边界

网关能接收显式 agp_session_id、agp_parent_cascade_id、agp_root_cascade_id 和
agp_subagent_type；每个子代理用独立 session。没有这些关系信息时，网关不能从
一段文字可靠推断调用方是否启动了子代理。

目前不会从第三方 transcript 伪造原版的 inbound_edges、fork_boundary、任务状态、
Swarmboard 或内部事件图，也不会把 Pi/OpenCode 的工具偷换成原版的工具。原版的
ProtoStoreSubagentHub、InvokeSubagentHandler、messages.Client.Send 等入口可供
编排实现参考；这次直接调用核验与 self/fork 运行没有遍历所有 manage/list/kill、
动态定义子代理、native swarm、浏览器子代理、工作目录继承和失败恢复分支。

选择使用第三方 agent 后，完整 harness 的运行差异是明确的架构边界。协议审计能
减少已观察到的字段和处理错误，不能证明真实 Google 服务端“无法区分”，也不能
证明采样输出、任务成功率、限额或服务端实验选择等同。
