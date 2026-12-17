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
2. CCPA/AICode 各必须实际发出一次合成推理，正常退出并得到 `FIXTURE_OK`。
3. 实际覆盖 token/userinfo、控制面、推理 UA、HTTP/1.1 和 gzip。
4. 比较原始有序 HTTP headers、wire body 和稳定 TLS ClientHello 字段；空捕获
   或没有推理输出不计为成功。
5. 新观测还必须匹配 native 构建的既有 TLS reference fixture。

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

## 其他发布项的边界

官方的媒体 artifact 存储、24 MiB newest-first 降级、模型切换附件保留属于原版
agent 的本地历史和文件执行器。网关继续处理调用方明确给出的媒体输入，不擅自
读取调用方路径或把其附件替换成文字描述。原版 MCP、MDM、Remote Control、ADC
的修复也不扩展本项目现有接口。默认 GCP/BAIC/Vertex 推理仍明确报不支持，不能
将 consumer 模拟核验扩大为完整 enterprise 支持。

`latest` 只在合入 `main` 且测试、SDK、native/原版通讯、容器门禁均成功后发布；
发布任务复用已验证的同一镜像，并检查匿名 digest/tag 拉取一致性。
