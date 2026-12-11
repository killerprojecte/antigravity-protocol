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
| `model` | Account catalog ID or a deprecated alias; resolves canonical model metadata |
| string `input` | One user text content |
| message `input` | user/assistant contents; assistant becomes native `model` |
| system/developer input | Default: leading caller-instructions content; legacy passthrough: `systemInstruction`; persisted in response chains |
| top-level `instructions` | Prepended to current caller instructions in the selected layout; not inherited by `previous_response_id` |
| `function_call` | Native functionCall, original ID/name/JSON arguments |
| `function_call_output` | Native functionResponse under role `model`; requires matching call history |
| reasoning `encrypted_content` | Account/model-bound native turn restoration and deduplication |
| `item_reference` | Resolve a retained output/input item in the same account/model context |
| function tools | Native functionDeclarations; lossless schema mapping |
| complex JSON Schema | `parametersJsonSchema` if the native Schema type cannot represent it losslessly |
| `tool_choice: required` | Native ANY |
| named function choice | ANY plus allowedFunctionNames |
| `tool_choice: none` | Native NONE |
| `tool_choice: auto` | Native Gemini-compatible VALIDATED or other-provider AUTO, then route enum conversion |
| omitted tool choice | Keep native omission |
| `reasoning.effort` | Supported native thinking level/budget mapping |

Hydrogen is exposed as the canonical model ID `gemini-4-hydrogen` (and
`gemini-4-hydrogen-tiered`) rather than separate `-low` / `-medium` / `-high` /
`-xhigh` catalog entries. The requested `reasoning.effort` selects the matching
account-native model variant and enum. `minimal` and `none` use the lowest
available variant; `extra_high` and `max` use `xhigh`. The original native
variant IDs remain internal and are not advertised by `GET /v1/models`.
| `max_output_tokens` | Native maxOutputTokens |
| `temperature`, `top_p` | Explicit native sampling override; omitted by default |
| `text.format` | Native MIME/Schema/JSON Schema format when representable |
| image/file/audio input | Native inlineData/fileData; data URLs validated; remote references forwarded |
| `prompt_cache_key` | Conversation/session identity; no forced provider cache TTL |
| `previous_response_id` | Restore persisted native history and input system/developer parts |
| `store: false` | No response/transcript persistence; bounded encrypted tool metadata remains |
| `background: true` | Gateway task continues after HTTP disconnect; requires storage |

Remote media URLs are passed to the native provider. The gateway does not fetch
arbitrary user URLs or upload files to Google. Provider support and access to a
given reference remain provider decisions. OpenAI `file_id` objects without file
data/URL cannot be resolved against an OpenAI file service by this gateway.

The gateway supports strict JSON argument parsing and preserves schema
constraints, but OpenAI's `strict` declaration has no separately equivalent native
boolean flag. It is not represented as a fabricated native option. Explicit
`parallel_tool_calls: false` is rejected because the captured native route does
not provide an equivalent guaranteed single-call constraint.

Hosted OpenAI tools, automatic truncation, conversation objects, and unsupported
effect-bearing parameters fail with a field-specific 400 error. Native functions
can implement tools in the calling agent. Cache retention and reasoning-summary
preferences do not create provider capabilities that are absent from the native
endpoint.

## Streaming

Downstream events contain `type` and monotonic `sequence_number`. Supported event
families include:

- `response.created`, `response.in_progress`.
- `response.output_item.added`, `response.output_item.done`.
- `response.content_part.added`, `response.content_part.done`.
- `response.output_text.delta`, `response.output_text.done`.
- `response.reasoning_summary_part.added/done` and reasoning summary text deltas.
- `response.function_call_arguments.delta`, `response.function_call_arguments.done`.
- `response.completed`, `response.incomplete`, `response.failed`.

Function IDs remain the native IDs. Arguments use JSON object encoding with
incremental fragments when native partialArgs are present. A malformed/incomplete
argument stream fails the response instead of completing an executable function.
The completed response carries the same output items as a unary request.

`usage.input_tokens_details.cached_tokens` is part of input_tokens, and
`usage.output_tokens_details.reasoning_tokens` is part of output_tokens. This is
why Pi may show non-cached input separately from the Responses input total.

The terminal event is sent after response state is committed, so a client can
immediately make the next `previous_response_id` request. Failure events retain
an explicit error. A client disconnect aborts foreground inference. Background
tasks can be cancelled by their endpoint and their event history can be replayed
with `starting_after` while retained.

## Session boundaries

For full-transcript clients, keep reasoning output items and their
encrypted_content together with visible text and function items. Editing a visible
item that belongs to an opaque signed turn is rejected, rather than restoring
different hidden native contents. Remove the entire old signed turn and establish
a fresh model context when intentionally changing it.

Stored chains and signed native turns stay on the same canonical model. Google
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
normal gateway authentication. The dashboard uses the same-origin API and does
not store the gateway API key in browser local storage.
