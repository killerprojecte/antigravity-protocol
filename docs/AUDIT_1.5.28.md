# Antigravity CLI 1.5.28 全链路协议审计

本轮从原版可执行文件重新检查登录、模型发现与选择、原生请求、流式恢复、工具历史、
Responses 转换和第三方 harness 边界。发现并修复的偏差不止 thinking level。
本页是审计索引；详细请求、模型字段、分支条件、脱敏原版 fixture 和回归在各分项中。

“全链路”表示覆盖网关实际使用的链路及关键边界，**不表示遍历了整个二进制所有命令、
所有服务端状态或整个原版 agent 运行时**。下列动态结果均来自原版程序对本地模拟服务
的请求，不能表述成 Google 生产环境端到端通过或服务端无法区分。

## 固定基准与证据规则

| 基准 | 值 |
|---|---|
| 官方版本 | [Linux x64 1.5.28](https://github.com/google-antigravity/antigravity-cli/releases/download/1.5.28/agy_cli_linux_x64.tar.gz) |
| 归档 SHA-256 | `b648a39bbab6d15c9b8516395cc59a14e39ae6c3ead23dc7f9d98cfe37371613` |
| 可执行文件 SHA-256 | `ac7c7ffdd49aad6a38cf7c71177782c29d2e8d6d7c7508951ba8674cca3dfb16` |
| 用户提供的 models.json | 18 条；SHA-256 `7344026fdd278730b1f332841d1cbb9b6cbf20807be97ddf8a5420fa580eadcf` |
| 原版 protobuf descriptor | 178 个文件；原始文件及类型闭包保留在 internal/wire/schema |
| Sub2API 对照 | [b87e267281b2be14ae63535719a7eae2e24a28b1](https://github.com/Wei-Shaw/sub2api/tree/b87e267281b2be14ae63535719a7eae2e24a28b1) |
| 下游 SDK | OpenAI 7.72.0、Pi AI 1.9.1、OpenCode AI 2.5.1 |

动态运行使用 unmodified binary、只有 loopback 的 network namespace、隔离文件系统、
合成 OAuth 凭据和本地 TLS 服务。提交的 fixture 保留版本、输入、观测、哈希与明确的
未完成样本；不提交完整系统提示、账号凭据或原始私密会话。

证据分为四种，不能相互替代：

1. **原版动态证据**：确实发起了目标请求，并记录该请求/输出；未 dispatch 的进程 exit 0 不算协议通过。
2. **原版静态证据**：descriptor、函数、分支与调用点；字段存在不等于该路径会使用。
3. **适配器回归**：把原版投影或明确的下游协议语义变成测试；通过不自动覆盖未测原版分支。
4. **适配边界/未知**：第三方 harness 的产品选择、未实现路由、无真实 Google 账号验证等。

## 分项覆盖

| 范围 | 本轮结果 | 详细报告 |
|---|---|---|
| Consumer OAuth | 授权参数、scope 顺序、PKCE/state、手工/loopback 回调、code exchange、userinfo 条件核对 | [认证与传输](AUDIT_AUTH_TRANSPORT.md) |
| Unified、刷新和凭据 | consumer/GCP refresh、scope 来源、轮换、provider 快照、named-scope 持久化边界 | [认证与传输](AUDIT_AUTH_TRANSPORT.md) |
| HTTP/TLS | HTTP/1、原生 header 来源、GCP track、401/415 嵌套、drain、deadline、固定编译器 TLS gate | [认证与传输](AUDIT_AUTH_TRANSPORT.md) |
| 控制面 | fresh/cached/restart、load、entitlement/location、onboard/poll/reload、空 project 与验证字段 | [模型与控制面](AUDIT_MODELS_CONTROL.md) |
| 全部 18 条模型 | 逐条核对；17 条取得推理请求，1 条图像模型被原版 executor 初始化拒绝 | [模型与控制面](AUDIT_MODELS_CONTROL.md) |
| 选择器与 thinking | generic family、兼容名、sorts/disabled/default、平面模型、固定变体与冲突；100 原样保留 | [thinking 对照](THINKING_COMPATIBILITY.md) |
| CCPA/AICode 请求与 SSE | 分路 schema、presence、枚举、framing、工具片段、usage、终止和空流 | [推理 wire](AUDIT_INFERENCE_WIRE.md) |
| Continuation/重试 | checkpoint、安全重放条件、限额、预算终止、首包错误与外层 executor 分离 | [推理 wire](AUDIT_INFERENCE_WIRE.md) |
| 工具与签名 | 真实签名碎片/附着、缺省占位分支、partialArgs、toolResponseKey、第二轮历史 | [推理 wire](AUDIT_INFERENCE_WIRE.md) |
| Responses 与 SDK | candidate 数量、终态、实际模型绑定、四种回放路径、生成配置的实际 SDK 请求 | [转换与 harness](AUDIT_RESPONSES_HARNESS.md) |
| 提示词与子代理 | 原版 self/fork 的 8 次请求、父子关系和事件引用；精简 prompt 与原版 harness 区别 | [转换与 harness](AUDIT_RESPONSES_HARNESS.md) |

## 已纠正的主要错误

### 模型不能只看名称或 supportsThinking

Hydrogen XHigh 的 catalog 值是 100，原版 CCPA 原样发送 100，并进入整条请求的数字
枚举编码分支。把它改成通用 scalar xhigh 的 7 会同时改变 thinkingConfig 和其他
枚举字段。AICode 使用自己的 schema，不能照搬 CCPA 的处理。

原版使用具体模型变体实现 effort 选择。通用 family/兼容名、可见排序与默认项都会
影响结果；缺失档位或与固定变体冲突必须报错。普通 gemini-3-flash 虽然会思考，却
不支持 CLI 的显式 effort。生成器此前统一提供六档，已经改为实际可选集合。

Sub2API 的裸 Hydrogen + xhigh 在其 Responses 转换链中可能被归到 high；其最终
thinkingConfig 处理也与原版不同。本项目不再以第三方代理的转换表替代原版依据。

### OAuth 与控制面要区分身份来源和生命周期

原版已有 token project/user_tier 时，首次 load 和目录请求不同于 fresh 登录。
load 返回 paid/current tier、原始 token 保存的 entitlement、body project 和 quota
header 不能互相代用。刷新会改变持久身份，但已创建 provider 仍有自己的快照。

onboard 的触发条件是缺少 currentTier 对象，不是单纯缺少 project；顺序是先目录，
再 onboard/poll，成功后重新 load。operation 返回的项目不能直接替代重新查询的
项目。原版允许的空 project、catalog 可选性和真实上游错误都按对应分支处理。

认证还修正了 OIDC email 已存在时仍多发 userinfo、named-scope 刷新污染基础 token、
全局 HTTP timeout 错误覆盖 named-scope 调用方 deadline，以及 GCP track header
发成 gcp 而非 business。基础 Token 外层的原版 30 秒刷新上限仍保留。
401 与 gzip 415 的层次也已拆开；第二次未压缩 leg 仍可进行自己的一次 OAuth 刷新。

### 正确处理流终态和恢复

CCPA 与 AICode 对同一 SSE block 的多行 data 行为不同；普通裸 JSON 不能作为推理
事件。单个 candidate 的 index 不必为 0，多候选才被拒绝。两路 finishReason 从
数值 10 起就不同，必须先各自正规化，再转换为 Responses completed/incomplete/failed。
未知或明确错误终态不再作为成功返回。

首包 429/503 属于外部 agent executor 的重试策略，不能混入 Generate 的快速同体
重发；401/415 与 checkpoint 后恢复分别按其实际层次处理。续接的预算、累计 usage、
缺首段 usage、尾部 usage 更新和未完成终止也有独立回归。

### 历史需要绑定实际模型

Responses 返回的 model 可以保留调用方的公共 ID，但加密 reasoning、存储链、
item reference 和 call fallback 必须绑定实际 native variant。否则同 family 的
high/xhigh 可能错误混用签名，或合法同变体回放被拒绝。生成 client-config 时选择
native alias 也不再丢失其固定变体身份。

## 证据文件与复查入口

| 文件 | 用途 |
|---|---|
| [native-model-catalog-1.5.28.json](../internal/wire/testdata/native-model-catalog-1.5.28.json) | 18 条原目录模型逐条运行 |
| [native-model-selector-1.5.28.json](../internal/wire/testdata/native-model-selector-1.5.28.json) | 通用 selector、排序、平面模型与可见性 |
| [native-control-plane-1.5.28.json](../internal/wire/testdata/native-control-plane-1.5.28.json) | fresh/cached/onboard 与身份来源 |
| [native-hydrogen-thinking-1.5.28.json](../internal/wire/testdata/native-hydrogen-thinking-1.5.28.json) | 六个 CCPA 变体及一个 AICode 请求 |
| [native-hydrogen-selection-1.5.28.json](../internal/wire/testdata/native-hydrogen-selection-1.5.28.json) | 26 个已确定选择结果；未 dispatch 另列 |
| [native-auth-transport-1.5.28.json](../internal/auth/testdata/native-auth-transport-1.5.28.json) | OAuth、刷新、header 和组合重放 |
| [native-inference-wire-1.5.28.json](../internal/wire/testdata/native-inference-wire-1.5.28.json) | SSE、continuation、工具与签名合成响应矩阵 |
| [native-tool-response-key-1.5.28.json](../internal/wire/testdata/native-tool-response-key-1.5.28.json) | 三种 toolResponseKey 输入的原版回放 |
| [native-subagent-audit-1.5.28.json](../internal/wire/testdata/native-subagent-audit-1.5.28.json) | self/fork 两组、8 次推理与原版调用点 |

推理矩阵包含 91 个确实 dispatch 的观测：89 个进程完成，2 个超时，仅用于记录已
看到的行为；另有 1 个无 dispatch 样本明确排除在语义结论之外。“进程完成”同时
包括预期拒绝/错误，不等于 89 次成功推理。各文件的 case 不是互不重叠的统计单位，
因此不相加成一个夸大的总覆盖率。

## 验证命令与范围

```sh
go test -race -count=1 ./...
go vet ./...
./scripts/test-sdks.sh
./scripts/build-native.sh test
```

普通 Go 测试的 SDK fixture 导出/导入和 native TLS gate 是条件测试；单看普通 suite
通过不能声称这些 gate 已执行。test-sdks.sh 实际加载固定发布版本，完成两种流形态
的三 SDK 工具回放，以及四种生成配置的 22 次 Pi/OpenCode provider 请求。
build-native.sh 使用固定源码编译器、boringcrypto 和对应默认 TLS 配置，再测编译产物
发出的 ClientHello 稳定字段。CI 另外执行跨平台编译和容器 smoke test。

本次本地固定编译器的 emitted-ClientHello gate 已实际通过。最终提交的完整 gates
状态应查看该 commit 的 GitHub Actions，不沿用前一个 commit 的成功记录。

## 尚未证明或有意不同的部分

- 没有真实 Google 账号授权、eligibility、生产推理、服务端验签或风控结果，不能给
  “Google 无法发现差异”的保证。
- OAuth unified 的部分自动 track 选择、named-scope 特殊入口依赖静态分支证据，
  不能用 consumer 登录成功替代它们的动态验证；精确清单见认证报告。
  named-scope 当前是底层认证原语，未接 BAIC entitlement/plan-picker 的临时 token
  缓存与 401 包装层；现有 AICode 许可使用另一条原生路径，不能混淆。
- Google enterprise BAIC/Vertex、ADC/WIF/API-key 等不是本项目已实现的默认登录与
  推理路线。显式 endpoint 配置不等于把这些完整路线补齐。
- 用户目录中的图像模型有原版 executor 初始化失败样本；本项目也不把文本 Responses
  转换当成已经完整实现所有原生图像输出、媒体或专用模型工作流。
- 原版二级 sort 存在识别名称后实际发往默认模型的观测，相关回退尚未完全还原。
  不复制一个未解释的错模型回退，也不把它标成已对齐。
- native-base 是用户选定的精简提示布局；第三方 agent 的工具、权限、计划、压缩和
  子代理调度由原 harness 执行。原版 inbound_edges/fork 事件图不能从普通 Responses
  消息完整推导，无法因此声称整个 agent 行为相同。
- TLS gate 排除随机材料；连接复用、resumption、流量时序、服务端实验及输出采样
  仍不在“稳定 ClientHello 字段一致”的证明范围。

这些边界与已修复的确定错误分别记录，防止后续开发把“可调用”再次写成“原版完全一致”。
