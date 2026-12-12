# Responses adapter

The adapter owns **input/output translation only**. It never executes a function,
shell command, browser action or subagent. The caller remains responsible for all
agent orchestration.

## State boundary

`Convert` accepts native history from a previous response or a stateless Responses
input list. `SystemParts` carries system/developer messages from `input`; top-level
`instructions` applies to the current request and is deliberately not persisted.
The gateway sets conversation, trajectory, parent and root IDs after conversion.

`Stream` emits standard Responses lifecycle events and returns both visible output
and native assistant contents. Native function call IDs remain unchanged. Google
thought signatures are treated as opaque base64 values. An authenticated,
account-bound `Codec` serializes the complete native turn into a reasoning item's
`encrypted_content`. Visible item IDs identify content already represented by the
capsule, preventing duplicate tool calls or duplicated reasoning during replay.
Semantic item hashes reject edits instead of silently overriding visible input
with an older signed turn. The capsule also binds its canonical model ID.

Native history follows the original client's message assembly. Text-attached and
standalone signature deltas are decoded and concatenated as bytes; a function
call's own signature stays on that call. Completed native history contains
concatenated thought text, concatenated visible text, then function calls. The
message signature attaches to the first visible part, otherwise the first call,
otherwise the first part, and never replaces an existing call signature.
Downstream Responses events retain arrival order. The original executable
capture matrix in `testdata/original-signature-replay.json` verifies these rules
across both CCPA and AICode, including signatures split across SSE blocks.

`ResolveCall` is a fallback when a client drops reasoning state but replays a
function call. The gateway must scope that lookup to both account and canonical
model, and only original name/arguments can reuse its signature. A function result
alone cannot recover the whole conversation: send `previous_response_id` or the
matching function call item and history.

## Deliberate mappings

- System instructions use native `role: user`.
- Tool results use native `role: model`, matching the captured CLI 1.5.28 behavior.
- Basic JSON Schemas use native `Schema` with enum type names. Constructs not
  representable losslessly use `parametersJsonSchema`/`responseJsonSchema`; no
  constraints are silently removed. The unmapped OpenAI `strict` flag is discarded.
- Native defaults omit sampling controls. Explicit temperature/top-p and JSON
  output constraints are supported extensions to the captured CLI builder.
- Streaming text is a delta. Usage is a cumulative snapshot. OpenAI input tokens
  include cached tokens; output tokens include reasoning tokens.
- Native `partialArgs` supports the original string-fragment continuation shape.
  Unsupported JSON-path patches and incomplete JSON calls fail before successful
  completion; they do not become executable tools.
- Image/file/audio input maps to native inline/file parts. The adapter never
  fetches URLs; HTTP(S)/Google Storage references are forwarded to the provider.
- Unmapped optional parameters are silently discarded: unknown top-level fields
  such as `client_metadata`, plus `conversation`, `parallel_tool_calls`,
  `truncation`, `service_tier`, `prompt_cache_retention`, `include`, and
  `stream_options`. Nested reasoning maps only `effort`; text maps `format`;
  function declarations map `type`, `name`, `description`, and `parameters`.
  Other annotations, reasoning-summary preferences, and text verbosity are ignored.
- Responses report effective defaults (`parallel_tool_calls: true`,
  `truncation: "disabled"`, `service_tier: "default"`) and do not echo discarded
  options as effective controls. Gateway-supported `prompt_cache_key`, `metadata`,
  `user`, and `safety_identifier` retain their existing behavior.
- Mapped field types/ranges, thinking variants, output formats, required
  message/tool structure, and signed history remain validated. Hosted OpenAI tool
  kinds are rejected; the caller can expose capabilities as ordinary function
  tools. Ignoring a parameter does not implement its missing provider capability.

## Reproducible SDK checks

The external checks exercise published SDK implementations, then feed their
actual second-turn requests back into `Convert`. They require Node and temporary
NPM packages; none is a production Go dependency.

```sh
npm install --prefix /tmp/agy-sdk-check openai@7.72.0 @earendil-works/pi-ai@1.9.1 @opencode/ai@2.5.1
AGY_RESPONSES_SDK_FIXTURE=/tmp/agy-events.json go test ./internal/responses -run TestSDKFixtureExport -count=1
node internal/responses/testdata/check-openai-sdk.mjs /tmp/agy-events.json /tmp/agy-sdk-check/node_modules/openai/index.mjs
node internal/responses/testdata/check-pi-sdk.mjs /tmp/agy-events.json /tmp/agy-sdk-check/node_modules/@earendil-works/pi-ai /tmp/agy-pi-replay.json
node internal/responses/testdata/check-opencode-sdk.mjs /tmp/agy-events.json /tmp/agy-sdk-check/node_modules/@opencode/ai /tmp/agy-opencode-replay.json
AGY_PI_REPLAY_FIXTURE=/tmp/agy-pi-replay.json AGY_OPENCODE_REPLAY_FIXTURE=/tmp/agy-opencode-replay.json go test ./internal/responses -run 'Test(Pi|OpenCode)SDKReplayImport' -count=1
```

These checks prove client serialization, SSE parsing, usage, tool IDs and opaque
state replay against a local fixture. They do not assert Google account
eligibility or live server acceptance.

Primary implementation references:

- [OpenAI Node Responses types](https://github.com/openai/openai-node/blob/master/src/resources/responses/responses.ts)
- [Pi Responses provider](https://github.com/earendil-works/pi/blob/main/packages/ai/src/api/openai-responses.ts)
- [Pi shared replay and stream handling](https://github.com/earendil-works/pi/blob/main/packages/ai/src/api/openai-responses-shared.ts)
- [OpenCode repository](https://github.com/anomalyco/opencode)
- [Google native Schema reference](https://docs.cloud.google.com/java/docs/reference/google-cloud-vertexai/latest/com.google.cloud.vertexai.api.Schema)
- Native field/role/signature evidence is included in the repository's protocol
  documentation and pinned descriptor set.
