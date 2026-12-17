# Thinking 参数与原版兼容性

当前协议基线为 **Antigravity CLI 1.5.32**。1.5.32 的升级范围见 [本轮核验](AUDIT_1.5.32.md)。本页保留 1.5.28 的序列化实测，新增的模型族默认选择以以下 1.5.31 结果为准。Hydrogen 模型目录中的 `thinkingLevel: 100` 在原版 CCPA 请求里仍是数字 `100`，不能改写成 `7`。本页的 Sub2API 对照也属于所列固定提交的历史分析。

## 1.5.31：服务端模型族默认等级

在线目录现在优先读取 `groupedModels[family].defaultThinkingSuffix`。后缀按原版
去除首尾空白并转为小写，且必须指向当前可选、未禁用的档位；否则继续采用同族
全局默认，再选择 medium 或原版顺序中的首个可用项。显式 `reasoning.effort`
和显式变体 ID 保留优先级与冲突检查，静态自定义目录的已有规则不变。

未修改的 1.5.31 CLI 在仅回环网络的合成服务上验证了跨族默认 XHigh/Low、
同族全局默认被模型族默认覆盖、缺失/无效/禁用默认、缺少 Medium 时的首项回退，
以及显式 effort/变体优先级。输入目录、输出选择和源捕获 hash 见
[1.5.31 默认值证据](../internal/wire/testdata/native-family-defaults-1.5.31.json)。
这个字段在旧 descriptor 中已经存在，变化在于客户端现在采用它；不能只升级 schema
或 UA 而保留跨族一律 medium 的旧行为。

## 1. 公共 effort、目录参数与请求字段

三个阶段各有用途：

1. **客户端选择**：OpenCode/Pi 使用公共模型 ID 和 `reasoning.effort` 表达期望档位。
2. **目录选择**：网关从当前账号实际可用的目录条目中选择原生模型 ID，连同其模型枚举、thinking 参数、输入输出限制一起使用。
3. **协议序列化**：CCPA 或 AICode 按原版对应路径编码，不能直接把公共 effort 标签当作两个协议通用的枚举值。

例如，公共请求 `gemini-4-hydrogen` + `xhigh` 选择目录中的 `gemini-4-hydrogen-xhigh`，使用该条目的模型枚举和 `thinkingLevel: 100`。选中变体后，通用 OpenAI effort 转换不得把目录值重新编号。模型 ID 和枚举来自目录，下面的 `M525` 等数值是本次固定样本的观测值，不是所有账号的永久路由表。

原生目录模型默认采用严格选择规则：已聚合 family 仅接受目录中实际存在的档位，固定变体仅接受自身档位；原生目录里的平面模型没有可选 family 时，不接受显式 `reasoning.effort`。这不是由 `supportsThinking` 单独决定的。例如用户提供的 `gemini-3-flash` 支持 thinking，但原版 CLI 对 `none/low/medium/high/xhigh/max` 六种显式 effort 全部拒绝；省略 effort 则按目录的 `thinkingLevel: 3` 生成 HIGH 请求。

只有明确配置的 custom/gateway 模型、且没有原生目录来源或固定变体约束时，才保留 `minimal/low/medium/high/extra_high/max/xhigh` 等标量控制，包括 `xhigh → 7` 的适配器扩展。这个扩展不能用于证明原版目录模型的档位。已选中变体的 thinking 能力、level 和 budget 始终来自目录。实现分别见 [模型变体解析](../internal/wire/model_variants.go)、[Responses 转换](../internal/responses/convert.go) 和 [原生请求编码](../internal/wire/build.go)。

聚合已经推广为原版通用规则，而非 Hydrogen 专用逻辑：`parseModelSlug` 识别 `none/low/medium/high/xhigh/max` 后缀，并支持末尾 `-effort`；`slugFor` 还包含五项兼容名映射。例如原生 `gemini-3.5-flash-low` 属于 `gemini-3.5-flash` 的 medium 选择项，而低档的原生 ID 是 `gemini-3.5-flash-extra-low`。canonical selector spelling 优先于发生冲突的旧 ID，因此明确请求 `gemini-3.5-flash-low` 在原版选择低档，并发送到 `-extra-low`。完整输入和结果见 [通用选择 golden](../internal/wire/testdata/native-model-selector-1.5.28.json)。`SupportedThinkingEfforts` 是生成客户端配置的公共接口，返回实际可选档位；nil 表示没有建立可调整 effort 的原版依据。

Hydrogen 聚合模型严格按实际目录选择档位；Tiered 目录样本只有 High/XHigh。显式请求不存在的档位会返回400，不静默退回其他档位。`none/minimal/max/extra_high/auto` 等四档以外的值也返回400，不作为 Hydrogen 档位的别名。

**省略 effort 的默认选择与显式缺档是两件事。** 在同一标准四档目录中，仅将 `defaultAgentModelId` 从 High 改为 Low 或 XHigh，原版的裸 Hydrogen 请求会相应选择 Low 或 XHigh；默认改成独立的 Sonar 时，三次运行都选择 Medium。

二进制静态分析进一步恢复了 `DefaultEffortForBase`（地址 `0xc7b8120`）：默认模型属于请求的模型族时使用该默认档；否则优先 Medium，没有 Medium 则取该族支持档位中的第一项。`EffortsForBase`（`0xc7b6c20`）使用全局顺序 `none, low, medium, high, xhigh, max`；对本次 Hydrogen 四档，后一种情形等价于依次尝试 `medium, low, high, xhigh`。地址、顺序和适用范围保存在选择 golden 的 `static_evidence` 中。

**缺少 defaultAgentModelId 时，先看实际目录顺序。** 扩展实验保持同一标准四档目录，分别把 Low、XHigh 放在首个 `agentModelSorts` 的首位，原版裸 Hydrogen 分别选中 Low、XHigh；首项 disabled 时会跳到下一个可用项。此前两次缺默认字段选 High，是因为当时 High 排在首位。在线发现现在先从第一个 sort 的首个 enabled 模型恢复默认，再执行族内选择，不能硬编码“无默认一律 High”。显式给出一个不在目录中的 default ID 与省略字段也不同：本次无效默认样本走族内 Medium 规则。

`SkipDiscovery` 或手工静态模型数组没有原版全局 sort/default 元数据，仍保留先 High、再 Medium、再按原版档位顺序的明确适配器默认策略。它不被描述为原版的缺默认目录行为。需要固定档位时，应显式设置 `reasoning.effort`。在线模型是否可选还受 `agentModelSorts` 和 `disabled` 约束；只有出现在 `models` map 中，并不足以成为原版 CLI 可用的 agent 模型。

原版选择器的实测结果另见 [native-hydrogen-selection-1.5.28.json](../internal/wire/testdata/native-hydrogen-selection-1.5.28.json)：

| 选择条件 | 原版结果 |
|---|---|
| 裸 Hydrogen，无 effort；目录默认分别为 high/low/xhigh | 分别选择 high/low/xhigh，跟随目录默认 |
| 裸 Hydrogen，无 effort；目录默认是独立 Sonar | 三次均选择 medium |
| 裸 Hydrogen，无 effort；目录缺省默认字段，排序首项分别为 high/low/xhigh | 分别选 high/low/xhigh；disabled 首项跳过 |
| 裸 Hydrogen + low / xhigh | 分别选中 M527 / M528；后者的原版 CCPA 请求序列化为100 |
| 明确 `-low` + low、明确 `-xhigh` + xhigh | 保留对应变体并发起推理 |
| 裸 Hydrogen + none / max | 目录没有该档，拒绝；列出的可用档为 low/medium/high/xhigh |
| minimal / extra_high / auto | CLI effort 参数不合法，拒绝 |
| 明确 `-high` + low / xhigh / none / max | 模型与 effort 冲突，拒绝 |
| Tiered + low / medium | 目录只有 high/xhigh，拒绝 |
| 标准目录仅保留 low/high，再请求 medium / xhigh | 缺少目标档，拒绝；没有降档 |

这些是 Hydrogen 的实测选择规则，不推广为所有模型统一的 effort 策略。被拒绝的样本没有发起推理请求。

## 2. 原版 CCPA：六个目录变体的捕获结果

以下结果均来自未修改的原版可执行文件，目标路径为 `/v1internal:streamGenerateContent?alt=sse`。每例都包含 `includeThoughts: true`、`maxOutputTokens: 262144`，不包含 `thinkingBudget`。JSON 字符串与数字在表中严格区分。

| 原生模型 ID | 目录模型枚举 | 目录 thinkingLevel | CCPA thinkingLevel | 工具参数 Schema 的 OBJECT 类型 |
|---|---|---:|---|---|
| `gemini-4-hydrogen-low` | `MODEL_PLACEHOLDER_M527` | 1 | `"LOW"` | `"OBJECT"` |
| `gemini-4-hydrogen-medium` | `MODEL_PLACEHOLDER_M526` | 2 | `"MEDIUM"` | `"OBJECT"` |
| `gemini-4-hydrogen-high` | `MODEL_PLACEHOLDER_M525` | 3 | `"HIGH"` | `"OBJECT"` |
| `gemini-4-hydrogen-xhigh` | `MODEL_PLACEHOLDER_M528` | 100 | `100` | `6` |
| `gemini-4-hydrogen-tiered-high` | `MODEL_PLACEHOLDER_M530` | 3 | `"HIGH"` | `"OBJECT"` |
| `gemini-4-hydrogen-tiered-xhigh` | `MODEL_PLACEHOLDER_M531` | 100 | `100` | `6` |

对应脱敏证据为 [native-hydrogen-thinking-1.5.28.json](../internal/wire/testdata/native-hydrogen-thinking-1.5.28.json)。其中保存输入目录的必要字段、输出参数、源 trace 哈希和退出码。

这里有两个容易遗漏的特征：

- **模型名已有 `-low/-high/-xhigh` 后缀，原版仍然发送 thinkingLevel。** 不能仅凭后缀删除该字段。
- **XHigh 切换的是 CCPA 请求的枚举编码方式。** 样本中的工具 Schema `type` 同时从字符串 `"OBJECT"` 变成数字 `6`。只修正 thinkingLevel，而继续用普通字符串枚举编码其他字段，仍然与原版不同。

因此，本次修复保留目录中的 `100`，并沿用原生 CCPA 的数字枚举序列化分支。`100 → 7` 没有原版依据，已移除。

## 3. AICode：同一目录值走不同转换

同一个 Hydrogen XHigh 目录条目经原版 AICode 路径 `/v1alpha:streamGenerateContent?alt=sse` 后，捕获到：

```json
{
  "maxOutputTokens": 262144,
  "responseMimeType": "",
  "thinkingConfig": {
    "includeThoughts": true
  }
}
```

这里 **thinkingLevel 和 thinkingBudget 均缺省**；工具 Schema 类型保持字符串 `"OBJECT"`，模型枚举标签仍为 `MODEL_PLACEHOLDER_M528`。请求没有 CCPA 的外层 `model` 字段。证据在同一 golden 的 `aicode-hydrogen-xhigh` 条目。

这说明 AICode 的转换不能套用 CCPA 的数值100，也不能补一个推测的7。该样本证明了原版客户端如何构造请求；它不能证明 Google 服务端如何解释这份请求或实际执行哪一档推理。AICode 的其余结构参见 [协议说明](PROTOCOL.md#aicode-推理)。

## 4. Sub2API 的真实行为与适用范围

审计固定到 Sub2API commit [`b87e267281b2be14ae63535719a7eae2e24a28b1`](https://github.com/Wei-Shaw/sub2api/commit/b87e267281b2be14ae63535719a7eae2e24a28b1)。不能把该项目三个入口视为同一套 thinking 转换。

| 入口 | 档位/模型选择 | 最终 thinking 参数 |
|---|---|---|
| Responses / Chat Completions | 先转 Anthropic 中间体，再按 effort/budget 查账号模型映射 | 已有档位后缀的最终 Gemini 模型不再添加 level/budget；裸 Gemini 3+ 写字符串 level，2.5 写预算；流式时通常独立添加 includeThoughts |
| 原生 Gemini | 读取请求 thinkingConfig 来选择模型映射 | 原 generationConfig 保留，不调用前一行的字段生成函数 |
| Anthropic Messages | 按 thinking.type/budget 选择模型，走旧转换器 | Carbon 有专门的 level 分支；其他 enabled/adaptive 模型仍可写预算和 includeThoughts |

源码依据：

- [Responses 调用链](https://github.com/Wei-Shaw/sub2api/blob/b87e267281b2be14ae63535719a7eae2e24a28b1/backend/internal/service/antigravity_gateway_compat.go#L259-L342) 与 [最终 thinkingConfig 生成](https://github.com/Wei-Shaw/sub2api/blob/b87e267281b2be14ae63535719a7eae2e24a28b1/backend/internal/service/gemini_compat_thinking.go#L184-L208)。已有 [HTTP stub 测试](https://github.com/Wei-Shaw/sub2api/blob/b87e267281b2be14ae63535719a7eae2e24a28b1/backend/internal/service/antigravity_gateway_compat_test.go#L1388-L1453) 明确断言 tier 后缀模型不带 level/budget。
- [原生 Gemini 入口](https://github.com/Wei-Shaw/sub2api/blob/b87e267281b2be14ae63535719a7eae2e24a28b1/backend/internal/service/antigravity_gateway_gemini.go#L89-L163) 与 [模型变体解析器](https://github.com/Wei-Shaw/sub2api/blob/b87e267281b2be14ae63535719a7eae2e24a28b1/backend/internal/service/antigravity_gemini_thinking_variant.go#L31-L184)。原生入口的数值 level100 会让其字符串 routing probe 解析失败并默认按 High 路由，原请求中的100则仍保留；不存在转为7的分支。
- [Messages 入口](https://github.com/Wei-Shaw/sub2api/blob/b87e267281b2be14ae63535719a7eae2e24a28b1/backend/internal/service/antigravity_gateway_claude.go#L42-L99) 与 [Carbon/预算转换](https://github.com/Wei-Shaw/sub2api/blob/b87e267281b2be14ae63535719a7eae2e24a28b1/backend/internal/pkg/antigravity/request_transformer.go#L775-L867)。

尤其需要区分 **xhigh 标签被接受**和**XHigh 实际被选中**。Sub2API 的 Responses 转换先做 [xhigh → max](https://github.com/Wei-Shaw/sub2api/blob/b87e267281b2be14ae63535719a7eae2e24a28b1/backend/internal/pkg/apicompat/responses_to_anthropic_request.go#L190-L201)，随后把 [high/xhigh/max 统一为 high](https://github.com/Wei-Shaw/sub2api/blob/b87e267281b2be14ae63535719a7eae2e24a28b1/backend/internal/service/gemini_compat_thinking.go#L84-L107)。在没有不同目标的显式别名且变体齐全时，裸 Hydrogen + xhigh 因此会选择 `-high`，不是 `-xhigh`。明确指定已映射的 `-xhigh` ID 则可保留该 ID，但仍省略 level/budget。

Sub2API 的 [目录 ModelInfo](https://github.com/Wei-Shaw/sub2api/blob/b87e267281b2be14ae63535719a7eae2e24a28b1/backend/internal/pkg/antigravity/client.go#L655-L666) 没有 ThinkingLevel 字段。因此它并未提供“目录100应当转为7”的证据；其通用兼容策略也不能替代上面的原版捕获结果。

## 5. 聚合模型与多轮签名回放

使用聚合 ID 请求时，响应中的 `model` 保持 `gemini-4-hydrogen` 或 `gemini-4-hydrogen-tiered`，使客户端无需因每个 effort 创建独立模型配置。原始变体 ID 及其 deprecated alias 仍作为隐藏别名接受，不在公共列表重复展示；Hydrogen 变体固定选择对应档位，与显式 effort 冲突时返回400。需要区分：deprecatedModelIds 别名是本项目兼容扩展，原版 CLI 在本次 legacy alias 实验中明确拒绝。发生静态兼容名冲突时，按原版 UserFacingSlug 优先规则处理，不能保证每一个旧 ID 的字面拼写都独占原生条目。

内部保存记录及加密 reasoning capsule 使用实际选中的原生变体 ID 作为签名身份，而不是公共聚合 ID 或客户端别名。

同一变体下，`previous_response_id` 和完整历史中的 encrypted_content 均可按原有协议继续回放。若 effort 改变导致实际变体改变，需要新上下文；网关不会把旧变体的签名历史无验证地复用到新变体。是否可跨档复用 Google 的签名，尚无本次实验的服务端证据。这里约束的是实际选中的变体，而不是仅比较客户端 effort 文本。

## 6. 原版证据、方法与边界

| 证据 | 固定标识 |
|---|---|
| [原版 Linux x64 发行包](https://github.com/google-antigravity/antigravity-cli/releases/download/1.5.28/agy_cli_linux_x64.tar.gz) | 版本 `1.5.28` |
| 发行包 SHA-256 | `b648a39bbab6d15c9b8516395cc59a14e39ae6c3ead23dc7f9d98cfe37371613` |
| 原版可执行文件 SHA-256 | `ac7c7ffdd49aad6a38cf7c71177782c29d2e8d6d7c7508951ba8674cca3dfb16` |
| [完整 descriptor set](https://github.com/killerprojecte/antigravity-protocol/blob/614cac3ef4c03ca70674723c6ec08956688b8e3e/internal/wire/schema/antigravity-1.5.28-descriptors.pb) SHA-256 | `f8c8b2964c92558da18fe595005c0fa2ddc7de8cda23cf28a75b65e8612e6d67` |
| descriptor Git blob | `3acae5feefa68b3d30826285e266f84e235fbc0a` |

捕获运行未修改的原版可执行文件，使用 Linux user/network namespace 和 bubblewrap 隔离文件系统，网络仅允许本地 loopback。TLS fixture 提供合成 OAuth token、许可证及模型目录；目录仅复制用户提供的 models.json 中本实验所需的模型元数据，不包含实验提示词或真实凭据。标准版和 Tiered 目录分开注入，避免相同 displayName 导致选择歧义。捕获设施见 [固定版本脚本](https://github.com/killerprojecte/antigravity-protocol/blob/614cac3ef4c03ca70674723c6ec08956688b8e3e/scripts/parity/capture.py)。

最初的 Hydrogen 证据包含六个 CCPA 变体、一个 AICode XHigh 对照，以及独立记录的 **26个确定选择样本：13个发起推理，13个明确拒绝**。扩展审计又逐项检查用户提供的18个模型目录、通用 family/平面模型/可见性规则和控制面；完整清单与未决项见 [模型与控制面审计](AUDIT_MODELS_CONTROL.md)。另有两次初始进程未发起推理且没有给出明确错误，已单列为不确定结果，不计为通过；对应选择随后重跑并取得实际请求。golden 只发布必要字段、选择错误、静态分析摘要及 trace 哈希。它证明 **该原版客户端在给定目录与请求条件下发出了什么**，未接触 Google 生产服务，未验证账户权限、真实四档推理效果或服务端是否接受某项兼容扩展。字段一致也不等于整个第三方 agent 的行为与原版无法区分。
