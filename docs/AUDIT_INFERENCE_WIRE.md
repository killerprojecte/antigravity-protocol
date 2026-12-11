# Antigravity CLI 1.5.28 推理 wire 重新审计

本轮直接运行原版 Linux x64 二进制，对 CCPA 与 AICode 的请求、SSE、续接、usage 和工具回放做隔离验证，并据此修复网关。结论限定于 **1.5.28 的已覆盖分支**。该项目仍是协议网关：OpenCode、pi 等外部 harness 负责执行工具、规划、子代理调度、上下文压缩和整轮任务重试。

## 1. 证据与覆盖边界

| 项目 | 固定证据 |
| --- | --- |
| 原版发行包 | [agy_cli_linux_x64.tar.gz，1.5.28](https://github.com/google-antigravity/antigravity-cli/releases/download/1.5.28/agy_cli_linux_x64.tar.gz) |
| tar.gz SHA-256 | `b648a39bbab6d15c9b8516395cc59a14e39ae6c3ead23dc7f9d98cfe37371613` |
| 可执行文件 SHA-256 | `ac7c7ffdd49aad6a38cf7c71177782c29d2e8d6d7c7508951ba8674cca3dfb16` |
| 原版 protobuf descriptor 闭包 | [schema/antigravity-1.5.28-descriptors.pb](../internal/wire/schema/antigravity-1.5.28-descriptors.pb)；构建方式见 [schema/README.md](../internal/wire/schema/README.md) |
| 本轮动态观测 | [native-inference-wire-1.5.28.json](../internal/wire/testdata/native-inference-wire-1.5.28.json) |
| 回归 | [inference_audit_test.go](../internal/wire/inference_audit_test.go) |
| thinking 目录与选择 | [THINKING_COMPATIBILITY.md](THINKING_COMPATIBILITY.md) 及其中两份独立原版 golden |

本轮 golden 包含 **91 个发生了推理请求的场景**：89 个进程正常结束或明确报错，2 个保留了超时前的观测。另外一个原版进程没有发起推理，单列于 `inconclusive_cases`，不拿它推导协议行为。超时场景也没有被记作最终成功。

测试环境以 `unshare --user --map-root-user --net` 建立仅含 `lo`、没有外部路由的网络 namespace；服务域名只映射至本地 TLS fixture，客户端文件系统通过 bubblewrap 隔离，凭据均为合成值。脚本会拒绝在不满足网络隔离条件时运行。**这些结果没有验证 Google 生产服务的接纳、账号权限、配额或模型质量。**

golden 仅保留合成服务端响应、合成目录字段、计数、状态、续接 token 和合成工具回放。完整原版系统提示词、用户实验 prompt、OAuth 凭据、原始请求头均未纳入此文件。

| 层面 | 本轮证据等级 | 覆盖内容与剩余边界 |
| --- | --- | --- |
| CCPA/AICode 独立 schema | 静态 descriptor + 动态基础请求 | envelope、response 包装、thinking、已知 enum、可选字段 presence；未穷举每个 protobuf 字段的业务用途 |
| SSE framing | 动态 + 静态 | LF/CRLF、尾块、注释、多个 data 行、裸 JSON、错误 envelope、未知字段、`[DONE]` |
| usage | 动态 + 静态 | 累计 snapshot、缓存大于 prompt、负计数、虚假 total、usage-only 尾帧、多 leg 合并、首 leg 缺 usage |
| finishReason | 动态 + descriptor | STOP、缺省、MAX_TOKENS、SAFETY、CONTINUATION、未知值；其他枚举名称由 descriptor 确认，其完整 executor 策略未逐项动态枚举 |
| continuation | 动态 + 静态 | 正常续接、截断恢复、未提交 delta、503/429/400、预算报错、32 次正常续接与恢复计数 |
| 工具增量/签名 | 动态 + 静态 | 完整调用、合法及不合法 partialArgs、缺省调用 id、跨 part 签名字节合并、真实 call signature、缺省占位值、双调用对照 |
| gzip、401/415、HTTP/TLS、headers | 独立传输层审计范围 | 本文不将现有 transport 单测计作上述 91 个原版推理场景 |
| 内置工具与子代理执行 | 外部 harness 范围 | 能编码和回放调用；本项目不执行原版工具、不复刻原版调度器 |

## 2. 请求序列化与 presence

CCPA 使用 `google.internal.cloud.code.v1internal.GenerateContentRequest`：外层有 `project`、`requestId`、`model`、`userAgent`、`requestType`，实际内容位于 `request`。其中的消息与 generation config 来自 `google.cloud.aiplatform.master` schema。

AICode 使用 `google.gca.aicode.v1main.GenerateContentRequest`，是独立的扁平 schema：`contents`、`systemInstruction`、`tools`、`labels`、`generationConfig`、`sessionId` 与 `aicode` / `entitlement` 同层。不能将 CCPA 外壳直接改 endpoint 后发送。

当前 `build.go` / `schema.go` 继续通过原版 descriptor 完成 ProtoJSON 序列化，保留 optional 的“未给出”和“明确零值”区别。例如本轮 AICode 基础请求含有 `responseMimeType: ""`，CCPA 基础请求省略该字段；AICode 的函数 schema 默认约束和 thinking enum 范围也独立转换。请求未知字段会报错，响应未知字段按原版 decoder 丢弃。

模型目录 `thinkingLevel`、变体选择和最终 wire 值是不同阶段。Hydrogen xhigh 的目录值 `100`、整个 CCPA 请求的数字 enum 序列化，以及 AICode 对此级别的省略行为，详见 [THINKING_COMPATIBILITY.md](THINKING_COMPATIBILITY.md)。非聚合模型上的通用 OpenAI effort 扩展不应被写成原版所有模型的固定规则。

本轮没有恢复每一项原版模型特定的 generation 参数决策，也没有证明任意第三方工具声明、完整提示词及上下文长度与原版相同。通过 descriptor 编码正确，不等于已验证所有字段组合的服务端语义。

## 3. 两条 SSE 路径的实际差别

| 输入 | 原版 CCPA | 原版 AICode | 网关处理 |
| --- | --- | --- | --- |
| 单个 `data:` JSON | 解码 CCPA envelope | 解码扁平 response | 按 route 选择 descriptor |
| 一个块内多个 `data:` 行 | 去掉各行首尾空白，以换行拼接 | 保留最后一个 `data:` 行 | 分路复现；不再共用 CCPA 拼接语义 |
| 两个完整 JSON 放在同一块 | 拼接后不是单个 JSON，报解码错误 | 只解码第二个 JSON | 原版动态用例分别报错和输出 `SECOND` |
| 末尾没有空行的完整事件 | EOF 时处理尾块 | 本轮未单独覆盖 AICode 尾块 | CCPA 已有动态回归 |
| 注释、id、普通 event 名 | 不作为响应正文 | legacy parser 识别 event/data | 不把注释作为 token |
| 裸 JSON 正常 response，没有 `data:` | 不产出 response | 使用同类裸块错误分支 | 不再把普通裸 JSON 当生成结果 |
| 裸 `{"error":{...}}` | 识别非空 error envelope | 同样识别 | 返回 provider error |
| `data: {"error":{...}}` | 未知字段丢弃，proto-empty 跳过 | schema 路径处理 | 不再错误地当作 HTTP-style error |
| `data: [DONE]` | 不是原版终止标记，解码失败 | 本轮未单独动态覆盖 | 不增加 OpenAI sentinel 特判 |
| 未知响应字段 | 丢弃；完全 proto-empty 则跳过 | 独立 schema 同理 | 保留此兼容行为 |

对应静态入口是 CCPA `parseSSEBlock @0xabcd8e0`、`(*sseReceiver).Recv @0xabce1e0` 与 legacy AICode `toStreamResponseChunk @0xb3d81c0`。CCPA scanner 的 256 MiB 上限有静态常量证据；本轮没有构造 256 MiB 边界数据做动态压力测试。

空 SSE 与只有 `traceId` 的响应在原版会进入 executor 的空输出检查，随后发起新一轮请求。网关将这些情况返回 `EMPTY_UPSTREAM_STREAM` 给调用方 harness，避免包装为无候选的成功结果；网关没有复制原版的空输出任务循环。

## 4. usage 的原版数值与 OpenAI 数值

一个 leg 内，`usageMetadata` 是累计 snapshot，不能逐帧累加。原版 CLI 的展示计算为：

```text
uncached_input = max(max(promptTokenCount, 0) - max(cachedContentTokenCount, 0), 0)
cache_read    = max(cachedContentTokenCount, 0)
thinking      = max(thoughtsTokenCount, 0)
output        = max(candidatesTokenCount, 0) + thinking
CLI total     = uncached_input + output
```

服务端给出的 `totalTokenCount` 不直接决定这个 CLI total。fixture 中故意发送 `totalTokenCount=999`，原版仍由分项重算。

OpenAI Responses 的 `input_tokens` 含缓存，因此网关使用 `uncached_input + cache_read`，并把 `cache_read` 放进 `input_tokens_details.cached_tokens`；`output_tokens` 包含 reasoning，`reasoning_tokens` 作为子项。**这是一项协议语义转换，返回数字不应机械照搬原版 CLI 展示字段。**

续接时保留第一 leg 的最后输入/cache snapshot，并累加各 leg 的 output/thinking。两个额外边界已经修复并有原版动态对照：

- 第一 leg 完全没有 usage 时，后续 leg 的输入/cache snapshot 继续可用，不能被钉成 0；也不能把第二 leg 的输入永久钉住。
- checkpoint 之后、没有新内容的 usage-only 尾帧会更新该 checkpoint 的恢复计数；截断恢复要使用更新后的 snapshot。

模态明细、billable usage、credit usage 和缓存写入成本不完整映射到 OpenAI Responses 的标准 usage 对象。原始解码后的 chunk 仍可含这些 native 字段，但本项目没有据此复刻原版计费 UI 或推导真实费用。

## 5. continuation、错误与终止原因

正常 CCPA 续接需要本 leg 有 checkpoint、checkpoint 后没有新的未提交内容、终止原因为 `CONTINUATION` 或 `MAX_TOKENS`，并且没有超过输出与续接上限。新请求保留 contents、generation config、labels 和 session，在 `request.continuationToken` 中携带原版字节 token 的 ProtoJSON base64；外层请求标识重新生成。

有 checkpoint 的截断流和续接 leg 的 503 可以在同一推理上下文恢复。checkpoint 后已出现未提交内容时，不能用旧 token 自动重放。429 不走这种中途续接恢复。

本轮发现并修复的计数偏差是：**中途恢复也消耗 continuation 计数**，不能只给干净 EOF 的续接计数。原版默认 32 的对照中，正常续接的第一次 executor 重启出现在第 34 个请求；不断更换 checkpoint 的截断恢复则出现在第 35 个请求。这个一位差别来自原版正常续接 `< limit` 与恢复 `<= limit` 的条件，golden 记录了每次 token 与 label 边界。

原版 `isContinuationBudgetExhaustedError @0xaba67e0` 还识别续接后的 `INVALID_ARGUMENT` / `OUT_OF_RANGE` 与特定错误文字。满足以下任一条件时，原版将错误收束为输出上限终止：

- 同时包含 `max_output_tokens` 和 `has already been exhausted`；
- 包含 `the input token count exceeds the maximum number of tokens allowed`；
- 包含 `more than the max tokens limit allowed`。

匹配前转换为小写。第一个分支已有动态 400 对照；其余两项及 OUT_OF_RANGE 的条件来自静态函数，未逐项动态覆盖。普通 400 不做此转换。

终止的 `CONTINUATION`（例如没有 token 或已达到上限）在原版 codec 视作输出上限，网关现在向 Responses 层提供 canonical `MAX_TOKENS`。原始 frame 仍保留于 chunk 的 `Raw`。如果早先的可续接标记之后同一个流又提供了新内容或 STOP，原版允许后续内容取代旧的临时终止状态；网关不再错误地在 EOF 补一个 MAX_TOKENS。

**首请求的 429/503 与上述恢复是两个层次。** 原版实测约 4 秒后由外层 executor 发起新的请求，`last_step_index` 和 request label 改变；旧网关却在 Generate 内快速重发原请求。现在已移除这项首包重试，直接将错误交给调用方 harness。401 换 token、415 gzip 回退属于传输层的另外两种原版重放机制。

有正常文本但一直未给 finishReason，原版在干净 EOF 后成功。`finishReason=0` 是非 optional enum，解码后与未给出无法区分。未知数字会保留为未知数字，不能误当成功；未知字符串在 `DiscardUnknown` 模式下可被丢弃。原版只允许至多一个候选，但**唯一候选的 index 不必为 0**，已由 `index=1` 成功和双候选失败的动态对照确认。

### finishReason 的两个 enum 表

两路共同的 0–8 为 UNSPECIFIED、STOP、MAX_TOKENS、SAFETY、RECITATION、OTHER、BLOCKLIST、PROHIBITED_CONTENT、SPII。之后的数值不同：

| 数值 | CCPA master | AICode |
| --- | --- | --- |
| 9 | MALFORMED_FUNCTION_CALL | MALFORMED_FUNCTION_CALL |
| 10 | MODEL_ARMOR | IMAGE_SAFETY |
| 11 | IMAGE_SAFETY | IMAGE_PROHIBITED_CONTENT |
| 12 | IMAGE_PROHIBITED_CONTENT | IMAGE_RECITATION |
| 13 | IMAGE_RECITATION | IMAGE_OTHER |
| 14 | IMAGE_OTHER | UNEXPECTED_TOOL_CALL |
| 15 | UNEXPECTED_TOOL_CALL | NO_IMAGE |
| 16 | NO_IMAGE | 未定义 |
| 17 | MALFORMED_RESPONSE | 未定义 |
| 18 | CONTINUATION | 未定义 |
| 19 | TOO_MANY_TOOL_CALLS | 未定义 |

`parseChunk` 已通过各自 descriptor 把已知数值正规化为该 route 的 enum 名称，Responses 层无需猜测一个裸数字的来源。非零 `promptFeedback.blockReason`，包括未知数字，在原版进入内容拦截路径；网关也不会把它漏判为成功。

## 6. 工具参数、签名与回放

原版接受的 `partialArgs` 是完整调用头之后的字符串增量：先给 `functionCall.id/name`，后续 fragment 的 `stringValue` 拼为 JSON 参数，`jsonPath` 为空。已动态确认以下形态被原版拒绝：结构化 jsonPath、非字符串 fragment、fragment 的 willContinue、functionCall.willContinue，以及 partialArgs continuation 上再次带 name 或 signature。当前 Responses converter 的严格范围与这些结果吻合；没有把每一种新字段都视作可安全拼接的文本。

调用头的 `id` 可以省略。`tool-no-id-full`、`tool-no-id-partial` 和 `aicode-tool-no-id-full` 三条动态对照中，原版补入**小写、带连字符的 UUID v4，没有 `call_` 前缀**；下一轮的 `functionCall.id` 与 `functionResponse.id` 使用相同值。这一 id 会发送给 Google，不能将其格式仅作为客户端展示扩展。golden 保留了原版生成的合成调用 id 与对应 response id，可用于核对格式和关联关系。

文本/thought part 与独立 signature part 的 `thoughtSignature` 按**解码后的字节**累加。回放时原版重建一条 model 消息，将 thought text 合并、visible text 合并，再放函数调用；message signature 按普通文本、函数调用、首个 part 的优先顺序附着，并保留调用本身已有的签名。本轮合成 `one` + `two` + `three` 对照得到了 `onetwothree` 的 base64，而真实 call signature 保持独立。

### 原版缺省工具签名占位值

旧文档把缺省占位值一律排除，这次已用静态与动态证据纠正。原版 `ccpa.buildRequest @0xabb37b5–0xabb38d3` 在以下条件下，给一条 model 消息的**第一个函数调用**补入固定的 32 字节常量 `skip_thought_signature_validator`：

1. 模型的 `SupportsThinking` 为真，并且走原版 `IsGeminiTarget` 分支；
2. 该 model 消息有函数调用，且扫描调用时没有任何调用自带 signature；
3. 真实 message signature 的附着完成之后，第一个调用仍没有 signature。

其 ProtoJSON 表示为 `c2tpcF90aG91Z2h0X3NpZ25hdHVyZV92YWxpZGF0b3I=`。它是原版 formatter 的固定协议默认值，并非从 reasoning summary 重新生成服务器签名。

双调用对照确认：两个调用都没签名时只补第一个；后一个调用已有真实签名时，前一个也不补。visible text 有 message signature、调用无签名时，调用仍按上述条件补默认值。`supportsThoughtCirculation=false` 不关闭这个默认值，`supportsThinking=false` 会关闭；本轮 non-Google provider 对照不添加。同一个 Gemini 分支经 AICode 序列化仍保留该行为。

网关在 `nativeContents` 中实施这个 formatter 步骤，先尊重 harness 恢复的真实签名，克隆内容后再补默认值，不修改调用方保存的 replay state。跨模型或模型变体的签名兼容性仍不能凭此常量推断：Responses 存储状态和 capsule 必须绑定实际 native variant，切换 variant 需要新的上下文。

## 7. 重跑与验收

从仓库根目录运行，`AGY_BINARY` 应指向已校验 SHA-256 的原版可执行文件。以下路径与凭据均为本地 fixture；不需要登录 Google。

```bash
AGY_BINARY=/absolute/path/to/antigravity-1.5.28
unshare --user --map-root-user --net python3 scripts/parity/capture.py \
  --target "$AGY_BINARY" \
  --out /tmp/agy-wire-cont-basic \
  --timeout 15 --quiet \
  --fixture-response internal/wire/testdata/native-inference-wire-1.5.28.json \
  --fixture-case cont-basic \
  -- --print fixture --model gemini-3-pro-high --output-format stream-json
```

AICode 的相同入口需要显式环境开关：

```bash
unshare --user --map-root-user --net python3 scripts/parity/capture.py \
  --target "$AGY_BINARY" \
  --out /tmp/agy-wire-aicode-framing \
  --timeout 15 --quiet --env USE_AICODE=true \
  --fixture-response internal/wire/testdata/native-inference-wire-1.5.28.json \
  --fixture-case aicode-framing-two-data-lines \
  -- --print fixture --model gemini-3-pro-high --output-format stream-json
```

`--fixture-case` 选择 golden 的 `cases[].id`。`fixture_response.__wire_sequence__` 按推理请求次数返回响应，最后一项重复；支持 `events`、`raw`、`status`、`headers`、`truncate` 和 `sleep_before_response`。通用 `__response_sequences__` 则按 endpoint action 分开计数，`json` 可提供控制面 JSON 响应。`truncate` 通过宣告大于实际 body 的 Content-Length 后关闭连接制造可重现的 unexpected EOF。

输出目录中的 `meta.json`、`stdout.txt` 和 `requests-raw.json` 用于核对原版进程状态和请求顺序。后者可能包含完整原版 prompt，仅限本地分析；发布时应像本次 golden 一样提取必要字段。

针对本轮修复的回归命令：

```bash
go test ./internal/wire -run 'TestNativeInference|TestNativeMissingToolSignature|TestRouteSpecificFinishEnums|TestInitialFailureReturnsToHarness'
```

这些回归验证已观察到的 wire 行为。它们不证明 Google 无法区分第三方 harness 与原版，也不证明系统提示词、工具集、并发轨迹、子代理调度、压缩策略或真实生产错误分布完全一致。
