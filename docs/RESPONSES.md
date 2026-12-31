# Responses compatibility

The default `prompt_bridge` uses a lightweight base in `systemInstruction` and
moves caller instructions into one leading native user content. Explicitly
select legacy passthrough with `--prompt-bridge=false` to keep caller instructions
in `systemInstruction`. Both modes preserve Responses inputs/outputs, function
tools and opaque reasoning; see
[prompt compatibility](PROMPT_COMPATIBILITY.md) for priority and history rules.

The gateway's input is the OpenAI Responses API. OpenAI Chat Completions and
WebSocket endpoints are not exposed. Select an actual Responses provider in your
client; generated Pi/OpenCode configurations do this explicitly.

## Request mapping

| Responses field/item | Native behavior |
|---|---|
| `model` | Selectable account catalog model/family; resolves actual native model metadata. Deprecated aliases are an explicit gateway extension |
| string `input` | One user text content |
| message `input` | user/assistant contents; assistant becomes native `model` |
| system/developer input | Default: leading caller-instructions content; legacy passthrough: `systemInstruction`; persisted in response chains |
| top-level `instructions` | Prepended to current caller instructions in the selected layout; not inherited by `previous_response_id` |
| `function_call` | Native functionCall, original ID/name/JSON arguments |
| `function_call_output` | Native functionResponse under role `model`; requires matching call history |
| reasoning `encrypted_content` | Account/model-bound native turn restoration and deduplication |
| `item_reference` | Resolve a retained output/input item in the same account/model context |
| function tools | Native functionDeclarations; lossless schema mapping |
| `web_search`, `web_search_preview` | Hosted search; returns `web_search_call` rather than a client function |
| complex JSON Schema | `parametersJsonSchema` if the native Schema type cannot represent it losslessly |
| `tool_choice: required` | Native ANY |
| named function choice | ANY plus allowedFunctionNames |
| `tool_choice: none` | Native NONE |
| `tool_choice: auto` | Omit `toolConfig`, matching the original CLI's ordinary agent requests |
| omitted tool choice | Keep native omission |
| `reasoning.effort` | Selects an available native catalog variant; native flat models do not automatically allow effort controls |
| `max_output_tokens` | Native maxOutputTokens |
| `temperature`, `top_p` | Explicit native sampling override; omitted by default |
| `text.format` | Native MIME/Schema/JSON Schema format when representable |
| image/file/audio input | Native inlineData/fileData; data URLs validated; remote references forwarded |
| `prompt_cache_key` | Accept and echo the caller's cache-affinity hint; never use it as conversation/session identity or synthesize native cache controls/TTL |
| `metadata` | Retained in Responses; `agp_*` entries can supply gateway session/subagent identity |
| `user`, `safety_identifier` | Retained in Responses as client annotations; no native inference control |
| `previous_response_id` | Restore persisted native history and input system/developer parts |
| `store: false` | No response/transcript persistence; bounded encrypted tool metadata remains |
| `background: true` | Gateway task continues after HTTP disconnect; requires storage |

### Automatic and explicit tool selection

Omitted tool choice and explicit `"auto"` both leave `toolConfig` absent on
CCPA and AICode. The original CLI 1.5.30 captures cover 15 inference requests
across normal messages, tool-result continuations, interleaved output and
subagent/fork flows. Every captured request has function declarations and no
`toolConfig`; the gateway must not inject `VALIDATED`, `AUTO`, or an empty
`functionCallingConfig` into this default path. The sanitized presence and
request-hash evidence is in
[`native-tool-choice-1.5.30.json`](../internal/wire/testdata/native-tool-choice-1.5.30.json).
These observations establish the ordinary captured path, not every internal
CLI mode or backend default.

Explicit Responses controls remain effective: `"required"` maps to `ANY`,
`"none"` maps to `NONE`, and a named function maps to `ANY` with
`allowedFunctionNames`. These are caller-requested protocol mappings, not a
claim that the ordinary CLI always emits those configurations. A named
function must be declared. With no functions, the scalar tool-choice defaults
are omitted because there is nothing to select.

### Web search with functions

For harnesses that send client functions but omit hosted search, the gateway
adds `search_web` to the model's function declarations when the account has
an enabled search model and `tool_choice` is `auto` or omitted. It skips this
addition if the client defines `search_web` or `web_search`. Requests without
functions and requests that constrain tool selection do not get implicit search.
The harness's local registry and the Responses `tools` echo stay unchanged.

When a request explicitly includes both search and client functions, the agent
also sees only function declarations. The gateway executes `search_web` internally and uses a
unique name if the client already defines it. Only the separate non-streaming
`generateContent` request carries `googleSearch`. The gateway then sends the
search summary back as a `functionResponse`. Client functions still require a
client-supplied `function_call_output`. Search alone keeps the direct
`googleSearch` path.

[Six isolated CLI 1.6.5 requests](../internal/wire/testdata/native-web-search-1.6.5.json)
show that both routes omit `toolConfig` throughout an automatic search. When
`domain` is set, the search query includes `site:<domain>` but the summary
returned to the agent quotes the original query without that suffix. CCPA
has `includeServerSideToolInvocations` (field 4), but AICode does not. Neither
route needs that flag when built-ins and functions are sent separately.

Mixed-mode searches require a model advertised in `webSearchModelIds`. A
response can run up to eight hosted searches and includes usage from the
search and agent requests. A search satisfies `tool_choice: required`; the
follow-up agent request can answer normally.

### Native thinking variants

`GET /v1/models` groups the discovered variants into `gemini-4-hydrogen` and
`gemini-4-hydrogen-tiered`. `reasoning.effort` must name an available native
variant: standard Hydrogen advertises `low`, `medium`, `high`, `xhigh`; the
supplied tiered catalog advertises only `high`, `xhigh`. Missing variants and
unsupported values (`none`, `minimal`, `max`, `extra_high`, `auto`) return a
field-specific 400; they are never silently mapped to another effort.

When effort is omitted, the CLI behavior introduced in 1.5.31 first uses the requested family's available
`groupedModels[family].defaultThinkingSuffix`, trimmed and lowercased. It then
considers the effective global default when that default belongs to the same
family, followed by `medium` and the first available effort in `none`, `low`,
`medium`, `high`, `xhigh`, `max` order. Discovery derives the global default from
`defaultAgentModelId` and `agentModelSorts`; the latter also controls which
enabled models the CLI can select. Missing, invalid or disabled family defaults
do not override an available global default. Static custom lists lack native global sorting/default
metadata and use an explicitly documented adapter default. Missing metadata
is not evidence that all native catalogs default to high.

If this changes the selected native variant for an existing conversation that
omitted effort, keep its previous effort/variant explicitly or start a new
conversation. Stored response chains and reasoning capsules remain bound to
their original model; the upgrade does not relax those replay checks.

Native variant IDs and their deprecated aliases remain accepted as explicit
model selections without adding separate public catalog rows. A conflicting
`reasoning.effort` is rejected. CCPA preserves the selected catalog level,
including numeric `100` for XHigh; it does not convert `100` to `7` or omit
the level. AICode applies its separate native schema conversion.

Grouping follows the original generic suffix parser and compatibility names,
not only the Hydrogen example. `supportsThinking` alone does not make a model
adjustable: the native CLI rejects all explicit efforts for the audited flat
`gemini-3-flash`. Client configurations offer only established controls. The
generic scalar override is retained only for explicitly supplied custom models
without native catalog metadata; it is not a native selector compatibility claim.

Responses keep the caller's public `model`, while encrypted reasoning, stored
response chains and cached tools bind to the resolved native variant. Reuse
the same variant for signed history; changing it requires a new context.
Legacy Hydrogen state created before this binding fix also requires a new
context because it did not record which variant produced the signatures.
See [original CLI and Sub2API comparison](THINKING_COMPATIBILITY.md) for captured
requests, exact scope and the distinction from generic reasoning overrides.

Remote media URLs are passed to the native provider. The gateway does not fetch
arbitrary user URLs or upload files to Google. Provider support and access to a
given reference remain provider decisions. OpenAI `file_id` objects without file
data/URL cannot be resolved against an OpenAI file service by this gateway.

### Unmapped optional parameters

Optional parameters without an implemented mapping are silently discarded.
This includes unknown top-level fields such as `client_metadata` and
`frequency_penalty`, as well as `conversation`, `parallel_tool_calls`,
`truncation`, `service_tier`, `prompt_cache_retention`, `include`, and
`stream_options`. These options do not change native inference or provide
automatic truncation, provider cache retention, or OpenAI conversation storage.
Use `previous_response_id` for gateway-managed conversation history.

Within `reasoning`, only `effort` is mapped; `summary` and other preferences are
ignored. Within `text`, `format` is mapped while `verbosity` and other unmapped
options are ignored. Function declarations map `type`, `name`, `description`,
and `parameters`; the unmapped `strict` flag and unknown declaration annotations
are discarded. JSON Schema constraints inside `parameters` or `text.format`
remain intact through native Schema or the lossless JSON Schema fallback.

Responses report the effective defaults `parallel_tool_calls: true`,
`truncation: "disabled"`, and `service_tier: "default"`. Discarded options are
not echoed as effective controls. Gateway-supported fields such as
`prompt_cache_key`, `metadata`, `user`, and `safety_identifier` retain the
behavior described above.

Implemented fields still receive type, range, native thinking-variant, and
output-format validation. Required message and tool structure, function
arguments, media references, and signed conversation state remain validated.
Hosted tool kinds without a mapping are ignored.

## Streaming

Downstream events contain `type` and monotonic `sequence_number`. Supported event
families include:

- `response.created`, `response.in_progress`.
- `response.output_item.added`, `response.output_item.done`.
- `response.content_part.added`, `response.content_part.done`.
- `response.output_text.delta`, `response.output_text.done`.
- `response.reasoning_summary_part.added/done` and reasoning summary text deltas.
- `response.function_call_arguments.delta`, `response.function_call_arguments.done`.
- `response.web_search_call.in_progress`, `.searching`, `.completed`.
- `response.completed`, `response.incomplete`, `response.failed`.

Function IDs remain the native IDs. Arguments use JSON object encoding with
incremental fragments when native partialArgs are present. A malformed/incomplete
argument stream fails the response instead of completing an executable function.
The completed response carries the same output items as a unary request.
If the provider omits a function ID, the gateway fills a lowercase UUID v4,
matching both audited native routes; the same ID is retained in call_id and the
subsequent native functionResponse. Responses output-item IDs remain separate.

`usage.input_tokens_details.cached_tokens` is part of input_tokens, and
`usage.output_tokens_details.reasoning_tokens` is part of output_tokens. This is
why Pi may show non-cached input separately from the Responses input total.

The terminal event is sent after response state is committed, so a client can
immediately make the next `previous_response_id` request. Failure events retain
an explicit error. An upstream idle timeout or request deadline returns HTTP 504
with `upstream_timeout` before streaming, or `response.failed` with the same
error code after SSE opens. A client disconnect aborts foreground inference.

Explicit background cancellation emits `response.cancelled` (a gateway extension)
with `status: cancelled` and `error: null`. Live streams and retained replays
with `starting_after` receive the same terminal event.

## Session boundaries

For full-transcript clients, keep reasoning output items and their
encrypted_content together with visible text and function items. Items carrying
an original output item ID must retain their visible content. Remove the entire
old signed turn and establish a fresh model context when intentionally editing it.

Some clients rebuild completed tool calls by `call_id` alone, renaming fields or
adding resolved arguments. When a call has a unique matching result in the same
turn, its name is unchanged and all shared argument keys retain their values,
the gateway can replay the original native call intact. If the client supplied
new keys, its argument object travels separately as `client_arguments` in the
native tool result. It is client data, not signed model output. Changing a value
under the same key or only removing keys is still rejected for signed calls.

Stored chains and signed native turns stay on the same resolved native model,
including the exact effort variant. Google
signatures are not reusable across models/accounts. Current Pi and OpenCode
provider behavior has been exercised with real published packages; their ordinary
same-model replay preserves the necessary state.

`store: false` reasoning envelopes depend on the gateway key file. If the gateway
state directory is lost, old envelopes cannot be decoded. A response expired by
TTL/capacity is no longer available through previous_response_id or item_reference.
Use client-side compaction to start a fresh transcript when necessary; the gateway
does not silently summarize or truncate context.

## Explicit extensions

`X-Agp-Account` chooses a logged-in account. `X-Agp-Session-ID` and `metadata.agp_*`
carry external session/parent/root information; see [PROTOCOL.md](PROTOCOL.md).
Those values are gateway extensions. They are translated into native identity
fields/labels and are not forwarded as invented Google request headers.

The dashboard's `/admin/*` mutation routes require `X-Agp-Admin: 1` in addition to
authentication. The same-origin dashboard sends the gateway key as a Bearer
credential once to `POST /admin/session`. It keeps only an HttpOnly, SameSite=Strict
management cookie, valid for seven days. `GET /admin/session` checks the login;
`DELETE /admin/session` revokes it. The cookie cannot authorize `/v1` requests.
Existing API clients can continue to send Bearer credentials directly.
