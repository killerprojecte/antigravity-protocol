# Antigravity CLI 1.5.32：协议与兼容性更新

核验日期：2026-12-17（Asia/Singapore）。基线为 Google 官方 Linux/amd64
1.5.32 发行物；1.5.31 及更早的证据保留原版本标签。

## 版本与来源

[官方发行页](https://github.com/google-antigravity/antigravity-cli/releases/tag/1.5.32)
发布时间为 2026-12-16 06:48:42 UTC，即 UTC+8 的 14:48:42。
下载归档同时匹配官方 updater manifest 的 SHA-512 和 GitHub asset 的 SHA-256。

| 项目 | 本轮固定值 |
|---|---|
| CLI 版本 | `1.5.32` |
| 应用 UA BuildCL | `1045645575` |
| 原版运行时 | `go1.28-20261211-RC00 cl/1042562424 +8b66a5f510` |
| 网关 native 公共 Go 修订 | `8b66a5f5102d116d51deb9fcf0619e908ec192ac`，与 1.5.31 相同 |
| 原版可执行文件 SHA-256 | `810cd92324540c2299b72c291ff4fb10c2f688aa7cfbd4291be5ec030aec41a0` |
| 发行归档 SHA-256 | `e27ebe5049e0dd31d5d7340ac02375e15cacc892e879050343ad2446ffb35a5b` |
| Descriptor SHA-256 | `58ad8374ff633e96a72731210b5d3ca00f526a03cfd686e423fbd42c36657db8` |

完整来源和原始构建信息见 [发行物证据](evidence/official-release-1.5.32.json)。
应用 BuildCL 和运行时编译 CL 是不同字段。运行时未变，因此无需更换已校验的
Go 源码 pin、归档摘要或 CI cache key；标准 TLS 实现与证书校验保持原样。

## 协议范围

重新提取相同 14 个显式 roots 的完整递归依赖闭包，全部来自同一官方二进制：
178 个文件、1,999,984 bytes；与 1.5.31 相比 160 个文件逐字节相同、18 个变化。
没有手写字段、空占位 message 或加载旧 bundle 的 fallback。

CCPA/AICode inference 与 AICode management descriptor 原始字节未变。既有
字段形状和 RPC 签名没有变化。结构差异包括新增 55 / 删除 2 个 message，既有
message 新增 63 / 删除 3 个字段，新增 14 / 删除 2 个 enum，以及新增 9 个 RPC。

| 变化 | 网关处理 |
|---|---|
| `FetchAvailableModelsResponse.modelModes` 字段 19、`modelUpgrades` 字段 20 | 使用真实 repeated message 定义编解码并保留；不由元数据存在推导自动迁移用户模型或放宽会话绑定。 |
| local/remote agent follower、pairing、session 等 RPC | 纳入完整 descriptor 闭包；不增加未实现的网关端点。 |
| Interaction 媒体流、音频 timing、generation config；Task TTL；orchestrator 元数据 | 纳入原始定义；不改变当前 Responses 的能力范围。 |
| 内部 workspace-turbo、proposal-verifier 字段删除 | 当前推理路径未使用，无需补造兼容字段。 |

来源、逐文件定位和结构差异见 [schema 说明](../internal/wire/schema/README.md)、
[provenance](../internal/wire/schema/antigravity-1.5.32-provenance.json) 与
[diff](../internal/wire/schema/antigravity-1.5.32-diff.json)。
UploadMedia、LookupMedia、语音和 remote-agent 定义的存在不代表这些功能已成为
网关产品能力。模型族默认 effort 的 1.5.31 逻辑继续保留，没有修改旧会话的
模型、签名或工具 lineage 校验。

## JSON Schema 与额度错误

本轮发布说明及原版静态函数确认了 tuple、boolean schema 和 `required` 处理。
函数定位、机器码摘要与可核实分支见
[静态行为证据](evidence/native-schema-normalization-1.5.32.json)。

- 工具参数与结构化输出共用规范化入口。无显式 dialect/资源/引用且没有混用
  tuple 形式的 schema，将数组形式 `items` 转为 `prefixItems`，把存在的
  `additionalItems` 原值转为 `items`；`false`、子 schema 和缺省开放尾项均保留。
- `required` 按首次出现顺序去重字符串；非字符串项原样保留，交给后续验证。
- 顶层 `true` / `false` 继续经 JSON Schema 字段发送。tuple 也走该字段，因为
  AICode 的较小 `Schema` message 不含 `prefixItems`，不能把 CCPA 的字段直接
  填入 AICode。两条路由均通过完整 Responses→wire 编码回归。
- 只遍历 schema 位置；`default`、`examples`、`enum`、`const` 等用户数据不会被
  当成 schema 改写；调用方对象不被修改。

原版的 tuple 节点转换本身不处理 dialect 和引用重写。网关继续遵守已有无损
映射约定：有 `$schema`、资源 ID、引用，或混用两种 tuple 形式时，不擅自迁移
tuple 关键字，交给 JSON Schema fallback。这个边界是网关的语义保护，不声称
原版实现了完整的 JSON Schema dialect 迁移。

`third-party quota reached` 现在也终止已有 checkpoint 的恢复重试，即使上游
遗漏 status/code，且仅有 message 的 SSE 错误被解析为 502。比较不区分大小写。
上游 status、code、message 仍原样传给调用方；普通瞬时错误继续可恢复。初始错误
原本即直接返回，不新增外层重试或账号轮换。

## User-Agent 与传输核验

Linux/amd64 consumer 版本标识为：

```text
antigravity/cli/1.5.32 (aidev_client; os_type=linux; arch=amd64; cl=1045645575; auth_method=consumer)
```

仍按实际构建目标 OS/architecture 和选择的认证方式生成；OAuth token/userinfo
保持独立的 `Go-http-client/1.1`。版本命令、health、管理状态和 panel 共用版本常量。
不无条件附加只属于原版持久 telemetry/enterprise/context 状态的条件 UA 标志。

本地执行环境禁止创建网络 namespace，因此没有放宽现有隔离检查来运行原版。
新增可复用的 `scripts/parity/audit.py`，由 Ubuntu 22.04 的 `native-profile` CI
在仅回环网络和隔离文件系统中执行固定官方发行物，再通过生产传输回放：

1. 先校验归档 SHA-512 和可执行文件 SHA-256。
2. CCPA/AICode 各必须实际发出一次合成推理，正常退出且最终 `result` 为 `SUCCESS`、答复为 `FIXTURE_OK`。
3. 实际覆盖 token/userinfo、控制面、推理 UA、HTTP/1.1 和 gzip。
4. 比较原始有序 HTTP headers、wire body 和稳定 TLS ClientHello 字段；空捕获
   或没有推理输出不计为成功。
5. 新观测还必须匹配 native 构建的既有 TLS reference fixture。

在受限 CPU 的 Linux 回环中，原版 AICode 偶尔在用户输入后退出 0，报告 `SUCCESS`，
但未发出推理请求、答复为空、总用量为零，并警告 `run ended with no output and no recorded error`。
仅在这些条件同时满足时，审计会在全新隔离目录中重启一次，报告用 `capture_attempts` 记录次数。
第二次仍为空、路由错误、推理次数异常或已发送推理但结果不符均失败。只有通过检查的捕获进入回放。

原始请求和完整原版提示词仅留在临时目录，结束即清理。CI 仅上传 hash、长度、
路径、header 名称、构建元数据及稳定 TLS 字段。相同输入的传输回放不能推导
外部 agent 的提示词、工具、调度或完整行为与原版相同。

### 实测结果与核验状态

[CI 第 166 次运行](https://github.com/killerprojecte/antigravity-protocol/actions/runs/50012241569)
的 `native-profile` 已完成本轮原版捕获与生产传输回放：

| 路由 | 有序原始 HTTP headers | Wire body | 合成推理完成 | 稳定 ClientHello |
|---|---:|---:|---:|---|
| CCPA | 15/15 一致 | 15/15 一致 | 1 次 | 一致 |
| AICode | 15/15 一致 | 15/15 一致 | 1 次 | 一致 |

30 条请求包括 OAuth、控制面和推理，不是 30 次推理。两条路由实际观测到
HTTP/1.1、TLS 1.3 和上述新版应用 UA，token/userinfo UA 仍为 `Go-http-client/1.1`。
显式压缩阈值 1 的 CCPA 推理为 21,370 → 7,830 bytes，AICode 为
25,706 → 7,945 bytes，生产传输回放的 gzip 字节完全一致。压缩级别继续使用
Go `gzip.DefaultCompression`（内部 level 6）。本轮未重新覆盖所有远端配置分支。

完整逐请求摘要、辅助二进制与 harness hash、CI 来源、排除项保存在
[1.5.32 传输证据](../internal/wire/testdata/transport-parity-1.5.32.json)；
新版实际 UA 观测见 [UA 证据](../internal/wire/testdata/native-user-agent-1.5.32.json)。
新原版和回放握手均匹配已有 native TLS fixture，未为版本号变化修改指纹内容。

官方发行物双重摘要、descriptor `--check`、新增 schema/tuple/boolean/额度回归、
Go 1.27.5 全包 `go test -race -count=1 ./...` 与 `go vet ./...`、固定 native
编译器全包测试及实际 emitted ClientHello gate 均已在本地通过。
发布前仍须最终提交通过测试、SDK、native/原版通讯与容器 CI 门禁。
历史 1.5.31 测量没有被重标为新版本结果。

稳定 TLS 比较排除 random、临时公钥、session ID 内容及 GREASE 随机材料。
普通 Go 构建不继承 native profile 一致性声明；本轮不证明所有会话恢复、代理
改写、TCP/时序、企业流程或 Google 服务端身份判断相同。

## 流式时序

补充实测使用同一份已校验的 Linux/amd64 1.5.32，Ubuntu WSL2、`unshare -Urn` 与
bubblewrap，仅开放回环。`--print`、`gemini-3-pro-high`、`stream-json`，合成
consumer 身份，`USE_AICODE` 分别为 `false` / `true`。下表每格是一轮独立进程，
以第一次 `streamGenerateContent` 到达测试服务的时刻为零点；8 轮均退出 0 并输出
`FIXTURE_OK`。注释间隔是模拟服务施加的输入，不是原版发送周期。

| 模拟服务行为 | CCPA 实测（秒） | AICode 实测（秒） |
|---|---|---|
| 响应头后每 15 秒写一次 `: keep-alive`，共 8 次，再等 5 秒发结果 | 125.005 完成，1 次推理 | 125.005 完成，1 次推理 |
| 响应头延迟 315 秒 | 300.005 见 `fetchUserInfo`，304.014 第二次推理 | 300.006 见 `fetchUserInfo`，304.018 第二次推理 |
| 第 4 秒发一条注释，之后静默 315 秒 | 304.019 见 `fetchUserInfo`，308.029 第二次推理 | 304.018 见 `fetchUserInfo`，308.027 第二次推理 |
| 第 160 秒发一条注释，再等 150 秒发结果 | 310.005 完成，1 次推理 | 310.004 完成，1 次推理 |

两种超时场景的第二次推理均立即返回成功。`fetchUserInfo` 是可观测的后续请求，
不是计时器触发的精确时刻；成功行记录最后一次写入。等待期间只看到约每 60 秒一次的
`listExperiments`，没有额外的推理心跳 RPC。以 310 秒场景为例，两路各有 5 次轮询，
`fetchAvailableModels` 在结果返回后才再次出现。启动时还有额度、身份、许可、管理和
轨迹相关请求，不能当成周期心跳。此结论限于上述 `--print` 路径，不覆盖远程代理或交互界面。

原版 ELF 的 Go 函数表与调用点也给出相同边界：

- `newCCPAHTTPTransport` (`0xbe503c7`) 和 `openSSEStreamLeg` (`0xbe9409c`)
  从同一地址 `0x11f9f300` 读取 `300000000000` ns。`ccpahttp.New` 在参数为零时的
  600 秒备用值不适用于此次调用。
- `sendStreamRequestWithIdleTimeout` 两个实现分别在 `0xb638c03` / `0xbec7034`
  启动 `AfterFunc`，在 HTTP `do` 返回时停止。`idleTimeoutReadCloser.Read` 分别在
  `0xb638680` / `0xbe92e3a` 重置计时器，在 `0xb638734` / `0xbe92ed8` 停表。
  `MendelStateCache.pollLoop` 在 `0xb058e31` 先创建 ticker，随后立即执行首轮配置读取。

网关按每段推理分别计时，收到注释也重置读取时限，不生成输出或使用量。下游 15 秒保活
只写当前连接，不进入可重放事件。无 checkpoint 时，原版约 4 秒后的整轮重试仍由外部
agent 负责；网关不会在其下再重放一次。详见[恢复边界](PROTOCOL.md#流工具与签名)。

复现时按 [隔离捕获流程](TRANSPORT_PARITY.md#reproduce-the-originalreplay-experiment)
使用 1.5.32，去掉示例的 `--expired` 与 Gzip 覆盖，设置 `--timeout 336`。
在 `--fixture-response` 的 `__wire_sequence__` 中，首项用
`sleep_before_response` 延迟响应头，或用 `chunks` 数组逐块写入（`delay` 为相对上一块或
响应头的秒数，`raw` 为包含 SSE 分隔符的文本）。例如先发 `{"delay":160,"raw":": keep-alive\r\n\r\n"}`，
再以 `delay: 150` 发 `data:` 结果。按路由使用 CCPA `response` 外层或 AICode 平铺结果，
AICode 另提供 `fetchLicenses` 合成许可；第二项始终立即返回有效结果。`time_ns` 和
`chunk_times_ns` 共用单调时钟。原始请求仅在临时目录中处理。

## 其他发布项的边界

官方的媒体 artifact 存储、24 MiB newest-first 降级、模型切换附件保留属于原版
agent 的本地历史和文件执行器。网关继续处理调用方明确给出的媒体输入，不擅自
读取调用方路径或把其附件替换成文字描述。原版 MCP、MDM、Remote Control、ADC
的修复也不扩展本项目现有接口。默认 GCP/BAIC/Vertex 推理仍明确报不支持，不能
将 consumer 模拟核验扩大为完整 enterprise 支持。

`latest` 只在合入 `main` 且测试、SDK、native/原版通讯、容器门禁均成功后发布；
发布任务复用已验证的同一镜像，并检查匿名 digest/tag 拉取一致性。
