# CLI 1.5.28：模型目录与控制面审计

本轮已把模型与控制面的确定差异落实为代码和 HTTP 回放测试。**可以证明的是固定原版二进制在指定目录和合成身份下构造的请求；不能据此声称生产服务端无法区分第三方 harness。** 原版证据不足、第三方 agent 不复现的功能和刻意保留的适配器扩展分别列在下文。

## 1. 基准和证据边界

| 对象 | 固定标识 |
|---|---|
| [官方 Linux x64 归档](https://github.com/google-antigravity/antigravity-cli/releases/download/1.5.28/agy_cli_linux_x64.tar.gz) | CLI 1.5.28 |
| 归档 SHA-256 | `b648a39bbab6d15c9b8516395cc59a14e39ae6c3ead23dc7f9d98cfe37371613` |
| ELF SHA-256 | `ac7c7ffdd49aad6a38cf7c71177782c29d2e8d6d7c7508951ba8674cca3dfb16` |
| 用户提供的 18 模型数组 SHA-256 | `7344026fdd278730b1f332841d1cbb9b6cbf20807be97ddf8a5420fa580eadcf` |
| 恢复的 schema | [178 文件 descriptor set](../internal/wire/schema/antigravity-1.5.28-descriptors.pb) |

动态实验运行未修改的原版 ELF，使用 user/network namespace 和 bubblewrap 隔离。网络只有 loopback，TLS 服务、OAuth 令牌、账号、项目和目录均为本地合成 fixture，没有生产 Google 请求。各模型先单独建立可见目录，防止原版相同 `displayName` 的模型相互覆盖；保留原始 ID、enum、限额、thinking 和 provider 等本次验证所需字段，移除完整 `modelExperiments`/提示词。人为注入的 sort/default 用来建立明确实验条件，不是账号真实可见目录。

用户上传的是模型条目数组，不是完整 `FetchAvailableModelsResponse`。它本身没有 `defaultAgentModelId`、`agentModelSorts` 等全局选择信息。因此既不能从这18条直接推断原版默认模型，也不能断言18条全部对该账号显示为 agent 模型。下面17个成功样本说明原版在把对应模型放入实验 agent 目录后确实发出了推理请求，不包括真实服务端授权、效果或所有实验提示词的复现。

## 2. 覆盖与修复表

| 范围 | 原版动态证据 | 原版静态证据 | 实现和回归 | 仍有的边界 |
|---|---|---|---|---|
| 18个模型条目 | 17个取得实际 inference；图像模型在 executor 初始化时拒绝 | `ModelDetailsToModelInfo @0xa18e740`；`ccpa.buildRequest @0xabb19a0` | HTTP目录→选择→Responses转换→序列化对照 | 图像初始化失败不算请求对齐通过 |
| Hydrogen标准四档、Tiered两档 | 7个 thinking 样本、26个选择样本 | `EffortsForBase`、`DefaultEffortForBase` | 100保留、整包枚举编码、拒绝跨档降级 | AICode与CCPA分开 |
| 通用 family | 合成family medium、`-effort`后缀xhigh；Flash兼容名 | `slugFor @0xc7bf520`；`parseModelSlug @0xc7bf5c0` | 去掉Hydrogen专用选择逻辑 | 同family同档多ID/同displayName碰撞不保证复现 |
| 平面原生目录模型 | Gemini 3 Flash六种显式effort全部拒绝 | gateway passthrough是另一分支 | 原生平面模型严格拒绝显式effort；配置只列实际档位 | custom/gateway标量控制是显式扩展 |
| 可选性、默认值 | disabled拒绝；未进sort拒绝；缺sort拒绝；缺default随首项变化 | `modelConfigFromData @0xc7ba3e0` | 根据sorts过滤、首sort首enabled条目恢复缺省default | 二级sort的原版错误回退未复制 |
| deprecated IDs | legacy alias被原版CLI拒绝 | descriptor保留deprecated映射 | 网关仍接受，明确记作兼容扩展 | 不能等同原版selector别名 |
| provider/enum/名称 | 18条为Google Gemini；历史不同provider字段样本 | `IsGeminiTarget @0xa18bb80`；`ModelDetailsToModelInfo` | 元数据和原生ID保持；原生使用标签保留 | BAIC/Vertex完整分支未实现 |
| toolResponseKey | 缺省/result/custom_result三组均为response.output | 存在getter不等于调用该字段 | 不据getter擅改CCPA回放键 | 其他formatter路线未据此证明 |
| cached/fresh项目与tier | cached首load含项目；fresh不含；catalog使用保存tier | `CLIAuthProvider.GetCAICProject @0xb39e1e0`；`GetEntitlement @0xb39f760` | provider实例快照；paid/current不得污染entitlement | 外部动态fetcher、region全部分支未覆盖 |
| token refresh | consumer和unified-consumer持久元数据清空，旧实例仍用快照 | 独立auth审计 | 导入来源和当前发现信息分开，重启不复活来源 | GCP端到端另见auth报告 |
| load确认分支 | fresh-free第二次含项目；cached-free无这次额外确认 | loadCodeAssist调用链 | 条件修正，保存项目优先于服务返回项目 | 不复制CLI UI重复刷新节拍 |
| onboarding | catalog之后执行；currentTier缺失触发；403和operation.error阻断；1秒轮询 | `OnboardUser @0xb413d60` | 默认free-tier，成功再load确认项目 | 任意长操作/地区/企业资格组合未全枚举 |

对应代码是 [client.go](../internal/wire/client.go)、[model_variants.go](../internal/wire/model_variants.go)。完整原版输入和输出在下列脱敏证据中：

- [18模型目录](../internal/wire/testdata/native-model-catalog-1.5.28.json)：18项元数据，17个实际请求，1个原版executor拒绝。
- [通用选择](../internal/wire/testdata/native-model-selector-1.5.28.json)：17个严格对照场景，其中8个发起推理、9个明确拒绝；另存deprecated alias扩展和二级sort差异。
- [控制面](../internal/wire/testdata/native-control-plane-1.5.28.json)：14个控制场景、实际控制响应、需复现的请求前缀及3组refresh观察。
- [工具响应键](../internal/wire/testdata/native-tool-response-key-1.5.28.json)：三组原版两轮工具交互，只保存键名等必要字段。
- [Hydrogen选择](../internal/wire/testdata/native-hydrogen-selection-1.5.28.json)：26个既有样本，补入原canned目录中的实际sorts，保留原观测结果与静态证据。

## 3. 用户18个模型的实际请求

下表的M数字是该目录条目的 `MODEL_PLACEHOLDER_M...` 缩写。`LOW/HIGH/MEDIUM` 是请求中的字符串枚举，`100` 是JSON数字。每一项都有单独、可选择的fixture目录；这不表示其原生产品角色都是聊天agent。

| 原生ID | 模型enum | 输入上限 | 输出上限 | 原版thinking请求 | 结果 |
|---|---|---:|---:|---|---|
| `gemini-2.5-flash` | `GEMINI_2_5_FLASH` | 1048576 | 65535 | `"LOW"` | 取得推理请求 |
| `gemini-2.5-flash-lite` | `GEMINI_2_5_FLASH_LITE` | 1048576 | 65535 | `"LOW"` | 取得推理请求 |
| `gemini-2.5-flash-thinking` | `GEMINI_2_5_FLASH_THINKING` | 1048576 | 65535 | `"LOW"` | 取得推理请求 |
| `gemini-3-flash` | `M18` | 1048576 | 65536 | `"HIGH"` | 取得推理请求 |
| `gemini-3.1-flash-image` | `M21` | 65536 | 65536 | 未发起推理 | 原版executor拒绝 |
| `gemini-3.1-flash-lite` | `M50` | 1048576 | 65535 | `"LOW"` | 取得推理请求 |
| `gemini-3.5-flash-lite` | `M198` | 1048576 | 65535 | `"LOW"` | 取得推理请求 |
| `gemini-3.8-flash-tiered` | `M322` | 1048576 | 65536 | `"HIGH"` | 取得推理请求 |
| `gemini-4-hydrogen-high` | `M525` | 1048576 | 262144 | `"HIGH"` | 取得推理请求 |
| `gemini-4-hydrogen-low` | `M527` | 1048576 | 262144 | `"LOW"` | 取得推理请求 |
| `gemini-4-hydrogen-medium` | `M526` | 1048576 | 262144 | `"MEDIUM"` | 取得推理请求 |
| `gemini-4-hydrogen-sonar` | `M578` | 1048576 | 65536 | `"LOW"` | 取得推理请求 |
| `gemini-4-hydrogen-tiered-high` | `M530` | 1048576 | 262144 | `"HIGH"` | 取得推理请求 |
| `gemini-4-hydrogen-tiered-xhigh` | `M531` | 1048576 | 262144 | `100` | 取得推理请求 |
| `gemini-4-hydrogen-xhigh` | `M528` | 1048576 | 262144 | `100` | 取得推理请求 |
| `gemini-nano-banana-3` | `M470` | 131072 | 65536 | includeThoughts=false；budget=0 | 取得推理请求 |
| `tab_flash_lite_preview` | `M19` | 16384 | 4096 | includeThoughts=false；budget=0 | 取得推理请求 |
| `tab_jump_flash_lite_preview` | `M28` | 16384 | 4096 | includeThoughts=false；budget=0 | 取得推理请求 |

`gemini-3.1-flash-image` 的原版错误是 planner 的 `MaxTokenLimit=25536` 不能超过 context window 65536 减输出上限65536。该实验没有推理请求，不能把它列为端到端成功。网关保留这些目录数值；把图像模型接入单独图像接口或调整第三方harness，不属于本次已证实的原版agent行为。

如果将18条直接作为静态数组导入，标准Hydrogen四条聚合为一个条目、Tiered两条聚合为一个条目，得到14个公开条目。这只是适配器静态聚合后的数量；在线可见数还要由实际sorts/disabled决定。表中tab模型是在实验中被放进agent sort后才通过原版选择，不据此把生产tab补全和聊天协议视为相同功能。

## 4. 目录选择规则

### 可见性和默认模型

在线目录先使用 `agentModelSorts[*].groups[*].modelIds` 建立可选集合，并排除 `disabled` 条目。仅存在于 `models` map中的Sonar在原版明确拒绝；整个sort字段缺省也被原版拒绝。显式 `Options.Models` 合并在过滤之后，`SkipDiscovery` 仍支持手工静态目录；这是保留的API扩展。

`defaultAgentModelId` 非空时按其身份处理。它为空时，从首个sort的第一个enabled目录条目恢复有效默认。在同一Hydrogen目录中把首项依次设为Low/XHigh，原版分别选Low/XHigh；首项disabled则跳过。一个非空但无效的default ID不是“缺字段”：本次实验走到family的Medium规则。

`DefaultEffortForBase @0xc7b8120` 表明：有效默认属于当前family时用该档；否则优先Medium，没有Medium就按 `none, low, medium, high, xhigh, max` 取第一个可用档。显式指定不存在的档位始终报错。静态数组没有全局元数据时，适配器保留High优先的确定性默认策略；报告不把它称为原版缺字段行为。

### 通用后缀、兼容名和严格effort

`parseModelSlug` 先移除可选尾部 `-effort`，再识别最后一段 `none/low/medium/high/xhigh/max`。`slugFor` 还先查询固定兼容表：

| 原生目录ID | 选择family | 选择effort |
|---|---|---|
| gemini-3.5-flash-extra-low | gemini-3.5-flash | low |
| gemini-3.5-flash-low | gemini-3.5-flash | medium |
| gemini-3-flash-agent | gemini-3.5-flash | high |
| gemini-3.1-pro-low | gemini-3.1-pro | low |
| gemini-pro-agent | gemini-3.1-pro | high |

该表来自 `backend.map.init.0 @0xc7b26e0`。Flash的medium选择及旧名字冲突均有动态验证。显式 `gemini-3.5-flash-low` 在CLI解释为规范的low选择，实际发送到 `gemini-3.5-flash-extra-low`；这个拼写不独占同名原生条目。网关按UserFacingSlug优先处理。

`SupportsThinking` 不等于支持显式effort。用户目录的Gemini 3 Flash正常不带effort时发送HIGH；加none/low/medium/high/xhigh/max任一项均在原版选择器拒绝。本项目对原生目录平面模型采用相同严格边界，只有没有原生目录来源或固定变体约束的手工custom/gateway模型保留标量控制扩展。

配置生成使用公共 `wire.SupportedThinkingEfforts(Model)`，不直接读取私有raw键，也不一律生成六档。聚合模型返回实际变体集合；已解析的固定变体只返回一档；平面模型返回nil。选择一个变体是选择整条目录记录，不能再用effort文本覆盖其level、budget、limits或supportsThinking。

### 明确的选择差异

- `deprecatedModelIds` 中的legacy别名在本次原版CLI拒绝；本项目保留该映射作为兼容扩展。
- 原版把仅在第二个sort出现的Sonar识别成功，但实际请求发到了默认Flash。本次没有完整恢复这条回退的原因；网关保留明确原生目标，不复制该错误路由。fixture保存在 `extensions_and_known_differences`，没有计入严格选择通过数。
- 相同 `displayName`、或多个ID解析成同一family/effort的目录可能存在原版选择歧义。本次基线隔离这些条件；不宣称网关与CLI所有模糊匹配行为一致。

## 5. 控制面请求、来源和资格检查

### 来源不可混用

原生token的 `project_id` 同时提供最初的body项目和quota项目来源。导入时，适配器的 `Identity.QuotaProject` 专门记录这个原始来源，`EntitlementUserTier` 记录导入的 `user_tier`；它们与后来发现的 `Identity.ProjectID/UserTier` 分开。`NewClient` 对项目、entitlement tier和region取实例快照。

显式 `Options.QuotaProject` 仅覆盖请求头，不能反向写入首次loadCodeAssist的body项目。`paidTier/currentTier` 是账号发现结果，不得变成catalog的entitlement来源。consumer刷新会清空存储中的原生来源字段；已创建实例仍沿用其快照，新实例则不能复活这些字段。实际fresh CLI运行后，token文件仍没有新发现的project_id/user_tier，这也是适配器不能把持久化发现结果当导入来源的原因。

| 输入情况 | 首loadCodeAssist body | fetchAvailableModels body |
|---|---|---|
| fresh，无导入项目/tier | `metadata.ideType=ANTIGRAVITY` | 有发现项目时只含project；没有项目则可为`{}` |
| cached project + user_tier | metadata + 保存project | 保存project + `entitlement.userTier` |
| cached，load返回另一个project | 仍发送保存project | 仍使用保存project |
| consumer刷新清空磁盘来源，旧实例继续 | 仍用旧实例保存project | 仍用旧实例tier；不使用paidTier代替 |
| 上次只持久化了发现项目，重建实例 | 仍视作fresh来源 | 使用新的发现结果，不补旧quota/entitlement |

fresh的load响应给出项目但没有paidTier对象时，原版会增加一次带该项目的确认load；已有provider项目时不做这次额外确认。`projectValidationError` 的出现本身不构成CLI在本路径上的前置403；本次原版在含该字段的合成响应后仍完成资格检查并发起推理。本项目移除额外的提前拒绝，但保留HTTP授权错误、license和onboarding失败这些已证实的gate。

`BAICODE_USER_TIER`/显式provider override优先于保存tier的来源链有静态证据；location仍取独立provider region，不由项目猜测。地区、企业动态fetcher以及所有环境override组合没有本轮完整动态矩阵，不能声称已穷尽。

### onboarding顺序与失败语义

```mermaid
flowchart TD
  L["初始 loadCodeAssist"] --> M["fetchAvailableModels"]
  M --> C{"currentTier 存在"}
  C -- "是" --> I["推理"]
  C -- "否" --> V["复查账号资格"]
  V --> O["onboardUser / 轮询操作"]
  O -- "成功" --> R["重新 loadCodeAssist"]
  O -- "失败" --> F["返回错误"]
  R --> I
```

已验证的触发条件是 `currentTier` 对象缺失；只有project为空而currentTier存在，包括空对象`{}`，不会自动注册。默认注册请求为 `tierId=free-tier` 与ANTIGRAVITY metadata，不根据fixture的allowedTiers默认项改成standard-tier，也不把当前项目自动附到onboard body。显式 `onboard_tier` 是保留的配置扩展。

`done=false` 时原版约一秒后GET `/v1internal/operations/<name>`。`done.error(code=7)` 和HTTP403两类原版都exit1、零推理请求；网关继续阻断这些情况。成功则再load账号：有一次实验让operation返回项目A、随后load返回项目B，原版实际推理使用B。不能把operation.response.project直接当推理项目，也不能把B升级为原生token来源。若后续load仍无项目，原版推理省略项目字段。

网关同步执行必要的目录、资格、操作轮询和成功后的reload；原版UI还会额外重复load账号，本项目不复制其后台刷新次数和时序。脱敏fixture同时保存全部观察和测试所断言的必要前缀，避免把部分前缀说成完整网络轨迹一致。

AICode路径的已验证资格入口是GET `v1alpha:fetchLicenses`，其相应捕获没有CCPA loadCodeAssist；模型目录仍经CCPA fetchAvailableModels获得。AICode XHigh请求中level/budget缺省，不能照搬CCPA的数字100。详见 [Thinking兼容性](THINKING_COMPATIBILITY.md) 与 [认证/传输审计](AUDIT_AUTH_TRANSPORT.md)。

## 6. ModelDetails的48字段审计

Schema存在、raw保留和实际执行效果是三个不同层次。本项目保存识别出的目录raw字段，但不会因此宣称第三方agent已执行原版的全部提示词、tokenizer或工具格式策略。恢复的ModelDetails没有`chatModelName`/`modelName`字段：本路径的原生chat model name来自目录key；自定义raw中这些字段属于适配器覆盖扩展。

| 字段 | 本轮证据与处理 | 未覆盖/限制 |
|---|---|---|
| `displayName` | 用于名称展示；原生ID和规范selector另外保存 | 原版重复displayName消歧未完整复现 |
| `supportsImages` | raw保留；客户端配置按明确能力生成，不用模型名猜测 | 本轮未逐种媒体做原版端到端实验 |
| `supportsThinking` | 直接影响generationConfig；目录100不归一；固定变体不重写 | 未遍历所有level/budget组合和全部模型 |
| `thinkingBudget` | 直接影响generationConfig；目录100不归一；固定变体不重写 | 未遍历所有level/budget组合和全部模型 |
| `minThinkingBudget` | 直接影响generationConfig；目录100不归一；固定变体不重写 | 未遍历所有level/budget组合和全部模型 |
| `recommended` | raw保留，展示/额度元数据 | 不复制原版UI排序权重、提示文本或额度界面 |
| `maxTokens` | 18条限额保持；17次请求核对输出上限；图像窗口冲突被原版拒绝 | 不同harness的上下文压缩不是字段映射 |
| `maxOutputTokens` | 18条限额保持；17次请求核对输出上限；图像窗口冲突被原版拒绝 | 不同harness的上下文压缩不是字段映射 |
| `tokenizerType` | raw保留，schema确认 | 累计上下文与token计数算法不由目录字段完成 |
| `quotaInfo` | raw保留，展示/额度元数据 | 不复制原版UI排序权重、提示文本或额度界面 |
| `betaWarningMessage` | raw保留，展示/额度元数据 | 不复制原版UI排序权重、提示文本或额度界面 |
| `beta` | raw保留，展示/额度元数据 | 不复制原版UI排序权重、提示文本或额度界面 |
| `disabled` | 在线可选集合过滤；原版显式选择拒绝的动态证据 | 公开UI文案不要求逐字复刻 |
| `description` | raw保留，展示/额度元数据 | 不复制原版UI排序权重、提示文本或额度界面 |
| `model` | 18条enum保持，进入model_enum标签；descriptor解码 | 用户样本只覆盖这18个enum |
| `apiProvider` | 进入原生target判断和使用标签；历史provider请求回归保留 | BAIC/Vertex等完整后端不因此已实现 |
| `modelProvider` | 进入原生target判断和使用标签；历史provider请求回归保留 | BAIC/Vertex等完整后端不因此已实现 |
| `supportsCumulativeContext` | raw保留，schema确认 | 累计上下文与token计数算法不由目录字段完成 |
| `tabJumpPrintLineRange` | raw保留，属于工具/提示词/输出格式策略 | 不宣称OpenCode/Pi已执行这些原生策略 |
| `supportsEstimateTokenCounter` | raw保留，schema确认 | 累计上下文与token计数算法不由目录字段完成 |
| `isInternal` | raw保留，schema确认；不自行改变认证路线 | 企业/Vertex/Beyond/override路线未端到端验证 |
| `addCursorToFindReplaceTarget` | raw保留，属于工具/提示词/输出格式策略 | 不宣称OpenCode/Pi已执行这些原生策略 |
| `promptTemplaterType` | raw保留，schema确认；工具键另有动态核对 | 全部templater/formatter执行路径未复现 |
| `toolFormatterType` | raw保留，schema确认；工具键另有动态核对 | 全部templater/formatter执行路径未复现 |
| `supportsRawThinking` | raw保留；签名和思维回放在独立推理审计检查 | 不等于所有模型和思维模式均已覆盖 |
| `supportsVideo` | raw保留；客户端配置按明确能力生成，不用模型名猜测 | 本轮未逐种媒体做原版端到端实验 |
| `supportsPdf` | raw保留；客户端配置按明确能力生成，不用模型名猜测 | 本轮未逐种媒体做原版端到端实验 |
| `requiresLeadInGeneration` | raw保留，属于工具/提示词/输出格式策略 | 不宣称OpenCode/Pi已执行这些原生策略 |
| `tagTitle` | raw保留，展示/额度元数据 | 不复制原版UI排序权重、提示文本或额度界面 |
| `tagDescription` | raw保留，展示/额度元数据 | 不复制原版UI排序权重、提示文本或额度界面 |
| `requiresNoXmlToolExamples` | raw保留，属于工具/提示词/输出格式策略 | 不宣称OpenCode/Pi已执行这些原生策略 |
| `supportedMimeTypes` | raw保留；客户端配置按明确能力生成，不用模型名猜测 | 本轮未逐种媒体做原版端到端实验 |
| `requiresImageOutputOutsideFunctionResponses` | raw保留，属于工具/提示词/输出格式策略 | 不宣称OpenCode/Pi已执行这些原生策略 |
| `preview` | raw保留，展示/额度元数据 | 不复制原版UI排序权重、提示文本或额度界面 |
| `thinkingLevel` | 直接影响generationConfig；目录100不归一；固定变体不重写 | 未遍历所有level/budget组合和全部模型 |
| `toolResponseKey` | 缺省/result/custom_result三组CCPA回放均为output | getter存在不能推断其他formatter路径 |
| `modelExperiments` | 保留模型元数据供明确prompt模式读取；本审计不发布全文 | 完整实验执行顺序、prompt选择和harness行为未复现 |
| `supportsThoughtCirculation` | raw保留；签名和思维回放在独立推理审计检查 | 不等于所有模型和思维模式均已覆盖 |
| `vertexModelId` | raw保留，schema确认；不自行改变认证路线 | 企业/Vertex/Beyond/override路线未端到端验证 |
| `supportsDeferredToolLoading` | raw保留，schema确认 | 未复现原版工具延迟加载/中途developer策略 |
| `modelUrl` | raw保留，schema确认；不自行改变认证路线 | 企业/Vertex/Beyond/override路线未端到端验证 |
| `supportsAdaptiveThinking` | raw保留；签名和思维回放在独立推理审计检查 | 不等于所有模型和思维模式均已覆盖 |
| `ignoreExperimentNames` | raw保留，schema确认 | 未证明第三方harness执行原版实验过滤/加载 |
| `beyondModelInfo` | raw保留，schema确认；不自行改变认证路线 | 企业/Vertex/Beyond/override路线未端到端验证 |
| `supportsModelInfoOverride` | raw保留，schema确认；不自行改变认证路线 | 企业/Vertex/Beyond/override路线未端到端验证 |
| `modelExperimentIds` | raw保留，schema确认 | 未证明第三方harness执行原版实验过滤/加载 |
| `iconDetails` | raw保留，展示/额度元数据 | 不复制原版UI排序权重、提示文本或额度界面 |
| `supportsMidConversationDeveloperInstructions` | raw保留，schema确认 | 未复现原版工具延迟加载/中途developer策略 |

`FetchAvailableModelsResponse`的全局字段也区分处理：

| 字段 | 当前处理与边界 |
|---|---|
| models | 解析原生metadata；map存在不代表agent可选 |
| defaultAgentModelId | 真实default优先，缺省按首sort恢复 |
| agentModelSorts | 建立可选集合与缺省default；二级sort原版回退单列差异 |
| deprecatedModelIds | 映射为隐藏API别名，明确扩展 |
| commandModelIds/tabModelIds/imageGenerationModelIds | 属于其他原生产品角色，不自动当agent模型 |
| mqueryModelIds/webSearchModelIds/commitMessageModelIds/audioTranscriptionModelIds | 没有据此实现对应专用agent功能 |
| battleModeModelSorts/tieredModelIds | 保留schema；不把它们当作可绕过agent sorts的权限来源 |
| groupedModels | schema包含displayName、supportedThinkingLevels、defaultThinkingSuffix；未据此取代已验证的CLI slug规则 |
| experimentIds/sharedModelExperiments | 未复现全套原生实验加载机制，不复制完整提示词 |

## 7. 回归、边界与后续工作

新测试使用实际原版canned输入及观察到的控制响应：

- `TestSuppliedModelCatalogAgainstOriginalCLI`：18条元数据，明确计数17次实际推理和1次原版executor拒绝。
- `TestGeneralModelSelectorAgainstOriginalCLI`：17个通用/平面/可见性/默认选择场景。
- `TestControlPlaneAgainstOriginalCLI`：14个控制面前缀，含onboard失败阻断、operation轮询和成功后的reload。
- `TestImportedControlContextSurvivesRefreshOnlyInExistingInstance`：导入来源在旧实例保留，持久状态被刷新清空后新实例不复活；quota header override不影响body来源。
- 既有26个Hydrogen选择样本、7个thinking样本、原生provider/usage标签等继续回归。旧`native-model-policy.json`只保存字段和请求，没有历史全局sort输入，因此现在明确作为静态字段/序列化回归，不再冒称完整在线目录选择验证。

最终验证命令为 `go test ./internal/wire -count=1`，覆盖本轮新增和已有wire测试。完整仓库、认证、Responses/harness及构建结果见 [总审计](AUDIT_1.5.28.md)。

没有被以上证据消除的差异包括：全部ModelDetails行为性开关、所有动态实验和强制提示词、原版UI节拍、原版harness的调度与上下文压缩、二级sort/歧义匹配、所有媒体专用入口、BAIC/Vertex/GCP端到端、生产账户授权/配额/区域、生产服务对100或签名的解释。它们都不能用“字段已经存在”或“fixture请求成功”替代验证。

OAuth/token和HTTP/TLS头部详见 [认证与传输](AUDIT_AUTH_TRANSPORT.md)；流式响应、思维签名、continuation详见 [推理协议](AUDIT_INFERENCE_WIRE.md)；第三方harness提示词、工具转换和subagent边界详见 [Responses/harness](AUDIT_RESPONSES_HARNESS.md)。本页的结论是具体且可复查的模型/控制面兼容范围，不能外推为第三方agent与官方CLI的整体行为完全相同。
