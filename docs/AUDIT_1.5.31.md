# Antigravity CLI 1.5.31：协议与传输更新

核验日期：2026-12-16（Asia/Shanghai）。本轮直接使用 Google 官方 Linux/amd64
CLI 1.5.31 发行物，重新提取 descriptor，并运行未修改的原版程序进行本地通信捕获。
所有运行实验使用合成账户、隔离文件系统和仅回环网络，没有调用 Google 生产推理
或认证服务。历史 1.5.28、1.5.30 的证据保留原版本标签。

## 版本与来源

[官方发行页](https://github.com/google-antigravity/antigravity-cli/releases/tag/1.5.31)
的发布时间为 2026-12-15 01:51:04 UTC（北京时间 09:51:04）。官方实时更新清单
也返回 1.5.31；部分官网页面的旧缓存不能替代更新清单和固定发行物。

| 项目 | 本轮固定值 |
|---|---|
| CLI 版本 | `1.5.31` |
| 应用 UA BuildCL | `1044443475` |
| 原版运行时 | `go1.28-20261211-RC00 cl/1042562424 +8b66a5f510` |
| 网关 native 公共 Go 修订 | `8b66a5f5102d116d51deb9fcf0619e908ec192ac` |
| 原版可执行文件 SHA-256 | `e7d3e36a732ab4feca4021f6443ed154999314ae6674a250c7fee2c8acb05aec` |
| 原版发行归档 SHA-256 | `5aa8b7ef5fe9c5d008bfceeb9db6ad9519f5a4be4b32d15711e5991e9138d076` |
| Descriptor SHA-256 | `51a82d323cbe269fb3b54aaacce94af5aaa19d42881d08e4cbbb0a04de6ee5f5` |

发行归档同时通过官方更新清单的 SHA-512 和 GitHub release asset 的 SHA-256
校验。应用 BuildCL 与运行时编译 CL 是不同字段；UA 使用前者。完整下载来源、
校验值和构建信息见 [发行物证据](evidence/official-release-1.5.31.json)。

## 协议范围

新闭包仍包含 14 个显式根、178 个文件，全部 import 来自同一份官方二进制；
163 个 descriptor 与 1.5.30 完全相同，15 个变化。原始字节、每个文件的来源和
机器可读差异分别保存在 [schema 目录](../internal/wire/schema/README.md)、
[provenance](../internal/wire/schema/antigravity-1.5.31-provenance.json) 与
[结构差异](../internal/wire/schema/antigravity-1.5.31-diff.json)。

| 变化 | 对当前网关的处理 |
|---|---|
| AICode Part 的 `mediaResolution`、`mediaProcessing` 及 audio/document/spreadsheet metadata | 加载原始新定义；删除旧版 AICode 转换中丢弃 `mediaResolution` 的逻辑，保留 Responses 图片 detail。 |
| AICode FunctionResponsePart 的 `fileData` 与媒体 metadata | 纳入严格编码/解码和 oneof 检查；不据此宣称新增 Responses 媒体工具输出接口。 |
| CCPA / Business AICode 的 `liveVoiceEnabled` | 保留控制响应字段；不从字段存在推断账户开放语音能力。 |
| AI Platform `ChatCompletionsRequest.ExtraBody.cacheControl` 与 `ExtraPart.cacheControl` | 更新引用类型；这不是 `GenerateContent` 新控制字段，不凭名称添加推理参数。 |
| local/remote agent 服务的 14 个新增 RPC | 收录完整依赖定义；当前 Responses 文本/函数路径没有这些服务的运行时依赖。 |

CCPA inference、CCPA model catalog 与 AICode management descriptor 的原始字节
均未改变；既有 RPC 签名和既有字段类型也未改变。完整结构差异包含 54 个新增
message、2 个移除的内部 message、既有 message 上 62 个新增/4 个删除字段，以及
9 个新增 enum。删除项属于内部 trajectory 日志，不属于网关的推理输入输出。

现有图片、文件和音频输入继续通过 `inlineData` / `fileData` 进入 GenerateContent。
UploadMedia、LookupMedia、实时双向语音和 remote-agent 文件管理不因 descriptor
存在而自动成为网关产品能力。原版 CLI 本地附件的尺寸检查和文字占位符工作流也
没有被复制为通用 Responses 输入语义；本轮修复的是实际已支持字段在路由中的丢失。

## 模型族默认推理等级

1.5.31 采用已有字段 `groupedModels[family].defaultThinkingSuffix`。网关现在按
原版优先级选择省略 effort 时的具体原生变体：

1. 该模型族的可用默认档位，先去除首尾空白并转为小写。
2. 属于同一模型族的有效全局默认。
3. 可用的 `medium`。
4. 按原版 effort 顺序取首个可用档位。

缺失、无效和 disabled 档位不能成为新的默认。显式 `reasoning.effort`、固定变体
ID 和 alias 保留原有优先级与冲突检查；静态自定义目录的已有规则不变。

[12 例新版原版观测](../internal/wire/testdata/native-family-defaults-1.5.31.json)
覆盖上述优先级、字符串规范化、不可用默认、缺少 Medium、显式 effort 和变体。
回归测试通过 HTTP 发现目录，再进行 Responses 转换并比较最终 native model、
model enum 和 generationConfig，没有绕过 discovery 直接构造 resolver 状态。

额外的“全局 Low、同族默认 XHigh”探测中，原版两次 exit 0 但没有发送推理请求；
该异常不计入成功 golden。相反方向和其他同族覆盖场景有真实请求，静态函数也
确认上述优先级；网关没有复制该无输出异常。

升级可能改变此前省略 effort 的会话所选原生变体。继续旧会话时应明确保留原来的
effort/variant，或新建会话。原有 stored-chain、reasoning capsule 和工具 lineage
的模型绑定继续生效，不会为升级放宽跨模型重放检查。

## User-Agent 与请求通信

本轮未修改的原版 Linux/amd64 consumer 请求实际发送：

```text
antigravity/cli/1.5.31 (aidev_client; os_type=linux; arch=amd64; cl=1044443475; auth_method=consumer)
```

网关的协议版本与 CL 成对更新，仍使用构建目标 OS/architecture 和已选择的认证
方式构造 UA；OAuth token/userinfo 请求继续使用独立的 `Go-http-client/1.1`。
版本命令、health、管理状态和 panel 共用协议版本常量。

新版另有 `telemetry_force_disabled=true` 条件标志，并与
`datacollection_opt_in=false` 联动。原版通过持久 telemetry store、enterprise
状态和调用 context 决定是否附加；它不是普通 direct consumer 请求的必填字段。
仅在合成 `fetchAdminControls` 响应设置 `disableTelemetry:true` 不会触发它。
因此网关没有无条件添加标志，也没有用单一控制响应字段推测该持久状态。
详细观测见 [本轮 UA 证据](../internal/wire/testdata/native-user-agent-1.5.31.json)。
函数定位、状态来源与该控制面实验见
[本轮静态与策略证据](evidence/native-transport-static-1.5.31.json)。

| 本轮原版捕获与网关回放 | 有序原始 HTTP headers | Wire body | 稳定 ClientHello 字段 |
|---|---:|---:|---|
| CCPA，含真实合成推理与 Gzip | 16/16 一致 | 16/16 一致 | 一致 |
| AICode，含独立控制面与真实合成推理 | 15/15 一致 | 15/15 一致 | 一致 |

31 条包括 OAuth、控制面和推理；每条路由各包含 1 次实际原版合成推理，不能将其
表述为 31 次推理。没有产生推理请求的试运行不计入成功结果。

请求回放经生产 `wire.Client.do` 与 `wire.NewTransport`，使用相同的已解码传输
输入。Header 顺序、大小写和 wire body 不做归一化；它检验传输输入相同时的结果，
不代表外部 agent 的提示词、工具或调度与原版完整 agent 一样。
完整逐请求比较和输入 hash 见
[1.5.31 传输证据](../internal/wire/testdata/transport-parity-1.5.31.json)。

本轮普通路径仍为 HTTP/1.1，没有协商 h2；请求 Gzip 继续使用
`gzip.DefaultCompression`（`-1`，Go 内部 level 6），并受阈值/收益条件控制。

| 新版原版 Gzip 场景 | JSON bytes → wire bytes |
|---|---|
| 无环境覆盖、空远端 flags | 21,370 → 21,370，不压缩 |
| 无环境覆盖、`listExperiments` 下发阈值 1 | 21,370 → 7,833 |
| CCPA 显式阈值 1 | 21,371 → 7,832，与网关字节一致 |
| AICode 显式阈值 1 | 25,705 → 7,944，与网关字节一致 |

这重新验证了 CCPA `listExperiments`、初始阈值和远端开启压缩路径。
1.5.30 已覆盖的远端热更新、错误重试和 scope 分支仍保留为
回归证据，没有仅通过更新标签把它们声称成全部重新实测的 1.5.31 分支。

## TLS 构建与指纹边界

原版运行时从 `+747bcf6f41` 更新为 `+8b66a5f510`。本轮同步更新 native 构建脚本的
公共 Go commit、源码归档 SHA-256 和 CI cache key，保留标准 Go TLS 实现、
`boringcrypto` 和 Go 1.28 默认值，没有加入自定义 ClientHello 仿造层。

新编译器实际构建后，`TestNativeTLSProfile` 从本地 socket 捕获网关真正发出的
ClientHello。新原版捕获和网关回放均通过稳定字段比较；新版原版在该场景下的
稳定字段也与历史 fixture 相同，因此无需为了版本变化改写 fixture 内容。

比较覆盖 cipher suite 与 extension 顺序、supported versions/groups、签名算法、
ALPN、key-share 类型/长度、session ID 长度和 ECH GREASE 的稳定结构。现有摘要
规则排除 random、session ID 内容、key material、GREASE config ID/payload，
以及 GREASE AEAD 的随机选择；这些随机内容不能要求逐连接相等。

这一结论针对 Linux/amd64 的所测普通握手和请求。普通稳定 Go 构建继续使用自身
TLS 栈，不具有 native profile 一致性保证；也不由本轮结果推断 TCP/时序、所有
会话恢复分支、任意代理改写、企业全流程或服务端身份判断相同。

## 验证结果

| 验证 | 结果 |
|---|---|
| 官方发行物双重摘要校验 | 通过 |
| Descriptor `--check` 重提取及完整 import/provenance gate | 通过 |
| `go test -race -count=1 ./...`，Go 1.27.5 | 全包通过 |
| `go vet ./...` | 通过 |
| `scripts/build-native.sh test`，新公共 Go 修订 | 全包通过，包含实际 emitted ClientHello 检查 |
| `scripts/build-native.sh build` 与版本命令 | 通过，报告 CLI 1.5.31，GOAMD64=v1 |
| 标准 Go 交叉构建 | Linux、macOS、Windows 的 amd64/arm64 六个目标全部通过 |
| Published SDK 回放 | OpenAI 7.72.0、Pi 1.9.1、OpenCode 2.5.1；basic、signed interleaved、unsigned interleaved 九组通过 |
| SDK 配置检查 | 22 次 provider 请求通过 |
| 新图像 detail、metadata oneof、模型默认值、SSE 中断回归 | 通过 |

SSE 检查确认当前实现已先提交完整帧，再返回底层连接错误，未完成的尾帧不会被
当成完整 JSON 解码；无需为此次上游修复重写流解析器。

上述为本地验证。分支本身不会更新 GHCR `latest`；只有合入 `main` 并通过现有 CI
测试、native profile 和容器验证后，发布任务才更新镜像标签。
