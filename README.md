# Antigravity Protocol

A Go gateway that translates the **OpenAI Responses API** into the native
Antigravity CCPA or AICode wire protocol. The protocol baseline is **CLI 1.6.7**,
including its complete 179-file protobuf dependency closure and native
User-Agent construction. Clients such as Codex, OpenCode, Pi, and other SDKs use
the supported Responses subset for their agent loops and client-executed tools.
Standard response chains and optional gateway metadata preserve conversation
identity separately from cache-affinity hints.

The implementation includes Google login, encrypted account persistence and
refresh, model discovery, streaming and non-streaming inference, tool round
trips, opaque native-turn replay, response chains, background responses, and an
account-management dashboard. It builds as one executable with no external
database or JavaScript runtime requirement.

**Protocol scope:** [CLI 1.6.7 captures](internal/wire/testdata/native-user-agent-1.6.7.json)
confirmed the application User-Agent on both routes (BuildCL `1055525670`) and
the separate OAuth User-Agent. The [inference descriptors](internal/wire/schema/README.md)
are unchanged from 1.6.5. The gateway now stops checkpoint retries for structured
location rejections and returns the shorter quota fractions seen in `agy usage --json`.
See the [protocol specification](docs/PROTOCOL.md) for the measured behavior.

The [1.6.7 Linux x64 transport audit](internal/wire/testdata/transport-parity-1.6.7.json)
matched request lines, ordered HTTP headers and wire bodies for all 31 replayed
requests (CCPA 16/16, AICode 15/15), including gzip. Stable TLS ClientHello
fields also matched.
The CI gate runs the pinned CLI against loopback-only synthetic services, then
replays the inputs through the gateway transport. It does not reproduce an
external agent's prompts, tools, history or scheduling, or contact Google
production inference services.

The historical [1.5.32 audit](docs/AUDIT_1.5.32.md), [1.5.31 audit](docs/AUDIT_1.5.31.md), [1.5.30 audit](docs/AUDIT_1.5.30.md),
[1.5.28 audit](docs/AUDIT_1.5.28.md) and [1.5.28 transport measurements](docs/TRANSPORT_PARITY.md)
remain available as versioned evidence. They are not substituted for newer
measurements.

## Quick start

For Docker, the published native Linux/amd64 image includes the compiled gateway.
With Docker Compose v2 installed, no local Go build is needed:

```sh
git clone https://github.com/killerprojecte/antigravity-protocol.git
cd antigravity-protocol
./scripts/docker-start.sh
```

The script creates `.env` with a random API key and `config.docker.json` with
advanced defaults, pulls `ghcr.io/killerprojecte/antigravity-protocol:latest`,
and waits for the service to become healthy. Open `http://127.0.0.1:8787`, enter
the `AGP_API_KEY` from `.env`, and add your Google account. The same key is used
by OpenCode/Pi. Host binding, port, proxy and prompt mode are configured in
that same `.env`; existing settings are preserved on repeat runs. See the
[Docker deployment guide](docs/DOCKER.md) for remote access and client setup.

### Run the executable directly

For the audited Linux x64 transport profile, use the `native-linux-amd64`
artifact from a successful GitHub Actions run, or build locally with Go 1.26 or
later, Python 3, Bash and a C compiler on Linux x64:

```sh
./scripts/build-native.sh
cp dist/antigravity-protocol-linux-amd64-native ./antigravity-protocol

# Opens Google's authorization URL and receives a localhost callback.
./antigravity-protocol login

# Display selectable account models with native effort variants grouped.
./antigravity-protocol models

# Choose a gateway key; this is independent of your Google credentials.
export AGP_API_KEY='replace-with-a-long-random-gateway-key'
./antigravity-protocol serve
```


### Canonical Hydrogen model and reasoning effort

The account catalog may expose Hydrogen as several native IDs (`-low`, `-medium`,
`-high`, `-xhigh`, and tiered variants). The gateway groups these into
`gemini-4-hydrogen` and `gemini-4-hydrogen-tiered` in `GET /v1/models`.
OpenCode/Pi select the canonical ID and send `reasoning.effort`; the gateway
routes to the matching native catalog entry and uses that entry's model enum.
Available efforts follow the account catalog: standard Hydrogen supports
`low`, `medium`, `high`, `xhigh`; the supplied tiered catalog supports `high`
and `xhigh`. Unsupported or missing efforts fail explicitly. An omitted effort
uses the family's available `groupedModels.defaultThinkingSuffix`, then the
global catalog default when it belongs to this family, then medium or the first
available effort in native selector order. CCPA retains
the catalog's numeric `100` for XHigh. See the
[original CLI / Sub2API comparison](docs/THINKING_COMPATIBILITY.md) for default
selection, protocol evidence and replay rules. Grouping also follows the CLI's
generic variant parser and its compatibility names; flat models remain flat.

The default server address is `http://127.0.0.1:8787` and the API base URL is
`http://127.0.0.1:8787/v1`. Open the server URL for the account dashboard.
The API is ready after login; no API key from Google AI Studio is needed.

Sign in with the gateway key once per device. The management session lasts seven
days, survives restarts, and ends on logout or a key change. Loopback-only
gateways with no key open directly. Account selection filters the dashboard;
only **设为默认** changes the default account for existing accounts.

**账号与额度** shows usage and resets separately for each Claude and Gemini
pool. **用量分析** compares cache hit rate and API-equivalent cost, not actual
billing. **价格与重算** shows the models.dev price snapshot and lets you retry
unpriced records. For protocol debugging, open **网关与追踪**, select **开始追踪**,
reproduce the requests, then select **停止追踪** and **下载 ZIP**. Each Responses connection has one numbered
file containing both sides of the Responses ↔ Gemini conversion, including
streaming bytes and retry attempts. See [quota and trace controls](docs/ADMIN_TRACE.md)
and the [original CLI quota verification](docs/AUDIT_QUOTA.md).

The native script builds a checksum-pinned, unreleased Go source revision and
runs a real emitted-ClientHello check before producing the executable. It leaves
the installed Go compiler unchanged. The native executable uses the C runtime;
the default Docker image provides a compatible runtime and CA certificates.

For other platforms, an ordinary Go build is available:

```sh
go build -trimpath -o antigravity-protocol ./cmd/antigravity-protocol
```

This ordinary build and the CI `binaries` artifact provide application protocol
compatibility, using the selected compiler's TLS behavior. They do not carry the
native TLS profile claim. Both builds construct the application User-Agent in
the original CLI format, using the pinned native version/build CL, their actual
compile-target OS/architecture, and the selected authentication method. OAuth
token and userinfo requests retain the original separate `Go-http-client/1.1` UA.

For SSH, containers, or a machine without a browser:

```sh
./antigravity-protocol login --no-browser
```

Open the printed URL on your browser, authorize, then paste the final callback
URL into the terminal. Unified login is also available:

```sh
./antigravity-protocol login --unified
```

Unified uses the native hosted callback and scoped refresh flow. A unified
consumer account can use the normal consumer inference routes. A business/GCP
account requires an explicitly configured compatible endpoint; default native
enterprise BAIC/Vertex routing is not implemented.

## Connect any Responses-compatible client

Any client that can send the supported OpenAI Responses API subset to a custom
base URL can use the same gateway endpoint and API key. The gateway does not
require an OpenCode/Pi-specific request dialect. The supported core includes
text and reasoning messages, client-executed function tools, streaming, stored
response chains, and encrypted reasoning replay.

For stateless clients that replay a complete transcript, preserve the returned
assistant output item IDs when possible. The gateway can use those IDs to restore
the exact stored native turn if the client omits the opaque reasoning capsule
and retains that turn's complete visible output. Text messages retain their
relative order, as do function calls; SDKs may group text before calls. Modified,
partial, duplicated or cross-turn replay is rejected rather than silently restored.
For incremental requests, use the standard `previous_response_id` chain.

Optional gateway metadata extensions are available for clients that expose
session lineage:

- `metadata.agp_session_id`: stable external client session key, mapped to a
  separate native conversation ID and persisted across restarts when `store:true`.
- `metadata.agp_parent_session_id`: parent external session key; resolved to
  the parent's native cascade ID.
- `metadata.agp_root_session_id`: root external session key.
- `metadata.agp_subagent_type`: optional subagent role label.

These extensions are optional and client-neutral. Generic cache-affinity fields
such as `prompt_cache_key` and `X-Session-ID` are never treated as conversation
identity.

### Media and optional native RPCs

The existing `GenerateContent` path maps image data URLs and inline file data to
`inlineData`, and HTTP(S)/`gs://` references to `fileData`. MP3/WAV input maps to
inline audio data. A model's actual media acceptance and remote-URL policy are
still enforced upstream. OpenAI `file_id` values are not Antigravity references.

The 1.6.7 schema defines media upload and lookup, video generation, bidirectional
generation and dictation. The gateway does not expose upload, video generation
or realtime voice endpoints. Model discovery uses `agentModelSorts`, so listing
a model only in `videoGenerationModelIds` does not make it available for chat.
Unsupported input content, hosted tools, file IDs and upstream output parts fail
explicitly. See the [protocol scope](docs/PROTOCOL.md).

### Codex CLI

Add a custom Responses provider to `~/.codex/config.toml`:

```toml
model = "MODEL_ID"
model_provider = "antigravity"

[model_providers.antigravity]
name = "Antigravity Protocol"
base_url = "http://127.0.0.1:8787/v1"
wire_api = "responses"
env_key = "AGP_API_KEY"
requires_openai_auth = false
supports_websockets = false
```

Set `AGP_API_KEY` in the environment where Codex starts. Replace `MODEL_ID`
with an ID returned by `GET /v1/models`. For remote deployments, replace the
base URL with your gateway URL. See the
[Codex Responses provider example](https://developers.openai.com/siwc/token-sharing-open-source/codex-app-server).

### OpenCode and Pi

Generate configuration from your account's actual model catalog:

```sh
./antigravity-protocol client-config --client opencode --model MODEL_ID \
  --output opencode.json

./antigravity-protocol client-config --client pi --model MODEL_ID \
  --output pi-models.json
```

Replace `MODEL_ID` with a value from `models`. Merge the generated provider into
your existing OpenCode configuration or Pi `models.json`; preserve other
providers you already use. For older OpenCode releases, use
`--client opencode-v1`. The generated configurations explicitly select the
Responses API, with the current and legacy provider packages handled separately.

Export the same `AGP_API_KEY` in the process that starts OpenCode or Pi. Generated
files contain an environment-variable reference, never the actual key. A local
gateway configured without a key accepts a dummy key such as `local` for clients
that require a nonempty credential. A non-loopback bind requires at least a
16-character gateway key.

Pi's displayed cost fields are `0` when the native catalog supplies no pricing;
this is a local display value, not a statement about the service's pricing.
Generated profiles preserve the distinction between a model that can think and
a model that offers selectable effort. Only actual catalog variants are exposed;
Pi's unsupported levels are explicitly disabled, so it does not inject a generic
`none` effort for a native model without that option. Omitted effort uses native
catalog defaults. An explicit supported effort selects its matching native entry.

For a gateway on a different host:

```sh
./antigravity-protocol client-config --client pi --model MODEL_ID \
  --base-url https://your-gateway.example/v1
```

## Make a request

```sh
curl http://127.0.0.1:8787/v1/responses \
  -H "Authorization: Bearer $AGP_API_KEY" \
  -H 'Content-Type: application/json' \
  -d '{"model":"MODEL_ID","input":"Explain this project.","stream":true}'
```

Standard Responses function tools are supported. After a function call, execute
the tool in your agent and return `function_call_output` with the original
`call_id`. Either send the complete transcript or use `previous_response_id`.
Preserve reasoning items and their `encrypted_content` when sending a complete
transcript; Pi and OpenCode do this automatically in the tested configurations.
With `store:false`, the gateway deliberately does not retain native turns or
client-session mappings. Clients must therefore preserve and replay opaque
reasoning capsules themselves; missing signed state cannot be reconstructed
from visible text alone without storing conversation content.

```json
{
  "model": "MODEL_ID",
  "previous_response_id": "resp_FROM_PREVIOUS_TURN",
  "input": [
    {"type":"function_call_output","call_id":"ORIGINAL_CALL_ID","output":"tool result"}
  ],
  "tools": [
    {"type":"function","name":"read_file","parameters":{"type":"object","properties":{"path":{"type":"string"}},"required":["path"]}}
  ]
}
```

## Accounts and configuration

```sh
./antigravity-protocol accounts list
./antigravity-protocol accounts default ACCOUNT_ID
./antigravity-protocol accounts remove ACCOUNT_ID

# Explicitly import a token file you choose, then encrypt it in gateway storage.
./antigravity-protocol accounts import --file /path/to/antigravity-oauth-token --default

./antigravity-protocol config init --output config.json
./antigravity-protocol serve --config config.json
```

Account changes made by the CLI are visible to an already running server. A
request can select a specific account with `X-Agp-Account: ACCOUNT_ID`; automatic
account rotation or model fallback is not performed.

The default state directory is the platform's user config directory plus
`antigravity-protocol`. Set `AGP_STATE_DIR` or `--state-dir` to change it. Back up
the complete directory, including its encryption keys, to preserve login and
response continuity. One server owns a response database at a time; separate
server instances need separate state directories. CLI account commands may run
alongside the server.

Useful settings:

| Setting | Default | Purpose |
|---|---|---|
| `AGP_CONFIG` / `--config` | no file | Shared JSON configuration for serve and all account/model/client commands; an explicit flag wins |
| `listen` / `AGP_LISTEN` | `127.0.0.1:8787` | HTTP listen address |
| `api_key` / `AGP_API_KEY` | empty on loopback | Gateway authentication |
| `route` / `AGP_ROUTE` | `ccpa` | Native `ccpa` or `aicode` protocol |
| `cloud_code_url` / `CLOUD_CODE_URL` | native consumer endpoint | CCPA base URL |
| `aicode_url` / `AICODE_ENDPOINT_URL` | native AICode endpoint | AICode base URL |
| `proxy_url` / `AGP_PROXY_URL` | transport environment | Outbound proxy for login and inference |
| `prompt_bridge.enabled` / `AGP_PROMPT_BRIDGE` | `true` | Native base system prompt with caller instructions in a leading message; set `false` for legacy passthrough |
| `quota_project` | empty | Override the ordinary request quota header; AICode configuration GET uses `AICODE_DEV_PROJECT` separately |
| `entitlement_user_tier` / `BAICODE_USER_TIER` | empty | Explicit native model-catalog entitlement; separate from `loadCodeAssist.paidTier/currentTier` |
| `gzip_min_bytes` / `AGY_GZIP_REQUEST_MIN_BYTES` | omitted / `null`: remote, initially `0` | Follow the account's native Gzip flag; explicit `0` disables and positive values override; fixed Go default level (6) |
| `max_concurrency` | `8` | Active inference limit; admission queue is 8 times this |
| `max_request_bytes` | `33554432` | HTTP request and assembled conversation limit |
| `response_ttl_hours` | `24` | Stored responses and tool replay metadata retention |
| `max_response_records` | `10000` | Maximum live response records |
| `request_timeout_seconds` | `1800` | Whole generation lifetime |
| `stream_idle_timeout_seconds` | `300` | Limit for dispatch through response headers, then for each blocking upstream read (CCPA and AICode) |
| `max_retries` | `3` | Safe upstream recovery limit; `0` disables |
| `max_continuations` | `32` | CCPA continuation limit; `0` disables |

Remote configuration now follows the original CLI's account-specific path:
CCPA `listExperiments`, with the native `use-aicode-mendel` switch to AICode
`fetchConfig`. A worker makes an initial attempt and refreshes every 60 seconds;
failed refreshes retain the last successful snapshot. Only the supported global
Gzip and configuration-endpoint flags are applied. The explicit inference
`route` remains the caller's choice.

Request gzip uses the CLI's fixed `gzip.DefaultCompression` level (6) and native
minimum savings check. The default is automatic: before a valid remote value,
the threshold is `0`; `gzip-request-min-bytes` then controls compression.
Priority is a valid `AGY_GZIP_REQUEST_MIN_BYTES` value, then an explicit JSON
`gzip_min_bytes`, then the remote flag. Existing JSON `0` **and** `1` remain local
overrides. Remove the key or set it to `null`, and remove any valid environment
override, to follow remote updates. Set `1` explicitly only when you want to
force the native compression path regardless of the remote threshold. See
[remote configuration and upgrades](docs/REMOTE_CONFIG.md) and
[gzip evidence and behavior](docs/GZIP.md).

For native CCPA model discovery, `BAICODE_USER_TIER` is an optional,
separate entitlement source. Do not set it merely because `loadCodeAssist`
returned `paidTier` or `currentTier`: those account-plan fields are not the
same as the CLI provider's `GetEntitlement()` result. If no separate provider
entitlement is present, the catalog request sends only `project`; `location`
is included only alongside a nonempty entitlement.

`models` provides explicit catalog metadata overrides. Discovery and eligibility
still run; this option does not bypass account access or silently substitute a
different model. The `oauth` configuration and `AGP_OAUTH_CLIENT_*` /
`AGP_UNIFIED_CLIENT_*` environment variables support separately registered
installed-app clients.

## Native base prompt and legacy passthrough

The default `native-base` mode uses a small Antigravity-inspired system base
and projects the caller's `instructions` and system/developer text into one
leading user message. Recognized static prompt sections are restated with the
same requirements and without client identity claims; unknown and dynamic text
is preserved. Tools, arguments, results, signed reasoning and
the Responses output format retain their existing behavior. The previous
`passthrough` mode remains available through an explicit setting:

```sh
./antigravity-protocol serve --prompt-bridge=false

# Equivalent environment setting:
AGP_PROMPT_BRIDGE=false ./antigravity-protocol serve
```

The default JSON configuration is:

```json
{
  "prompt_bridge": {
    "enabled": true,
    "system_guardrails": []
  }
}
```

The base retains the reference's short identity sentence, restates basic
communication preferences, and delegates actual tools/workspace/output rules to
the caller. It does not install the original CLI's artifact, planning, subagent,
background-task or UI rules. It is an adapted subset, not the original full
prompt. It does not inject `<caller_harness>` or a second client workflow.
Rewrites apply only to recognized identity clauses and static rules. Commands,
tool identifiers, paths, project instructions and new unknown requirements stay
intact; the original caller text is retained in stored state.

Moving system/developer text into a user message changes its instruction
priority. `system_guardrails` optionally holds a small set of operator-selected
critical constraints that must stay in the system field. There is no automatic
classifier deciding which caller instructions are critical. This mode has
protocol and SDK tests, but no production-model A/B result establishing that it
improves task quality.

With the bridge enabled, `prompt_bridge.profile` defaults to `auto`. The gateway
selects a historical compatibility profile from product headers or opening
instructions; actual text matching determines each rewrite. No extra header is
required. All profiles share the same small system base. Unrecognized new
conversations use `generic`; continuations retain their verified profile.
Known new and old template variants coexist, and identity matching is not gated
on client version numbers. Unknown updates are preserved rather than replaced
with guessed behavior. The source inventory covers current official releases
and identifies partial coverage, including Claude Code's native prompt literals.

Set `AGP_PROMPT_PROFILE` or `prompt_bridge.profile` to pin `generic`, `opencode`,
`pi`, `ohmypi`, `deepseek-harness`, `codex` or `claude-code`. Use `client` for
header-only selection via `X-Agp-Harness`. See [profile selection](docs/PROMPT_COMPATIBILITY.md#静态行为模板).

Changes to this mode, the effective template, the base version or its guardrails require a new
conversation. Stored response chains and encrypted reasoning are bound to their
profile; incompatible reuse returns `prompt_profile_mismatch`. In a normal
`previous_response_id` chain the previous generated prefix is replaced exactly
once, and per-request `instructions` do not leak into later turns.

After upgrading from a version without this feature, start a new conversation
to use the new default, or explicitly select legacy passthrough to continue an
existing conversation with its previous prompt layout.

Check `GET /admin/status` for `prompt_mode` and `prompt_profile`. Set
`--prompt-bridge` or `AGP_PROMPT_BRIDGE=true` to explicitly restore the new mode
when another configuration source disables it. See
[prompt selection, semantics and evidence](docs/PROMPT_COMPATIBILITY.md).

## Docker

```sh
./scripts/docker-start.sh
```

The image is `ghcr.io/killerprojecte/antigravity-protocol:latest`. Main updates
publish `latest`, `main` and commit tags only after tests, the native compiler
gate and container/Compose checks succeed. The image targets **Linux/amd64,
GOAMD64=v1**, runs as UID 65532, and includes the C runtime and CA certificates.
See [the deployment guide](docs/DOCKER.md) for tags and fixed-version deployment.

Use one `.env` for the gateway API key and common deployment settings:

```dotenv
AGP_API_KEY=YOUR_RANDOM_KEY_FROM_THE_GENERATED_ENV_FILE
AGP_IMAGE=ghcr.io/killerprojecte/antigravity-protocol:latest
AGP_BIND_HOST=127.0.0.1
AGP_PORT=8787
AGP_CONFIG_FILE=./config.docker.json
AGP_ROUTE=ccpa
AGP_PROMPT_BRIDGE=true
AGP_PROXY_URL=
```

`docker-start.sh --init-only` generates these files without starting Docker.
For manual setup, copy `.env.example` to `.env`, enter a key of at least 16
characters, copy `config.docker.example.json` to `config.docker.json`, and run
`docker compose up -d --wait`. The API key stays in `.env`, not in the mounted
JSON. Advanced concurrency, timeouts, retention and allowed origins are in the
JSON file. The container reads it through `AGP_CONFIG`, including when you run
CLI commands with `docker compose exec`.

The default host address is `127.0.0.1:8787`; set `AGP_BIND_HOST=0.0.0.0` for
remote/LAN access and choose the host port with `AGP_PORT`. The container
listener stays `0.0.0.0:8787`. Login is available in the dashboard or terminal:

```sh
docker compose exec antigravity-protocol /antigravity-protocol login --no-browser --default
docker compose exec antigravity-protocol /antigravity-protocol models
```

The named volume retains accounts, encryption keys and response state across
updates. No database service or extra OAuth callback port is needed. The health
check verifies the local process; Google login is still required before model
requests. Update the image with `docker compose pull && docker compose up -d --wait`.

For a local native source build, use `docker build -t antigravity-protocol:local .`
and set `AGP_IMAGE=antigravity-protocol:local` before `docker compose up -d --wait`.
`Dockerfile.standard` remains available for ordinary Go builds on other
architectures; those builds do not carry the audited native TLS profile claim.

## HTTP surface

| Endpoint | Behavior |
|---|---|
| `POST /v1/responses` | Streaming, unary, or `background: true` generation |
| `GET /v1/responses/{id}` | Retrieve a stored response |
| `GET /v1/responses/{id}?stream=true&starting_after=N` | Resume/replay a background event stream |
| `GET /v1/responses/{id}/input_items` | Paginated input items |
| `POST /v1/responses/{id}/cancel` | Cancel a background response |
| `DELETE /v1/responses/{id}` | Delete a stored response and its indexes |
| `GET /v1/models` | Model catalog for the selected account |
| `GET /v1/models/{id}` | One available model |
| `GET /healthz` | Process health; does not perform inference |
| `/admin/*` | Account, login, model and status operations used by the dashboard |

`store: false` disables response/transcript retrieval and persistence. Encrypted,
bounded native tool replay metadata (function names, arguments, IDs and signatures)
is still retained for reliable tool matching. The encrypted reasoning envelope can restore native state
without a stored response, but it remains bound to this gateway's encryption key,
account, and model. This envelope is a gateway format, not an OpenAI or Google
token. `previous_response_id` requires a stored, completed or incomplete response.

Foreground disconnects cancel upstream inference. Background responses keep
running when the client disconnects; after a process restart, interrupted jobs
are marked failed rather than replaying potentially duplicated model/tool work.
Background event history is bounded to 64 MiB per response; full persisted state
is bounded to 128 MiB per record. Database indexes contain IDs, while account
tokens, prompts, outputs, signatures, and response records are encrypted at rest.
Expired/deleted database pages are reused by bbolt; the physical database file
does not automatically shrink after pruning.

For function-only harnesses using automatic tool selection, the gateway offers
`search_web` to the model when the account supports it and the client does not
already supply `search_web` or `web_search`. This does not install a local tool.
Clients can also explicitly request `web_search` or `web_search_preview`.
The gateway executes [hosted searches](docs/RESPONSES.md#web-search-with-functions)
through Antigravity. Other hosted tools (`file_search`, `computer`, hosted MCP),
WebSocket transport and OpenAI conversation objects are not provided.
Your agent can expose filesystem, terminal, MCP, or
subagent operations as ordinary function tools. Optional parameters without an
implemented mapping are silently discarded, including `client_metadata` and
other unknown SDK fields. Implemented controls, tool/message structure, and
signed conversation state are still validated. See the complete mapping in
[Responses compatibility](docs/RESPONSES.md).

## Development and tests

```sh
# Only when changing the console: rebuild and commit internal/gateway/web
# alongside the sources. CI checks this before building the Go binaries.
npm ci --prefix console
npm run build --prefix console

go test -race ./...
go vet ./...
go build ./cmd/antigravity-protocol

# Full suite with the pinned native compiler and emitted TLS profile gate.
./scripts/build-native.sh test

# Optional published-SDK integration tests (Node.js + npm required).
./scripts/test-sdks.sh
```

The test suite includes exact native golden requests, 16 original-client
signature-replay captures, native model-catalog/provider policy, imported quota
project provenance, OAuth state/PKCE/forms,
concurrent refresh and rotation, 401/415 replays, SSE parsing, continuation and
checkpoint recovery, account/model signature isolation, and an HTTP test of the
complete login → refresh → native inference → tool result → inference chain.
It also exercises background cancellation, stream resume, restart recovery,
admission limits, accumulated context limits, and encrypted persistence.

The optional SDK suite uses pinned published versions: OpenAI Node `7.72.0`, Pi
`@earendil-works/pi-ai` `1.9.1`, and OpenCode `@opencode/ai` `2.5.1`. Their real
tool replay payloads are fed back through the Go adapter. No Google credentials
are used by the test suite. Both a basic stream and an interleaved
thought/text/tool stream with fragmented signatures run through all three SDKs.

Project source is MIT licensed. Extracted protocol descriptors and sanitized
third-party request fixtures have separate provenance in [NOTICE](NOTICE).
