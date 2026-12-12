# Antigravity CLI 1.5.30：协议更新与能力边界

核验日期：2026-12-12（Asia/Shanghai）。基线是 Google 官方 CLI 1.5.30，
不是把 1.5.28 的版本字符串换成 1.5.30。原版使用隔离网络和本地合成服务捕获；
没有向 Google 生产推理端点发送这些测试请求。

## 本轮结果

| 项目 | 结果 | 证据 |
|---|---|---|
| 原版版本 / CL | `1.5.30` / `1042669935` | [UA 构造与原版定位](../internal/wire/testdata/native-user-agent-1.5.30.json) |
| 可执行文件 SHA-256 | `54665b3dac7445b08a0c2807e6db12de03ff5872e3d3adb59f8a0a8b1ead9c78` | [官方更新源](https://storage.googleapis.com/antigravity-public/antigravity-cli/1.5.30-6546581994995712/linux-x64/cli_linux_x64.tar.gz) |
| 原始 descriptor 闭包 | 14 个显式根，178 个文件；所有 import 在同一原版二进制中闭合 | [逐文件来源](../internal/wire/schema/antigravity-1.5.30-provenance.json) |
| Descriptor SHA-256 | `c1d82f34a3b3a44d63612025bef7c10d622d56f4d2d4325f464817e9b3d76c3f` | [原始 FileDescriptorSet](../internal/wire/schema/antigravity-1.5.30-descriptors.pb) |
| 原始 HTTP 请求行与有序 header | 15/15 字节一致 | [传输比对摘要](../internal/wire/testdata/transport-parity-1.5.30.json) |
| 原始请求 body | 15/15 字节一致；gzip 推理 body 7,832 bytes | 同上 |
| Native Linux/amd64 ClientHello | 提取的稳定字段一致；不比较随机材料 | 同上 |

这里的“完整闭包”指明确列出的 CCPA、AICode、控制面及既有参考根的依赖闭包。
它不表示网关实现了 schema 中每一个 RPC，也不声称收录了原版二进制内所有无关 protobuf。

## UA 的实际生成方式

Linux/amd64 consumer 请求现在使用：

```text
antigravity/cli/1.5.30 (aidev_client; os_type=linux; arch=amd64; cl=1042669935; auth_method=consumer)
```

原版 `codeassistclient.userAgent` 依次构造 `aidev_client`、`os_type`、`arch`、
`cl` 与认证方式，使用 `; ` 连接，再组合产品、CLI、版本与括号内容。
网关按这个字段来源和顺序生成：

- 原版版本与 CL 成对固定，独立于网关自身发行版本和 Git commit。
- UA 没有覆盖选项；所有应用协议请求均由同一个原版生成函数设置。
- OS/architecture 使用 `runtime.GOOS/runtime.GOARCH`，它们是构建目标常量，
  不读取调用方的 User-Agent，也不读取同名进程环境变量。
- 已选择的 consumer/GCP 认证分别发送 `consumer`/`gcp`；`gcp` 与业务 header
  中的 `business` 不是同一个字段，不能互换。
- OAuth token 与 userinfo 保留原版独立的 `Go-http-client/1.1`。
- GenerateContent 外层 body 的 `userAgent: "antigravity"` 与 HTTP UA 独立。

原版特殊代理/context 还可追加 `datacollection_opt_in=false`、`host_path`、
`proxy_client`、`purpose`。当前网关没有这些调用上下文，普通 direct CLI 路径不附加
它们。本轮动态 UA 比对是 Linux/amd64 consumer；GCP method 有静态依据和本地单测，
没有把它描述为完整 GCP 生产流程实测。

CLI help、health、panel 和管理状态引用同一个协议版本常量，避免界面仍显示旧基线。

## 2026-12-13：请求行为补充核验

这次修复继续以同一份未修改的 1.5.30 原版可执行文件为依据，并重新运行了原版
隔离捕获。没有把旧版审计结论或合成模型目录里的数值当作所有账号的默认设置。

| 项目 | 本次行为 | 依据 |
|---|---|---|
| HTTP UA | 删除内部 `Options.UserAgent` 覆盖入口，应用请求固定使用原版生成函数；OAuth 保留自身原版 UA | [UA 原版定位](../internal/wire/testdata/native-user-agent-1.5.30.json)、[覆盖与平台测试](../internal/wire/identity_test.go) |
| 请求 Gzip | 默认省略本地阈值（内部 `nil`），初始 0，再按远端 `intValue` 更新；固定 `gzip.DefaultCompression`，对应 Go level 6；复用 writer 并限制无收益输出 | [原版静态与动态证据](../internal/wire/testdata/native-gzip-1.5.30.json)、[升级与压缩规则](GZIP.md) |
| 自动工具选择 | 未指定和显式 `auto` 均省略 `toolConfig`；显式 required/none/named 仍执行调用方限制 | [15 次原版请求的字段证据](../internal/wire/testdata/native-tool-choice-1.5.30.json)、[两路由转换测试](../internal/wire/tool_choice_parity_test.go) |
| 空文本与工具参数 | 不创建空 message/summary，不用空片段打断增量参数；先保留签名字节；真实空格换行保持原样 | [原版可复现合成场景](../internal/responses/testdata/native-empty-parts-1.5.30.json)、[流式往返测试](../internal/responses/stream_test.go) |
| Trace | 记录实际请求 UA、原始 JSON 长度和 HTTP payload 长度，响应长度独立计算 | [事件格式](ADMIN_TRACE.md)、[重试和压缩观测测试](../internal/wire/trace_test.go) |

原版的 Gzip 阈值由 Mendel 实验配置更新；无环境覆盖、空实验 fixture 的原版
请求没有启用压缩。网关现已连接同一配置路径，默认阈值不再固定为 1：省略字段或
`null` 跟随远端，初始值为 0，每 60 秒更新。有效环境变量优先于显式 JSON，再优先于
远端值；旧 JSON 的 `gzip_min_bytes: 0` 和 `gzip_min_bytes: 1` 都仍是覆盖，升级时
应移除字段或改为 `null` 才能跟随下发。固定压缩级别、收益检查、415 回退和 OAuth
重放规则继续保留。远端控制阈值不意味着所有账号实际收到相同值。

修改后的 native transport 对原版启用 Gzip 的新捕获进行回放，15/15 原始请求
header 和 15/15 wire body 字节一致，21,371-byte JSON 压缩为 7,832 bytes。
该结果使用相同的已解码输入，不表示第三方 agent 的提示词与原版完整 agent 相同。

以下差异经审查继续保留明确边界：

- 模型 level、budget、输出上限仍来自实际目录及调用方有效控制，不套用合成捕获
  中的 1,024/8,192 等数值作为所有模型的常量。
- `reasoning.summary`、`text.verbosity`、`parallel_tool_calls`、`strict` 等没有经验证的
  等价原生控制时不伪造映射。原生 parallel function 配置包含分组结构，并不是
  OpenAI 的布尔开关；`VALIDATED` 也不能冒充 OpenAI strict 的完整语义。
- 保留客户端实际工具、权限和指令，不注入依赖原版运行时的调度、消息、目录或
  子代理工具。`include` 的输出筛选也不用于改变必要的 opaque reasoning 回放契约。
- `last_step_index` 保持已标注的兼容计数；普通 Responses 输入不能提供原版内部
  trajectory 事件图，不能据此伪造完整子代理步骤。
- `prompt_cache_key` 保留为客户端缓存亲和提示，不提升为会话身份；已纠正文档的
  旧说法。现有文本、工具和内联媒体路径不需要新增 UploadMedia 或双向语音服务。

验证覆盖完整 `go test -race -count=1 ./...`、`go vet ./...`、固定 native 编译器
全套测试（含实际发出的 ClientHello gate），以及 OpenAI、Pi、OpenCode SDK 的
基础、交错、无签名交错输出与回放场景。

## 2026-12-13：原版路径远端配置

补充实验继续使用同一份未修改的 1.5.30 可执行文件、合成凭据和仅回环网络，
不设置 `AGY_GZIP_REQUEST_MIN_BYTES`。远端 fixture 自身即可开启、关闭和更新 Gzip。

| 分支 | 原版观测 / 定位 | 网关行为 |
|---|---|---|
| CCPA 配置 | `POST /v1internal:listExperiments`；已有 project 时仅带 `project`，无 project 时 `{}` | 使用原生 descriptor 和账号 provider project 来源 |
| 值类型 | `intValue: "1"` 或数值 `1` 开启；`0`、负数、缺失和错误 oneof 关闭；非法整数解析失败 | 严格 ProtoJSON，成功替换与失败保留分别处理 |
| 失败保留 | 先下发 1，之后 HTTP 500 或非法整数，原版仍压缩 | 保留最后成功快照 |
| 热更新 | 同一原版进程约 59.875 秒取到 0，65.257 秒工具续轮已未压缩 | 每 60 秒后台刷新；后续请求读取最新快照 |
| AICode 迁移 | CCPA 下发 `use-aicode-mendel=true` 后 GET `/v1alpha:fetchConfig`；配置下发 0 后推理不压缩 | 同轮限一次尝试；配置 GET 失败回 CCPA；不改推理 route |
| 超时 / 缓存 | 静态确认 handoff 总预算 1.5 秒、AICode 常规 10 秒、缓存 30 秒；CCPA 本层无固定超时 | 保留对应预算、缓存和 context 取消边界 |
| 凭据变化 | epoch 围栏；撤销三个敏感 flags；lazy refresh 调度 10 秒上限 poll | 旧响应不能提交至新凭据状态；各账号 worker 独立并可关闭 |

[脱敏动态 fixture 与请求 hash](../internal/wire/testdata/native-remote-config-1.5.30.json)
记录上述值类型、错误、迁移和实际 60 秒更新；
[静态定位摘要](evidence/native-remote-config-static-1.5.30.json)记录原版 hash、
调用地址、scope 冷却、endpoint 优先级和凭据敏感 flag 名单。这里只保留合成场景、
字节数、hash 与定位信息，不复制私有 trace 或真实 token。

本次执行的远端控制只有 `gzip-request-min-bytes`、`use-aicode-mendel` 和配置
端点选择所需的 `use-aicode-preprod-endpoint`。原版的全模型实验执行器、shadow
调用、推理自动迁移、遥测、远程代理、共享 gRPC 和企业 BAIC 配置仍有各自独立
运行时依赖。获取和保留其他 typed flags 不表示已经实现其行为。原版模型目录和
experiments 同轮并行，网关维持现有模型目录缓存，配置 worker 独立刷新。

完整配置优先级、旧配置迁移和可复现路径见 [REMOTE_CONFIG.md](REMOTE_CONFIG.md)。

## Descriptor 提取与编码

提取脚本从原版 Go `TypeBuilder` 初始化指令恢复 `RawDescriptor` 的精确地址、
长度和 capacity，然后读取原始字节并递归解析 imports。proto2 文件没有固定的
`syntax` 结尾，因此不再用“读到 proto3 结尾”或相邻数据猜测长度。

每个文件都记录名称、长度、原始 SHA-256 和二进制定位；提取过程遇到缺失依赖或
歧义会失败。运行时直接嵌入新的闭包，删除临时手工补字段和空 message 占位。
例如两份 `QuotaAccessOverride` 都使用原版真实字段：`label #1`、`description #2`。

公共 protobuf reflection 不支持的 Google 内部 metadata extension 与旧 MessageSet
仍仅在内存副本中规范化；仓库保存的原始 descriptor 字节不修改。原生请求严格按
descriptor 编码。响应恢复原版 ProtoJSON 规范化及 unknown-field 丢弃规则；
不再把未知键、已省略的默认值或 snake_case 别名混回规范化结果。

复现说明见 [schema README](../internal/wire/schema/README.md)。

## 新增 RPC 的取舍

| 能力 | 当前路径 | 本轮处理 |
|---|---|---|
| 文本、推理、函数工具 | CCPA/AICode `GenerateContent` | 使用完整 1.5.30 schema |
| 图片 data URL | `Part.inlineData` | 保留现有实现与编码测试 |
| 图片 / 文件 URL | `Part.fileData`；HTTP(S) / `gs://` | 保留转译；URL 可访问性及模型接受性由上游决定 |
| 内联文件 | base64 / data URL → `Part.inlineData` | 保留；不需要新上传 RPC |
| MP3 / WAV 输入 | `Part.inlineData`，`audio/mpeg` / `audio/wav` | 保留单次请求的音频输入映射 |
| `UploadMedia` / `LookupMedia` | 没有上传缓存或媒体 ID 服务入口 | 完整收录原始协议定义，暂不新增执行路径 |
| 双向语音、dictation、实时流 | 没有对应会话状态机、双向 transport 或下游接口 | 保留 schema 定义，明确未实现 |
| 音频 / 图片输出 | 下游只投影文本、推理和函数调用 | 不开放音频输出/语音接口；不支持的上游 output part 明确报错 |
| OpenAI `file_id` | 不是 Antigravity 媒体标识 | 明确返回不支持，不能直接当作 `fileUri` |

已有媒体输入直接进入 `GenerateContent`，运行时代码没有调用 UploadMedia/LookupMedia。
因此这两个 RPC 不是当前 Responses 文本、工具和直接媒体输入链路的依赖。只有新增
文件上传服务、媒体缓存/复用、长媒体处理或实时语音产品入口时，才需要实现其实际
认证、上传返回值、过期、lookup、流状态与错误恢复，不能仅根据 descriptor 猜测。

`MID_CONVERSATION_DEVELOPER_INSTRUCTIONS` 等 capability enum 已收录，
但声明存在不等于所有账号和模型开放；本轮不凭 enum 推断新的提示词权限或路由。

## Responses 转译与会话修复

本轮同时修正了草稿中影响协议结果的状态问题：

- 缺失 reasoning capsule 时，要求同轮完整可见 output 的 ID 和内容一致，
  文本之间、函数调用之间分别保持相对顺序。允许 OpenCode 将 A→call→B 整理为
  A→B→call，再恢复相同的原生 AB→call；部分重放不会补回被删掉的内容。
- 有完整 capsule 时，该 opaque item 本身表示整个原生 turn；额外提供的可见
  投影仍必须匹配。相同文本但不同 turn 按 turn identity 区分，不能按文字去重。
- 无 thought/signature 的文本与工具交错输出也生成 turn capsule，保存原生分组。
  `store:false` 继续不保存 transcript、NativeTurn 或持久 client-session 映射；
  需要无状态恢复时由调用方保留 capsule。
- 后续输入重放旧 output ID 时，存储索引保留其原始 response owner，避免丢失
  对应原生签名和完整 turn。
- 缓存 affinity 与原生会话身份分离。显式 client key 的首次并发请求在 dispatch
  时原子映射到同一原生 UUID；父/根会话映射按账号隔离。
- 过期记录不再恢复；乱序完成不能倒退持久 invocation；本地排队取消不创建已
  dispatch 会话，也不消耗调用序号。

重启恢复以已保存的响应记录为准。如果进程在上游 Generate 进行中崩溃，尚未保存的
派发身份与调用序号不能保证保留；本轮没有引入派发日志，也不承诺跨崩溃的 exactly-once。

这减少了转译层造成的差异。外部 agent 的完整提示词、工具集合、planner/executor、
子代理编排和时间序列仍由调用方决定，不会因为 UA 与 schema 对齐就变成原版 CLI。

## 验证范围

本轮本地门禁结果：

| 验证 | 结果 |
|---|---|
| `go test -race -count=1 ./...` | 全包通过 |
| `go vet ./...` | 通过 |
| `scripts/build-native.sh test` | pinned native Go 全包通过，包含实际发出的 ClientHello 检查 |
| `scripts/test-sdks.sh` | OpenAI 7.72.0、Pi 1.9.1、OpenCode 2.5.1；basic、signed interleaved、unsigned interleaved 九组通过 |
| SDK 回放模式 | 每组 `preserve` / `native-base` 均通过；配置 gate 22 次 provider 请求通过 |
| 交叉构建 | Linux、macOS、Windows 的 amd64/arm64 六个目标通过 |
| 原版 descriptor 重提取 `--check` | bundle 与 provenance 逐字节一致 |

源码测试覆盖 descriptor 文件 hash/import 闭包、反射加载、新增字段、严格编码、
UA 生成、OAuth UA、无推理样本时的回放失败、Responses turn 完整性/篡改/重复与
模态边界，以及会话并发、取消、TTL、重启索引。

传输实验使用原版捕获的同一批输入，通过生产 `wire.Client.do` 和 `wire.NewTransport`
回放。15 条包含 token、两次 userinfo、控制面及 gzip 推理；header/body 不进行
归一化。它检验传输输入一致时的结果，不代替任意 Responses 请求的语义证明。

Native profile 固定公开 Go commit `747bcf6f41386dd1d2338bb8a0aad2301cc614b9`、
`boringcrypto` 和 Go 1.28 默认值。普通稳定 Go 构建仍使用自身 TLS 栈，不带相同
ClientHello 的保证。随机材料、所有恢复握手分支、代理改写、TCP 特征、时序、真实
账号资格与 Google 服务端判定不在这次一致性结论内。
