# 基础提示词桥接与旧版直传模式

默认 `native-base` 模式使用精简的基础 system 提示，识别第三方 agent 的已知静态
指令段，按相同含义重新表述后注入首条 user 消息。不会再注入 `<caller_harness>`、
客户端身份说明或另一套通用工作流。工具、编排和 Responses 输出继续使用现有实现。
旧版 `passthrough`
模式保持原有行为：将调用方 `instructions` 和 input 中的 system/developer 指令
转换成 Google 的 `systemInstruction`，现在需要通过 `--prompt-bridge=false` 等
配置手动启用。

这是适配后的基础提示模式，不是原版完整 system prompt 的复制，也不证明 Google
无法区分客户端。协议/SDK 测试能验证文本、工具和签名往返，不能证明真实模型的任务
成功率或指令遵守率提高。

## 原版提示词的核验

针对 1.5.28 Linux x64，核验覆盖 9 个捕获场景中的 18 次原版推理请求。基础 CLI
实测 system text 为 8,351 UTF-8 字节，包含 identity、artifacts、guidelines、
communication_style、slash_commands、messaging、cli_overrides 和 user_information。
这些内容由客户端组装并通过 systemInstruction 发送。

| 捕获模式 | system text 字节数 | 工具数 | 主要差异 |
|---|---:|---:|---|
| 基础 CLI | 8,351 | 10 | 基础章节和实际运行环境 |
| 开启 subagent 的父代理 | 10,105 | 13 | 子代理与消息协作规则 |
| self 子代理 | 10,856 | 13 | 子代理提醒、独立上下文 |
| Planning | 11,971 | 11 | 规划协议和退出计划工具 |
| Execution | 10,690 | 11 | 执行协议和进入计划工具 |

四个相关 section 的 ShouldInclude 方法在样本中返回 true，但模板、实验、agent
类型及自定义覆盖仍能影响实际结果。它不是服务端强制注入的证据；服务端是否另有
隐藏指令，未在本地实验中观察到。

章节哈希、长度、工具名、消息标签、原始捕获哈希和静态符号位置见
[native-prompt-inventory.json](../internal/wire/testdata/native-prompt-inventory.json)。
该文件不含完整原版提示词、用户文本或凭据。

## 基础提示的选择

| 内容 | 处理 | 原因 |
|---|---|---|
| identity 首句 | 保留原版短句 | 只有基础身份，不含工具或 USER_REQUEST 契约 |
| 简洁表达、必要澄清 | 精简重述 | 调用方仍决定语言、长度和格式 |
| 文件和符号链接规则 | 不固定注入 | 交给客户端界面决定 |
| artifacts、slash commands、messaging | 不加入 | 依赖原版目录、UI 或运行时 |
| 计划、子代理、后台任务规则 | 不加入 | 本模式不接管第三方编排器 |
| OS、cwd、workspace、conversation、artifact 路径 | 不注入原版或网关值 | 保留客户端提供的真实环境 |
| USER_REQUEST / SYSTEM_MESSAGE 包装 | 不套用 | 保留客户端消息组织，避免误包工具结果 |
| 调用方指令投影 | 已知静态段等义重述 | 实际工具、项目、权限和输出约束仍来自原指令 |

基础 system 在 [profile.go](../internal/promptprofile/profile.go)，重构规则在
[templates.go](../internal/promptprofile/templates.go)。已确认的身份和静态规则使用独立措辞
重新表达，保留原规则的条件、禁止项和例外，不用行为摘要代替整份指令。不会为某个
客户端额外添加它没有发送的计划、工具或子代理规则。

只在已识别的身份/静态段中去除产品自称。工具名、命令、路径、项目文件名、协议标签、
模型声明和动态上下文保留；不会对所有消息做品牌词全局替换。这不是隐藏调用来源或
改变服务端权限的机制。

## 静态行为模板

桥接默认使用 `auto`，无需增加请求头。网关先根据 `User-Agent` 开头的产品名和
`Originator` 选择历史兼容配置；没有产品信号时，检查 `instructions` 与
system/developer 文本开头的身份。没有新信号的续轮沿用已验证的历史绑定，新会话
使用 `generic`。识别不扫描普通用户输入、助手回复或工具结果，也不授予任何权限。

**选择 profile 不等于匹配到了原模板。** 所有 profile 使用相同的精简 system。
只有实际指令文本匹配到身份或已知静态段，才会重构首条 user 中的相应内容；请求头
不会让网关凭空添加或删除工作流。原始请求和持久化的 system/developer 指令仍保留
原文，每轮只变换发送副本。

| `profile` | 已核验的来源与模板族 |
|---|---|
| `opencode` | v2.6.0 通用与模型优化模板，以及 1.14.41 运行时捕获中的已核实静态正文 |
| `codex` | rust-v0.178.0 默认模型正文、persistent 独立模板、fallback，以及旧 GPT-5 系列 |
| `claude-code` | 2.1.351 发布物身份字面文本、2.1.0 JS 静态规则，以及 2.1.263 运行时捕获中的已核实静态正文 |
| `pi` | v1.10.0 与 1.0.0 捕获中的 preamble、rules、docs；project_context、skills、model、cwd 保留 |
| `ohmypi` | v19.7.1 身份与条件模板内可核实的静态段，用户 Personality 与动态工具内容保留 |
| `deepseek-harness` | dsh-v0.3.0-rc.4 固定身份，以及 0.1.0-rc.6 捕获中已核实的工具使用正文；未知插件贡献保留 |
| `auto` 或省略 | 自动识别；没有新信号时继承已验证的会话 profile |
| `generic` | 固定通用历史绑定；仍按实际指令文本识别和重构已知段 |
| `client` | 每轮通过 `X-Agp-Harness` 选择历史兼容配置，未知值使用通用配置 |

核验日期为 2026-12-17。Claude Code 最新发布物的字面文本核验不是完整运行时模板
捕获；DeepSeek Harness 尚未确认有正式 stable release，不能把 rc.4 称为稳定版。
具体来源和可复现版本记录在 [templates.go](../internal/promptprofile/templates.go)。

### 升级后的兼容方式

- 不用客户端版本号限制识别。保留已核验旧变体，并匹配稳定的开场身份语法；若新版
  延长身份描述，只改已确认的身份子句，新增限定和正文保留。
- 静态段按完整规则匹配，支持 CRLF 及 text part 拆分。标题后的空行和段落间隔保持
  当前章节，不会使正文规则退回开头。无身份句的已知独立模板按独特完整开头识别，
  不凭通用标题或请求头选择正文规则。
- 重构覆盖已核实的任务推进、工具使用、编辑、沟通、规划等正文要求，而非仅替换
  客户端名称。未识别的新段、用户追加内容、代码引用和项目上下文不裁剪，不用猜测
  的默认值代替。
- 新增规则只需扩展版本化规则库，不必为每个客户端版本新增协议分支。Codex 远端
  模型目录也能改变正文，不能把 CLI 版本当作永久固定模板；全新语义仍需核验后才能
  等义重构，不能保证穷举尚未发布的提示词。

可用 `{"prompt_bridge":{"enabled":true,"profile":"codex"}}` 固定 profile，
非空 `AGP_PROMPT_PROFILE` 覆盖 JSON。固定配置忽略请求中的 profile 选择；配置文件
或环境变量里拼错的名称会导致启动验证失败。关闭桥接时不应用重构。
`/admin/status` 的 `prompt_harness` 显示配置的选择方式；`auto` 和 `client` 模式的
`prompt_profile` 显示通用绑定，每个响应按实际生效的 profile 绑定。

## 实际请求布局

```text
systemInstruction
  精简 base
  可选 system_guardrails

contents[0]，仅存在调用方指令时生成
  <OPERATING_INSTRUCTIONS>
  当前请求 instructions：已知静态段重构，其余保留
  继承的 input system/developer：从保存原文重新投影
  本轮 input system/developer：已知静态段重构，其余保留
  </OPERATING_INSTRUCTIONS>

contents[1...]
  真实用户输入、模型历史、工具调用和结果
```

这是字段布局，不是新的网络协议。text part 顺序保持，只有匹配范围重构；其余内容
的空白、换行和 Unicode 保留。首尾 marker 是独立 text parts，所有 caller 指令
组成一条前置 user content。没有 caller 指令时不生成空前缀。

systemInstruction 内部的 role=user 来自原版 schema，并不使整个字段变成普通
contents 消息。新模式的层级变化发生在调用方指令从 systemInstruction 移入 contents。

下游仍收到标准 Responses 文本、reasoning、function_call、工具结果、usage 和终态。
工具名、参数、schema、call ID、返回值和 opaque 签名不改。客户端无需安装新插件。

## 重要指令与效果

这比同时塞入两套完整 harness 更少引入工具和流程冲突，但**不能保持相同的指令
层级**。base 中的委托说明能减少歧义，不能在接口上把 user content 重新变成 system。

必须保持 system 层级的少量关键约束，可显式配置 `system_guardrails`。它们留在
基础 system 后，不进入 caller 前缀，也不作为网关添加字段回显到 response。模型
输出仍可能提及指令，这不是保密机制。网关不自动分类哪些 caller 指令“重要”。

实际工具权限、审批和文件边界仍由 OpenCode/Pi 执行。该模式不改变它们，也不为
尚未注册的原版工具补造能力。

结构稳定性可由测试验证：前缀不重复、指令不丢、工具/签名往返不变。模型效果则要
使用同一模型、相同任务、相同工具和权限做 A/B。应检查项目规则遵守、参数正确性、
标题/压缩/子代理任务、工具轮数、完成率、token 用量及缓存。本次没有真实 Google
模型 A/B 数据，不声称效果已经提升。

Google 的[系统指令文档](https://cloud.google.com/vertex-ai/generative-ai/docs/learn/prompts/system-instructions)
说明 system instructions 在模型处理普通提示前生效，并适用于整个请求。这里把
caller 指令移入 contents，是有意改变提示结构；委托说明不能保证与原来的 system
层级具有相同效果。

## 历史和绑定

已签名 native assistant turn 保持原样。加密 reasoning capsule 继续保存原始
thought/text/functionCall；工具结果继续按原 call ID 回传。

使用 previous_response_id 时，记录单独保存 profile binding 和合成前缀 SHA-256。
下一轮只有 binding、首条消息结构、完整哈希都匹配，才删除那一个旧合成前缀，再按
本轮指令重建一次。不会通过搜索 marker 删除用户内容。

顶层 instructions 仍只属于当前请求，不因曾进入 contents 就跨轮遗留。input 中
system/developer 按原有规则持久化。合成指令前缀不计入兼容 step；这个计数仍不是
原版内部 trajectory 事件日志的完整重建。

客户端全量回放不会自带这个合成前缀：它从未收到网关新增的前缀，所以每次按客户端
原指令重建。store:false 仍不保存完整输入/历史，保留必要工具回放元数据及 profile
binding；客户端仍应保留 encrypted_content。

Binding 覆盖基础提示版本、生效 profile、静态重构规则、身份语法和 guardrails。
升级本次重构版本后需新开会话，旧绑定不会静默迁移。启停模式、升级 base、切换模板或更改
guardrails 后，旧 response chain、显式网关会话、capsule、item reference 和工具回放不能混用，
会返回 prompt_profile_mismatch，应新开会话。相同配置、相同状态目录和密钥下重启
可以继续会话。没有任何原 ID/opaque 状态的纯文本旧聊天无法识别来源。

Mismatch 在 Generate 之前拒绝；此前模型目录发现仍可能发生控制面请求。

从没有这项功能的旧版升级时，旧会话属于 passthrough。使用新默认应新开会话；
若要继续原会话，显式选择旧模式。缺省值改变不会自动把已保存历史迁移到新提示布局。

## 默认与手动切换

默认配置：

```json
{"prompt_bridge":{"enabled":true}}
```

旧的 passthrough 模式需要手动选择，命令行和环境变量二选一：

```sh
antigravity-protocol serve --prompt-bridge=false
AGP_PROMPT_BRIDGE=false antigravity-protocol serve
```

配置基础提示和需要保留在 system 层级的约束：

```json
{
  "prompt_bridge": {
    "enabled": true,
    "system_guardrails": [
      "Follow the calling application's actual workspace and tool permission boundaries."
    ]
  }
}
```

guardrails 内容是用户自行选择的示例，不会默认注入。配置优先级仍为 defaults <
JSON < environment < CLI。修改后重启。`GET /admin/status` 提供 prompt_mode 和
prompt_profile，不返回 guardrails 原文。

如果其他配置来源关闭了桥接，使用 `--prompt-bridge` 或 `AGP_PROMPT_BRIDGE=true`
恢复新模式。默认 compose 转发显式设置的 host 环境变量；选择旧模式的命令为：

```sh
AGP_PROMPT_BRIDGE=false docker compose up --build -d
```

## 客户端扩展参考

这次无需客户端插件。未来若进一步区分指令来源或适配原版工具，官方入口包括：

- [OpenCode v2 server plugins](https://opencode.ai/docs/build/plugins/server/)：
  context 可访问 system/messages/tools；title、compaction、generate 要分别覆盖。
  新版与 v1 插件不是简单换名兼容。
- [Pi extensions](https://github.com/earendil-works/pi/blob/d5396559b7d8859546346a73a723a20a26112aa8/packages/coding-agent/docs/extensions.md)：
  before_agent_start 提供结构化 systemPromptOptions 与完整提示覆盖接口，使用时
  应保留 selectedTools、contextFiles 和 cwd 等真实上下文。

本次没有加入工具 wrappers、原版子代理调度器、工具改名或完整原版 prompt 导入器。
